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
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/cmd/server/services"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/chathistory"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// The merged Vault panel must retain the company accounts the project's
// Google tools already expose, without turning private accounts into shared ones.
func TestProjectVaultShowsCompanyGoogleWithoutPrivateAccounts(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("CAPLAYER_SERVICE_URL", "")
	t.Setenv("CAPLAYER_SERVICE_TOKEN", "")
	t.Setenv("CAPLAYER_SERVICE_TOKEN_FILE", "")
	f, _ := newExternalCrewCommandFixture(t)
	config := services.GmailConfig{DefaultConnectionID: "company", Connections: []services.GmailConnection{
		{ID: "company", DisplayName: "Company Google", Email: "team@example.com", Enabled: true, Status: services.GmailConnectionConnected},
		{ID: "disabled", DisplayName: "Disabled company account", Status: services.GmailConnectionConnected},
		{ID: "personal", DisplayName: "Another person's Google", Email: "private@example.com", Personal: true, OwnerID: "other", Enabled: true},
		{ID: "private", DisplayName: "Private project Google", ScopeWorkspace: "Crew/other-project", OwnerID: "other", Enabled: true},
	}}
	raw, _ := json.Marshal(config)
	f.write(t, "config/gmail-config.json", string(raw))
	previous := services.GetGmailService()
	t.Cleanup(func() { services.SetGmailService(previous) })
	if _, err := services.InitGmailService(); err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "owner"})
	r := httptest.NewRequest(http.MethodPost, "/api/my-vaults/op", strings.NewReader(`{"operation":"project","workspace_path":"Crew/test-team"}`)).WithContext(ctx)
	w := httptest.NewRecorder()
	f.api.handleMyVaultsOp(w, r)
	var response struct {
		Result string `json:"result"`
	}
	var inventory projectVaultInventory
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &response) != nil || json.Unmarshal([]byte(response.Result), &inventory) != nil {
		t.Fatalf("Vault response: %d %s", w.Code, w.Body.String())
	}
	var accounts []projectVaultItem
	for _, group := range inventory.Vaults {
		for _, item := range group.Items {
			if group.ID == "company" && item.Source == "Company Google" {
				accounts = append(accounts, item)
			}
		}
	}
	if len(accounts) != 2 || accounts[0].ID != "company" || accounts[0].Status != "connected" || accounts[0].AccountEmail != "team@example.com" || !accounts[0].Selected || accounts[0].CanSelect || accounts[1].Status != "needs_attention" {
		t.Fatalf("company accounts omitted or changed authority: %+v", accounts)
	}
	if strings.Contains(response.Result, "Another person's Google") || strings.Contains(response.Result, "Private project Google") || strings.Contains(response.Result, "private@example.com") {
		t.Fatal("Vault leaked a private Google account")
	}
	if _, err := f.api.selectProjectVaultItem(ctx, "owner", externalCommandCrewRoot, "google", "company", false); err == nil {
		t.Fatal("company row changed a personal-account selection")
	}
	// MCP settings exposes the same names-only inventory as the website.
	w = httptest.NewRecorder()
	f.api.externalCrewSettingsCall(w, httptest.NewRequest(http.MethodPost, "/", nil).WithContext(ctx), "get_settings", map[string]any{"crew_id": "team"})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Company Google") || strings.Contains(w.Body.String(), "Another person's Google") {
		t.Fatalf("MCP inventory differs: %d %s", w.Code, w.Body.String())
	}
}

