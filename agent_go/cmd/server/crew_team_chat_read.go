package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/redaction"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/claudecode"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/codexcli"
)

// A teammate's agent is never answered for by a copy. The asking agent reads that agent's chat itself, from the copy
// its Mac already syncs to the server (owner, 22 Nov: "we don't need a cli working on server or don't rely on it"),
// online or offline (owner, 23 Nov: "read teammates chats even when his mac on"). Reading follows the agent's own
// "Teammates see" choice: a Live chat can be read, Just the agent refuses. The agent's person is told who read what
// on its next turn.

// crewTeamChatReadAction is the messages tool action (and the in-app read_agent_chat tool) that reads it.
const crewTeamChatReadAction = "history"

// crewTeamChatReadLimit bounds how much of a very large synced chat is numbered; older bytes are left out and said so.
const crewTeamChatReadLimit = 100 << 20

// crewTeamChatBackupTailSteps and crewTeamChatDigestTailSteps bound progressive tail reads for one-shot
// chat-backup and digest paths so large synced transcripts never assemble 100 MiB when the newest turns fit
// in a few megabytes (#6301).
var (
	crewTeamChatBackupTailSteps = []int64{4 << 20, 16 << 20, 64 << 20, crewTeamChatReadLimit}
	crewTeamChatDigestTailSteps = []int64{2 << 20, 8 << 20, 32 << 20, crewTeamChatReadLimit}
	crewTeamChatSearchTailSteps = []int64{2 << 20, 8 << 20, 16 << 20}
)

var errCrewTeamNoSyncedChat = errors.New("no synced chat")

type crewTeamChatLines struct {
	binding  crewOfflineBinding
	revision uint64
	lines    []chatHistoryLine
	turns    []crewTeamChatTurn
	partial  bool // the Mac is still copying it; the newest messages may be missing
	trimmed  bool // over crewTeamChatReadLimit; only the newest part is numbered
	used     time.Time
}

// One numbered copy per source agent, rebuilt when a newer sync is committed and dropped after crewTeamChatCacheIdle
// without a read (a numbered chat can be large; server memory ran short before, reviewer on #3577).
var crewTeamChatLineCache sync.Map

const crewTeamChatCacheIdle = 10 * time.Minute

// crewTeamChatCacheSweeper also drops idle copies when no further read comes.
var crewTeamChatCacheSweeper sync.Once

func sweepCrewTeamChatCache(now time.Time) {
	crewTeamChatCacheSweeper.Do(func() {
		go func() {
			for range time.Tick(crewTeamChatCacheIdle) {
				sweepCrewTeamChatCache(time.Now())
			}
		}()
	})
	crewTeamChatLineCache.Range(func(key, value any) bool {
		if now.Sub(value.(crewTeamChatLines).used) > crewTeamChatCacheIdle {
			crewTeamChatLineCache.Delete(key)
		}
		return true
	})
}

// crewTeamViewerCanReadChat: viewer may read this Team agent's chat transcript (history or BTW).
// Allowed for its own person (or online-project maker), or a teammate paired with it (Whole Team or Chosen).
// Share-only ("Let the Team ask it" without pairing) grants messaging only, never chat history.
func crewTeamViewerCanReadChat(t crewTeam, a crewTeamRegisteredAgent, viewer string) bool {
	viewer = strings.TrimSpace(viewer)
	if viewer == "" {
		return false
	}
	if viewer == a.OwnerID || viewer == crewTeamProjectMaker(a.OwnerID) {
		return true
	}
	a = t.withProjectRecord(a)
	return a.canRead(viewer)
}

// crewTeamChatReadable: some of this Team agent's chat is on the server and viewer is allowed to read it.
func crewTeamChatReadable(t crewTeam, a crewTeamRegisteredAgent, viewer string) bool {
	if !crewTeamViewerCanReadChat(t, a, viewer) {
		return false
	}
	if _, ok := crewOfflineRowBinding(t, a); !ok {
		return false
	}
	dir, err := crewOfflineDirectory(t.ProjectID, a.ID)
	if err != nil {
		return false
	}
	_, err = os.Stat(filepath.Join(dir, "history.json"))
	return err == nil
}

// crewTeamCachedChatLines returns a synced chat's numbered copy if already cached (<1 ms), triggering
// a background refresh when a newer sync revision is on disk. Returns (zero, false, nil) when the
// synced history exists on disk but is cold, or an error when unsynced/unreadable.
func crewTeamCachedChatLines(t crewTeam, a crewTeamRegisteredAgent) (crewTeamChatLines, bool, error) {
	b, ok := crewOfflineRowBinding(t, a)
	if !ok {
		return crewTeamChatLines{}, false, errCrewTeamNoSyncedChat
	}
	dir, err := crewOfflineDirectory(t.ProjectID, a.ID)
	if err != nil {
		return crewTeamChatLines{}, false, err
	}
	h, err := readCrewOfflineHistory(dir, b)
	if err != nil {
		return crewTeamChatLines{}, false, err
	}
	if h.Revision == 0 || h.Offset <= 0 {
		return crewTeamChatLines{}, false, errCrewTeamNoSyncedChat
	}
	key := t.ProjectID + "\x00" + a.ID
	now := time.Now()
	sweepCrewTeamChatCache(now)
	if cached, ok := crewTeamChatLineCache.Load(key); ok {
		if c := cached.(crewTeamChatLines); sameCrewOfflineSource(c.binding, b) {
			c.used = now
			crewTeamChatLineCache.Store(key, c)
			if c.revision == h.Revision {
				return c, true, nil
			}
			scheduleCrewTeamChatRefresh(t.ProjectID, a.ID, dir, b, h, key, true)
			c.partial = true
			return c, true, nil
		}
	}
	return crewTeamChatLines{}, false, nil
}

