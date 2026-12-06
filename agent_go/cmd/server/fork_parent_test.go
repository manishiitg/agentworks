package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/mux"
)

// #3504: the person moves a fork out from under its agent (and may put it back). Only their own agents, never Main,
// never into a loop; once moved out, the agent it was under can no longer delete it (#3500).
func TestPersonMovesAForkOutAndBack(t *testing.T) {
	t.Setenv("WORKSPACE_DOCS_PATH", t.TempDir())
	env := newTriggerLinkEnv(t)
	env.api.agentProfiles = env.svc.registry
	owner := &UserClaims{UserID: "owner", Username: "owner"}
	ctx := context.WithValue(context.Background(), UserContextKey, owner)
	open := func(name string) string {
		req := httptest.NewRequest("POST", "/api/external/call", nil).WithContext(ctx)
		rec := httptest.NewRecorder()
		env.api.externalCrewChatsCall(rec, req, map[string]any{"crew_id": "beta", "action": "side_open", "name": name})
		out := map[string]any{}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		id, _ := out["chat_id"].(string)
		if rec.Code != 200 || id == "" {
			t.Fatalf("open %s: %d %s", name, rec.Code, rec.Body.String())
		}
		return "beta" + codeChatSideMarker + id
	}
	parent, child := open("Parent"), open("Child")
	store := defaultProductConversationRegistryStore()
	if _, err := store.setChatContextOptions(ctx, owner.UserID, "work", child, chatContextChange{ForkedFrom: &parent}, owner.UserID); err != nil {
		t.Fatal(err)
	}
	move := func(user, key, under string) int {
		status, _ := env.api.setForkParent(ctx, user, "work", "beta", linkBetaPath, key, under, false)
		return status
	}
	forkedFrom := func(key string) string {
		identity, err := store.agentIdentity(ctx, owner.UserID, "work", key)
		if err != nil {
			t.Fatal(err)
		}
		return identity.ForkedFrom
	}
	project := codeChatProject{OwnerID: owner.UserID, ProfileID: "work", ProjectID: "beta", Self: codeChat{Key: parent, OwnerID: owner.UserID}}
	fork := codeChat{Key: child, Name: "Child", OwnerID: owner.UserID}

	if status := move(owner.UserID, child, ""); status != 0 || forkedFrom(child) != "" {
		t.Fatalf("moving the fork out: status %d, still under %q", status, forkedFrom(child))
	}
	if reason := childForkRefusal(ctx, owner.UserID, project, fork); reason == "" {
		t.Fatal("the agent it was under could still delete the fork after the person moved it out")
	}
	if status := move(owner.UserID, child, parent); status != 0 || forkedFrom(child) != parent {
		t.Fatalf("putting it back: status %d, under %q", status, forkedFrom(child))
	}
	if reason := childForkRefusal(ctx, owner.UserID, project, fork); reason != "" {
		t.Fatalf("put back under its agent, the fork was not its child again: %s", reason)
	}
	for name, status := range map[string]int{
		"main":                 move(owner.UserID, "beta", ""),
		"under itself":         move(owner.UserID, child, child),
		"under its own fork":   move(owner.UserID, parent, child),
		"another Crew":         move(owner.UserID, child, "alpha"+codeChatSideMarker+"x"),
		"a teammate moving it": move("teammate", child, ""),
	} {
		if status == 0 {
			t.Errorf("%s was allowed", name)
		}
	}
	if forkedFrom(child) != parent || forkedFrom(parent) != "" {
		t.Fatalf("a refused move changed the menu: child under %q, parent under %q", forkedFrom(child), forkedFrom(parent))
	}
}

