package events

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	pkgevents "github.com/manishiitg/mcpagent/events"
)

func TestNativeObserverNoHydrateQueriesStayOutOfRAMAndUseIndexes(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "events.db")
	journal, err := OpenSQLiteEventJournal(dbPath)
	if err != nil {
		t.Fatalf("OpenSQLiteEventJournal: %v", err)
	}
	defer journal.Close()

	sid := "cold-native-session"
	now := time.Now()
	seed := []Event{
		{
			ID:        "u-1",
			Type:      "user_message",
			Timestamp: now,
			Data:      pkgevents.NewAgentEvent(pkgevents.NewUserMessageEvent(1, "  hello world  ", "user")),
		},
		{
			ID:        "tool-noise-1",
			Type:      "tool_call_end",
			Timestamp: now.Add(time.Second),
			Data:      pkgevents.NewAgentEvent(NewGenericEventData("tool_call_end", map[string]interface{}{"result": strings.Repeat("x", 4096)})),
		},
		{
			ID:        "u-2",
			Type:      "user_message",
			Timestamp: now.Add(2 * time.Second),
			Data:      pkgevents.NewAgentEvent(NewGenericEventData("user_message", map[string]interface{}{"data": map[string]interface{}{"content": "nested prompt"}})),
		},
		{
			ID:        "u-nonstring",
			Type:      "user_message",
			Timestamp: now.Add(3 * time.Second),
			Data:      pkgevents.NewAgentEvent(NewGenericEventData("user_message", map[string]interface{}{"content": 42})),
		},
		{
			ID:              "chunk-end-1",
			Type:            "streaming_chunk",
			TerminalOwnerID: "main:" + sid,
			Timestamp:       now.Add(4 * time.Second),
			Data: pkgevents.NewAgentEvent(NewGenericEventData("streaming_chunk", map[string]interface{}{
				"source":  "transcript",
				"content": "final answer",
				"metadata": map[string]interface{}{
					"assistant_block_id":    "blk-42",
					"assistant_block_phase": "end",
				},
			})),
		},
		{
			ID:        "clarify-async-1:settled",
			Type:      "coding_agent_question",
			Timestamp: now.Add(5 * time.Second),
			Data:      pkgevents.NewAgentEvent(NewGenericEventData("coding_agent_question", map[string]interface{}{"kind": "settled"})),
		},
	}
	for _, ev := range seed {
		if _, _, err := journal.Append(sid, ev); err != nil {
			t.Fatalf("Append %s: %v", ev.ID, err)
		}
	}

	es := NewEventStore(1000)
	defer es.Stop()
	es.SetDurableJournal(journal)

	// 1. UserMessagesNoHydrate returns exact user_message rows without hydrating the session.
	gotUsers, inMem, usedSQL := es.UserMessagesNoHydrate(sid)
	if inMem || !usedSQL {
		t.Fatalf("UserMessagesNoHydrate: inMem=%t usedSQL=%t, want false/true", inMem, usedSQL)
	}
	if len(gotUsers) != 2 || gotUsers[0].ID != "u-1" || gotUsers[0].Content != "  hello world  " || gotUsers[1].ID != "u-2" || gotUsers[1].Content != "nested prompt" {
		t.Fatalf("gotUsers = %+v, want [u-1, u-2]", gotUsers)
	}
	if _, hydrated := es.LastSequenceNoHydrate(sid); hydrated {
		t.Fatal("expected cold session to remain unhydrated after UserMessagesNoHydrate")
	}

	// 2. HasAnyEventIDNoHydrate finds settled question without hydrating.
	found, inMem := es.HasAnyEventIDNoHydrate(sid, "clarify-async-1:requested", "clarify-async-1:settled")
	if !found || inMem {
		t.Fatalf("HasAnyEventIDNoHydrate found=%t inMem=%t, want true/false", found, inMem)
	}
	foundMiss, inMem := es.HasAnyEventIDNoHydrate(sid, "clarify-other:requested")
	if foundMiss || inMem {
		t.Fatalf("HasAnyEventIDNoHydrate miss=%t inMem=%t, want false/false", foundMiss, inMem)
	}
	if _, hydrated := es.LastSequenceNoHydrate(sid); hydrated {
		t.Fatal("expected cold session to remain unhydrated after HasAnyEventIDNoHydrate")
	}

	// 3. HasNativeReplyBlockNoHydrate finds completed transcript block without hydrating.
	hasBlock, inMem := es.HasNativeReplyBlockNoHydrate(sid, "blk-42")
	if !hasBlock || inMem {
		t.Fatalf("HasNativeReplyBlockNoHydrate found=%t inMem=%t, want true/false", hasBlock, inMem)
	}
	hasMissing, _ := es.HasNativeReplyBlockNoHydrate(sid, "blk-999")
	if hasMissing {
		t.Fatal("expected false for unknown reply block")
	}
	if _, hydrated := es.LastSequenceNoHydrate(sid); hydrated {
		t.Fatal("expected cold session to remain unhydrated after HasNativeReplyBlockNoHydrate")
	}

	// 4. Verify SQLite query plans use partial/event_id indexes (no full table scan).
	checkPlan := func(name, query string, args ...any) {
		t.Helper()
		rows, err := journal.reader().Query("EXPLAIN QUERY PLAN "+query, args...)
		if err != nil {
			t.Fatalf("EXPLAIN %s: %v", name, err)
		}
		defer rows.Close()
		var plan []string
		for rows.Next() {
			var id, parent, notused int
			var detail string
			if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
				t.Fatalf("scan plan %s: %v", name, err)
			}
			plan = append(plan, detail)
		}
		joined := strings.Join(plan, " | ")
		if !strings.Contains(joined, "USING INDEX") && !strings.Contains(joined, "USING COVERING INDEX") {
			t.Fatalf("%s expected index usage, got plan: %s", name, joined)
		}
	}
	checkPlan("UserMessagesForSession",
		`SELECT event_id FROM structured_chat_events WHERE session_id = ? AND `+chatMessagePredicate+` AND json_extract(payload, '$.type') = 'user_message' ORDER BY sequence ASC`,
		sid)
	checkPlan("HasAnyEventIDForSession",
		`SELECT 1 FROM structured_chat_events WHERE session_id = ? AND event_id IN (?,?) LIMIT 1`,
		sid, "a", "b")
	checkPlan("HasNativeReplyBlockForSession",
		`SELECT 1 FROM structured_chat_events WHERE session_id = ? AND `+chatMessagePredicate+` AND json_extract(payload, '$.type') = 'streaming_chunk' LIMIT 1`,
		sid)

	// 5. Hot in-memory parity: after hydrating, all three helpers return identical results from RAM.
	_ = es.GetAllEventsRaw(sid)
	hotUsers, inMem, usedSQL := es.UserMessagesNoHydrate(sid)
	if !inMem || usedSQL || len(hotUsers) != 2 || hotUsers[0].Content != "  hello world  " || hotUsers[1].Content != "nested prompt" {
		t.Fatalf("hot UserMessagesNoHydrate: inMem=%t usedSQL=%t rows=%+v", inMem, usedSQL, hotUsers)
	}
	if ok, inMem := es.HasAnyEventIDNoHydrate(sid, "clarify-async-1:settled"); !ok || !inMem {
		t.Fatalf("hot HasAnyEventIDNoHydrate: ok=%t inMem=%t", ok, inMem)
	}
	if ok, inMem := es.HasNativeReplyBlockNoHydrate(sid, "blk-42"); !ok || !inMem {
		t.Fatalf("hot HasNativeReplyBlockNoHydrate: ok=%t inMem=%t", ok, inMem)
	}
}