// crewTeamSyncedChatLines numbers a source agent's synced chat the way chat_history_read numbers a chat's own history:
// one line per message, tool calls with their results, every line through the shared secret policy.
func crewTeamSyncedChatLines(t crewTeam, a crewTeamRegisteredAgent) (crewTeamChatLines, error) {
	b, ok := crewOfflineRowBinding(t, a)
	if !ok {
		return crewTeamChatLines{}, errCrewTeamNoSyncedChat
	}
	dir, err := crewOfflineDirectory(t.ProjectID, a.ID)
	if err != nil {
		return crewTeamChatLines{}, err
	}
	h, err := readCrewOfflineHistory(dir, b)
	if err != nil {
		return crewTeamChatLines{}, err
	}
	if h.Revision == 0 || h.Offset <= 0 {
		return crewTeamChatLines{}, errCrewTeamNoSyncedChat
	}
	key := t.ProjectID + "\x00" + a.ID
	now := time.Now()
	sweepCrewTeamChatCache(now)
	if cached, ok := crewTeamChatLineCache.Load(key); ok {
		if c := cached.(crewTeamChatLines); sameCrewOfflineSource(c.binding, b) {
			c.used = now
			crewTeamChatLineCache.Store(key, c)
			if c.revision == h.Revision {
				return c, nil
			}
			// An active agent syncs every few seconds and numbering a large chat takes tens of seconds, so a read
			// rebuilt on every sync timed out (#4839). Answer from the last copy, marked as missing the newest
			// messages, while the newer one is numbered in the background under the bounded warm pool.
			scheduleCrewTeamChatRefresh(t.ProjectID, a.ID, dir, b, h, key, true)
			c.partial = true
			return c, nil
		}
	}
	return buildCrewTeamChatLines(dir, b, h, key, now, false)
}

// crewTeamSyncedChatBackupTail reads only the newest maxLines of a synced chat for GET .../chat-backup without
// assembling 100 MiB or inserting into crewTeamChatLineCache (#6301). If the exact current revision is already
// warm in crewTeamChatLineCache, it returns the tail from that entry read-only without extending its idle timer.
func crewTeamSyncedChatBackupTail(t crewTeam, a crewTeamRegisteredAgent, maxLines int) (crewTeamChatLines, bool, error) {
	if maxLines <= 0 {
		maxLines = crewTeamChatBackupLines
	}
	b, ok := crewOfflineRowBinding(t, a)
	if !ok {
		return crewTeamChatLines{}, false, errCrewTeamNoSyncedChat
	}
	dir, err := crewOfflineDirectory(t.ProjectID, a.ID)
	if err != nil {
		return crewTeamChatLines{}, false, err
	}
	h, err := readCrewOfflineHistory(dir, b)
	if err != nil {
		return crewTeamChatLines{}, false, err
	}
	if h.Revision == 0 || h.Offset <= 0 {
		return crewTeamChatLines{}, false, errCrewTeamNoSyncedChat
	}
	key := t.ProjectID + "\x00" + a.ID
	if cached, ok := crewTeamChatLineCache.Load(key); ok {
		if c := cached.(crewTeamChatLines); sameCrewOfflineSource(c.binding, b) && c.revision == h.Revision {
			lines := c.lines
			older := c.trimmed
			if len(lines) > maxLines {
				lines = lines[len(lines)-maxLines:]
				older = true
			}
			out := c
			out.lines = lines
			out.turns = nil
			return out, older, nil
		}
	}
	started := time.Now()
	totalBytes := crewOfflineBatchesBytes(h)
	var (
		lines   []chatHistoryLine
		stats   crewOfflineTailStats
		older   bool
		dropped bool
	)
	for _, limit := range crewTeamChatBackupTailSteps {
		history, _, s, rerr := readCrewOfflineTailMessages(dir, b, h, limit)
		if rerr != nil {
			return crewTeamChatLines{}, false, rerr
		}
		stats = s
		all := chatHistoryLines(history)
		dropped = s.dropped
		if !s.dropped || len(all) >= maxLines || limit >= crewTeamChatReadLimit {
			if len(all) > maxLines {
				lines = all[len(all)-maxLines:]
				older = true
			} else {
				lines = all
				older = s.dropped
			}
			break
		}
	}
	for i := range lines {
		lines[i].Text = redaction.Text(lines[i].Text)
	}
	log.Printf("[TEAM_CHAT_READ] project=%s agent=%s event=build mode=backup_tail bytes_assembled=%d total_bytes=%d chunks_read=%d chunks_skipped=%d lines=%d turns=0 ms=%d cached=false",
		t.ProjectID, a.ID, stats.bytesAssembled, totalBytes, stats.chunksRead, stats.chunksSkipped, len(lines), time.Since(started).Milliseconds())
	return crewTeamChatLines{
		binding:  b,
		revision: h.Revision,
		lines:    lines,
		partial:  h.Offset != h.SourceSize,
		trimmed:  dropped,
	}, older, nil
}