// Actual workspace + HTTP/native settings writers: one unchecked app must not
// turn every app back on, and a co-owner must not see unrelated owner accounts.
func TestProjectVaultSelectionsUseCanonicalCrewSettings(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	f, _ := newExternalCrewCommandFixture(t)
	runContext := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "other"})
	if _, err := f.api.projectVaultInventory(runContext, "other", externalCommandCrewRoot); err == nil {
		t.Fatal("Run share opened Builder Vault inventory")
	}
	// Model a Mac-hosted Team Crew synced to the server (relay twin): personal-selection checkboxes apply here,
	// whereas online server Crews use their shared Project vault (#3596).
	if err := crewroot.WriteSync("team", crewroot.SyncBinding{PairID: "pair-1", PeerProjectID: "mac-team", Side: "server", Editing: "local"}); err != nil {
		t.Fatal(err)
	}
	if err := writeCrewTeam(crewTeam{ProjectID: "team", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "other"}}}); err != nil {
		t.Fatal(err)
	}
	// Through the workspace API, which routes a Crew's record to its private folder (PLAT-856-383), as the product does.
	// The owner chose their own Notion; in a Crew that choice means each person's own Notion (GitHub #3269).
	if err := writeFileToWorkspace(t.Context(), externalCommandCrewRoot+"/workflow.json", `{"id":"team","created_by":"owner","capabilities":{"selected_servers":["vault_c-11111111"],"chosen_vault_apps_only":true}}`); err != nil {
		t.Fatal(err)
	}
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actor := r.Header.Get("X-CapLayer-Actor")
		switch r.URL.Path {
		case "/api/admin/runtime/servers":
			if actor == "owner" {
				w.Write([]byte(`{"servers":[{"id":"c-11111111","label":"Project app","provider":"notion"}],"groups":[],"secrets":[]}`))
			} else {
				w.Write([]byte(`{"servers":[{"id":"c-22222222","label":"My Notion","provider":"notion"}],"groups":[],"secrets":[]}`))
			}
		case "/api/admin/connectors/c-11111111":
			w.Write([]byte(`{"ID":"c-11111111","Provider":"notion","Label":"Project app"}`))
		case "/api/admin/connectors/c-22222222":
			w.Write([]byte(`{"ID":"c-22222222","Provider":"notion","Label":"My Notion"}`))
		case "/api/vaults":
			if actor == "other" {
				w.Write([]byte(`{"vaults":[{"group":{"id":"g-other","name":"Mine","owners":["other"]},"members":["other"],"connections":[{"id":"c-22222222","label":"My Notion","provider":"notion","status":"active"}],"secret_names":[]}]}`))
			} else {
				w.Write([]byte(`{"vaults":[]}`))
			}
		default:
			w.WriteHeader(404)
		}
	}))
	defer gateway.Close()
	t.Setenv("CAPLAYER_SERVICE_URL", gateway.URL)
	t.Setenv("CAPLAYER_SERVICE_TOKEN", strings.Repeat("s", 32))
	t.Setenv("CAPLAYER_SERVICE_TOKEN_FILE", "")
	ctx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "other"})
	inventory, err := f.api.projectVaultInventory(ctx, "other", externalCommandCrewRoot)
	if err != nil {
		t.Fatal(err)
	}
	mine := false
	for _, group := range inventory.Vaults {
		if group.Project {
			t.Fatal("a teammate was shown the owner's apps as lent to the project")
		}
		for _, item := range group.Items {
			mine = mine || item.ID == "c-22222222" && item.Selected
		}
	}
	if !mine {
		t.Fatal("the teammate's own Notion is not chosen although the Crew chose Notion")
	}
	raw, _ := json.Marshal(inventory)
	if strings.Contains(string(raw), "Project app") || strings.Contains(string(raw), "device_owner_id") {
		t.Fatalf("the owner's app leaked into a teammate's inventory: %s", raw)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/my-vaults/op", strings.NewReader(`{"operation":"project","workspace_path":"Crew/test-team"}`)).WithContext(ctx)
	response := httptest.NewRecorder()
	f.api.handleMyVaultsOp(response, request)
	if response.Code != 200 || !strings.Contains(response.Body.String(), "My Notion") || strings.Contains(response.Body.String(), "Project app") {
		t.Fatalf("panel HTTP differs: %d %s", response.Code, response.Body)
	}
	// The same operation is used by the panel endpoint and Builder's native tool. Unticking an app takes it off for
	// everyone, whoever chose it.
	args := map[string]any{"operation": "project_select", "workspace_path": externalCommandCrewRoot, "kind": "mcp", "item_id": "c-22222222", "selected": false}
	if _, err := f.api.myVaultsOperation(ctx, "other", args); err != nil {
		t.Fatal(err)
	}
	// Unticking the last app means chosen apps only with none chosen, never back to every Vault app (PLAT-856-394).
	saved, chosenOnly, err := projectAppSelection(ctx, externalCommandCrewRoot)
	if err != nil || len(saved) != 0 || !chosenOnly {
		t.Fatalf("untick left the app chosen or became implicit all: %v, %v, %v", saved, chosenOnly, err)
	}
	args["item_id"] = "c-11111111"
	args["selected"] = true
	if _, err := f.api.myVaultsOperation(ctx, "other", args); err == nil {
		t.Fatal("could select an item outside the caller's own Vault")
	}
	if _, err := f.api.myVaultsOperation(ctx, "other", map[string]any{"operation": "project_select", "workspace_path": externalCommandCrewRoot, "kind": "all_vault_apps", "item_id": "", "selected": true}); err != nil {
		t.Fatal(err)
	}
	if _, chosenOnly, _ = projectAppSelection(ctx, externalCommandCrewRoot); chosenOnly {
		t.Fatal("Use all my apps automatically did not switch back on")
	}
	// Project ticks cannot write into a project the caller only uses.
	if _, err := f.api.projectVaultInventory(context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "stranger"}), "stranger", externalCommandCrewRoot); err == nil {
		t.Fatal("unrelated user opened project Vault")
	}
}

