package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

func testOfflineRawMessages(t *testing.T, msgs []llmtypes.MessageContent) []json.RawMessage {
	t.Helper()
	out := make([]json.RawMessage, 0, len(msgs))
	for _, m := range msgs {
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, json.RawMessage(b))
	}
	return out
}

func testOfflineAssembleServerCopy(t *testing.T, copyDir string, b crewOfflineBinding) (crewOfflineHistory, []byte) {
	t.Helper()
	h, err := readCrewOfflineHistory(copyDir, b)
	if err != nil {
		t.Fatalf("readCrewOfflineHistory: %v", err)
	}
	var buf bytes.Buffer
	for _, batch := range h.Batches {
		if err := assembleChunked(filepath.Join(copyDir, "chunks"), batch, &buf); err != nil {
			t.Fatalf("assembleChunked: %v", err)
		}
	}
	return h, buf.Bytes()
}

func testOfflineLocalCommit(copyDir string, b crewOfflineBinding) func(context.Context, crewOfflineCursor, int64, []byte) (crewOfflineCursor, error) {
	return func(_ context.Context, cur crewOfflineCursor, sourceSize int64, data []byte) (crewOfflineCursor, error) {
		h, err := readCrewOfflineHistory(copyDir, b)
		if err != nil {
			return cur, err
		}
		version, err := chunkReader(bytes.NewReader(data), int64(len(data)), false, func(id string, chunk []byte) error {
			return putChunk(filepath.Join(copyDir, "chunks"), id, chunk)
		})
		if err != nil {
			return cur, err
		}
		return commitCrewOfflineDelta("alpha", "agent-1", copyDir, h, crewOfflineDelta{
			crewOfflineBinding: b,
			BaseRevision:       cur.Revision,
			Offset:             cur.Offset,
			PreviousTailHash:   cur.TailHash,
			Delta:              version,
			SourceSize:         sourceSize,
		})
	}
}

func TestCrewOfflineAppJournalPreservesPrefixAndExcludesSystem(t *testing.T) {
	private := t.TempDir()
	copyDir := t.TempDir()
	roots := crewroot.Roots{Private: private, Virtual: "Crew/example"}
	record := ProductConversationRecord{
		ConversationID:  "conversation-fixture",
		ProfileID:       crewProfileID,
		SessionID:       "source-session",
		WorkspacePath:   roots.Virtual,
		ConversationKey: "example:chat:source",
	}
	dir, legacyPath, err := crewOfflineAppJournalDir(roots, record)
	if err != nil {
		t.Fatal(err)
	}
	binding := crewOfflineBinding{Provider: "agentworks", Session: record.SessionID, Attachment: record.ConversationID}
	message := func(role llmtypes.ChatMessageType, text string) llmtypes.MessageContent {
		return llmtypes.MessageContent{Role: role, Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: text}}}
	}

	syncHistory := func(history []llmtypes.MessageContent) []byte {
		t.Helper()
		h, err := readCrewOfflineHistory(copyDir, binding)
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = syncCrewOfflineTailTarget(t.Context(), h.crewOfflineCursor, crewOfflineTailTarget{
			project:         "alpha",
			agent:           "agent-1",
			session:         record.SessionID,
			conversationKey: record.ConversationKey,
			stateDir:        dir,
			writeAckFile:    true,
			loadRawHistory:  func() ([]json.RawMessage, error) { return testOfflineRawMessages(t, history), nil },
			commitBatch:     testOfflineLocalCommit(copyDir, binding),
		})
		if err != nil {
			t.Fatalf("syncCrewOfflineTailTarget: %v", err)
		}
		_, assembled := testOfflineAssembleServerCopy(t, copyDir, binding)
		return assembled
	}

	// 1. Excludes system messages and never creates messages.jsonl.
	history := []llmtypes.MessageContent{
		message(llmtypes.ChatMessageTypeSystem, "PRIVATE ROOT INSTRUCTIONS"),
		message(llmtypes.ChatMessageTypeHuman, "first"),
	}
	first := syncHistory(history)
	if bytes.Contains(first, []byte("PRIVATE ROOT")) || !bytes.Contains(first, []byte("first")) {
		t.Fatalf("unexpected initial projection: %s", string(first))
	}
	if _, err := os.Lstat(legacyPath); !os.IsNotExist(err) {
		t.Fatalf("tail mode must not create messages.jsonl, stat err=%v", err)
	}

	// 2. Append >4 KB so tail.bin stays capped at 4096 bytes while server copy grows cleanly.
	history = append(history, message(llmtypes.ChatMessageTypeAI, "answer-"+strings.Repeat("x", 5000)))
	second := syncHistory(history)
	if !bytes.HasPrefix(second, first) || bytes.Equal(second, first) {
		t.Fatal("append did not preserve prefix")
	}
	tailData, err := os.ReadFile(filepath.Join(dir, crewOfflineTailFile))
	if err != nil {
		t.Fatal(err)
	}
	if len(tailData) != crewOfflineTailLimit {
		t.Fatalf("tail.bin size = %d, want %d", len(tailData), crewOfflineTailLimit)
	}
	if !bytes.HasSuffix(second, tailData) {
		t.Fatal("tail.bin does not match suffix of server copy")
	}

	// 3. Rewritten (compacted) history appends after acknowledged bytes without replacing them,
	// and the next turn appends only its own new message.
	history = []llmtypes.MessageContent{message(llmtypes.ChatMessageTypeHuman, "compacted summary")}
	third := syncHistory(history)
	if !bytes.HasPrefix(third, second) || !bytes.Contains(third[len(second):], []byte("compacted summary")) {
		t.Fatal("compacted history replaced acknowledged bytes or was not appended")
	}
	history = append(history, message(llmtypes.ChatMessageTypeAI, "next"))
	fourth := syncHistory(history)
	if !bytes.HasPrefix(fourth, third) || bytes.Count(fourth, []byte("compacted summary")) != 1 || !bytes.Contains(fourth[len(third):], []byte("next")) {
		t.Fatal("turn after compaction must append only its new message")
	}

	// 4. Trimmed history window appends only uncovered messages (never re-sends covered prefix).
	history = []llmtypes.MessageContent{message(llmtypes.ChatMessageTypeAI, "next"), message(llmtypes.ChatMessageTypeHuman, "again")}
	fifth := syncHistory(history)
	if added := fifth[len(fourth):]; !bytes.HasPrefix(fifth, fourth) || !bytes.Contains(added, []byte("again")) || bytes.Contains(added, []byte("next")) {
		t.Fatalf("trimmed window duplicated covered message or missed new one: %s", string(added))
	}

	// 5. Symlink refusal on tail.bin and pending.bin.
	outside := filepath.Join(t.TempDir(), "private")
	if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	tailPath := filepath.Join(dir, crewOfflineTailFile)
	if err := os.Remove(tailPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, tailPath); err != nil {
		t.Fatal(err)
	}
	h, _ := readCrewOfflineHistory(copyDir, binding)
	if _, _, err := syncCrewOfflineTailTarget(t.Context(), h.crewOfflineCursor, crewOfflineTailTarget{
		project:         "alpha",
		agent:           "agent-1",
		session:         record.SessionID,
		conversationKey: record.ConversationKey,
		stateDir:        dir,
		loadRawHistory:  func() ([]json.RawMessage, error) { return testOfflineRawMessages(t, history), nil },
		commitBatch:     testOfflineLocalCommit(copyDir, binding),
	}); err == nil {
		t.Fatal("tail journal followed a symlink on tail.bin")
	}
}

