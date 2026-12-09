package server

import (
	"context"
	"testing"
	"time"
)

func TestIsPureAgentMessageTurnAndAttribution(t *testing.T) {
	agentDelivered := context.WithValue(context.Background(), deliveredAgentMessageKey{}, map[string]interface{}{
		"source": "agent_message",
	})
	batchAgentOnly := context.WithValue(context.Background(), deliveredAgentMessageKey{}, map[string]interface{}{
		"source":                "queued_batch",
		"combined_person_input": false,
	})
	batchMixed := context.WithValue(context.Background(), deliveredAgentMessageKey{}, map[string]interface{}{
		"source":                "queued_batch",
		"combined_person_input": true,
	})
	teamPair := context.WithValue(context.Background(), deliveredAgentMessageKey{}, map[string]interface{}{
		"source": "team_pair",
	})

	cases := []struct {
		name string
		ctx  context.Context
		req  QueryRequest
		want bool
	}{
		{"person turn", context.Background(), QueryRequest{Query: "hi", TriggeredBy: "interactive"}, false},
		{"schedule turn", context.Background(), QueryRequest{Query: "check", TriggeredBy: "cron"}, false},
		{"agent trigger", context.Background(), QueryRequest{TriggeredBy: "agent_message"}, true},
		{"agent inbox", context.Background(), QueryRequest{AgentMessageInbox: "inbox-1"}, true},
		{"agent delivered ctx", agentDelivered, QueryRequest{Query: "ask"}, true},
		{"agent only queued batch", batchAgentOnly, QueryRequest{AgentMessageInbox: "inbox-1"}, true},
		{"mixed person and agent batch", batchMixed, QueryRequest{AgentMessageInbox: "inbox-1"}, false},
		{"team pair person message", teamPair, QueryRequest{Query: "pair"}, false},
	}
	for _, tc := range cases {
		if got := isPureAgentMessageTurn(tc.ctx, tc.req); got != tc.want {
			t.Fatalf("%s: isPureAgentMessageTurn() = %v, want %v", tc.name, got, tc.want)
		}
	}

	if !isAgentMessageAttribution(map[string]interface{}{"source": "agent_message"}) {
		t.Fatal("expected agent_message attribution to be agent-only")
	}
	if !isAgentMessageAttribution(map[string]interface{}{"source": "queued_batch", "combined_person_input": false}) {
		t.Fatal("expected agent-only queued_batch attribution to be agent-only")
	}
	if isAgentMessageAttribution(map[string]interface{}{"source": "queued_batch", "combined_person_input": true}) {
		t.Fatal("expected mixed queued_batch attribution not to be agent-only")
	}
	if isAgentMessageAttribution(nil) || isAgentMessageAttribution(map[string]interface{}{"source": "team_pair"}) {
		t.Fatal("expected person / team_pair attribution not to be agent-only")
	}
}

func TestSilentAgentTurnPreservesPriorNotifiableAndAllowsErrors(t *testing.T) {
	api := &StreamingAPI{
		activeSessions:     make(map[string]*ActiveSessionInfo),
		runtimeCoordinator: NewRuntimeCoordinator(),
	}
	const sid = "sess-agent-y"

	// 1. User-facing turn completes -> not silent, records LastNotifiableCompletedAt.
	api.trackActiveSession(sid, "multi-agent", "user question", "owner", "", "interactive", "Agent Y", "", "")
	api.updateSessionStatus(sid, "completed")

	snap1, ok := api.authoritativeRuntimeSnapshot(sid)
	if !ok {
		t.Fatal("expected runtime snapshot after person turn")
	}
	if snap1.SilentCompletion {
		t.Fatal("expected person turn not to be silent")
	}
	if snap1.LastNotifiableCompletedAt == nil {
		t.Fatal("expected LastNotifiableCompletedAt to be set after person turn")
	}
	firstNotifiable := *snap1.LastNotifiableCompletedAt

	// Ensure clock moves forward before the agent-to-agent turn.
	time.Sleep(5 * time.Millisecond)

	// 2. Subsequent pure agent-to-agent turn completes -> silent, preserves earlier LastNotifiableCompletedAt.
	api.trackActiveSession(sid, "multi-agent", "agent X asks agent Y", "owner", "", "agent_message", "Agent Y", "", "")
	api.noteTurnInputOrigin(sid, true, true)
	api.updateSessionStatus(sid, "completed")

	snap2, ok := api.authoritativeRuntimeSnapshot(sid)
	if !ok {
		t.Fatal("expected runtime snapshot after agent turn")
	}
	if !snap2.SilentCompletion {
		t.Fatal("expected pure agent-to-agent turn to set SilentCompletion=true")
	}
	if snap2.LastNotifiableCompletedAt == nil || !snap2.LastNotifiableCompletedAt.Equal(firstNotifiable) {
		t.Fatalf("expected LastNotifiableCompletedAt=%v to be preserved, got %v", firstNotifiable, snap2.LastNotifiableCompletedAt)
	}

	time.Sleep(5 * time.Millisecond)

	// 3. Agent-to-agent turn steered by person mid-turn -> upgraded to notifiable.
	api.trackActiveSession(sid, "multi-agent", "agent X asks again", "owner", "", "agent_message", "Agent Y", "", "")
	api.noteTurnInputOrigin(sid, true, true)
	api.noteTurnInputOrigin(sid, false, false) // person steers mid-turn
	api.updateSessionStatus(sid, "completed")

	snap3, ok := api.authoritativeRuntimeSnapshot(sid)
	if !ok {
		t.Fatal("expected runtime snapshot after mixed turn")
	}
	if snap3.SilentCompletion {
		t.Fatal("expected person-steered turn not to be silent")
	}
	if snap3.LastNotifiableCompletedAt == nil || !snap3.LastNotifiableCompletedAt.After(firstNotifiable) {
		t.Fatalf("expected LastNotifiableCompletedAt to advance after mixed turn, got %v (prior %v)", snap3.LastNotifiableCompletedAt, firstNotifiable)
	}

	// 4. Failed agent-to-agent turn must never suppress error surfacing (red dot).
	api.trackActiveSession(sid, "multi-agent", "agent X failing ask", "owner", "", "agent_message", "Agent Y", "", "")
	api.noteTurnInputOrigin(sid, true, true)
	api.updateSessionStatusWithReason(sid, "error", "tool_failed")

	snap4, ok := api.authoritativeRuntimeSnapshot(sid)
	if !ok {
		t.Fatal("expected runtime snapshot after failed agent turn")
	}
	if snap4.Phase != runtimePhaseFailed {
		t.Fatalf("expected failed phase, got %s", snap4.Phase)
	}
	if snap4.SilentCompletion {
		t.Fatal("expected failed agent-to-agent turn not to be marked silent")
	}
}
