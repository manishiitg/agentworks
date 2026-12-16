package server

import (
	"bytes"
	"context"
	"github.com/gorilla/mux"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/manishiitg/mcpagent/agent/codeexec"
)

// joinCrewTeam makes exactly these people the co-owners of the server Crew at folder: the only builders besides its main
// owner (owner, 21 Nov: a Crew on the server has co-owners and no Team). No people removes them all.
func joinCrewTeam(t *testing.T, folder string, people ...string) {
	t.Helper()
	ensureProjectStateRoot(t)
	rec, found := defaultProjectOwners().Lookup(crewProfileID, folder)
	if !found || rec.ProjectID == "" {
		t.Fatalf("Crew %s needs a registered project id to have co-owners", folder)
	}
	for _, id := range rec.CoOwners {
		if _, err := defaultProjectOwners().RemoveCoOwner(crewProfileID, folder, id); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range people {
		if _, err := defaultProjectOwners().AddCoOwner(crewProfileID, folder, id); err != nil {
			t.Fatal(err)
		}
	}
}

// A joined Team member has the main owner's PERMISSIONS on the Crew (build, files, the Builder), while IDENTITY stays the
// main owner's.
func TestCrewTeamMemberHasPermissionsButNotIdentity(t *testing.T) {
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","email":"owner@example.com","products":["work"]},{"id":"co","username":"co","email":"co@example.com","products":["work"]},{"id":"ann","username":"ann","email":"ann@example.com","products":["work"]},{"id":"nowork","username":"nowork","email":"nowork@example.com","products":["agentworks"]}]}`)
	if name := crewOwnerDisplayName("owner"); name != "owner@example.com" {
		t.Fatalf("tab controller is not identified by email: %q", name)
	}
	registry := newTestRegistry(t)
	prev := defaultProjectOwnersOverride
	defaultProjectOwnersOverride = registry
	t.Cleanup(func() {
		defaultProjectOwnersOverride = prev
		crewOwners.mu.Lock()
		crewOwners.entries = map[string]crewOwnerEntry{}
		crewOwners.mu.Unlock()
	})
	const folder = "demo-12345678"
	root := "Crew/" + folder
	if err := registry.Register(projectOwnerRecord{Product: "work", Folder: folder, ProjectID: "demo-proj", OwnerID: "owner", Shared: true}); err != nil {
		t.Fatal(err)
	}
	if err := registry.SetPrivate("work", folder, true); err != nil {
		t.Fatal(err)
	}
	joinCrewTeam(t, folder, "co")
	// Roles, on a PRIVATE Crew: the co-owner still sees and builds it; a stranger does not.
	for user, want := range map[string]string{"owner": crewRoleOwner, "co": crewRoleCoOwner, "ann": crewRoleNone} {
		if got := crewRoleOf(root, user); got != want {
			t.Fatalf("role of %s = %q, want %q", user, got, want)
		}
	}
	// Permission: owner and co-owner; identity (the owner's own browser, mailbox): the main owner only.
	if !crewProjectOwnedByCaller("co", root) || crewProjectOwnedByCallerStrict("co", root) || !crewProjectOwnedByCallerStrict("owner", root) || crewProjectOwnedByCaller("ann", root) {
		t.Fatal("permission and identity predicates disagree with the co-owner rules")
	}
	if owner, ok := crewProjectOwnerID(root); !ok || owner != "owner" {
		t.Fatalf("a co-owner changed whose Crew it is: %q", owner)
	}
	// A co-owner's Builder chat opens the Crew's folder (tool registration needs it); a stranger's does not.
	if _, err := cleanAgentProfileWorkspace(root, "co"); err != nil {
		t.Fatalf("co-owner refused the Crew folder: %v", err)
	}
	if _, err := cleanAgentProfileWorkspace(root, "ann"); err == nil {
		t.Fatal("a stranger opened the Crew folder")
	}
	// Joining one Crew gives nothing in the same owner's other Crews.
	if err := registry.Register(projectOwnerRecord{Product: "work", Folder: "sibling-12345678", ProjectID: "sibling-proj", OwnerID: "owner", Shared: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := cleanAgentProfileWorkspace("Crew/sibling-12345678", "co"); err == nil {
		t.Fatal("a Team member opened the owner's sibling Crew")
	}
	ref := crewPathRef{Root: root, OwnerID: "owner", Shared: true}
	if got := crewAccessFor(&UserClaims{UserID: "co", Username: "co"}, ref); got != crewAccessOwner {
		t.Fatalf("co-owner access = %v, want owner", got)
	}
	if got := (&StreamingAPI{}).crewBrowserAccess(&UserClaims{UserID: "co"}, root); got != WorkflowAccessOwner {
		t.Fatalf("co-owner browser access: %v", got)
	}
	request := httptest.NewRequest(http.MethodGet, "/", nil).WithContext(context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "co"}))
	if scope, err := personalConnectionItemScope(request, root, false, "Google", "Google apps"); err != nil || scope.Workspace != root {
		t.Fatalf("co-owner project accounts: %+v %v", scope, err)
	}
	if got := crewAccessFor(&UserClaims{UserID: "ann", Username: "ann"}, ref); got != crewAccessNone {
		t.Fatalf("a stranger on a private Crew got access %v", got)
	}
	// The Crew's files through the raw workspace proxy: the co-owner reaches them, a stranger does not.
	if workspaceProxyPathIsOtherUser(root+"/instructions.md", "co") || !workspaceProxyPathIsOtherUser(root+"/instructions.md", "ann") {
		t.Fatal("the workspace proxy gate ignores co-owners")
	}

	// The main owner as the owner registry reads it.
	crewOwners.mu.Lock()
	crewOwners.entries = map[string]crewOwnerEntry{}
	crewOwners.read = func(_ context.Context, r string) string {
		if r == root {
			return "owner"
		}
		return ""
	}
	crewOwners.mu.Unlock()
	t.Cleanup(func() { crewOwners.mu.Lock(); crewOwners.read = nil; crewOwners.mu.Unlock() })

	// Every owner reads every Builder conversation on disk (owner, 2026-10-16); readers read none.
	if crewBuilderDiskHiddenFromUser("co", root) || crewBuilderDiskHiddenFromUser("owner", root) || !crewBuilderDiskHiddenFromUser("ann", root) {
		t.Fatal("Builder conversation transcripts must be readable by every owner and by no reader")
	}
}

// Who builds besides the main owner depends on where the Crew lives (owner, 21 Nov). A Crew on the server: its
// co-owners, never its Team. A Mac Crew's online copy: its Team's joined members while the Team is on (5 Nov), never a
// co_owners entry; an invite, Team off or removal takes it away at once.
func TestCrewTeamMemberBuildsLikeCoOwnerOnlyWhileJoined(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","products":["work"]},{"id":"ann","username":"ann","email":"ann@example.com","products":["work"]},{"id":"bob","username":"bob","email":"bob@example.com","products":["work"]},{"id":"cara","username":"cara","email":"cara@example.com","products":["work"]}]}`)
	registry := newTestRegistry(t)
	prev := defaultProjectOwnersOverride
	defaultProjectOwnersOverride = registry
	t.Cleanup(func() { defaultProjectOwnersOverride = prev })
	const folder = "team-12345678"
	root := "Crew/" + folder
	if err := registry.Register(projectOwnerRecord{Product: "work", Folder: folder, OwnerID: "owner", Shared: true, ProjectID: "team-proj"}); err != nil {
		t.Fatal(err)
	}
	save := func(on, invited bool, people ...string) {
		t.Helper()
		team := crewTeam{ProjectID: "team-proj", OwnerID: "owner", On: on, People: []crewTeamPerson{}}
		for _, id := range people {
			team.People = append(team.People, crewTeamPerson{UserID: id, Invited: invited})
		}
		if err := writeCrewTeam(team); err != nil {
			t.Fatal(err)
		}
	}
	ref := crewPathRef{Root: root, OwnerID: "owner", Shared: true}
	// On the server: ann is a co-owner, bob a joined member of a Team left over from before; only ann builds it.
	if !crewLivesOnServer("team-proj") {
		t.Fatal("a Crew made on the server is not treated as one")
	}
	if _, err := registry.AddCoOwner("work", folder, "ann"); err != nil {
		t.Fatal(err)
	}
	save(true, false, "bob")
	if !crewProjectOwnedByCaller("ann", root) || crewRoleOf(root, "ann") != crewRoleCoOwner || crewAccessFor(&UserClaims{UserID: "ann", Username: "ann"}, ref) != crewAccessOwner {
		t.Fatal("a co-owner of a server Crew cannot build it")
	}
	if crewProjectOwnedByCaller("bob", root) || crewProjectOwnedByCallerStrict("ann", root) {
		t.Fatal("a Team member built a server Crew, or a co-owner became its owner")
	}
	// A User (owner, 25 Nov: a role with limited permission; co-owners always change everything): cara works in the
	// project but her turns cannot write its instructions, skills, settings or the extra paths the owner locked; other
	// files stay writable. ann, a co-owner, is never locked.
	if _, err := registry.AddUser("work", folder, "cara"); err != nil {
		t.Fatal(err)
	}
	if err := registry.SetUserLockedPaths("work", folder, "cara", cleanCrewLockedPaths([]string{"briefs/", "../escape"})); err != nil {
		t.Fatal(err)
	}
	if err := registry.SetUserLockedPaths("work", folder, "ann", nil); err == nil {
		t.Fatal("set locked paths for someone who is not a user")
	}
	blocked := crewSetupLockedWritePaths(root, "cara")
	if !crewProjectOwnedByCaller("cara", root) || crewRoleOf(root, "cara") != crewRoleUser || !slices.Contains(blocked, root+"/PROJECT_INSTRUCTIONS.md") || !slices.Contains(blocked, root+"/skills") || !slices.Contains(blocked, root+"/briefs") {
		t.Fatalf("a user's blocked writes = %v", blocked)
	}
	for _, p := range blocked {
		// "../escape" is cleaned to a path inside the project; nothing may point outside it.
		if p == root+"/notes.md" || strings.Contains(p, "..") || !strings.HasPrefix(p, root+"/") {
			t.Fatalf("a user is blocked from %q", p)
		}
	}
	if crewSetupLocked(root, "owner") || crewSetupLocked(root, "ann") || len(crewSetupLockedWritePaths(root, "ann")) > 0 {
		t.Fatal("the owner's or a co-owner's setup is locked")
	}
	if slices.Contains(crewCoOwnersOnly(root), "cara") || !slices.Contains(crewCoOwnersOnly(root), "ann") {
		t.Fatalf("co-owners list = %v", crewCoOwnersOnly(root))
	}
	// A User's turn gets the project's keys (#4008): cara is not a vault owner, so her turn reads the Crew vault as the
	// main owner, and only rows from that Crew vault, never the owner's own same-named key. A co-owner and a stranger
	// read as themselves.
	crewVaultContentsCache.Store("team-proj", crewVaultContentsCached{at: time.Now()})
	t.Cleanup(func() { forgetCrewVaultContents("team-proj") })
	vaultCtx := withCrewVaultScope(context.Background(), crewVaultID("team-proj"))
	if crewVaultReader(vaultCtx, "cara") != "owner" || crewVaultReader(vaultCtx, "ann") != "ann" || crewVaultReader(vaultCtx, "zed") != "zed" || crewVaultReader(context.Background(), "cara") != "cara" {
		t.Fatal("a User does not read the project vault as its main owner, or someone else does")
	}
	crewKey, err := vaultSecretName(crewVaultID("team-proj"), "FAL_AI_KEY")
	if err != nil {
		t.Fatal(err)
	}
	ownKey, _ := vaultSecretName("v-owner-personal", "FAL_AI_KEY")
	if rows := crewVaultRowsOnly(vaultCtx, []globalSecretEntry{{Name: ownKey}, {Name: crewKey}}); len(rows) != 1 || rows[0].Name != crewKey {
		t.Fatalf("a User's rows from the owner's Vault = %v", rows)
	}
	// The same for apps: only the Crew vault's picked apps, never one of the owner's own.
	if apps := crewVaultAppRowsOnly([]vaultRuntimeServer{{ID: "owner-mail"}, {ID: "crew-drive"}}, []string{vaultServerName("crew-drive"), "none"}); len(apps) != 1 || apps[0].ID != "crew-drive" {
		t.Fatalf("a User's apps from the owner's Vault = %v", apps)
	}
	// Company keys reach everyone on the server, a User's turn included, once the one-time move has run (#4148); the
	// project's own key wins on the same name, and only Vault admins add one.
	previousGlobals := managedGlobals
	managedGlobals = map[string]string{"COMPANY_KEY": "company-value", "FAL_AI_KEY": "company-fal"}
	t.Cleanup(func() { managedGlobals = previousGlobals })
	companyRows := []globalSecretEntry{{Name: ownKey}, {Name: crewKey}, {Name: "COMPANY_KEY"}}
	if rows := crewVaultRowsOnly(vaultCtx, companyRows); len(rows) != 1 {
		t.Fatalf("a group key reached a User before the move: %v", rows)
	}
	markCompanyKeysMoved("test")
	if rows := crewVaultRowsOnly(vaultCtx, companyRows); len(rows) != 2 || rows[1].Name != "COMPANY_KEY" {
		t.Fatalf("a User's turn rows with company keys on = %v", rows)
	}
	if names := withProjectCompanyKeys([]string{crewKey}); !slices.Equal(names, []string{crewKey, "COMPANY_KEY"}) {
		t.Fatalf("project keys with company keys = %v (the project's own FAL_AI_KEY must win)", names)
	}
	if _, _, err := (&StreamingAPI{}).saveProjectSecret(context.Background(), "cara", root, "NEW_KEY", "value", secretPlaceCompany); err == nil || !strings.Contains(err.Error(), "Vault admins") {
		t.Fatalf("a non-admin added a company key: %v", err)
	}
	// A key given in this project's chat goes to its project vault, the only vault it reads (#4144: it went to the
	// person's own Vault and never arrived); a User may not add one there.
	if defaultSecretPlace(root) != secretPlaceProject {
		t.Fatal("an online project's new keys do not go to its project vault")
	}
	if _, _, err := (&StreamingAPI{}).saveProjectSecret(context.Background(), "cara", root, "NEW_KEY", "value", ""); err == nil || !strings.Contains(err.Error(), "owner and co-owners") {
		t.Fatalf("a User added a key to the project vault: %v", err)
	}
	// Your own keys in your own chat (#4165): only a turn the person typed gets them; a schedule, webhook, bot, agent
	// message or someone else's ask does not. The project's key wins on the same name; the person's own key wins over a
	// company key.
	for _, tc := range []struct {
		trigger, session, bot, sharedSender string
		askOnly, want                       bool
	}{
		{"", "chat-1", "", "", false, true},
		{"manual", "chat-1", "", "", false, true},
		{"cron", "chat-1", "", "", false, false},
		{"", "schedule-1", "", "", false, false},
		{"agent_message", "chat-1", "", "", false, false},
		{"", "chat-1", "slack", "", false, false},
		{"", "chat-1", "", "", true, false},
		{"", "chat-1", "", "teammate-1", false, false},
		{"manual", "chat-1", "", "teammate-1", false, false},
	} {
		if got := personTypedChatTurn(context.Background(), QueryRequest{TriggeredBy: tc.trigger, BotPlatform: tc.bot, SharedAgentSender: tc.sharedSender}, tc.session, tc.askOnly); got != tc.want {
			t.Fatalf("typed turn %+v = %v, want %v", tc, got, tc.want)
		}
	}
	merged := mergeOwnChatKeys([]resolvedSecret{{Name: "FAL_AI_KEY", Value: "project"}, {Name: "OPENAI_API_KEY", Value: "company"}}, []resolvedSecret{{Name: "FAL_AI_KEY", Value: "mine"}, {Name: "OPENAI_API_KEY", Value: "mine"}, {Name: "NOTION_TOKEN", Value: "mine"}}, map[string]bool{"FAL_AI_KEY": true})
	if got := map[string]string{}; len(merged) == 3 {
		for _, s := range merged {
			got[s.Name] = s.Value
		}
		if got["FAL_AI_KEY"] != "project" || got["OPENAI_API_KEY"] != "mine" || got["NOTION_TOKEN"] != "mine" {
			t.Fatalf("own keys merged = %v", got)
		}
	} else {
		t.Fatalf("own keys merged = %v", merged)
	}
	// A turn nobody typed keeps only the project's and company keys.
	if out := (&StreamingAPI{}).withOwnChatKeys(context.Background(), "cara", root, false, []resolvedSecret{{Name: "A", Value: "a"}}); len(out) != 1 {
		t.Fatalf("an automated turn got personal keys: %v", out)
	}
	// Your own apps (#4165 + #4560): gated per turn in discovery and handleVaultRuntimeMCP so switching between
	// typed and automated turns keeps the warm CLI and prompt cache instead of forcing a rebuild.
	t.Run("own_apps_per_turn_gate", func(t *testing.T) {
		recordLaunchedVaultApps("chat-own-apps", "cara", "cara", nil, map[string]string{"vault_mine": "Mine"}, true, nil)
		installOwnChatAppServerGuard("chat-own-apps", "cara", map[string]bool{"vault_mine": true, "vault_mine__scope_0123456789abcdef0123456789abcdef": true})
		t.Cleanup(func() { codeexec.SetSessionServerGuard("chat-own-apps", nil); ownChatTurns.Delete("chat-own-apps") })
		markOwnChatTurn("chat-own-apps", "cara", root, false)
		if (&StreamingAPI{}).vaultAppsReloadDue(context.Background(), "chat-own-apps", QueryRequest{TriggeredBy: "cron"}) {
			t.Fatal("personal Vault app toggled a CLI rebuild instead of gating per turn")
		}
		if codeexec.IsSessionServerAllowed("chat-own-apps", "vault_mine") || codeexec.IsSessionServerAllowed("chat-own-apps", "vault_mine__scope_0123456789abcdef0123456789abcdef") {
			t.Fatal("non-typed turn exposed personal Vault app to discovery")
		}
		if !codeexec.IsSessionServerAllowed("chat-own-apps", "vault_proj") {
			t.Fatal("session server guard hid a project Vault app")
		}
		// Execution boundary: handleVaultRuntimeMCP refuses OwnApp tokens on non-typed turns and allows them on typed turns.
		gatewayHit := false
		gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gatewayHit = true
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		}))
		defer gw.Close()
		secret := strings.Repeat("k", 32)
		t.Setenv("CAPLAYER_SERVICE_URL", gw.URL)
		t.Setenv("CAPLAYER_SERVICE_TOKEN", secret)
		t.Setenv("CAPLAYER_SERVICE_TOKEN_FILE", "")
		t.Setenv("MULTI_USER_MODE", "false")
		ownToken := signVaultDelegation(secret, vaultDelegation{Person: "cara", Connector: "mine", Session: "chat-own-apps", OwnApp: true, Expires: time.Now().Add(time.Hour).Unix()})
		callRuntime := func() *httptest.ResponseRecorder {
			req := httptest.NewRequest(http.MethodPost, "/internal/vault/mcp", strings.NewReader(`{}`))
			req.Header.Set("Authorization", "Bearer "+ownToken)
			rec := httptest.NewRecorder()
			(&StreamingAPI{}).handleVaultRuntimeMCP(rec, req)
			return rec
		}
		if rec := callRuntime(); rec.Code != http.StatusForbidden || gatewayHit {
			t.Fatalf("non-typed turn reached personal Vault app: status=%d hit=%t body=%q", rec.Code, gatewayHit, rec.Body.String())
		}
		// Another person typing in the session must not unlock cara's personal app either.
		markOwnChatTurn("chat-own-apps", "ann", root, true)
		if codeexec.IsSessionServerAllowed("chat-own-apps", "vault_mine") {
			t.Fatal("another person's typed turn exposed cara's personal app")
		}
		if rec := callRuntime(); rec.Code != http.StatusForbidden || gatewayHit {
			t.Fatalf("another person's typed turn reached cara's personal app: status=%d hit=%t", rec.Code, gatewayHit)
		}
		// When cara types in her own chat, discovery opens and execution passes the own-app gate.
		markOwnChatTurn("chat-own-apps", "cara", root, true)
		if !codeexec.IsSessionServerAllowed("chat-own-apps", "vault_mine") || !codeexec.IsSessionServerAllowed("chat-own-apps", "vault_mine__scope_0123456789abcdef0123456789abcdef") {
			t.Fatal("cara's typed turn could not discover her own personal Vault app")
		}
		// Without an event store / registered session owner, mcpSessionPerson returns "" so handleVaultRuntimeMCP rejects
		// only at the later session-ownership check — never at the own-app gate.
		if rec := callRuntime(); strings.Contains(rec.Body.String(), "personal Vault apps") {
			t.Fatalf("cara's typed turn was blocked by the own-app gate: status=%d body=%q", rec.Code, rec.Body.String())
		}
	})
	// The same lock outside chat (#3796): a direct MCP setup tool is refused for cara while its read action, a co-owner
	// and the owner stay open, and the website's file proxy refuses her write to the instructions but not a work file.
	if crewSetupLockExternalRefusal("cara", "install_skill", "install", map[string]any{"crew_id": "team-proj"}) == "" {
		t.Fatal("a user installed a skill over MCP")
	}
	if crewSetupLockExternalRefusal("cara", "install_skill", "list", map[string]any{"crew_id": "team-proj"}) != "" || crewSetupLockExternalRefusal("ann", "install_skill", "install", map[string]any{"crew_id": "team-proj"}) != "" || crewSetupLockExternalRefusal("owner", "install_skill", "install", map[string]any{"crew_id": "team-proj"}) != "" {
		t.Fatal("the lock refused a read, a co-owner or the owner")
	}
	proxyPut := func(user, rel string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPut, "/api/wp/api/documents/"+root+"/"+rel, strings.NewReader(`{"content":"x"}`))
		r.Header.Set("Content-Type", "application/json")
		r = r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: user, Username: user}))
		w := httptest.NewRecorder()
		workspaceProxyHandler().ServeHTTP(w, r)
		return w
	}
	if w := proxyPut("cara", "PROJECT_INSTRUCTIONS.md"); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "controls this project's setup") {
		t.Fatalf("a user's instructions write through the website = %d %q", w.Code, w.Body.String())
	}
	if w := proxyPut("cara", "notes.md"); strings.Contains(w.Body.String(), "controls this project's setup") {
		t.Fatal("a user was refused an ordinary file")
	}
	if w := proxyPut("ann", "PROJECT_INSTRUCTIONS.md"); strings.Contains(w.Body.String(), "controls this project's setup") {
		t.Fatal("a co-owner was refused the instructions")
	}
	// #5390: the lock also holds when the setup path is in the body, not the URL: an upload into a setup folder or of a
	// setup file into the project folder, a move onto a setup file, and a folder copy into skills.
	proxyCall := func(user, method, route, contentType string, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/wp/"+route, strings.NewReader(body))
		r.Header.Set("Content-Type", contentType)
		r = r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: user, Username: user}))
		w := httptest.NewRecorder()
		workspaceProxyHandler().ServeHTTP(w, r)
		return w
	}
	upload := func(user, folder, name string) *httptest.ResponseRecorder {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		_ = form.WriteField("folder_path", folder)
		part, _ := form.CreateFormFile("file", name)
		_, _ = part.Write([]byte("x"))
		_ = form.Close()
		return proxyCall(user, http.MethodPost, "api/upload", form.FormDataContentType(), body.String())
	}
	for name, w := range map[string]*httptest.ResponseRecorder{
		"upload into skills":        upload("cara", root+"/skills/x", "SKILL.md"),
		"upload AGENTS.md":          upload("cara", root, "AGENTS.md"),
		"move onto CLAUDE.md":       proxyCall("cara", http.MethodPost, "api/documents/"+root+"/notes.md/move", "application/json", `{"destination_path":"`+root+`/CLAUDE.md"}`),
		"copy a folder into skills": proxyCall("cara", http.MethodPost, "api/folders/copy", "application/json", `{"source_path":"`+root+`/briefs","destination_path":"`+root+`/skills/briefs"}`),
	} {
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "controls this project's setup") {
			t.Errorf("%s by a locked user = %d %q", name, w.Code, w.Body.String())
		}
	}
	if w := upload("cara", root, "notes.md"); strings.Contains(w.Body.String(), "controls this project's setup") {
		t.Fatal("a user was refused an ordinary upload")
	}
	if w := upload("ann", root, "AGENTS.md"); strings.Contains(w.Body.String(), "controls this project's setup") {
		t.Fatal("a co-owner was refused a setup upload")
	}
	// Making cara a co-owner lifts the lock; removing ann as co-owner ends her access.
	if _, err := registry.AddCoOwner("work", folder, "cara"); err != nil {
		t.Fatal(err)
	}
	if crewSetupLocked(root, "cara") {
		t.Fatal("a user made co-owner is still locked")
	}
	if _, err := registry.RemoveCoOwner("work", folder, "ann"); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.RemoveCoOwner("work", folder, "cara"); err != nil {
		t.Fatal(err)
	}
	if crewProjectOwnedByCaller("ann", root) {
		t.Fatal("a removed co-owner still builds the Crew")
	}
	// The online copy of a Mac Crew keeps its Team.
	if err := crewroot.WriteSync("team-proj", crewroot.SyncBinding{Mode: "relay", Side: "server", Editing: "local", PairID: "owner-pair", PeerProjectID: "mac-crew"}); err != nil {
		t.Fatal(err)
	}
	if crewLivesOnServer("team-proj") {
		t.Fatal("a Mac Crew's online copy is treated as a server Crew")
	}
	for _, tc := range []struct {
		name          string
		on, invited   bool
		people        []string
		wantCoOwnerOf bool
	}{{"invited", true, true, []string{"ann"}, false}, {"joined", true, false, []string{"ann"}, true}, {"team off", false, false, []string{"ann"}, false}, {"removed", true, false, nil, false}} {
		save(tc.on, tc.invited, tc.people...)
		if got := crewProjectOwnedByCaller("ann", root); got != tc.wantCoOwnerOf {
			t.Fatalf("%s: ann builds the Crew = %v, want %v", tc.name, got, tc.wantCoOwnerOf)
		}
		if crewProjectOwnedByCallerStrict("ann", root) {
			t.Fatalf("%s: a team member became the owner", tc.name)
		}
	}
	if _, err := registry.AddCoOwner("work", folder, "bob"); err != nil {
		t.Fatal(err)
	}
	if crewProjectOwnedByCaller("bob", root) || crewRoleOf(root, "bob") == crewRoleCoOwner {
		t.Fatal("a co_owners entry gave builder access to a Mac Crew's online copy")
	}
	if err := writeCrewTeam(crewTeam{ProjectID: "team-proj", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "ann"}}, Folder: crewTeamFolder{ID: "f1", Folders: []string{"team"}}}); err != nil {
		t.Fatal(err)
	}
	// A Mac Crew: a member on the web works in their own copy in the Crew's folder, team-copies/<member>/.
	if got, want := crewTeamMemberFilesPath("ann", root), root+"/team-copies/ann"; got != want {
		t.Fatalf("member Files root on a Mac Crew = %q, want %q", got, want)
	}
	// team-copies/ is never shared or synced, even if explicitly selected, and Files lists only a member's own copy.
	selected := crewTeamFolder{ID: "f2", Folders: []string{"team", "team-copies"}}
	if selected.holds("team-copies/ann/notes.md") || selected.walks("team-copies") || crewTeamAllowed("team-copies/ann/notes.md") || !selected.holds("team/notes.md") {
		t.Fatal("team-copies/ is part of a Team share")
	}
	for _, tc := range []struct {
		entry, listing, user string
		hidden               bool
	}{
		{root + "/team-copies", root, "owner", true},
		{root + "/team-copies/ann", root, "ann", true},
		{root + "/team-copies/ann/notes.md", root + "/team-copies/ann", "ann", false},
		{root + "/team-copies/ann/notes.md", root + "/team-copies/ann", "bob", true},
		{root + "/notes.md", root, "owner", false},
	} {
		if got := crewroot.TeamCopyHidden(tc.entry, tc.listing, tc.user); got != tc.hidden {
			t.Fatalf("Files listing of %q in %q for %s: hidden=%v, want %v", tc.entry, tc.listing, tc.user, got, tc.hidden)
		}
	}
}

