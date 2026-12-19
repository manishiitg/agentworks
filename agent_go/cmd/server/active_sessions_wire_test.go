package server

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/costledger"
)

// TestActiveSessionWireContractMatches ensures every JSON-exported field on the
// server's internal ActiveSessionInfo stays 1:1 with apicontract.ActiveSession
// (and activeSessionToWire preserves the exact JSON wire payload).
func TestActiveSessionWireContractMatches(t *testing.T) {
	serverFields := jsonFieldTags(reflect.TypeOf(ActiveSessionInfo{}))
	wireFields := jsonFieldTags(reflect.TypeOf(apicontract.ActiveSession{}))

	for name, serverTag := range serverFields {
		wireTag, ok := wireFields[name]
		if !ok {
			t.Errorf("ActiveSessionInfo.%s (json:%q) missing from apicontract.ActiveSession — add it and regenerate schemas", name, serverTag)
			continue
		}
		if serverTag != wireTag {
			t.Errorf("ActiveSessionInfo.%s json tag %q != apicontract.ActiveSession json tag %q", name, serverTag, wireTag)
		}
	}
	for name, wireTag := range wireFields {
		if _, ok := serverFields[name]; !ok {
			t.Errorf("apicontract.ActiveSession.%s (json:%q) not present on ActiveSessionInfo", name, wireTag)
		}
	}

	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	waitingSince := now.Add(-2 * time.Minute)
	completedAt := now.Add(-30 * time.Second)
	sample := &ActiveSessionInfo{
		SessionID:                   "sess-1",
		ParentSessionID:             "parent-1",
		SessionKind:                 "chat",
		AgentMode:                   "simple",
		Status:                      "running",
		LastActivity:                now,
		CreatedAt:                   now.Add(-5 * time.Minute),
		Query:                       "Check build",
		Title:                       "UI/UX",
		LastLine:                    "Running verify",
		WorkflowName:                "wf",
		WorkflowLabel:               "WF",
		WorkspacePath:               "Crew/example",
		CrewProjectID:               "crew-1",
		PresetName:                  "preset",
		PresetQueryID:               "pq-1",
		PhaseID:                     "p1",
		PhaseName:                   "Phase 1",
		WorkshopMode:                "run",
		BotPlatform:                 "slack",
		TriggeredBy:                 "manual",
		TriggeredByLabel:            "Manual",
		LLMGuidance:                 "be concise",
		ChatsFolder:                 "_users/u/Chats",
		UserID:                      "internal-only-user",
		Username:                    "internal-only-name",
		TurnProvider:                "internal-only-provider",
		IsSyntheticTurn:             true,
		HasRunningBackgroundAgents:  true,
		RunningBackgroundAgentCount: 2,
		HasRetainedTmuxSession:      true,
		CurrentExecutionName:        "verify",
		NeedsUserInput:              true,
		WaitingEventType:            "question",
		WaitingMessage:              "Approve?",
		WaitingSince:                &waitingSince,
		DisplayStatus:               "busy",
		CanSteer:                    true,
		TurnCount:                   4,
		TotalTokens:                 12345,
		CostUSD:                     0.42,
		GitBranch:                   "main",
		TouchedFilesCount:           3,
		StuckReason:                 "Looping",
		RuntimeState: &RuntimeSnapshot{
			SessionID:      "sess-1",
			Generation:     2,
			Revision:       7,
			Phase:          runtimePhaseRunning,
			ForegroundTurn: RuntimeForegroundSnapshot{Busy: true, CanSteer: true},
			LastProgressAt: now,
			StartedAt:      now.Add(-5 * time.Minute),
			CompletedAt:    &completedAt,
			ObservedAt:     now,
		},
	}
	serverJSON, err := json.Marshal(sample)
	if err != nil {
		t.Fatalf("marshal ActiveSessionInfo: %v", err)
	}
	wireJSON, err := json.Marshal(activeSessionToWire(sample))
	if err != nil {
		t.Fatalf("marshal apicontract.ActiveSession: %v", err)
	}
	if string(serverJSON) != string(wireJSON) {
		t.Fatalf("wire JSON mismatch:\nserver=%s\n  wire=%s", serverJSON, wireJSON)
	}
}

