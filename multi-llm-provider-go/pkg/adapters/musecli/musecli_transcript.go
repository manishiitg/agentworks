package musecli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// museXDGDataHome mirrors the CLI: $XDG_DATA_HOME, else ~/.local/share.
func museXDGDataHome() string {
	if dir := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".local", "share")
}

// museSessionLogPath resolves
// $XDG_DATA_HOME/muse/sessions/YYYY/MM/DD/<sessionID>/session.jsonl.
// The date segment is the run date, so it is globbed, not assumed.
func museSessionLogPath(sessionID string, accountDataHome ...string) string {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" || strings.ContainsAny(sessionID, `/\`) {
		return ""
	}
	base := museXDGDataHome()
	if len(accountDataHome) > 0 && accountDataHome[0] != "" {
		base = accountDataHome[0]
	}
	if base == "" {
		return ""
	}
	matches, err := filepath.Glob(filepath.Join(base, "muse", "sessions", "*", "*", "*", sessionID, "session.jsonl"))
	if err != nil || len(matches) == 0 {
		return ""
	}
	sort.Strings(matches)
	return matches[0]
}

func museLogString(m map[string]any, path ...string) string {
	var cur any = m
	for _, key := range path {
		next, ok := cur.(map[string]any)
		if !ok {
			return ""
		}
		cur, ok = next[key]
		if !ok {
			return ""
		}
	}
	s, _ := cur.(string)
	return s
}

func museLogInt(m map[string]any, path ...string) int {
	var cur any = m
	for _, key := range path {
		next, ok := cur.(map[string]any)
		if !ok {
			return 0
		}
		cur, ok = next[key]
		if !ok {
			return 0
		}
	}
	switch n := cur.(type) {
	case float64:
		return int(n)
	case int:
		return n
	}
	return 0
}

func museLogBool(m map[string]any, path ...string) bool {
	var cur any = m
	for _, key := range path {
		next, ok := cur.(map[string]any)
		if !ok {
			return false
		}
		cur, ok = next[key]
		if !ok {
			return false
		}
	}
	b, _ := cur.(bool)
	return b
}

// readMuseTranscriptUsage sums goal_usage_attribution quantities for one run
// (all runs when runID is empty). Best-effort: unparseable rows are skipped,
// and ok=false when no reported row matched. Field paths verified against
// muse 1.1.1 session.jsonl; magnitudes on a paid model are still TBD.
func readMuseTranscriptUsage(logPath, runID string) (llmtypes.Usage, bool) {
	var usage llmtypes.Usage
	matched := false
	raw, err := os.ReadFile(logPath)
	if err != nil {
		return usage, false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			continue
		}
		payload, _ := rec["payload"].(map[string]any)
		if payload == nil || museLogString(payload, "kind") != "run" {
			continue
		}
		event, _ := payload["event"].(map[string]any)
		if event == nil || museLogString(event, "kind") != "goal_usage_attribution" {
			continue
		}
		if runID != "" {
			ownerRun := museLogString(event, "record", "owner", "run_id")
			payloadRun := museLogString(payload, "run_id")
			if ownerRun != runID && payloadRun != runID {
				continue
			}
		}
		record, _ := event["record"].(map[string]any)
		if record == nil {
			continue
		}
		quantity, _ := record["quantity"].(map[string]any)
		if quantity == nil || !museLogBool(quantity, "reported") {
			continue
		}
		if runID != "" {
			if sequence, _ := rec["sequence"].(float64); sequence > 0 && !museMarkUsageReported(logPath, int64(sequence)) {
				continue // a retained-turn read already reported this row: the first reporter wins
			}
		}
		matched = true
		usage.InputTokens += museLogInt(quantity, "input_tokens")
		usage.OutputTokens += museLogInt(quantity, "output_tokens")
		cache := museLogInt(quantity, "cached_tokens")
		if usage.CacheTokens != nil {
			cache += *usage.CacheTokens
		}
		if cache > 0 {
			usage.CacheTokens = &cache
		}
		if r := museLogInt(quantity, "reasoning_tokens"); r > 0 {
			n := r
			if usage.ReasoningTokens != nil {
				n += *usage.ReasoningTokens
			}
			usage.ReasoningTokens = &n
		}
	}
	usage.TotalTokens = usage.InputTokens + usage.OutputTokens
	return usage, matched
}