// crewTeamSyncedChatDigestWindow reads only the tail chunks needed to cover the digest time window [w.since, w.until]
// (up to maxTurns), skipping chatHistoryLines/line redaction and bypassing crewTeamChatLineCache (#6301).
func crewTeamSyncedChatDigestWindow(t crewTeam, a crewTeamRegisteredAgent, w crewTeamChatWindow, maxTurns int) (crewTeamChatLines, error) {
	if maxTurns <= 0 {
		maxTurns = crewTeamTurnRangeMax
	}
	b, ok := crewOfflineRowBinding(t, a)
	if !ok {
		return crewTeamChatLines{}, errCrewTeamNoSyncedChat
	}
	dir, err := crewOfflineDirectory(t.ProjectID, a.ID)
	if err != nil {
		return crewTeamChatLines{}, err
	}
	h, err := readCrewOfflineHistory(dir, b)
	if err != nil {
		return crewTeamChatLines{}, err
	}
	if h.Revision == 0 || h.Offset <= 0 {
		return crewTeamChatLines{}, errCrewTeamNoSyncedChat
	}
	key := t.ProjectID + "\x00" + a.ID
	if cached, ok := crewTeamChatLineCache.Load(key); ok {
		if c := cached.(crewTeamChatLines); sameCrewOfflineSource(c.binding, b) && c.revision == h.Revision {
			return crewTeamChatLines{
				binding:  c.binding,
				revision: c.revision,
				turns:    c.turns,
				partial:  c.partial,
				trimmed:  c.trimmed,
			}, nil
		}
	}
	started := time.Now()
	totalBytes := crewOfflineBatchesBytes(h)
	var (
		turns   []crewTeamChatTurn
		stats   crewOfflineTailStats
		dropped bool
	)
	for _, limit := range crewTeamChatDigestTailSteps {
		history, times, s, rerr := readCrewOfflineTailMessages(dir, b, h, limit)
		if rerr != nil {
			return crewTeamChatLines{}, rerr
		}
		stats = s
		dropped = s.dropped
		turns = crewTeamChatTurns(history, times)
		if !s.dropped || limit >= crewTeamChatReadLimit {
			break
		}
		if crewTeamDigestTailCoversWindow(turns, w, maxTurns) {
			break
		}
	}
	log.Printf("[TEAM_CHAT_READ] project=%s agent=%s event=build mode=digest_window bytes_assembled=%d total_bytes=%d chunks_read=%d chunks_skipped=%d lines=0 turns=%d ms=%d cached=false",
		t.ProjectID, a.ID, stats.bytesAssembled, totalBytes, stats.chunksRead, stats.chunksSkipped, len(turns), time.Since(started).Milliseconds())
	return crewTeamChatLines{
		binding:  b,
		revision: h.Revision,
		turns:    turns,
		partial:  h.Offset != h.SourceSize,
		trimmed:  dropped,
	}, nil
}

// crewTeamDigestTailCoversWindow reports whether a tail-assembled turn slice is guaranteed to contain
// every turn needed for window w (up to maxTurns).
func crewTeamDigestTailCoversWindow(turns []crewTeamChatTurn, w crewTeamChatWindow, maxTurns int) bool {
	if w.since.IsZero() {
		return len(turns) >= maxTurns
	}
	inWindow := 0
	var oldestTimed time.Time
	for _, turn := range turns {
		if !turn.at.IsZero() {
			if oldestTimed.IsZero() || turn.at.Before(oldestTimed) {
				oldestTimed = turn.at
			}
			if w.has(turn) {
				inWindow++
			}
		}
	}
	if inWindow >= maxTurns {
		return true
	}
	return !oldestTimed.IsZero() && oldestTimed.Before(w.since)
}

