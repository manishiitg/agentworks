package events

import (
	"testing"
	"time"

	baseevents "github.com/manishiitg/mcpagent/events"
)

func TestEventStoreForwardPollSkipsPrefixAndMatchesLimits(t *testing.T) {
	store := NewEventStore(5000)
	const sessionID = "forward-poll-sess"

	const total = MaxPollingLimit + 50
	// Populate total mixed events (streaming chunks + user messages).
	now := time.Now().UTC()
	for i := 0; i < total; i++ {
		evType := "user_message"
		if i%3 == 0 {
			evType = "streaming_chunk"
		}
		store.AddEvent(sessionID, Event{
			ID:        "ev",
			Type:      evType,
			Timestamp: now.Add(time.Duration(i) * time.Millisecond),
			Data:      &baseevents.AgentEvent{Type: baseevents.EventType(evType)},
		})
	}

	// 1. Forward poll near the tail must return only the last 5 events
	// and skip all total-5 prefix events.
	skippedBefore := eventStoreForwardPollBatch.skippedPrefix.Load()
	scannedBefore := eventStoreForwardPollBatch.scanned.Load()
	sinceIdx := total - 6
	res := store.GetEvents(sessionID, GetEventsOptions{SinceIndex: sinceIdx, IncludeStreaming: true})
	if len(res.Events) != 5 || res.LastProcessedIndex != total-1 {
		t.Fatalf("tail poll mismatch: len=%d last=%d", len(res.Events), res.LastProcessedIndex)
	}
	if got := eventStoreForwardPollBatch.skippedPrefix.Load() - skippedBefore; got != int64(sinceIdx+1) {
		t.Fatalf("expected %d skipped prefix events, got %d", sinceIdx+1, got)
	}
	if got := eventStoreForwardPollBatch.scanned.Load() - scannedBefore; got != 5 {
		t.Fatalf("expected 5 scanned tail events, got %d", got)
	}

	// 2. IncludeStreaming=false filters streaming chunks in the tail only.
	resNoStream := store.GetEvents(sessionID, GetEventsOptions{SinceIndex: sinceIdx, IncludeStreaming: false})
	wantNoStream := 0
	for i := sinceIdx + 1; i < total; i++ {
		if i%3 != 0 {
			wantNoStream++
		}
	}
	if len(resNoStream.Events) != wantNoStream || resNoStream.LastProcessedIndex != total-1 {
		t.Fatalf("non-streaming tail mismatch: len=%d want=%d last=%d", len(resNoStream.Events), wantNoStream, resNoStream.LastProcessedIndex)
	}

	// 3. Already caught up returns 0 events and scans 0 events.
	scannedBefore = eventStoreForwardPollBatch.scanned.Load()
	resEmpty := store.GetEvents(sessionID, GetEventsOptions{SinceIndex: total - 1, IncludeStreaming: true})
	if len(resEmpty.Events) != 0 || resEmpty.LastProcessedIndex != total-1 {
		t.Fatalf("caught-up poll mismatch: len=%d last=%d", len(resEmpty.Events), resEmpty.LastProcessedIndex)
	}
	if got := eventStoreForwardPollBatch.scanned.Load() - scannedBefore; got != 0 {
		t.Fatalf("expected 0 scanned events when caught up, got %d", got)
	}

	// 4. MaxPollingLimit cap returns exact lastProcessedIndex relative to baseIndex.
	store.mu.Lock()
	store.sessionStartIndices[sessionID] = 100
	store.mu.Unlock()
	resCapped := store.GetEvents(sessionID, GetEventsOptions{SinceIndex: 110, IncludeStreaming: true})
	if len(resCapped.Events) != MaxPollingLimit {
		t.Fatalf("expected MaxPollingLimit=%d events, got %d", MaxPollingLimit, len(resCapped.Events))
	}
	if wantLast := 100 + 10 + MaxPollingLimit; resCapped.LastProcessedIndex != wantLast {
		t.Fatalf("capped LastProcessedIndex=%d, want %d", resCapped.LastProcessedIndex, wantLast)
	}
}
