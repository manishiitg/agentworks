package events

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	agentevents "github.com/manishiitg/mcpagent/events"
)

// #5302: review thread rows are kept in chat history, read back oldest first
// with their sequences after the journal reopens, and never cross chats.
func TestReviewThreadsRowsSurviveReopenAndStayInTheirChat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "threads.sqlite")
	journal, err := OpenSQLiteEventJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	store := NewEventStore(10)
	defer store.Stop()
	store.SetDurableJournal(journal)
	for _, chat := range []string{"chat", "other"} {
		store.SetSessionOwner(chat, "owner")
		if err = store.SetSessionPersistenceClass(chat, SessionPersistenceInteractiveChat); err != nil {
			t.Fatal(err)
		}
	}
	add := func(chat, id, thread, state string) {
		t.Helper()
		data := NewGenericEventData(ReviewThreadEventType, map[string]interface{}{"thread": map[string]any{"id": thread, "state": state}})
		if err := store.AddEventChecked(chat, Event{ID: id, Type: ReviewThreadEventType, ExecutionID: "main:" + chat, ExecutionKind: "main_agent", Timestamp: time.Now(), Data: agentevents.NewAgentEvent(data)}); err != nil {
			t.Fatal(err)
		}
	}
	add("chat", "r1", "t1", "draft")
	for i := 0; i < 15; i++ {
		if err = store.AddEventChecked("chat", journalTestEvent(string(rune('a'+i)), "user_message")); err != nil {
			t.Fatal(err)
		}
	}
	add("other", "o1", "t9", "draft")
	add("chat", "r2", "t1", "sent")
	if err = journal.Close(); err != nil {
		t.Fatal(err)
	}
	journal, err = OpenSQLiteEventJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	store.SetDurableJournal(journal)
	rows, ok, err := store.ReviewThreadRows(context.Background(), "chat")
	if err != nil || !ok || len(rows) != 2 {
		t.Fatalf("rows = %d ok=%t err=%v", len(rows), ok, err)
	}
	if rows[0].Event.ID != "r1" || rows[1].Event.ID != "r2" || rows[0].Sequence >= rows[1].Sequence {
		t.Fatalf("rows out of order: %s@%d %s@%d", rows[0].Event.ID, rows[0].Sequence, rows[1].Event.ID, rows[1].Sequence)
	}
	raw, _ := json.Marshal(rows[1].Event.Data.Data)
	var payload struct {
		Thread struct {
			ID    string `json:"id"`
			State string `json:"state"`
		} `json:"thread"`
	}
	if json.Unmarshal(raw, &payload) != nil || payload.Thread.ID != "t1" || payload.Thread.State != "sent" {
		t.Fatalf("thread payload lost: %s", raw)
	}
	if rows, _, _ := store.ReviewThreadRows(context.Background(), "other"); len(rows) != 1 || rows[0].Event.ID != "o1" {
		t.Fatalf("other chat rows = %+v", rows)
	}
	// A run that is not a saved chat has no thread store.
	if _, ok, _ := store.ReviewThreadRows(context.Background(), "workflow-run"); ok {
		t.Fatal("unsaved session reported a thread store")
	}
}