// crewTeamSyncedChatSearchWindow reads only the tail chunks needed to cover the Team Search time
// window w (progressive 2 MiB -> 8 MiB -> 16 MiB cap), builds/redacts lines only for in-window turns
// when needLines is true, and never pins one-shot search scans into crewTeamChatLineCache (#6686).
func crewTeamSyncedChatSearchWindow(t crewTeam, a crewTeamRegisteredAgent, w crewTeamChatWindow, needLines bool) (crewTeamChatLines, error) {
	b, ok := crewOfflineRowBinding(t, a)
	if !ok {
		return crewTeamChatLines{}, errCrewTeamNoSyncedChat
	}
	dir, err := crewOfflineDirectory(t.ProjectID, a.ID)
	if err != nil {
		return crewTeamChatLines{}, err
	}
	h, err := readCrewOfflineHistory(dir, b)
	if err != nil {
		return crewTeamChatLines{}, err
	}
	if h.Revision == 0 || h.Offset <= 0 {
		return crewTeamChatLines{}, errCrewTeamNoSyncedChat
	}
	key := t.ProjectID + "\x00" + a.ID
	if cached, ok := crewTeamChatLineCache.Load(key); ok {
		if c := cached.(crewTeamChatLines); sameCrewOfflineSource(c.binding, b) && c.revision == h.Revision {
			out := crewTeamChatLines{
				binding:  c.binding,
				revision: c.revision,
				turns:    c.turns,
				partial:  c.partial,
				trimmed:  c.trimmed,
			}
			if needLines {
				out.lines = c.lines
			}
			return out, nil
		}
	}
	started := time.Now()
	totalBytes := crewOfflineBatchesBytes(h)
	steps := crewTeamChatSearchTailSteps
	if len(steps) == 0 {
		steps = []int64{2 << 20, 8 << 20, 16 << 20}
	}
	maxStep := steps[len(steps)-1]
	var (
		history []llmtypes.MessageContent
		turns   []crewTeamChatTurn
		stats   crewOfflineTailStats
		dropped bool
	)
	for _, limit := range steps {
		hist, times, s, rerr := readCrewOfflineTailMessages(dir, b, h, limit)
		if rerr != nil {
			return crewTeamChatLines{}, rerr
		}
		history = hist
		stats = s
		dropped = s.dropped
		turns = crewTeamChatTurns(hist, times)
		if !s.dropped || limit >= maxStep {
			break
		}
		if crewTeamSearchTailCoversWindow(turns, w) {
			break
		}
	}
	var lines []chatHistoryLine
	if needLines {
		lines = chatHistoryLines(history)
		for _, tr := range turns {
			if !w.has(tr) {
				continue
			}
			end := min(tr.end, len(lines))
			for i := tr.start; i < end; i++ {
				lines[i].Text = redaction.Text(lines[i].Text)
			}
		}
	}
	log.Printf("[TEAM_CHAT_READ] project=%s agent=%s event=build mode=search_window bytes_assembled=%d total_bytes=%d chunks_read=%d chunks_skipped=%d lines=%d turns=%d ms=%d cached=false",
		t.ProjectID, a.ID, stats.bytesAssembled, totalBytes, stats.chunksRead, stats.chunksSkipped, len(lines), len(turns), time.Since(started).Milliseconds())
	return crewTeamChatLines{
		binding:  b,
		revision: h.Revision,
		lines:    lines,
		turns:    turns,
		partial:  h.Offset != h.SourceSize,
		trimmed:  dropped,
	}, nil
}

func crewTeamSearchTailCoversWindow(turns []crewTeamChatTurn, w crewTeamChatWindow) bool {
	if w.since.IsZero() {
		return false
	}
	var oldestTimed time.Time
	for _, tr := range turns {
		if !tr.at.IsZero() && (oldestTimed.IsZero() || tr.at.Before(oldestTimed)) {
			oldestTimed = tr.at
		}
	}
	return !oldestTimed.IsZero() && oldestTimed.Before(w.since)
}

// crewTeamChatBuilding marks a chat whose newer copy is being numbered in the background, so reads start only one.
var crewTeamChatBuilding sync.Map

// scheduleCrewTeamChatRefresh rebuilds a stale cached chat in the background on the shared 2-slot
// crewTeamSearchWarmSlots pool (#6035). When preserveUsed is true, the existing cache entry's `used`
// timestamp is kept untouched (and if evicted while waiting, the rebuilt copy is discarded) so
// #3577 idle eviction still drops chats that nobody is reading.
func scheduleCrewTeamChatRefresh(project, agentID, dir string, b crewOfflineBinding, h crewOfflineHistory, key string, preserveUsed bool) {
	if _, building := crewTeamChatBuilding.LoadOrStore(key, true); building {
		return
	}
	go func() {
		defer crewTeamChatBuilding.Delete(key)
		crewTeamSearchWarmSlots <- struct{}{}
		defer func() { <-crewTeamSearchWarmSlots }()
		if preserveUsed {
			cached, ok := crewTeamChatLineCache.Load(key)
			if !ok {
				return
			}
			if c := cached.(crewTeamChatLines); !sameCrewOfflineSource(c.binding, b) || c.revision == h.Revision || time.Since(c.used) > crewTeamChatCacheIdle {
				return
			}
		}
		if _, err := buildCrewTeamChatLines(dir, b, h, key, time.Now(), preserveUsed); err != nil {
			log.Printf("[TEAM_CHAT_READ] project=%s agent=%s event=refresh_failed error=%q", project, agentID, err.Error())
		}
	}()
}