// readMuseTranscriptModel returns the actual model id recorded by Muse for
// runID in session.jsonl (model_completed, then run_model, falling back to
// session_metadata.model_id when no run-level model event is present).
func readMuseTranscriptModel(logPath, runID string) string {
	raw, err := os.ReadFile(logPath)
	if err != nil {
		return ""
	}
	var runModel, sessionModel string
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !strings.Contains(line, `"model_completed"`) &&
			!strings.Contains(line, `"run_model"`) &&
			!strings.Contains(line, `"session_metadata"`) {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			continue
		}
		payload, _ := rec["payload"].(map[string]any)
		if payload == nil {
			continue
		}
		if m := strings.TrimSpace(museLogString(payload, "payload", "session_metadata", "model_id")); m != "" {
			sessionModel = m
		}
		if m := strings.TrimSpace(museLogString(payload, "record", "command", "session_metadata", "model_id")); m != "" {
			sessionModel = m
		}
		if museLogString(payload, "kind") != "run" {
			continue
		}
		event, _ := payload["event"].(map[string]any)
		if event == nil {
			continue
		}
		payloadRun := museLogString(payload, "run_id")
		switch museLogString(event, "kind") {
		case "model_completed":
			if runID != "" && payloadRun != runID {
				continue
			}
			if m := strings.TrimSpace(museLogString(event, "model")); m != "" {
				runModel = m
			}
		case "run_model":
			recordRun := museLogString(event, "record", "run_stream", "id")
			if runID != "" && payloadRun != runID && recordRun != runID {
				continue
			}
			if m := strings.TrimSpace(museLogString(event, "record", "model_id")); m != "" {
				runModel = m
			}
		}
	}
	if runModel != "" {
		return runModel
	}
	return sessionModel
}

func museIntPtr(v int) *int { return &v }

// museAttachEffectiveModel stamps the actual model Muse served onto
// GenerationInfo.Additional so downstream usage accounting records the real
// model even when the model is unpriced or token usage is absent.
func museAttachEffectiveModel(gi *llmtypes.GenerationInfo, model string) {
	if gi == nil {
		return
	}
	model = strings.TrimSpace(model)
	if model == "" {
		return
	}
	if gi.Additional == nil {
		gi.Additional = map[string]any{}
	}
	gi.Additional["provider"] = "muse-cli"
	gi.Additional["cost_model_id"] = model
	gi.Additional["muse_effective_model"] = model
}

// museAttachTurnCost maps sidecar usage onto GenerationInfo and attaches the
// shadow USD estimate through the model rate card. Proven 2026-09-10 against
// live goal_usage_attribution rows: input_tokens is the total prompt-side
// footprint INCLUDING cached_tokens (a warm turn's cached count ~= the prior
// turn's input), so the cache bucket is marked included to avoid
// double-charging it as fresh input. Never fails: zero rates or missing
// usage just leave the estimate off.
func museAttachTurnCost(gi *llmtypes.GenerationInfo, model string, usage *llmtypes.Usage) {
	if gi == nil || usage == nil {
		return
	}
	if gi.Additional == nil {
		gi.Additional = map[string]any{}
	}
	gi.Additional["provider"] = "muse-cli"
	if usage.InputTokens > 0 {
		gi.InputTokens = museIntPtr(usage.InputTokens)
	}
	if usage.OutputTokens > 0 {
		gi.OutputTokens = museIntPtr(usage.OutputTokens)
	}
	if usage.TotalTokens > 0 {
		gi.TotalTokens = museIntPtr(usage.TotalTokens)
	}
	if usage.ReasoningTokens != nil && *usage.ReasoningTokens > 0 {
		r := *usage.ReasoningTokens
		gi.ReasoningTokens = &r
	}
	cache := 0
	if usage.CacheTokens != nil {
		cache = *usage.CacheTokens
	}
	if cache > 0 {
		gi.CachedContentTokens = museIntPtr(cache)
		gi.Additional["cache_read_input_tokens"] = cache
		gi.Additional["prompt_tokens_include_cache"] = true
	}
	model = museConcreteModel(model)
	museAttachEffectiveModel(gi, model)
	if meta, err := GetMuseModelMetadata(model); err == nil && meta != nil {
		if cost := llmtypes.ComputeUSDCostFromMetadata(meta, gi); cost > 0 {
			gi.Additional["cost_usd_estimated"] = cost
			gi.Additional["cost_model_id"] = meta.ModelID
		}
	}
}

type museTranscriptCacheKey struct {
	logPath      string
	runID        string
	includeTools bool
}

