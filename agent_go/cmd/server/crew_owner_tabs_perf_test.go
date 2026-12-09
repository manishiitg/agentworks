package server

import (
	"fmt"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productschedule"
)

func TestCrewOwnerTabsDirectLookupsAndScheduleReuseAvoidFullRebuilds(t *testing.T) {
	docs := t.TempDir()
	t.Setenv("WORKSPACE_DOCS_PATH", docs)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")

	svc, _, ctx := newCrewCreationTestEnvWithOptions(t, []agentprofiles.ProviderOption{{
		ID:       "codex",
		Label:    "Example coding agent",
		Provider: "codex-cli",
		ModelID:  "example-model",
		Models:   []string{"example-model"},
	}})
	_ = withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","can_create":true}]}`)
	profile, err := svc.registry.Resolve("work", 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	crew, err := svc.CreateCrewProject(ctx, CreateCrewRequest{
		UserID:         "owner",
		WorkflowPath:   "Workflow/build",
		Title:          "Perf Tabs",
		Purpose:        "Check direct tab lookups",
		IdempotencyKey: "perf-tabs",
	})
	if err != nil {
		t.Fatal(err)
	}

	store := defaultProductConversationRegistryStore()
	// Seed default named tab + 5 named side tabs.
	mainKey := fmt.Sprintf("%s%sdefault", crew.CrewID, codeChatSideMarker)
	mainBinding, err := resolveProductConversationBinding(ctx, "owner", profile, mainKey)
	if err != nil {
		t.Fatal(err)
	}
	mainRec, err := store.resolveOrCreate(ctx, "owner", profile, mainBinding, "")
	if err != nil {
		t.Fatal(err)
	}
	if mainBinding.ManifestPath != "" {
		if err := store.writeMainChatPointer(ctx, mainBinding.ManifestPath, mainRec.ConversationKey, mainRec.SessionID); err != nil {
			t.Fatal(err)
		}
	}
	sideRecs := make([]ProductConversationRecord, 0, 5)
	for i := 1; i <= 5; i++ {
		sideKey := fmt.Sprintf("%s%stab-%d", crew.CrewID, codeChatSideMarker, i)
		b, err := resolveProductConversationBinding(ctx, "owner", profile, sideKey)
		if err != nil {
			t.Fatal(err)
		}
		rec, err := store.resolveOrCreate(ctx, "owner", profile, b, "")
		if err != nil {
			t.Fatal(err)
		}
		agentName := fmt.Sprintf("Agent %d", i)
		if _, err := store.setAgentIdentity(ctx, "owner", profile.ID, sideKey, &agentName, nil, "owner"); err != nil {
			t.Fatal(err)
		}
		sideRecs = append(sideRecs, rec)
	}

	// Reset counters to assert direct lookup paths do zero full crewOwnerChatRecords rebuilds.
	crewOwnerTabBatch.fullBuilds.Store(0)
	crewOwnerTabBatch.keyDirect.Store(0)
	crewOwnerTabBatch.sessionDirect.Store(0)
	crewOwnerTabBatch.scheduleReused.Store(0)

	// 1. crewTabForKey: O(1) lookup, zero fullBuilds.
	target := sideRecs[2]
	tab, found, err := crewTabForKey(ctx, "owner", profile.ID, target.ConversationKey, crew.WorkspacePath)
	if err != nil || !found {
		t.Fatalf("crewTabForKey(%q) = (found=%t, err=%v), want found", target.ConversationKey, found, err)
	}
	if tab.OwnerID != "owner" || tab.Record.SessionID != target.SessionID || tab.Identity.Name != "Agent 3" {
		t.Fatalf("unexpected tab from crewTabForKey: %+v", tab)
	}
	if got := crewOwnerTabBatch.fullBuilds.Load(); got != 0 {
		t.Fatalf("crewTabForKey triggered fullBuilds=%d, want 0", got)
	}
	if got := crewOwnerTabBatch.keyDirect.Load(); got != 1 {
		t.Fatalf("crewTabForKey keyDirect=%d, want 1", got)
	}

	// 2. crewTabOwnerForSession: direct lookup, zero fullBuilds.
	ownerID, ok := crewTabOwnerForSession(ctx, "owner", target.SessionID)
	if !ok || ownerID != "owner" {
		t.Fatalf("crewTabOwnerForSession(%q) = (%q, %t), want (owner, true)", target.SessionID, ownerID, ok)
	}
	if got := crewOwnerTabBatch.fullBuilds.Load(); got != 0 {
		t.Fatalf("crewTabOwnerForSession triggered fullBuilds=%d, want 0", got)
	}
	if got := crewOwnerTabBatch.sessionDirect.Load(); got != 1 {
		t.Fatalf("crewTabOwnerForSession sessionDirect=%d, want 1", got)
	}

	// 3. projectScheduleAgentName standalone uses crewTabForKey, zero fullBuilds.
	job := productScheduleJob{
		UserID:        "owner",
		Profile:       profile,
		ProjectID:     crew.CrewID,
		ProjectTitle:  "Perf Tabs",
		WorkspacePath: crew.WorkspacePath,
		Schedule: productschedule.Schedule{
			ID:             "sched-1",
			Name:           "Daily check",
			ChatKey:        target.ConversationKey,
			CronExpression: "0 9 * * *",
			Enabled:        true,
		},
	}
	if got := projectScheduleAgentName(job, target.ConversationKey); got != "Agent 3" {
		t.Fatalf("projectScheduleAgentName = %q, want Agent 3", got)
	}
	if got := crewOwnerTabBatch.fullBuilds.Load(); got != 0 {
		t.Fatalf("projectScheduleAgentName triggered fullBuilds=%d, want 0", got)
	}

	// 4. Listing 15 schedules via jobResponseWithChats builds crewOwnerChatRecords ONCE, not 30x.
	dispatcher := &ProjectActionDispatcher{}
	chatsCache := scheduleProjectChatsCache{}
	for i := 0; i < 15; i++ {
		j := job
		j.Schedule.ID = fmt.Sprintf("sched-%d", i)
		resp := dispatcher.jobResponseWithChats(j, crew.WorkspacePath, chatsCache)
		if resp.Starts != "Sends a message to Agent 3 · Agent 3" {
			t.Fatalf("schedule %d Starts = %q, want Sends a message to Agent 3 · Agent 3", i, resp.Starts)
		}
		if len(resp.RunDestinations) < 6 {
			t.Fatalf("schedule %d RunDestinations = %+v, want >=6 entries", i, resp.RunDestinations)
		}
	}
	if got := crewOwnerTabBatch.fullBuilds.Load(); got != 1 {
		t.Fatalf("15 schedules via jobResponseWithChats triggered fullBuilds=%d, want 1", got)
	}
	if got := crewOwnerTabBatch.scheduleReused.Load(); got != 14 {
		t.Fatalf("15 schedules via jobResponseWithChats scheduleReused=%d, want 14", got)
	}

	// Sanity-check main tab lookup matches crewOwnerChatRecords.
	allTabs, err := crewOwnerChatRecords(ctx, "owner", profile.ID, crew.CrewID, crew.WorkspacePath)
	if err != nil {
		t.Fatal(err)
	}
	mainTab, mainFound, err := crewTabForKey(ctx, "owner", profile.ID, mainRec.ConversationKey, crew.WorkspacePath)
	if err != nil || !mainFound {
		t.Fatalf("crewTabForKey(main) = (found=%t, err=%v)", mainFound, err)
	}
	matched := false
	for _, item := range allTabs {
		if item.Record.ConversationKey == mainRec.ConversationKey && item.Record.SessionID == mainTab.Record.SessionID && item.Record.IsDefaultAgent == mainTab.Record.IsDefaultAgent {
			matched = true
			break
		}
	}
	if !matched {
		t.Fatalf("direct mainTab %+v did not match crewOwnerChatRecords %+v", mainTab, allTabs)
	}
}