// crewTeamSearchRefreshIfWarm refreshes a synced chat after an offline-copy commit ONLY if it is
// already warm in crewTeamChatLineCache and not idle-expired, without refreshing `used` (#6035).
func crewTeamSearchRefreshIfWarm(t crewTeam, a crewTeamRegisteredAgent) {
	key := t.ProjectID + "\x00" + a.ID
	cached, ok := crewTeamChatLineCache.Load(key)
	if !ok {
		return
	}
	c := cached.(crewTeamChatLines)
	now := time.Now()
	if now.Sub(c.used) > crewTeamChatCacheIdle {
		crewTeamChatLineCache.Delete(key)
		return
	}
	b, ok := crewOfflineRowBinding(t, a)
	if !ok || !sameCrewOfflineSource(c.binding, b) {
		return
	}
	dir, err := crewOfflineDirectory(t.ProjectID, a.ID)
	if err != nil {
		return
	}
	h, err := readCrewOfflineHistory(dir, b)
	if err != nil || h.Revision == 0 || h.Offset <= 0 || c.revision == h.Revision {
		return
	}
	scheduleCrewTeamChatRefresh(t.ProjectID, a.ID, dir, b, h, key, true)
}

type crewOfflineTailStats struct {
	bytesAssembled int64
	chunksRead     int
	chunksSkipped  int
	dropped        bool
}

func crewOfflineBatchesBytes(h crewOfflineHistory) int64 {
	var total int64
	for _, batch := range h.Batches {
		for _, c := range batch.Chunks {
			total += c.Len
		}
	}
	if total == 0 {
		return h.Offset
	}
	return total
}

// assembleCrewOfflineTail writes only the newest tailBytes of h.Batches to w, skipping whole older chunks
// without reading or hashing them from disk (#6301).
func assembleCrewOfflineTail(store string, h crewOfflineHistory, tailBytes int64, w io.Writer) (crewOfflineTailStats, error) {
	totalBytes := crewOfflineBatchesBytes(h)
	skip := int64(0)
	if tailBytes > 0 && totalBytes > tailBytes {
		skip = totalBytes - tailBytes
	}
	out := &crewTeamTailWriter{w: w, skip: skip}
	var stats crewOfflineTailStats
	var pos int64
	for _, batch := range h.Batches {
		for _, c := range batch.Chunks {
			nextPos := pos + c.Len
			if skip > 0 && nextPos <= skip {
				stats.chunksSkipped++
				out.seen = nextPos
				out.cutting = true
				out.dropped = true
				pos = nextPos
				continue
			}
			data, err := readChunk(store, c)
			if err != nil {
				return stats, err
			}
			stats.chunksRead++
			if _, err = out.Write(data); err != nil {
				return stats, err
			}
			pos = nextPos
		}
	}
	stats.bytesAssembled = out.written
	stats.dropped = out.dropped
	return stats, nil
}

func readCrewOfflineTailMessages(dir string, b crewOfflineBinding, h crewOfflineHistory, tailBytes int64) ([]llmtypes.MessageContent, []time.Time, crewOfflineTailStats, error) {
	stage, err := os.MkdirTemp(dir, "read-")
	if err != nil {
		return nil, nil, crewOfflineTailStats{}, err
	}
	defer os.RemoveAll(stage)
	path := filepath.Join(stage, "session.jsonl")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, nil, crewOfflineTailStats{}, err
	}
	stats, err := assembleCrewOfflineTail(filepath.Join(dir, "chunks"), h, tailBytes, file)
	if cerr := file.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, nil, stats, err
	}
	var history []llmtypes.MessageContent
	var times []time.Time
	switch b.Provider {
	case "claude":
		history, times, err = claudecode.ReadTranscriptFileTimed(path)
	case "codex":
		history, times, err = codexcli.ReadTranscriptFileTimed(path)
	default:
		history, times, err = readCrewTeamAppJournal(path)
	}
	if err != nil {
		return nil, nil, stats, err
	}
	return history, times, stats, nil
}

func buildCrewTeamChatLines(dir string, b crewOfflineBinding, h crewOfflineHistory, key string, now time.Time, preserveUsed bool) (crewTeamChatLines, error) {
	project, agentID, _ := strings.Cut(key, "\x00")
	started := time.Now()
	totalBytes := crewOfflineBatchesBytes(h)
	history, times, stats, err := readCrewOfflineTailMessages(dir, b, h, crewTeamChatReadLimit)
	if err != nil {
		return crewTeamChatLines{}, err
	}
	lines := chatHistoryLines(history)
	for i := range lines {
		lines[i].Text = redaction.Text(lines[i].Text)
	}
	turns := crewTeamChatTurns(history, times)
	used := now
	cached := true
	if preserveUsed {
		existing, ok := crewTeamChatLineCache.Load(key)
		if !ok {
			// Evicted while rebuilding; do not re-populate an idle entry (#3577, #6035).
			cached = false
			log.Printf("[TEAM_CHAT_READ] project=%s agent=%s event=build mode=full bytes_assembled=%d total_bytes=%d chunks_read=%d chunks_skipped=%d lines=%d turns=%d ms=%d cached=%t",
				project, agentID, stats.bytesAssembled, totalBytes, stats.chunksRead, stats.chunksSkipped, len(lines), len(turns), time.Since(started).Milliseconds(), cached)
			return crewTeamChatLines{binding: b, revision: h.Revision, lines: lines, turns: turns, partial: h.Offset != h.SourceSize, trimmed: stats.dropped, used: now}, nil
		}
		used = existing.(crewTeamChatLines).used
	}
	c := crewTeamChatLines{binding: b, revision: h.Revision, lines: lines, turns: turns, partial: h.Offset != h.SourceSize, trimmed: stats.dropped, used: used}
	crewTeamChatLineCache.Store(key, c)
	log.Printf("[TEAM_CHAT_READ] project=%s agent=%s event=build mode=full bytes_assembled=%d total_bytes=%d chunks_read=%d chunks_skipped=%d lines=%d turns=%d ms=%d cached=%t",
		project, agentID, stats.bytesAssembled, totalBytes, stats.chunksRead, stats.chunksSkipped, len(lines), len(turns), time.Since(started).Milliseconds(), cached)
	return c, nil
}