func TestCrewOfflineTailByteIdenticalRetryAndLostCommitReply(t *testing.T) {
	private := t.TempDir()
	copyDir := t.TempDir()
	roots := crewroot.Roots{Private: private, Virtual: "Crew/example"}
	record := ProductConversationRecord{
		ConversationID:  "conversation-retry",
		ProfileID:       crewProfileID,
		SessionID:       "retry-session",
		WorkspacePath:   roots.Virtual,
		ConversationKey: "example:chat:retry",
	}
	dir, _, err := crewOfflineAppJournalDir(roots, record)
	if err != nil {
		t.Fatal(err)
	}
	binding := crewOfflineBinding{Provider: "agentworks", Session: record.SessionID, Attachment: record.ConversationID}
	msg := func(role llmtypes.ChatMessageType, text string) llmtypes.MessageContent {
		return llmtypes.MessageContent{Role: role, Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: text}}}
	}

	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	origNow := crewOfflineTailNow
	crewOfflineTailNow = func() time.Time { return now }
	t.Cleanup(func() { crewOfflineTailNow = origNow })

	history := []llmtypes.MessageContent{msg(llmtypes.ChatMessageTypeHuman, "turn-1")}
	realCommit := testOfflineLocalCommit(copyDir, binding)

	// Case A: network fails BEFORE server commits. Pending batch persists on disk;
	// after clock advances 10 minutes, retry sends byte-identical bytes (same At stamp).
	var attempts [][]byte
	failBeforeCommit := true
	runTarget := func(cur crewOfflineCursor) (crewOfflineCursor, error) {
		c, _, e := syncCrewOfflineTailTarget(t.Context(), cur, crewOfflineTailTarget{
			project:         "alpha",
			agent:           "agent-1",
			session:         record.SessionID,
			conversationKey: record.ConversationKey,
			stateDir:        dir,
			writeAckFile:    true,
			loadRawHistory:  func() ([]json.RawMessage, error) { return testOfflineRawMessages(t, history), nil },
			commitBatch: func(ctx context.Context, cur crewOfflineCursor, sourceSize int64, data []byte) (crewOfflineCursor, error) {
				attempts = append(attempts, bytes.Clone(data))
				if failBeforeCommit {
					return cur, fmt.Errorf("simulated transient network drop")
				}
				return realCommit(ctx, cur, sourceSize, data)
			},
		})
		return c, e
	}

	h0, _ := readCrewOfflineHistory(copyDir, binding)
	if _, err := runTarget(h0.crewOfflineCursor); err == nil {
		t.Fatal("expected simulated network failure")
	}
	if _, err := os.Stat(filepath.Join(dir, crewOfflinePendingBinFile)); err != nil {
		t.Fatalf("pending.bin must exist after failed send: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, crewOfflinePendingMetaFile)); err != nil {
		t.Fatalf("pending.json must exist after failed send: %v", err)
	}

	// Advance clock by 10 minutes so a re-stamped batch would differ if pending were not reused.
	now = now.Add(10 * time.Minute)
	failBeforeCommit = false
	h0, _ = readCrewOfflineHistory(copyDir, binding)
	if _, err := runTarget(h0.crewOfflineCursor); err != nil {
		t.Fatalf("retry after failure: %v", err)
	}
	if len(attempts) != 2 || !bytes.Equal(attempts[0], attempts[1]) {
		t.Fatalf("retry was not byte-identical: attempts=%d first=%q second=%q", len(attempts), attempts[0], attempts[1])
	}
	if _, err := os.Stat(filepath.Join(dir, crewOfflinePendingBinFile)); !os.IsNotExist(err) {
		t.Fatalf("pending.bin must be deleted after ack, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, crewOfflinePendingMetaFile)); !os.IsNotExist(err) {
		t.Fatalf("pending.json must be deleted after ack, err=%v", err)
	}

	// Case B: lost commit reply (server DOES commit, client loses the HTTP response).
	// Verify BOTH direct idempotent replay AND full status-first recovery.
	history = append(history, msg(llmtypes.ChatMessageTypeAI, "turn-2"))
	now = now.Add(5 * time.Minute)
	h1, _ := readCrewOfflineHistory(copyDir, binding)
	var lostBatch []byte
	var lostSourceSize int64
	_, _, err = syncCrewOfflineTailTarget(t.Context(), h1.crewOfflineCursor, crewOfflineTailTarget{
		project:         "alpha",
		agent:           "agent-1",
		session:         record.SessionID,
		conversationKey: record.ConversationKey,
		stateDir:        dir,
		writeAckFile:    true,
		loadRawHistory:  func() ([]json.RawMessage, error) { return testOfflineRawMessages(t, history), nil },
		commitBatch: func(ctx context.Context, cur crewOfflineCursor, sourceSize int64, data []byte) (crewOfflineCursor, error) {
			lostBatch = bytes.Clone(data)
			lostSourceSize = sourceSize
			if _, e := realCommit(ctx, cur, sourceSize, data); e != nil {
				return cur, e
			}
			// Server committed, but reply is lost in transit.
			return cur, fmt.Errorf("connection reset after server commit")
		},
	})
	if err == nil {
		t.Fatal("expected lost reply error")
	}
	// Pending files stay on disk with exact bytes of the committed batch.
	pendingBin, err := os.ReadFile(filepath.Join(dir, crewOfflinePendingBinFile))
	if err != nil || !bytes.Equal(pendingBin, lostBatch) {
		t.Fatalf("pending.bin mismatch after lost reply: err=%v", err)
	}
	// Direct replay against the already-committed server must be idempotent (crewOfflineDeltaReplayed).
	replayAck, err := realCommit(t.Context(), h1.crewOfflineCursor, lostSourceSize, pendingBin)
	if err != nil {
		t.Fatalf("direct byte-identical replay refused: %v", err)
	}
	hAfterCommit, assembled := testOfflineAssembleServerCopy(t, copyDir, binding)
	if replayAck != hAfterCommit.crewOfflineCursor || hAfterCommit.Revision != 2 {
		t.Fatalf("replay changed server revision: ack=%+v server=%+v", replayAck, hAfterCommit.crewOfflineCursor)
	}

	// Now advance clock and run normal sync with the server's real status cursor:
	// it must recover pending locally, delete pending files, and never duplicate turn-2.
	now = now.Add(15 * time.Minute)
	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	commitCalled := false
	_, _, err = syncCrewOfflineTailTarget(t.Context(), hAfterCommit.crewOfflineCursor, crewOfflineTailTarget{
		project:         "alpha",
		agent:           "agent-1",
		session:         record.SessionID,
		conversationKey: record.ConversationKey,
		stateDir:        dir,
		writeAckFile:    true,
		loadRawHistory:  func() ([]json.RawMessage, error) { return testOfflineRawMessages(t, history), nil },
		commitBatch: func(ctx context.Context, cur crewOfflineCursor, sourceSize int64, data []byte) (crewOfflineCursor, error) {
			commitCalled = true
			return realCommit(ctx, cur, sourceSize, data)
		},
	})
	if err != nil {
		t.Fatalf("lost reply recovery failed: %v", err)
	}
	if commitCalled {
		t.Fatal("lost reply recovery should advance locally without re-uploading committed batch")
	}
	if !strings.Contains(logBuf.String(), "event=pending_confirmed") || !strings.Contains(logBuf.String(), "reason=lost_reply_recovered") {
		t.Fatalf("expected pending_confirmed recovery log, got:\n%s", logBuf.String())
	}
	if _, err := os.Stat(filepath.Join(dir, crewOfflinePendingMetaFile)); !os.IsNotExist(err) {
		t.Fatal("pending.json must be removed after lost reply recovery")
	}
	if bytes.Count(assembled, []byte("turn-2")) != 1 {
		t.Fatalf("turn-2 duplicated in server copy:\n%s", string(assembled))
	}
}

func TestCrewOfflineTailServerBehindLocalTailReset(t *testing.T) {
	t.Setenv("WORKSPACE_DOCS_PATH", t.TempDir())
	env := newTriggerLinkEnv(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	ctx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "owner"})
	root := crewProjectRootByID("alpha")
	record := ProductConversationRecord{
		ProfileID:       crewProfileID,
		ConversationKey: "alpha:chat:behind",
		ConversationID:  "conversation-server-behind",
		SessionID:       "server-behind-session",
		WorkspacePath:   root,
	}
	key := productConversationRegistryEntryKey(crewProfileID, record.ConversationKey)
	store := defaultProductConversationRegistryStore()
	if err := store.writeDocument(ctx, productConversationRegistryPath("owner"), productConversationRegistryDocument{
		Entries: map[string]ProductConversationRecord{key: record},
		Agents:  map[string]ProductAgentIdentity{key: {Name: "Behind"}},
	}); err != nil {
		t.Fatal(err)
	}
	blank, err := readCrewTeamOrNew("alpha", "owner")
	if err != nil {
		t.Fatal(err)
	}
	inTeam := true
	if err := assignCrewTeamAgentIDs(blank, []crewTeamAgentsPerson{{
		UserID: "owner",
		Agents: []crewTeamAgent{{Tab: crewAgentKeyTab(record.ConversationKey), ChatKey: record.ConversationKey, Name: "Behind", Place: "server", initialInTeam: &inTeam}},
	}}); err != nil {
		t.Fatal(err)
	}
	team, err := readCrewTeam("alpha")
	if err != nil {
		t.Fatal(err)
	}
	team.On = true
	source, found := team.registeredAgent("owner", record.ConversationKey)
	if !found {
		t.Fatal("source agent not registered")
	}
	source.InTeam = true
	team.Agents[source.ID] = source
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}

	msg := func(role llmtypes.ChatMessageType, text string) llmtypes.MessageContent {
		return llmtypes.MessageContent{Role: role, Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: text}}}
	}
	history := []llmtypes.MessageContent{
		msg(llmtypes.ChatMessageTypeHuman, "first-question"),
		msg(llmtypes.ChatMessageTypeAI, "first-answer"),
	}
	convPath, ok := workProjectChatHistoryConversationPath("owner", root, record.SessionID, time.Now())
	if !ok {
		t.Fatal("no history path")
	}
	persist := func() {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"user_id": "owner", "session_id": record.SessionID, "conversation_history": history})
		if err := writeRawFileToWorkspace(ctx, convPath, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	persist()
	if err := env.api.syncCrewOfflineServerTurn(ctx, "owner", record.SessionID, root); err != nil {
		t.Fatalf("turn 1 sync: %v", err)
	}
	history = append(history, msg(llmtypes.ChatMessageTypeHuman, "second-question"))
	persist()
	if err := env.api.syncCrewOfflineServerTurn(ctx, "owner", record.SessionID, root); err != nil {
		t.Fatalf("turn 2 sync: %v", err)
	}

	// Verify tail mode active, no messages.jsonl, and plant handback.json to prove it survives reset.
	journalDir := crewOfflineSourceJournalDir(record)
	if _, err := os.Lstat(filepath.Join(journalDir, "messages.jsonl")); !os.IsNotExist(err) {
		t.Fatal("server-hosted chat must not create messages.jsonl")
	}
	binding := crewOfflineBinding{Provider: "agentworks", Session: record.SessionID, Attachment: record.ConversationID}
	handbackPath := filepath.Join(journalDir, "handback.json")
	if err := fsutil.WriteJSONAtomic(handbackPath, crewOfflineAppReturns{
		Binding: binding,
		Records: []crewOfflineReturnedAnswer{{ID: "hb-1", At: time.Now().UTC(), Asker: "teammate", Question: "q", Answer: "a"}},
	}, 0600); err != nil {
		t.Fatal(err)
	}

	// Simulate server restored from an older backup (offset < local tail offset).
	copyDir, err := crewOfflineDirectory("alpha", source.ID)
	if err != nil {
		t.Fatal(err)
	}
	beforeBackup, _ := testOfflineAssembleServerCopy(t, copyDir, binding)
	if beforeBackup.Revision != 2 || beforeBackup.Offset == 0 {
		t.Fatalf("unexpected pre-backup state: %+v", beforeBackup.crewOfflineCursor)
	}
	if err := os.Remove(filepath.Join(copyDir, "history.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(copyDir, "chunks")); err != nil {
		t.Fatal(err)
	}

	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	if err := env.api.syncCrewOfflineServerTurn(ctx, "owner", record.SessionID, root); err != nil {
		t.Fatalf("server-behind reset & re-upload failed: %v", err)
	}
	if !strings.Contains(logBuf.String(), "reason=server_behind_local_tail") {
		t.Fatalf("expected reason=server_behind_local_tail in logs, got:\n%s", logBuf.String())
	}
	afterReset, assembled := testOfflineAssembleServerCopy(t, copyDir, binding)
	if afterReset.Revision != 1 || afterReset.Offset != afterReset.SourceSize || !bytes.Contains(assembled, []byte("first-question")) || !bytes.Contains(assembled, []byte("second-question")) {
		t.Fatalf("re-upload after server_behind_local_tail incomplete: cursor=%+v body=%s", afterReset.crewOfflineCursor, string(assembled))
	}
	if !crewChatHasTeamCopy(record) {
		t.Fatal("per-chat folder lost after server_behind_local_tail reset")
	}
	if _, err := os.Stat(handbackPath); err != nil {
		t.Fatalf("handback.json must survive server_behind_local_tail reset: %v", err)
	}

	// Server AHEAD of local tail must STILL fail closed (never reset!).
	ahead := afterReset
	ahead.Offset += 500
	ahead.SourceSize = ahead.Offset
	if err := fsutil.WriteJSONAtomic(filepath.Join(copyDir, "history.json"), ahead, 0600); err != nil {
		t.Fatal(err)
	}
	if err := env.api.syncCrewOfflineServerTurn(ctx, "owner", record.SessionID, root); err == nil {
		t.Fatal("server ahead of local tail must fail closed, not reset")
	}

	// Verify reset reason allowlist (never logs untrusted caller strings).
	if got := crewOfflineResetReason("server_behind_local_tail"); got != "server_behind_local_tail" {
		t.Fatalf("crewOfflineResetReason(server_behind_local_tail) = %q", got)
	}
	if got := crewOfflineResetReason("untrusted\ninjected"); got != "rewind" {
		t.Fatalf("crewOfflineResetReason(untrusted) = %q, want rewind", got)
	}
}

func TestCrewOfflineLegacyJournalMigrationFullySyncedAndUnsynced(t *testing.T) {
	msg := func(role llmtypes.ChatMessageType, text string) llmtypes.MessageContent {
		return llmtypes.MessageContent{Role: role, Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: text}}}
	}

	t.Run("fully_synced_legacy_migrates_to_4kb_tail", func(t *testing.T) {
		private := t.TempDir()
		copyDir := t.TempDir()
		roots := crewroot.Roots{Private: private, Virtual: "Crew/example"}
		record := ProductConversationRecord{
			ConversationID:  "conversation-legacy-synced",
			ProfileID:       crewProfileID,
			SessionID:       "legacy-synced-session",
			WorkspacePath:   roots.Virtual,
			ConversationKey: "example:chat:legacy",
		}
		dir, legacyPath, err := crewOfflineAppJournalDir(roots, record)
		if err != nil {
			t.Fatal(err)
		}
		binding := crewOfflineBinding{Provider: "agentworks", Session: record.SessionID, Attachment: record.ConversationID}

		// Seed a >4 KB legacy messages.jsonl + source.json and commit all of it to the server copy.
		history := []llmtypes.MessageContent{
			msg(llmtypes.ChatMessageTypeHuman, "legacy-one-"+strings.Repeat("a", 3000)),
			msg(llmtypes.ChatMessageTypeAI, "legacy-two-"+strings.Repeat("b", 3000)),
		}
		rawLines, msgCount, rawDigest, err := crewOfflineAppLinesWithRawDigest(history)
		if err != nil {
			t.Fatal(err)
		}
		stamped := crewOfflineAppStamp(rawLines, time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC))
		if err := os.WriteFile(legacyPath, stamped, 0600); err != nil {
			t.Fatal(err)
		}
		legacySource := crewOfflineAppSource{
			Size:            len(rawLines),
			Digest:          crewOfflineAppDigest(rawLines),
			Lines:           crewOfflineAppLineHashes(rawLines),
			SourceMsgCount:  msgCount,
			SourceRawDigest: rawDigest,
		}
		if err := fsutil.WriteJSONAtomic(filepath.Join(dir, "source.json"), legacySource, 0600); err != nil {
			t.Fatal(err)
		}
		commit := testOfflineLocalCommit(copyDir, binding)
		h0, _ := readCrewOfflineHistory(copyDir, binding)
		ack, err := commit(t.Context(), h0.crewOfflineCursor, int64(len(stamped)), stamped)
		if err != nil {
			t.Fatal(err)
		}

		var logBuf bytes.Buffer
		origOut := log.Writer()
		log.SetOutput(&logBuf)
		t.Cleanup(func() { log.SetOutput(origOut) })

		oldBytes, tailBytes, err := crewOfflineMigrateLegacyJournal(dir, legacyPath, record.ConversationKey, record.SessionID, ack.Offset, ack.TailHash, nil, nil, "fully_synced")
		if err != nil {
			t.Fatalf("crewOfflineMigrateLegacyJournal: %v", err)
		}
		if oldBytes != int64(len(stamped)) || tailBytes != crewOfflineTailLimit {
			t.Fatalf("migrated bytes = (%d, %d), want (%d, %d)", oldBytes, tailBytes, len(stamped), crewOfflineTailLimit)
		}
		if _, err := os.Lstat(legacyPath); !os.IsNotExist(err) {
			t.Fatal("messages.jsonl must be deleted after migration")
		}
		tailDisk, err := os.ReadFile(filepath.Join(dir, crewOfflineTailFile))
		if err != nil || len(tailDisk) != crewOfflineTailLimit || crewOfflineTailHash(tailDisk) != ack.TailHash {
			t.Fatalf("migrated tail.bin mismatch: err=%v len=%d", err, len(tailDisk))
		}
		if !strings.Contains(logBuf.String(), fmt.Sprintf("event=journal_migrated journal_bytes=%d tail_bytes=%d pending_bytes=0 reason=fully_synced", len(stamped), crewOfflineTailLimit)) {
			t.Fatalf("expected journal_migrated log with before/after bytes, got:\n%s", logBuf.String())
		}

		// Subsequent turn syncs cleanly in tail mode without recreating messages.jsonl.
		history = append(history, msg(llmtypes.ChatMessageTypeHuman, "post-migration-turn"))
		hAfter, _ := readCrewOfflineHistory(copyDir, binding)
		if _, _, err := syncCrewOfflineTailTarget(t.Context(), hAfter.crewOfflineCursor, crewOfflineTailTarget{
			project:         "alpha",
			agent:           "agent-1",
			session:         record.SessionID,
			conversationKey: record.ConversationKey,
			stateDir:        dir,
			writeAckFile:    true,
			loadRawHistory:  func() ([]json.RawMessage, error) { return testOfflineRawMessages(t, history), nil },
			commitBatch:     commit,
		}); err != nil {
			t.Fatalf("post-migration tail sync failed: %v", err)
		}
		if _, err := os.Lstat(legacyPath); !os.IsNotExist(err) {
			t.Fatal("post-migration sync recreated messages.jsonl")
		}
		_, assembled := testOfflineAssembleServerCopy(t, copyDir, binding)
		if bytes.Count(assembled, []byte("legacy-one-")) != 1 || bytes.Count(assembled, []byte("post-migration-turn")) != 1 {
			t.Fatalf("unexpected post-migration server copy")
		}
	})

	t.Run("unsynced_server_hosted_legacy_finishes_sync_before_migrating", func(t *testing.T) {
		t.Setenv("WORKSPACE_DOCS_PATH", t.TempDir())
		env := newTriggerLinkEnv(t)
		t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
		ctx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "owner"})
		root := crewProjectRootByID("alpha")
		record := ProductConversationRecord{
			ProfileID:       crewProfileID,
			ConversationKey: "alpha:chat:legacy-srv",
			ConversationID:  "conversation-legacy-srv",
			SessionID:       "legacy-srv-session",
			WorkspacePath:   root,
		}
		key := productConversationRegistryEntryKey(crewProfileID, record.ConversationKey)
		store := defaultProductConversationRegistryStore()
		if err := store.writeDocument(ctx, productConversationRegistryPath("owner"), productConversationRegistryDocument{
			Entries: map[string]ProductConversationRecord{key: record},
			Agents:  map[string]ProductAgentIdentity{key: {Name: "LegacySrv"}},
		}); err != nil {
			t.Fatal(err)
		}
		blank, err := readCrewTeamOrNew("alpha", "owner")
		if err != nil {
			t.Fatal(err)
		}
		inTeam := true
		if err := assignCrewTeamAgentIDs(blank, []crewTeamAgentsPerson{{
			UserID: "owner",
			Agents: []crewTeamAgent{{Tab: crewAgentKeyTab(record.ConversationKey), ChatKey: record.ConversationKey, Name: "LegacySrv", Place: "server", initialInTeam: &inTeam}},
		}}); err != nil {
			t.Fatal(err)
		}
		team, _ := readCrewTeam("alpha")
		team.On = true
		source, _ := team.registeredAgent("owner", record.ConversationKey)
		source.InTeam = true
		team.Agents[source.ID] = source
		if err := writeCrewTeamAgentFixture(team); err != nil {
			t.Fatal(err)
		}

		// Create an unsynced legacy messages.jsonl (server at offset 0) with 1 old message,
		// while saved chat history has 2 messages (old + brand new).
		oldHist := []llmtypes.MessageContent{msg(llmtypes.ChatMessageTypeHuman, "unsynced-legacy-"+strings.Repeat("z", 5000))}
		newHist := append(append([]llmtypes.MessageContent(nil), oldHist...), msg(llmtypes.ChatMessageTypeAI, "brand-new-after-migration"))
		convPath, _ := workProjectChatHistoryConversationPath("owner", root, record.SessionID, time.Now())
		rawConv, _ := json.Marshal(map[string]any{"user_id": "owner", "session_id": record.SessionID, "conversation_history": newHist})
		if err := writeRawFileToWorkspace(ctx, convPath, string(rawConv)); err != nil {
			t.Fatal(err)
		}

		roots, _, err := crewStorageRoots(root)
		if err != nil {
			t.Fatal(err)
		}
		dir, legacyPath, err := crewOfflineAppJournalDir(roots, record)
		if err != nil {
			t.Fatal(err)
		}
		rawOld, msgCount, rawDigest, _ := crewOfflineAppLinesWithRawDigest(oldHist)
		stampedOld := crewOfflineAppStamp(rawOld, time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC))
		if err := os.WriteFile(legacyPath, stampedOld, 0600); err != nil {
			t.Fatal(err)
		}
		if err := fsutil.WriteJSONAtomic(filepath.Join(dir, "source.json"), crewOfflineAppSource{
			Size:            len(rawOld),
			Digest:          crewOfflineAppDigest(rawOld),
			Lines:           crewOfflineAppLineHashes(rawOld),
			SourceMsgCount:  msgCount,
			SourceRawDigest: rawDigest,
		}, 0600); err != nil {
			t.Fatal(err)
		}

		if err := env.api.syncCrewOfflineServerTurn(ctx, "owner", record.SessionID, root); err != nil {
			t.Fatalf("syncCrewOfflineServerTurn legacy migration: %v", err)
		}
		if _, err := os.Lstat(legacyPath); !os.IsNotExist(err) {
			t.Fatal("messages.jsonl must be removed after unsynced legacy finishes syncing")
		}
		tailDisk, err := os.ReadFile(filepath.Join(dir, crewOfflineTailFile))
		if err != nil || len(tailDisk) != crewOfflineTailLimit {
			t.Fatalf("tail.bin missing or wrong size after server migration: err=%v len=%d", err, len(tailDisk))
		}
		copyDir, _ := crewOfflineDirectory("alpha", source.ID)
		binding := crewOfflineBinding{Provider: "agentworks", Session: record.SessionID, Attachment: record.ConversationID}
		hFinal, assembled := testOfflineAssembleServerCopy(t, copyDir, binding)
		if hFinal.Revision != 2 || bytes.Count(assembled, []byte("unsynced-legacy-")) != 1 || bytes.Count(assembled, []byte("brand-new-after-migration")) != 1 {
			t.Fatalf("unsynced legacy + new message did not sync cleanly: rev=%d", hFinal.Revision)
		}
	})

	t.Run("unshared_confirmed_ack_migrates_unconfirmed_stays", func(t *testing.T) {
		dir := t.TempDir()
		legacyPath := filepath.Join(dir, "messages.jsonl")
		payload := bytes.Repeat([]byte("{\"Role\":\"human\"}\n"), 300) // > 4096 bytes
		if err := os.WriteFile(legacyPath, payload, 0600); err != nil {
			t.Fatal(err)
		}
		if err := fsutil.WriteJSONAtomic(filepath.Join(dir, "source.json"), crewOfflineAppSource{Size: len(payload)}, 0600); err != nil {
			t.Fatal(err)
		}
		// Unconfirmed ack (offset < len): must NOT migrate.
		if err := fsutil.WriteJSONAtomic(filepath.Join(dir, "ack.json"), crewOfflineCursor{
			Revision: 1,
			Offset:   int64(len(payload) - 10),
			TailHash: crewOfflineTailHash(payload[len(payload)-10-crewOfflineTailLimit : len(payload)-10]),
		}, 0600); err != nil {
			t.Fatal(err)
		}
		if crewOfflineMigrateUnsharedLegacyIfConfirmed(dir, legacyPath, "k", "s") {
			t.Fatal("unconfirmed unshared legacy journal must not migrate")
		}
		if _, err := os.Lstat(legacyPath); err != nil {
			t.Fatal("unconfirmed messages.jsonl was deleted")
		}
		// Confirmed ack (offset == len): migrates cleanly.
		if err := fsutil.WriteJSONAtomic(filepath.Join(dir, "ack.json"), crewOfflineCursor{
			Revision: 2,
			Offset:   int64(len(payload)),
			TailHash: crewOfflineTailHash(payload[len(payload)-crewOfflineTailLimit:]),
		}, 0600); err != nil {
			t.Fatal(err)
		}
		if !crewOfflineMigrateUnsharedLegacyIfConfirmed(dir, legacyPath, "k", "s") {
			t.Fatal("confirmed unshared legacy journal should migrate")
		}
		if _, err := os.Lstat(legacyPath); !os.IsNotExist(err) {
			t.Fatal("confirmed unshared messages.jsonl still exists")
		}
	})
}

