package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/cmd/server/services"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
)

func initTestGmailService(t *testing.T, cfg services.GmailConfig) {
	t.Helper()
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	mock := &mockWorkspaceAPI{files: map[string]string{"config/gmail-config.json": string(raw)}}
	srv := httptest.NewServer(mock)
	defer srv.Close()
	prevURL := os.Getenv("WORKSPACE_API_URL")
	if err := os.Setenv("WORKSPACE_API_URL", srv.URL); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Setenv("WORKSPACE_API_URL", prevURL) }()
	if _, err := services.InitGmailService(); err != nil {
		t.Fatal(err)
	}
}

// #8433: Smart Watchers destination discovery returns only the project owner's connected,
// authorized integrations ("Slack", "GitHub", "Gmail") with safe Team context hints, and
// never leaks credentials, logins, emails, DMs or other users' access.
func TestSmartWatchSourcesOwnerOnlyAndConnectedIntegrations(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GOG_HOME", t.TempDir())
	t.Setenv("SUPPORTED_LLM_PROVIDERS", "claude-code")

	f, _ := newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","role":"member","products":["work"]},
		{"id":"teammate","role":"member","products":["work"]},
		{"id":"disabled","role":"member","disabled":true,"products":["work"]}
	]}`)

	const (
		ghConnID   = "0123456789abcdef0123456789abcdef"
		ghSecret   = "VLT_TEST__GITHUB_0123456789ABCDEF0123456789ABCDEF"
		ghRawToken = "ghp_secret_must_never_appear"
		ghLogin    = "octo-owner-handle"
		gmailAddr  = "owner-private@example.com"
		slackLabel = "Acme Private Workspace (@owner)"
	)

	// Connect GitHub for owner on project "team".
	f.write(t, externalCommandCrewSettings+"/workflow.json", `{"schema_version":1,"id":"team","label":"Test Team","created_by":"owner","capabilities":{"github_connection_id":"`+ghConnID+`"}}`)
	prevTokenReader := githubTokenValue
	githubTokenValue = func(rec *githubAccountRecord) string {
		if rec != nil && rec.SecretName == ghSecret {
			return ghRawToken
		}
		return ""
	}
	t.Cleanup(func() { githubTokenValue = prevTokenReader })
	if err := writeGitHubRecord("owner", githubAccountRecord{
		ID:         ghConnID,
		Login:      ghLogin,
		Source:     "pat",
		SecretName: ghSecret,
	}); err != nil {
		t.Fatal(err)
	}

	// Connect Vault personal Slack for owner (and a separate one for teammate).
	vaultSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/vaults" {
			http.NotFound(w, r)
			return
		}
		person := r.Header.Get("X-CapLayer-Actor")
		w.Header().Set("Content-Type", "application/json")
		switch person {
		case "owner":
			_, _ = w.Write([]byte(`{"vaults":[{"group":{"id":"v-own","name":"My accounts"},"role":"owner","connections":[{"id":"slack-own","label":"` + slackLabel + `","provider":"slack","status":"active"}]}]}`))
		case "teammate":
			_, _ = w.Write([]byte(`{"vaults":[{"group":{"id":"v-tm","name":"My accounts"},"role":"owner","connections":[{"id":"slack-tm","label":"Teammate Slack","provider":"slack","status":"active"}]}]}`))
		default:
			_, _ = w.Write([]byte(`{"vaults":[]}`))
		}
	}))
	t.Cleanup(vaultSrv.Close)
	t.Setenv("CAPLAYER_SERVICE_URL", vaultSrv.URL)
	t.Setenv("CAPLAYER_SERVICE_TOKEN", "test-vault-token")

	// Connect personal Gmail with read grant for owner, plus a company default that must be ignored.
	prevGmail := services.GetGmailService()
	t.Cleanup(func() { services.SetGmailService(prevGmail) })
	initTestGmailService(t, services.GmailConfig{
		DefaultConnectionID: "g-company",
		Connections: []services.GmailConnection{
			{
				ID:              "g-own",
				DisplayName:     "Owner Mail",
				Personal:        true,
				OwnerID:         "owner",
				Enabled:         true,
				Status:          services.GmailConnectionConnected,
				AuthBackend:     "gog",
				Email:           gmailAddr,
				AllowReadAccess: true,
				Scopes:          []string{services.GmailReadonlyScope},
			},
			{
				ID:              "g-company",
				DisplayName:     "Company Mail",
				Personal:        false,
				Enabled:         true,
				Status:          services.GmailConnectionConnected,
				AuthBackend:     "gog",
				Email:           "shared@example.com",
				AllowReadAccess: true,
				Scopes:          []string{services.GmailReadonlyScope},
			},
		},
	})

	// Seed Team context on project "team" (saved Slack channel + DM to reject + GitHub repo).
	if err := writeCrewTeamAgentFixture(crewTeam{
		ProjectID: "team",
		OwnerID:   "owner",
		On:        true,
		People:    []crewTeamPerson{{UserID: "teammate"}},
		Repos:     []string{"Example/App", "local/private-clone"},
		Folder:    crewTeamFolder{ID: "shared", Folders: []string{"team"}},
	}); err != nil {
		t.Fatal(err)
	}
	dir, err := crewTeamDir("team")
	if err != nil {
		t.Fatal(err)
	}
	book := teamSourceBook{
		Version: 4,
		Sources: []teamSource{
			{ID: "ref-1", Kind: "Slack", Title: "#releases — Prod deploys", URL: "https://example.slack.com/archives/C01234567"},
			{ID: "ref-2", Kind: "Slack", Title: "DM with Alex", URL: "https://example.slack.com/archives/D01234567"},
			{ID: "ref-3", Kind: "Slack", Title: "xoxb-leak-secret", URL: "https://example.slack.com/archives/C09999999"},
			{ID: "ref-4", Kind: "GitHub", Title: "Docs", URL: "https://github.com/Example/Docs/issues"},
		},
	}
	if err := fsutil.WriteJSONAtomic(filepath.Join(dir, "team-context.json"), book, 0600); err != nil {
		t.Fatal(err)
	}

	// Register an owned chat in owner's conversation registry.
	ctx := context.Background()
	profile, err := f.api.agentProfiles.Resolve(crewProfileID, 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	binding, _, err := resolveConversationBindingForUser(ctx, "owner", profile, "team:side:watch-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := defaultProductConversationRegistryStore().resolveOrCreate(ctx, "owner", profile, binding, ""); err != nil {
		t.Fatal(err)
	}

	// 1. Owner gets plain integration names + safe brief hints; never logins, emails, DMs or secrets.
	got, err := f.api.smartWatchSources(ctx, "owner", "team", "team:side:watch-1")
	if err != nil {
		t.Fatalf("owner smartWatchSources: %v", err)
	}
	want := []string{"Slack (#releases)", "GitHub (example/app, example/docs)", "Gmail"}
	if !slices.Equal(got, want) {
		t.Fatalf("owner sources = %q, want %q", got, want)
	}
	joined := strings.Join(got, " | ")
	for _, forbidden := range []string{ghRawToken, ghLogin, gmailAddr, slackLabel, "Alex", "xoxb", "local/private-clone", "D01234567"} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("output leaked %q: %q", forbidden, joined)
		}
	}

	// 2. Non-owner (teammate), disabled account, foreign chatKey, or wrong project fail closed to empty.
	for name, tc := range map[string]struct{ user, project, chat string }{
		"teammate":      {"teammate", "team", ""},
		"outsider":      {"outsider", "team", ""},
		"disabled":      {"disabled", "team", ""},
		"foreign chat":  {"owner", "team", "team:side:not-mine"},
		"wrong project": {"owner", "team", "other:side:watch-1"},
		"unknown proj":  {"owner", "missing-proj", ""},
		"empty user":    {"", "team", ""},
	} {
		res, err := f.api.smartWatchSources(ctx, tc.user, tc.project, tc.chat)
		if err != nil || len(res) != 0 {
			t.Fatalf("%s: got %v err=%v, want empty nil", name, res, err)
		}
	}

	// 3. Turning Slack off for this project and removing Gmail read scope drops them (and their hints).
	if err := setPersonalSlackProjectOverride(ctx, "owner", externalCommandCrewRoot, personalSlackProjectOff); err != nil {
		t.Fatal(err)
	}
	initTestGmailService(t, services.GmailConfig{
		Connections: []services.GmailConnection{{
			ID: "g-own", Personal: true, OwnerID: "owner", Enabled: true,
			Status: services.GmailConnectionConnected, AuthBackend: "gog", Email: gmailAddr,
			AllowReadAccess: false, Scopes: []string{services.GmailComposeScope},
		}},
	})
	got, err = f.api.smartWatchSources(ctx, "owner", "team", "team:side:watch-1")
	if err != nil {
		t.Fatalf("filtered smartWatchSources: %v", err)
	}
	wantGHOnly := []string{"GitHub (example/app, example/docs)"}
	if !slices.Equal(got, wantGHOnly) {
		t.Fatalf("after Slack off + Gmail write-only: got %q, want %q", got, wantGHOnly)
	}

	// 4. Owner with zero connected integrations gets empty slice even though Team context still has channels & repos.
	f.write(t, externalCommandCrewSettings+"/workflow.json", `{"schema_version":1,"id":"team","label":"Test Team","created_by":"owner"}`)
	got, err = f.api.smartWatchSources(ctx, "owner", "team", "team:side:watch-1")
	if err != nil || len(got) != 0 {
		t.Fatalf("0 connected integrations: got %q err=%v, want empty", got, err)
	}
}

// #8433: Team context hint extractors accept only approved channel slugs and validated owner/repo refs.
func TestSmartWatchTeamContextHintSanitization(t *testing.T) {
	slackCases := []struct {
		title, url, want string
	}{
		{"#Releases", "https://example.slack.com/archives/C01234567", "#releases"},
		{"deploy-alerts", "https://example.slack.com/client/T012345/G01234567", "#deploy-alerts"},
		{"Ops (#oncall_bot, triage)", "https://example.slack.com/archives/C01234567", "#oncall_bot"},
		{"#dm-chan", "https://example.slack.com/archives/D01234567", ""},
		{"#user-dm", "https://example.slack.com/archives/U01234567", ""},
		{"#releases", "https://evil.example.com/archives/C01234567", ""},
		{"owner@example.com", "https://example.slack.com/archives/C01234567", ""},
		{"xoxp-secret-token", "https://example.slack.com/archives/C01234567", ""},
		{"Freeform meeting notes", "https://example.slack.com/archives/C01234567", ""},
	}
	for _, tc := range slackCases {
		if got := safeSmartWatchSlackHint(tc.title, tc.url); got != tc.want {
			t.Fatalf("safeSmartWatchSlackHint(%q, %q) = %q, want %q", tc.title, tc.url, got, tc.want)
		}
	}

	repoCases := []struct {
		url, want string
	}{
		{"https://github.com/Example/App/issues/42", "example/app"},
		{"https://github.com/example/docs", "example/docs"},
		{"https://github.com/local/clone", ""},
		{"https://user:pass@github.com/example/app", ""},
		{"https://github.com.evil.example/example/app", ""},
		{"https://github.com/example/%2e%2e", ""},
	}
	for _, tc := range repoCases {
		if got := safeSmartWatchGitHubRepo(tc.url); got != tc.want {
			t.Fatalf("safeSmartWatchGitHubRepo(%q) = %q, want %q", tc.url, got, tc.want)
		}
	}
}
