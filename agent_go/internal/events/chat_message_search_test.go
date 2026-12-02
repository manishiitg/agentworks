package events

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// PLAT-856: the actual durable SQLite index must page past tool traces and
// streaming deltas without publishing hidden prompt, tool or wrapper text.
func TestChatMessageSearchIndexesOnlyReadableMessages(t *testing.T) {
	j, err := OpenSQLiteEventJournal(filepath.Join(t.TempDir(), "events.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	fixture := []string{
		`{"type":"user_message","data":{"data":{"content":"visible question"}}}`,
		`{"type":"user_message","data":{"data":{"content":"private transport envelope","metadata":{"source":"agent_message","display_content":"visible agent question"}}}}`,
		`{"type":"system_prompt","data":{"data":{"content":"hidden system prompt"}}}`,
		`{"type":"tool_call_end","data":{"data":{"content":"hidden tool result"}}}`,
		`{"type":"streaming_chunk","data":{"data":{"content":"unfinished block","source":"transcript","is_delta":false,"metadata":{"assistant_block_id":"block","assistant_block_phase":"delta"}}}}`,
		`{"type":"streaming_chunk","data":{"data":{"content":"visible native answer","source":"transcript","is_delta":false,"metadata":{"assistant_block_id":"block","assistant_block_phase":"end"}}}}`,
		`{"type":"unified_completion","reply_blocks_complete":true,"data":{"data":{"final_result":"duplicate native answer"}}}`,
	}
	for i, raw := range fixture {
		var event Event
		if err = json.Unmarshal([]byte(raw), &event); err != nil {
			t.Fatal(err)
		}
		event.ID = fmt.Sprint("event-", i)
		event.Timestamp = time.Now()
		if _, _, err = j.Append("chat", event); err != nil {
			t.Fatal(err)
		}
	}
	page, err := j.ScanChatMessages(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var text []string
	for _, m := range page.Messages {
		text = append(text, m.Text)
	}
	got := strings.Join(text, "\n")
	if len(page.Messages) != 3 || strings.Contains(got, "hidden") || strings.Contains(got, "envelope") || strings.Contains(got, "unfinished") || strings.Contains(got, "duplicate") {
		t.Fatalf("wrong message projection: %s", got)
	}
	for i := 0; i < 130; i++ {
		if _, _, err = j.Append("chat", journalTestEvent(fmt.Sprint("page-", i), "more")); err != nil {
			t.Fatal(err)
		}
	}
	page, err = j.ScanChatMessages(context.Background(), nil)
	if err != nil || len(page.Messages) != 128 || page.Next == nil {
		t.Fatalf("bounded page: %+v %v", page, err)
	}
	next, err := j.ScanChatMessages(context.Background(), page.Next)
	if err != nil || len(next.Messages) != 5 || next.Next != nil {
		t.Fatalf("continuation: count=%d next=%v err=%v", len(next.Messages), next.Next, err)
	}
	selected := page.Messages[0]
	window, err := j.ChatMessageWindow(context.Background(), selected.SessionID, selected.Sequence)
	if err != nil || len(window) == 0 || window[len(window)-1].ID != selected.ID {
		t.Fatalf("message boundary lost: %+v %v", window, err)
	}
	// A /btw copy that starts a new native session gets the question behind the whole chat's recap, cut for size:
	// the question is read from the typed text beside it (the panel never saw it was asked otherwise).
	for i, raw := range []string{
		`{"type":"user_message","data":{"data":{"content":"[AGENTWORKS CONVERSATION CONTINUITY] long recap…","metadata":{"display_content":"side question?"}}}}`,
		`{"type":"unified_completion","data":{"data":{"final_result":"side answer"}}}`,
	} {
		var event Event
		if err = json.Unmarshal([]byte(raw), &event); err != nil {
			t.Fatal(err)
		}
		event.ID, event.Timestamp = fmt.Sprint("btw-", i), time.Now()
		if _, _, err = j.Append("chat", event); err != nil {
			t.Fatal(err)
		}
	}
	after, err := j.ChatMessagesAfter(context.Background(), "chat", selected.Sequence, 2)
	if err != nil || len(after) != 2 || after[0].Role != "user" || after[0].Text != "side question?" || after[1].Text != "side answer" {
		t.Fatalf("messages after the fork marker: %+v %v", after, err)
	}
	if err = j.DeleteSession("chat"); err != nil {
		t.Fatal(err)
	}
	page, err = j.ScanChatMessages(context.Background(), nil)
	if err != nil || len(page.Messages) != 0 {
		t.Fatal("deleted chat survived search", err)
	}
}

// Run on the build host only. Measure both the one-time index install on a
// synthetic 500 MB store and a bounded lookup; no person's database is opened.
func TestChatMessageSearchSkipsToolStore500MB(t *testing.T) {
	j, err := OpenSQLiteEventJournal(filepath.Join(t.TempDir(), "events.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	for _, name := range []string{"structured_chat_message_scan", "structured_chat_message_window"} {
		if _, err = j.db.Exec("DROP INDEX " + name); err != nil {
			t.Fatal(err)
		}
	}
	tx, err := j.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	tool := `{"type":"tool_call_end","data":{"data":{"result":"` + strings.Repeat("x", 500000) + `"}}}`
	for i := 0; i < 1000; i++ {
		if _, err = tx.Exec(`INSERT INTO structured_chat_events(session_id,sequence,event_id,payload,created_at) VALUES('chat',?,?,?,?)`, i+1, fmt.Sprint("tool-", i), tool, fmt.Sprintf("%08d", i)); err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := json.Marshal(Event{ID: "needle", SessionID: "chat", Sequence: 1001, Type: "user_message", Timestamp: time.Now(), Data: journalTestEvent("needle", "find this message").Data})
	if _, err = tx.Exec(`INSERT INTO structured_chat_events(session_id,sequence,event_id,payload,created_at) VALUES('chat',1001,'needle',?,'99999999')`, raw); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	if err = installChatMessageIndexes(j); err != nil {
		t.Fatal(err)
	}
	installMS := time.Since(started).Milliseconds()
	started = time.Now()
	page, err := j.ScanChatMessages(context.Background(), nil)
	elapsed := time.Since(started)
	if err != nil || len(page.Messages) != 1 || page.Scanned != 1 || page.Bytes > 65536 {
		t.Fatalf("scan read tool store: %+v %v", page, err)
	}
	rows, err := j.db.Query(`EXPLAIN QUERY PLAN SELECT rowid,payload FROM structured_chat_events WHERE json_valid(payload)=1 AND ` + chatMessagePredicate + ` ORDER BY rowid DESC LIMIT 129`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	plan := ""
	for rows.Next() {
		var a, b, c int
		var detail string
		if err = rows.Scan(&a, &b, &c, &detail); err != nil {
			t.Fatal(err)
		}
		plan += detail
	}
	if !strings.Contains(plan, "structured_chat_message_scan") || strings.Contains(plan, "TEMP B-TREE") {
		t.Fatalf("message scan missed index: %s", plan)
	}
	t.Logf("VERIFY-METRIC: chat_message_search fixture_bytes=%d index_ms=%d scan_us=%d scanned=%d payload_bytes=%d plan=%s", len(tool)*1000, installMS, elapsed.Microseconds(), page.Scanned, page.Bytes, plan)

	// Isolate the feature's index-maintenance cost on the same populated
	// store: two identical 10,000-row transactions, 10% 4 KB messages and 90%
	// 4 KB tools. This measures SQLite insert overhead, not user-visible save
	// latency (which also includes serialization and per-message fsync).
	if err = rows.Close(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"structured_chat_message_scan", "structured_chat_message_window"} {
		if _, err = j.db.Exec("DROP INDEX " + name); err != nil {
			t.Fatal(err)
		}
	}
	toolRaw, _ := json.Marshal(map[string]any{"type": "tool_call_end", "data": map[string]any{"data": map[string]any{"result": strings.Repeat("x", 4000)}}})
	userRaw, _ := json.Marshal(map[string]any{"type": "user_message", "data": map[string]any{"data": map[string]any{"content": strings.Repeat("x", 4000)}}})
	insert := func(prefix string) time.Duration {
		started := time.Now()
		tx, err := j.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		stmt, err := tx.Prepare(`INSERT INTO structured_chat_events(session_id,sequence,event_id,payload,created_at) VALUES(?,?,?,?,?)`)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 10000; i++ {
			payload := toolRaw
			if i%10 == 0 {
				payload = userRaw
			}
			if _, err = stmt.Exec(prefix, i+1, fmt.Sprintf("%s-%d", prefix, i), payload, "fixture-insert"); err != nil {
				t.Fatal(err)
			}
		}
		if err = stmt.Close(); err != nil {
			t.Fatal(err)
		}
		if err = tx.Commit(); err != nil {
			t.Fatal(err)
		}
		return time.Since(started)
	}
	baseline := insert("baseline")
	if err = installChatMessageIndexes(j); err != nil {
		t.Fatal(err)
	}
	indexed := insert("indexed")
	t.Logf("VERIFY-METRIC: chat_message_insert rows=10000 transaction=single message_percent=10 text_bytes=4000 baseline_ms=%d indexed_ms=%d added_us_per_insert=%.2f", baseline.Milliseconds(), indexed.Milliseconds(), float64((indexed-baseline).Microseconds())/10000)
}
