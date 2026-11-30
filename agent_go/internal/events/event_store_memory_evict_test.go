package events

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	baseevents "github.com/manishiitg/mcpagent/events"
)

func TestLastEventsRawDoesNotHydrateColdSession(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "events.db")
	journal, err := OpenSQLiteEventJournal(dbPath)
	if err != nil {
		t.Fatalf("OpenSQLiteEventJournal: %v", err)
	}
	defer journal.Close()

	now := time.Now()
	const sid = "cold-last-events-raw"
	for i := 1; i <= 5; i++ {
		if _, _, err := journal.Append(sid, Event{
			ID:        "ev-" + string(rune('0'+i)),
			Type:      "user_message",
			Timestamp: now.Add(time.Duration(i) * time.Second),
		}); err != nil {
			t.Fatalf("Append(%d): %v", i, err)
		}
	}

	es := NewEventStore(100)
	defer es.Stop()
	es.SetDurableJournal(journal)

	rows := es.LastEventsRaw(sid, 3)
	if len(rows) != 3 {
		t.Fatalf("expected 3 tail events, got %d", len(rows))
	}
	if rows[0].Sequence != 3 || rows[1].Sequence != 4 || rows[2].Sequence != 5 {
		t.Fatalf("expected chronological sequences [3 4 5], got [%d %d %d]", rows[0].Sequence, rows[1].Sequence, rows[2].Sequence)
	}
	if _, inMem := es.LastSequenceNoHydrate(sid); inMem {
		t.Fatalf("expected cold session to remain unhydrated after LastEventsRaw")
	}

	// Active/in-memory session still reads directly from RAM.
	const hot = "hot-last-events-raw"
	es.AddEvent(hot, Event{ID: "h1", Type: "user_message", Timestamp: now})
	es.AddEvent(hot, Event{ID: "h2", Type: "streaming_chunk", Timestamp: now.Add(time.Second)})
	hotRows := es.LastEventsRaw(hot, 1)
	if len(hotRows) != 1 || hotRows[0].ID != "h2" {
		t.Fatalf("expected [h2] from hot session, got %+v", hotRows)
	}
}

func TestEvictIdleSessionsEvictsIdleDurableOnlyAndRehydratesOnDemand(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "events.db")
	journal, err := OpenSQLiteEventJournal(dbPath)
	if err != nil {
		t.Fatalf("OpenSQLiteEventJournal: %v", err)
	}
	defer journal.Close()

	es := NewEventStore(100)
	defer es.Stop()
	es.SetDurableJournal(journal)

	now := time.Now()
	const (
		idleDurable = "durable-idle"
		subDurable  = "durable-subscribed"
		hotDurable  = "durable-recent"
		liveOnly    = "live-only-session"
	)

	for _, sid := range []string{idleDurable, subDurable, hotDurable} {
		es.SetSessionPersistenceClass(sid, SessionPersistenceInteractiveChat)
		es.AddEvent(sid, Event{ID: sid + "-1", Type: "user_message", Timestamp: now})
		es.AddEvent(sid, Event{ID: sid + "-2", Type: "unified_completion", Timestamp: now.Add(time.Second)})
	}
	// Live-only (non-durable) session must never be evicted.
	es.AddEvent(liveOnly, Event{ID: "live-1", Type: "user_message", Timestamp: now})

	// Subscribe to subDurable so it stays protected even if old.
	sub := es.Subscribe(subDurable)
	defer es.Unsubscribe(subDurable, sub)

	// Mark idleDurable, subDurable, and liveOnly as aged past 15m; leave hotDurable fresh.
	oldTime := time.Now().Add(-30 * time.Minute).UnixNano()
	es.lastActivity.Store(idleDurable, oldTime)
	es.lastActivity.Store(subDurable, oldTime)
	es.lastActivity.Store(liveOnly, oldTime)

	evicted := es.EvictIdleSessions(15 * time.Minute)
	if evicted != 1 {
		t.Fatalf("expected exactly 1 evicted session, got %d", evicted)
	}
	if _, inMem := es.LastSequenceNoHydrate(idleDurable); inMem {
		t.Fatalf("expected %s to be evicted from RAM", idleDurable)
	}
	for _, keep := range []string{subDurable, hotDurable, liveOnly} {
		if _, inMem := es.LastSequenceNoHydrate(keep); !inMem {
			t.Fatalf("expected %s to remain in RAM", keep)
		}
	}

	// Reopening idleDurable re-hydrates cleanly from SQLite with all events intact.
	res := es.GetEvents(idleDurable, GetEventsOptions{SinceIndex: -1})
	if !res.Exists || len(res.Events) != 2 {
		t.Fatalf("expected rehydrated idle session with 2 events, got exists=%v count=%d", res.Exists, len(res.Events))
	}

	// Appending after eviction keeps monotonic sequence numbers.
	if err := es.AddEventChecked(idleDurable, Event{ID: idleDurable + "-3", Type: "user_message", Timestamp: now.Add(2 * time.Second)}); err != nil {
		t.Fatalf("AddEventChecked after eviction: %v", err)
	}
	tail := es.LastEventsRaw(idleDurable, 3)
	if len(tail) != 3 || tail[2].Sequence != 3 {
		t.Fatalf("expected 3 events ending at seq=3 after rehydration, got len=%d tail=%+v", len(tail), tail)
	}
}

func TestEstimateEventBytesCountsGenericEventData(t *testing.T) {
	bigText := strings.Repeat("x", 64*1024)
	ev := Event{
		ID:   "gen-1",
		Type: "tool_call_end",
		Data: &baseevents.AgentEvent{
			Type: baseevents.EventType("tool_call_end"),
			Data: &baseevents.GenericEventData{
				Data: map[string]interface{}{
					"result": bigText,
					"nested": map[string]interface{}{"detail": "ok"},
				},
			},
		},
	}
	got := estimateEventBytes(ev)
	if got < 64*1024 {
		t.Fatalf("expected GenericEventData estimate >= 64KB, got %d", got)
	}
}
