package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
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
		status, _ := env.api.setForkParent(ctx, user, "work", "beta", linkBetaPath, key, under)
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

	// Happy path: all own chats move under CFO, non-workers stay non-workers, and group dissolves.
	resp, status, reason := env.api.moveAgentGroupUnder(ctx, owner.UserID, "work", "beta", linkBetaPath, "workflows", cfo)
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

	// Partial move: Main (beta) and a missing/teammate key stay in the group while an eligible chat moves.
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
	partial, status, reason := env.api.moveAgentGroupUnder(ctx, owner.UserID, "work", "beta", linkBetaPath, "Mixed", cfo)
	if status != 0 || reason != "" {
		t.Fatalf("partial move failed: status=%d reason=%q", status, reason)
	}
	if len(partial.Moved) != 1 || partial.Moved[0] != tax {
		t.Fatalf("expected only Tax moved, got %+v", partial.Moved)
	}
	if len(partial.Skipped) != 2 {
		t.Fatalf("expected Main and CFO skipped, got %+v", partial.Skipped)
	}
	if partial.Groups["beta"] != "Mixed" || partial.Groups[cfo] != "Mixed" || partial.Groups[tax] != "" {
		t.Fatalf("expected skipped members kept in Mixed and moved member removed, got %+v", partial.Groups)
	}

	// Refusal: unknown group or invalid target.
	if _, status, _ := env.api.moveAgentGroupUnder(ctx, owner.UserID, "work", "beta", linkBetaPath, "Missing", cfo); status == 0 {
		t.Fatal("expected unknown group to be refused")
	}
	if _, status, _ := env.api.moveAgentGroupUnder(ctx, owner.UserID, "work", "beta", linkBetaPath, "Mixed", "alpha"+codeChatSideMarker+"other"); status == 0 {
		t.Fatal("expected cross-project target to be refused")
	}
}
