package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	loggerv2 "github.com/manishiitg/mcpagent/logger/v2"

	"github.com/manishiitg/coding-agent-loop/agent_go/cmd/server/services"
)

func TestContinueOnlineHomeConnectorLiveVerification(t *testing.T) {
	prevTools, prevHome := continueCheckFetchServerTools, continueCheckHomeVault
	t.Cleanup(func() {
		continueCheckFetchServerTools = prevTools
		continueCheckHomeVault = prevHome
	})

	homeConn := desktopConnection{
		ID:     "conn-company",
		Name:   "Example Cloud",
		Server: "https://cloud.example.com",
		Token:  "tok",
		User:   UserInfo{ID: "u-owner"},
	}
	continueCheckHomeVault = func(context.Context, string) (desktopConnection, bool) {
		return homeConn, true
	}

	app := onlineAppItem{
		name:          "Slack",
		vaultID:       serverVaultName(homeConn.ID, "c-slack"),
		homeConnector: "c-slack",
	}
	plan := &continueOnlinePlan{
		ProjectID: "proj-online",
		Server:    "Example Cloud",
		conn:      homeConn,
	}

	// 1. Live server tools confirm connector active and owned -> verified.
	continueCheckFetchServerTools = func(context.Context, string, desktopConnection) ([]vaultRuntimeServer, error) {
		return []vaultRuntimeServer{{ID: "c-slack", Provider: "slack", Own: true}}, nil
	}
	saved, failed, signIn := (&StreamingAPI{}).continueOnlineCarryApps(context.Background(), "owner", plan, []onlineAppItem{app})
	if saved != 1 || len(failed) != 0 || len(signIn) != 0 {
		t.Fatalf("healthy homeConnector: saved=%d failed=%v signIn=%v, want 1/0/0", saved, failed, signIn)
	}

	// 2. Connector revoked or disconnected on server (missing from live tools) -> must NOT silently count ready.
	continueCheckFetchServerTools = func(context.Context, string, desktopConnection) ([]vaultRuntimeServer, error) {
		return []vaultRuntimeServer{{ID: "c-other", Provider: "linear", Own: true}}, nil
	}
	saved, failed, signIn = (&StreamingAPI{}).continueOnlineCarryApps(context.Background(), "owner", plan, []onlineAppItem{app})
	if saved != 0 || len(failed) != 1 || !strings.Contains(failed[0], "disconnected or revoked") {
		t.Fatalf("revoked homeConnector: saved=%d failed=%v signIn=%v", saved, failed, signIn)
	}

	// 3. Server Vault unreachable -> fails closed with actionable reason.
	continueCheckFetchServerTools = func(context.Context, string, desktopConnection) ([]vaultRuntimeServer, error) {
		return nil, errors.New("unreachable")
	}
	saved, failed, _ = (&StreamingAPI{}).continueOnlineCarryApps(context.Background(), "owner", plan, []onlineAppItem{app})
	if saved != 0 || len(failed) != 1 || !strings.Contains(failed[0], "could not verify your Vault") {
		t.Fatalf("unreachable homeConnector: saved=%d failed=%v", saved, failed)
	}

	// 4. Destination signed in as a different account -> refused.
	diffAcct := *plan
	diffAcct.conn.User.ID = "u-other"
	saved, failed, _ = (&StreamingAPI{}).continueOnlineCarryApps(context.Background(), "owner", &diffAcct, []onlineAppItem{app})
	if saved != 0 || len(failed) != 1 || !strings.Contains(failed[0], "different account") {
		t.Fatalf("different account homeConnector: saved=%d failed=%v", saved, failed)
	}
}

