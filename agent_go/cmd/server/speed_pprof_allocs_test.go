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

func TestDeriveSessionUserInputStateCachesEvictedColdSession(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "events.db")
	journal, err := events.OpenSQLiteEventJournal(dbPath)
	if err != nil {
		t.Fatalf("OpenSQLiteEventJournal: %v", err)
	}
	defer journal.Close()

	now := time.Now()
	es := events.NewEventStore(100)
	defer es.Stop()
	es.SetDurableJournal(journal)
	api := &StreamingAPI{eventStore: es}

	// Verify both cold-session paths:
	// 1) cold after restart (adoptJournaledSession seeds nextSequence from SQLite)
	// 2) pre-classified cold session (SetSessionPersistenceClass skips adopt, leaving nextSequence=0)
	for _, tc := range []struct {
		name        string
		sid         string
		preClassify bool
		wantSeq     int64
	}{
		{name: "cold_restart", sid: "cold-restart-user-input-cache", preClassify: false, wantSeq: 1},
		{name: "cold_preclassified", sid: "cold-preclassified-user-input-cache", preClassify: true, wantSeq: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.preClassify {
				if err := es.SetSessionPersistenceClass(tc.sid, events.SessionPersistenceInteractiveChat); err != nil {
					t.Fatalf("SetSessionPersistenceClass: %v", err)
				}
			}
			if _, _, err := journal.Append(tc.sid, events.Event{
				ID:        "ev-1",
				Type:      "request_human_feedback",
				Timestamp: now,
				Data: &pkgevents.AgentEvent{
					Data: &pkgevents.GenericEventData{
						Data: map[string]interface{}{"question": "Continue migration?"},
					},
				},
			}); err != nil {
				t.Fatalf("journal.Append: %v", err)
			}

			if seq, inMem := es.LastSequenceNoHydrate(tc.sid); seq != 0 || inMem {
				t.Fatalf("expected cold session (0, false), got (%d, %v)", seq, inMem)
			}

			waiting, kind, _, msg := api.deriveSessionUserInputState(tc.sid)
			if !waiting || kind != "request_human_feedback" {
				t.Fatalf("unexpected cold state: waiting=%v kind=%q msg=%q", waiting, kind, msg)
			}

			cacheKey := sessionUserInputCacheKey{store: es, sessionID: tc.sid}
			sessionUserInputStateCache.mu.RLock()
			firstEntry, ok := sessionUserInputStateCache.entries[cacheKey]
			sessionUserInputStateCache.mu.RUnlock()
			if !ok || firstEntry.inMemory || firstEntry.seq != tc.wantSeq {
				t.Fatalf("expected cold cache entry keyed on seq=%d, got ok=%v entry=%+v", tc.wantSeq, ok, firstEntry)
			}

			// Second call must hit the cold TTL cache instead of re-reading SQLite.
			time.Sleep(5 * time.Millisecond)
			waiting2, kind2, _, msg2 := api.deriveSessionUserInputState(tc.sid)
			if !waiting2 || kind2 != kind || msg2 != msg {
				t.Fatalf("unexpected second cold state: waiting=%v kind=%q msg=%q", waiting2, kind2, msg2)
			}
			sessionUserInputStateCache.mu.RLock()
			secondEntry := sessionUserInputStateCache.entries[cacheKey]
			sessionUserInputStateCache.mu.RUnlock()
			if !secondEntry.checkedAt.Equal(firstEntry.checkedAt) {
				t.Fatalf("expected cold cache hit (same checkedAt), but entry was recomputed: %v -> %v", firstEntry.checkedAt, secondEntry.checkedAt)
			}

			// Adding a new in-memory event must invalidate the cold entry immediately.
			es.AddEvent(tc.sid, events.Event{
				ID:        "ev-2",
				Type:      "conversation_end",
				Timestamp: now.Add(time.Second),
			})
			waiting3, _, _, _ := api.deriveSessionUserInputState(tc.sid)
			if waiting3 {
				t.Fatalf("expected waiting=false immediately after in-memory conversation_end")
			}
		})
	}
}

func TestCollectActiveSessionsDeduplicatesCrewExecutableLookups(t *testing.T) {
	origLookup := findCrewExecutableForSummary
	calls := map[string]int{}
	findCrewExecutableForSummary = func(rawRoot string) (*crewExecutableBinding, error) {
		calls[rawRoot]++
		if rawRoot == "Workflow/shared-script" {
			return &crewExecutableBinding{Kind: "script", CrewID: "crew-123"}, nil
		}
		return nil, nil
	}
	defer func() { findCrewExecutableForSummary = origLookup }()

	now := time.Now()
	api := &StreamingAPI{
		activeSessions: map[string]*ActiveSessionInfo{
			"sess-1": {SessionID: "sess-1", UserID: "user-1", Status: "completed", WorkspacePath: "Workflow/shared-script", LastActivity: now},
			"sess-2": {SessionID: "sess-2", UserID: "user-1", Status: "completed", WorkspacePath: "Workflow/shared-script", LastActivity: now},
			"sess-3": {SessionID: "sess-3", UserID: "user-1", Status: "completed", WorkspacePath: "Crew/other-ws", LastActivity: now},
			"sess-4": {SessionID: "sess-4", UserID: "user-1", Status: "completed", WorkspacePath: "Crew/other-ws", LastActivity: now},
		},
	}

	ctx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "user-1"})
	got := api.collectActiveSessions(ctx)
	if len(got) != 4 {
		t.Fatalf("expected 4 active sessions, got %d", len(got))
	}
	if calls["Workflow/shared-script"] != 1 || calls["Crew/other-ws"] != 1 {
		t.Fatalf("expected 1 executable lookup per distinct workspace, got %+v", calls)
	}
	scriptMatches := 0
	for _, item := range got {
		if item.WorkspacePath == "Workflow/shared-script" && item.CrewProjectID == "crew-123" {
			scriptMatches++
		}
	}
	if scriptMatches != 2 {
		t.Fatalf("expected CrewProjectID=crew-123 on both sessions in Workflow/shared-script, got %d", scriptMatches)
	}
}
