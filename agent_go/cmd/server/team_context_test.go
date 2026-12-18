package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTeamContextMembershipAndVersionedRemoval(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	f, _ := newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","products":["work"]},{"id":"other","products":["work"]},{"id":"outsider","products":["work"]}]}`)
	shareCrewUsersForTest(t, externalCommandCrewRoot, "other")
	if err := writeCrewTeamAgentFixture(crewTeam{ProjectID: "team", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "other"}}, Folder: crewTeamFolder{ID: "shared", Folders: []string{"team"}}}); err != nil {
		t.Fatal(err)
	}
	call := func(person, body string, status int) teamSourceView {
		t.Helper()
		rec := httptest.NewRecorder()
		f.api.handleCrewTeamChecklists(rec, adminRequest(http.MethodPost, "/api/crew-teams/team/checklists", body, &UserClaims{UserID: person, Username: person}, map[string]string{"project": "team"}))
		if rec.Code != status {
			t.Fatalf("%s: %d %s", person, rec.Code, rec.Body.String())
		}
		var v teamSourceView
		if status == 200 {
			if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
				t.Fatal(err)
			}
		}
		return v
	}
	const add = `{"action":"context_save","context_version":0,"source_title":"Decisions","source_url":"https://docs.google.com/document/d/example/edit?tracking=ignore#section","source_purpose":"Launch"}`
	call("outsider", add, 403)
	call("owner", add, 200)
	call("other", add, 403)
	call("outsider", `{"action":"context","context_since":0}`, 403)
	v := call("other", `{"action":"context","context_since":0}`, 200)
	if v.Full || v.Version != 1 || len(v.Sources) != 1 || v.Sources[0].URL != "https://docs.google.com/document/d/example/edit" {
		t.Fatalf("bad delta: %+v", v)
	}
	// The agent's batch fill adds the new link and skips the one already there instead of failing the rest.
	// Exercise the desktop forwarder as well as the server: dropping sources
	// here used to send the server a single-link save without a URL.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read batch", http.StatusBadRequest)
			return
		}
		f.api.handleCrewTeamChecklists(w, adminRequest(r.Method, r.URL.Path, string(body), &UserClaims{UserID: "owner", Username: "owner"}, map[string]string{"project": "team"}))
	}))
	defer srv.Close()
	var args map[string]any
	if err := json.Unmarshal([]byte(`{"action":"context_save","context_version":1,"sources":[{"source_url":"https://docs.google.com/document/d/example/edit","source_title":"Again","source_purpose":"Dup"},{"source_url":"https://wiki.example.com/runbook?x=1","source_title":"Runbook","source_purpose":"On-call steps"}]}`), &args); err != nil {
		t.Fatal(err)
	}
	conn := &desktopConnection{ID: "test", Server: srv.URL}
	raw, err := f.api.crewChecklistChat(context.Background(), &UserClaims{UserID: "owner"}, conn, "local", "team", "session", "", "", false, "context_save", args)
	if err != nil {
		t.Fatal(err)
	}
	var filled teamSourceView
	if err := json.Unmarshal([]byte(raw), &filled); err != nil {
		t.Fatal(err)
	}
	if filled.Added != 1 || len(filled.Skipped) != 1 || len(filled.Sources) != 2 || filled.Sources[1].Kind != "Link" || filled.Sources[1].URL != "https://wiki.example.com/runbook" {
		t.Fatalf("bad agent fill: %+v", filled)
	}
	call("owner", `{"action":"context_remove","context_version":2,"source_id":"`+filled.Sources[1].ID+`"}`, 200)
	call("owner", `{"action":"context_remove","context_version":3,"source_id":"`+v.Sources[0].ID+`"}`, 200)
	delta := call("other", `{"action":"context","context_since":3}`, 200)
	if delta.Version != 4 || len(delta.Sources) != 0 || len(delta.Removed) != 1 || delta.Removed[0] != v.Sources[0].ID {
		t.Fatalf("removed reference resurfaced: %+v", delta)
	}
}
func TestTeamContextHintDoesNotAdvanceUnreadCursor(t *testing.T) {
	key := sourceSession{"owner", "project", "chat"}
	defer sourceSessions.Delete(key)
	recordSourceRead(key, "team", `{"version":12}`)
	hint := func(n uint64) string { x, _ := sourceSessions.Load(key); return sourceNotice(key, x.(sourceCursor), n) }
	if hint(12) != "" || !strings.Contains(hint(13), "context_since=12") || hint(13) != "" || !strings.Contains(hint(14), "context_since=12") {
		t.Fatal("lost or repeated unread changes")
	}
	recordSourceRead(key, "team", `{"version":14}`)
	if hint(14) != "" {
		t.Fatal("already current")
	}
}

