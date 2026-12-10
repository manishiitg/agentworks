package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

func writeOfflineAppJournalChunks(t *testing.T, dir string, b crewOfflineBinding, chunksData [][]byte) crewOfflineHistory {
	t.Helper()
	store := filepath.Join(dir, "chunks")
	if err := os.MkdirAll(store, 0700); err != nil {
		t.Fatal(err)
	}
	var batches []chunkedFile
	var total int64
	for _, raw := range chunksData {
		sum := sha256.Sum256(raw)
		id := hex.EncodeToString(sum[:])
		if err := putChunk(store, id, raw); err != nil {
			t.Fatal(err)
		}
		batches = append(batches, chunkedFile{
			Hash:   id,
			Size:   int64(len(raw)),
			Chunks: []transferChunk{{ID: id, Len: int64(len(raw))}},
		})
		total += int64(len(raw))
	}
	h := crewOfflineHistory{
		crewOfflineBinding: b,
		crewOfflineCursor:  crewOfflineCursor{Revision: 1, Offset: total, TailHash: crewOfflineEmptyHash()},
		SourceSize:         total,
		Batches:            batches,
	}
	if err := writeCrewOfflineBinding(dir, b); err != nil {
		t.Fatal(err)
	}
	if err := fsutil.WriteJSONAtomic(filepath.Join(dir, "history.json"), h, 0600); err != nil {
		t.Fatal(err)
	}
	return h
}

func formatOfflineAppTurnRow(t *testing.T, at time.Time, role llmtypes.ChatMessageType, text string) []byte {
	t.Helper()
	msg := llmtypes.MessageContent{
		Role:  role,
		Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: text}},
	}
	raw, err := json.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	buf.WriteString(`{"At":"`)
	buf.WriteString(at.UTC().Format(time.RFC3339))
	buf.WriteString(`",`)
	buf.Write(raw[1:])
	buf.WriteByte('\n')
	return buf.Bytes()
}

