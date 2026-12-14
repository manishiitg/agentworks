package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/workspace/chatlog"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/manishiitg/coding-agent-loop/workspace/dashboards"
	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

func TestCrewOfflineAppJournalStatGateAndIncrementalAppend(t *testing.T) {
	private := t.TempDir()
	roots := crewroot.Roots{Private: private, Virtual: "Crew/example"}
	record := ProductConversationRecord{
		ConversationID:  "conversation-speed-offline",
		ProfileID:       crewProfileID,
		SessionID:       "speed-offline-session",
		WorkspacePath:   roots.Virtual,
		ConversationKey: "example:chat:speed",
	}
	msg := func(role llmtypes.ChatMessageType, text string) llmtypes.MessageContent {
		return llmtypes.MessageContent{Role: role, Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: text}}}
	}
	dir, _, err := crewOfflineAppJournalDir(roots, record)
	if err != nil {
		t.Fatalf("crewOfflineAppJournalDir: %v", err)
	}

	var uploaded bytes.Buffer
	syncTyped := func(history []llmtypes.MessageContent, stamp string) {
		t.Helper()
		seen, hasState, tailBytes, err := crewOfflineTailReadState(dir)
		if err != nil {
			t.Fatalf("crewOfflineTailReadState: %v", err)
		}
		plan, err := planCrewOfflineUncovered(record.ConversationKey, seen, hasState, nil, history, stamp)
		if err != nil {
			t.Fatalf("planCrewOfflineUncovered: %v", err)
		}
		if len(plan.Uncovered) == 0 {
			return
		}
		var batch bytes.Buffer
		for _, line := range plan.Uncovered {
			batch.Write(crewOfflineAppStamp(line, time.Now().UTC()))
		}
		uploaded.Write(batch.Bytes())
		newOffset := seen.TailOffset + int64(batch.Len())
		newTail := crewOfflineTailBytes(tailBytes, batch.Bytes())
		next := plan.BuildNextSource(len(plan.Uncovered), newOffset, crewOfflineTailHash(newTail))
		if err := crewOfflineCommitTailLocal(dir, newTail, next, nil); err != nil {
			t.Fatalf("crewOfflineCommitTailLocal: %v", err)
		}
	}

	history := []llmtypes.MessageContent{
		msg(llmtypes.ChatMessageTypeSystem, "SECRET SYSTEM"),
		msg(llmtypes.ChatMessageTypeHuman, "hello-1"),
		msg(llmtypes.ChatMessageTypeAI, "reply-1"),
	}
	syncTyped(history, "stamp-v1")

	// Same source stamp hits the stat gate without reading or re-encoding history.
	if _, _, unchanged, err := crewOfflineTailIfUnchanged(dir, "stamp-v1"); err != nil || !unchanged {
		t.Fatalf("crewOfflineTailIfUnchanged(same) = (unchanged=%v, err=%v), want (true, nil)", unchanged, err)
	}
	// Changed source stamp misses the stat gate.
	if _, _, unchanged, err := crewOfflineTailIfUnchanged(dir, "stamp-v2"); err != nil || unchanged {
		t.Fatalf("crewOfflineTailIfUnchanged(changed) = (unchanged=%v, err=%v), want (false, nil)", unchanged, err)
	}

	// Clear redaction cache so we can prove incremental append only redacts the newly added message.
	crewOfflineRedacted.Lock()
	crewOfflineRedacted.lines = map[[sha256.Size]byte][]byte{}
	crewOfflineRedacted.order = nil
	crewOfflineRedacted.bytes = 0
	crewOfflineRedacted.Unlock()

	history = append(history, msg(llmtypes.ChatMessageTypeHuman, "hello-2"))
	syncTyped(history, "stamp-v2")
	crewOfflineRedacted.Lock()
	cachedCount := len(crewOfflineRedacted.lines)
	crewOfflineRedacted.Unlock()
	if cachedCount != 1 {
		t.Fatalf("expected incremental append to redact only 1 new message, cache has %d entries", cachedCount)
	}

	data := uploaded.Bytes()
	if bytes.Count(data, []byte("hello-1")) != 1 || bytes.Count(data, []byte("reply-1")) != 1 || bytes.Count(data, []byte("hello-2")) != 1 {
		t.Fatalf("unexpected uploaded contents after incremental append:\n%s", string(data))
	}

	// Trimmed window after incremental append must still detect covered lines via seen.Lines
	// and append only the uncovered message.
	trimmed := []llmtypes.MessageContent{
		msg(llmtypes.ChatMessageTypeHuman, "hello-2"),
		msg(llmtypes.ChatMessageTypeAI, "reply-2"),
	}
	syncTyped(trimmed, "stamp-v3")
	afterTrim := uploaded.Bytes()
	if bytes.Count(afterTrim, []byte("hello-2")) != 1 || bytes.Count(afterTrim, []byte("reply-2")) != 1 {
		t.Fatalf("trimmed window duplicated covered message or missed new one:\n%s", string(afterTrim))
	}

	// Removing source.json/tail.bin (rewind) invalidates the stat gate.
	if err := crewOfflineClearTailState(dir); err != nil {
		t.Fatal(err)
	}
	if _, _, unchanged, err := crewOfflineTailIfUnchanged(dir, "stamp-v3"); err != nil || unchanged {
		t.Fatalf("stat gate must miss after tail state removal: unchanged=%v err=%v", unchanged, err)
	}
}