// #5592: when an agent is deleted, the chats under it move up to where it sat (here the top, in its group), and its
// workers stop being workers, so no chat is left under an agent that no longer exists or sends questions to it.
func TestDeletedAgentsChatsMoveUp(t *testing.T) {
	t.Setenv("WORKSPACE_DOCS_PATH", t.TempDir())
	env := newTriggerLinkEnv(t)
	env.api.agentProfiles = env.svc.registry
	owner := &UserClaims{UserID: "owner", Username: "owner"}
	ctx := context.WithValue(context.Background(), UserContextKey, owner)
	open := func(name string) string {
		req := httptest.NewRequest("POST", "/api/external/call", nil).WithContext(ctx)
		rec := httptest.NewRecorder()
		env.api.externalCrewChatsCall(rec, req, map[string]any{"crew_id": "beta", "action": "side_open", "name": name})
		out := map[string]any{}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		id, _ := out["chat_id"].(string)
		if rec.Code != 200 || id == "" {
			t.Fatalf("open %s: %d %s", name, rec.Code, rec.Body.String())
		}
		return "beta" + codeChatSideMarker + id
	}
	lead, child := open("Lead"), open("Child")
	store := defaultProductConversationRegistryStore()
	on := true
	if _, err := store.setChatContextOptions(ctx, owner.UserID, "work", child, chatContextChange{ForkedFrom: &lead, Worker: &on}, owner.UserID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.editAgentGroups(ctx, owner.UserID, "work", "beta", agentGroupEdit{Op: "new", Key: lead, Name: "Build"}); err != nil {
		t.Fatal(err)
	}
	removal, ok := readAgentRemoval(ctx, owner.UserID, "work", lead)
	if !ok || len(removal.children) != 1 {
		t.Fatalf("removal = %+v, %t", removal, ok)
	}
	removal.children[0].Record.SessionID = "" // no chat turn in a unit test; the move is what is checked
	env.api.afterAgentRemoved(ctx, removal)
	identity, err := store.agentIdentity(ctx, owner.UserID, "work", child)
	if err != nil || identity.ForkedFrom != "" || identity.workerOn() {
		t.Fatalf("the chat under the deleted agent = %+v, %v", identity, err)
	}
	if groups, _ := store.agentGroups(ctx, owner.UserID, "work", "beta"); groups[child] != "Build" {
		t.Fatalf("moved to the top outside the deleted agent's group: %v", groups)
	}
}

// #5784: moving a left-menu group under an agent reparents every eligible own chat via setForkParent, dissolves the
// group when all moved, and keeps skipped chats (Main, teammates' agents, target itself, loops) together in the group.
func TestMoveAgentGroupUnder(t *testing.T) {
	t.Setenv("WORKSPACE_DOCS_PATH", t.TempDir())
	env := newTriggerLinkEnv(t)
	env.api.agentProfiles = env.svc.registry
	owner := &UserClaims{UserID: "owner", Username: "owner"}
	ctx := context.WithValue(context.Background(), UserContextKey, owner)
	open := func(name string) string {
		req := httptest.NewRequest("POST", "/api/external/call", nil).WithContext(ctx)
		rec := httptest.NewRecorder()
		env.api.externalCrewChatsCall(rec, req, map[string]any{"crew_id": "beta", "action": "side_open", "name": name})
		out := map[string]any{}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		id, _ := out["chat_id"].(string)
		if rec.Code != 200 || id == "" {
			t.Fatalf("open %s: %d %s", name, rec.Code, rec.Body.String())
		}
		return "beta" + codeChatSideMarker + id
	}
	cfo, mf, cc := open("CFO"), open("Mutual funds"), open("Credit card")
	store := defaultProductConversationRegistryStore()
	if _, err := store.editAgentGroups(ctx, owner.UserID, "work", "beta", agentGroupEdit{Op: "new", Key: mf, Name: "Workflows"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.editAgentGroups(ctx, owner.UserID, "work", "beta", agentGroupEdit{Op: "move", Key: cc, Group: "Workflows"}); err != nil {
		t.Fatal(err)
	}

	// Happy path (makeWorker=false): all own chats move under CFO, non-workers stay non-workers, and group dissolves.
	resp, status, reason := env.api.moveAgentGroupUnder(ctx, owner.UserID, "work", "beta", linkBetaPath, "workflows", cfo, false)
	if status != 0 || reason != "" {
		t.Fatalf("moveAgentGroupUnder failed: status=%d reason=%q", status, reason)
	}
	if len(resp.Moved) != 2 || len(resp.Skipped) != 0 || len(resp.Groups) != 0 {
		t.Fatalf("unexpected move response: %+v", resp)
	}
	for _, key := range []string{mf, cc} {
		identity, err := store.agentIdentity(ctx, owner.UserID, "work", key)
		if err != nil || identity.ForkedFrom != cfo || identity.workerOn() {
			t.Fatalf("moved chat %s identity = %+v, err=%v", key, identity, err)
		}
	}

	// Partial move (makeWorker=true, #5816): Main (beta) stays in group, target CFO stays silently, moved Tax becomes worker.
	tax := open("Tax")
	if _, err := store.editAgentGroups(ctx, owner.UserID, "work", "beta", agentGroupEdit{Op: "new", Key: "beta", Name: "Mixed"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.editAgentGroups(ctx, owner.UserID, "work", "beta", agentGroupEdit{Op: "move", Key: tax, Group: "Mixed"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.editAgentGroups(ctx, owner.UserID, "work", "beta", agentGroupEdit{Op: "move", Key: cfo, Group: "Mixed"}); err != nil {
		t.Fatal(err)
	}
	partial, status, reason := env.api.moveAgentGroupUnder(ctx, owner.UserID, "work", "beta", linkBetaPath, "Mixed", cfo, true)
	if status != 0 || reason != "" {
		t.Fatalf("partial move failed: status=%d reason=%q", status, reason)
	}
	if len(partial.Moved) != 1 || partial.Moved[0] != tax {
		t.Fatalf("expected only Tax moved, got %+v", partial.Moved)
	}
	if taxIdentity, err := store.agentIdentity(ctx, owner.UserID, "work", tax); err != nil || taxIdentity.ForkedFrom != cfo || !taxIdentity.workerOn() {
		t.Fatalf("expected Tax moved under CFO as worker, got %+v, err=%v", taxIdentity, err)
	}
	if len(partial.Skipped) != 1 || partial.Skipped[0].Key != "beta" {
		t.Fatalf("expected only Main skipped (target CFO left in place silently), got %+v", partial.Skipped)
	}
	if partial.Groups["beta"] != "Mixed" || partial.Groups[cfo] != "Mixed" || partial.Groups[tax] != "" {
		t.Fatalf("expected skipped members and target kept in Mixed and moved member removed, got %+v", partial.Groups)
	}

	// Refusal: unknown group or invalid target.
	if _, status, _ := env.api.moveAgentGroupUnder(ctx, owner.UserID, "work", "beta", linkBetaPath, "Missing", cfo, true); status == 0 {
		t.Fatal("expected unknown group to be refused")
	}
	if _, status, _ := env.api.moveAgentGroupUnder(ctx, owner.UserID, "work", "beta", linkBetaPath, "Mixed", "alpha"+codeChatSideMarker+"other", true); status == 0 {
		t.Fatal("expected cross-project target to be refused")
	}
}

// #5816: setForkParent with makeWorker=true makes a moved non-worker chat a worker under the new parent;
// makeWorker=false preserves existing worker state; Move out (parent == "") always clears worker=false.
func TestMoveAgentUnderMakeWorker(t *testing.T) {
	t.Setenv("WORKSPACE_DOCS_PATH", t.TempDir())
	env := newTriggerLinkEnv(t)
	env.api.agentProfiles = env.svc.registry
	owner := &UserClaims{UserID: "owner", Username: "owner"}
	ctx := context.WithValue(context.Background(), UserContextKey, owner)
	open := func(name string) string {
		req := httptest.NewRequest(http.MethodPost, "/api/external/call", nil).WithContext(ctx)
		rec := httptest.NewRecorder()
		env.api.externalCrewChatsCall(rec, req, map[string]any{"crew_id": "beta", "action": "side_open", "name": name})
		out := map[string]any{}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		id, _ := out["chat_id"].(string)
		if rec.Code != 200 || id == "" {
			t.Fatalf("open %s: %d %s", name, rec.Code, rec.Body.String())
		}
		return "beta" + codeChatSideMarker + id
	}
	leadA, leadB, helper := open("Lead A"), open("Lead B"), open("Helper")
	store := defaultProductConversationRegistryStore()

	// 1. Move non-worker under Lead A with makeWorker=false -> stays non-worker.
	if status, reason := env.api.setForkParent(ctx, owner.UserID, "work", "beta", linkBetaPath, helper, leadA, false); status != 0 {
		t.Fatalf("move makeWorker=false failed: %d %s", status, reason)
	}
	if id, err := store.agentIdentity(ctx, owner.UserID, "work", helper); err != nil || id.ForkedFrom != leadA || id.workerOn() {
		t.Fatalf("expected helper under Lead A as non-worker, got %+v err=%v", id, err)
	}

	// 2. Move under Lead B with makeWorker=true -> becomes worker under Lead B.
	if status, reason := env.api.setForkParent(ctx, owner.UserID, "work", "beta", linkBetaPath, helper, leadB, true); status != 0 {
		t.Fatalf("move makeWorker=true failed: %d %s", status, reason)
	}
	if id, err := store.agentIdentity(ctx, owner.UserID, "work", helper); err != nil || id.ForkedFrom != leadB || !id.workerOn() {
		t.Fatalf("expected helper under Lead B as worker, got %+v err=%v", id, err)
	}

	// 3. Move existing worker back under Lead A with makeWorker=false -> preserves worker=true.
	if status, reason := env.api.setForkParent(ctx, owner.UserID, "work", "beta", linkBetaPath, helper, leadA, false); status != 0 {
		t.Fatalf("reparent worker makeWorker=false failed: %d %s", status, reason)
	}
	if id, err := store.agentIdentity(ctx, owner.UserID, "work", helper); err != nil || id.ForkedFrom != leadA || !id.workerOn() {
		t.Fatalf("expected helper under Lead A to keep worker=true, got %+v err=%v", id, err)
	}

	// 4. Move out (parent == "") always clears worker=false even if makeWorker=true is passed.
	if status, reason := env.api.setForkParent(ctx, owner.UserID, "work", "beta", linkBetaPath, helper, "", true); status != 0 {
		t.Fatalf("move out failed: %d %s", status, reason)
	}
	if id, err := store.agentIdentity(ctx, owner.UserID, "work", helper); err != nil || id.ForkedFrom != "" || id.workerOn() {
		t.Fatalf("expected move out to clear worker=false, got %+v err=%v", id, err)
	}
}

// #5784 fix-forward: group_project_chats move_under changes fork parentage (giving the parent delete rights, #3500),
// so it must refuse another person's turn and non-owners, external MCP move_under must refuse non-owners, and
// handleAgentGroups POST move_under must return 409 for a Mac-hosted project.
func TestMoveAgentGroupUnderRequiresOwnersOwnTurn(t *testing.T) {
	t.Setenv("WORKSPACE_DOCS_PATH", t.TempDir())
	env := newTriggerLinkEnv(t)
	env.api.agentProfiles = env.svc.registry
	crewOwnerTabsFixture(t, env, "other")
	bridgeRouteTestMain(t, env.api, "owner", "beta")

	owner := &UserClaims{UserID: "owner", Username: "owner"}
	ownerCtx := context.WithValue(context.Background(), UserContextKey, owner)
	open := func(name string) string {
		req := httptest.NewRequest(http.MethodPost, "/api/external/call", nil).WithContext(ownerCtx)
		rec := httptest.NewRecorder()
		env.api.externalCrewChatsCall(rec, req, map[string]any{"crew_id": "beta", "action": "side_open", "name": name})
		out := map[string]any{}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		id, _ := out["chat_id"].(string)
		if rec.Code != 200 || id == "" {
			t.Fatalf("open %s: %d %s", name, rec.Code, rec.Body.String())
		}
		return "beta" + codeChatSideMarker + id
	}
	cfo, mf := open("CFO"), open("Mutual funds")
	store := defaultProductConversationRegistryStore()
	if _, err := store.editAgentGroups(ownerCtx, owner.UserID, "work", "beta", agentGroupEdit{Op: "new", Key: mf, Name: "Workflows"}); err != nil {
		t.Fatal(err)
	}

	profile, err := env.svc.registry.Resolve("work", 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	binding, owned, err := resolveConversationBindingForUser(ownerCtx, "owner", profile, "beta")
	if err != nil || !owned {
		t.Fatalf("owner binding = %v %v", owned, err)
	}
	conversation, err := store.resolveOrCreate(ownerCtx, "owner", profile, binding, "")
	if err != nil {
		t.Fatal(err)
	}

	reg := &recordingRegistrar{}
	if err := env.api.registerCodeChatTools(reg, nil, "owner", conversation.SessionID, binding.WorkspacePath, nil); err != nil {
		t.Fatal(err)
	}
	groupTool := reg.tools["group_project_chats"]
	moveArgs := map[string]interface{}{"op": "move_under", "group": "Workflows", "chat": "CFO"}

	// 1. Unknown turn origin -> refused.
	if _, err := groupTool.exec(ownerCtx, moveArgs); err == nil || !strings.Contains(err.Error(), "own person") {
		t.Fatalf("unknown turn should be refused, got %v", err)
	}
	// 2. Teammate shared ask -> refused.
	env.api.lastQueryMu.Lock()
	if env.api.lastQueryRequests == nil {
		env.api.lastQueryRequests = map[string]QueryRequest{}
	}
	env.api.lastQueryRequests[conversation.SessionID] = QueryRequest{SharedAgentSender: "other"}
	env.api.lastQueryMu.Unlock()
	if _, err := groupTool.exec(ownerCtx, moveArgs); err == nil || !strings.Contains(err.Error(), "own person") {
		t.Fatalf("shared teammate ask should be refused, got %v", err)
	}
	// 3. Another person's agent message -> refused.
	env.api.lastQueryMu.Lock()
	env.api.lastQueryRequests[conversation.SessionID] = QueryRequest{AgentMessageFromOtherPerson: true}
	env.api.lastQueryMu.Unlock()
	if _, err := groupTool.exec(ownerCtx, moveArgs); err == nil || !strings.Contains(err.Error(), "own person") {
		t.Fatalf("other person's agent message should be refused, got %v", err)
	}
	// Verify mf was not moved by any refused call.
	if identity, err := store.agentIdentity(ownerCtx, owner.UserID, "work", mf); err != nil || identity.ForkedFrom != "" {
		t.Fatalf("refused move_under changed mf forked_from = %q, err=%v", identity.ForkedFrom, err)
	}

	// 4. Owner's own turn -> succeeds and moves mf under CFO.
	env.api.lastQueryMu.Lock()
	env.api.lastQueryRequests[conversation.SessionID] = QueryRequest{}
	env.api.lastQueryMu.Unlock()
	if _, err := groupTool.exec(ownerCtx, moveArgs); err != nil {
		t.Fatalf("owner's own turn move_under failed: %v", err)
	}
	if identity, err := store.agentIdentity(ownerCtx, owner.UserID, "work", mf); err != nil || identity.ForkedFrom != cfo {
		t.Fatalf("expected mf under CFO (%s), got %q (err=%v)", cfo, identity.ForkedFrom, err)
	}

	// 5. Mac-hosted project POST move_under -> 409 "Arrange this project's agents on your Mac."
	otherCtx := internalBotRequestContext(context.Background(), "other")
	if err := writeCrewTeam(crewTeam{
		ProjectID: "beta",
		OwnerID:   "owner",
		On:        true,
		People: []crewTeamPerson{
			{UserID: "other", Where: "mac", MacPair: "pair-1"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{
		"project_id": "beta",
		"op":         "move_under",
		"group":      "Workflows",
		"key":        cfo,
	})
	macReq := httptest.NewRequest(http.MethodPost, "/api/agent-profiles/work/side-chats/groups", bytes.NewReader(body)).WithContext(otherCtx)
	macReq = mux.SetURLVars(macReq, map[string]string{"id": "work"})
	macRec := httptest.NewRecorder()
	env.api.handleAgentGroups(macRec, macReq)
	if macRec.Code != http.StatusConflict || !strings.Contains(macRec.Body.String(), "Arrange this project's agents on your Mac.") {
		t.Fatalf("Mac project move_under = %d %s, want 409", macRec.Code, macRec.Body.String())
	}

	// 6. External MCP manage_crew_chats action=group group_op=move_under by Run-mode non-owner -> 403 not_project_owner.
	t.Run("non-owner MCP move_under refused", func(t *testing.T) {
		fx := newCrewRunModeFixture(t)
		readerCtx := internalBotRequestContext(context.Background(), "reader")
		mcpReq := httptest.NewRequest(http.MethodPost, "/api/external/call", nil).WithContext(readerCtx)
		mcpRec := httptest.NewRecorder()
		fx.api.externalCrewChatsCall(mcpRec, mcpReq, map[string]any{
			"crew_id":  "crew-aaa",
			"action":   "group",
			"group_op": "move_under",
			"group":    "Workflows",
			"chat_id":  "main",
		})
		if mcpRec.Code != http.StatusForbidden || !strings.Contains(mcpRec.Body.String(), "not_project_owner") {
			t.Fatalf("non-owner MCP move_under = %d %s, want 403 not_project_owner", mcpRec.Code, mcpRec.Body.String())
		}
	})
}
