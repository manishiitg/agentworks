package server

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/workspace/chatlog"
	pkgevents "github.com/manishiitg/mcpagent/events"
)

func TestReadCrewTeamLocalCacheClonesAndInvalidates(t *testing.T) {
	dir := t.TempDir()
	orig := crewTeamLocal{
		FolderID:   "folder-1",
		Connection: "conn-1",
		Project:    "proj-1",
		Status:     "synced",
		Files: map[string]crewTeamLocalFile{
			"a.txt": {Version: chunkedFile{Hash: "h1", Size: 10}},
		},
		SyncAnyway: []string{"keep.env"},
	}
	if err := saveCrewTeamLocal(dir, orig); err != nil {
		t.Fatalf("saveCrewTeamLocal: %v", err)
	}

	first, err := readCrewTeamLocal(dir)
	if err != nil {
		t.Fatalf("first readCrewTeamLocal: %v", err)
	}
	// Mutating the returned copy must not poison the cached value.
	first.Files["mutated.txt"] = crewTeamLocalFile{}
	first.SyncAnyway[0] = "poisoned"

	second, err := readCrewTeamLocal(dir)
	if err != nil {
		t.Fatalf("second readCrewTeamLocal: %v", err)
	}
	if _, poisoned := second.Files["mutated.txt"]; poisoned {
		t.Fatalf("cached map was mutated by caller")
	}
	if len(second.SyncAnyway) != 1 || second.SyncAnyway[0] != "keep.env" {
		t.Fatalf("cached slice was mutated by caller: %v", second.SyncAnyway)
	}

	// Updating via saveCrewTeamLocal invalidates the cache immediately.
	orig.Status = "updated"
	if err := saveCrewTeamLocal(dir, orig); err != nil {
		t.Fatalf("second saveCrewTeamLocal: %v", err)
	}
	third, err := readCrewTeamLocal(dir)
	if err != nil {
		t.Fatalf("third readCrewTeamLocal: %v", err)
	}
	if third.Status != "updated" {
		t.Fatalf("expected updated status after save, got %q", third.Status)
	}

	// Removing the file invalidates the cache and returns an error.
	if err := os.Remove(dir + "/binding.json"); err != nil {
		t.Fatalf("remove binding.json: %v", err)
	}
	if _, err := readCrewTeamLocal(dir); err == nil {
		t.Fatalf("expected error after binding.json removal")
	}
}

func TestDeriveSessionUserInputStateCachesAndInvalidatesOnNewEvent(t *testing.T) {
	es := events.NewEventStore(100)
	defer es.Stop()
	api := &StreamingAPI{eventStore: es}
	sid := "user-input-cache-test"
	now := time.Now()

	es.AddEvent(sid, events.Event{
		Type:      "request_human_feedback",
		Timestamp: now,
		Data: &pkgevents.AgentEvent{
			Data: &pkgevents.GenericEventData{
				Data: map[string]interface{}{"question": "Approve deploy?"},
			},
		},
	})

	waiting, kind, _, msg := api.deriveSessionUserInputState(sid)
	if !waiting || kind != "request_human_feedback" {
		t.Fatalf("unexpected initial state: waiting=%v kind=%q msg=%q", waiting, kind, msg)
	}

	// Second call hits the sequence cache.
	waiting2, kind2, _, msg2 := api.deriveSessionUserInputState(sid)
	if !waiting2 || kind2 != kind || msg2 != msg {
		t.Fatalf("unexpected cached state: waiting=%v kind=%q msg=%q", waiting2, kind2, msg2)
	}

	// Adding conversation_end advances sequence and clears waiting immediately.
	es.AddEvent(sid, events.Event{
		Type:      "conversation_end",
		Timestamp: now.Add(time.Second),
	})
	waiting3, _, _, _ := api.deriveSessionUserInputState(sid)
	if waiting3 {
		t.Fatalf("expected waiting=false after conversation_end")
	}
}

func TestReadUserChatHistoryDirectReportsSearchedLocal(t *testing.T) {
	docsRoot := t.TempDir()
	t.Setenv("WORKSPACE_DOCS_PATH", docsRoot)
	histDir := docsRoot + "/_users/default/chat_history/2026-11-29"
	if err := os.MkdirAll(histDir, 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	// Missing session still reports searchedLocal=true so callers skip HTTP workspace listing.
	_, found, searchedLocal, err := readUserChatHistoryConversationDirect("default", "missing-sess")
	if err != nil || found || !searchedLocal {
		t.Fatalf("missing session: found=%v searchedLocal=%v err=%v, want false/true/nil", found, searchedLocal, err)
	}

	// Existing session is found on local disk.
	if err := os.WriteFile(histDir+"/"+chatHistoryConversationFileName("found-sess"), []byte(`{"updated_at":"2026-11-29T12:00:00Z"}`), 0600); err != nil {
		t.Fatalf("write: %v", err)
	}
	data, found, searchedLocal, err := readUserChatHistoryConversationDirect("default", "found-sess")
	if err != nil || !found || !searchedLocal || len(data) == 0 {
		t.Fatalf("existing session: found=%v searchedLocal=%v len=%d err=%v", found, searchedLocal, len(data), err)
	}
}

func TestCodeChatTranscriptUsesHeaderWithoutHistoryLog(t *testing.T) {
	docsRoot := t.TempDir()
	t.Setenv("WORKSPACE_DOCS_PATH", docsRoot)
	convPath := filepath.Join(docsRoot, "_users", "default", "chat_history", "2026-11-29", chatHistoryConversationFileName("header-only-sess"))
	raw := []byte(`{
		"session_id": "header-only-sess",
		"updated_at": "2026-11-29T12:00:00Z",
		"conversation_history": [{"Role":"human","Parts":[{"Text":"big history"}]}],
		"ui_events": [
			{"sequence": 1, "type": "user_message", "timestamp": "2026-11-29T12:00:00Z", "data": {"data": {"content": "hello"}}},
			{"sequence": 2, "type": "unified_completion", "timestamp": "2026-11-29T12:00:01Z", "data": {"data": {"final_result": "world"}}}
		]
	}`)
	if err := chatlog.Save(convPath, raw); err != nil {
		t.Fatalf("chatlog.Save: %v", err)
	}
	// Remove .history.jsonl: codeChatTranscript must still succeed by reading only the header.
	if err := os.Remove(chatlog.HistoryLogPath(convPath)); err != nil {
		t.Fatalf("remove history log: %v", err)
	}
	items, last, err := codeChatTranscript(context.Background(), "default", "header-only-sess", "", 0, 0)
	if err != nil {
		t.Fatalf("codeChatTranscript: %v", err)
	}
	if last != 2 || len(items) != 2 || items[0].Text != "hello" || items[1].Text != "world" {
		t.Fatalf("unexpected transcript: last=%d items=%+v", last, items)
	}
}