func TestContinueOnlineAppConflictVerifiesDestinationInventory(t *testing.T) {
	prevMove, prevDest := continueOnlineMoveSignIn, continueCheckDestResources
	t.Cleanup(func() {
		continueOnlineMoveSignIn = prevMove
		continueCheckDestResources = prevDest
	})
	continueOnlineMoveSignIn = func(*StreamingAPI, context.Context, string, string, string) (vaultPlaceOutcome, error) {
		return vaultPlaceOutcome{}, errors.New("move_declined")
	}

	const secretCred = "sk_live_super_secret_app_token_98765"
	var replyStatus int
	var replyBody string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(replyStatus)
		_, _ = w.Write([]byte(replyBody))
	}))
	t.Cleanup(ts.Close)

	plan := &continueOnlinePlan{
		ProjectID: "proj-online",
		conn:      desktopConnection{ID: "conn-1", Server: ts.URL, Token: "tok"},
	}

	// 1. OAuth app 409 Conflict when destination Project Vault does NOT have it active -> needs sign-in (NOT ready!).
	replyStatus = http.StatusConflict
	replyBody = `{"error":"Notion is already in this project."}`
	continueCheckDestResources = func(context.Context, string, desktopConnection, string) *destinationResources {
		return &destinationResources{VaultKnown: true, Providers: []string{"linear"}}
	}
	notion := onlineAppItem{
		name:    "Notion",
		vaultID: "c-notion",
		in:      vaultMoveRequest{Label: "Notion", OAuthServer: "notion", UpstreamURL: "https://mcp.example.com/notion"},
	}
	saved, failed, signIn := (&StreamingAPI{}).continueOnlineCarryApps(context.Background(), "owner", plan, []onlineAppItem{notion})
	if saved != 1 || len(failed) != 0 || len(signIn) != 1 || signIn[0] != "Notion" {
		t.Fatalf("oauth 409 inactive: saved=%d failed=%v signIn=%v, want signIn=[Notion]", saved, failed, signIn)
	}

	// 2. OAuth app 409 Conflict when destination inventory is unavailable -> fails closed with actionable reason.
	continueCheckDestResources = func(context.Context, string, desktopConnection, string) *destinationResources {
		return nil
	}
	saved, failed, signIn = (&StreamingAPI{}).continueOnlineCarryApps(context.Background(), "owner", plan, []onlineAppItem{notion})
	if saved != 0 || len(failed) != 1 || !strings.Contains(failed[0], "status could not be verified") || len(signIn) != 0 {
		t.Fatalf("oauth 409 unverified: saved=%d failed=%v signIn=%v", saved, failed, signIn)
	}

	// 3. Key app 409 Conflict when destination inventory confirms active -> verified connected.
	jam := onlineAppItem{
		name:    "Jam",
		vaultID: "c-jam",
		in:      vaultMoveRequest{Label: "Jam", Provider: "jam", Credential: secretCred, UpstreamURL: "https://mcp.example.com/jam"},
	}
	continueCheckDestResources = func(context.Context, string, desktopConnection, string) *destinationResources {
		return &destinationResources{VaultKnown: true, Providers: []string{"jam"}}
	}
	saved, failed, signIn = (&StreamingAPI{}).continueOnlineCarryApps(context.Background(), "owner", plan, []onlineAppItem{jam})
	if saved != 1 || len(failed) != 0 || len(signIn) != 0 {
		t.Fatalf("key app 409 verified: saved=%d failed=%v signIn=%v", saved, failed, signIn)
	}

	// 4. Key app 409 Conflict when destination inventory shows it missing/disconnected -> fails with actionable reason.
	continueCheckDestResources = func(context.Context, string, desktopConnection, string) *destinationResources {
		return &destinationResources{VaultKnown: true, Providers: []string{}}
	}
	saved, failed, _ = (&StreamingAPI{}).continueOnlineCarryApps(context.Background(), "owner", plan, []onlineAppItem{jam})
	if saved != 0 || len(failed) != 1 || !strings.Contains(failed[0], "disconnected or needs attention") {
		t.Fatalf("key app 409 unhealthy: saved=%d failed=%v", saved, failed)
	}

	// 5. Key app failure with arbitrary provider payload -> bounded known message only (never echoes raw error or secret).
	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	replyStatus = http.StatusInternalServerError
	replyBody = `{"error":"raw provider dump ` + secretCred + ` internal_host_10_0_0_9"}`
	saved, failed, _ = (&StreamingAPI{}).continueOnlineCarryApps(context.Background(), "owner", plan, []onlineAppItem{jam})
	if saved != 0 || len(failed) != 1 || !strings.Contains(failed[0], "could not connect this app at the destination") {
		t.Fatalf("expected bounded fallback message, got saved=%d failed=%v", saved, failed)
	}
	if strings.Contains(failed[0], secretCred) || strings.Contains(failed[0], "internal_host_10_0_0_9") ||
		strings.Contains(logBuf.String(), secretCred) || strings.Contains(logBuf.String(), "internal_host_10_0_0_9") {
		t.Fatalf("raw provider error leaked: failed=%v logs=%s", failed, logBuf.String())
	}
}