// Goal inventory is the same operation and uses the Goal's current Builder
// authority, never a dashboard share or an execution session's authority.
func TestProjectVaultGoalBuilderAccess(t *testing.T) {
	f := newExternalToolsFixture(t)
	t.Setenv("CAPLAYER_SERVICE_URL", "")
	t.Setenv("CAPLAYER_SERVICE_TOKEN", "")
	t.Setenv("CAPLAYER_SERVICE_TOKEN_FILE", "")
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	for _, person := range []string{"owner", "reader"} {
		ctx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: person})
		_, err := f.api.projectVaultInventory(ctx, person, "Workflow/invoices")
		if (err == nil) != (person == "owner") {
			t.Fatalf("Goal inventory as %s: %v", person, err)
		}
	}
}

// #4974: informational notices (such as the company-keys notice) must not mark the inventory Incomplete,
// while a real lookup failure (couldNotCheck) must set Incomplete so crewPanelSources surfaces the error.
func TestProjectVaultInventoryIncompleteOnlyOnLookupFailure(t *testing.T) {
	inv := projectVaultInventory{Notices: []string{"Company keys are used here automatically."}}
	if inv.Incomplete {
		t.Fatal("informational notice should not mark inventory Incomplete")
	}
	inv.couldNotCheck("Vaults could not be loaded.")
	if !inv.Incomplete {
		t.Fatal("couldNotCheck must mark inventory Incomplete")
	}
	if len(inv.Notices) != 2 {
		t.Fatalf("expected 2 notices, got %d", len(inv.Notices))
	}
}