func TestCrewOfflineAppJournalFromRawHistoryIncrementalAndTypedRedaction(t *testing.T) {
	private := t.TempDir()
	roots := crewroot.Roots{Private: private, Virtual: "Crew/example"}
	record := ProductConversationRecord{
		ConversationID:  "conversation-speed-raw",
		ProfileID:       crewProfileID,
		SessionID:       "speed-raw-session",
		WorkspacePath:   roots.Virtual,
		ConversationKey: "example:chat:raw",
	}
	mustRaw := func(msg llmtypes.MessageContent) json.RawMessage {
		b, err := json.Marshal(msg)
		if err != nil {
			t.Fatal(err)
		}
		return json.RawMessage(b)
	}
	fakeSecret := "sk-" + strings.Repeat("a", 32)
	raw1 := []json.RawMessage{
		mustRaw(llmtypes.MessageContent{Role: llmtypes.ChatMessageTypeSystem, Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: "SYSTEM"}}}),
		mustRaw(llmtypes.MessageContent{Role: llmtypes.ChatMessageTypeHuman, Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: "first"}}}),
		mustRaw(llmtypes.MessageContent{Role: llmtypes.ChatMessageTypeAI, Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: "second"}}}),
	}
	dir, _, err := crewOfflineAppJournalDir(roots, record)
	if err != nil {
		t.Fatalf("crewOfflineAppJournalDir: %v", err)
	}

	var uploaded bytes.Buffer
	syncRaw := func(rawHist []json.RawMessage, stamp string) {
		t.Helper()
		seen, hasState, tailBytes, err := crewOfflineTailReadState(dir)
		if err != nil {
			t.Fatalf("crewOfflineTailReadState: %v", err)
		}
		plan, err := planCrewOfflineUncovered(record.ConversationKey, seen, hasState, rawHist, nil, stamp)
		if err != nil {
			t.Fatalf("planCrewOfflineUncovered: %v", err)
		}
		if len(plan.Uncovered) == 0 {
			return
		}
		var batch bytes.Buffer
		for _, line := range plan.Uncovered {
			batch.Write(crewOfflineAppStamp(line, time.Now().UTC()))
		}
		uploaded.Write(batch.Bytes())
		newOffset := seen.TailOffset + int64(batch.Len())
		newTail := crewOfflineTailBytes(tailBytes, batch.Bytes())
		next := plan.BuildNextSource(len(plan.Uncovered), newOffset, crewOfflineTailHash(newTail))
		if err := crewOfflineCommitTailLocal(dir, newTail, next, nil); err != nil {
			t.Fatalf("crewOfflineCommitTailLocal: %v", err)
		}
	}

	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	syncRaw(raw1, "stamp-1")
	if !strings.Contains(logBuf.String(), "event=journal_sync mode=full reason=cold total=2 reused=0") {
		t.Fatalf("expected cold full sync log, got:\n%s", logBuf.String())
	}

	// Clear redaction cache and append 1 new message containing a secret across TextContent + ToolCall + ToolCallResponse.
	crewOfflineRedacted.Lock()
	crewOfflineRedacted.lines = map[[sha256.Size]byte][]byte{}
	crewOfflineRedacted.order = nil
	crewOfflineRedacted.bytes = 0
	crewOfflineRedacted.Unlock()

	raw2 := append(append([]json.RawMessage(nil), raw1...), mustRaw(llmtypes.MessageContent{
		Role: llmtypes.ChatMessageTypeAI,
		Parts: []llmtypes.ContentPart{
			llmtypes.TextContent{Text: "token=" + fakeSecret},
			llmtypes.ToolCall{ID: "tc1", Type: "function", FunctionCall: &llmtypes.FunctionCall{Name: "run", Arguments: `{"token":"` + fakeSecret + `"}`}},
			llmtypes.ToolCallResponse{ToolCallID: "tc1", Name: "run", Content: "Bearer " + fakeSecret},
		},
	}))
	logBuf.Reset()
	syncRaw(raw2, "stamp-2")
	if !strings.Contains(logBuf.String(), "event=journal_sync mode=incremental total=3 reused=2 appended=1") {
		t.Fatalf("expected incremental raw sync log, got:\n%s", logBuf.String())
	}
	crewOfflineRedacted.Lock()
	cachedCount := len(crewOfflineRedacted.lines)
	crewOfflineRedacted.Unlock()
	if cachedCount != 1 {
		t.Fatalf("expected only 1 newly appended message redacted, got %d", cachedCount)
	}
	if bytes.Contains(uploaded.Bytes(), []byte(fakeSecret)) {
		t.Fatalf("typed redaction leaked secret into uploaded batch:\n%s", uploaded.String())
	}

	// Editing an earlier message in the prefix triggers prefix_changed fallback cleanly.
	rawEdited := append([]json.RawMessage(nil), raw2...)
	rawEdited[1] = mustRaw(llmtypes.MessageContent{Role: llmtypes.ChatMessageTypeHuman, Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: "edited-first"}}})
	logBuf.Reset()
	syncRaw(rawEdited, "stamp-3")
	if !strings.Contains(logBuf.String(), "event=journal_sync mode=full reason=prefix_changed") {
		t.Fatalf("expected prefix_changed fallback log, got:\n%s", logBuf.String())
	}
}

