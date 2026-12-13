package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/gorilla/mux"
	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/workspace/security"
	agentevents "github.com/manishiitg/mcpagent/events"
	"github.com/manishiitg/multi-llm-provider-go/pkg/tmuxinput"
)

func privateClaudeHistoryFixture(t *testing.T) (workingDir, path string) {
	t.Helper()
	workingDir = t.TempDir()
	privateHome := filepath.Join(workingDir, security.SandboxPersistentDirName, "cli-home", "claude-code")
	dir := filepath.Join(privateHome, ".claude", "projects", claudeNativeTranscriptProjectSlug(workingDir))
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return workingDir, filepath.Join(dir, "native-private.jsonl")
}

func writeClaudeChatTurns(t *testing.T, path string, texts ...string) {
	t.Helper()
	var lines []string
	for i, text := range texts {
		role := "user"
		if i%2 != 0 {
			role = "assistant"
		}
		row, err := json.Marshal(map[string]interface{}{
			"type": role, "timestamp": time.Now().Add(time.Duration(i) * time.Millisecond).UTC().Format(time.RFC3339Nano),
			"message": map[string]string{"role": role, "content": text},
		})
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(row))
	}
	writeTranscriptFixture(t, path, lines)
}

func TestNativeTerminalObserverReadsPrivateClaudeHome(t *testing.T) {
	workingDir, path := privateClaudeHistoryFixture(t)
	writeClaudeChatTurns(t, path, "initial", "initial reply")
	o := nativeInputObserverFixture(t)
	o.provider, o.nativeID, o.workingDir, o.home = "claude-code", "native-private", workingDir, t.TempDir()
	o.poll(true)
	if o.path != path {
		t.Fatalf("observer transcript = %q, want private home %q", o.path, path)
	}
	if _, _, _, found, err := nativeTranscriptMessagesForRuntimeUncapped("claude-code", "different-native-id", workingDir, o.home); err != nil || found {
		t.Fatalf("private home substituted a different session: found=%v err=%v", found, err)
	}
	tmuxinput.Default.NoteInteractiveInput(o.snapshot.TmuxSession, []byte("terminal one\rterminal two\r"))
	writeClaudeChatTurns(t, path, "initial", "initial reply", "terminal one", "reply one", "terminal two", "reply two")
	o.poll(false)
	counts := nativeTerminalEventUserCounts(o.api.eventStore, o.snapshot.SessionID)
	if counts["terminal one"] != 1 || counts["terminal two"] != 1 || counts["initial"] != 0 {
		t.Fatalf("terminal inputs = %v", counts)
	}
	if replies := liveAssistantMessageCounts(o.api.eventStore.GetAllEventsRaw(o.snapshot.SessionID)); replies["reply one"] != 1 || replies["reply two"] != 1 {
		t.Fatalf("terminal replies = %v", replies)
	}
	o.poll(false)
	if got := nativeTerminalEventUserCounts(o.api.eventStore, o.snapshot.SessionID); !reflect.DeepEqual(got, counts) {
		t.Fatalf("unchanged transcript replayed: %v", got)
	}
}

// #6831: once primed, nativeTerminalObserver.poll(false) skips reading the native
// transcript while no interactive terminal submission has occurred (chat-initiated
// turns already stream live), and resumes immediately once terminal input arrives.
func TestNativeTerminalObserverSkipsTranscriptPollWithoutTerminalInput(t *testing.T) {
	workingDir, path := privateClaudeHistoryFixture(t)
	writeClaudeChatTurns(t, path, "initial", "initial reply")
	o := nativeInputObserverFixture(t)
	o.provider, o.nativeID, o.workingDir, o.home = "claude-code", "native-private", workingDir, t.TempDir()

	o.poll(true)
	if !o.primed || o.path != path {
		t.Fatalf("expected primed observer on %q, got primed=%v path=%q", path, o.primed, o.path)
	}
	stampBefore := o.fileStamp

	// Grow the transcript as a live chat turn would, without any tmux interactive input.
	writeClaudeChatTurns(t, path, "initial", "initial reply", "chat prompt", "streaming reply")
	o.poll(false)
	if o.fileStamp != stampBefore || len(o.previous) != 2 {
		t.Fatalf("poll(false) without terminal input should skip transcript read: prev=%d stampChanged=%v", len(o.previous), o.fileStamp != stampBefore)
	}

	// Once interactive terminal input occurs, poll(false) reads and accepts the terminal turn.
	tmuxinput.Default.NoteInteractiveInput(o.snapshot.TmuxSession, []byte("from terminal\r"))
	writeClaudeChatTurns(t, path, "initial", "initial reply", "from terminal", "terminal reply")
	o.poll(false)
	counts := nativeTerminalEventUserCounts(o.api.eventStore, o.snapshot.SessionID)
	if counts["from terminal"] != 1 {
		t.Fatalf("expected terminal input to be accepted once submitted, got counts=%v", counts)
	}
}