func TestContinueOnlineCarryKeysActionableErrorsWithoutValues(t *testing.T) {
	prevDest := continueCheckDestResources
	t.Cleanup(func() { continueCheckDestResources = prevDest })

	const secretVal = "ghp_superSecretKeyValue_555444"
	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	// Destination returns conflict error containing the secret value.
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"secret already exists: ` + secretVal + `"}`))
	}))
	t.Cleanup(ts.Close)

	continueCheckDestResources = func(context.Context, string, desktopConnection, string) *destinationResources {
		return &destinationResources{VaultKnown: true, Keys: []string{"EXISTING_KEY"}}
	}
	plan := &continueOnlinePlan{
		ProjectID: "proj-online",
		conn:      desktopConnection{ID: "conn-1", Server: ts.URL, Token: "tok"},
	}
	items := []onlineKeyItem{
		{kind: "secret", name: "EXISTING_KEY", value: "ignored"},
		{kind: "secret", name: "CONFLICT_KEY", value: secretVal},
	}
	saved, failed := (&StreamingAPI{}).continueOnlineCarryKeys(context.Background(), "owner", plan, items)
	if saved != 1 || len(failed) != 1 {
		t.Fatalf("saved=%d failed=%v, want 1 and 1 failure", saved, failed)
	}
	if !strings.Contains(failed[0], "CONFLICT_KEY") || !strings.Contains(failed[0], "already exists") {
		t.Fatalf("expected actionable conflict reason, got %q", failed[0])
	}
	if strings.Contains(failed[0], secretVal) || strings.Contains(logBuf.String(), secretVal) {
		t.Fatalf("secret value leaked into failed=%q or logs=%s", failed[0], logBuf.String())
	}

	// Unknown Vault error must map to a bounded known message, never echoing raw err.Error().
	rawErrTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"raw vault trace ` + secretVal + ` internal_detail_xyz"}`))
	}))
	t.Cleanup(rawErrTS.Close)
	rawPlan := &continueOnlinePlan{
		ProjectID: "proj-online",
		conn:      desktopConnection{ID: "conn-1", Server: rawErrTS.URL, Token: "tok"},
	}
	logBuf.Reset()
	saved, failed = (&StreamingAPI{}).continueOnlineCarryKeys(context.Background(), "owner", rawPlan, []onlineKeyItem{
		{kind: "secret", name: "OTHER_KEY", value: secretVal},
	})
	if saved != 0 || len(failed) != 1 || !strings.Contains(failed[0], "could not save key in destination Vault") {
		t.Fatalf("expected bounded key fallback, got saved=%d failed=%v", saved, failed)
	}
	if strings.Contains(failed[0], "internal_detail_xyz") || strings.Contains(failed[0], secretVal) ||
		strings.Contains(logBuf.String(), "internal_detail_xyz") || strings.Contains(logBuf.String(), secretVal) {
		t.Fatalf("raw vault error leaked: failed=%v logs=%s", failed, logBuf.String())
	}
}