func TestCrewOfflineRedactedBoundedEviction(t *testing.T) {
	crewOfflineRedacted.Lock()
	crewOfflineRedacted.lines = map[[sha256.Size]byte][]byte{}
	crewOfflineRedacted.order = nil
	crewOfflineRedacted.bytes = 0
	crewOfflineRedacted.Unlock()

	// Insert enough 1MB messages to exceed the 64MB budget without triggering a full-map wipe.
	payload := strings.Repeat("a", 1<<20)
	for i := 0; i < 70; i++ {
		raw, _ := json.Marshal(map[string]any{"i": i, "text": payload})
		if _, err := crewOfflineRedactedLine(raw); err != nil {
			t.Fatalf("crewOfflineRedactedLine(%d): %v", i, err)
		}
	}
	crewOfflineRedacted.Lock()
	remaining := len(crewOfflineRedacted.lines)
	usedBytes := crewOfflineRedacted.bytes
	crewOfflineRedacted.Unlock()

	if remaining < 50 || usedBytes > crewOfflineRedactedBudget {
		t.Fatalf("expected bounded FIFO eviction to retain ~60 entries under budget, got entries=%d bytes=%d budget=%d", remaining, usedBytes, crewOfflineRedactedBudget)
	}
}

func TestStatChatHistoryConversationDetectsHeaderAndLogChanges(t *testing.T) {
	docsRoot := t.TempDir()
	t.Setenv("WORKSPACE_DOCS_PATH", docsRoot)

	convPath := resolvedChatHistoryPath(chatHistoryStoragePath(chatHistoryConversationPath("owner", "sess-stat-1", time.Now().UTC())))
	if err := os.MkdirAll(filepath.Dir(convPath), 0o755); err != nil {
		t.Fatal(err)
	}
	doc1, _ := json.Marshal(map[string]any{
		"user_id":              "owner",
		"session_id":           "sess-stat-1",
		"conversation_history": []map[string]any{{"Role": "human", "Parts": []map[string]any{{"Text": "one"}}}},
	})
	if err := chatlog.Save(convPath, doc1); err != nil {
		t.Fatalf("chatlog.Save(1): %v", err)
	}
	stamp1, ok := StatChatHistoryConversation("owner", "sess-stat-1", "")
	if !ok || stamp1 == "" {
		t.Fatalf("StatChatHistoryConversation(1) = (%q, %v), want non-empty true", stamp1, ok)
	}
	stamp1Again, ok := StatChatHistoryConversation("owner", "sess-stat-1", "")
	if !ok || stamp1Again != stamp1 {
		t.Fatalf("StatChatHistoryConversation repeat changed: %q vs %q", stamp1Again, stamp1)
	}

	doc2, _ := json.Marshal(map[string]any{
		"user_id":    "owner",
		"session_id": "sess-stat-1",
		"conversation_history": []map[string]any{
			{"Role": "human", "Parts": []map[string]any{{"Text": "one"}}},
			{"Role": "ai", "Parts": []map[string]any{{"Text": "two"}}},
		},
	})
	if err := chatlog.Save(convPath, doc2); err != nil {
		t.Fatalf("chatlog.Save(2): %v", err)
	}
	stamp2, ok := StatChatHistoryConversation("owner", "sess-stat-1", "")
	if !ok || stamp2 == stamp1 {
		t.Fatalf("StatChatHistoryConversation did not change after history append: %q vs %q", stamp2, stamp1)
	}
}