// testMacPair is the owner's Mac for a Crew marked with macCrewOnlineCopy; adminRequest sends it.
const testMacPair = "test-owner-mac"

// macCrewOnlineCopy marks project as the server's copy of a Mac Crew: only such a Crew has a Team (owner, 21 Nov; a Crew
// made on the server has co-owners instead). The owner's Team changes then come from their Mac (testMacPair).
func macCrewOnlineCopy(t *testing.T, project string) {
	t.Helper()
	if err := crewroot.WriteSync(project, crewroot.SyncBinding{Mode: "relay", Side: "server", Editing: "local", PairID: testMacPair, PeerProjectID: "mac-" + project}); err != nil {
		t.Fatal(err)
	}
}

// #4774 (owner, 29 Nov): in a server project the owner and a co-owner message each other's agents shown in the menu,
// with no Team; a User does not, and losing the seat ends an existing thread's delivery and replies.
func TestServerCoOwnersReachEachOthersAgents(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","role":"member","products":["work"]},{"id":"other","username":"other","role":"member","products":["work"]}]}`)
	activateTestAccounts(t, "other")
	if _, err := defaultProjectOwners().AddCoOwner("work", "test-team", "other"); err != nil {
		t.Fatal(err)
	}
	resetCrewOwnerCache()
	profile, err := f.api.agentProfiles.Resolve("work", 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	chat := func(person, key string) ProductConversationRecord {
		t.Helper()
		ctx := internalBotRequestContext(t.Context(), person)
		binding, _, err := resolveConversationBindingForUser(ctx, person, profile, key)
		if err != nil {
			t.Fatal(err)
		}
		record, err := defaultProductConversationRegistryStore().resolveOrCreate(ctx, person, profile, binding, "")
		if err != nil {
			t.Fatal(err)
		}
		return record
	}
	ownerChat, otherChat := chat("owner", "team:chat:lead"), chat("other", "team:chat:helper")
	ownerCtx, otherCtx := internalBotRequestContext(t.Context(), "owner"), internalBotRequestContext(t.Context(), "other")
	share := func(ctx context.Context, person, key, mode string) error {
		return applyCrewTeamAgentRule(ctx, "team", person, crewTeamAgentRuleChange{Key: key, Pair: &mode})
	}
	// #8197: creating or discovering an agent does not pair it automatically.
	if inTeam, _ := crewServerCoOwnerRule("team", "owner", ownerChat.ConversationKey); inTeam {
		t.Fatal("an older online agent never registered was shared")
	}
	crewServerRegisterNewAgent(ownerCtx, "team", "owner", ownerChat.ConversationKey, "Lead")
	if a, ok := crewServerProjectAgent("team", "owner", ownerChat.ConversationKey); !ok || !a.private() {
		t.Fatal("new online agent not registered as private")
	}
	if err := share(ownerCtx, "owner", ownerChat.ConversationKey, crewTeamAudienceWholeTeam); err != nil {
		t.Fatal(err)
	}
	// Finding an older agent (the owner's agent list registers what it finds) is not making it: it stays Private.
	olderChat := chat("owner", "team:chat:older")
	if found, err := readCrewTeamOrNew("team", "owner"); err != nil {
		t.Fatal(err)
	} else {
		crewTeamSoloAgents(ownerCtx, found, crewTabSetupSource{}, crewOwnerDefaultAgentKey("team"))
	}
	if inTeam, _ := crewServerCoOwnerRule("team", "owner", olderChat.ConversationKey); inTeam {
		t.Fatal("discovering an older online agent shared it")
	}
	if inTeam, _ := crewServerCoOwnerRule("team", "owner", ownerChat.ConversationKey); !inTeam {
		t.Fatal("discovery changed a Team agent")
	}
	// #8197: each agent in a Team project has its own choice.
	if err := share(ownerCtx, "owner", ownerChat.ConversationKey, crewTeamAudienceOnlyMe); err != nil {
		t.Fatalf("an agent in a Team project could not be made Only me: %v", err)
	}
	if inTeam, _ := crewServerCoOwnerRule("team", "owner", ownerChat.ConversationKey); inTeam {
		t.Fatal("Only me was not saved on the online agent")
	}
	if err := share(ownerCtx, "owner", ownerChat.ConversationKey, crewTeamAudienceWholeTeam); err != nil {
		t.Fatalf("sharing it with the Whole Team again failed: %v", err)
	}
	ownerAddress := bridgeChatAddress("owner", "work", "team", ownerChat.ConversationKey)
	// A co-owner's own chat is a hosted agent like the owner's (its project is the owner's).
	otherAgent, err := f.api.registerHostedBridgeChat(otherCtx, "other", hostedBridgeBinding{Profile: crewProfileID, Project: "team", Chat: otherChat.ConversationKey})
	if err != nil {
		t.Fatalf("a co-owner's own chat is not a hosted agent: %v", err)
	}
	if _, err := currentHostedBridgeRecord(otherCtx, "other", *otherAgent.Hosted); err != nil {
		t.Fatalf("a co-owner's hosted chat is refused: %v", err)
	}
	// The co-owner's list offers the owner's agent by address, and the address resolves to a seat grant.
	listed := false
	out, err := listAgentDirectory(otherCtx, &UserClaims{UserID: "other", Username: "other"})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range out["agents"].([]map[string]interface{}) {
		if row["target"] == ownerAddress && row["yours"] == false {
			listed = true
		}
	}
	if !listed {
		t.Fatal("the co-owner's list has no row for the owner's agent")
	}
	target, err := f.api.resolveBridgeMessageAgent(otherCtx, &UserClaims{UserID: "other", Username: "other"}, ownerAddress, otherAgent.ID)
	if err != nil || !crewSeatShare(target.ShareID) || target.ShareOwnerUserID != "owner" {
		t.Fatalf("co-owner to owner's agent: %+v %v", target, err)
	}
	// Delivery and the reply both pass the share fence, rechecked from the current seats.
	src := agentMessageEndpoint{UserID: "other", Kind: triggerCallerUser, ID: "other", External: true, NamedAgentID: otherAgent.ID, Hosted: otherAgent.Hosted}
	dest := targetMessageEndpoint("other", target)
	src.ShareID, src.ShareVersion = dest.ShareID, dest.ShareVersion
	thread := agentConversation{ID: "seat-thread", Endpoints: [2]agentMessageEndpoint{src, dest}}
	for from := 0; from < 2; from++ {
		if err := f.api.recheckAgentMessageAdmission(ownerCtx, thread, agentMessage{From: from}); err != nil {
			t.Fatalf("seat thread refused (from %d): %v", from, err)
		}
	}
	// The owner does not reach the co-owner's agent while it is Private.
	if _, err := f.api.resolveBridgeMessageAgent(ownerCtx, &UserClaims{UserID: "owner", Username: "owner"}, bridgeChatAddress("other", "work", "team", otherChat.ConversationKey), ""); err == nil {
		t.Fatal("the owner reached a co-owner's Private agent")
	}
	if _, _, err := defaultProductConversationRegistryStore().bindRuntime(otherCtx, "other", profile, otherChat.ConversationKey, "muse-cli", "fixture-model", ""); err != nil {
		t.Fatal(err)
	}
	// #7763: a saved app transcript can have UI events without model history.
	path := externalCommandCrewState + "/builder/conversation/2026-10-24/session-" + otherChat.SessionID + "-conversation.json"
	f.write(t, path, `{"ui_events":[{"sequence":1,"timestamp":"2026-10-24T01:00:00Z","type":"user_message","data":{"data":{"content":"[AGENTWORKS CONVERSATION CONTINUITY]\ninternal\n[/AGENTWORKS CONVERSATION CONTINUITY]\n\n[USER MESSAGE]\nRemember sales 4200\n\n⚙️ Chat settings: Reminder: internal\n\n⚙️ Turn context: Current local time: internal"}}},{"sequence":2,"timestamp":"2026-10-24T01:00:01Z","type":"unified_completion","data":{"data":{"final_result":"Recorded sales 4200"}}},{"sequence":3,"type":"user_message","data":{"data":{"content":"internal envelope","metadata":{"source":"team_pair","sender_label":"Colleague","sender_user_id":"other","display_content":"Break it down"}}}},{"sequence":4,"type":"tool_call_start","data":{"data":{"tool_name":"internal tool"}}}]}`)
	projectRequest := func(person, method, query string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/project-agents"+query, strings.NewReader(`{"message":"What were sales?"}`))
		req = req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: person, Username: person}))
		w := httptest.NewRecorder()
		f.api.handleProjectAgents(w, mux.SetURLVars(req, map[string]string{"project": "team"}))
		return w
	}
	if w := projectRequest("owner", "GET", "?tab=helper"); w.Code != 403 {
		t.Fatalf("Private chat visible: %d", w.Code)
	}
	// The co-owner's new agent starts Private (#8197); once they pair it with the Whole Team it stays under them, with
	// no review and no move to the owner.
	crewServerRegisterNewAgent(otherCtx, "team", "other", otherChat.ConversationKey, "Helper")
	if err := share(otherCtx, "other", otherChat.ConversationKey, crewTeamAudienceWholeTeam); err != nil {
		t.Fatal(err)
	}
	// Its maker already has it in their own agent list; everyone else gets a row for it.
	for _, person := range []string{"owner", "other"} {
		w := projectRequest(person, "GET", "")
		mine := strings.Contains(w.Body.String(), `"mine":["helper"]`)
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"helper"`) || mine != (person == "other") {
			t.Fatalf("project agent list for %s: %d %s", person, w.Code, w.Body.String())
		}
	}
	for _, person := range []string{"owner", "other"} {
		if w := projectRequest(person, "GET", "?tab=helper"); w.Code != 200 || !strings.Contains(w.Body.String(), `"model_id":"fixture-model"`) || !strings.Contains(w.Body.String(), "Remember sales 4200") || !strings.Contains(w.Body.String(), "Recorded sales 4200") || !strings.Contains(w.Body.String(), `"sender":"Colleague"`) || !strings.Contains(w.Body.String(), `"text":"Break it down"`) || strings.Contains(w.Body.String(), `"mine":true`) != (person == "other") || strings.Contains(w.Body.String(), "internal") {
			t.Errorf("shared earlier messages for %s: %d %s", person, w.Code, w.Body.String())
		}
	}
	// A Team agent runs on the company account for everyone, its maker included: no personal Vault.
	if personOwnVaultTurn(otherCtx, QueryRequest{AgentProfileConversationKey: otherChat.ConversationKey}, otherChat.SessionID, false) {
		t.Fatal("a Team agent's maker turn used a personal Vault")
	}
	// As a User the same person reaches nobody else's agent, and the old thread stops both ways.
	if _, err := defaultProjectOwners().RemoveCoOwner("work", "test-team", "other"); err != nil {
		t.Fatal(err)
	}
	if _, err := defaultProjectOwners().AddUser("work", "test-team", "other"); err != nil {
		t.Fatal(err)
	}
	resetCrewOwnerCache()
	// #7971: the project roster includes Users even though they cannot Pair as builders.
	panelRecord, readErr := readCrewTeamOrNew("team", "owner")
	if readErr != nil {
		t.Fatal(readErr)
	}
	panel := crewTeamTabFor(ownerCtx, panelRecord, "owner")
	if panel.PanelKind != "online_team" || len(panel.People) != 2 {
		t.Fatalf("expected owner and User in online Team panel: kind=%s people=%d", panel.PanelKind, len(panel.People))
	}
	foundUserAgent := false
	for _, row := range panel.Reachable {
		if row.PersonID == "other" && row.ProjectTab == crewAgentKeyTab(otherChat.ConversationKey) {
			foundUserAgent = true
		}
	}
	if !foundUserAgent {
		t.Fatal("User's Team agent missing from the common roster")
	}
	if _, err := f.api.resolveBridgeMessageAgent(otherCtx, &UserClaims{UserID: "other", Username: "other"}, ownerAddress, otherAgent.ID); err == nil {
		t.Fatal("a User reached the owner's agent")
	}
	for from := 0; from < 2; from++ {
		if err := f.api.recheckAgentMessageAdmission(ownerCtx, thread, agentMessage{From: from}); err == nil {
			t.Fatalf("a thread outlived the co-owner seat (from %d)", from)
		}
	}
	// A User's Team agent stays shared, in their own conversation; like anyone, a User chooses who it is shared with (#8197).
	if a, ok := projectAgentForViewer(ownerCtx, "team", "owner", otherChat.ConversationKey); !ok || a.StorageUser != "other" {
		t.Fatal("a User's Team agent was not shared")
	}
	if err := share(otherCtx, "other", otherChat.ConversationKey, crewTeamAudienceOnlyMe); err != nil {
		t.Fatalf("a User could not make their agent Only me: %v", err)
	}
	if err := share(otherCtx, "other", otherChat.ConversationKey, crewTeamAudienceWholeTeam); err != nil {
		t.Fatalf("a User could not share their agent again: %v", err)
	}
	// A User works in the owner's Team agent, in the owner's own conversation.
	if a, ok := projectAgentForViewer(otherCtx, "team", "other", ownerChat.ConversationKey); !ok || a.StorageUser != "owner" || a.Session != ownerChat.SessionID {
		t.Fatal("a User cannot use the owner's Team agent")
	}
	// #8602: typing follows Can type on this exact chat and maker, never project seats; View only can't type, and the
	// transcript says so for the composer.
	if ok, why := projectAgentCanType(otherCtx, "team", ownerChat.ConversationKey, ownerChat.SessionID, "owner", "other"); !ok {
		t.Fatalf("a Whole Team teammate cannot type: %s", why)
	}
	for _, c := range []struct{ session, maker string }{{otherChat.SessionID, "owner"}, {ownerChat.SessionID, "other"}} {
		if ok, _ := projectAgentCanType(otherCtx, "team", ownerChat.ConversationKey, c.session, c.maker, "other"); ok {
			t.Fatalf("typing accepted for a different chat or maker: %+v", c)
		}
	}
	if w := projectRequest("owner", "GET", "?tab=helper"); !strings.Contains(w.Body.String(), `"can_pair_write":true`) {
		t.Fatalf("Can type teammate's transcript: %d %s", w.Code, w.Body.String())
	}
	whole := crewTeamAudienceWholeTeam
	if err := applyCrewTeamAgentRule(otherCtx, "team", "other", crewTeamAgentRuleChange{Key: otherChat.ConversationKey, Pair: &whole, PairAccess: &crewPairAccess{Default: "view"}}); err != nil {
		t.Fatal(err)
	}
	if ok, why := projectAgentCanType(ownerCtx, "team", otherChat.ConversationKey, otherChat.SessionID, "other", "owner"); ok || why != "view_only" {
		t.Fatalf("View only could type: %t %s", ok, why)
	}
	if w := projectRequest("owner", "GET", "?tab=helper"); w.Code != 200 || !strings.Contains(w.Body.String(), `"can_pair_write":false`) {
		t.Fatalf("View only transcript: %d %s", w.Code, w.Body.String())
	}
	if w := projectRequest("owner", "POST", "?tab=helper"); w.Code != 403 || !strings.Contains(w.Body.String(), "view_only") {
		t.Fatalf("View only typed a message: %d %s", w.Code, w.Body.String())
	}
	if err := applyCrewTeamAgentRule(otherCtx, "team", "other", crewTeamAgentRuleChange{Key: otherChat.ConversationKey, Pair: &whole, PairAccess: &crewPairAccess{Default: "type"}}); err != nil {
		t.Fatal(err)
	}
	// Live 14 Dec: a chat made with the app's plain New chat (not opened from another agent) was never registered,
	// so it had no sharing controls. Register it without granting access.
	req := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(otherCtx)
	made, err := f.api.resolveAgentProfileConversation(req, profile, "team:chat:fresh", "Fresh")
	if err != nil {
		t.Fatal(err)
	}
	if a, ok := crewServerProjectAgent("team", "other", made.ConversationKey); !ok || !a.private() {
		t.Fatal("New chat did not register a private agent")
	}
	// #7987: a continuation must be registered on the destination before importing history.
	continued := chat("other", "team:chat:continued")
	if registerContinuedAgent(otherCtx, "team", "other", continued.ConversationKey, "Continued", onlineSpaceMine) {
		t.Fatal("accepted a personal continuation in a Team project")
	}
	if !registerContinuedAgent(otherCtx, "team", "other", continued.ConversationKey, "Continued", onlineSpaceTeam) {
		t.Fatal("missing destination registration for a continuation")
	}
	if _, ok := projectAgentForViewer(ownerCtx, "team", "owner", continued.ConversationKey); ok {
		t.Fatal("continuation exposed chat before pairing")
	}
	if err := share(otherCtx, "other", continued.ConversationKey, crewTeamAudienceWholeTeam); err != nil {
		t.Fatal(err)
	}
	if a, ok := projectAgentForViewer(ownerCtx, "team", "owner", continued.ConversationKey); !ok || a.Session != continued.SessionID {
		t.Fatal("continued agent unreachable after explicit pairing")
	}
	t.Run("private continuation in a Team project rejects pairing before import", func(t *testing.T) {
		t.Setenv(featureflags.RingEnv, featureflags.RingTest)
		key := chat("other", "team:chat:from-mac").ConversationKey
		if !registerContinuedAgent(otherCtx, "team", "other", key, "From Mac", onlineSpaceTeam) {
			t.Fatal("#8324: private destination rejected")
		}
		if a, ok := crewTeamProjectRecordAgent("team", "other", key); !ok || !a.private() {
			t.Fatal("continuation exposed the chat")
		}
		if err := share(otherCtx, "other", key, crewTeamAudienceWholeTeam); err != nil {
			t.Fatal(err)
		}
		if registerContinuedAgent(otherCtx, "team", "other", key, "From Mac", onlineSpaceTeam) {
			t.Fatal("allowed private history into a paired chat")
		}
	})
	if _, err := defaultProjectOwners().RemoveUser("work", "test-team", "other"); err != nil {
		t.Fatal(err)
	}
	resetCrewOwnerCache()
	if _, ok := projectAgentForViewer(otherCtx, "team", "other", ownerChat.ConversationKey); ok {
		t.Fatal("a Team agent outlived project access")
	}
	for _, method := range []string{"GET", "POST"} {
		if w := projectRequest("other", method, "?tab=lead"); w.Code != 403 || !strings.Contains(w.Body.String(), "project_access") {
			t.Fatalf("removed person %s: %d %s", method, w.Code, w.Body.String())
		}
	}
}

// #8602: a teammate's Chat together message that waited in the queue is checked again when it starts. A downgrade to
// View only or a revoke fails only that message; the maker's own queued messages are untouched, and a pair message is
// never combined with others, so it cannot hold them back.
func TestQueuedPairMessageRechecksCanTypeWhenItStarts(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","role":"member","products":["work"]},{"id":"other","username":"other","role":"member","products":["work"]}]}`)
	activateTestAccounts(t, "other")
	// The sender works in the project as a User, not a builder (#8602's report).
	if _, err := defaultProjectOwners().AddUser("work", "test-team", "other"); err != nil {
		t.Fatal(err)
	}
	resetCrewOwnerCache()
	profile, err := f.api.agentProfiles.Resolve("work", 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	ctx := internalBotRequestContext(t.Context(), "owner")
	binding, _, err := resolveConversationBindingForUser(ctx, "owner", profile, "team:chat:lead")
	if err != nil {
		t.Fatal(err)
	}
	chat, err := defaultProductConversationRegistryStore().resolveOrCreate(ctx, "owner", profile, binding, "")
	if err != nil {
		t.Fatal(err)
	}
	crewServerRegisterNewAgent(ctx, "team", "owner", chat.ConversationKey, "Lead")
	rule := func(access string) {
		t.Helper()
		pair := crewTeamAudienceWholeTeam
		change := crewTeamAgentRuleChange{Key: chat.ConversationKey, Pair: &pair, PairAccess: &crewPairAccess{Default: access}}
		if access == "" {
			pair = crewTeamAudienceOnlyMe
			change.PairAccess = nil
		}
		if err := applyCrewTeamAgentRule(ctx, "team", "owner", change); err != nil {
			t.Fatal(err)
		}
	}
	queued := func(sender, session string) queuedConversationTurn {
		turn := queuedConversationTurn{ID: "q-" + sender, UserID: "owner", SessionID: session, Request: QueryRequest{AgentProfileConversationKey: chat.ConversationKey}}
		if sender != "" {
			turn.Principal = queuedConversationPrincipal{DeliveredMessage: crewPairAttribution(sender, sender, "hello", "pair-1"), DeliveredMessageUser: "owner", DeliveredMessageSession: session}
		}
		return turn
	}
	pairTurn, ownTurn := queued("other", chat.SessionID), queued("", chat.SessionID)
	if f.api.queuedBatchEligible(pairTurn) {
		t.Fatal("a pair message can be combined with other queued messages")
	}
	rule("type")
	if err := crewPairQueuedTurnRecheck(ctx, pairTurn); err != nil {
		t.Fatalf("a Can type teammate's waiting message was refused: %v", err)
	}
	if err := crewPairQueuedTurnRecheck(ctx, queued("other", "another-session")); err == nil {
		t.Fatal("a waiting message ran in a different conversation of the chat")
	}
	for _, access := range []string{"view", ""} { // downgrade to View only, then revoke
		rule(access)
		if err := crewPairQueuedTurnRecheck(ctx, pairTurn); err == nil {
			t.Fatalf("a waiting message ran after access changed to %q", access)
		}
		if err := crewPairQueuedTurnRecheck(ctx, ownTurn); err != nil {
			t.Fatalf("the maker's own waiting message was held back: %v", err)
		}
	}
}

