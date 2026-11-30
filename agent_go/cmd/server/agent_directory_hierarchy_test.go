package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// #4946: list_agents exposes left-menu group and nested parent/children hierarchy
// for the caller's own agents (including local Mac app chat rows matched via
// agent_name), keeps it private from colliding foreign rows, omits hidden
// children, and preserves the framing through compactAgentDirectory.
func TestAgentDirectoryExposesParentChildrenGroupAndKeepsPersonalBoundary(t *testing.T) {
	_ = newTriggerLinkEnv(t)
	device := "device-1"
	parentKey := "proj:chat:sup"
	childAKey := "proj:chat:alpha"
	childBKey := "proj:chat:beta"
	hiddenKey := "proj:chat:hidden"

	preferences := productConversationRegistryDocument{
		AgentGroups: map[string]map[string]string{
			"work/proj": {parentKey: "Platform"},
		},
		Agents: map[string]ProductAgentIdentity{
			"work/" + parentKey: {Name: "Supervisor"},
			"work/" + childAKey: {Name: "Child Alpha", ForkedFrom: parentKey},
			"work/" + childBKey: {Name: "Child Beta", ForkedFrom: parentKey},
			"work/" + hiddenKey: {Name: "Hidden Child", ForkedFrom: parentKey, Unpinned: true},
		},
		Entries: map[string]ProductConversationRecord{
			"work/" + parentKey: {ProfileID: crewProfileID, ResourceID: "proj", ConversationKey: parentKey, ConversationID: "conv-sup"},
			"work/" + childAKey: {ProfileID: crewProfileID, ResourceID: "proj", ConversationKey: childAKey, ConversationID: "conv-a"},
			"work/" + childBKey: {ProfileID: crewProfileID, ResourceID: "proj", ConversationKey: childBKey, ConversationID: "conv-b"},
			"work/" + hiddenKey: {ProfileID: crewProfileID, ResourceID: "proj", ConversationKey: hiddenKey, ConversationID: "conv-h"},
		},
	}

	parentApp := desktopAppAgentName(device, "conv-sup")
	childAApp := desktopAppAgentName(device, "conv-a")
	hiddenApp := desktopAppAgentName(device, "conv-h")

	parentRow := map[string]any{
		"kind": "connected_agent", "agent_id": "1", "agent_name": parentApp,
		"name": "Supervisor", "target": "agent:owner/" + parentApp, "yours": true,
	}
	childARow := map[string]any{
		"kind": "connected_agent", "agent_id": "2", "agent_name": childAApp,
		"name": "Child Alpha", "target": "agent:owner/" + childAApp, "yours": true,
	}
	childBRow := map[string]any{
		"kind": "crew_agent", "agent_id": "3", "chat_id": childBKey,
		"name": "Child Beta", "target": "agent:owner/chat-beta", "yours": true,
	}
	hiddenRow := map[string]any{
		"kind": "connected_agent", "agent_id": "4", "agent_name": hiddenApp,
		"name": "Hidden Child", "target": "agent:owner/" + hiddenApp, "yours": true,
	}
	foreignRow := map[string]any{
		"kind": "team_agent", "agent_id": "5", "agent_name": parentApp,
		"name": "Other Person Agent", "owner": "teammate", "target": "network:conn:agent:teammate/" + parentApp, "yours": false,
	}
	rows := []map[string]any{parentRow, childARow, childBRow, hiddenRow, foreignRow}

	annotateDirectoryHiddenAgents(rows, preferences, device)
	annotateDirectoryAgentGroups(rows, preferences, device)

	if parentRow["group"] != "Platform" {
		t.Fatalf("parent group = %v, want Platform", parentRow["group"])
	}
	kids, _ := parentRow["children"].([]string)
	if !slices.Equal(kids, []string{"Child Alpha", "Child Beta"}) {
		t.Fatalf("parent children = %v, want [Child Alpha Child Beta] (excluding hidden)", kids)
	}
	if childARow["parent"] != "Supervisor" || childBRow["parent"] != "Supervisor" {
		t.Fatalf("child parents = %v, %v", childARow["parent"], childBRow["parent"])
	}
	if foreignRow["group"] != nil || foreignRow["parent"] != nil || foreignRow["children"] != nil {
		t.Fatalf("personal hierarchy leaked to foreign row: %v", foreignRow)
	}

	// Verify compactAgentDirectory keeps group/parent/children, adds framing hint,
	// bounds oversized children, and supports searching by group and parent.
	out := compactAgentDirectory(t.Context(), "owner", map[string]any{"agents": rows}, "", 0)
	hint, _ := out["hint"].(string)
	for _, want := range []string{"parent/children", "sub-agent", "supervisor", "working equals"} {
		if !strings.Contains(hint, want) {
			t.Fatalf("hint missing %q: %s", want, hint)
		}
	}
	byName := map[string]map[string]any{}
	for _, row := range out["agents"].([]map[string]any) {
		byName[stringField(row["name"])] = row
	}
	if byName["Supervisor"]["group"] != "Platform" {
		t.Fatalf("compact parent lost group: %v", byName["Supervisor"])
	}
	if gotKids, _ := byName["Supervisor"]["children"].([]string); !slices.Equal(gotKids, []string{"Child Alpha", "Child Beta"}) {
		t.Fatalf("compact parent lost children: %v", byName["Supervisor"])
	}
	if byName["Child Alpha"]["parent"] != "Supervisor" || byName["Child Beta"]["parent"] != "Supervisor" {
		t.Fatalf("compact child lost parent: alpha=%v beta=%v", byName["Child Alpha"], byName["Child Beta"])
	}
	if byName["Other Person Agent"]["group"] != nil || byName["Other Person Agent"]["children"] != nil {
		t.Fatalf("compact foreign row leaked hierarchy: %v", byName["Other Person Agent"])
	}

	// Search by group and by parent.
	byGroup := compactAgentDirectory(t.Context(), "owner", map[string]any{"agents": rows}, "Platform", 0)
	if got := byGroup["agents"].([]map[string]any); len(got) != 1 || got[0]["name"] != "Supervisor" {
		t.Fatalf("group search = %v", got)
	}
	byParent := compactAgentDirectory(t.Context(), "owner", map[string]any{"agents": rows}, "Supervisor", 0)
	if got := byParent["agents"].([]map[string]any); len(got) != 4 {
		t.Fatalf("parent search returned %d rows, want 4 (parent + 3 children): %v", len(got), got)
	}

	// Oversized children list is bounded to 10 items of <= 80 bytes (+ ellipsis).
	many := make([]string, 0, 15)
	for i := 0; i < 15; i++ {
		many = append(many, fmt.Sprintf("Child-%02d-%s", i, strings.Repeat("x", 120)))
	}
	bounded := compactAgentDirectory(t.Context(), "owner", map[string]any{"agents": []map[string]any{
		{"kind": "connected_agent", "agent_id": "99", "name": "Wide", "target": "agent:owner/wide", "yours": true, "children": many},
	}}, "", 0)
	gotBounded := bounded["agents"].([]map[string]any)[0]["children"].([]string)
	if len(gotBounded) != 10 {
		t.Fatalf("bounded children len = %d, want 10", len(gotBounded))
	}
	if len(gotBounded[0]) > 84 {
		t.Fatalf("bounded child item too long: %d", len(gotBounded[0]))
	}
}

