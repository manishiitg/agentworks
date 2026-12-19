package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

func TestPersonalMCPSearchWorkToReadChatRoundTrip(t *testing.T) {
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	f := newExternalToolsFixture(t)
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","products":["work"]},
		{"id":"member","username":"member","products":["work"]}
	]}`)

	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product:   "work",
		Folder:    "proj-s2r-folder",
		OwnerID:   "owner",
		Shared:    true,
		ProjectID: "proj-s2r",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := defaultProjectOwners().AddUser("work", "proj-s2r-folder", "member"); err != nil {
		t.Fatal(err)
	}

	agentID := crewTeamAgentIDPrefix + "33333333-3333-4333-8333-333333333333"
	if err := writeCrewTeamAgentFixture(crewTeam{
		ProjectID: "proj-s2r",
		Name:      "Release Team",
		OwnerID:   "owner",
		On:        true,
		Folder:    crewTeamFolder{ID: "shared-s2r", Folders: []string{"team"}},
		Agents: map[string]crewTeamRegisteredAgent{
			agentID: {
				ID:      agentID,
				OwnerID: "owner",
				Tab:     "tab-deploy",
				Name:    "Deploy Planner",
				ChatKey: "chat-deploy",
				InTeam:  true,
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	dir, err := crewOfflineWritableDirectory("proj-s2r", agentID)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	at := time.Now().UTC().Add(-15 * time.Minute)
	buf.Write(formatOfflineAppTurnRow(t, at, llmtypes.ChatMessageTypeHuman, "Review canary-rollout-checklist before Friday"))
	buf.Write(formatOfflineAppTurnRow(t, at.Add(15*time.Second), llmtypes.ChatMessageTypeAI, "All canary-rollout-checklist items verified."))
	writeOfflineAppJournalChunks(t, dir, crewOfflineBinding{Provider: "agentworks", Session: "sess-s2r", Attachment: "conversation-att-s2r"}, [][]byte{buf.Bytes()})

	member := &UserClaims{
		UserID:   "member",
		Username: "member",
		AccessToken: &accesstokens.Token{
			ID:       "tok-s2r",
			UserID:   "member",
			Scopes:   []string{"crews:read"},
			AllCrews: true,
		},
	}
	ctx := context.Background()

	searchReply, ref := f.api.personalMCPSearchWork(ctx, member, "canary-rollout-checklist", "", "chats", "7d", 10)
	if ref != nil {
		t.Fatalf("search_work failed: %+v", ref)
	}
	var chatHit *personalMCPSearchHit
	for i := range searchReply.Hits {
		if searchReply.Hits[i].Kind == "chat" {
			chatHit = &searchReply.Hits[i]
			break
		}
	}
	if chatHit == nil {
		t.Fatalf("expected at least 1 chat hit from search_work, got %+v", searchReply.Hits)
	}
	wantID := "proj-s2r:" + agentID
	if chatHit.ID != wantID {
		t.Fatalf("search_work chat hit ID = %q, want %q (must be <project_id>:<reg.ID> without extra colons)", chatHit.ID, wantID)
	}

	// Pass the exact ID returned by search_work straight into read_chat.
	readReply, ref := f.api.personalMCPReadChat(ctx, member, chatHit.ID, "", "", 30)
	if ref != nil {
		t.Fatalf("read_chat(%q) from search_work hit failed: %+v", chatHit.ID, ref)
	}
	if len(readReply.Turns) == 0 {
		t.Fatalf("read_chat(%q) returned 0 turns", chatHit.ID)
	}
	foundText := false
	for _, turn := range readReply.Turns {
		if strings.Contains(turn.Asked, "canary-rollout-checklist") || strings.Contains(turn.Reply, "canary-rollout-checklist") {
			foundText = true
			break
		}
	}
	if !foundText {
		t.Fatalf("expected canary-rollout-checklist in read_chat turns, got %+v", readReply.Turns)
	}
}

func TestCompanyTeamCatchUpFlagGateAndEmptyPeriodUnread(t *testing.T) {
	api, projectA, _ := companyTeamsTestProject(t, "test")
	owner := &UserClaims{UserID: "owner", Username: "owner"}

	t1, refusal := api.companyTeamsDo(owner, "create", "", "Engineering", "")
	if refusal != nil || t1.Team == nil {
		t.Fatalf("create Engineering: %+v", refusal)
	}
	t2, refusal := api.companyTeamsDo(owner, "create", "", "Platform", "")
	if refusal != nil || t2.Team == nil {
		t.Fatalf("create Platform: %+v", refusal)
	}
	for _, tid := range []string{t1.Team.ID, t2.Team.ID} {
		if _, refusal := api.companyTeamsDo(owner, "add_person", tid, "", "bob"); refusal != nil {
			t.Fatalf("add bob to %s: %+v", tid, refusal)
		}
	}
	if code := companyTeamLink(t, api, projectA, t1.Team.ID, apicontract.CrewPeopleMoveTeamAdd); code != http.StatusOK {
		t.Fatalf("link Engineering to %s: %d", projectA, code)
	}
	bob := &UserClaims{UserID: "bob", Username: "bob"}

	// 1. Flag OFF (customer ring): team="all" must NOT bypass personal_mcp_catchup, and team="" returns 400 no_team.
	t.Setenv(featureflags.RingEnv, featureflags.RingCustomer)
	if _, ref := api.companyTeamCatchUp(context.Background(), bob, "all", "", 0); ref == nil || ref.status != http.StatusNotFound || ref.code != "team_not_found" {
		t.Fatalf("flag OFF team=\"all\" got %+v, want 404 team_not_found", ref)
	}
	if _, ref := api.companyTeamCatchUp(context.Background(), bob, "", "", 0); ref == nil || ref.status != http.StatusBadRequest || ref.code != "no_team" {
		t.Fatalf("flag OFF team=\"\" for 2 Teams got %+v, want 400 no_team", ref)
	}

	// 2. Flag ON (test ring): empty period reaches "unread" branch; explicit period="day" maps to "today".
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	outEmpty, ref := api.companyTeamCatchUp(context.Background(), bob, "all", "", 0)
	if ref != nil {
		t.Fatalf("flag ON team=\"all\" period=\"\" failed: %+v", ref)
	}
	replyEmpty, ok := outEmpty.(personalMCPCatchUpReply)
	if !ok || replyEmpty.Since != "unread" {
		t.Fatalf("expected Since=\"unread\" for empty period, got %#v", outEmpty)
	}

	outDay, ref := api.companyTeamCatchUp(context.Background(), bob, "all", "day", 0)
	if ref != nil {
		t.Fatalf("flag ON team=\"all\" period=\"day\" failed: %+v", ref)
	}
	replyDay, ok := outDay.(personalMCPCatchUpReply)
	if !ok || replyDay.Since != "today" {
		t.Fatalf("expected Since=\"today\" for period=\"day\", got %#v", outDay)
	}
}

func TestPersonalMCPMarkSeenReturnsErrorOnWriteFailure(t *testing.T) {
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	f := newExternalToolsFixture(t)
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","products":["work"]},
		{"id":"member","username":"member","products":["work"]}
	]}`)

	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product:   "work",
		Folder:    "proj-write-err-folder",
		OwnerID:   "owner",
		Shared:    true,
		ProjectID: "proj-write-err",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := defaultProjectOwners().AddUser("work", "proj-write-err-folder", "member"); err != nil {
		t.Fatal(err)
	}
	if err := writeCrewTeamAgentFixture(crewTeam{
		ProjectID: "proj-write-err",
		Name:      "Write Err Team",
		OwnerID:   "owner",
		On:        true,
		Folder:    crewTeamFolder{ID: "shared-write-err", Folders: []string{"team"}},
	}); err != nil {
		t.Fatal(err)
	}

	capturedMS := time.Now().UTC().Add(-2 * time.Minute).UnixMilli()
	returnedMS := time.Now().UTC().Add(-5 * time.Minute).UnixMilli()
	token := personalMCPStoreSeenReceipt("member", capturedMS, map[string]map[string]int64{
		"proj-write-err": {"owner": returnedMS},
	})
	if token == "" {
		t.Fatal("expected non-empty seen_token")
	}

	teamDir, err := crewTeamDir("proj-write-err")
	if err != nil {
		t.Fatal(err)
	}
	// Block catch_up_users directory creation by placing a regular file at that path.
	blockPath := filepath.Dir(teamCatchUpUserFilePath(teamDir, "member"))
	if err := os.WriteFile(blockPath, []byte("not-a-dir"), 0o600); err != nil {
		t.Fatal(err)
	}

	member := &UserClaims{
		UserID:   "member",
		Username: "member",
		AccessToken: &accesstokens.Token{
			ID:       "tok-rw",
			UserID:   "member",
			Scopes:   []string{"crews:read", "crews:write"},
			AllCrews: true,
		},
	}

	var logBuf bytes.Buffer
	prevOut := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(prevOut)

	_, ref := f.api.personalMCPMarkSeen(context.Background(), member, token, nil)
	if ref == nil || ref.status != http.StatusInternalServerError || ref.code != "write_failed" {
		t.Fatalf("expected 500 write_failed on MkdirAll failure, got %+v", ref)
	}
	logs := logBuf.String()
	if !strings.Contains(logs, "event=seen_write_failed") {
		t.Fatalf("expected seen_write_failed log, got:\n%s", logs)
	}
	if strings.Contains(logs, "event=seen_updated") {
		t.Fatalf("must NOT log seen_updated when write failed, got:\n%s", logs)
	}
}