// #3596: Online server Crews replace personal Apps/Secrets selection with the server-decided Project vault view.
// Verifies owner, co-owner, project User, stranger, canRevealGlobalSecret, copy-to-project, Mac location labels,
// and logOnChange (quiet on unchanged polls, logs on state change).
func TestProjectVaultServerCrewRolesAndLogOnChange(t *testing.T) {
	f := newServerCrewVaultTestFixture(t)
	t.Setenv("AUTH_SECRET", "crew-vault-panel-test-secret-0123456789abcdef")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","role":"editor","products":["work","mcp-gateway"]},{"id":"ann","username":"ann","role":"editor","products":["work","mcp-gateway"]},{"id":"cara","username":"cara","role":"editor","products":["work","mcp-gateway"]},{"id":"zed","username":"zed","role":"editor","products":["work","mcp-gateway"]}]}`)
	claimsCtx := func(id string) context.Context {
		return context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: id})
	}
	store, err := chathistory.NewFilesystemStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.api.chatStore = store

	if _, err := f.registry.AddCoOwner("work", f.crewFolder, "ann"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.registry.AddUser("work", f.crewFolder, "cara"); err != nil {
		t.Fatal(err)
	}
	// Mark owners cached for owner + ann so ensureCrewVault doesn't try to POST /api/admin/crew-vaults.
	crewVaultCache.Store(f.projectID, crewVaultCached{ID: f.crewVault, Owners: "owner,ann"})
	markCompanyKeysMoved("test")

	crewKey, err := vaultSecretName(f.crewVault, "DEPLOY_API_TOKEN")
	if err != nil {
		t.Fatal(err)
	}
	ownerPersonalKey, err := vaultSecretName("v-personal-owner", "SANDBOX_TEST_TOKEN")
	if err != nil {
		t.Fatal(err)
	}
	annPersonalKey, err := vaultSecretName("v-personal-ann", "ANN_ONLY_TOKEN")
	if err != nil {
		t.Fatal(err)
	}
	caraPersonalKey, err := vaultSecretName("v-personal-cara", "CARA_ONLY_TOKEN")
	if err != nil {
		t.Fatal(err)
	}

	// Custom gateway handling Crew vault GET/POST secrets, personal /api/vaults, and runtime secrets.
	crewSecrets := []string{crewKey}
	crewApps := []map[string]any{
		{"id": "c-1111aaaa", "label": "Linear · Project", "provider": "linear", "status": "active"},
		{"id": "c-2222bbbb", "label": "Notion · Wiki", "provider": "notion", "status": "authentication_required"},
	}
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actor := r.Header.Get("X-CapLayer-Actor")
		switch {
		case r.URL.Path == "/api/vaults/"+f.crewVault && r.Method == http.MethodGet:
			role := ""
			if actor == "owner" || actor == "ann" {
				role = "owner"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"vault_id":     f.crewVault,
				"role":         role,
				"group":        map[string]any{"ID": f.crewVault, "Name": "Project vault", "ProjectRoot": "crew:" + f.projectID, "Owners": []string{"owner", "ann"}},
				"connections":  crewApps,
				"secret_names": crewSecrets,
			})
		case r.URL.Path == "/api/vaults/"+f.crewVault+"/secrets" && r.Method == http.MethodPost:
			if actor != "owner" && actor != "ann" {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			var body struct {
				Name string `json:"Name"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.Name != "" && !slices.Contains(crewSecrets, body.Name) {
				crewSecrets = append(crewSecrets, body.Name)
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		case r.URL.Path == "/api/vaults" && r.Method == http.MethodGet:
			vaults := []any{}
			switch actor {
			case "owner":
				vaults = append(vaults, map[string]any{
					"role":         "owner",
					"group":        map[string]any{"ID": "v-personal-owner", "Name": personalVaultName, "Owners": []string{"owner"}},
					"members":      []string{"owner"},
					"connections":  []map[string]any{{"id": "c-3333cccc", "label": "Owner Slack", "provider": "slack", "status": "active"}, {"id": "c-4444dddd", "label": "Owner Linear", "provider": "linear", "status": "active"}},
					"secret_names": []string{ownerPersonalKey},
				})
			case "ann":
				vaults = append(vaults, map[string]any{
					"role":         "owner",
					"group":        map[string]any{"ID": "v-personal-ann", "Name": personalVaultName, "Owners": []string{"ann"}},
					"members":      []string{"ann"},
					"connections":  []map[string]any{{"id": "c-5555eeee", "label": "Ann Slack", "provider": "slack", "status": "active"}},
					"secret_names": []string{annPersonalKey},
				})
			case "cara":
				vaults = append(vaults, map[string]any{
					"role":         "owner",
					"group":        map[string]any{"ID": "v-personal-cara", "Name": personalVaultName, "Owners": []string{"cara"}},
					"members":      []string{"cara"},
					"connections":  []map[string]any{},
					"secret_names": []string{caraPersonalKey},
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"vaults": vaults})
		case r.URL.Path == "/api/admin/runtime/secrets" && r.Method == http.MethodGet:
			var names []string
			switch actor {
			case "owner":
				names = []string{ownerPersonalKey, "OPENAI_ORG_KEY", "DEPLOY_API_TOKEN"}
			case "ann":
				names = []string{annPersonalKey, "OPENAI_ORG_KEY", "DEPLOY_API_TOKEN"}
			case "cara":
				names = []string{caraPersonalKey, "OPENAI_ORG_KEY", "DEPLOY_API_TOKEN"}
			}
			rows := make([]map[string]string, 0, len(names))
			for _, n := range names {
				rows = append(rows, map[string]string{"name": n})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"secrets": rows})
		default:
			http.NotFound(w, r)
		}
	}))
	defer gw.Close()
	t.Setenv("CAPLAYER_SERVICE_URL", gw.URL)

	managedGlobalsMu.Lock()
	managedGlobals[crewKey] = "dummy-proj-deploy-val"
	managedGlobals[ownerPersonalKey] = "dummy-owner-sandbox-val"
	managedGlobals[annPersonalKey] = "dummy-ann-only-val"
	managedGlobals[caraPersonalKey] = "dummy-cara-only-val"
	managedGlobals["OPENAI_ORG_KEY"] = "dummy-company-openai-val"
	managedGlobals["DEPLOY_API_TOKEN"] = "dummy-company-deploy-val"
	managedGlobalsMu.Unlock()

	findGroup := func(inv projectVaultInventory, id string) *projectVaultGroup {
		for i := range inv.Vaults {
			if inv.Vaults[i].ID == id {
				return &inv.Vaults[i]
			}
		}
		return nil
	}

	// Capture logOnChange output cleanly.
	logOnChangeLast.Range(func(k, _ any) bool { logOnChangeLast.Delete(k); return true })
	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)

	// 1. Owner view
	ownerCtx := claimsCtx("owner")
	ownerInv, err := f.api.projectVaultInventory(ownerCtx, "owner", f.crewRoot)
	if err != nil {
		t.Fatalf("owner projectVaultInventory failed: %v", err)
	}
	if !ownerInv.ProjectVaultMode || ownerInv.ProjectPlace != "server" || ownerInv.CrewID != f.projectID || ownerInv.Role != crewRoleOwner || !ownerInv.CanEditProjectVault {
		t.Fatalf("unexpected owner header fields: %+v", ownerInv)
	}
	if !strings.Contains(logs.String(), "[PROJECT_VAULT] event=panel_state") || !strings.Contains(logs.String(), "personal_collapsed=true") {
		t.Fatalf("expected panel_state logOnChange line, got:\n%s", logs.String())
	}
	// Second identical poll must stay quiet (logOnChange).
	logs.Reset()
	if _, err := f.api.projectVaultInventory(ownerCtx, "owner", f.crewRoot); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(logs.String(), "event=panel_state") {
		t.Fatalf("unchanged poll should stay quiet via logOnChange, got:\n%s", logs.String())
	}

	projG := findGroup(ownerInv, "project_vault")
	if projG == nil || len(projG.Items) != 3 {
		t.Fatalf("owner project_vault group = %+v, want 2 apps + 1 key", projG)
	}
	for _, it := range projG.Items {
		if it.CanSelect || !it.CanRemove {
			t.Fatalf("owner project_vault item should have CanSelect=false, CanRemove=true: %+v", it)
		}
		if it.Kind == "shared_secret" && !it.CanReveal {
			t.Fatalf("owner project_vault secret should have CanReveal=true: %+v", it)
		}
	}
	compG := findGroup(ownerInv, "company")
	if compG == nil || len(compG.Items) != 2 {
		t.Fatalf("company group = %+v, want 2 company keys", compG)
	}
	for _, it := range compG.Items {
		if it.Name == "DEPLOY_API_TOKEN" && !it.OverriddenByProject {
			t.Fatalf("DEPLOY_API_TOKEN company key should be OverriddenByProject=true: %+v", it)
		}
		if it.Name == "OPENAI_ORG_KEY" && it.OverriddenByProject {
			t.Fatalf("OPENAI_ORG_KEY should not be overridden: %+v", it)
		}
	}
	yoursG := findGroup(ownerInv, "yours")
	if yoursG == nil || !yoursG.Collapsed {
		t.Fatalf("owner personal vault group must start collapsed on online projects: %+v", yoursG)
	}
	foundCopyable, foundShadowedApp := false, false
	for _, it := range yoursG.Items {
		if it.Location != "server" {
			t.Fatalf("server personal item missing location=server: %+v", it)
		}
		if it.Name == "SANDBOX_TEST_TOKEN" && it.CanCopyToProject {
			foundCopyable = true
		}
		if it.Name == "Owner Linear" && it.OverriddenByProject {
			foundShadowedApp = true
		}
	}
	if !foundCopyable || !foundShadowedApp {
		t.Fatalf("expected copyable SANDBOX_TEST_TOKEN (%t) and shadowed Owner Linear (%t): %+v", foundCopyable, foundShadowedApp, yoursG.Items)
	}
	if !canRevealGlobalSecret(ownerCtx, "owner", crewKey) {
		t.Fatal("owner must be allowed to reveal Project vault secret")
	}
	// Personal selection checkboxes must be refused on online server Crews.
	if _, err := f.api.selectProjectVaultItem(ownerCtx, "owner", f.crewRoot, "all_vault_apps", "", true); err == nil {
		t.Fatal("selectProjectVaultItem(all_vault_apps) succeeded on server Crew")
	}

	// 2. Co-owner view (equal Project vault rights, isolated personal vault)
	annCtx := claimsCtx("ann")
	annInv, err := f.api.projectVaultInventory(annCtx, "ann", f.crewRoot)
	if err != nil {
		t.Fatalf("co-owner projectVaultInventory failed: %v", err)
	}
	if annInv.Role != crewRoleCoOwner || !annInv.CanEditProjectVault {
		t.Fatalf("co-owner should have edit access: %+v", annInv)
	}
	annRaw, _ := json.Marshal(annInv)
	if strings.Contains(string(annRaw), "SANDBOX_TEST_TOKEN") || strings.Contains(string(annRaw), "Owner Slack") {
		t.Fatalf("owner's personal items leaked to co-owner: %s", annRaw)
	}
	if !canRevealGlobalSecret(annCtx, "ann", crewKey) {
		t.Fatal("co-owner must be allowed to reveal Project vault secret")
	}

	// 3. Project User view (read-only Project vault, no reveal/remove/copy-to-project)
	caraCtx := claimsCtx("cara")
	caraInv, err := f.api.projectVaultInventory(caraCtx, "cara", f.crewRoot)
	if err != nil {
		t.Fatalf("User projectVaultInventory failed: %v", err)
	}
	if caraInv.Role != crewRoleUser || caraInv.CanEditProjectVault {
		t.Fatalf("User must have Role=user, CanEditProjectVault=false: %+v", caraInv)
	}
	caraProj := findGroup(caraInv, "project_vault")
	if caraProj == nil || len(caraProj.Items) != 3 {
		t.Fatalf("User should still see Project vault items (read-only): %+v", caraProj)
	}
	for _, it := range caraProj.Items {
		if it.CanReveal || it.CanRemove || it.CanSelect {
			t.Fatalf("User got forbidden capability on Project vault item: %+v", it)
		}
	}
	caraYours := findGroup(caraInv, "yours")
	if caraYours == nil || !caraYours.Collapsed {
		t.Fatalf("User personal vault must start collapsed: %+v", caraYours)
	}
	for _, it := range caraYours.Items {
		if it.CanCopyToProject {
			t.Fatalf("User must not get CanCopyToProject: %+v", it)
		}
	}
	if canRevealGlobalSecret(caraCtx, "cara", crewKey) {
		t.Fatal("User was allowed to reveal Project vault secret")
	}
	if _, err := f.api.copyPersonalSecretToProjectVault(caraCtx, "cara", f.crewRoot, "CARA_ONLY_TOKEN"); err == nil {
		t.Fatal("User copied secret into Project vault")
	}

	// 4. Stranger is refused completely.
	if _, err := f.api.projectVaultInventory(claimsCtx("zed"), "zed", f.crewRoot); err == nil {
		t.Fatal("stranger opened server Crew Vault inventory")
	}

	// 5. Owner copies personal key into Project vault -> triggers new logOnChange panel_state line.
	logs.Reset()
	updated, err := f.api.copyPersonalSecretToProjectVault(ownerCtx, "owner", f.crewRoot, ownerPersonalKey)
	if err != nil {
		t.Fatalf("owner copyPersonalSecretToProjectVault failed: %v", err)
	}
	updatedProj := findGroup(updated, "project_vault")
	if updatedProj == nil || !slices.ContainsFunc(updatedProj.Items, func(i projectVaultItem) bool { return i.Kind == "shared_secret" && i.Name == "SANDBOX_TEST_TOKEN" }) {
		t.Fatalf("copied secret missing from Project vault: %+v", updatedProj)
	}
	if !strings.Contains(logs.String(), "event=panel_state") || !strings.Contains(logs.String(), "project_keys=2") {
		t.Fatalf("expected updated panel_state logOnChange after adding key, got:\n%s", logs.String())
	}
}