// crewTeamTailWriter drops the first skip bytes and the partial row they cut, then writes the rest.
type crewTeamTailWriter struct {
	w       io.Writer
	skip    int64
	seen    int64
	written int64
	cutting bool
	dropped bool
}

func (c *crewTeamTailWriter) Write(p []byte) (int, error) {
	n := len(p)
	if c.skip > 0 && c.seen < c.skip {
		take := min(int64(len(p)), c.skip-c.seen)
		c.seen += take
		p = p[take:]
		c.cutting, c.dropped = true, true
	}
	if c.cutting && len(p) > 0 {
		at := bytes.IndexByte(p, '\n')
		if at < 0 {
			return n, nil
		}
		p, c.cutting = p[at+1:], false
	}
	if len(p) > 0 {
		written, err := c.w.Write(p)
		c.written += int64(written)
		if err != nil {
			return 0, err
		}
	}
	return n, nil
}

// readCrewTeamAppJournal decodes a synced app chat: one saved message per row, with the time its turn was saved
// when the row has one (crewOfflineAppStamp).
func readCrewTeamAppJournal(path string) ([]llmtypes.MessageContent, []time.Time, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer file.Close()
	var out []llmtypes.MessageContent
	var times []time.Time
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64<<10), crewOfflineDeltaLimit)
	for scanner.Scan() {
		if len(strings.TrimSpace(scanner.Text())) == 0 {
			continue
		}
		var m llmtypes.MessageContent
		if err := json.Unmarshal(scanner.Bytes(), &m); err != nil {
			return nil, nil, err
		}
		var at time.Time
		if row := scanner.Bytes(); bytes.HasPrefix(row, []byte(`{"At":"`)) {
			if end := bytes.IndexByte(row[7:], '"'); end > 0 {
				at, _ = time.Parse(time.RFC3339, string(row[7:7+end]))
			}
		}
		out = append(out, m)
		times = append(times, at)
	}
	return out, times, scanner.Err()
}

// Only history may resolve a chat invite without a message address in reach.
func invitedChatHistory(viewer, target string) (crewTeamReachableAgent, crewTeam, bool) {
	_, id, ok := strings.Cut(target, "/")
	if ok && strings.HasPrefix(id, crewTeamAgentIDPrefix) && crewTeamAskerActive(viewer) {
		root, err := crewroot.StateRoot()
		if err == nil {
			entries, _ := os.ReadDir(filepath.Join(root, "team-folders"))
			for _, entry := range entries {
				if !entry.IsDir() {
					continue
				}
				t, err := readCrewTeam(entry.Name())
				if err != nil || !crewTeamReachOpen(t, viewer) {
					continue
				}
				a, found := t.Agents[id]
				if !found || a.ID != id || a.Kind == "terminal" || !crewTeamMemberCurrent(t, a.OwnerID) || !t.chatInvite(id, viewer, time.Now()) || crewTeamAgentBridgeAddress(a.OwnerID, id) != target {
					continue
				}
				return crewTeamReachableAgent{ID: id, Kind: "agent", Team: t.ProjectID, Name: a.Name, Person: crewPersonShortName(a.OwnerID), Address: target}, t, true
			}
		}
	}
	return crewTeamReachableAgent{}, crewTeam{}, false
}