// #7048: startup-restored observers (skipPrimeRead) and non-tmux chats (empty
// TmuxSession) skip reading full native transcripts at prime, and a later live
// terminal attach primes the baseline cleanly before interactive input arrives.
func TestNativeTerminalObserverSkipsPrimeReadWithoutTerminalViewer(t *testing.T) {
	workingDir, path := privateClaudeHistoryFixture(t)
	writeClaudeChatTurns(t, path, "initial", "initial reply")

	// 1. Non-tmux session (SDK/MSP/ACP/app-server): skips transcript read on prime.
	noTmux := nativeInputObserverFixture(t)
	noTmux.snapshot.TmuxSession = ""
	noTmux.provider, noTmux.nativeID, noTmux.workingDir, noTmux.home = "claude-code", "native-private", workingDir, t.TempDir()
	st := noTmux.pollWithStats(true)
	if !noTmux.primed || !st.skipped || st.filesRead != 0 || st.bytesRead != 0 || noTmux.path != "" {
		t.Fatalf("non-tmux prime should skip transcript read: primed=%v path=%q stats=%+v", noTmux.primed, noTmux.path, st)
	}

	// 2. Startup-restored session (skipPrimeRead=true): skips transcript read at boot,
	// then lazily primes baseline when a live terminal viewer attaches.
	restored := nativeInputObserverFixture(t)
	restored.skipPrimeRead = true
	restored.provider, restored.nativeID, restored.workingDir, restored.home = "claude-code", "native-private", workingDir, t.TempDir()
	st = restored.pollWithStats(true)
	if !restored.primed || !st.skipped || st.filesRead != 0 || st.bytesRead != 0 || restored.path != "" {
		t.Fatalf("startup-restored prime should skip transcript read: primed=%v path=%q stats=%+v", restored.primed, restored.path, st)
	}

	// Steady-state poll before viewer attach stays skipped with no disk read.
	st = restored.pollWithStats(false)
	if !st.skipped || st.filesRead != 0 || restored.path != "" {
		t.Fatalf("poll(false) before terminal attach should stay skipped: path=%q stats=%+v", restored.path, st)
	}

	// Live terminal viewer attaches: baseline is primed once without replaying "initial".
	restored.primeOnTerminalAttach(restored.snapshot.TmuxSession)
	if restored.path != path || len(restored.previous) != 2 {
		t.Fatalf("primeOnTerminalAttach should load baseline: path=%q prev=%d", restored.path, len(restored.previous))
	}
	if counts := nativeTerminalEventUserCounts(restored.api.eventStore, restored.snapshot.SessionID); counts["initial"] != 0 {
		t.Fatalf("baseline history replayed on attach: %v", counts)
	}

	// Subsequent terminal input is accepted cleanly.
	tmuxinput.Default.NoteInteractiveInput(restored.snapshot.TmuxSession, []byte("typed after attach\r"))
	writeClaudeChatTurns(t, path, "initial", "initial reply", "typed after attach", "reply after attach")
	restored.poll(false)
	if counts := nativeTerminalEventUserCounts(restored.api.eventStore, restored.snapshot.SessionID); counts["typed after attach"] != 1 || counts["initial"] != 0 {
		t.Fatalf("expected only post-attach terminal input, got counts=%v", counts)
	}
}

