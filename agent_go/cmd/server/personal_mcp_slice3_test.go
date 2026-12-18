package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/mark3labs/mcp-go/mcp"
)

func TestPersonalMCPStrictReadOnlyOAuthModeToggleAndHardRefusals(t *testing.T) {
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("PUBLIC_URL", "https://example.com")
	t.Setenv("AUTH_SECRET", "test-secret-for-personal-mcp-oauth-mode-tests")

	f := newExternalToolsFixture(t)
	withMemoryUserDirectory(t, `{"users":[{"id":"alice","username":"alice","products":["work"]}]}`)

	store, err := openMCPOAuthStore()
	if err != nil {
		t.Fatalf("openMCPOAuthStore: %v", err)
	}
	defer store.Close()

	client, err := store.RegisterClient(context.Background(), "Claude", []string{"https://claude.ai/callback"})
	if err != nil {
		t.Fatalf("RegisterClient: %v", err)
	}
	verifier := strings.Repeat("a", 43)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	user := &UserClaims{UserID: "alice", Username: "alice", Email: "alice@example.com", Provider: "local"}

	// 1. Default OAuth consent (no mode specified) stays Read & Act (existing default preserved).
	reqDefaultID, err := store.SaveRequest(context.Background(), mcpOAuthRequest{
		ClientID: client.ID, RedirectURI: "https://claude.ai/callback",
		Resource: "https://example.com" + externalMCPPath, State: "st1",
		Scopes: mcpOAuthDefaultScopes, Challenge: challenge, ExpiresAt: time.Now().Add(5 * time.Minute),
	})
	if err != nil {
		t.Fatalf("SaveRequest default: %v", err)
	}
	_, codeDefault, err := store.decideWithMode(context.Background(), reqDefaultID, user, true, "", false)
	if err != nil {
		t.Fatalf("decideWithMode default: %v", err)
	}
	grantDefault, _, _, err := store.ExchangeCode(context.Background(), codeDefault, client.ID, "https://claude.ai/callback", "https://example.com"+externalMCPPath, verifier)
	if err != nil {
		t.Fatalf("ExchangeCode default: %v", err)
	}
	claimsDefault, err := accessTokenClaims(mcpOAuthTokenForGrant(grantDefault))
	if err != nil {
		t.Fatalf("accessTokenClaims default: %v", err)
	}
	if mode := personalMCPConnectionMode(claimsDefault); mode != "read_act" {
		t.Fatalf("expected default OAuth grant to stay read_act, got %q (scopes=%v)", mode, claimsDefault.AccessToken.Scopes)
	}

	// 2. Strict Read-only OAuth consent grants mcp:read_only and does NOT auto-expand back to write/run/vault!
	reqRO, err := store.SaveRequest(context.Background(), mcpOAuthRequest{
		ClientID: client.ID, RedirectURI: "https://claude.ai/callback",
		Resource: "https://example.com" + externalMCPPath, State: "st2",
		Scopes: mcpOAuthDefaultScopes, Challenge: challenge, ExpiresAt: time.Now().Add(5 * time.Minute),
	})
	if err != nil {
		t.Fatalf("SaveRequest ro: %v", err)
	}
	_, codeRO, err := store.decideWithMode(context.Background(), reqRO, user, true, "", true)
	if err != nil {
		t.Fatalf("decideWithMode ro: %v", err)
	}
	grantRO, _, _, err := store.ExchangeCode(context.Background(), codeRO, client.ID, "https://claude.ai/callback", "https://example.com"+externalMCPPath, verifier)
	if err != nil {
		t.Fatalf("ExchangeCode ro: %v", err)
	}
	claimsRO, err := accessTokenClaims(mcpOAuthTokenForGrant(grantRO))
	if err != nil {
		t.Fatalf("accessTokenClaims ro: %v", err)
	}
	if mode := personalMCPConnectionMode(claimsRO); mode != "read_only" {
		t.Fatalf("expected strict read-only grant mode=read_only, got %q (scopes=%v)", mode, claimsRO.AccessToken.Scopes)
	}
	for _, forbidden := range []string{"crews:write", "crews:run", "runs:execute", "messages:send", "vault:read", "vault:manage", "builder:chat"} {
		if claimsRO.AccessToken.Allows(forbidden) {
			t.Fatalf("strict read-only token must NOT auto-expand scope %q (got %v)", forbidden, claimsRO.AccessToken.Scopes)
		}
	}

	// 3. Hard-refusals in Strict Read-only mode:
	// (a) vault.* refused with read_only_connection
	vaultRes := f.api.externalMCPVaultCall(context.Background(), claimsRO, "vault.crm.search", map[string]any{})
	if vaultRes == nil || !vaultRes.IsError || !strings.Contains(marshalContent(t, vaultRes), "read_only_connection") {
		t.Fatalf("expected vault.* read_only_connection refusal, got %s", marshalContent(t, vaultRes))
	}
	// (b) mutating crew_team_sync refused with 403 read_only_connection
	recSync := httptest.NewRecorder()
	reqSync := httptest.NewRequest(http.MethodPost, "/api/external/v1/call", nil).WithContext(context.WithValue(context.Background(), UserContextKey, claimsRO))
	f.api.externalCrewTeamSyncCall(recSync, reqSync, map[string]any{"action": "settings", "crew_id": "p1", "on": false})
	if recSync.Code != http.StatusForbidden || !strings.Contains(recSync.Body.String(), "read_only_connection") {
		t.Fatalf("expected crew_team_sync settings 403 read_only_connection, got %d %s", recSync.Code, recSync.Body.String())
	}
	// (c) ask_agent refused with 403 read_only_connection
	recAsk := httptest.NewRecorder()
	reqAsk := httptest.NewRequest(http.MethodPost, "/api/external/v1/call", nil).WithContext(context.WithValue(context.Background(), UserContextKey, claimsRO))
	f.api.externalPersonalMCPAskAgentCall(recAsk, reqAsk, map[string]any{"agent_id": "p1:ag1", "question": "status?"})
	if recAsk.Code != http.StatusForbidden || !strings.Contains(recAsk.Body.String(), "read_only_connection") {
		t.Fatalf("expected ask_agent 403 read_only_connection, got %d %s", recAsk.Code, recAsk.Body.String())
	}
	// (d) read-only tools/list omits catch_up_mark_seen & ask_agent while keeping catch_up/workspace_map/search_work/read_chat/read_artifact
	roMCP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.api.handleExternalMCP(w, r.WithContext(context.WithValue(r.Context(), UserContextKey, claimsRO)))
	}))
	defer roMCP.Close()
	ctx := context.Background()
	roCli := dialExternalMCP(t, ctx, roMCP.URL+externalMCPPath)
	initializeExternalMCP(t, ctx, roCli)
	roTools := listExternalMCPTools(t, ctx, roCli)
	for _, want := range []string{"catch_up", "workspace_map", "search_work", "read_chat", "read_artifact"} {
		if _, ok := roTools[want]; !ok {
			t.Fatalf("strict read-only tools/list missing %q (got %v)", want, roTools)
		}
	}
	for _, forbid := range []string{"catch_up_mark_seen", "ask_agent"} {
		if _, exists := roTools[forbid]; exists {
			t.Fatalf("strict read-only tools/list must omit write tool %q", forbid)
		}
	}

	// 4. Live PATCH /api/oauth/mcp/connections/{id} toggles mode between read_act and read_only!
	router := mux.NewRouter()
	router.HandleFunc(mcpOAuthConnectionsPath, f.api.handleMCPOAuthConnections).Methods("GET")
	router.HandleFunc(mcpOAuthConnectionsPath+"/{id}", f.api.handleMCPOAuthConnections).Methods("PATCH", "DELETE")

	patchReq := httptest.NewRequest(http.MethodPatch, mcpOAuthConnectionsPath+"/"+grantDefault.FamilyID, bytes.NewBufferString(`{"mode":"read_only"}`))
	patchReq = patchReq.WithContext(context.WithValue(patchReq.Context(), UserContextKey, user))
	patchRec := httptest.NewRecorder()
	router.ServeHTTP(patchRec, patchReq)
	if patchRec.Code != http.StatusOK || !strings.Contains(patchRec.Body.String(), `"mode":"read_only"`) {
		t.Fatalf("PATCH connection to read_only failed: %d %s", patchRec.Code, patchRec.Body.String())
	}
	getReq := httptest.NewRequest(http.MethodGet, mcpOAuthConnectionsPath, nil).WithContext(context.WithValue(context.Background(), UserContextKey, user))
	getRec := httptest.NewRecorder()
	router.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK || !strings.Contains(getRec.Body.String(), `"personal_mcp_catchup":true`) {
		t.Fatalf("GET connections failed: %d %s", getRec.Code, getRec.Body.String())
	}
	var listResp struct {
		Connections []mcpOAuthConnection `json:"connections"`
	}
	if err := json.Unmarshal(getRec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal connections: %v", err)
	}
	foundToggled := false
	for _, c := range listResp.Connections {
		if c.ID == grantDefault.FamilyID {
			foundToggled = true
			if c.Mode != "read_only" {
				t.Fatalf("expected toggled connection mode=read_only, got %q", c.Mode)
			}
		}
	}
	if !foundToggled {
		t.Fatalf("toggled family %q not found in connections list", grantDefault.FamilyID)
	}
	liveGrant, err := store.LiveFamily(context.Background(), grantDefault.FamilyID)
	if err != nil {
		t.Fatalf("LiveFamily: %v", err)
	}
	liveClaims, err := accessTokenClaims(mcpOAuthTokenForGrant(liveGrant))
	if err != nil {
		t.Fatalf("accessTokenClaims after toggle: %v", err)
	}
	if personalMCPConnectionMode(liveClaims) != "read_only" {
		t.Fatalf("expected live grant after PATCH to resolve as read_only, got %v", liveClaims.AccessToken.Scopes)
	}
}