// #4946: list_project_chats exposes parent, forked_from, children, and group,
// excludes hidden children unless include_hidden=true, and documents hierarchy roles.
func TestListProjectChatsExposesParentChildrenGroupAndExcludesHiddenChildren(t *testing.T) {
	t.Setenv("WORKSPACE_DOCS_PATH", t.TempDir())
	env := newTriggerLinkEnv(t)
	crewOwnerTabsFixture(t, env)
	env.api.agentProfiles = env.svc.registry
	bridgeRouteTestMain(t, env.api, "owner", "beta")

	owner := &UserClaims{UserID: "owner", Username: "owner"}
	ctx := context.WithValue(context.Background(), UserContextKey, owner)
	profile, err := env.svc.registry.Resolve("work", 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	binding, owned, err := resolveConversationBindingForUser(ctx, "owner", profile, "beta")
	if err != nil || !owned {
		t.Fatalf("binding = %v %v", owned, err)
	}
	mainConv, err := defaultProductConversationRegistryStore().resolveOrCreate(ctx, "owner", profile, binding, "")
	if err != nil {
		t.Fatal(err)
	}

	openTab := func(name string) string {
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

	parentKey := openTab("Supervisor")
	childAKey := openTab("Child A")
	childBKey := openTab("Child B")
	hiddenKey := openTab("Hidden C")

	store := defaultProductConversationRegistryStore()
	if _, err := store.editAgentGroups(ctx, "owner", "work", "beta", agentGroupEdit{Op: "new", Key: parentKey, Name: "Engineering"}); err != nil {
		t.Fatal(err)
	}
	for _, child := range []string{childAKey, childBKey, hiddenKey} {
		if _, err := store.setChatContextOptions(ctx, "owner", "work", child, chatContextChange{ForkedFrom: &parentKey}, "owner"); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.setSideChatPinned(ctx, "owner", "work", "beta", hiddenKey, false, false); err != nil {
		t.Fatal(err)
	}

	reg := &recordingRegistrar{}
	if err := env.api.registerCodeChatTools(reg, nil, "owner", mainConv.SessionID, binding.WorkspacePath, nil); err != nil {
		t.Fatal(err)
	}
	tool := reg.tools["list_project_chats"]
	for _, want := range []string{"sub-agent", "supervisor", "working equals"} {
		if !strings.Contains(tool.desc, want) {
			t.Fatalf("list_project_chats desc missing %q: %s", want, tool.desc)
		}
	}

	callList := func(includeHidden bool) map[string]map[string]any {
		raw, err := tool.exec(internalBotRequestContext(ctx, "owner"), map[string]any{"include_hidden": includeHidden})
		if err != nil {
			t.Fatal(err)
		}
		var payload struct {
			Chats []map[string]any `json:"chats"`
		}
		if err := json.Unmarshal([]byte(raw), &payload); err != nil {
			t.Fatal(err)
		}
		byName := map[string]map[string]any{}
		for _, c := range payload.Chats {
			byName[stringField(c["name"])] = c
		}
		return byName
	}

	visible := callList(false)
	if visible["Hidden C"] != nil {
		t.Fatal("hidden child appeared when include_hidden=false")
	}
	if visible["Supervisor"]["group"] != "Engineering" {
		t.Fatalf("parent group = %v", visible["Supervisor"])
	}
	if got := agentDirectoryBoundedStrings(visible["Supervisor"]["children"], 10, 80); !slices.Equal(got, []string{"Child A", "Child B"}) {
		t.Fatalf("visible parent children = %v, want [Child A Child B]", got)
	}
	if visible["Child A"]["parent"] != "Supervisor" || visible["Child A"]["forked_from"] != "Supervisor" {
		t.Fatalf("child A parent/forked_from = %v", visible["Child A"])
	}

	withHidden := callList(true)
	if got := agentDirectoryBoundedStrings(withHidden["Supervisor"]["children"], 10, 80); !slices.Equal(got, []string{"Child A", "Child B", "Hidden C"}) {
		t.Fatalf("include_hidden parent children = %v, want [Child A Child B Hidden C]", got)
	}
}