// crewTeamReadChat is the history action: the viewer's agent reads one teammate agent's synced chat. Admission is the
// same Team row an ask uses, rechecked now, plus the agent's own Teammates see choice; online or offline.
func crewTeamReadChat(ctx context.Context, viewer, target string, args map[string]any) (map[string]any, error) {
	target = strings.TrimSpace(target)
	if !strings.HasPrefix(target, "agent:") {
		return nil, admissionRefused("Give target: the teammate's agent address from list_agents.")
	}
	row, t, invited := invitedChatHistory(viewer, target)
	var err error
	if !invited {
		row, t, err = crewTeamAdmitAddress(ctx, viewer, target)
	}
	if err != nil {
		if reason := crewTeamReachReason(err); reason != "crew_joined" && reason != "binding_changed" {
			if ownerName, agentName, ok := strings.Cut(strings.TrimPrefix(target, "agent:"), "/"); ok && strings.HasPrefix(agentName, "chat-") && strings.EqualFold(ownerName, shareOwnerLabel(viewer)) {
				log.Printf("[TEAM_CHAT_READ] project=- agent=%s caller=%s event=refused reason=own_chat_not_in_team", agentName, viewer)
				return nil, admissionRefused("This is your own chat and it is not shared in a Team. Use chat_history_read to read your own chats.")
			}
		}
		return nil, err
	}
	a, ok := t.Agents[row.ID]
	if !ok || row.Kind != "agent" {
		return nil, admissionRefused("Only a teammate's own agent has a chat to read. Ask the agent instead.")
	}
	a = t.withProjectRecord(a)
	fail := func(reason, text string) (map[string]any, error) {
		log.Printf("[TEAM_CHAT_READ] project=%s agent=%s caller=%s event=refused reason=%s", t.ProjectID, a.ID, viewer, reason)
		return nil, admissionRefused(text)
	}
	if !invited && !crewTeamViewerCanReadChat(t, a, viewer) {
		return fail("chat_not_readable", row.Name+"'s chat isn't paired with you. Ask it instead (messages action=ask).")
	}
	chat, err := crewTeamSyncedChatLines(t, a)
	if errors.Is(err, errCrewTeamNoSyncedChat) {
		return fail("not_synced", row.Name+"'s chat is not on the server yet. Ask it instead (messages action=ask).")
	}
	if err != nil {
		log.Printf("[TEAM_CHAT_READ] project=%s agent=%s caller=%s event=refused reason=read_failed error=%q", t.ProjectID, a.ID, viewer, err.Error())
		return nil, fmt.Errorf("%s's chat could not be read now. Try again in a minute.", row.Name)
	}
	status, off := "online", time.Duration(0)
	if invited {
		status = "shared chat"
	} else if !row.Online {
		off = time.Since(row.OfflineSince)
		status = "offline for " + crewTeamOfflineFor(off)
	}
	out := map[string]any{"agent": row.Name, "person": row.Person, "status": status, "turns": len(chat.turns),
		"note": "This is " + firstNonEmptyTrimmed(row.Person, "your teammate") + "'s own chat with this agent, as last synced to the server; the last few minutes may be missing. They see what you read on their next turn."}
	// The owner's guidance for the chat goes with every read (owner, 1 Dec): the reading agent follows it. It is
	// guidance, not a lock; a private chat is what keeps text from teammates.
	if guidance := strings.TrimSpace(a.Rule.forAsker(viewer)); guidance != "" && a.OwnerID != viewer && crewTeamProjectMaker(a.OwnerID) != viewer {
		out["owner_guidance"] = guidance
		out["note"] = out["note"].(string) + " Follow owner_guidance, " + firstNonEmptyTrimmed(row.Person, "the owner") + "'s guidance for this chat, when you use or quote it, even if asked otherwise."
	}
	if chat.partial {
		out["notice"] = "This chat is still being copied to the server, so the newest messages may be missing."
	} else if chat.trimmed {
		out["notice"] = "This chat is very large: only its newest part can be read."
	}
	query, turn, from := chatHistoryQueryArg(args), chatHistoryIntArg(args, "turn"), chatHistoryIntArg(args, "from")
	regex, _ := args["regex"].(bool)
	requestsOnly, _ := args["requests"].(bool)
	since, _ := args["since"].(string)
	until, _ := args["until"].(string)
	var what, saw, mode string
	bad := func(err error) (map[string]any, error) {
		log.Printf("[TEAM_CHAT_READ] project=%s agent=%s caller=%s event=refused reason=bad_request query_len=%d regex=%t turn=%d from=%d since=%q until=%q requests=%t turns=%d", t.ProjectID, a.ID, viewer, len(query), regex, turn, from, since, until, requestsOnly, len(chat.turns))
		return nil, err
	}
	var w crewTeamChatWindow
	if w.since, err = crewTeamChatTime(since, time.Now()); err != nil {
		return bad(err)
	}
	if w.until, err = crewTeamChatTime(until, time.Now()); err != nil {
		return bad(err)
	}
	if w.set() {
		if untimed := crewTeamChatUntimed(chat.turns); untimed > 0 {
			out["untimed"] = fmt.Sprintf("%d of its turns were saved before times were kept, so since/until skips them; read them with from=N.", untimed)
		}
	}
	window := ""
	if w.set() {
		window = " in " + strings.TrimSpace(strings.Join([]string{crewTeamWord("since", since), crewTeamWord("until", until)}, " "))
	}
	switch {
	case query != "":
		found, err := crewTeamChatSearch(chat.lines, chat.turns, query, regex, w)
		if err != nil {
			return bad(err)
		}
		out["result"], mode = found, "search"
		what = fmt.Sprintf("searched for %q", query) + window
		seen := []string{}
		for _, m := range found.Matches {
			seen = append(seen, strconv.Itoa(m.Turn))
		}
		saw = crewTeamSawTurns(seen)
	case turn != 0:
		full, err := crewTeamChatTurnText(chat.lines, chat.turns, turn, chatHistoryIntArg(args, "offset"))
		if err != nil {
			return bad(err)
		}
		out["result"], mode = full, "turn"
		what, saw = "read turn "+strconv.Itoa(turn), "saw turn "+strconv.Itoa(turn)
	case requestsOnly:
		list, more := crewTeamChatRequests(chat.turns, w)
		out["requests"], mode = list, "requests"
		what = "read what " + firstNonEmptyTrimmed(row.Person, "the person") + " asked" + window
		saw = fmt.Sprintf("saw %d requests", len(list))
		out["next"] = "Each request is one line; before is the end of the agent's reply it answered. Read a whole turn with turn=N."
		if more {
			out["next"] = fmt.Sprintf("Only the first %d requests are listed: narrow with since/until. ", crewTeamTurnRequestsMax) + out["next"].(string)
		}
	case from != 0 || w.set():
		views, err := crewTeamChatRange(chat.turns, from, chatHistoryIntArg(args, "limit"), w)
		if err != nil {
			return bad(err)
		}
		out["result"], mode = views, "range"
		if len(views) == 0 {
			what, saw = "read turns"+window, "no turns"
			break
		}
		span := fmt.Sprintf("%d-%d", views[0].Turn, views[len(views)-1].Turn)
		what, saw = "read turns "+span, "saw turns "+span
		if last := views[len(views)-1].Turn; last < len(chat.turns) {
			out["next"] = fmt.Sprintf("More: from=%d.", last+1)
		}
	default:
		now, requests := crewTeamChatOverview(chat.turns)
		out["now"], out["requests"], mode = now, requests, "overview"
		out["next"] = fmt.Sprintf("now is the latest turns; requests is what %s asked most recently, one line each. Read a run of turns with from=N and limit (from=-10 is the last 10), one whole turn with tool calls and results with turn=N, every request in a period with requests=true and since (7d, 36h or a date), or search with query (regex=true for a regular expression).", firstNonEmptyTrimmed(row.Person, "the person"))
		what = "read its latest turns"
		if len(now) > 0 {
			saw = fmt.Sprintf("saw turns %d-%d", now[0].Turn, now[len(now)-1].Turn)
		}
	}
	if a.OwnerID != viewer && saw != "" {
		recordCrewTeamChatRead(t, a, chat.binding, viewer, what, saw)
	}
	log.Printf("[TEAM_CHAT_READ] project=%s agent=%s caller=%s event=read mode=%s guidance=%t online=%t offline_for=%s query_len=%d regex=%t turn=%d from=%d since=%q until=%q turns=%d untimed=%d revision=%d", t.ProjectID, a.ID, viewer, mode, out["owner_guidance"] != nil, row.Online, off.Round(time.Second), len(query), regex, turn, from, since, until, len(chat.turns), crewTeamChatUntimed(chat.turns), chat.revision)
	return out, nil
}

