package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/mcpagent/agent/codeexec"
	loggerv2 "github.com/manishiitg/mcpagent/logger/v2"
)

type serverCrewVaultTestFixture struct {
	api         *StreamingAPI
	registry    *projectOwnerRegistry
	projectID   string
	crewFolder  string
	crewRoot    string
	crewVault   string
	secretToken string
	ws          *mockWorkspaceAPI

	mu               sync.Mutex
	crewVaultApps    []map[string]any
	crewVaultSecrets []string
	runtimeServers   map[string][]vaultRuntimeServer // key: actor + "|" + crewVaultHeader
	runtimeSecrets   map[string][]string             // key: actor + "|" + crewVaultHeader
	personalApps     map[string][]map[string]any     // actor -> personal vault connections
	crewVaultSyncs   [][]string                      // owners lists POSTed to /api/admin/crew-vaults
	mcpCalls         []struct{ Actor, Connector, CrewVault string }
}

func newServerCrewVaultTestFixture(t *testing.T) *serverCrewVaultTestFixture {
	t.Helper()
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("CAPLAYER_SERVICE_TOKEN_FILE", "")
	token := strings.Repeat("v", 32)
	t.Setenv("CAPLAYER_SERVICE_TOKEN", token)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","role":"member","products":["work"]},{"id":"ann","username":"ann","role":"member","products":["work"]},{"id":"cara","username":"cara","role":"member","products":["work"]},{"id":"zed","username":"zed","role":"member","products":["work"]}]}`)

	const (
		projectID  = "srv-proj-1"
		crewFolder = "srv-proj-1"
		crewRoot   = "Crew/srv-proj-1"
	)
	crewVault := crewVaultID(projectID)

	registry := newTestRegistry(t)
	if err := registry.Register(projectOwnerRecord{
		Product:   "work",
		Folder:    crewFolder,
		ProjectID: projectID,
		OwnerID:   "owner",
		Shared:    true,
	}); err != nil {
		t.Fatal(err)
	}
	previousOwners := defaultProjectOwnersOverride
	defaultProjectOwnersOverride = registry
	t.Cleanup(func() {
		defaultProjectOwnersOverride = previousOwners
		forgetCrewVaultContents(projectID)
		crewVaultCache.Delete(projectID)
	})

	ws := &mockWorkspaceAPI{files: map[string]string{
		crewRoot + "/workflow.json": `{"schema_version":1,"id":"` + projectID + `","label":"Online Project","created_by":"owner","capabilities":{"selected_servers":[],"chosen_vault_apps_only":true}}`,
	}}
	wsSrv := httptest.NewServer(ws)
	t.Cleanup(wsSrv.Close)
	t.Setenv("WORKSPACE_API_URL", wsSrv.URL)

	f := &serverCrewVaultTestFixture{
		api: &StreamingAPI{
			eventStore:              events.NewEventStore(32),
			logger:                  loggerv2.NewNoop(),
			sessionWorkspaceFolders: map[string]string{},
		},
		registry:       registry,
		projectID:      projectID,
		crewFolder:     crewFolder,
		crewRoot:       crewRoot,
		crewVault:      crewVault,
		secretToken:    token,
		ws:             ws,
		runtimeServers: map[string][]vaultRuntimeServer{},
		runtimeSecrets: map[string][]string{},
		personalApps:   map[string][]map[string]any{},
	}

	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		actor := r.Header.Get("X-CapLayer-Actor")
		crewHdr := r.Header.Get("X-Vault-Crew-Vault")
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case r.URL.Path == "/api/vaults/"+crewVault && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"vault_id":     crewVault,
				"connections":  f.crewVaultApps,
				"secret_names": f.crewVaultSecrets,
			})
		case r.URL.Path == "/api/vaults" && r.Method == http.MethodGet:
			vaults := []any{}
			if conns := f.personalApps[actor]; len(conns) > 0 {
				vaults = append(vaults, map[string]any{
					"role":        "owner",
					"group":       map[string]any{"ID": "v-personal-" + actor, "Name": personalVaultName},
					"connections": conns,
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"vaults": vaults})
		case r.URL.Path == "/api/admin/runtime/servers" && r.Method == http.MethodGet:
			servers := f.runtimeServers[actor+"|"+crewHdr]
			if servers == nil {
				servers = []vaultRuntimeServer{}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"servers": servers, "groups": []any{}, "secrets": []any{}})
		case r.URL.Path == "/api/admin/runtime/secrets" && r.Method == http.MethodGet:
			names := f.runtimeSecrets[actor+"|"+crewHdr]
			rows := make([]map[string]string, 0, len(names))
			for _, n := range names {
				rows = append(rows, map[string]string{"name": n})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"secrets": rows})
		case r.URL.Path == "/api/admin/crew-vaults" && r.Method == http.MethodPost:
			var body struct {
				ProjectID string   `json:"project_id"`
				Owners    []string `json:"owners"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.crewVaultSyncs = append(f.crewVaultSyncs, append([]string(nil), body.Owners...))
			_ = json.NewEncoder(w).Encode(map[string]any{"id": crewVault, "created": false})
		case r.URL.Path == "/api/admin/runtime/mcp":
			f.mcpCalls = append(f.mcpCalls, struct{ Actor, Connector, CrewVault string }{
				Actor:     actor,
				Connector: r.Header.Get("X-Vault-Connector"),
				CrewVault: crewHdr,
			})
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"ok":true}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(gw.Close)
	t.Setenv("CAPLAYER_SERVICE_URL", gw.URL)

	managedGlobalsMu.Lock()
	prevGlobals := managedGlobals
	managedGlobals = map[string]string{}
	managedGlobalsMu.Unlock()
	t.Cleanup(func() {
		managedGlobalsMu.Lock()
		managedGlobals = prevGlobals
		managedGlobalsMu.Unlock()
	})

	// Mark the Crew vault cached with owner only so ensureCrewVaultForTurn doesn't try to POST /api/admin/crew-vaults unless owners change.
	crewVaultCache.Store(projectID, crewVaultCached{ID: crewVault, Owners: "owner"})
	return f
}

func (f *serverCrewVaultTestFixture) setSession(t *testing.T, sessionID, person, workspaceRoot string) {
	t.Helper()
	f.api.eventStore.SetSessionOwner(sessionID, person)
	f.api.sessionWorkspaceMu.Lock()
	f.api.sessionWorkspaceFolders[sessionID] = workspaceRoot
	f.api.sessionWorkspaceMu.Unlock()
	t.Cleanup(func() {
		f.api.sessionWorkspaceMu.Lock()
		delete(f.api.sessionWorkspaceFolders, sessionID)
		f.api.sessionWorkspaceMu.Unlock()
	})
}

func (f *serverCrewVaultTestFixture) callRuntimeMCP(token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/internal/vault/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"linear__list","arguments":{}}}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	f.api.handleVaultRuntimeMCP(rec, req)
	return rec
}

// Bug 1: A User of an online project can call the project vault's apps through handleVaultRuntimeMCP,
// while personal apps, foreign vaults, strangers, and removed Users remain strictly refused.
func TestServerCrewUserCanCallCrewVaultAppAndRefusalsEnforced(t *testing.T) {
	f := newServerCrewVaultTestFixture(t)
	if _, err := f.registry.AddUser("work", f.crewFolder, "cara"); err != nil {
		t.Fatal(err)
	}
	f.crewVaultApps = []map[string]any{
		{"id": "c-crew-linear", "label": "Project Linear", "provider": "linear", "status": "active"},
	}
	crewLinear := vaultRuntimeServer{
		ID:       "c-crew-linear",
		Label:    "Project Linear",
		Provider: "linear",
		Tools:    []vaultRuntimeTool{{Name: "linear__list", InputSchema: json.RawMessage(`{"type":"object"}`)}},
	}
	ownerPersonal := vaultRuntimeServer{
		ID:       "c-owner-personal",
		Label:    "Owner Personal Slack",
		Provider: "slack",
		Tools:    []vaultRuntimeTool{{Name: "slack__read", InputSchema: json.RawMessage(`{"type":"object"}`)}},
	}
	f.runtimeServers["owner|"+f.crewVault] = []vaultRuntimeServer{crewLinear, ownerPersonal}

	f.setSession(t, "cara-chat", "cara", f.crewRoot)
	f.setSession(t, "zed-chat", "zed", f.crewRoot)

	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)

	names, overrides, _, err := f.api.scopeAgentMCP(personContext("cara"), "cara-chat", []string{"none"}, nil)
	if err != nil {
		t.Fatalf("scopeAgentMCP(cara) failed: %v", err)
	}
	if len(names) != 1 || vaultSelectionName(names[0]) != "vault_c-crew-linear" {
		t.Fatalf("User got unexpected servers: %v", names)
	}
	rawToken := strings.TrimPrefix(overrides[names[0]].Server.Headers["Authorization"], "Bearer ")
	del, err := verifyVaultDelegation(f.secretToken, rawToken)
	if err != nil || del.Person != "owner" || del.CrewVault != f.crewVault || del.OwnApp || del.Session != "cara-chat" {
		t.Fatalf("unexpected Crew vault delegation for User: %+v err=%v", del, err)
	}

	// Valid User call to the project vault app must succeed (200) and forward X-Vault-Crew-Vault.
	if rec := f.callRuntimeMCP(rawToken); rec.Code != http.StatusOK {
		t.Fatalf("User call to Crew vault app failed: status=%d body=%q", rec.Code, rec.Body.String())
	}
	if len(f.mcpCalls) != 1 || f.mcpCalls[0].Actor != "owner" || f.mcpCalls[0].Connector != "c-crew-linear" || f.mcpCalls[0].CrewVault != f.crewVault {
		t.Fatalf("unexpected gateway MCP call: %+v", f.mcpCalls)
	}
	if !strings.Contains(logs.String(), "[VAULT_RUNTIME]") || !strings.Contains(logs.String(), "event=crew_vault_delegated") {
		t.Fatalf("expected structured crew_vault_delegated log, got:\n%s", logs.String())
	}

	// Owner's personal app with the CrewVault header must be refused (not in Crew vault).
	personalTok := signVaultDelegation(f.secretToken, vaultDelegation{
		Person: "owner", Connector: "c-owner-personal", Session: "cara-chat", CrewVault: f.crewVault,
		Expires: time.Now().Add(time.Hour).Unix(),
	})
	if rec := f.callRuntimeMCP(personalTok); rec.Code != http.StatusForbidden {
		t.Fatalf("owner personal app reached User session: status=%d body=%q", rec.Code, rec.Body.String())
	}

	// Wrong Crew vault ID must be refused.
	wrongVaultTok := signVaultDelegation(f.secretToken, vaultDelegation{
		Person: "owner", Connector: "c-crew-linear", Session: "cara-chat", CrewVault: crewVaultID("other-proj"),
		Expires: time.Now().Add(time.Hour).Unix(),
	})
	if rec := f.callRuntimeMCP(wrongVaultTok); rec.Code != http.StatusForbidden {
		t.Fatalf("wrong Crew vault token was allowed: status=%d body=%q", rec.Code, rec.Body.String())
	}

	// OwnApp token signed as owner must NEVER pass for cara's session.
	ownTok := signVaultDelegation(f.secretToken, vaultDelegation{
		Person: "owner", Connector: "c-owner-personal", Session: "cara-chat", OwnApp: true,
		Expires: time.Now().Add(time.Hour).Unix(),
	})
	if rec := f.callRuntimeMCP(ownTok); rec.Code != http.StatusForbidden {
		t.Fatalf("OwnApp token passed for wrong person: status=%d body=%q", rec.Code, rec.Body.String())
	}

	// Stranger's session must be refused even with the right Crew vault and main owner.
	strangerTok := signVaultDelegation(f.secretToken, vaultDelegation{
		Person: "owner", Connector: "c-crew-linear", Session: "zed-chat", CrewVault: f.crewVault,
		Expires: time.Now().Add(time.Hour).Unix(),
	})
	if rec := f.callRuntimeMCP(strangerTok); rec.Code != http.StatusForbidden {
		t.Fatalf("stranger session used Crew vault delegation: status=%d body=%q", rec.Code, rec.Body.String())
	}

	// Removing cara from Users must revoke her previously issued delegation token immediately.
	if _, err := f.registry.RemoveUser("work", f.crewFolder, "cara"); err != nil {
		t.Fatal(err)
	}
	if rec := f.callRuntimeMCP(rawToken); rec.Code != http.StatusForbidden {
		t.Fatalf("removed User kept Crew vault access: status=%d body=%q", rec.Code, rec.Body.String())
	}
	if len(f.mcpCalls) != 1 {
		t.Fatalf("refused calls reached gateway: count=%d", len(f.mcpCalls))
	}
}

// Bug 2: A server Crew's workflow (Workflow/<id>) resolves to its owning server Crew and reads
// secrets and apps from the Crew vault — never personal vault keys or personal chat apps.
func TestServerCrewWorkflowReadsCrewVaultSecretsAndApps(t *testing.T) {
	f := newServerCrewVaultTestFixture(t)
	if _, err := f.registry.AddUser("work", f.crewFolder, "cara"); err != nil {
		t.Fatal(err)
	}
	const wfRoot = "Workflow/wf-server-1"
	if err := registerCrewExecutable(crewExecutableBinding{
		ID:       "wf-server-1",
		CrewID:   f.projectID,
		CrewRoot: f.crewRoot,
		Root:     wfRoot,
		Kind:     "script",
	}); err != nil {
		t.Fatal(err)
	}
	if got := crewPanelProjectForPath(wfRoot); got != f.projectID {
		t.Fatalf("crewPanelProjectForPath(%q) = %q, want %q", wfRoot, got, f.projectID)
	}
	if got := crewPanelProjectForPath(wfRoot + "/runs/r1"); got != f.projectID {
		t.Fatalf("crewPanelProjectForPath(subpath) = %q, want %q", got, f.projectID)
	}
	if got := serverCrewForPath(wfRoot); got != f.projectID {
		t.Fatalf("serverCrewForPath(%q) = %q, want %q", wfRoot, got, f.projectID)
	}
	// Standalone Goal without a Crew executable binding stays empty.
	if got := serverCrewForPath("Workflow/standalone-goal"); got != "" {
		t.Fatalf("standalone Goal matched server Crew %q", got)
	}

	crewKey, err := vaultSecretName(f.crewVault, "CREW_API_KEY")
	if err != nil {
		t.Fatal(err)
	}
	personalKey, err := vaultSecretName("v-personal-owner", "OWNER_PERSONAL_KEY")
	if err != nil {
		t.Fatal(err)
	}
	f.crewVaultSecrets = []string{crewKey}
	f.runtimeSecrets["owner|"+f.crewVault] = []string{crewKey, personalKey}
	f.runtimeSecrets["owner|"] = []string{personalKey}
	managedGlobalsMu.Lock()
	managedGlobals[crewKey] = "crew-secret-val-999"
	managedGlobals[personalKey] = "owner-personal-val-888"
	managedGlobalsMu.Unlock()

	f.crewVaultApps = []map[string]any{
		{"id": "c-crew-linear", "label": "Project Linear", "provider": "linear", "status": "active"},
	}
	f.personalApps["owner"] = []map[string]any{
		{"id": "c-owner-personal", "label": "Owner Personal Notion", "provider": "notion", "status": "active"},
	}
	crewLinear := vaultRuntimeServer{
		ID:       "c-crew-linear",
		Label:    "Project Linear",
		Provider: "linear",
		Tools:    []vaultRuntimeTool{{Name: "linear__list", InputSchema: json.RawMessage(`{"type":"object"}`)}},
	}
	ownerPersonal := vaultRuntimeServer{
		ID:       "c-owner-personal",
		Label:    "Owner Personal Notion",
		Provider: "notion",
		Tools:    []vaultRuntimeTool{{Name: "notion__search", InputSchema: json.RawMessage(`{"type":"object"}`)}},
	}
	f.runtimeServers["owner|"+f.crewVault] = []vaultRuntimeServer{crewLinear, ownerPersonal}
	f.runtimeServers["owner|"] = []vaultRuntimeServer{ownerPersonal}

	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)

	wfSavedSelection := []string{personalKey}
	for _, actor := range []string{"owner", "cara"} {
		secrets, err := f.api.projectRunSecrets(context.Background(), actor, wfRoot, &wfSavedSelection)
		if err != nil {
			t.Fatalf("projectRunSecrets(%s, %s) failed: %v", actor, wfRoot, err)
		}
		if len(secrets) != 1 || secrets[0].Name != "CREW_API_KEY" || secrets[0].Value != "crew-secret-val-999" {
			t.Fatalf("projectRunSecrets(%s) = %+v, want ONLY CREW_API_KEY from Crew vault", actor, secrets)
		}
	}
	if strings.Contains(logs.String(), "crew-secret-val-999") || strings.Contains(logs.String(), "owner-personal-val-888") {
		t.Fatal("secret value leaked into server logs")
	}
	if !strings.Contains(logs.String(), "event=project_run_secrets") {
		t.Fatalf("missing structured project_run_secrets log:\n%s", logs.String())
	}

	// Workflow session apps come strictly from the Crew vault — no personal chat apps even for owner.
	f.setSession(t, "wf-run-1", "owner", wfRoot)
	markOwnChatTurn("wf-run-1", "owner", wfRoot, true)
	if ownChatTurnPerson("wf-run-1") != "" {
		t.Fatal("workflow root was marked as a personal chat turn")
	}
	names, _, _, err := f.api.scopeAgentMCP(personContext("owner"), "wf-run-1", nil, nil)
	if err != nil {
		t.Fatalf("scopeAgentMCP(workflow) failed: %v", err)
	}
	if len(names) != 1 || vaultSelectionName(names[0]) != "vault_c-crew-linear" {
		t.Fatalf("workflow session got unexpected servers: %v", names)
	}

	// Workflow page Apps view (crewWorkflowApps) reports only Crew vault apps, not owner's personal apps.
	apps := f.api.crewWorkflowApps(context.Background(), "owner", wfRoot, WorkflowCapabilities{})
	if len(apps) != 1 || apps[0].Name != "Project Linear" || !apps[0].Ready {
		t.Fatalf("crewWorkflowApps = %+v, want ONLY Project Linear (Ready=true)", apps)
	}

	// Bridge-resolved MCP call from a workflow session (User cara) must resolve Crew vault app via main owner and pass handleVaultRuntimeMCP.
	f.ws.files[wfRoot+"/code/script.json"] = `{"id":"wf-server-1","name":"WF","outputs":["result.json"]}`
	f.setSession(t, "wf-cara-1", "cara", wfRoot)
	resolved, err := f.api.resolveMCPServer(personContext("cara"), "wf-cara-1", "vault_c-crew-linear", "linear__list")
	if err != nil || resolved == nil {
		t.Fatalf("resolveMCPServer(workflow, cara) failed: %v", err)
	}
	wfTok := strings.TrimPrefix(resolved.Config.Headers["Authorization"], "Bearer ")
	if rec := f.callRuntimeMCP(wfTok); rec.Code != http.StatusOK {
		t.Fatalf("User workflow bridge call to Crew vault app failed: status=%d body=%q", rec.Code, rec.Body.String())
	}
	// Bridge-resolved call to owner's personal app from workflow session must be refused.
	if _, err := f.api.resolveMCPServer(personContext("owner"), "wf-run-1", "vault_c-owner-personal", "notion__search"); err == nil {
		t.Fatal("workflow bridge resolved owner personal app")
	}
}

// Bug 3: A 0-tool Crew vault app must never fall back to an owner's/co-owner's personal app
// of the same provider without OwnApp gating, and must never reach schedules, workflows, or non-typed turns.
func TestServerCrewZeroToolAppNeverFallsBackToPersonalApp(t *testing.T) {
	f := newServerCrewVaultTestFixture(t)
	f.crewVaultApps = []map[string]any{
		{"id": "c-crew-notion-zero", "label": "Project Notion", "provider": "notion", "status": "needs_auth"},
	}
	f.personalApps["owner"] = []map[string]any{
		{"id": "c-owner-notion", "label": "Owner Personal Notion", "provider": "notion", "status": "active"},
	}
	rememberVaultConnectionProvider("c-crew-notion-zero", "notion")
	ownerPersonalNotion := vaultRuntimeServer{
		ID:       "c-owner-notion",
		Label:    "Owner Personal Notion",
		Provider: "notion",
		Tools:    []vaultRuntimeTool{{Name: "notion__search", InputSchema: json.RawMessage(`{"type":"object"}`)}},
	}
	// Gateway drops c-crew-notion-zero (0 tools), returning only owner's personal Notion.
	f.runtimeServers["owner|"+f.crewVault] = []vaultRuntimeServer{ownerPersonalNotion}
	f.runtimeServers["owner|"] = []vaultRuntimeServer{ownerPersonalNotion}

	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)

	// 1. Bot session: must NEVER receive owner's personal Notion.
	f.setSession(t, "bot-slack-1", "owner", f.crewRoot)
	botNames, botOverrides, _, err := f.api.scopeAgentMCP(personContext("owner"), "bot-slack-1", []string{"none"}, nil)
	if err != nil {
		t.Fatalf("scopeAgentMCP(bot) failed: %v", err)
	}
	for _, n := range botNames {
		if strings.Contains(n, "c-owner-notion") {
			t.Fatalf("owner personal Notion leaked into bot session: %v", botNames)
		}
	}
	if len(botOverrides) != 0 {
		t.Fatalf("expected 0 overrides for bot with 0-tool Crew app, got %v", botOverrides)
	}
	if !strings.Contains(logs.String(), "event=app_rows_scoped") {
		t.Fatalf("expected app_rows_scoped log, got:\n%s", logs.String())
	}

	// 1b. Schedule session: if personal Notion is wired, it MUST be OwnApp=true (never an un-gated project app).
	f.setSession(t, "schedule-crew-1", "owner", f.crewRoot)
	t.Cleanup(func() {
		codeexec.SetSessionServerGuard("schedule-crew-1", nil)
		ownChatTurns.Delete("schedule-crew-1")
		ownerOriginatedTurns.Delete("schedule-crew-1")
	})
	schedNames, schedOverrides, _, err := f.api.scopeAgentMCP(personContext("owner"), "schedule-crew-1", []string{"none"}, nil)
	if err != nil {
		t.Fatalf("scopeAgentMCP(schedule) failed: %v", err)
	}
	for _, n := range schedNames {
		if vaultSelectionName(n) != "vault_c-owner-notion" {
			continue
		}
		tok := strings.TrimPrefix(schedOverrides[n].Server.Headers["Authorization"], "Bearer ")
		del, verifyErr := verifyVaultDelegation(f.secretToken, tok)
		if verifyErr != nil || !del.OwnApp || del.CrewVault != "" {
			t.Fatalf("schedule personal Notion was NOT gated as OwnApp: %+v err=%v", del, verifyErr)
		}
	}

	// 2. Owner's own chat: if personal Notion is attached via addOwnChatAppsForPerson, it MUST be OwnApp=true
	// and blocked on non-typed turns (never swapped in as an un-gated project app by actingVaultPicks).
	f.setSession(t, "owner-chat-1", "owner", f.crewRoot)
	t.Cleanup(func() {
		codeexec.SetSessionServerGuard("owner-chat-1", nil)
		ownChatTurns.Delete("owner-chat-1")
	})
	chatNames, chatOverrides, _, err := f.api.scopeAgentMCP(personContext("owner"), "owner-chat-1", []string{"none"}, nil)
	if err != nil {
		t.Fatalf("scopeAgentMCP(owner-chat) failed: %v", err)
	}
	for _, n := range chatNames {
		if vaultSelectionName(n) != "vault_c-owner-notion" {
			continue
		}
		tok := strings.TrimPrefix(chatOverrides[n].Server.Headers["Authorization"], "Bearer ")
		del, verifyErr := verifyVaultDelegation(f.secretToken, tok)
		if verifyErr != nil || !del.OwnApp || del.CrewVault != "" {
			t.Fatalf("personal Notion was NOT gated as OwnApp: %+v err=%v", del, verifyErr)
		}
		// Non-typed turn (e.g., teammate ask / cron delivery) must hide & refuse it.
		markOwnChatTurn("owner-chat-1", "owner", f.crewRoot, false)
		if codeexec.IsSessionServerAllowed("owner-chat-1", n) {
			t.Fatal("non-typed turn exposed personal Notion in discovery")
		}
		if rec := f.callRuntimeMCP(tok); rec.Code != http.StatusForbidden {
			t.Fatalf("non-typed turn reached personal Notion: status=%d", rec.Code)
		}
	}

	// 3. Bridge lookup on non-typed turn must not match owner's personal Notion either.
	markOwnChatTurn("owner-chat-1", "owner", f.crewRoot, false)
	_, resolvedSrv, resolvedTool, err := f.api.vaultBridgeToolName(context.Background(), "owner-chat-1", "notion", "search")
	if err != nil {
		t.Fatalf("vaultBridgeToolName failed: %v", err)
	}
	if strings.Contains(resolvedSrv, "c-owner-notion") || resolvedTool == "notion__search" {
		t.Fatalf("bridge matched personal Notion on non-typed turn: server=%q tool=%q", resolvedSrv, resolvedTool)
	}
}

// Bug 4: An unsynced new co-owner must never have their personal key substituted for a Crew vault key;
// instead, they read the Crew vault's own key/apps via scoped main-owner fallback until gateway owner sync completes,
// while strangers get nothing and removed co-owners lose access at once.
func TestNewCoOwnerNeverGetsPersonalKeyStandInAndFallsBackToCrewVault(t *testing.T) {
	f := newServerCrewVaultTestFixture(t)
	if _, err := f.registry.AddCoOwner("work", f.crewFolder, "ann"); err != nil {
		t.Fatal(err)
	}
	// Keep crewVaultCache stale (owner only) and keep gateway runtime inventory unsynced for ann.
	crewStripe, err := vaultSecretName(f.crewVault, "STRIPE_KEY")
	if err != nil {
		t.Fatal(err)
	}
	annPersonalStripe, err := vaultSecretName("v-personal-ann", "STRIPE_KEY")
	if err != nil {
		t.Fatal(err)
	}
	zedPersonalStripe, err := vaultSecretName("v-personal-zed", "STRIPE_KEY")
	if err != nil {
		t.Fatal(err)
	}
	ownerPersonalOther, err := vaultSecretName("v-personal-owner", "OWNER_ONLY")
	if err != nil {
		t.Fatal(err)
	}

	f.crewVaultSecrets = []string{crewStripe}
	// Gateway has NOT synced ann as an owner of f.crewVault yet: only owner sees crewStripe.
	f.runtimeSecrets["owner|"+f.crewVault] = []string{crewStripe, ownerPersonalOther}
	f.runtimeSecrets["ann|"+f.crewVault] = []string{annPersonalStripe}
	f.runtimeSecrets["zed|"+f.crewVault] = []string{zedPersonalStripe}

	managedGlobalsMu.Lock()
	managedGlobals[crewStripe] = "project-stripe-live-123"
	managedGlobals[annPersonalStripe] = "ann-personal-stripe-456"
	managedGlobals[zedPersonalStripe] = "zed-personal-stripe-789"
	managedGlobals[ownerPersonalOther] = "owner-only-secret-000"
	managedGlobalsMu.Unlock()

	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)

	selection := []string{crewStripe}
	// Unsynced co-owner ann gets the project's STRIPE_KEY (never her personal one, never owner's personal key).
	gotAnn := f.api.mergeGlobalSecretsFor(context.Background(), "ann", &selection)
	if len(gotAnn) != 1 || gotAnn[0].Name != "STRIPE_KEY" || gotAnn[0].Value != "project-stripe-live-123" {
		t.Fatalf("unsynced co-owner got %+v, want project STRIPE_KEY", gotAnn)
	}
	missingAnn, err := missingVaultSecrets(context.Background(), "ann", &selection)
	if err != nil || len(missingAnn) != 0 {
		t.Fatalf("missingVaultSecrets(ann) = %v err=%v, want empty", missingAnn, err)
	}
	if !strings.Contains(logs.String(), "event=co_owner_secret_fallback_main_owner") {
		t.Fatalf("expected co_owner_secret_fallback_main_owner log:\n%s", logs.String())
	}
	for _, secretVal := range []string{"project-stripe-live-123", "ann-personal-stripe-456", "zed-personal-stripe-789", "owner-only-secret-000"} {
		if strings.Contains(logs.String(), secretVal) {
			t.Fatalf("secret value %q leaked to logs", secretVal)
		}
	}

	// Stranger zed must NEVER get his personal key substituted OR fall back to main owner.
	gotZed := f.api.mergeGlobalSecretsFor(context.Background(), "zed", &selection)
	if len(gotZed) != 0 {
		t.Fatalf("stranger zed received secrets for Crew vault: %+v", gotZed)
	}
	missingZed, err := missingVaultSecrets(context.Background(), "zed", &selection)
	if err != nil || !slices.Equal(missingZed, []string{"STRIPE_KEY"}) {
		t.Fatalf("missingVaultSecrets(zed) = %v err=%v, want [STRIPE_KEY]", missingZed, err)
	}

	// Unsynced co-owner ann also gets Crew vault apps via main-owner fallback, and loses access immediately on removal.
	f.crewVaultApps = []map[string]any{
		{"id": "c-crew-linear", "label": "Project Linear", "provider": "linear", "status": "active"},
	}
	crewLinear := vaultRuntimeServer{
		ID:       "c-crew-linear",
		Label:    "Project Linear",
		Provider: "linear",
		Tools:    []vaultRuntimeTool{{Name: "linear__list", InputSchema: json.RawMessage(`{"type":"object"}`)}},
	}
	f.runtimeServers["owner|"+f.crewVault] = []vaultRuntimeServer{crewLinear}
	f.runtimeServers["ann|"+f.crewVault] = []vaultRuntimeServer{} // unsynced in gateway
	f.setSession(t, "ann-chat-1", "ann", f.crewRoot)

	annNames, annOverrides, _, err := f.api.scopeAgentMCP(personContext("ann"), "ann-chat-1", []string{"none"}, nil)
	if err != nil {
		t.Fatalf("scopeAgentMCP(ann) failed: %v", err)
	}
	if len(annNames) != 1 || vaultSelectionName(annNames[0]) != "vault_c-crew-linear" {
		t.Fatalf("unsynced co-owner apps = %v, want vault_c-crew-linear", annNames)
	}
	annTok := strings.TrimPrefix(annOverrides[annNames[0]].Server.Headers["Authorization"], "Bearer ")
	if rec := f.callRuntimeMCP(annTok); rec.Code != http.StatusOK {
		t.Fatalf("unsynced co-owner call to Crew vault app refused: status=%d body=%q", rec.Code, rec.Body.String())
	}

	// Removing ann as co-owner must immediately block the delegated token.
	if _, err := f.registry.RemoveCoOwner("work", f.crewFolder, "ann"); err != nil {
		t.Fatal(err)
	}
	if rec := f.callRuntimeMCP(annTok); rec.Code != http.StatusForbidden {
		t.Fatalf("removed co-owner kept Crew vault app access: status=%d body=%q", rec.Code, rec.Body.String())
	}
}

// Regression for #4966: a legacy pinned server Crew session (code:project:<id>) and direct /api/mcp/execute or
// alias/sanitized/provider-prefixed calls must resolve personal Vault apps with OwnApp=true, CrewVault=""
// on owner turns (never falling into resolveCodeMCPServer or resolveScopedGovernedMCP with CrewVault set and
// failing with 403 not_in_crew_vault), and must return an explicit refusal (not "is not in your vault") on
// blocked turns (teammate asks, bots, webhooks).
func TestServerCrewPinnedCodeSessionAndBridgeOwnAppResolution(t *testing.T) {
	f := newServerCrewVaultTestFixture(t)
	if _, err := f.registry.AddUser("work", f.crewFolder, "cara"); err != nil {
		t.Fatal(err)
	}
	// Crew vault has an unauthenticated/0-tool Slack placeholder; owner has active personal Slack.
	f.crewVaultApps = []map[string]any{
		{"id": "c-crew-slack-zero", "label": "Project Slack", "provider": "slack", "status": "needs_auth"},
	}
	f.personalApps["owner"] = []map[string]any{
		{"id": "c-owner-slack", "label": "Owner Slack", "provider": "slack", "status": "active"},
	}
	rememberVaultConnectionProvider("c-crew-slack-zero", "slack")
	rememberVaultConnectionProvider("c-owner-slack", "slack")
	ownerSlack := vaultRuntimeServer{
		ID:       "c-owner-slack",
		Label:    "Owner Slack",
		Provider: "slack",
		Tools:    []vaultRuntimeTool{{Name: "slack_c-owner-slack__slack_read_channel", InputSchema: json.RawMessage(`{"type":"object"}`)}},
	}
	f.runtimeServers["owner|"+f.crewVault] = []vaultRuntimeServer{ownerSlack}
	f.runtimeServers["owner|"] = []vaultRuntimeServer{ownerSlack}

	// Pin a legacy code:project:<id> session to the server Crew root (exact RTS failure shape).
	const pinnedSession = "code:project:proj-vault-bugs"
	if err := pinCodeSession(pinnedSession, "owner", f.crewRoot); err != nil {
		t.Fatalf("pinCodeSession failed: %v", err)
	}
	f.setSession(t, pinnedSession, "owner", f.crewRoot)
	t.Cleanup(func() {
		deleteCodeSessionPin(pinnedSession)
		ownChatTurns.Delete(pinnedSession)
		ownerOriginatedTurns.Delete(pinnedSession)
	})

	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)

	// 1. Owner-allowed turn: bridge calls with alias, provider-prefixed ID, exact vault ID, sanitized ID,
	//    and direct resolveMCPServer without vaultBridgeToolName (/api/mcp/execute) must all mint
	//    OwnApp=true, CrewVault="" and succeed through handleVaultRuntimeMCP (200 OK).
	markOwnChatTurn(pinnedSession, "owner", f.crewRoot, true)
	for _, tc := range []struct {
		name       string
		server     string
		tool       string
		withBridge bool
	}{
		{"alias_via_bridge", "slack", "slack__slack_read_channel", true},
		{"provider_prefixed_via_bridge", "slack_c-owner-slack", "slack_c-owner-slack__slack_read_channel", true},
		{"exact_vault_id_via_bridge", "vault_c-owner-slack", "slack_read_channel", true},
		{"sanitized_vault_id_direct", "vault_c_owner_slack", "slack_read_channel", false},
		{"alias_direct_execute", "slack", "slack_read_channel", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := personContext("owner")
			srv, tool := tc.server, tc.tool
			if tc.withBridge {
				var err error
				ctx, srv, tool, err = f.api.vaultBridgeToolName(ctx, pinnedSession, srv, tool)
				if err != nil {
					t.Fatalf("vaultBridgeToolName(%q) failed: %v", tc.server, err)
				}
			}
			resolved, err := f.api.resolveMCPServer(ctx, pinnedSession, srv, tool)
			if err != nil {
				t.Fatalf("resolveMCPServer(%q) failed: %v", srv, err)
			}
			rawTok := strings.TrimPrefix(resolved.Config.Headers["Authorization"], "Bearer ")
			del, err := verifyVaultDelegation(f.secretToken, rawTok)
			if err != nil {
				t.Fatalf("invalid delegation token: %v", err)
			}
			if !del.OwnApp || del.CrewVault != "" || del.Connector != "c-owner-slack" || del.Session != pinnedSession {
				t.Fatalf("wrong OwnApp delegation: %+v", del)
			}
			rec := f.callRuntimeMCP(rawTok)
			if rec.Code != http.StatusOK {
				t.Fatalf("handleVaultRuntimeMCP refused OwnApp call on owner turn: status=%d body=%q", rec.Code, rec.Body.String())
			}
		})
	}
	if !strings.Contains(logs.String(), "event=own_app_resolved") {
		t.Fatalf("expected own_app_resolved log, got:\n%s", logs.String())
	}

	// 2. Blocked turn (teammate ask / bot / webhook): must return the explicit personal-app refusal
	//    instead of the misleading "is not in your vault" error.
	logs.Reset()
	markOwnChatTurn(pinnedSession, "owner", f.crewRoot, false)
	for _, srv := range []string{"slack", "slack_c-owner-slack", "vault_c-owner-slack"} {
		ctx, realSrv, realTool, err := f.api.vaultBridgeToolName(personContext("owner"), pinnedSession, srv, "slack_read_channel")
		if err != nil {
			t.Fatalf("vaultBridgeToolName(%q) error = %v", srv, err)
		}
		_, err = f.api.resolveMCPServer(ctx, pinnedSession, realSrv, realTool)
		if err == nil {
			t.Fatalf("blocked turn resolved owner personal Slack (%q)", srv)
		}
		if strings.Contains(err.Error(), "is not in your vault") {
			t.Fatalf("blocked turn returned misleading 'is not in your vault' error: %v", err)
		}
		if !strings.Contains(err.Error(), "personal Vault apps") {
			t.Fatalf("blocked turn error = %q, want personal Vault apps explanation", err.Error())
		}
	}
	if !strings.Contains(logs.String(), "reason=own_app_blocked_on_turn") {
		t.Fatalf("expected own_app_blocked_on_turn log, got:\n%s", logs.String())
	}

	// 3. Another project User ("cara") with no personal Slack must NOT see owner's personal Slack or
	//    receive owner's own_app_blocked_on_turn message.
	f.setSession(t, "cara-slack-chat", "cara", f.crewRoot)
	_, err := f.api.resolveMCPServer(personContext("cara"), "cara-slack-chat", "slack", "slack_read_channel")
	if err == nil {
		t.Fatal("User cara resolved owner's personal Slack")
	}
	if strings.Contains(err.Error(), "personal Vault apps") {
		t.Fatalf("User cara leaked owner's personal app existence: %v", err)
	}

	// 4. When the Crew vault has an active project Slack connector, the project app wins over personal Slack.
	f.crewVaultApps = []map[string]any{
		{"id": "c-crew-slack-live", "label": "Project Slack", "provider": "slack", "status": "active"},
	}
	forgetCrewVaultContents(f.projectID)
	rememberVaultConnectionProvider("c-crew-slack-live", "slack")
	crewSlack := vaultRuntimeServer{
		ID:       "c-crew-slack-live",
		Label:    "Project Slack",
		Provider: "slack",
		Tools:    []vaultRuntimeTool{{Name: "slack_c-crew-slack-live__slack_read_channel", InputSchema: json.RawMessage(`{"type":"object"}`)}},
	}
	f.runtimeServers["owner|"+f.crewVault] = []vaultRuntimeServer{crewSlack, ownerSlack}
	markOwnChatTurn(pinnedSession, "owner", f.crewRoot, true)
	ctx, realSrv, realTool, err := f.api.vaultBridgeToolName(personContext("owner"), pinnedSession, "slack", "slack_read_channel")
	if err != nil {
		t.Fatalf("vaultBridgeToolName(project slack) failed: %v", err)
	}
	resolved, err := f.api.resolveMCPServer(ctx, pinnedSession, realSrv, realTool)
	if err != nil {
		t.Fatalf("resolveMCPServer(project slack) failed: %v", err)
	}
	del, err := verifyVaultDelegation(f.secretToken, strings.TrimPrefix(resolved.Config.Headers["Authorization"], "Bearer "))
	if err != nil || del.OwnApp || del.CrewVault != f.crewVault || del.Connector != "c-crew-slack-live" {
		t.Fatalf("project Slack should win over personal Slack: %+v err=%v", del, err)
	}
}

// Regression for #4966: owner turns (typed chat, own schedules, non-webhook Watchers, and server-verified
// owner-originated own-agent messages) can use personal Vault keys/apps in online projects, while teammates,
// Users, bots, webhooks, and non-owner-originated agent messages stay strictly blocked.
func TestPersonOwnVaultTurnMatrixAndAgentMessageOrigin(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","role":"member","products":["work"]}]}`)
	ownerCtx := personContext("owner")
	schedCtx := context.WithValue(ownerCtx, scheduledCrewChatDeliveryKey{}, true)
	ownMsgCtx := withOwnerOriginatedAgentMessage(ownerCtx)
	webhookCtx := context.WithValue(ownerCtx, directWebhookExecutionKey{}, true)

	for _, tc := range []struct {
		name    string
		ctx     context.Context
		req     QueryRequest
		session string
		askOnly bool
		want    bool
	}{
		{"typed_empty", ownerCtx, QueryRequest{}, "chat-1", false, true},
		{"typed_manual", ownerCtx, QueryRequest{TriggeredBy: "manual"}, "chat-1", false, true},
		{"typed_interactive", ownerCtx, QueryRequest{TriggeredBy: "interactive"}, "chat-1", false, true},
		{"owner_cron_schedule", ownerCtx, QueryRequest{TriggeredBy: "cron"}, "schedule-cron--daily", false, true},
		{"owner_crew_chat_schedule", schedCtx, QueryRequest{TriggeredBy: "cron", IsAutoNotification: true}, "chat-1", false, true},
		{"owner_schedule_trigger", ownerCtx, QueryRequest{TriggeredBy: "schedule"}, "chat-1", false, true},
		{"owner_originated_agent_message", ownMsgCtx, QueryRequest{TriggeredBy: "agent_message", IsAutoNotification: true}, "chat-1", false, true},
		// Blocked cases:
		{"unverified_agent_message_json", ownerCtx, QueryRequest{TriggeredBy: "agent_message", IsAutoNotification: true}, "chat-1", false, false},
		{"teammate_shared_sender", ownMsgCtx, QueryRequest{TriggeredBy: "agent_message", SharedAgentSender: "teammate-1"}, "chat-1", false, false},
		{"other_person_agent_message", ownMsgCtx, QueryRequest{TriggeredBy: "agent_message", AgentMessageFromOtherPerson: true}, "chat-1", false, false},
		{"guest_caller", ownerCtx, QueryRequest{CrewGuestCaller: "guest-1"}, "chat-1", false, false},
		{"ask_only", ownerCtx, QueryRequest{}, "chat-1", true, false},
		{"pin_run_mode", ownerCtx, QueryRequest{PinRunMode: true}, "chat-1", false, false},
		{"asked_by_other", ownerCtx, QueryRequest{AskedBy: "teammate-1"}, "chat-1", false, false},
		{"bot_platform_slack", ownerCtx, QueryRequest{BotPlatform: "slack"}, "chat-1", false, false},
		{"bot_session_prefix", ownerCtx, QueryRequest{}, "bot-slack-1", false, false},
		{"direct_webhook_ctx", webhookCtx, QueryRequest{TriggeredBy: "manual"}, "chat-1", false, false},
		{"webhook_trigger", ownerCtx, QueryRequest{TriggeredBy: "webhook"}, "chat-1", false, false},
		{"api_trigger", ownerCtx, QueryRequest{TriggeredBy: "api"}, "chat-1", false, false},
		{"internal_trigger", ownerCtx, QueryRequest{TriggeredBy: "internal"}, "chat-1", false, false},
		{"function_trigger", ownerCtx, QueryRequest{TriggeredBy: "function"}, "chat-1", false, false},
		{"schedule_webhook_session", ownerCtx, QueryRequest{TriggeredBy: "cron"}, "schedule-webhook--hook1", false, false},
		{"schedule_api_session", ownerCtx, QueryRequest{TriggeredBy: "cron"}, "schedule-api--hook1", false, false},
		{"auto_notification_without_origin", ownerCtx, QueryRequest{IsAutoNotification: true}, "chat-1", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := personOwnVaultTurn(tc.ctx, tc.req, tc.session, tc.askOnly); got != tc.want {
				t.Fatalf("personOwnVaultTurn(%s) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}

	// Non-owner-originated message must not steer into an active owner-originated turn.
	conv := agentConversation{
		ID: "inbox-steer-check",
		Endpoints: [2]agentMessageEndpoint{
			{Kind: triggerCallerCrew, ID: "proj-1", UserID: "owner", Session: "sess-a"},
			{Kind: triggerCallerCrew, ID: "proj-1", UserID: "owner", Session: "sess-b"},
		},
	}
	ownChatTurns.Store("sess-b", "owner")
	t.Cleanup(func() { ownChatTurns.Delete("sess-b") })
	if agentMessageMaySteer(conv, agentMessage{From: 0, OwnerOriginated: false}) {
		t.Fatal("non-owner-originated message was allowed to steer into an active owner-originated turn")
	}
	if !agentMessageMaySteer(conv, agentMessage{From: 0, OwnerOriginated: true}) {
		t.Fatal("owner-originated message was blocked from steering into own chat")
	}

	// Queued conversation turn preserves OwnerOriginatedAgentMessage only for the same user & session.
	withClaims := context.WithValue(ownMsgCtx, UserContextKey, &UserClaims{UserID: "owner", Username: "owner"})
	withDelivery := context.WithValue(withClaims, deliveredAgentMessageKey{}, map[string]interface{}{"source": "agent_message", "sender_user_id": "owner"})
	principal := queuedPrincipalFromContext(withDelivery)
	principal.DeliveredMessageSession = "sess-b"
	if !principal.OwnerOriginatedAgentMessage {
		t.Fatal("queuedPrincipalFromContext dropped OwnerOriginatedAgentMessage")
	}
	turn := queuedConversationTurn{ID: "turn-1", UserID: "owner", SessionID: "sess-b", Principal: principal}
	restoredCtx, err := (&StreamingAPI{}).queuedConversationTurnContext(turn, map[string]interface{}{})
	if err != nil {
		t.Fatalf("queuedConversationTurnContext failed: %v", err)
	}
	if !isOwnerOriginatedAgentMessage(restoredCtx) {
		t.Fatal("queuedConversationTurnContext did not restore ownerOriginatedAgentMessageKey")
	}
}

// A server Crew's workflow run takes the Crew vault's keys and ignores the names the workflow saved, so the turn
// admission must not refuse a scheduled or manual run because a saved name is missing from the acting person's own
// Vault ("... which is not in your vault", reason=secret_selection). A standalone workflow still must resolve.
func TestServerCrewWorkflowAdmissionDoesNotRefuseSavedNamesOutsideTheProjectVault(t *testing.T) {
	f := newServerCrewVaultTestFixture(t)
	const wfRoot = "Workflow/wf-server-admit"
	if err := registerCrewExecutable(crewExecutableBinding{ID: "wf-server-admit", CrewID: f.projectID, CrewRoot: f.crewRoot, Root: wfRoot, Kind: "script"}); err != nil {
		t.Fatal(err)
	}
	personalKey, err := vaultSecretName("v-personal-owner", "AZURE_DEVOPS_PAT")
	if err != nil {
		t.Fatal(err)
	}
	f.runtimeSecrets["owner|"] = []string{personalKey}
	managedGlobalsMu.Lock()
	managedGlobals[personalKey] = "owner-personal-val-777"
	managedGlobalsMu.Unlock()
	defer func() {
		managedGlobalsMu.Lock()
		delete(managedGlobals, personalKey)
		managedGlobalsMu.Unlock()
	}()

	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)

	saved := []string{personalKey}
	if err := validateWorkspaceSecretSelection(context.Background(), "cara", wfRoot, &saved); err != nil {
		t.Fatalf("server Crew workflow admission refused a saved name the run ignores: %v", err)
	}
	if !strings.Contains(logs.String(), "event=server_crew_workflow_selection_not_refused") || !strings.Contains(logs.String(), "missing=AZURE_DEVOPS_PAT") {
		t.Fatalf("missing structured admission log:\n%s", logs.String())
	}
	if strings.Contains(logs.String(), "owner-personal-val-777") {
		t.Fatal("secret value leaked into server logs")
	}
	if err := validateWorkspaceSecretSelection(context.Background(), "cara", "Workflow/standalone-goal", &saved); err == nil || !strings.Contains(err.Error(), "not in your vault") {
		t.Fatalf("standalone workflow admission = %v, want the not-in-your-vault refusal", err)
	}
}