func TestCrewOfflineChatDeleteRemovesJournalKeepsServerCopy(t *testing.T) {
	t.Setenv("WORKSPACE_DOCS_PATH", t.TempDir())
	newTriggerLinkEnv(t)
	roots, found, err := crewStorageRoots("Crew/alpha")
	if err != nil || !found {
		t.Fatal("crewStorageRoots", err)
	}
	record := ProductConversationRecord{
		ProfileID:       crewProfileID,
		ConversationID:  "conversation-delete-me",
		ConversationKey: "alpha:chat:delete-me",
		SessionID:       "delete-me-session",
		WorkspacePath:   roots.Virtual,
	}
	dir, _, err := crewOfflineAppJournalDir(roots, record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, crewOfflineTailFile), bytes.Repeat([]byte("t"), 512), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "source.json"), []byte(`{"size":512,"tail_mode":true,"tail_offset":512}`), 0600); err != nil {
		t.Fatal(err)
	}
	// Seed a server Team copy that must remain completely untouched by chat delete.
	const agentID = "team-agent-aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	teamDir, err := crewTeamDir("alpha")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(teamDir, 0700); err != nil {
		t.Fatal(err)
	}
	serverCopyDir, err := crewOfflineWritableDirectory("alpha", agentID)
	if err != nil {
		t.Fatal(err)
	}
	serverHistoryPath := filepath.Join(serverCopyDir, "history.json")
	if err := os.WriteFile(serverHistoryPath, []byte(`{"revision":1}`), 0600); err != nil {
		t.Fatal(err)
	}

	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	if !crewChatHasTeamCopy(record) {
		t.Fatal("expected crewChatHasTeamCopy=true before delete")
	}
	removed, freed := deleteCrewOfflineSourceJournalForRecord(record, "chat_deleted")
	if removed != 1 || freed <= 512 {
		t.Fatalf("deleteCrewOfflineSourceJournalForRecord = (%d, %d), want (1, >512)", removed, freed)
	}
	if crewChatHasTeamCopy(record) {
		t.Fatal("per-chat journal folder must be removed on chat delete")
	}
	if !strings.Contains(logBuf.String(), "event=journal_deleted") || !strings.Contains(logBuf.String(), "folders=1") || !strings.Contains(logBuf.String(), "reason=chat_deleted") {
		t.Fatalf("expected journal_deleted log, got:\n%s", logBuf.String())
	}
	if _, err := os.Stat(serverHistoryPath); err != nil {
		t.Fatalf("server Team copy must remain untouched when chat is deleted: %v", err)
	}

	// Session-based deletion also cleans up the journal folder and refuses symlinks.
	record2 := ProductConversationRecord{
		ProfileID:       crewProfileID,
		ConversationID:  "conversation-delete-by-sess",
		ConversationKey: "alpha:chat:delete-by-sess",
		SessionID:       "delete-by-sess-id",
		WorkspacePath:   roots.Virtual,
	}
	dir2, _, err := crewOfflineAppJournalDir(roots, record2)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir2, crewOfflineTailFile), []byte("tail"), 0600); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "keep.txt")
	if err := os.WriteFile(outsideFile, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	symConv := filepath.Join(roots.Private, "offline-source-journals", "conversation-symlink")
	if err := os.Symlink(outside, symConv); err != nil {
		t.Fatal(err)
	}
	removed2, _ := deleteCrewOfflineSourceJournalsBySession(roots.Virtual, record2.SessionID, "chat_deleted")
	if removed2 != 1 || crewChatHasTeamCopy(record2) {
		t.Fatalf("deleteCrewOfflineSourceJournalsBySession failed: removed=%d", removed2)
	}
	if _, err := os.Stat(outsideFile); err != nil {
		t.Fatal("symlink target outside journals was touched")
	}
}