// #8444: online project rows must keep asking separate from reading the chat.
func TestServerUnifiedAgentSharingAndInTeamRow(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","role":"member","products":["work"]},{"id":"other","username":"other","role":"member","products":["work"]}]}`)
	activateTestAccounts(t, "other")
	if _, err := defaultProjectOwners().AddCoOwner("work", "test-team", "other"); err != nil {
		t.Fatal(err)
	}
	resetCrewOwnerCache()
	profile, err := f.api.agentProfiles.Resolve("work", 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	chat := func(person, key string) ProductConversationRecord {
		t.Helper()
		ctx := internalBotRequestContext(t.Context(), person)
		binding, _, err := resolveConversationBindingForUser(ctx, person, profile, key)
		if err != nil {
			t.Fatal(err)
		}
		record, err := defaultProductConversationRegistryStore().resolveOrCreate(ctx, person, profile, binding, "")
		if err != nil {
			t.Fatal(err)
		}
		return record
	}
	ownerChat, otherChat := chat("owner", "team:chat:lead"), chat("other", "team:chat:helper")
	newPrivateChat := chat("other", "team:chat:fresh")
	crewServerRegisterNewAgent(t.Context(), "team", "other", newPrivateChat.ConversationKey, "Fresh")

	ownerCtx, otherCtx := internalBotRequestContext(t.Context(), "owner"), internalBotRequestContext(t.Context(), "other")
	crewServerRegisterNewAgent(ownerCtx, "team", "owner", ownerChat.ConversationKey, "Lead")
	if err := setCrewTeamAgentAudience(ownerCtx, "team", "owner", ownerChat.ConversationKey, crewTeamAudienceWholeTeam, nil); err != nil {
		t.Fatal(err)
	}
	teamRecord, err := readCrewTeamOrNew("team", "owner")
	if err != nil {
		t.Fatal(err)
	}
	// Co-owner gets own agents + the owner's Team agent in the common panel.
	otherTab := crewTeamTabFor(otherCtx, teamRecord, "other")
	if otherTab.PanelKind != "online_team" {
		t.Fatalf("expected online Team, got %q", otherTab.PanelKind)
	}
	sawOwn, sawOwner := false, false
	for _, a := range otherTab.Agents {
		if a.Mine && a.WatchKey == otherChat.ConversationKey {
			sawOwn = true
			// #8197: in a Team project each online agent has its own choice; an older one never registered shows Only me,
			// as it reads everywhere else (live 14 Dec: an app-created agent's row said Team while it was Private).
			if a.InTeam || !a.CanChange || string(a.Audience) != crewTeamAudienceOnlyMe {
				t.Fatalf("an own older online agent showed shared or no choice: %+v", a)
			}
		}
		if !a.Mine && a.WatchKey == ownerChat.ConversationKey && a.InTeam && a.Place == "server" {
			sawOwner = true
		}
	}
	if !sawOwn || !sawOwner {
		t.Fatalf("co-owner tab missing own (%v) or owner's agent (%v): %+v", sawOwn, sawOwner, otherTab.Agents)
	}
	// The Share card offers the one choice in a Team project (#8197).
	for _, a := range otherTab.Agents {
		if a.Mine && a.WatchKey == otherChat.ConversationKey {
			card := crewShareAgentCard(teamRecord, a)
			if card.Ask == nil || !card.Ask.CanChange || card.Ask.Pair != crewTeamAudienceOnlyMe {
				t.Fatalf("an online agent's Share card did not offer the choice: %+v", card.Ask)
			}
		}
	}
	if len(otherTab.Reachable) == 0 || !otherTab.Reachable[0].Online || !otherTab.Reachable[0].ChatReadable {
		t.Fatalf("co-owner tab missing online readable reach row: %+v", otherTab.Reachable)
	}
	ownerTab := crewTeamTabFor(ownerCtx, teamRecord, "owner")
	for _, a := range ownerTab.Agents {
		if !a.Mine && a.WatchKey == newPrivateChat.ConversationKey {
			t.Fatal("a new private chat appeared for another builder")
		}
	}
	crewServerRegisterNewAgent(otherCtx, "team", "other", otherChat.ConversationKey, "Helper")
	purpose := "Helps with debugging"
	limits := "Answer questions only"
	if err := applyCrewTeamAgentRule(otherCtx, "team", "other", crewTeamAgentRuleChange{
		Key:           otherChat.ConversationKey,
		Purpose:       &purpose,
		WhenOthersAsk: &limits,
	}); err != nil {
		t.Fatalf("co-owner agent-rule update failed: %v", err)
	}
	// #8396: an ask-only card must survive the chat directory's Pair filter.
	if err := setCrewTeamAgentAudience(otherCtx, "team", "other", otherChat.ConversationKey, crewTeamAudienceOnlyMe, nil); err != nil {
		t.Fatal(err)
	}
	if err := setCrewTeamAgentShare(otherCtx, "team", "other", otherChat.ConversationKey, true); err != nil {
		t.Fatal(err)
	}
	askTeam, err := readCrewTeam("team")
	if err != nil {
		t.Fatal(err)
	}
	card, ok := askTeam.registeredAgent("other", otherChat.ConversationKey)
	if !ok || !card.Shared || card.canRead("owner") {
		t.Fatal("expected Share without Pair")
	}
	card.Rule.QuestionsOnly = true
	card.Rule.WhenAsks = map[string]string{"owner": "Only explain"}
	askTeam.Agents[card.ID] = card
	makerTab := crewTeamTabFor(otherCtx, askTeam, "other")
	foundOwn := false
	for _, a := range makerTab.Agents {
		if a.Mine && a.ID == card.ID {
			foundOwn = true
			if !a.InTeam || !a.Shared || a.CanPairWrite || !a.QuestionsOnly || len(a.WhenAsks) != 1 {
				t.Fatal("own ask-only row lost its saved Team card or enabled pairing")
			}
		}
	}
	if !foundOwn {
		t.Fatal("missing own agent")
	}
	askTab := crewTeamTabFor(ownerCtx, askTeam, "owner")
	foundCard, foundReach := false, false
	for _, a := range askTab.Agents {
		if a.ID != card.ID {
			continue
		}
		if foundCard || len(a.WhenAsks) != 0 || !a.CanMessage || a.ChatPrivateLine == "" || a.CanPairWrite || a.ChatInvited || a.WatchKey != "" {
			t.Fatal("ask-only card duplicated, missing Ask, or exposed a chat")
		}
		foundCard = true
	}
	for _, a := range askTab.Reachable {
		if a.ID != card.ID {
			continue
		}
		if foundReach || a.ChatReadable || a.ProjectTab != "" {
			t.Fatal("ask-only row duplicated or readable")
		}
		foundReach = true
	}
	if !foundCard || !foundReach {
		t.Fatal("ask-only agent missing from People")
	}
	if err := setCrewTeamAgentShare(otherCtx, "team", "other", otherChat.ConversationKey, false); err != nil {
		t.Fatal(err)
	}
	if err := setCrewTeamAgentAudience(otherCtx, "team", "other", otherChat.ConversationKey, crewTeamAudienceWholeTeam, nil); err != nil {
		t.Fatalf("co-owner Whole Team share failed: %v", err)
	}
	teamRecord, err = readCrewTeam("team")
	if err != nil {
		t.Fatal(err)
	}
	notice := crewTeamAgentSettingsSentence(teamRecord, "other", otherChat.ConversationKey, "Helper")
	if strings.Contains(notice, "Only you and your agents") || !strings.Contains(notice, "Everyone in your team read Helper") {
		t.Fatalf("server project sharing notice showed wrong summary when t.On is false: %q", notice)
	}
	ownerTab = crewTeamTabFor(ownerCtx, teamRecord, "owner")
	sawPair := false
	for _, a := range ownerTab.Agents {
		if !a.Mine && a.WatchKey == otherChat.ConversationKey && a.CanPairWrite && a.Pair != nil && a.Pair.Active {
			sawPair = true
		}
	}
	if !sawPair {
		t.Fatalf("owner did not see active Pair on co-owner agent: %+v", ownerTab.Agents)
	}
	if st, a, _, ok := crewServerPairAgent(ownerCtx, "team", "owner", otherChat.ConversationKey); !ok || !st.pairAllows(a.ID, "owner", time.Now().UTC()) {
		t.Fatalf("crewServerPairAgent refused paired co-owner: ok=%v agent=%+v", ok, a)
	}
	// Browser-style unnamed Ask over seat: passes bridgeOrProductConversation and conversationShareErr.
	otherAgent, err := f.api.registerHostedBridgeChat(otherCtx, "other", hostedBridgeBinding{Profile: crewProfileID, Project: "team", Chat: otherChat.ConversationKey})
	if err != nil {
		t.Fatal(err)
	}
	seatTarget := crewSeatTarget("owner", otherAgent)
	dest := targetMessageEndpoint("owner", seatTarget)
	personSrc := agentMessageEndpoint{UserID: "owner", Kind: triggerCallerUser, ID: "owner", External: true, ShareID: dest.ShareID, ShareVersion: dest.ShareVersion}
	askConv := agentConversation{ID: "seat-browser-ask", Endpoints: [2]agentMessageEndpoint{personSrc, dest}}
	if !bridgeOrProductConversation(askConv) {
		t.Fatal("bridgeOrProductConversation rejected unnamed co-owner seat ask")
	}
	store, err := readAgentMessageSnapshot(ownerCtx)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.conversationShareErr(askConv, time.Now().UTC()); err != nil {
		t.Fatalf("conversationShareErr rejected unnamed co-owner seat ask: %v", err)
	}
	// Visible In Team row under People in server project access tree.
	lines := crewAccessTreeLines(crewAccessFacts{
		CoOwners: []string{"other"},
		InTeams:  []crewProjectInTeam{{TeamID: "t1", Name: "sde-testing", Owner: "owner"}},
	})
	sawInTeam := false
	for _, line := range lines {
		if line.Kind == "team" && strings.Contains(line.Detail, "sde-testing") {
			t.Fatalf("People detail should not duplicate Team name: %q", line.Detail)
		}
		if line.Kind == "in_team" && line.Title == "sde-testing" {
			sawInTeam = true
		}
	}
	if !sawInTeam {
		t.Fatalf("expected In Team row under People, got: %+v", lines)
	}
}

func TestProjectAgentUserText(t *testing.T) {
	const message = "Keep this paragraph.\n\n⚙️ Chat settings: is a label in the manual."
	wrapped := continuityNoticeOpen + "\nprivate\n" + continuityNoticeClose + sessionModeSplit + crewPairChatPrompt("Colleague", message) + "\n\n" + turnContextMarker + " Current local time: today"
	if got, sender := projectAgentUserText(wrapped); got != message || sender != "Colleague" {
		t.Fatalf("shared message: %q", got)
	}
	note := whenOthersAskNote("Colleague", "Owner", "Use the project account.")
	withFile := message + filesInContextMarker + " Crew/example/uploads/chart.png"
	if got, sender := projectAgentUserText(note + "\n\n" + crewPairChatPrompt("Colleague", withFile)); got != withFile || sender != "Colleague" {
		t.Fatalf("shared attachment lost its text or sender: %q %q", got, sender)
	}
	if got, _ := projectAgentUserText(note + "\n\n" + message); got != note+"\n\n"+message {
		t.Fatal("removed a quoted note without a Pair header")
	}
}