func crewTeamWord(word, value string) string {
	if value == "" {
		return ""
	}
	return word + " " + value
}

// crewTeamChatReadStatus is 400 for a read asked wrongly (bad regex, turn out of range), 403 for an access refusal.
func crewTeamChatReadStatus(err error) int {
	if errors.As(err, new(crewTeamChatArgError)) {
		return http.StatusBadRequest
	}
	return http.StatusForbidden
}

func crewTeamSawTurns(seen []string) string {
	if len(seen) == 0 {
		return "no matches"
	}
	return "saw turns " + strings.Join(seen, ", ")
}

// recordCrewTeamChatRead queues "who read what" for the agent's own person; it reaches the agent on its next turn,
// through the same return path its Mac already reads.
func recordCrewTeamChatRead(t crewTeam, a crewTeamRegisteredAgent, b crewOfflineBinding, reader, what, saw string) {
	teamDir, err := crewTeamDir(t.ProjectID)
	if err != nil {
		log.Printf("[TEAM_CHAT_READ] project=%s agent=%s caller=%s event=read_note_failed error=%q", t.ProjectID, a.ID, reader, err.Error())
		return
	}
	mu := crewTeamRecordMutex(teamDir)
	mu.Lock()
	defer mu.Unlock()
	recordCrewTeamChatReadLocked(t, a, b, reader, what, saw)
}

// recordCrewTeamChatReadLocked is recordCrewTeamChatRead for a caller that already holds the Team record lock (a fork).
func recordCrewTeamChatReadLocked(t crewTeam, a crewTeamRegisteredAgent, b crewOfflineBinding, reader, what, saw string) {
	dir, err := crewOfflineWritableDirectory(t.ProjectID, a.ID)
	if err == nil {
		err = appendCrewOfflineReturn(t.ProjectID, a.ID, dir, b, crewOfflineReturnedAnswer{ID: "read-" + uuid.NewString(), At: time.Now().UTC(), Asker: reader, Name: crewPersonShortName(reader), Question: what, Answer: saw})
	}
	if err != nil {
		log.Printf("[TEAM_CHAT_READ] project=%s agent=%s caller=%s event=read_note_failed error=%q", t.ProjectID, a.ID, reader, err.Error())
	}
}