func TestProcessMonitorTelemetryNoHydrateAndStaleWhileRevalidateGit(t *testing.T) {
	resetProcessMonitorCachesForTest()

	dbPath := filepath.Join(t.TempDir(), "events.db")
	journal, err := events.OpenSQLiteEventJournal(dbPath)
	if err != nil {
		t.Fatalf("OpenSQLiteEventJournal: %v", err)
	}
	defer journal.Close()

	es := events.NewEventStore(100)
	defer es.Stop()
	es.SetDurableJournal(journal)

	now := time.Now().UTC()
	const sid = "sess-pm-evicted"
	es.SetSessionPersistenceClass(sid, events.SessionPersistenceInteractiveChat)
	es.AddEvent(sid, events.Event{ID: "e1", Type: "user_message", Timestamp: now})
	es.AddEvent(sid, events.Event{ID: "e2", Type: "user_message", Timestamp: now.Add(time.Second)})
	es.AddEvent(sid, events.Event{ID: "e3", Type: "unified_completion", Timestamp: now.Add(2 * time.Second)})
	// Evict session so it is durable-only (not in RAM).
	time.Sleep(5 * time.Millisecond)
	if evicted := es.EvictIdleSessions(time.Millisecond); evicted != 1 {
		t.Fatalf("expected 1 evicted session, got %d", evicted)
	}
	if _, inMem := es.LastSequenceNoHydrate(sid); inMem {
		t.Fatal("expected session to be evicted from RAM")
	}

	api := &StreamingAPI{eventStore: es}
	info := &ActiveSessionInfo{
		SessionID:    sid,
		Status:       "completed",
		LastActivity: now,
		RuntimeState: &RuntimeSnapshot{StartedAt: now.Add(-time.Minute)},
	}
	api.populateProcessMonitorTelemetry(info)
	if info.TurnCount != 2 {
		t.Fatalf("TurnCount = %d, want 2", info.TurnCount)
	}
	// Reading telemetry must NOT re-hydrate the evicted idle session back into RAM.
	if _, inMem := es.LastSequenceNoHydrate(sid); inMem {
		t.Fatal("populateProcessMonitorTelemetry re-hydrated evicted idle session")
	}

	// Verify stale-while-revalidate git probe returns stale entry immediately without blocking
	// and updates in the background.
	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "Test")
	_ = os.WriteFile(filepath.Join(dir, "f.txt"), []byte("1\n"), 0o644)
	runGit("add", "f.txt")
	runGit("commit", "-m", "init")

	processMonitorGitCache.Store(dir, processMonitorGitSnapshot{
		branch:       "stale-branch",
		touchedFiles: 9,
		fetchedAt:    time.Now().Add(-time.Minute),
	})
	gitInfo := &ActiveSessionInfo{SessionID: "sess-git-swr", WorkspacePath: dir, Status: "running", LastActivity: time.Now()}
	populateSessionGitTelemetry(gitInfo, time.Now())
	if gitInfo.GitBranch != "stale-branch" || gitInfo.TouchedFilesCount != 9 {
		t.Fatalf("expected immediate stale snapshot, got branch=%q touched=%d", gitInfo.GitBranch, gitInfo.TouchedFilesCount)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if v, ok := processMonitorGitCache.Load(dir); ok {
			if snap := v.(processMonitorGitSnapshot); snap.branch == "main" && snap.touchedFiles == 0 {
				return
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("background git telemetry refresh did not update cache within 3s")
}

func TestDashboardWorkspaceRequestTTLCacheAndInvalidation(t *testing.T) {
	var listCalls atomic.Int32
	var missingCalls atomic.Int32
	var published atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req dashboards.Request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		switch req.Action {
		case "list":
			if req.Root == "Workflow/missing" {
				missingCalls.Add(1)
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "not found"})
				return
			}
			listCalls.Add(1)
			pub := ""
			if published.Load() {
				pub = "v1"
			}
			_ = json.NewEncoder(w).Encode(dashboards.Result{
				Dashboards: []dashboards.Dashboard{{ID: "main", Managed: true, Revision: pub}},
			})
		case "update":
			published.Store(true)
			_ = json.NewEncoder(w).Encode(dashboards.Result{})
		default:
			http.Error(w, "unexpected action", 400)
		}
	}))
	defer srv.Close()
	t.Setenv("WORKSPACE_API_URL", srv.URL)

	// Sequential list calls hit the short-TTL cache (only 1 upstream call).
	for i := 0; i < 3; i++ {
		res, err := dashboardWorkspaceRequest(context.Background(), dashboards.Request{Root: "Crew/ttl-test", Action: "list"})
		if err != nil {
			t.Fatalf("list %d: %v", i, err)
		}
		if len(res.Dashboards) != 1 || res.Dashboards[0].Revision != "" {
			t.Fatalf("unexpected list result %d: %+v", i, res.Dashboards)
		}
	}
	if got := listCalls.Load(); got != 1 {
		t.Fatalf("expected 1 upstream list call with TTL cache, got %d", got)
	}

	// 404 for uninitialized workflow root is also cached.
	for i := 0; i < 2; i++ {
		_, err := dashboardWorkspaceRequest(context.Background(), dashboards.Request{Root: "Workflow/missing", Action: "list"})
		if wf.StatusCode(err) != http.StatusNotFound {
			t.Fatalf("missing workflow %d: err=%v, want 404", i, err)
		}
	}
	if got := missingCalls.Load(); got != 1 {
		t.Fatalf("expected 1 upstream 404 call with TTL cache, got %d", got)
	}

	// Mutation immediately invalidates the cache for that root.
	if _, err := dashboardWorkspaceRequest(context.Background(), dashboards.Request{Root: "Crew/ttl-test", Action: "update", ID: "main"}); err != nil {
		t.Fatalf("update: %v", err)
	}
	after, err := dashboardWorkspaceRequest(context.Background(), dashboards.Request{Root: "Crew/ttl-test", Action: "list"})
	if err != nil {
		t.Fatalf("post-publish list: %v", err)
	}
	if len(after.Dashboards) != 1 || after.Dashboards[0].Revision != "v1" {
		t.Fatalf("expected post-publish list to observe v1, got %+v", after.Dashboards)
	}
	if got := listCalls.Load(); got != 2 {
		t.Fatalf("expected 2 upstream list calls after publish invalidation, got %d", got)
	}

	// Workspace file mutation under the project's dashboard path also invalidates the cache.
	noteWorkspaceMutation("Crew/ttl-test/db/reports/main/index.html", false)
	if _, err := dashboardWorkspaceRequest(context.Background(), dashboards.Request{Root: "Crew/ttl-test", Action: "list"}); err != nil {
		t.Fatalf("post-workspace-mutation list: %v", err)
	}
	if got := listCalls.Load(); got != 3 {
		t.Fatalf("expected 3 upstream list calls after noteWorkspaceMutation, got %d", got)
	}
}
