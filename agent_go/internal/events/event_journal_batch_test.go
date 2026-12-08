package events

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	agentevents "github.com/manishiitg/mcpagent/events"
)

func TestSQLiteEventJournalAppendBatchDeduplicatesAndSpills(t *testing.T) {
	journal, err := OpenSQLiteEventJournal(filepath.Join(t.TempDir(), "events.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()

	const sessionID = "batch-session"
	now := time.Now().UTC().Truncate(time.Millisecond)
	oversizedText := strings.Repeat("x", maxDurableChatEventBytes+4096)

	makeEv := func(id, text string) Event {
		return Event{
			ID:        id,
			Type:      "user_message",
			Timestamp: now,
			SessionID: sessionID,
			Data:      agentevents.NewAgentEvent(NewGenericEventData("user_message", map[string]interface{}{"content": text})),
		}
	}

	batch1 := []Event{
		makeEv("ev-1", "first"),
		makeEv("ev-2", "second"),
		makeEv("ev-2", "duplicate-within-batch"),
		makeEv("ev-3", oversizedText),
	}
	inserted, bytesWritten, err := journal.AppendBatch(sessionID, batch1)
	if err != nil {
		t.Fatalf("AppendBatch(batch1) failed: %v", err)
	}
	if inserted != 3 {
		t.Fatalf("expected 3 unique events inserted, got %d", inserted)
	}
	if bytesWritten <= 0 {
		t.Fatalf("expected bytesWritten > 0, got %d", bytesWritten)
	}

	// Second batch repeats ev-1 (must be skipped) and appends ev-4 at sequence 4.
	batch2 := []Event{
		makeEv("ev-1", "duplicate-across-batch"),
		makeEv("ev-4", "fourth"),
	}
	inserted2, _, err := journal.AppendBatch(sessionID, batch2)
	if err != nil {
		t.Fatalf("AppendBatch(batch2) failed: %v", err)
	}
	if inserted2 != 1 {
		t.Fatalf("expected 1 new event in batch2, got %d", inserted2)
	}

	page, err := journal.ReadPage(sessionID, DurableEventPageOptions{Limit: 20, FromStart: true})
	if err != nil {
		t.Fatalf("ReadPage failed: %v", err)
	}
	if len(page.Events) != 4 {
		t.Fatalf("expected 4 durable events, got %d", len(page.Events))
	}
	for i, ev := range page.Events {
		wantSeq := int64(i + 1)
		if ev.Sequence != wantSeq {
			t.Fatalf("event[%d] sequence=%d, want %d", i, ev.Sequence, wantSeq)
		}
		wantID := fmt.Sprintf("ev-%d", i+1)
		if ev.ID != wantID {
			t.Fatalf("event[%d] id=%q, want %q", i, ev.ID, wantID)
		}
	}
	// Verify oversized row was spilled to artifact cleanly rather than stored inline.
	spilledPayload := eventPayloadMap(&page.Events[2])
	if id, _ := spilledPayload["artifact_id"].(string); id == "" {
		t.Fatalf("expected oversized ev-3 to spill to artifact, got payload=%+v", spilledPayload)
	}
}

func TestImportDurableChatEventsStreamBatchesAndMarksMigrated(t *testing.T) {
	journal, err := OpenSQLiteEventJournal(filepath.Join(t.TempDir(), "events.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()

	store := NewEventStore(100)
	defer store.Stop()
	store.SetDurableJournal(journal)

	const sessionID = "stream-session"
	store.SetSessionOwner(sessionID, "owner")
	if err := store.SetSessionPersistenceClass(sessionID, SessionPersistenceInteractiveChat); err != nil {
		t.Fatal(err)
	}

	const total = 105
	stats, err := store.ImportDurableChatEventsStream(sessionID, 32, func(emit func(Event) error) error {
		for i := range total {
			if err := emit(Event{
				ID:        fmt.Sprintf("stream-%d", i),
				Type:      "user_message",
				Timestamp: time.Now(),
				SessionID: sessionID,
				Data:      agentevents.NewAgentEvent(NewGenericEventData("user_message", map[string]interface{}{"content": fmt.Sprintf("msg %d", i)})),
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("ImportDurableChatEventsStream failed: %v", err)
	}
	if stats.Events != total || stats.Batches != 4 || stats.Bytes <= 0 {
		t.Fatalf("unexpected stats: %+v (want events=%d batches=4 bytes>0)", stats, total)
	}
	migrated, err := journal.MigrationComplete(sessionID)
	if err != nil || !migrated {
		t.Fatalf("expected MigrationComplete=true, got %t err=%v", migrated, err)
	}
}