type museTranscriptReadStats struct {
	mode         string // "unchanged", "incremental", "full"
	reason       string // "unchanged", "grew", "cold", "truncated", "rotated", "rewritten"
	fileBytes    int64
	bytesRead    int64
	bytesSkipped int64
	linesTotal   int
	linesParsed  int
	messages     int
}

type museTranscriptReaderState struct {
	fileInfo       os.FileInfo
	modTime        time.Time
	offset         int64
	tailSig        []byte // up to 64 bytes immediately preceding offset to detect in-place rewrites
	messages       []llmtypes.MessageContent
	seen           map[string]bool
	ended          map[string]bool
	starts         map[string]time.Time
	lastUsed       time.Time
	lastIncLog     time.Time
	loggedIncFirst bool
}

const (
	museTranscriptCacheMaxEntries   = 16
	museTranscriptCacheIdleTTL      = 10 * time.Minute
	museTranscriptTailSigBytes      = 64
	museTranscriptIncLogInterval    = 60 * time.Second
	museTranscriptSlowFullRead      = 100 * time.Millisecond
	museTranscriptCursorLogInterval = 5 * time.Minute
)

var (
	museTranscriptCacheMu           sync.Mutex
	museTranscriptCache             = map[museTranscriptCacheKey]*museTranscriptReaderState{}
	museTranscriptLastLoggedEntries = -1
	museTranscriptLastLoggedBucket  = -1
	museTranscriptLastCursorLog     time.Time

	museMarkerCommandIntake = []byte(`"runtime.command_intake.received"`)
	museMarkerUserIntent    = []byte(`"runtime.user_intent.accepted"`)
	museMarkerAssistantMsg  = []byte(`"assistant_message_committed"`)
)

func museApproxMessageBytes(msgs []llmtypes.MessageContent) int {
	total := len(msgs) * 64
	for _, m := range msgs {
		for _, p := range m.Parts {
			switch c := p.(type) {
			case llmtypes.TextContent:
				total += len(c.Text)
			case *llmtypes.TextContent:
				if c != nil {
					total += len(c.Text)
				}
			case llmtypes.ToolCall:
				if c.FunctionCall != nil {
					total += len(c.FunctionCall.Name) + len(c.FunctionCall.Arguments)
				}
			case llmtypes.ToolCallResponse:
				total += len(c.Content)
			}
		}
	}
	return total
}

// museShouldLogRead logs a full read only when slow (>= museTranscriptSlowFullRead)
// or not a first read (fallback reasons: rotated/truncated/rewritten), while keeping
// incremental reads rate-limited (#7048).
func museShouldLogRead(mode, reason string, elapsed time.Duration, bytesRead int64, linesParsed int, prevLogged bool, sinceLastIncLog time.Duration) bool {
	switch mode {
	case "full":
		return reason != "cold" || elapsed >= museTranscriptSlowFullRead
	case "incremental":
		return bytesRead > 0 && (linesParsed > 0 || !prevLogged || sinceLastIncLog >= museTranscriptIncLogInterval)
	default:
		return false
	}
}

func museLogCursorStateLocked(now time.Time) {
	entries := len(museTranscriptCache)
	approxBytes := 0
	for k, st := range museTranscriptCache {
		approxBytes += len(k.logPath) + len(st.tailSig) + museApproxMessageBytes(st.messages) + (len(st.seen)+len(st.ended)+len(st.starts))*64
	}
	bucket := approxBytes / (64 * 1024)
	if entries == museTranscriptLastLoggedEntries && bucket == museTranscriptLastLoggedBucket {
		return
	}
	if !museTranscriptLastCursorLog.IsZero() && now.Sub(museTranscriptLastCursorLog) < museTranscriptCursorLogInterval {
		return
	}
	museTranscriptLastLoggedEntries = entries
	museTranscriptLastLoggedBucket = bucket
	museTranscriptLastCursorLog = now
	log.Printf("[MUSE_TRANSCRIPT] event=cursor_state entries=%d approx_bytes=%d", entries, approxBytes)
}

func museSweepIdleTranscriptStatesLocked(now time.Time) {
	evicted := false
	for k, st := range museTranscriptCache {
		if now.Sub(st.lastUsed) >= museTranscriptCacheIdleTTL {
			delete(museTranscriptCache, k)
			evicted = true
		}
	}
	if evicted {
		museLogCursorStateLocked(now)
	}
}