func TestCrewTeamSyncedChatBackupTailSkipsOldChunksAndBypassesCache(t *testing.T) {
	stateRoot := t.TempDir()
	t.Setenv("AGENTWORKS_STATE_ROOT", stateRoot)
	origSteps := crewTeamChatBackupTailSteps
	crewTeamChatBackupTailSteps = []int64{4096, 16384, crewTeamChatReadLimit}
	t.Cleanup(func() { crewTeamChatBackupTailSteps = origSteps })

	team := crewTeam{
		RegistryVersion: 1,
		ProjectID:       "11111111-2222-4333-8444-555555555551",
		OwnerID:         "owner-1",
		On:              true,
	}
	if err := os.MkdirAll(filepath.Join(stateRoot, "team-folders", team.ProjectID), 0o700); err != nil {
		t.Fatal(err)
	}
	agent := crewTeamRegisteredAgent{
		ID:      "team-agent-11111111-2222-4333-8444-555555555551",
		OwnerID: "owner-1",
		Kind:    "app",
		InTeam:  true,
		Rule:    crewTeamAgentRule{ChatShare: crewChatShareLive},
	}
	key := team.ProjectID + "\x00" + agent.ID
	crewTeamChatLineCache.Delete(key)
	t.Cleanup(func() { crewTeamChatLineCache.Delete(key) })

	dir, err := crewOfflineWritableDirectory(team.ProjectID, agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	b := crewOfflineBinding{Provider: "agentworks", Session: "product-backup-tail-1", Attachment: "conversation-backup-tail-1"}

	now := time.Now().UTC().Truncate(time.Second)
	var chunksData [][]byte
	testSecret := "tok-alpha-987654321"
	for c := range 6 {
		var buf bytes.Buffer
		for i := range 6 {
			at := now.Add(-time.Duration(6-c)*time.Hour + time.Duration(i)*time.Minute)
			msg := fmt.Sprintf("chunk-%d-msg-%d %s", c, i, strings.Repeat("x", 180))
			if c == 5 && i == 5 {
				msg = "latest reply with Bearer " + testSecret
			}
			buf.Write(formatOfflineAppTurnRow(t, at, llmtypes.ChatMessageTypeHuman, "ask "+msg))
			buf.Write(formatOfflineAppTurnRow(t, at.Add(5*time.Second), llmtypes.ChatMessageTypeAI, "reply "+msg))
		}
		chunksData = append(chunksData, buf.Bytes())
	}
	h := writeOfflineAppJournalChunks(t, dir, b, chunksData)

	// Delete the oldest 3 chunks from disk: the tail reader must skip them without reading or hashing.
	store := filepath.Join(dir, "chunks")
	for i := range 3 {
		if err := os.Remove(chunkPath(store, h.Batches[i].Chunks[0].ID)); err != nil {
			t.Fatal(err)
		}
	}

	got, older, err := crewTeamSyncedChatBackupTail(team, agent, 5)
	if err != nil {
		t.Fatalf("crewTeamSyncedChatBackupTail failed: %v", err)
	}
	if !older || !got.trimmed {
		t.Fatalf("expected older=true and trimmed=true, got older=%t trimmed=%t", older, got.trimmed)
	}
	if len(got.lines) != 5 {
		t.Fatalf("expected 5 newest lines, got %d", len(got.lines))
	}
	last := got.lines[len(got.lines)-1].Text
	if strings.Contains(last, testSecret) {
		t.Fatalf("expected secret in tail line to be redacted, got %q", last)
	}
	if !strings.Contains(last, "latest reply") {
		t.Fatalf("expected newest message in tail, got %q", last)
	}
	if _, cached := crewTeamChatLineCache.Load(key); cached {
		t.Fatal("chat-backup one-shot read must not pin entry in crewTeamChatLineCache")
	}
}

func TestCrewTeamSyncedChatDigestWindowStopsEarlyExpandsAndBypassesCache(t *testing.T) {
	stateRoot := t.TempDir()
	t.Setenv("AGENTWORKS_STATE_ROOT", stateRoot)
	origSteps := crewTeamChatDigestTailSteps
	crewTeamChatDigestTailSteps = []int64{3072, 12288, crewTeamChatReadLimit}
	t.Cleanup(func() { crewTeamChatDigestTailSteps = origSteps })

	team := crewTeam{
		RegistryVersion: 1,
		ProjectID:       "11111111-2222-4333-8444-555555555552",
		OwnerID:         "owner-1",
		On:              true,
	}
	if err := os.MkdirAll(filepath.Join(stateRoot, "team-folders", team.ProjectID), 0o700); err != nil {
		t.Fatal(err)
	}
	agent := crewTeamRegisteredAgent{
		ID:      "team-agent-11111111-2222-4333-8444-555555555552",
		OwnerID: "owner-1",
		Kind:    "app",
		InTeam:  true,
		Rule:    crewTeamAgentRule{ChatShare: crewChatShareLive},
	}
	key := team.ProjectID + "\x00" + agent.ID
	crewTeamChatLineCache.Delete(key)
	t.Cleanup(func() { crewTeamChatLineCache.Delete(key) })

	dir, err := crewOfflineWritableDirectory(team.ProjectID, agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	b := crewOfflineBinding{Provider: "agentworks", Session: "product-digest-win-1", Attachment: "conversation-digest-win-1"}

	now := time.Now().UTC().Truncate(time.Second)
	var chunksData [][]byte
	// Chunks 0..3: 48h..30h old (outside 24h window).
	for c := range 4 {
		var buf bytes.Buffer
		for i := range 5 {
			at := now.Add(-time.Duration(48-c*4)*time.Hour + time.Duration(i)*time.Minute)
			pad := strings.Repeat("o", 220)
			buf.Write(formatOfflineAppTurnRow(t, at, llmtypes.ChatMessageTypeHuman, fmt.Sprintf("old-%d-%d %s", c, i, pad)))
			buf.Write(formatOfflineAppTurnRow(t, at.Add(5*time.Second), llmtypes.ChatMessageTypeAI, fmt.Sprintf("old-reply-%d-%d %s", c, i, pad)))
		}
		chunksData = append(chunksData, buf.Bytes())
	}
	testSecret := "tok-beta-123456789"
	// Chunk 4: 26h old (just before 24h window boundary) + 3h old (inside window).
	var chunk4 bytes.Buffer
	chunk4.Write(formatOfflineAppTurnRow(t, now.Add(-26*time.Hour), llmtypes.ChatMessageTypeHuman, "boundary-before "+strings.Repeat("b", 200)))
	chunk4.Write(formatOfflineAppTurnRow(t, now.Add(-26*time.Hour+5*time.Second), llmtypes.ChatMessageTypeAI, "boundary-before-reply"))
	chunk4.Write(formatOfflineAppTurnRow(t, now.Add(-3*time.Hour), llmtypes.ChatMessageTypeHuman, "in-window-1 "+strings.Repeat("n", 200)))
	chunk4.Write(formatOfflineAppTurnRow(t, now.Add(-3*time.Hour+5*time.Second), llmtypes.ChatMessageTypeAI, "in-window-1-reply API_KEY="+testSecret))
	chunksData = append(chunksData, chunk4.Bytes())
	// Chunk 5: 1h old (inside window).
	var chunk5 bytes.Buffer
	chunk5.Write(formatOfflineAppTurnRow(t, now.Add(-1*time.Hour), llmtypes.ChatMessageTypeHuman, "in-window-2 "+strings.Repeat("r", 200)))
	chunk5.Write(formatOfflineAppTurnRow(t, now.Add(-1*time.Hour+5*time.Second), llmtypes.ChatMessageTypeAI, "in-window-2-reply"))
	chunksData = append(chunksData, chunk5.Bytes())

	h := writeOfflineAppJournalChunks(t, dir, b, chunksData)

	// Remove chunks 0 and 1 so any attempt to read the whole history fails the test.
	store := filepath.Join(dir, "chunks")
	for i := range 2 {
		if err := os.Remove(chunkPath(store, h.Batches[i].Chunks[0].ID)); err != nil {
			t.Fatal(err)
		}
	}

	w := crewTeamChatWindow{since: now.Add(-24 * time.Hour), until: now.Add(time.Minute)}
	chat, err := crewTeamSyncedChatDigestWindow(team, agent, w, crewTeamTurnRangeMax)
	if err != nil {
		t.Fatalf("crewTeamSyncedChatDigestWindow failed: %v", err)
	}
	if len(chat.lines) != 0 {
		t.Fatalf("expected digest window read to skip building lines, got %d lines", len(chat.lines))
	}
	views, err := crewTeamChatRange(chat.turns, -crewTeamTurnRangeMax, crewTeamTurnRangeMax, w)
	if err != nil {
		t.Fatalf("crewTeamChatRange failed: %v", err)
	}
	if len(views) != 2 {
		t.Fatalf("expected 2 in-window turns, got %d: %+v", len(views), views)
	}
	if !strings.Contains(views[0].Asked, "in-window-1") || !strings.Contains(views[1].Asked, "in-window-2") {
		t.Fatalf("unexpected turns in window: %+v", views)
	}
	if strings.Contains(views[0].Reply, testSecret) {
		t.Fatalf("expected secret in digest turn reply to be redacted, got %q", views[0].Reply)
	}
	if _, cached := crewTeamChatLineCache.Load(key); cached {
		t.Fatal("digest one-shot read must not pin entry in crewTeamChatLineCache")
	}
}

func TestCrewTeamSyncedChatTailReusesWarmCacheReadOnly(t *testing.T) {
	stateRoot := t.TempDir()
	t.Setenv("AGENTWORKS_STATE_ROOT", stateRoot)
	team := crewTeam{
		RegistryVersion: 1,
		ProjectID:       "11111111-2222-4333-8444-555555555553",
		OwnerID:         "owner-1",
		On:              true,
	}
	if err := os.MkdirAll(filepath.Join(stateRoot, "team-folders", team.ProjectID), 0o700); err != nil {
		t.Fatal(err)
	}
	agent := crewTeamRegisteredAgent{
		ID:      "team-agent-11111111-2222-4333-8444-555555555553",
		OwnerID: "owner-1",
		Kind:    "app",
		InTeam:  true,
		Rule:    crewTeamAgentRule{ChatShare: crewChatShareLive},
	}
	key := team.ProjectID + "\x00" + agent.ID
	t.Cleanup(func() { crewTeamChatLineCache.Delete(key) })

	dir, err := crewOfflineWritableDirectory(team.ProjectID, agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	b := crewOfflineBinding{Provider: "agentworks", Session: "product-warm-1", Attachment: "conversation-warm-1"}
	now := time.Now().UTC().Truncate(time.Second)
	h := writeOfflineAppJournalChunks(t, dir, b, [][]byte{
		formatOfflineAppTurnRow(t, now, llmtypes.ChatMessageTypeHuman, "hello"),
	})
	// Delete the chunk so only a warm cache hit can succeed.
	if err := os.Remove(chunkPath(filepath.Join(dir, "chunks"), h.Batches[0].Chunks[0].ID)); err != nil {
		t.Fatal(err)
	}
	origUsed := now.Add(-5 * time.Minute)
	crewTeamChatLineCache.Store(key, crewTeamChatLines{
		binding:  b,
		revision: h.Revision,
		lines: []chatHistoryLine{
			{Line: 1, Role: "user", Text: "l1"},
			{Line: 2, Role: "assistant", Text: "l2"},
			{Line: 3, Role: "user", Text: "l3"},
		},
		turns: []crewTeamChatTurn{{start: 0, end: 2, asked: "hello", reply: "world", at: now}},
		used:  origUsed,
	})

	backup, older, err := crewTeamSyncedChatBackupTail(team, agent, 2)
	if err != nil || !older || len(backup.lines) != 2 {
		t.Fatalf("expected warm backup tail reuse (older=true, len=2), got older=%t len=%d err=%v", older, len(backup.lines), err)
	}
	digest, err := crewTeamSyncedChatDigestWindow(team, agent, crewTeamChatWindow{since: now.Add(-time.Hour)}, 10)
	if err != nil || len(digest.turns) != 1 {
		t.Fatalf("expected warm digest reuse (turns=1), got turns=%d err=%v", len(digest.turns), err)
	}
	searched, err := crewTeamSyncedChatSearchWindow(team, agent, crewTeamChatWindow{since: now.Add(-time.Hour)}, true)
	if err != nil || len(searched.turns) != 1 || len(searched.lines) != 3 {
		t.Fatalf("expected warm search reuse (turns=1, lines=3), got turns=%d lines=%d err=%v", len(searched.turns), len(searched.lines), err)
	}
	stored, _ := crewTeamChatLineCache.Load(key)
	if !stored.(crewTeamChatLines).used.Equal(origUsed) {
		t.Fatalf("expected warm cache used timestamp to stay unchanged (%v), got %v", origUsed, stored.(crewTeamChatLines).used)
	}
}

func TestCrewTeamSyncedChatSearchWindowStopsEarlyRedactsInWindowAndBypassesCache(t *testing.T) {
	stateRoot := t.TempDir()
	t.Setenv("AGENTWORKS_STATE_ROOT", stateRoot)
	origSteps := crewTeamChatSearchTailSteps
	crewTeamChatSearchTailSteps = []int64{3072, 12288, 32768}
	t.Cleanup(func() { crewTeamChatSearchTailSteps = origSteps })

	team := crewTeam{
		RegistryVersion: 1,
		ProjectID:       "11111111-2222-4333-8444-555555555554",
		OwnerID:         "owner-1",
		On:              true,
	}
	if err := os.MkdirAll(filepath.Join(stateRoot, "team-folders", team.ProjectID), 0o700); err != nil {
		t.Fatal(err)
	}
	agent := crewTeamRegisteredAgent{
		ID:      "team-agent-11111111-2222-4333-8444-555555555554",
		OwnerID: "owner-1",
		Kind:    "app",
		InTeam:  true,
		Rule:    crewTeamAgentRule{ChatShare: crewChatShareLive},
	}
	key := team.ProjectID + "\x00" + agent.ID
	crewTeamChatLineCache.Delete(key)
	t.Cleanup(func() { crewTeamChatLineCache.Delete(key) })

	dir, err := crewOfflineWritableDirectory(team.ProjectID, agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	b := crewOfflineBinding{Provider: "agentworks", Session: "product-search-win-1", Attachment: "conversation-search-win-1"}

	now := time.Now().UTC().Truncate(time.Second)
	var chunksData [][]byte
	// Chunks 0..3: 14d..10d old (outside 7d window).
	for c := range 4 {
		var buf bytes.Buffer
		for i := range 5 {
			at := now.Add(-time.Duration(14-c)*24*time.Hour + time.Duration(i)*time.Minute)
			pad := strings.Repeat("o", 220)
			buf.Write(formatOfflineAppTurnRow(t, at, llmtypes.ChatMessageTypeHuman, fmt.Sprintf("stale-needle-%d-%d %s", c, i, pad)))
			buf.Write(formatOfflineAppTurnRow(t, at.Add(5*time.Second), llmtypes.ChatMessageTypeAI, fmt.Sprintf("stale-reply-%d-%d %s", c, i, pad)))
		}
		chunksData = append(chunksData, buf.Bytes())
	}
	testSecret := "sk-live-secret-9876543210abcdef"
	// Chunk 4: 9d old (before 7d window boundary) + 2d old (inside 7d window).
	var chunk4 bytes.Buffer
	chunk4.Write(formatOfflineAppTurnRow(t, now.Add(-9*24*time.Hour), llmtypes.ChatMessageTypeHuman, "boundary-before "+strings.Repeat("b", 200)))
	chunk4.Write(formatOfflineAppTurnRow(t, now.Add(-9*24*time.Hour+5*time.Second), llmtypes.ChatMessageTypeAI, "boundary-before-reply"))
	chunk4.Write(formatOfflineAppTurnRow(t, now.Add(-2*24*time.Hour), llmtypes.ChatMessageTypeHuman, "recent-needle-1 "+strings.Repeat("n", 200)))
	chunk4.Write(formatOfflineAppTurnRow(t, now.Add(-2*24*time.Hour+5*time.Second), llmtypes.ChatMessageTypeAI, "recent-needle-1-reply API_KEY="+testSecret))
	chunksData = append(chunksData, chunk4.Bytes())
	// Chunk 5: 2h old (inside 7d window).
	var chunk5 bytes.Buffer
	chunk5.Write(formatOfflineAppTurnRow(t, now.Add(-2*time.Hour), llmtypes.ChatMessageTypeHuman, "recent-needle-2 "+strings.Repeat("r", 200)))
	chunk5.Write(formatOfflineAppTurnRow(t, now.Add(-2*time.Hour+5*time.Second), llmtypes.ChatMessageTypeAI, "recent-needle-2-reply"))
	chunksData = append(chunksData, chunk5.Bytes())

	h := writeOfflineAppJournalChunks(t, dir, b, chunksData)

	// Delete chunks 0 and 1 so any attempt to assemble the full transcript fails immediately.
	store := filepath.Join(dir, "chunks")
	for i := range 2 {
		if err := os.Remove(chunkPath(store, h.Batches[i].Chunks[0].ID)); err != nil {
			t.Fatal(err)
		}
	}

	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	w := crewTeamChatWindow{since: now.Add(-7 * 24 * time.Hour), until: now.Add(time.Minute)}

	// 1. Whole-chat search (needLines=true): skips old chunks, matches in-window turns, redacts secrets, bypasses cache.
	chat, err := crewTeamSyncedChatSearchWindow(team, agent, w, true)
	if err != nil {
		t.Fatalf("crewTeamSyncedChatSearchWindow(needLines=true) failed: %v", err)
	}
	res, err := crewTeamChatSearch(chat.lines, chat.turns, "recent-needle", false, w)
	if err != nil {
		t.Fatalf("crewTeamChatSearch failed: %v", err)
	}
	if len(res.Matches) != 2 {
		t.Fatalf("expected 2 in-window matches, got %d: %+v", len(res.Matches), res.Matches)
	}
	secretRes, err := crewTeamChatSearch(chat.lines, chat.turns, testSecret, false, w)
	if err != nil {
		t.Fatalf("secret search failed: %v", err)
	}
	if len(secretRes.Matches) != 0 {
		t.Fatalf("expected secret in search window lines to be redacted, got %+v", secretRes.Matches)
	}
	if _, cached := crewTeamChatLineCache.Load(key); cached {
		t.Fatal("search window read must not pin entry in crewTeamChatLineCache")
	}
	logOut := logBuf.String()
	if !strings.Contains(logOut, "mode=search_window") || !strings.Contains(logOut, "cached=false") || strings.Contains(logOut, "chunks_skipped=0 ") {
		t.Fatalf("expected search_window build log with skipped chunks and cached=false, got: %s", logOut)
	}

	// 2. Browse / summaries-only search (needLines=false): skips building lines and bypasses cache.
	browseChat, err := crewTeamSyncedChatSearchWindow(team, agent, w, false)
	if err != nil {
		t.Fatalf("crewTeamSyncedChatSearchWindow(needLines=false) failed: %v", err)
	}
	if len(browseChat.lines) != 0 {
		t.Fatalf("expected needLines=false to skip building lines, got %d", len(browseChat.lines))
	}
	if _, cached := crewTeamChatLineCache.Load(key); cached {
		t.Fatal("browse search window read must not pin entry in crewTeamChatLineCache")
	}
}