func TestTeamContextGitHubSkipsLocalAndForeignOrigins(t *testing.T) {
	sources := teamGitHubSources([]string{"Example/App", "local/clone", "gitlab.com/example/app", "../bad"}, []string{
		"https://github.com/example/app/issues", "https://github.com/Example/Docs/issues/",
		"https://github.com.example.org/example/another/issues", "https://github.com/example/%2e%2e/issues", "https://linear.app/example/issue",
	})
	if len(sources) != 2 || sources[0].URL != "https://github.com/example/app" || sources[1].URL != "https://github.com/example/docs" {
		t.Fatalf("wrong GitHub references: %+v", sources)
	}
}

// #8859: a Team can attach one optional GitHub Knowledge Base repo (team_brain_repo),
// clear it with "", and rejects legacy team_brain/source_path writes.
func TestTeamContextGitHubBrainRepoAndGuide(t *testing.T) {
	var b teamSourceBook
	save := func(args map[string]any) error {
		args["context_version"] = float64(b.Version)
		return b.change("context_save", args)
	}
	if err := save(map[string]any{"source_title": "Decisions", "source_url": "https://docs.google.com/document/d/example/edit", "source_purpose": "Launch"}); err != nil {
		t.Fatal(err)
	}
	if err := save(map[string]any{"team_brain_repo": "https://github.com/acme/team-docs"}); err != nil {
		t.Fatalf("save team_brain_repo: %v", err)
	}
	if b.TeamBrainRepo != "acme/team-docs" {
		t.Fatalf("expected normalized team_brain_repo acme/team-docs, got %q", b.TeamBrainRepo)
	}
	if err := save(map[string]any{"team_brain_repo": "not a valid repo"}); err == nil {
		t.Fatal("expected invalid repo slug to be rejected")
	}
	if err := save(map[string]any{"team_brain": true, "source_path": "Shared/Teams/other"}); err == nil {
		t.Fatal("expected legacy team_brain save to be rejected")
	}
	guide := teamBrainGuide(b.TeamBrainRepo, nil)
	if !strings.Contains(guide, "acme/team-docs") || !strings.Contains(guide, "brain_search") || !strings.Contains(guide, "GitHub pull request") {
		t.Fatalf("unexpected teamBrainGuide: %q", guide)
	}
	// Clearing team_brain_repo with "" removes it cleanly.
	if err := save(map[string]any{"team_brain_repo": ""}); err != nil {
		t.Fatalf("clear team_brain_repo: %v", err)
	}
	if b.TeamBrainRepo != "" {
		t.Fatalf("expected cleared team_brain_repo, got %q", b.TeamBrainRepo)
	}
	if teamBrainGuide("", nil) != "" {
		t.Fatal("expected empty guide when neither team repo nor org repos exist")
	}
	orgOnlyGuide := teamBrainGuide("", []orgBrainRepo{{Repo: "acme/handbook", Access: orgBrainAccessEveryone}})
	if !strings.Contains(orgOnlyGuide, "brain_search") || !strings.Contains(orgOnlyGuide, "never silently write") {
		t.Fatalf("unexpected org-only guide: %q", orgOnlyGuide)
	}
}

func TestRemoteTeamBrainRepoCache(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	if got := cachedRemoteTeamBrainRepo("proj-1"); got != "" {
		t.Fatalf("expected empty cache initially, got %q", got)
	}
	cacheRemoteTeamBrainRepo("proj-1", "https://github.com/acme/team-brain")
	if got := cachedRemoteTeamBrainRepo("proj-1"); got != "acme/team-brain" {
		t.Fatalf("expected normalized cached repo acme/team-brain, got %q", got)
	}
	if got := teamBrainRepoForProject("proj-1"); got != "acme/team-brain" {
		t.Fatalf("expected teamBrainRepoForProject to read cached remote repo, got %q", got)
	}
	cacheRemoteTeamBrainRepo("proj-1", "")
	if got := cachedRemoteTeamBrainRepo("proj-1"); got != "" {
		t.Fatalf("expected cleared cache, got %q", got)
	}
}