// ReleaseNativeTranscriptCursor drops any incremental cursor state held for
// logPath once its observer or turn finishes so memory does not grow with history (#6831).
func ReleaseNativeTranscriptCursor(logPath string) {
	logPath = strings.TrimSpace(logPath)
	if logPath == "" {
		return
	}
	museTranscriptCacheMu.Lock()
	defer museTranscriptCacheMu.Unlock()
	removed := false
	for k := range museTranscriptCache {
		if k.logPath == logPath {
			delete(museTranscriptCache, k)
			removed = true
		}
	}
	if removed {
		museLogCursorStateLocked(time.Now())
	}
}

func museLineNeedsMessageParse(line []byte, includeTools bool) bool {
	if includeTools {
		return true
	}
	return bytes.Contains(line, museMarkerCommandIntake) ||
		bytes.Contains(line, museMarkerUserIntent) ||
		bytes.Contains(line, museMarkerAssistantMsg)
}

func museParseTranscriptMessageLine(
	rawLine []byte,
	runID string,
	includeTools bool,
	out *[]llmtypes.MessageContent,
	seen, ended map[string]bool,
	starts map[string]time.Time,
) bool {
	trimmed := bytes.TrimSpace(rawLine)
	if len(trimmed) == 0 {
		return false
	}
	if !museLineNeedsMessageParse(trimmed, includeTools) {
		return false
	}
	var rec map[string]any
	if err := json.Unmarshal(trimmed, &rec); err != nil {
		return false
	}
	if pt, _ := rec["payload_type"].(string); pt == "runtime.command_intake.received" {
		if runID != "" && museLogString(rec, "payload", "record", "command_id") != runID {
			return true
		}
		if text := museStripResumeNote(museLogString(rec, "payload", "record", "command", "prompt")); strings.TrimSpace(text) != "" {
			*out = append(*out, llmtypes.MessageContent{
				Role:  llmtypes.ChatMessageTypeHuman,
				Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: text}},
			})
		}
		return true
	}
	// Muse 1.1.1 persistent-TUI follow-ups are recorded as accepted user
	// intents rather than command_intake rows. Keep the first text refill
	// block as the canonical human message; model_messages contains the same
	// text and would otherwise duplicate it during chat-history resync.
	if pt, _ := rec["payload_type"].(string); pt == "runtime.user_intent.accepted" {
		payload, _ := rec["payload"].(map[string]any)
		intentID := museLogString(payload, "intent_id")
		if runID != "" && intentID != runID {
			return true
		}
		if blocks, _ := payload["refill_blocks"].([]any); len(blocks) > 0 {
			if block, _ := blocks[0].(map[string]any); block != nil {
				if text, _ := block["text"].(string); strings.TrimSpace(museStripResumeNote(text)) != "" {
					text = museStripResumeNote(text)
					*out = append(*out, llmtypes.MessageContent{
						Role:  llmtypes.ChatMessageTypeHuman,
						Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: text}},
					})
				}
			}
		}
		return true
	}
	if includeTools {
		for _, chunk := range museTranscriptLineToChunks(string(trimmed), seen, ended, starts) {
			if chunk.Type == llmtypes.StreamChunkTypeToolCallStart {
				*out = append(*out, llmtypes.MessageContent{Role: llmtypes.ChatMessageTypeAI, Parts: []llmtypes.ContentPart{llmtypes.ToolCall{ID: chunk.ToolCallID, Type: "function", FunctionCall: &llmtypes.FunctionCall{Name: chunk.ToolName, Arguments: chunk.ToolArgs}}}})
			}
			if chunk.Type == llmtypes.StreamChunkTypeToolCallEnd {
				*out = append(*out, llmtypes.MessageContent{Role: llmtypes.ChatMessageTypeTool, Parts: []llmtypes.ContentPart{llmtypes.ToolCallResponse{ToolCallID: chunk.ToolCallID, Content: chunk.ToolResult}}})
			}
		}
	}
	payload, _ := rec["payload"].(map[string]any)
	if payload == nil || museLogString(payload, "kind") != "run" {
		return true
	}
	if runID != "" && museLogString(payload, "run_id") != runID {
		return true
	}
	event, _ := payload["event"].(map[string]any)
	if event == nil || museLogString(event, "kind") != "assistant_message_committed" {
		return true
	}
	if text := museLogString(event, "text"); strings.TrimSpace(text) != "" {
		*out = append(*out, llmtypes.MessageContent{
			Role:  llmtypes.ChatMessageTypeAI,
			Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: text}},
		})
	}
	return true
}

