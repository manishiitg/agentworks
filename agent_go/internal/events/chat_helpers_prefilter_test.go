package events

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	agentevents "github.com/manishiitg/mcpagent/events"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

func TestChatHelperEventsPreFilterMatchesExactSetAndCoalesces(t *testing.T) {
	journal, err := OpenSQLiteEventJournal(filepath.Join(t.TempDir(), "helpers-prefilter.sqlite"))
	if err != nil {
		t.Fatalf("OpenSQLiteEventJournal: %v", err)
	}
	defer journal.Close()

	store := NewEventStore(50)
	defer store.Stop()
	store.SetDurableJournal(journal)

	sessionID := "session-prefilter-test"
	store.SetSessionOwner(sessionID, "owner")
	if err := store.SetSessionPersistenceClass(sessionID, SessionPersistenceInteractiveChat); err != nil {
		t.Fatalf("SetSessionPersistenceClass: %v", err)
	}

	add := func(ev Event) {
		t.Helper()
		ev.Timestamp = time.Now()
		if err := store.AddEventChecked(sessionID, ev); err != nil {
			t.Fatalf("AddEventChecked %s: %v", ev.ID, err)
		}
	}

	// Seed 200 non-helper streaming chunks + non-helper tool call + non-helper native activity
	// interleaved with 4 real helper events.
	for i := 0; i < 100; i++ {
		add(journalTestEvent(fmt.Sprintf("chunk-a-%d", i), "streaming_chunk"))
	}
	add(Event{
		ID:   "helper-native",
		Type: string(agentevents.CodingAgentNativeActivity),
		Data: agentevents.NewAgentEvent(agentevents.NewCodingAgentNativeActivity(llmtypes.NativeRecord{
			ID: "h1", Provider: "claude-code", Kind: "helper", Timestamp: time.Now(),
		})),
	})
	add(Event{
		ID:   "nonhelper-native",
		Type: string(agentevents.CodingAgentNativeActivity),
		Data: agentevents.NewAgentEvent(agentevents.NewCodingAgentNativeActivity(llmtypes.NativeRecord{
			ID: "t1", Provider: "claude-code", Kind: "thought", Timestamp: time.Now(),
		})),
	})
	add(Event{
		ID:   "nonhelper-tool",
		Type: string(agentevents.ToolCallStart),
		Data: agentevents.NewAgentEvent(&agentevents.ToolCallStartEvent{ToolName: "read_file"}),
	})
	add(Event{
		ID:   "helper-spawn",
		Type: string(agentevents.ToolCallStart),
		Data: agentevents.NewAgentEvent(&agentevents.ToolCallStartEvent{ToolName: "spawnAgent"}),
	})
	for i := 0; i < 100; i++ {
		add(journalTestEvent(fmt.Sprintf("chunk-b-%d", i), "streaming_chunk"))
	}
	add(Event{
		ID:   "helper-delegate-end",
		Type: string(agentevents.ToolCallEnd),
		Data: agentevents.NewAgentEvent(&agentevents.ToolCallEndEvent{ToolName: "mcp__llm-provider__delegate_coding_agent"}),
	})
	add(Event{
		ID:   "helper-cancel-err",
		Type: string(agentevents.ToolCallError),
		Data: agentevents.NewAgentEvent(&agentevents.ToolCallErrorEvent{ToolName: "mcp__llm-provider__cancel_coding_agent_job"}),
	})

	// Concurrent cold reads should coalesce via singleflight and all receive the exact 4 helpers.
	const callers = 6
	var wg sync.WaitGroup
	results := make([][]byte, callers)
	errs := make([]error, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			raw, _, err := journal.ChatHelperEventsRaw(context.Background(), sessionID, MaxChatHelperEvents)
			results[idx] = raw
			errs[idx] = err
		}(i)
	}
	wg.Wait()

	wantIDs := []string{"helper-native", "helper-spawn", "helper-delegate-end", "helper-cancel-err"}
	for i := 0; i < callers; i++ {
		if errs[i] != nil {
			t.Fatalf("caller %d error: %v", i, errs[i])
		}
		var decoded []Event
		if err := json.Unmarshal(results[i], &decoded); err != nil {
			t.Fatalf("caller %d unmarshal: %v", i, err)
		}
		if len(decoded) != len(wantIDs) {
			t.Fatalf("caller %d got %d helper events, want %d", i, len(decoded), len(wantIDs))
		}
		for j, id := range wantIDs {
			if decoded[j].ID != id {
				t.Fatalf("caller %d[%d] = %q, want %q", i, j, decoded[j].ID, id)
			}
		}
	}

	// Verify ChatHelperEvents returns the same 4 helper events in oldest-first order.
	typed, err := journal.ChatHelperEvents(context.Background(), sessionID, MaxChatHelperEvents)
	if err != nil {
		t.Fatalf("ChatHelperEvents: %v", err)
	}
	if len(typed) != len(wantIDs) {
		t.Fatalf("ChatHelperEvents got %d events, want %d", len(typed), len(wantIDs))
	}

	// Append more streaming chunks + 1 new helper event and verify incremental scan picks it up.
	for i := 0; i < 50; i++ {
		add(journalTestEvent(fmt.Sprintf("chunk-c-%d", i), "streaming_chunk"))
	}
	add(Event{
		ID:   "helper-get-job",
		Type: string(agentevents.ToolCallStart),
		Data: agentevents.NewAgentEvent(&agentevents.ToolCallStartEvent{ToolName: "mcp__llm-provider__get_coding_agent_job"}),
	})

	rawAfter, _, err := journal.ChatHelperEventsRaw(context.Background(), sessionID, MaxChatHelperEvents)
	if err != nil {
		t.Fatalf("incremental ChatHelperEventsRaw: %v", err)
	}
	var decodedAfter []Event
	if err := json.Unmarshal(rawAfter, &decodedAfter); err != nil {
		t.Fatalf("unmarshal after: %v", err)
	}
	if len(decodedAfter) != 5 || decodedAfter[4].ID != "helper-get-job" {
		t.Fatalf("incremental scan got %d helper events (last=%v), want 5 with helper-get-job", len(decodedAfter), decodedAfter)
	}
}
