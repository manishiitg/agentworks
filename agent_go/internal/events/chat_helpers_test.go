package events

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	agentevents "github.com/manishiitg/mcpagent/events"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// #3245: the helper list reads every helper in the saved chat, not only the
// events the live window still holds, and nothing else.
func TestChatHelperEventsReadsWholeSavedChat(t *testing.T) {
	journal, err := OpenSQLiteEventJournal(filepath.Join(t.TempDir(), "helpers.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	store := NewEventStore(5)
	defer store.Stop()
	store.SetDurableJournal(journal)
	store.SetSessionOwner("chat", "owner")
	if err = store.SetSessionPersistenceClass("chat", SessionPersistenceInteractiveChat); err != nil {
		t.Fatal(err)
	}
	add := func(event Event) {
		t.Helper()
		event.Timestamp = time.Now()
		if err := store.AddEventChecked("chat", event); err != nil {
			t.Fatal(err)
		}
	}
	native := func(id, kind string) Event {
		record := llmtypes.NativeRecord{ID: id, Provider: "claude-code", Kind: kind, Timestamp: time.Now()}
		return Event{ID: id, Type: string(agentevents.CodingAgentNativeActivity), Data: agentevents.NewAgentEvent(agentevents.NewCodingAgentNativeActivity(record))}
	}
	tool := func(id, name string) Event {
		return Event{ID: id, Type: string(agentevents.ToolCallStart), Data: agentevents.NewAgentEvent(&agentevents.ToolCallStartEvent{ToolName: name, ToolCallID: id})}
	}
	add(native("helper-1", "helper"))
	add(tool("spawn-1", "spawnAgent"))
	add(native("reply-1", "reply"))
	add(tool("read-1", "read_file"))
	for i := 0; i < 20; i++ { // pushes the helpers out of the 5-event live window
		add(journalTestEvent(string(rune('a'+i)), "user_message"))
	}
	add(tool("job-1", "mcp__llm-provider__delegate_coding_agent"))
	add(tool("lookalike-1", "delegateXcodingXagent"))

	found, err := store.ChatHelperEvents(context.Background(), "chat")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, event := range found {
		ids = append(ids, event.ID)
	}
	if len(ids) != 3 || ids[0] != "helper-1" || ids[1] != "spawn-1" || ids[2] != "job-1" {
		t.Fatalf("helper events = %v, want [helper-1 spawn-1 job-1]", ids)
	}
	if other, err := store.ChatHelperEvents(context.Background(), "another-chat"); err != nil || len(other) != 0 {
		t.Fatalf("helpers leaked across chats: %d %v", len(other), err)
	}
}

func TestHelperAndCompactQueriesUsePartialIndexes(t *testing.T) {
	journal, err := OpenSQLiteEventJournal(filepath.Join(t.TempDir(), "indexes.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()

	checkPlan := func(name, wantIndex, query string, args ...any) {
		t.Helper()
		rows, err := journal.reader().Query("EXPLAIN QUERY PLAN "+query, args...)
		if err != nil {
			t.Fatalf("%s explain failed: %v", name, err)
		}
		defer rows.Close()
		var plan strings.Builder
		for rows.Next() {
			var id, parent, notused int
			var detail string
			if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
				t.Fatalf("%s scan: %v", name, err)
			}
			plan.WriteString(detail)
			plan.WriteByte('\n')
		}
		if !strings.Contains(plan.String(), wantIndex) {
			t.Fatalf("%s did not use %s:\n%s", name, wantIndex, plan.String())
		}
	}

	checkPlan("helper cold scan", "structured_chat_helper_events",
		`SELECT payload FROM structured_chat_events WHERE session_id=? AND sequence<=? AND `+chatHelperIndexPredicate+` AND `+chatHelperExactPredicate+` ORDER BY sequence DESC LIMIT ?`,
		"chat", 100, 50)
	checkPlan("helper incremental scan", "structured_chat_helper_events",
		`SELECT payload FROM structured_chat_events WHERE session_id=? AND sequence>? AND sequence<=? AND `+chatHelperIndexPredicate+` AND `+chatHelperExactPredicate+` ORDER BY sequence ASC`,
		"chat", 10, 100)
	checkPlan("compactOlder", "structured_chat_compact_kept",
		`SELECT payload FROM structured_chat_events WHERE session_id = ? AND sequence < ? AND `+compactKeptIndexPredicate+` ORDER BY sequence DESC`,
		"chat", 100)
	checkPlan("compactHasOlder", "structured_chat_compact_kept",
		`SELECT 1 FROM structured_chat_events WHERE session_id = ? AND sequence < ? AND `+compactKeptIndexPredicate+` ORDER BY sequence DESC LIMIT 1`,
		"chat", 100)
}

func TestEventStoreRetentionInPlaceAndNoHydrateLatestIndex(t *testing.T) {
	journal, err := OpenSQLiteEventJournal(filepath.Join(t.TempDir(), "retention.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()

	store := NewEventStore(5)
	defer store.Stop()
	store.SetDurableJournal(journal)
	store.SetSessionOwner("chat-ret", "owner")
	if err := store.SetSessionPersistenceClass("chat-ret", SessionPersistenceInteractiveChat); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 8; i++ {
		kind := "tool_call_start"
		if i == 0 || i == 7 {
			kind = "user_message"
		}
		if err := store.AddEventChecked("chat-ret", Event{
			ID:        string(rune('a' + i)),
			Type:      kind,
			Timestamp: time.Now(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	store.mu.RLock()
	kept := append([]Event(nil), store.events["chat-ret"]...)
	bytesHeld := store.sessionBytes["chat-ret"]
	store.mu.RUnlock()
	if len(kept) != 5 {
		t.Fatalf("len(kept) = %d, want 5", len(kept))
	}
	if kept[0].ID != "a" || kept[len(kept)-1].ID != "h" {
		t.Fatalf("structural event preservation failed: first=%s last=%s", kept[0].ID, kept[len(kept)-1].ID)
	}
	if bytesHeld <= 0 {
		t.Fatalf("sessionBytes = %d, want > 0", bytesHeld)
	}

	// Fresh store sharing the same journal: GetLatestEventIndex must NOT hydrate.
	coldStore := NewEventStore(5)
	defer coldStore.Stop()
	coldStore.SetDurableJournal(journal)
	idx, exists := coldStore.GetLatestEventIndex("chat-ret")
	if !exists || idx != 7 {
		t.Fatalf("GetLatestEventIndex(cold) = %d, %v; want 7, true", idx, exists)
	}
	coldStore.mu.RLock()
	hydrated := coldStore.hydratedSessions["chat-ret"]
	_, hasMem := coldStore.events["chat-ret"]
	coldStore.mu.RUnlock()
	if hydrated || hasMem {
		t.Fatalf("GetLatestEventIndex hydrated cold durable session: hydrated=%v hasMem=%v", hydrated, hasMem)
	}
}