func TestContinueOnlineGoogleTransferVerification(t *testing.T) {
	prevGoogle, prevID, prevExport := continueCheckGoogleAccount, googleCarryClientID, googleCarryExport
	t.Cleanup(func() {
		continueCheckGoogleAccount = prevGoogle
		googleCarryClientID = prevID
		googleCarryExport = prevExport
	})

	googleCarryClientID = func(string) (string, error) { return "client-1", nil }
	googleCarryExport = func(context.Context, *services.GmailService, string) (string, error) { return "refresh-tok", nil }

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"g-srv-1","default_set":true}`))
	}))
	t.Cleanup(ts.Close)

	plan := &continueOnlinePlan{
		macRoot:   "Crew/team",
		ProjectID: "proj-online",
		conn:      desktopConnection{ID: "conn-1", Server: ts.URL, Token: "tok"},
	}
	row := &transferChoice{kind: "google", ref: "g-1", Label: "Google Apps", Selected: true}

	// 1. Disconnected Google account on Mac must NOT carry or report Ready.
	continueCheckGoogleAccount = func(string, string) (*services.GmailService, services.GmailConnection, bool) {
		return nil, services.GmailConnection{
			ID: "g-1", Personal: true, Enabled: true, Status: "needs_reauth",
			Email: "owner@example.com", ClientName: "mac-client", AuthBackend: "gog",
		}, true
	}
	check := &continueConnectionCheck{
		ctx: context.Background(), userID: "owner", plan: plan,
		srcInv: projectVaultInventory{Vaults: []projectVaultGroup{{Items: []projectVaultItem{
			{ID: "g-1", Kind: "google", Status: "needs_attention", Selected: true},
		}}}},
	}
	if ok, line := (&StreamingAPI{}).verifyGoogleTransfer(context.Background(), "owner", plan, row, check); ok || !strings.Contains(line, "disconnected") {
		t.Fatalf("disconnected google: ok=%v line=%q", ok, line)
	}

	// 2. Switched / detached Google account since review -> refused (preserves exact account identity).
	continueCheckGoogleAccount = func(string, string) (*services.GmailService, services.GmailConnection, bool) {
		return nil, services.GmailConnection{
			ID: "g-other", Personal: true, Enabled: true, Status: services.GmailConnectionConnected,
			Email: "other@example.com", ClientName: "mac-client", AuthBackend: "gog",
		}, true
	}
	if ok, line := (&StreamingAPI{}).verifyGoogleTransfer(context.Background(), "owner", plan, row, check); ok || !strings.Contains(line, "changed or was detached") {
		t.Fatalf("switched google: ok=%v line=%q", ok, line)
	}

	// 3. Connected matching Google account -> carries and verifies OK.
	continueCheckGoogleAccount = func(string, string) (*services.GmailService, services.GmailConnection, bool) {
		return nil, services.GmailConnection{
			ID: "g-1", Personal: true, Enabled: true, Status: services.GmailConnectionConnected,
			Email: "owner@example.com", ClientName: "mac-client", AuthBackend: "gog",
		}, true
	}
	check.srcInv = projectVaultInventory{Vaults: []projectVaultGroup{{Items: []projectVaultItem{
		{ID: "g-1", Kind: "google", Status: "connected", Selected: true},
	}}}}
	if ok, line := (&StreamingAPI{}).verifyGoogleTransfer(context.Background(), "owner", plan, row, check); !ok || line != googleCarryWorks {
		t.Fatalf("connected matching google: ok=%v line=%q", ok, line)
	}
}

func TestImportAndVerifyMachineGoogleRefusesWhenProjectGoogleTurnedOff(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GMAIL_OAUTH_CLIENTS_DIR", t.TempDir())
	t.Setenv("GMAIL_OAUTH_TOKEN_DIR", t.TempDir())
	t.Setenv("GOG_HOME", t.TempDir())
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("DEFAULT_USER_ID", "owner")
	t.Cleanup(services.SetGogClientStore(services.StoreGogClientForTest))

	prevSvc := services.GetGmailService()
	services.SetGmailService(nil)
	t.Cleanup(func() { services.SetGmailService(prevSvc) })
	svc, err := ensureGmailService()
	if err != nil {
		t.Fatal(err)
	}
	// Seed an already-connected personal Google account globally, then turn personal Google OFF for this project.
	if err := svc.UpdateConfig(context.Background(), func(cfg *services.GmailConfig) (bool, error) {
		cfg.Connections = append(cfg.Connections, services.GmailConnection{
			ID: "g-existing", Personal: true, OwnerID: "owner", Enabled: true,
			Status: services.GmailConnectionConnected, Email: "owner@example.com", AuthBackend: "gog",
		})
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetPersonalProjectOff(context.Background(), "owner", personalConnectionItemRoot("owner", externalCommandCrewRoot), true); err != nil {
		t.Fatal(err)
	}

	body, _ := json.Marshal(googleImportRequest{
		Email:        "owner@example.com",
		ClientID:     "client-1",
		RefreshToken: "refresh-token-1",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/agent-destinations/team/setup/google", bytes.NewReader(body))
	req = mux.SetURLVars(req, map[string]string{"project": "team", "provider": "google"})
	req = req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: "owner", Username: "owner"}))
	rec := httptest.NewRecorder()
	f.api.logger = loggerv2.NewNoop()
	f.api.importAndVerifyMachineGoogle(rec, req, "team", "owner", externalCommandCrewRoot)

	if rec.Code != http.StatusConflict {
		t.Fatalf("turned-off dev box google status = %d %s, want 409", rec.Code, rec.Body.String())
	}
	var ans googleImportAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &ans); err != nil || ans.Reason != "project_google_unverified" || !ans.NeedsSignIn {
		t.Fatalf("unexpected answer = %+v err=%v", ans, err)
	}
}

func TestContinueOnlineVerifyAdditionalAndUnsupportedConnections(t *testing.T) {
	prevTools, prevOwn, prevDest, prevHome := continueCheckFetchServerTools, continueCheckFetchServerOwn, continueCheckDestResources, continueCheckHomeVault
	t.Cleanup(func() {
		continueCheckFetchServerTools = prevTools
		continueCheckFetchServerOwn = prevOwn
		continueCheckDestResources = prevDest
		continueCheckHomeVault = prevHome
	})

	conn := desktopConnection{ID: "conn-11112222", Name: "Example Cloud", Server: "https://cloud.example.com", User: UserInfo{ID: "u-owner"}}
	continueCheckHomeVault = func(context.Context, string) (desktopConnection, bool) { return conn, true }

	plan := &continueOnlinePlan{
		macProject: "team",
		ProjectID:  "proj-online",
		Server:     "Example Cloud",
		conn:       conn,
		Review: []*transferChoice{
			// Explicitly unchecked by user -> must NOT fail transfer.
			{ID: "r-unchecked", Group: transferSecrets, kind: "key", ref: "OPTED_OUT_KEY", Label: "OPTED_OUT_KEY", Selected: false},
			// Unsupported required connection surfaced as Unavailable -> must fail transfer.
			{ID: "r-unavail", Group: transferApps, kind: "app", ref: "c-custom", Label: "Custom OAuth App", Detail: "Custom sign-in not portable", Selected: false, Unavailable: true},
		},
	}

	// Case 1: Missing/disconnected/revoked/unsupported items all produce specific actionable reasons.
	continueCheckDestResources = func(context.Context, string, desktopConnection, string) *destinationResources {
		return &destinationResources{VaultKnown: true, Keys: []string{}, Providers: []string{}}
	}
	continueCheckFetchServerTools = func(context.Context, string, desktopConnection) ([]vaultRuntimeServer, error) {
		return []vaultRuntimeServer{}, nil
	}
	continueCheckFetchServerOwn = func(context.Context, string, desktopConnection) macOwnVaultEntry {
		return macOwnVaultEntry{own: macOwnVault{Keys: []string{"OTHER_KEY"}}, ok: true}
	}

	check := &continueConnectionCheck{
		ctx: context.Background(), userID: "owner", plan: plan,
		srcInv: projectVaultInventory{Vaults: []projectVaultGroup{{Items: []projectVaultItem{
			{ID: "OPTED_OUT_KEY", Name: "OPTED_OUT_KEY", Kind: "shared_secret", Status: "stored", Selected: true, Location: "mac"},
			{ID: "REVOKED_HOME_KEY", Name: "REVOKED_HOME_KEY", Kind: "shared_secret", Status: "stored", Selected: true, Location: "server", Everywhere: true},
			{ID: "c-broken-mcp", Name: "Broken Linear", Provider: "linear", Kind: "mcp", Status: "needs_attention", Selected: true, Location: "mac"},
			{ID: serverVaultName("conn-11112222", "c-deadbeef"), Name: "Revoked Org MCP", Provider: "jira", Kind: "mcp", Status: "connected", Selected: true, Location: "server"},
			{ID: "slack-native-1", Name: "Workspace Slack", Provider: "Slack", Kind: "slack", Status: "connected", Selected: true, Location: "mac"},
			{ID: "g-company-1", Name: "Company Google", Provider: "Google", Kind: "google", Status: "connected", Selected: true, Location: "server"},
			{ID: "c-custom", Name: "Custom OAuth App", Provider: "custom", Kind: "mcp", Status: "connected", Selected: true, Location: "mac"},
		}}}},
	}
	problems := (&StreamingAPI{}).verifyAdditionalConnections(context.Background(), "owner", plan, check)
	joined := strings.Join(problems, "\n")
	for _, want := range []string{
		"REVOKED_HOME_KEY",
		"missing or revoked",
		"Broken Linear",
		"disconnected or needs attention",
		"Revoked Org MCP",
		"Workspace Slack",
		"Company Google",
		"Custom OAuth App",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing expected problem %q in:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "OPTED_OUT_KEY") {
		t.Fatalf("explicitly unchecked item should not be flagged:\n%s", joined)
	}

	// Case 2: Ready case when existing server key, server MCP, and Slack are all verified active at destination.
	readyPlan := &continueOnlinePlan{macProject: "team", ProjectID: "proj-online", Server: "Example Cloud", conn: conn}
	continueCheckDestResources = func(context.Context, string, desktopConnection, string) *destinationResources {
		return &destinationResources{VaultKnown: true, Keys: []string{"EXISTING_PROJ_KEY"}, Providers: []string{"slack"}}
	}
	continueCheckFetchServerTools = func(context.Context, string, desktopConnection) ([]vaultRuntimeServer, error) {
		return []vaultRuntimeServer{{ID: "c-11223344", Provider: "jira", Own: false}}, nil
	}
	continueCheckFetchServerOwn = func(context.Context, string, desktopConnection) macOwnVaultEntry {
		return macOwnVaultEntry{own: macOwnVault{Keys: []string{"HOME_OK_KEY"}}, ok: true}
	}
	readyCheck := &continueConnectionCheck{
		ctx: context.Background(), userID: "owner", plan: readyPlan,
		srcInv: projectVaultInventory{Vaults: []projectVaultGroup{{Items: []projectVaultItem{
			{ID: "HOME_OK_KEY", Name: "HOME_OK_KEY", Kind: "shared_secret", Status: "stored", Selected: true, Location: "server", Everywhere: true},
			{ID: "EXISTING_PROJ_KEY", Name: "EXISTING_PROJ_KEY", Kind: "shared_secret", Status: "stored", Selected: true, Location: "mac"},
			{ID: serverVaultName("conn-11112222", "c-11223344"), Name: "Live Org Jira", Provider: "jira", Kind: "mcp", Status: "connected", Selected: true, Location: "server"},
			{ID: "slack-native-1", Name: "Workspace Slack", Provider: "Slack", Kind: "slack", Status: "connected", Selected: true, Location: "mac"},
		}}}},
	}
	if problems := (&StreamingAPI{}).verifyAdditionalConnections(context.Background(), "owner", readyPlan, readyCheck); len(problems) != 0 {
		t.Fatalf("ready connections had unexpected problems: %v", problems)
	}
}

func TestContinueOnlineConnectionFailureBlocksReadyAndTeamAccess(t *testing.T) {
	key := continueOnlineCardKey("owner", "sess-conn-block")
	t.Cleanup(func() {
		continueOnlineCards.Lock()
		delete(continueOnlineCards.plans, key)
		continueOnlineCards.Unlock()
	})

	p := &continueOnlinePlan{
		macProject:      "team",
		ProjectID:       "proj-online",
		Status:          "moved",
		setupIncomplete: true,
		access:          &continuedSelection{},
		accessReceipt:   "receipt-should-not-apply",
		Steps: []continueOnlineStep{
			{State: "failed", Text: "Checking Google Apps: disconnected on this Mac"},
		},
		Done: &continueOnlineDone{
			Project:    "proj-online",
			ChatID:     "tab-1",
			SetupState: "checking",
		},
	}
	continueOnlineCards.Lock()
	continueOnlineCards.plans[key] = p
	continueOnlineCards.Unlock()

	// Even if the online agent tries to report "ready", setupIncomplete forces "missing".
	if err := recordContinueSetup("owner", "sess-conn-block", "team", "proj-online", "tab-1", "ready"); err != nil {
		t.Fatalf("recordContinueSetup: %v", err)
	}
	if p.Done.SetupState != "missing" {
		t.Fatalf("SetupState = %q, want missing when setupIncomplete", p.Done.SetupState)
	}

	// Team access must NOT be granted.
	res := (&StreamingAPI{}).finishContinuationReview(context.Background(), "owner", "sess-conn-block", "team", "proj-online", "tab-1")
	if res["setup_state"] != "missing" || res["failed"] != 1 || p.accessReceipt != "" {
		t.Fatalf("finishContinuationReview = %+v receipt=%q, want missing + failed=1 + cleared receipt", res, p.accessReceipt)
	}
}

func TestContinueInstallHomeConnectorAndKeyVerification(t *testing.T) {
	prevTools := continueCheckFetchServerTools
	t.Cleanup(func() { continueCheckFetchServerTools = prevTools })

	home := desktopConnection{ID: "conn-11112222", Server: "https://cloud.example.com", User: UserInfo{ID: "u-owner"}}

	// 1. Revoked connector on home server is rejected before touching dev box selection.
	continueCheckFetchServerTools = func(context.Context, string, desktopConnection) ([]vaultRuntimeServer, error) {
		return []vaultRuntimeServer{{ID: "c-11223344", Own: true}}, nil
	}
	ok, reason, msg := (&StreamingAPI{}).useHomeConnectorDetail(context.Background(), "owner", "Crew/team", home, "c-deadbeef")
	if ok || reason != "connector_disconnected" || !strings.Contains(msg, "disconnected or revoked") {
		t.Fatalf("revoked connector: ok=%v reason=%q msg=%q", ok, reason, msg)
	}

	// 2. Unreachable home server is rejected with specific reason.
	continueCheckFetchServerTools = func(context.Context, string, desktopConnection) ([]vaultRuntimeServer, error) {
		return nil, errors.New("unreachable")
	}
	ok, reason, msg = (&StreamingAPI{}).useHomeConnectorDetail(context.Background(), "owner", "Crew/team", home, "c-aabbccdd")
	if ok || reason != "home_vault_unreachable" || !strings.Contains(msg, "Could not reach") {
		t.Fatalf("unreachable home vault: ok=%v reason=%q msg=%q", ok, reason, msg)
	}

	// 3. Invalid key name/empty value rejected cleanly without leaking values.
	ok, reason, _ = (&StreamingAPI{}).installMachineKeyDetail(context.Background(), "owner", "Crew/team", "BAD-NAME!", "secret-val")
	if ok || reason != "key_invalid" {
		t.Fatalf("invalid key: ok=%v reason=%q", ok, reason)
	}
}
