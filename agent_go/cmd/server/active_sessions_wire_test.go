package server

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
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