func TestPersonalMCPWorkspaceMapSearchPromptsAndResources(t *testing.T) {
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")

	f := newExternalToolsFixture(t)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","products":["work"]},{"id":"member","username":"member","products":["work"]},{"id":"outsider","username":"outsider","products":["work"]}]}`)

	projID := "proj-s3-alpha"
	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product:   "work",
		Folder:    projID + "-folder",
		OwnerID:   "owner",
		Shared:    true,
		ProjectID: projID,
	}); err != nil {
		t.Fatalf("register owner: %v", err)
	}
	if _, err := defaultProjectOwners().AddUser("work", projID+"-folder", "member"); err != nil {
		t.Fatalf("add member: %v", err)
	}

	publicAgentID := crewTeamAgentIDPrefix + "33333333-3333-4333-8333-333333333333"
	privateAgentID := crewTeamAgentIDPrefix + "44444444-4444-4444-8444-444444444444"
	if err := writeCrewTeamAgentFixture(crewTeam{
		ProjectID: projID,
		Name:      "Alpha Team",
		OwnerID:   "owner",
		On:        true,
		People:    []crewTeamPerson{{UserID: "member"}},
		Folder:    crewTeamFolder{ID: "shared-s3", Folders: []string{"docs"}},
		Agents: map[string]crewTeamRegisteredAgent{
			publicAgentID: {
				ID:      publicAgentID,
				OwnerID: "owner",
				Tab:     "tab-release-planner",
				Name:    "Release Planner",
				ChatKey: "chat-release-planner",
				Purpose: "Tracks release notes and blockers",
				InTeam:  true,
				Shared:  true,
			},
			privateAgentID: {
				ID:      privateAgentID,
				OwnerID: "owner",
				Tab:     "tab-private-s3",
				Name:    "Private Scratchpad",
				ChatKey: "chat-private-s3",
				InTeam:  false,
			},
		},
	}); err != nil {
		t.Fatalf("seed team: %v", err)
	}

	// Save a custom personal catch-up prompt for member to verify MCP Prompt /catch_up injects it!
	teamDir, err := crewTeamDir(projID)
	if err != nil {
		t.Fatalf("crewTeamDir: %v", err)
	}
	userStatePath := teamCatchUpUserFilePath(teamDir, "member")
	if err := os.MkdirAll(filepath.Dir(userStatePath), 0o700); err != nil {
		t.Fatalf("mkdir catch_up_users: %v", err)
	}
	if err := fsutil.WriteJSONAtomic(userStatePath, teamCatchUpUserState{
		Prompt: "Focus on release blockers and owner decisions first.",
	}, 0o600); err != nil {
		t.Fatalf("write user catch-up prompt: %v", err)
	}

	// Sync a readable non-private chat fixture for agentworks://chat/{chat_id} resource verification.
	dir, err := crewOfflineWritableDirectory(projID, publicAgentID)
	if err != nil {
		t.Fatalf("crewOfflineWritableDirectory: %v", err)
	}
	var buf bytes.Buffer
	now := time.Now().UTC().Add(-10 * time.Minute)
	buf.Write(formatOfflineAppTurnRow(t, now, llmtypes.ChatMessageTypeHuman, "Ship checklist update"))
	buf.Write(formatOfflineAppTurnRow(t, now.Add(15*time.Second), llmtypes.ChatMessageTypeAI, "All release gates green."))
	writeOfflineAppJournalChunks(t, dir, crewOfflineBinding{Provider: "agentworks", Session: "sess-s3", Attachment: "conversation-att-s3"}, [][]byte{buf.Bytes()})

	memberClaims := &UserClaims{
		UserID: "member", Username: "member", Email: "member@example.com",
		AccessToken: &accesstokens.Token{
			ID: "tok-s3-member", UserID: "member", AllCrews: true, AllWorkflows: true,
			Scopes: []string{"crews:read", "crews:write", "crews:run", "dashboards:read", "workflows:read", "files:read"},
		},
	}

	// 1. workspace_map returns Alpha Team + Release Planner and hides Private Scratchpad.
	ctx := context.Background()
	wmap, refusal := f.api.personalMCPWorkspaceMap(ctx, memberClaims, "")
	if refusal != nil {
		t.Fatalf("workspace_map refused: %+v", refusal)
	}
	if wmap.TotalProjects != 1 || len(wmap.Projects) != 1 {
		t.Fatalf("expected 1 admitted project, got %+v", wmap)
	}
	agentNames := make([]string, 0, len(wmap.Projects[0].Agents))
	for _, a := range wmap.Projects[0].Agents {
		agentNames = append(agentNames, a.Name)
	}
	if !slices.Contains(agentNames, "Release Planner") {
		t.Fatalf("workspace_map missing Release Planner: %v", agentNames)
	}
	if slices.Contains(agentNames, "Private Scratchpad") {
		t.Fatalf("workspace_map leaked private agent: %v", agentNames)
	}

	// 2. MCP Streamable HTTP: prompts/list, prompts/get (with personal prompt override!), resources/list, resources/read.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.api.handleExternalMCP(w, r.WithContext(context.WithValue(r.Context(), UserContextKey, memberClaims)))
	}))
	defer srv.Close()
	cli := dialExternalMCP(t, ctx, srv.URL+externalMCPPath)
	initializeExternalMCP(t, ctx, cli)

	promptsRes, err := cli.ListPrompts(ctx, mcp.ListPromptsRequest{})
	if err != nil {
		t.Fatalf("ListPrompts: %v", err)
	}
	promptNames := map[string]bool{}
	for _, p := range promptsRes.Prompts {
		promptNames[p.Name] = true
	}
	if !promptNames["catch_up"] || !promptNames["team_decisions"] {
		t.Fatalf("prompts/list missing catch_up / team_decisions: %v", promptNames)
	}

	gotPrompt, err := cli.GetPrompt(ctx, mcp.GetPromptRequest{
		Params: mcp.GetPromptParams{
			Name:      "catch_up",
			Arguments: map[string]string{"team": "all", "since": "unread"},
		},
	})
	if err != nil {
		t.Fatalf("GetPrompt catch_up: %v", err)
	}
	promptRaw, _ := json.Marshal(gotPrompt)
	if !strings.Contains(string(promptRaw), "Focus on release blockers and owner decisions first.") {
		t.Fatalf("prompts/get catch_up missing caller personal prompt override: %s", string(promptRaw))
	}

	resList, err := cli.ListResources(ctx, mcp.ListResourcesRequest{})
	if err != nil {
		t.Fatalf("ListResources: %v", err)
	}
	hasTeamsRes := false
	for _, r := range resList.Resources {
		if r.URI == "agentworks://teams" {
			hasTeamsRes = true
		}
	}
	if !hasTeamsRes {
		t.Fatalf("resources/list missing agentworks://teams: %+v", resList.Resources)
	}

	teamsRead, err := cli.ReadResource(ctx, mcp.ReadResourceRequest{Params: mcp.ReadResourceParams{URI: "agentworks://teams"}})
	if err != nil {
		t.Fatalf("ReadResource agentworks://teams: %v", err)
	}
	teamsRaw, _ := json.Marshal(teamsRead)
	if !strings.Contains(string(teamsRaw), "Release Planner") || strings.Contains(string(teamsRaw), "Private Scratchpad") {
		t.Fatalf("resources/read agentworks://teams unexpected body: %s", string(teamsRaw))
	}

	chatURI := "agentworks://chat/" + url.PathEscape(projID+":"+publicAgentID)
	chatRead, err := cli.ReadResource(ctx, mcp.ReadResourceRequest{Params: mcp.ReadResourceParams{URI: chatURI}})
	if err != nil {
		t.Fatalf("ReadResource readable chat: %v", err)
	}
	chatRaw, _ := json.Marshal(chatRead)
	if !strings.Contains(string(chatRaw), "All release gates green.") {
		t.Fatalf("resources/read readable chat unexpected body: %s", string(chatRaw))
	}

	privURI := "agentworks://chat/" + url.PathEscape(projID+":"+privateAgentID)
	if _, err := cli.ReadResource(ctx, mcp.ReadResourceRequest{Params: mcp.ReadResourceParams{URI: privURI}}); err == nil {
		t.Fatalf("resources/read private chat must refuse, got nil error")
	}

	// Outsider sees 0 projects in workspace_map.
	outsiderClaims := &UserClaims{
		UserID: "outsider", Username: "outsider", Email: "outsider@example.com",
		AccessToken: &accesstokens.Token{ID: "tok-s3-out", UserID: "outsider", AllCrews: true, Scopes: []string{"crews:read"}},
	}
	outMap, _ := f.api.personalMCPWorkspaceMap(ctx, outsiderClaims, "")
	if outMap.TotalProjects != 0 {
		t.Fatalf("outsider must see 0 projects, got %+v", outMap)
	}
}