func TestMCPOAuthConnectionsCanSwitchModeAndPatchDBError503(t *testing.T) {
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("PUBLIC_URL", "https://example.com")
	t.Setenv("AUTH_SECRET", "test-secret-for-9086-oauth")
	f := newExternalToolsFixture(t)
	withMemoryUserDirectory(t, `{"users":[{"id":"alice","username":"alice","products":["work"]}]}`)

	store, err := openMCPOAuthStore()
	if err != nil {
		t.Fatalf("openMCPOAuthStore: %v", err)
	}
	defer store.Close()

	// Personal OAuth client whose display name starts with "Agent: " must STILL be switchable (SQL a.agent_name IS NULL).
	personalClient, err := store.RegisterClient(context.Background(), "Agent: Custom Client", []string{"https://example.com/cb"})
	if err != nil {
		t.Fatalf("RegisterClient personal: %v", err)
	}
	agentClient, err := store.RegisterClient(context.Background(), "Agent Bridge", []string{"https://example.com/cb2"})
	if err != nil {
		t.Fatalf("RegisterClient agent: %v", err)
	}

	verifier := strings.Repeat("b", 43)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	user := &UserClaims{UserID: "alice", Username: "alice", Email: "alice@example.com", Provider: "local"}

	issueGrant := func(clientID, redirect string) mcpOAuthGrant {
		reqID, err := store.SaveRequest(context.Background(), mcpOAuthRequest{
			ClientID: clientID, RedirectURI: redirect,
			Resource: "https://example.com" + externalMCPPath, State: "st",
			Scopes: mcpOAuthDefaultScopes, Challenge: challenge, ExpiresAt: time.Now().Add(5 * time.Minute),
		})
		if err != nil {
			t.Fatalf("SaveRequest: %v", err)
		}
		_, code, err := store.decideWithMode(context.Background(), reqID, user, true, "", false)
		if err != nil {
			t.Fatalf("decideWithMode: %v", err)
		}
		grant, _, _, err := store.ExchangeCode(context.Background(), code, clientID, redirect, "https://example.com"+externalMCPPath, verifier)
		if err != nil {
			t.Fatalf("ExchangeCode: %v", err)
		}
		return grant
	}

	personalGrant := issueGrant(personalClient.ID, "https://example.com/cb")
	agentGrant := issueGrant(agentClient.ID, "https://example.com/cb2")
	if _, err := store.db.ExecContext(context.Background(), `INSERT INTO agent_connections(family_id, parent_family, agent_name, agent_id) VALUES(?,?,?,?)`, agentGrant.FamilyID, personalGrant.FamilyID, "Relay Bot", "ag-bound"); err != nil {
		t.Fatalf("insert agent_connections: %v", err)
	}

	conns, err := store.Connections(context.Background(), "alice")
	if err != nil {
		t.Fatalf("Connections: %v", err)
	}
	byID := map[string]mcpOAuthConnection{}
	for _, c := range conns {
		byID[c.ID] = c
	}
	if !byID[personalGrant.FamilyID].CanSwitchMode || !byID[personalGrant.FamilyID].AllWorkflows {
		t.Fatalf("personal client named %q must have can_switch_mode=true & all_workflows=true, got %+v", personalClient.Name, byID[personalGrant.FamilyID])
	}
	if byID[agentGrant.FamilyID].CanSwitchMode || byID[agentGrant.FamilyID].AllWorkflows {
		t.Fatalf("agent-bound connection must have can_switch_mode=false & all_workflows=false, got %+v", byID[agentGrant.FamilyID])
	}

	// Missing family -> 404 not_found.
	rec404 := httptest.NewRecorder()
	req404 := httptest.NewRequest(http.MethodPatch, mcpOAuthConnectionsPath+"/nonexistent-family", strings.NewReader(`{"mode":"read_only"}`))
	req404 = req404.WithContext(context.WithValue(req404.Context(), UserContextKey, user))
	f.api.handleMCPOAuthConnections(rec404, req404)
	if rec404.Code != http.StatusNotFound {
		t.Fatalf("PATCH missing family got %d %s, want 404", rec404.Code, rec404.Body.String())
	}

	// Simulate DB failure (drop tokens table) -> PATCH must return 503 server_error, NOT 404 not_found.
	if _, err := store.db.ExecContext(context.Background(), `DROP TABLE tokens`); err != nil {
		t.Fatalf("drop tokens: %v", err)
	}
	rec503 := httptest.NewRecorder()
	req503 := httptest.NewRequest(http.MethodPatch, mcpOAuthConnectionsPath+"/"+personalGrant.FamilyID, strings.NewReader(`{"mode":"read_only"}`))
	req503 = req503.WithContext(context.WithValue(req503.Context(), UserContextKey, user))
	f.api.handleMCPOAuthConnections(rec503, req503)
	if rec503.Code != http.StatusServiceUnavailable {
		t.Fatalf("PATCH on DB failure got %d %s, want 503", rec503.Code, rec503.Body.String())
	}
	var errBody map[string]any
	if err := json.Unmarshal(rec503.Body.Bytes(), &errBody); err != nil || errBody["error"] != "server_error" {
		t.Fatalf("PATCH 503 body = %s, want error=server_error", rec503.Body.String())
	}
}