// PLAT-525: a chat read restores the platform journal, never historical CLI
// rows. Live terminal input is captured by the separate native observer above.
func TestChatPageKeepsSavedHistoryWithoutNativeTranscriptCatchup(t *testing.T) {
	workingDir, path := privateClaudeHistoryFixture(t)
	writeClaudeChatTurns(t, path, "initial", "initial reply", "repeat", "reply one", "repeat", "reply two")
	const owner, session, workspacePath = "alice", "terminal-chat", "Crew/terminal"
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("WORKSPACE_DOCS_PATH", t.TempDir())
	registerTestCrew(t, "terminal", owner, false, "terminal")
	conversationPath := workspacePath + "/builder/conversation/2026-09-30/session-" + session + "-conversation.json"
	initial := []builderConversationMessage{
		{Role: "human", Parts: []builderConversationPart{{Text: "initial"}}},
		{Role: "ai", Parts: []builderConversationPart{{Text: "initial reply"}}},
	}
	raw, err := json.Marshal(map[string]interface{}{
		"session_id": session, "user_id": owner, "agent_mode": "multi-agent", "conversation_history": initial,
		"runtime": map[string]interface{}{"provider": "claude-code", "external_session_id": "native-private", "agent_session_handle": map[string]interface{}{"provider": map[string]string{"provider": "claude-code", "working_dir": workingDir}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	workspace := &mockWorkspaceAPI{files: map[string]string{conversationPath: string(raw)}}
	server := httptest.NewServer(workspace)
	defer server.Close()
	t.Setenv("WORKSPACE_API_URL", server.URL)
	t.Setenv("HOME", t.TempDir()) // no transcript in the server/account home
	journal, err := storeevents.OpenSQLiteEventJournal(filepath.Join(t.TempDir(), "history.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	store := storeevents.NewEventStore(100)
	defer store.Stop()
	store.SetDurableJournal(journal)
	store.SetSessionOwner(session, owner)
	if err := store.SetSessionPersistenceClass(session, storeevents.SessionPersistenceInteractiveChat); err != nil {
		t.Fatal(err)
	}
	api := &StreamingAPI{eventStore: store, runtimeCoordinator: NewRuntimeCoordinator(), sessionWorkspaceFolders: map[string]string{session: workspacePath}}
	store.AddEvent(session, nativeInputUserEvent("initial-user", "initial"))
	store.AddEvent(session, storeevents.Event{ID: "initial-reply", Type: "streaming_chunk", Data: agentevents.NewAgentEvent(&agentevents.StreamingChunkEvent{Content: "initial reply", Source: agentevents.StreamingChunkSourceTranscript})})
	read := func(user string) GetEventsResponse {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/sessions/"+session+"/events?durable_chat=1&limit=100", nil)
		req = req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: user}))
		req = mux.SetURLVars(req, map[string]string{"session_id": session})
		rec := httptest.NewRecorder()
		api.handleGetSessionEvents(rec, req)
		if user != owner {
			if rec.Code != 404 {
				t.Fatalf("foreign recovery status = %d", rec.Code)
			}
			return GetEventsResponse{}
		}
		if rec.Code != 200 {
			t.Fatalf("page status=%d body=%s", rec.Code, rec.Body.String())
		}
		var response GetEventsResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		return response
	}
	read("bob")
	if got := len(store.GetAllEventsRaw(session)); got != 2 {
		t.Fatal("foreign read triggered recovery")
	}
	page := read(owner)
	var texts []string
	for _, row := range page.Events {
		text, _ := eventPayloadMap(row)["content"].(string)
		texts = append(texts, text)
	}
	if want := []string{"initial", "initial reply"}; !reflect.DeepEqual(texts, want) {
		t.Fatalf("chat read merged unsaved private CLI rows: %v, want %v", texts, want)
	}
	if next := read(owner); len(next.Events) != 2 || next.LatestSequence != page.LatestSequence {
		t.Fatalf("switch-back duplicated history: %+v", next)
	}
	// Cold restore uses durable journal ownership and saved events. More
	// private CLI rows still cannot enter the conversation through a read.
	store.RemoveSession(session)
	writeClaudeChatTurns(t, path, "initial", "initial reply", "repeat", "reply one", "repeat", "reply two", "after restart", "restart reply")
	if next := read(owner); len(next.Events) != 2 || next.LatestSequence != page.LatestSequence {
		t.Fatalf("cold restore lost saved rows or merged private CLI history: %+v", next)
	}
	var persisted builderConversationLog
	if err := json.Unmarshal([]byte(workspace.files[conversationPath]), &persisted); err != nil || len(persisted.ConversationHistory) != 2 || workspace.files[conversationPath] != string(raw) {
		t.Fatalf("chat read changed saved history: %+v, %v", persisted, err)
	}
}

// PLAT-856-145: a local project cwd must not become its private transcript root.
func TestNativeTranscriptUsesPrivateRuntimeWithRealProjectCWD(t *testing.T) {
	project, runtimeDir, home := t.TempDir(), t.TempDir(), t.TempDir()
	private := filepath.Join(runtimeDir, security.SandboxPersistentDirName, "cli-home", "claude-code")
	path := filepath.Join(private, ".claude", "projects", claudeNativeTranscriptProjectSlug(project), "bound-session.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	writeClaudeChatTurns(t, path, "local question", "local answer")
	messages, _, got, found, err := nativeTranscriptMessagesForBinding("claude-code", "bound-session", project, runtimeDir, home)
	if err != nil || !found || got != path || len(messages) != 2 {
		t.Fatalf("private binding: %s %v %v %+v", got, found, err, messages)
	}
	if _, _, _, found, err := nativeTranscriptMessagesForBinding("claude-code", "other-session", project, runtimeDir, home); found || err != nil {
		t.Fatal("substituted a different native session", err)
	}
	if files, err := os.ReadDir(project); err != nil || len(files) != 0 {
		t.Fatal("history reader wrote into project", err)
	}
}

// #7627: counting user messages and checking published reply blocks on cold
// native sessions must not hydrate full event history into EventStore RAM.
func TestNativeTerminalEventUserCountsNoHydrate(t *testing.T) {
	journal, err := storeevents.OpenSQLiteEventJournal(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatalf("OpenSQLiteEventJournal: %v", err)
	}
	defer journal.Close()

	sid := "cold-native-counts-session"
	now := time.Now()
	for _, ev := range []storeevents.Event{
		{ID: "u1", Type: "user_message", Timestamp: now, Data: agentevents.NewAgentEvent(agentevents.NewUserMessageEvent(1, "hello", "user"))},
		{ID: "u2", Type: "user_message", Timestamp: now.Add(time.Second), Data: agentevents.NewAgentEvent(agentevents.NewUserMessageEvent(2, " hello ", "user"))},
		{ID: "u3", Type: "user_message", Timestamp: now.Add(2 * time.Second), Data: agentevents.NewAgentEvent(agentevents.NewUserMessageEvent(3, "next", "user"))},
		{
			ID:              "blk-1",
			Type:            "streaming_chunk",
			TerminalOwnerID: "main:" + sid,
			Timestamp:       now.Add(3 * time.Second),
			Data: agentevents.NewAgentEvent(storeevents.NewGenericEventData("streaming_chunk", map[string]interface{}{
				"source":  "transcript",
				"content": "done",
				"metadata": map[string]interface{}{
					"assistant_block_id":    "block-1",
					"assistant_block_phase": "end",
				},
			})),
		},
	} {
		if _, _, err := journal.Append(sid, ev); err != nil {
			t.Fatalf("Append %s: %v", ev.ID, err)
		}
	}

	store := storeevents.NewEventStore(1000)
	defer store.Stop()
	store.SetDurableJournal(journal)
	api := &StreamingAPI{eventStore: store}

	counts := nativeTerminalEventUserCounts(store, sid)
	if counts["hello"] != 2 || counts["next"] != 1 || len(counts) != 2 {
		t.Fatalf("counts = %+v, want {hello:2, next:1}", counts)
	}
	if !api.nativeReplyBlockAlreadyPublished(sid, "block-1") {
		t.Fatal("expected nativeReplyBlockAlreadyPublished=true for persisted block-1")
	}
	if api.nativeReplyBlockAlreadyPublished(sid, "block-missing") {
		t.Fatal("expected nativeReplyBlockAlreadyPublished=false for missing block")
	}
	if _, hydrated := store.LastSequenceNoHydrate(sid); hydrated {
		t.Fatal("cold session must remain unhydrated after nativeTerminalEventUserCounts and nativeReplyBlockAlreadyPublished")
	}
}
