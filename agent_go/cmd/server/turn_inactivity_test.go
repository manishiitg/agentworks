package server

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	unifiedevents "github.com/manishiitg/mcpagent/events"
)

func TestTurnInactivitySurfacesRetryReasonWithoutResettingCap(t *testing.T) {
	store := events.NewEventStore(50)
	defer store.Stop()
	api := &StreamingAPI{eventStore: store}

	started := time.Now().Add(-10 * time.Minute)
	state := &turnInactivityState{
		sessionID:      "retry-idle-session",
		executionID:    "exec-1",
		startedAt:      started,
		turnStartedAt:  started,
		lastOutputAt:   started,
		quietMinute:    4,
		tools:          map[string]idleTool{},
		activityOwners: map[string]bool{"exec-1": true},
	}

	retryNotice := unifiedevents.NewRetryAttemptEvent(1, 2, 0, "gemini-4-neon-high", "agy-cli", "native_retry_start", false, 0, "API error (attempt 3): read tcp timeout")
	retryEvent := events.Event{
		ID:            "retry-3",
		Type:          "retry_attempt",
		Timestamp:     time.Now(),
		SessionID:     state.sessionID,
		ExecutionID:   state.executionID,
		ExecutionKind: "main_agent",
		Data:          unifiedevents.NewAgentEvent(retryNotice),
	}

	// Retry updates refresh the quiet status label without resetting lastOutputAt.
	if !state.observe(retryEvent, time.Now()) {
		t.Fatal("expected quiet turn to refresh its status label when a retry starts")
	}
	if !state.lastOutputAt.Equal(started) {
		t.Fatalf("retry_attempt must not reset lastOutputAt: got %v, want %v", state.lastOutputAt, started)
	}
	api.emitTurnActivityState(state)
	all := store.GetAllEventsRaw(state.sessionID)
	if len(all) == 0 {
		t.Fatal("expected turn_phase event")
	}
	phaseData, _ := all[len(all)-1].Data.Data.(*unifiedevents.GenericEventData)
	if got, _ := phaseData.Data["text"].(string); got != "Retrying model request (attempt 3) · 4 min" {
		t.Fatalf("quiet phase text = %q, want retry status", got)
	}

	idleErr := state.idleError()
	if !errors.Is(idleErr, errTurnInactive) {
		t.Fatalf("retry idle error must wrap errTurnInactive: %v", idleErr)
	}
	if !strings.Contains(idleErr.Error(), "(attempt 3)") || !strings.Contains(idleErr.Error(), "read tcp timeout") {
		t.Fatalf("retry idle error missing detail: %q", idleErr.Error())
	}

	api.emitIdleTurnFailure(state.sessionID, state.executionID, idleErr)
	all = store.GetAllEventsRaw(state.sessionID)
	completion, ok := all[len(all)-1].Data.Data.(*unifiedevents.UnifiedCompletionEvent)
	if !ok || completion.Error != idleErr.Error() {
		t.Fatalf("unified_completion error = %+v, want %q", all[len(all)-1].Data.Data, idleErr.Error())
	}

	// Real model output clears retry state so a later idle timeout uses the generic message.
	chunkEvent := events.Event{
		ID:            "chunk-1",
		Type:          "streaming_chunk",
		Timestamp:     time.Now(),
		SessionID:     state.sessionID,
		ExecutionID:   state.executionID,
		ExecutionKind: "main_agent",
		Data:          unifiedevents.NewAgentEvent(&unifiedevents.StreamingChunkEvent{Content: "recovered"}),
	}
	state.observe(chunkEvent, time.Now())
	if state.retryAttempt != 0 || state.retryError != "" {
		t.Fatalf("real output should clear retry state: attempt=%d error=%q", state.retryAttempt, state.retryError)
	}
	if got := state.idleError(); got != errTurnInactive {
		t.Fatalf("after recovery, idleError() = %v, want errTurnInactive", got)
	}
}
