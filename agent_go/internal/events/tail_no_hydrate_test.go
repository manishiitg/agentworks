package events

import (
	"testing"
	"time"
)

type stubTailJournal struct {
	events       map[string][]Event
	loadTailArgs []int
}

func (s *stubTailJournal) Append(_ string, event Event) (Event, bool, error) {
	return event, true, nil
}
func (s *stubTailJournal) LoadAll(sessionID string) ([]Event, error) {
	return append([]Event(nil), s.events[sessionID]...), nil
}
func (s *stubTailJournal) LoadTail(sessionID string, limit int) ([]Event, error) {
	s.loadTailArgs = append(s.loadTailArgs, limit)
	evts := s.events[sessionID]
	if limit > 0 && len(evts) > limit {
		evts = evts[len(evts)-limit:]
	}
	return append([]Event(nil), evts...), nil
}
func (s *stubTailJournal) DeleteSession(string) error { return nil }
func (s *stubTailJournal) Close() error               { return nil }
func (s *stubTailJournal) KnownSession(sessionID string) (bool, int64, error) {
	evts := s.events[sessionID]
	if len(evts) == 0 {
		return false, 0, nil
	}
	return true, evts[len(evts)-1].Sequence, nil
}

func TestVisitLastEventsNoHydrateKeepsColdSessionOutOfRAM(t *testing.T) {
	es := NewEventStore(1000)
	defer es.Stop()

	sid := "cold-session-1"
	now := time.Now()
	journal := &stubTailJournal{
		events: map[string][]Event{
			sid: {
				{ID: "1", Sequence: 1, Type: "user_message", Timestamp: now},
				{ID: "2", Sequence: 2, Type: "streaming_chunk", Timestamp: now.Add(time.Second)},
				{ID: "3", Sequence: 3, Type: "unified_completion", Timestamp: now.Add(2 * time.Second)},
			},
		},
	}
	es.SetDurableJournal(journal)

	// PersistedTurnOpen should inspect only the tail without hydrating the session.
	if open := es.PersistedTurnOpen(sid); open {
		t.Fatalf("expected closed turn after unified_completion")
	}
	if _, inMem := es.LastSequenceNoHydrate(sid); inMem {
		t.Fatalf("expected cold session to remain unhydrated after PersistedTurnOpen")
	}
	if len(journal.loadTailArgs) != 1 || journal.loadTailArgs[0] != 300 {
		t.Fatalf("expected single LoadTail(300) call, got %v", journal.loadTailArgs)
	}

	// In-memory VisitLastEventsNoHydrate scans in reverse without copying a slice.
	hotSID := "hot-session-1"
	es.AddEvent(hotSID, Event{ID: "a", Type: "user_message", Timestamp: now})
	es.AddEvent(hotSID, Event{ID: "b", Type: "streaming_chunk", Timestamp: now.Add(time.Second)})
	var seen []string
	inMem, seq := es.VisitLastEventsNoHydrate(hotSID, 10, func(e Event) bool {
		seen = append(seen, e.ID)
		return true
	})
	if !inMem || seq != 2 {
		t.Fatalf("expected inMem=true seq=2, got inMem=%v seq=%d", inMem, seq)
	}
	if len(seen) != 2 || seen[0] != "b" || seen[1] != "a" {
		t.Fatalf("expected reverse order [b a], got %v", seen)
	}
}

func TestLazyTerminalEventsIndexRebuildsOnlyOnRead(t *testing.T) {
	es := NewEventStore(5)
	defer es.Stop()

	sid := "lazy-term-session"
	now := time.Now()
	for i := 0; i < 8; i++ {
		es.AddEvent(sid, Event{
			Type:       "user_message",
			TerminalID: "term-1",
			Timestamp:  now.Add(time.Duration(i) * time.Second),
		})
	}

	// After retention trim, terminalEvents should be invalidated (nil) until read.
	es.mu.RLock()
	dirtyBefore := es.terminalEventsDirty[sid]
	indexBefore := es.terminalEvents[sid]
	es.mu.RUnlock()
	if !dirtyBefore || indexBefore != nil {
		t.Fatalf("expected invalidated lazy terminalEvents after trim, got dirty=%v index=%v", dirtyBefore, indexBefore != nil)
	}

	// GetTerminalEvents rebuilds lazily and returns the retained terminal events.
	res := es.GetTerminalEvents(sid, "term-1", GetTerminalEventsOptions{})
	if len(res.Events) != 5 {
		t.Fatalf("expected 5 retained terminal events after lazy rebuild, got %d", len(res.Events))
	}
	es.mu.RLock()
	dirtyAfter := es.terminalEventsDirty[sid]
	es.mu.RUnlock()
	if dirtyAfter {
		t.Fatalf("expected terminalEventsDirty cleared after GetTerminalEvents")
	}
}
