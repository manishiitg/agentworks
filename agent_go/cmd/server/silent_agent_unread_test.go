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

func TestSilentCompactionTurnSuppressesUnreadAndPreservesPriorNotifiable(t *testing.T) {
	api := &StreamingAPI{
		activeSessions:     make(map[string]*ActiveSessionInfo),
		runtimeCoordinator: NewRuntimeCoordinator(),
	}
	relay := &desktopRelayBusy{api: api}

	// 1. Cold session (e.g. after app restart): compaction-only turn completes silently with no notifiable timestamp.
	const coldSID = "sess-cold-compact"
	api.trackActiveSessionWithTurnFlags(coldSID, "multi-agent", "prior message", "owner", "", "interactive", "Cold Chat", "", "", false, true)
	if !relay.shouldSkipFinishedNotify(coldSID) {
		t.Fatal("expected mobile relay finished notify to skip compaction-only turn")
	}
	if active, _ := api.getActiveSession(coldSID); active.silentCompletionReason() != "compaction_only" {
		t.Fatalf("expected silentCompletionReason=compaction_only, got %q", active.silentCompletionReason())
	}
	api.updateSessionStatus(coldSID, "completed")

	coldSnap, ok := api.authoritativeRuntimeSnapshot(coldSID)
	if !ok {
		t.Fatal("expected runtime snapshot after cold compaction")
	}
	if !coldSnap.SilentCompletion {
		t.Fatal("expected compaction-only turn to set SilentCompletion=true")
	}
	if coldSnap.LastNotifiableCompletedAt != nil {
		t.Fatalf("expected LastNotifiableCompletedAt=nil after cold compaction, got %v", coldSnap.LastNotifiableCompletedAt)
	}

	// 2. Warm session with prior user reply: compaction preserves the older LastNotifiableCompletedAt without advancing it.
	const warmSID = "sess-warm-compact"
	api.trackActiveSession(warmSID, "multi-agent", "user question", "owner", "", "interactive", "Warm Chat", "", "")
	api.updateSessionStatus(warmSID, "completed")
	warmBefore, ok := api.authoritativeRuntimeSnapshot(warmSID)
	if !ok || warmBefore.LastNotifiableCompletedAt == nil {
		t.Fatal("expected LastNotifiableCompletedAt after user turn")
	}
	firstNotifiable := *warmBefore.LastNotifiableCompletedAt

	time.Sleep(5 * time.Millisecond)

	api.trackActiveSessionWithTurnFlags(warmSID, "multi-agent", "user question", "owner", "", "interactive", "Warm Chat", "", "", false, true)
	api.updateSessionStatus(warmSID, "completed")
	warmAfter, ok := api.authoritativeRuntimeSnapshot(warmSID)
	if !ok {
		t.Fatal("expected runtime snapshot after warm compaction")
	}
	if !warmAfter.SilentCompletion {
		t.Fatal("expected warm compaction turn to set SilentCompletion=true")
	}
	if warmAfter.LastNotifiableCompletedAt == nil || !warmAfter.LastNotifiableCompletedAt.Equal(firstNotifiable) {
		t.Fatalf("expected LastNotifiableCompletedAt=%v to be preserved, got %v", firstNotifiable, warmAfter.LastNotifiableCompletedAt)
	}

	time.Sleep(5 * time.Millisecond)

	// 3. Subsequent normal person turn clears compaction flag and advances LastNotifiableCompletedAt.
	api.trackActiveSessionWithTurnFlags(warmSID, "multi-agent", "follow up", "owner", "", "interactive", "Warm Chat", "", "", false, false)
	api.updateSessionStatus(warmSID, "completed")
	warmNext, ok := api.authoritativeRuntimeSnapshot(warmSID)
	if !ok {
		t.Fatal("expected runtime snapshot after follow-up person turn")
	}
	if warmNext.SilentCompletion {
		t.Fatal("expected follow-up person turn not to be silent")
	}
	if warmNext.LastNotifiableCompletedAt == nil || !warmNext.LastNotifiableCompletedAt.After(firstNotifiable) {
		t.Fatalf("expected LastNotifiableCompletedAt to advance after follow-up turn, got %v (prior %v)", warmNext.LastNotifiableCompletedAt, firstNotifiable)
	}
}
