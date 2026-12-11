package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/platformtools"
	mcpagent "github.com/manishiitg/mcpagent/agent"
)

func setupLeftMenuTestEnv(t *testing.T) (env triggerLinkEnv, ownerCtx context.Context, binding productConversationBinding, mainConv ProductConversationRecord, reg *recordingRegistrar, openTab func(name string) (string, string)) {
	t.Helper()
	t.Setenv("WORKSPACE_DOCS_PATH", t.TempDir())
	env = newTriggerLinkEnv(t)
	env.api.agentProfiles = env.svc.registry
	crewOwnerTabsFixture(t, env, "other")
	bridgeRouteTestMain(t, env.api, "owner", "beta")

	owner := &UserClaims{UserID: "owner", Username: "owner"}
	ownerCtx = context.WithValue(context.Background(), UserContextKey, owner)

	openTab = func(name string) (string, string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/external/call", nil).WithContext(ownerCtx)
		rec := httptest.NewRecorder()
		env.api.externalCrewChatsCall(rec, req, map[string]any{"crew_id": "beta", "action": "side_open", "name": name})
		out := map[string]any{}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		id, _ := out["chat_id"].(string)
		if rec.Code != 200 || id == "" {
			t.Fatalf("open %s: %d %s", name, rec.Code, rec.Body.String())
		}
		return id, "beta" + codeChatSideMarker + id
	}

	profile, err := env.svc.registry.Resolve("work", 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	var owned bool
	binding, owned, err = resolveConversationBindingForUser(ownerCtx, "owner", profile, "beta")
	if err != nil || !owned {
		t.Fatalf("owner binding = %v %v", owned, err)
	}
	mainConv, err = defaultProductConversationRegistryStore().resolveOrCreate(ownerCtx, "owner", profile, binding, "")
	if err != nil {
		t.Fatal(err)
	}
	reg = &recordingRegistrar{}
	if err := env.api.registerCodeChatTools(reg, nil, "owner", mainConv.SessionID, binding.WorkspacePath, nil); err != nil {
		t.Fatal(err)
	}
	return env, ownerCtx, binding, mainConv, reg, openTab
}

func setLastTurnRequest(api *StreamingAPI, sessionID string, req QueryRequest) {
	api.lastQueryMu.Lock()
	if api.lastQueryRequests == nil {
		api.lastQueryRequests = map[string]QueryRequest{}
	}
	api.lastQueryRequests[sessionID] = req
	api.lastQueryMu.Unlock()
}

func TestSessionsLeftMenuActionsRenameOrderArchiveWorker(t *testing.T) {
	env, ownerCtx, binding, mainConv, reg, openTab := setupLeftMenuTestEnv(t)
	store := defaultProductConversationRegistryStore()

	researchID, researchKey := openTab("Research")
	uiID, uiKey := openTab("UI")
	helperID, helperKey := openTab("Helper")
	_ = researchID
	_ = uiID
	_ = helperID

	// Also create a foreign owner's tab in the same project to verify own-tab enforcement.
	otherCtx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "other", Username: "other"})
	otherReq := httptest.NewRequest(http.MethodPost, "/api/external/call", nil).WithContext(otherCtx)
	otherRec := httptest.NewRecorder()
	env.api.externalCrewChatsCall(otherRec, otherReq, map[string]any{"crew_id": "beta", "action": "side_open", "name": "OtherTab"})
	if otherRec.Code != 200 {
		t.Fatalf("open OtherTab: %d %s", otherRec.Code, otherRec.Body.String())
	}

	// Nest Helper under Research with Worker=false so we can test standalone Worker toggle on/off.
	if status, reason := env.api.setForkParent(ownerCtx, "owner", "work", "beta", binding.WorkspacePath, helperKey, researchKey, false); status != 0 {
		t.Fatalf("nest helper: %d %s", status, reason)
	}
	// Put UI in a group called Design.
	if _, err := store.editAgentGroups(ownerCtx, "owner", "work", "beta", agentGroupEdit{Op: "new", Key: uiKey, Name: "Design"}); err != nil {
		t.Fatal(err)
	}

	renameTool := reg.tools["rename_project_chat"]
	orderTool := reg.tools["order_project_chats"]
	archiveTool := reg.tools["archive_project_chat"]
	unarchiveTool := reg.tools["unarchive_project_chat"]
	workerTool := reg.tools["set_project_chat_worker"]
	deleteTool := reg.tools["delete_project_chat"]
	listTool := reg.tools["list_project_chats"]

	// 1. All write actions refuse unknown turn, teammate shared ask, and other person's agent message.
	for _, tc := range []struct {
		name string
		req  *QueryRequest
	}{
		{"unknown", nil},
		{"shared_sender", &QueryRequest{SharedAgentSender: "other"}},
		{"other_person_agent_msg", &QueryRequest{AgentMessageFromOtherPerson: true}},
	} {
		if tc.req != nil {
			setLastTurnRequest(env.api, mainConv.SessionID, *tc.req)
		}
		if _, err := renameTool.exec(ownerCtx, map[string]interface{}{"chat": "Research", "name": "Renamed"}); err == nil || !strings.Contains(err.Error(), "own person") {
			t.Fatalf("%s rename should be refused, got %v", tc.name, err)
		}
		if _, err := orderTool.exec(ownerCtx, map[string]interface{}{"order": []interface{}{"group:Design", "Research"}}); err == nil || !strings.Contains(err.Error(), "own person") {
			t.Fatalf("%s order write should be refused, got %v", tc.name, err)
		}
		if _, err := archiveTool.exec(ownerCtx, map[string]interface{}{"chat": "Research"}); err == nil || !strings.Contains(err.Error(), "own person") {
			t.Fatalf("%s archive should be refused, got %v", tc.name, err)
		}
		if _, err := unarchiveTool.exec(ownerCtx, map[string]interface{}{"chat": "Research"}); err == nil || !strings.Contains(err.Error(), "own person") {
			t.Fatalf("%s unarchive should be refused, got %v", tc.name, err)
		}
		if _, err := workerTool.exec(ownerCtx, map[string]interface{}{"chat": "Helper", "worker": true}); err == nil || !strings.Contains(err.Error(), "own person") {
			t.Fatalf("%s worker toggle should be refused, got %v", tc.name, err)
		}
	}

	// Switch to owner's own turn.
	setLastTurnRequest(env.api, mainConv.SessionID, QueryRequest{})

	// 2. Rename: refuses another owner's tab, refuses empty/overlong name, renames own tab.
	if _, err := renameTool.exec(ownerCtx, map[string]interface{}{"chat": "OtherTab", "name": "Hijack"}); err == nil || !strings.Contains(err.Error(), "owner") {
		t.Fatalf("rename foreign tab should be refused, got %v", err)
	}
	if _, err := renameTool.exec(ownerCtx, map[string]interface{}{"chat": "Research", "name": "   "}); err == nil {
		t.Fatalf("rename blank should be refused")
	}
	if _, err := renameTool.exec(ownerCtx, map[string]interface{}{"chat": "Research", "name": strings.Repeat("a", productAgentNameMaxRunes+1)}); err == nil {
		t.Fatalf("rename overlong should be refused")
	}
	out, err := renameTool.exec(ownerCtx, map[string]interface{}{"chat": "Research", "name": "Discovery"})
	if err != nil {
		t.Fatalf("rename own tab failed: %v", err)
	}
	if !strings.Contains(out, `"Discovery"`) {
		t.Fatalf("unexpected rename response: %s", out)
	}
	if id, err := store.agentIdentity(ownerCtx, "owner", "work", researchKey); err != nil || id.Name != "Discovery" {
		t.Fatalf("expected renamed identity Discovery, got %+v err=%v", id, err)
	}

	// 3. Order: read mode works, write refuses unknown group/chat, write saves mixed order + tab positions, empty [] resets.
	readOut, err := orderTool.exec(ownerCtx, map[string]interface{}{})
	if err != nil {
		t.Fatalf("order read failed: %v", err)
	}
	if !strings.Contains(readOut, `"Design"`) || !strings.Contains(readOut, `"Discovery"`) {
		t.Fatalf("unexpected order read output: %s", readOut)
	}
	if _, err := orderTool.exec(ownerCtx, map[string]interface{}{"order": []interface{}{"group:Missing"}}); err == nil || !strings.Contains(err.Error(), "no group") {
		t.Fatalf("unknown group should be refused, got %v", err)
	}
	if _, err := orderTool.exec(ownerCtx, map[string]interface{}{"order": []interface{}{"agent:NonExistent"}}); err == nil {
		t.Fatalf("unknown agent should be refused")
	}
	setOrderOut, err := orderTool.exec(ownerCtx, map[string]interface{}{"order": []interface{}{"group:design", "Discovery", "agent:" + uiKey}})
	if err != nil {
		t.Fatalf("order write failed: %v", err)
	}
	if !strings.Contains(setOrderOut, `"group:Design"`) {
		t.Fatalf("expected canonical group:Design, got %s", setOrderOut)
	}
	savedOrder, err := store.sidebarOrder(ownerCtx, "owner", "work", "beta")
	if err != nil || len(savedOrder) != 3 || savedOrder[0] != "group:Design" || savedOrder[1] != "agent:"+researchKey || savedOrder[2] != "agent:"+uiKey {
		t.Fatalf("unexpected saved sidebar order: %+v err=%v", savedOrder, err)
	}
	identities, err := store.agentIdentities(ownerCtx, "owner", "work", "beta")
	if err != nil || identities[researchKey].Position != 1 || identities[uiKey].Position != 2 {
		t.Fatalf("expected synced tab positions (Discovery=1, UI=2), got Discovery=%d UI=%d err=%v", identities[researchKey].Position, identities[uiKey].Position, err)
	}
	// Reset with [].
	if _, err := orderTool.exec(ownerCtx, map[string]interface{}{"order": []interface{}{}}); err != nil {
		t.Fatalf("order reset failed: %v", err)
	}
	if savedAfter, err := store.sidebarOrder(ownerCtx, "owner", "work", "beta"); err != nil || len(savedAfter) != 0 {
		t.Fatalf("expected empty sidebar order after reset, got %+v err=%v", savedAfter, err)
	}
	if idsAfter, err := store.agentIdentities(ownerCtx, "owner", "work", "beta"); err != nil || idsAfter[researchKey].Position != 0 || idsAfter[uiKey].Position != 0 {
		t.Fatalf("expected cleared tab positions after reset, got %+v err=%v", idsAfter, err)
	}

	// 4. Archive / unarchive: refuses foreign tab; archives own tab (hides from default list); renames & unarchives it.
	if _, err := archiveTool.exec(ownerCtx, map[string]interface{}{"chat": "OtherTab"}); err == nil || !strings.Contains(err.Error(), "owner") {
		t.Fatalf("archive foreign tab should be refused, got %v", err)
	}
	if _, err := archiveTool.exec(ownerCtx, map[string]interface{}{"chat": "Discovery"}); err != nil {
		t.Fatalf("archive own tab failed: %v", err)
	}
	if id, err := store.agentIdentity(ownerCtx, "owner", "work", researchKey); err != nil || !id.Unpinned {
		t.Fatalf("expected archived Unpinned=true, got %+v err=%v", id, err)
	}
	defaultList, err := listTool.exec(ownerCtx, map[string]interface{}{})
	if err != nil || strings.Contains(defaultList, `"name": "Discovery"`) {
		t.Fatalf("archived tab should be hidden from default list: err=%v out=%s", err, defaultList)
	}
	hiddenList, err := listTool.exec(ownerCtx, map[string]interface{}{"include_hidden": true})
	if err != nil || !strings.Contains(hiddenList, `"name": "Discovery"`) {
		t.Fatalf("archived tab should show with include_hidden=true: err=%v out=%s", err, hiddenList)
	}
	// Unarchive restores it.
	if _, err := unarchiveTool.exec(ownerCtx, map[string]interface{}{"chat": "Discovery"}); err != nil {
		t.Fatalf("unarchive own tab failed: %v", err)
	}
	if id, err := store.agentIdentity(ownerCtx, "owner", "work", researchKey); err != nil || id.Unpinned {
		t.Fatalf("expected unarchived Unpinned=false, got %+v err=%v", id, err)
	}

	// 5. Standalone worker toggle: refuses top-level tab and foreign tab; toggles on & off on nested child without
	// reparenting and fires workerChangeNotifier only when Worker actually changes.
	type workerNotice struct {
		chatKey    string
		parentKey  string
		on         bool
		tellWorker bool
	}
	var noticeMu sync.Mutex
	var notices []workerNotice
	noticeCh := make(chan workerNotice, 4)
	origNotifier := workerChangeNotifier
	workerChangeNotifier = func(_ *StreamingAPI, _ context.Context, _ string, worker chatContextTab, on, tellWorker bool) {
		n := workerNotice{chatKey: worker.Record.ConversationKey, parentKey: worker.Identity.ForkedFrom, on: on, tellWorker: tellWorker}
		noticeMu.Lock()
		notices = append(notices, n)
		noticeMu.Unlock()
		noticeCh <- n
	}
	t.Cleanup(func() { workerChangeNotifier = origNotifier })

	if _, err := workerTool.exec(ownerCtx, map[string]interface{}{"chat": "Discovery", "worker": true}); err == nil || !strings.Contains(err.Error(), "not nested") {
		t.Fatalf("top-level worker toggle should be refused, got %v", err)
	}
	if _, err := workerTool.exec(ownerCtx, map[string]interface{}{"chat": "OtherTab", "worker": true}); err == nil || !strings.Contains(err.Error(), "owner") {
		t.Fatalf("foreign worker toggle should be refused, got %v", err)
	}
	if _, err := workerTool.exec(ownerCtx, map[string]interface{}{"chat": "Helper", "worker": false, "on_question": "assume"}); err == nil {
		t.Fatalf("on_question with worker=false should be refused")
	}

	// Toggle Helper worker OFF -> ON with on_question=assume (stays under Discovery).
	if _, err := workerTool.exec(ownerCtx, map[string]interface{}{"chat": "Helper", "worker": true, "on_question": "assume"}); err != nil {
		t.Fatalf("worker toggle on failed: %v", err)
	}
	if id, err := store.agentIdentity(ownerCtx, "owner", "work", helperKey); err != nil || id.ForkedFrom != researchKey || !id.workerOn() || !id.workerAssumes() {
		t.Fatalf("expected Helper worker=true assume under %s, got %+v err=%v", researchKey, id, err)
	}
	select {
	case n := <-noticeCh:
		if n.chatKey != helperKey || n.parentKey != researchKey || !n.on || !n.tellWorker {
			t.Fatalf("unexpected worker-on notice: %+v", n)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected workerChangeNotifier to be called on worker=true")
	}

	// Repeating worker=true should NOT emit another worker notice.
	if _, err := workerTool.exec(ownerCtx, map[string]interface{}{"chat": "Helper", "worker": true, "on_question": "wait"}); err != nil {
		t.Fatalf("worker repeat failed: %v", err)
	}
	if id, err := store.agentIdentity(ownerCtx, "owner", "work", helperKey); err != nil || !id.workerOn() || id.workerAssumes() {
		t.Fatalf("expected Helper worker=true wait, got %+v err=%v", id, err)
	}
	select {
	case n := <-noticeCh:
		t.Fatalf("did not expect notice when worker state unchanged, got %+v", n)
	case <-time.After(50 * time.Millisecond):
	}

	// Toggle Helper worker ON -> OFF (still nested under Discovery).
	if _, err := workerTool.exec(ownerCtx, map[string]interface{}{"chat": "Helper", "worker": false}); err != nil {
		t.Fatalf("worker toggle off failed: %v", err)
	}
	if id, err := store.agentIdentity(ownerCtx, "owner", "work", helperKey); err != nil || id.ForkedFrom != researchKey || id.workerOn() {
		t.Fatalf("expected Helper worker=false still under %s, got %+v err=%v", researchKey, id, err)
	}
	select {
	case n := <-noticeCh:
		if n.chatKey != helperKey || n.parentKey != researchKey || n.on || !n.tellWorker {
			t.Fatalf("unexpected worker-off notice: %+v", n)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected workerChangeNotifier to be called on worker=false")
	}

	// 6. Verify 2026-11-21 child-only delete guardrail remains intact: Main cannot delete Discovery (not under Main)
	// or Helper (nested under Discovery, not Main).
	if _, err := deleteTool.exec(ownerCtx, map[string]interface{}{"chat": "Discovery"}); err == nil || !strings.Contains(err.Error(), "not forked or opened by you") {
		t.Fatalf("delete non-child should remain refused, got %v", err)
	}
	if _, err := deleteTool.exec(ownerCtx, map[string]interface{}{"chat": "Helper"}); err == nil || !strings.Contains(err.Error(), "not under you") {
		t.Fatalf("delete another parent's child should remain refused, got %v", err)
	}

	// 7. Verify all 5 tools project cleanly under the sessions family in platformtools.
	defs := make([]mcpagent.ToolDefinition, 0, len(reg.tools))
	for name, rt := range reg.tools {
		defs = append(defs, mcpagent.ToolDefinition{Name: name, Description: rt.desc, DisplayGroup: rt.group, InputSchema: rt.params, Execute: rt.exec})
	}
	projected, err := platformtools.Project(defs)
	if err != nil {
		t.Fatalf("platformtools.Project failed: %v", err)
	}
	var sessionsTool *mcpagent.ToolDefinition
	for i := range projected {
		if projected[i].Name == "sessions" {
			sessionsTool = &projected[i]
			break
		}
	}
	if sessionsTool == nil {
		t.Fatal("sessions family tool was not projected")
	}
	props, _ := sessionsTool.InputSchema["properties"].(map[string]any)
	actionProp, _ := props["action"].(map[string]any)
	rawEnum, _ := actionProp["enum"].([]any)
	enumSet := map[string]bool{}
	for _, v := range rawEnum {
		if s, ok := v.(string); ok {
			enumSet[s] = true
		}
	}
	for _, want := range []string{"rename", "order", "archive", "unarchive", "worker", "list", "group", "move_out", "delete"} {
		if !enumSet[want] {
			t.Fatalf("projected sessions enum missing action %q: %v", want, rawEnum)
		}
	}
}
