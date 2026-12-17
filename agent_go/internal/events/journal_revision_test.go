package events

import (
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func revisionTestJournal(t *testing.T) (*SQLiteEventJournal, *EventStore) {
	t.Helper()
	journal, err := OpenSQLiteEventJournal(filepath.Join(t.TempDir(), "events.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	store := NewEventStore(1000)
	store.SetDurableJournal(journal)
	t.Cleanup(func() { store.Stop(); _ = journal.Close() })
	return journal, store
}

// Every write that changes a chat's saved rows must raise its revision, or a status answer would stay wrong forever.
func TestJournalRevisionRisesWithEveryWrite(t *testing.T) {
	journal, _ := revisionTestJournal(t)
	const sid = "revision-chat"
	if got := journal.SessionRevision(sid); got != 0 {
		t.Fatalf("revision before any write = %d, want 0", got)
	}
	seen := map[uint64]string{0: "before any write"}
	changed := func(step string) {
		t.Helper()
		got := journal.SessionRevision(sid)
		if earlier, repeated := seen[got]; repeated {
			t.Fatalf("revision after %s = %d, same as %s", step, got, earlier)
		}
		seen[got] = step
	}
	same := func(step string, want uint64) {
		t.Helper()
		if got := journal.SessionRevision(sid); got != want {
			t.Fatalf("revision after %s = %d, want unchanged %d", step, got, want)
		}
	}
	old := time.Now()
	add := func(id string) {
		t.Helper()
		if _, _, err := journal.Append(sid, Event{ID: id, Type: "tool_call_end", Timestamp: old}); err != nil {
			t.Fatal(err)
		}
	}
	add("a")
	changed("append")
	before := journal.SessionRevision(sid)
	add("a")
	same("a duplicate append", before)
	if _, _, err := journal.AppendBatch(sid, []Event{{ID: "b", Type: "x", Timestamp: old}, {ID: "c", Type: "x", Timestamp: old}}); err != nil {
		t.Fatal(err)
	}
	changed("import")
	before = journal.SessionRevision(sid)
	if _, _, err := journal.Append("another-chat", Event{ID: "z", Type: "x", Timestamp: old}); err != nil {
		t.Fatal(err)
	}
	same("a write to another chat", before)
	if _, err := journal.DeleteFromSequence(sid, 3); err != nil {
		t.Fatal(err)
	}
	changed("rewind")
	if _, err := journal.DeleteEvents(sid, []string{"b"}); err != nil {
		t.Fatal(err)
	}
	changed("deleting events")
	if err := journal.DeleteSession(sid); err != nil {
		t.Fatal(err)
	}
	changed("deleting the chat")
	add("a")
	changed("writing again after a delete")
}

func TestVisitTailStopsReadingAtTheAnswer(t *testing.T) {
	journal, store := revisionTestJournal(t)
	const sid = "early-stop-chat"
	batch := make([]Event, 0, 300)
	for i := range 299 {
		batch = append(batch, Event{ID: fmt.Sprintf("e%d", i), Type: "tool_call_end", Timestamp: time.Now()})
	}
	batch = append(batch, Event{ID: "end", Type: "conversation_end", Timestamp: time.Now()})
	if _, _, err := journal.AppendBatch(sid, batch); err != nil {
		t.Fatal(err)
	}
	newest, decoded, err := journal.VisitTail(sid, 300, func(Event) bool { return false })
	if err != nil || newest != 300 || decoded != 1 {
		t.Fatalf("VisitTail = newest %d decoded %d err %v, want 300, 1, nil", newest, decoded, err)
	}
	var order []string
	inMemory, seq, err := store.VisitLastEventsNoHydrateChecked(sid, 2, func(e Event) bool {
		order = append(order, e.ID)
		return true
	})
	if err != nil || inMemory || seq != 300 || fmt.Sprint(order) != "[end e298]" {
		t.Fatalf("visit = inMemory %v seq %d order %v err %v", inMemory, seq, order, err)
	}
	if _, hydrated := store.LastSequenceNoHydrate(sid); hydrated {
		t.Fatal("visiting the tail loaded the chat into memory")
	}
}

type failingTailJournal struct{ *SQLiteEventJournal }

func (failingTailJournal) VisitTail(string, int, func(Event) bool) (int64, int, error) {
	return 0, 0, errors.New("disk read failed")
}

func TestVisitLastEventsCheckedReportsAFailedRead(t *testing.T) {
	journal, store := revisionTestJournal(t)
	if _, _, err := journal.Append("bad-read", Event{ID: "a", Type: "x", Timestamp: time.Now()}); err != nil {
		t.Fatal(err)
	}
	store.SetDurableJournal(failingTailJournal{journal})
	if _, _, err := store.VisitLastEventsNoHydrateChecked("bad-read", 10, func(Event) bool { return true }); err == nil {
		t.Fatal("a failed read was reported as an empty chat")
	}
}