// TestChatContextWireContractsMatch ensures chatContextView, its access/replies
// views, and costledger.SessionCost* stay 1:1 on JSON tags with
// pkg/apicontract/sessions.go.
func TestChatContextWireContractsMatch(t *testing.T) {
	assertWireStructFieldParity(t, "chatContextView", reflect.TypeOf(chatContextView{}), "apicontract.ChatContextView", reflect.TypeOf(apicontract.ChatContextView{}))
	assertWireStructFieldParity(t, "chatAccessOption", reflect.TypeOf(chatAccessOption{}), "apicontract.ChatAccessOption", reflect.TypeOf(apicontract.ChatAccessOption{}))
	assertWireStructFieldParity(t, "chatAccessView", reflect.TypeOf(chatAccessView{}), "apicontract.ChatAccessView", reflect.TypeOf(apicontract.ChatAccessView{}))
	assertWireStructFieldParity(t, "chatRepliesView", reflect.TypeOf(chatRepliesView{}), "apicontract.ChatRepliesView", reflect.TypeOf(apicontract.ChatRepliesView{}))
	assertWireStructFieldParity(t, "costledger.SessionTokens", reflect.TypeOf(costledger.SessionTokens{}), "apicontract.ChatContextTokens", reflect.TypeOf(apicontract.ChatContextTokens{}))
	assertWireStructFieldParity(t, "costledger.SessionModelCost", reflect.TypeOf(costledger.SessionModelCost{}), "apicontract.ChatContextModelCost", reflect.TypeOf(apicontract.ChatContextModelCost{}))
	assertWireStructFieldParity(t, "costledger.SessionCostPeriod", reflect.TypeOf(costledger.SessionCostPeriod{}), "apicontract.ChatContextCostPeriod", reflect.TypeOf(apicontract.ChatContextCostPeriod{}))
	assertWireStructFieldParity(t, "costledger.SessionCost", reflect.TypeOf(costledger.SessionCost{}), "apicontract.ChatContextCost", reflect.TypeOf(apicontract.ChatContextCost{}))

	now := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	sample := chatContextView{
		SessionID:       "sess-ctx",
		AutoCompactAt:   400000,
		AutoCompactNote: "Over 400K · compacts ~1m after idle",
		AccountLabel:    "Work Google · Claude & GPT",
		AccountBilling:  "subscription",
		AccountSpend:    &accountSpend{TodayUSD: 1.42, WeekUSD: 18.60, OwnShare: true},
		Limits:          []chatUsageLimit{{Label: "5h", UsedPercent: 78, PaceLabel: "~2.1× pace", PaceTone: "fast"}},
		CanCompact:      true,
		CanNewChat:      true,
		Access:          &chatAccessView{Mode: "project", Effective: "project", Options: []chatAccessOption{{Mode: "project", Available: true}}},
		Replies:         &chatRepliesView{Style: "default", Styles: []string{"default"}, NextSteps: true, UnrelatedTask: "ask", UnrelatedTasks: []string{"ask"}, GoalPlan: true, SuggestLearning: true, TrackSteps: true},
		Worker:          &chatWorkerView{On: true, Parent: "Lead"},
		Cost: &costledger.SessionCost{
			TotalUSD: 1.25,
			Basis:    "actual",
			Current:  costledger.SessionCostPeriod{Providers: []string{"claude-code"}, From: now, To: now, TotalUSD: 1.25, Calls: 2, Models: []costledger.SessionModelCost{{Model: "claude", Provider: "claude-code", USD: 1.25, Calls: 2}}},
		},
	}
	raw, err := json.Marshal(sample)
	if err != nil {
		t.Fatalf("marshal chatContextView: %v", err)
	}
	var roundTrip apicontract.ChatContextView
	if err := json.Unmarshal(raw, &roundTrip); err != nil {
		t.Fatalf("unmarshal into apicontract.ChatContextView: %v", err)
	}
	if roundTrip.SessionID != "sess-ctx" || roundTrip.AutoCompactAt != 400000 || roundTrip.AccountLabel != "Work Google · Claude & GPT" || roundTrip.AccountSpend == nil || roundTrip.AccountSpend.TodayUSD != 1.42 || len(roundTrip.Limits) != 1 || roundTrip.Limits[0].PaceTone != "fast" || roundTrip.Worker == nil || roundTrip.Worker.Parent != "Lead" || roundTrip.Cost == nil || roundTrip.Cost.TotalUSD != 1.25 {
		t.Fatalf("unexpected ChatContextView round-trip: %+v", roundTrip)
	}
}

func jsonFieldTags(rt reflect.Type) map[string]string {
	out := make(map[string]string)
	for i := 0; i < rt.NumField(); i++ {
		f := rt.Field(i)
		if !f.IsExported() {
			continue
		}
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		out[f.Name] = tag
	}
	return out
}