func museCloneBoolMap(src map[string]bool) map[string]bool {
	dst := make(map[string]bool, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func museCloneTimeMap(src map[string]time.Time) map[string]time.Time {
	dst := make(map[string]time.Time, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func museReadTailSig(f *os.File, offset int64) []byte {
	if offset <= 0 {
		return nil
	}
	n := int64(museTranscriptTailSigBytes)
	if offset < n {
		n = offset
	}
	buf := make([]byte, n)
	got, err := f.ReadAt(buf, offset-n)
	if err != nil && err != io.EOF {
		return nil
	}
	return buf[:got]
}

func museTailSigMatches(f *os.File, offset int64, want []byte) bool {
	if len(want) == 0 {
		return offset == 0
	}
	if offset < int64(len(want)) {
		return false
	}
	var buf [museTranscriptTailSigBytes]byte
	got, err := f.ReadAt(buf[:len(want)], offset-int64(len(want)))
	if (err != nil && err != io.EOF) || got != len(want) {
		return false
	}
	return bytes.Equal(buf[:got], want)
}

func museEvictOldestTranscriptStateLocked() {
	for len(museTranscriptCache) >= museTranscriptCacheMaxEntries {
		var oldestKey museTranscriptCacheKey
		var oldestTime time.Time
		first := true
		for k, st := range museTranscriptCache {
			if first || st.lastUsed.Before(oldestTime) {
				oldestKey = k
				oldestTime = st.lastUsed
				first = false
			}
		}
		delete(museTranscriptCache, oldestKey)
	}
}

// readMuseTranscriptMessages maps one run's committed prompts and assistant
// texts to message content (file order). System rows, non-run envelopes,
// and empty texts are skipped. ok=false only when the log is unreadable.
// Uses an incremental byte-offset reader per file with automatic full re-read
// fallback on truncation, rotation, or in-place rewrite.
func readMuseTranscriptMessages(logPath, runID string, includeTools ...bool) ([]llmtypes.MessageContent, bool) {
	msgs, ok, _ := readMuseTranscriptMessagesWithStats(logPath, runID, len(includeTools) > 0 && includeTools[0])
	return msgs, ok
}

func readMuseTranscriptMessagesWithStats(logPath, runID string, withTools bool) ([]llmtypes.MessageContent, bool, museTranscriptReadStats) {
	started := time.Now()
	f, err := os.Open(logPath)
	if err != nil {
		return nil, false, museTranscriptReadStats{}
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, false, museTranscriptReadStats{}
	}
	fileSize := info.Size()
	key := museTranscriptCacheKey{logPath: logPath, runID: runID, includeTools: withTools}

	museTranscriptCacheMu.Lock()
	museSweepIdleTranscriptStatesLocked(started)
	prev := museTranscriptCache[key]
	var (
		startOffset int64
		mode        = "full"
		reason      = "cold"
		baseMsgs    []llmtypes.MessageContent
		seen        map[string]bool
		ended       map[string]bool
		starts      map[string]time.Time
		prevIncLog  time.Time
		prevLogged  bool
	)
	if prev != nil {
		prev.lastUsed = started
		prevIncLog = prev.lastIncLog
		prevLogged = prev.loggedIncFirst
		sameFile := prev.fileInfo != nil && os.SameFile(prev.fileInfo, info)
		if !sameFile {
			reason = "rotated"
		} else if fileSize < prev.offset {
			reason = "truncated"
		} else if fileSize == prev.offset && info.ModTime().Equal(prev.modTime) {
			out := append([]llmtypes.MessageContent(nil), prev.messages...)
			museTranscriptCacheMu.Unlock()
			return out, true, museTranscriptReadStats{
				mode:         "unchanged",
				reason:       "unchanged",
				fileBytes:    fileSize,
				bytesRead:    0,
				bytesSkipped: fileSize,
				messages:     len(out),
			}
		} else if museTailSigMatches(f, prev.offset, prev.tailSig) {
			mode = "incremental"
			reason = "grew"
			startOffset = prev.offset
			baseMsgs = append([]llmtypes.MessageContent(nil), prev.messages...)
			if withTools {
				seen = museCloneBoolMap(prev.seen)
				ended = museCloneBoolMap(prev.ended)
				starts = museCloneTimeMap(prev.starts)
			}
		} else {
			reason = "rewritten"
		}
	}
	museTranscriptCacheMu.Unlock()

	if withTools && seen == nil {
		seen = map[string]bool{}
		ended = map[string]bool{}
		starts = map[string]time.Time{}
	}

	if startOffset > 0 {
		if _, err := f.Seek(startOffset, io.SeekStart); err != nil {
			// Fallback to full read if seek fails unexpectedly.
			startOffset = 0
			mode = "full"
			reason = "seek_failed"
			baseMsgs = nil
			if withTools {
				seen, ended, starts = map[string]bool{}, map[string]bool{}, map[string]time.Time{}
			}
		}
	}

	reader := bufio.NewReaderSize(f, 32*1024)
	committedOffset := startOffset
	var bytesRead int64
	linesTotal := 0
	linesParsed := 0
	var trailingPartial []byte

	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			bytesRead += int64(len(line))
			if line[len(line)-1] == '\n' {
				committedOffset += int64(len(line))
				linesTotal++
				if museParseTranscriptMessageLine(line, runID, withTools, &baseMsgs, seen, ended, starts) {
					linesParsed++
				}
			} else {
				// Unterminated trailing line: leave committedOffset before it so the
				// next poll re-reads once Muse completes the line with '\n'.
				trailingPartial = line
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return nil, false, museTranscriptReadStats{}
		}
	}

	newTailSig := museReadTailSig(f, committedOffset)
	out := append([]llmtypes.MessageContent(nil), baseMsgs...)
	if len(trailingPartial) > 0 {
		linesTotal++
		var tailSeen, tailEnded map[string]bool
		var tailStarts map[string]time.Time
		if withTools {
			tailSeen = museCloneBoolMap(seen)
			tailEnded = museCloneBoolMap(ended)
			tailStarts = museCloneTimeMap(starts)
		}
		if museParseTranscriptMessageLine(trailingPartial, runID, withTools, &out, tailSeen, tailEnded, tailStarts) {
			linesParsed++
		}
	}

	stats := museTranscriptReadStats{
		mode:         mode,
		reason:       reason,
		fileBytes:    fileSize,
		bytesRead:    bytesRead,
		bytesSkipped: startOffset,
		linesTotal:   linesTotal,
		linesParsed:  linesParsed,
		messages:     len(out),
	}

	now := time.Now()
	elapsed := now.Sub(started)
	shouldLog := museShouldLogRead(mode, reason, elapsed, bytesRead, linesParsed, prevLogged, now.Sub(prevIncLog))
	if shouldLog {
		log.Printf(
			"[MUSE_TRANSCRIPT] event=read mode=%s reason=%s file_bytes=%d bytes_read=%d bytes_skipped=%d lines_total=%d lines_parsed=%d messages=%d ms=%d",
			stats.mode, stats.reason, stats.fileBytes, stats.bytesRead, stats.bytesSkipped, stats.linesTotal, stats.linesParsed, stats.messages, elapsed.Milliseconds(),
		)
	}

	museTranscriptCacheMu.Lock()
	museSweepIdleTranscriptStatesLocked(now)
	if _, exists := museTranscriptCache[key]; !exists {
		museEvictOldestTranscriptStateLocked()
	}
	nextIncLog := prevIncLog
	nextLogged := prevLogged
	if mode == "incremental" && shouldLog {
		nextIncLog = now
		nextLogged = true
	} else if mode == "full" {
		nextLogged = false
	}
	museTranscriptCache[key] = &museTranscriptReaderState{
		fileInfo:       info,
		modTime:        info.ModTime(),
		offset:         committedOffset,
		tailSig:        newTailSig,
		messages:       baseMsgs,
		seen:           seen,
		ended:          ended,
		starts:         starts,
		lastUsed:       now,
		lastIncLog:     nextIncLog,
		loggedIncFirst: nextLogged,
	}
	museLogCursorStateLocked(now)
	museTranscriptCacheMu.Unlock()

	return out, true, stats
}

// museUsageForTurn resolves the session log and reads one turn's usage.
// Best-effort by design (the cost doc's rule): never fail a turn over
// telemetry. ok=false means "no data", not "zero usage".
func museUsageForTurn(sessionID, runID string, accountDataHome ...string) (llmtypes.Usage, bool) {
	path := museSessionLogPath(sessionID, accountDataHome...)
	if path == "" {
		return llmtypes.Usage{}, false
	}
	return readMuseTranscriptUsage(path, runID)
}

// museModelForTurn resolves the session log and reads the actual model Muse
// ran for runID.
func museModelForTurn(sessionID, runID string, accountDataHome ...string) string {
	path := museSessionLogPath(sessionID, accountDataHome...)
	if path == "" {
		return ""
	}
	return readMuseTranscriptModel(path, runID)
}
