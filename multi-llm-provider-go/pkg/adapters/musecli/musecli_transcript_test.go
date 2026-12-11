package musecli

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// Synthetic fixture mirroring muse 1.1.1 shapes (usage magnitudes are
// invented; the envelope/field paths are real). Covers: intake prompt,
// assistant commit, same-run + foreign-run usage rows, an unrelated row,
// and a malformed line.
const museSampleSessionJSONL = `{"payload_type":"runtime.command_intake.received","payload":{"kind":"command_intake","record":{"kind":"received","command_id":"run-r1","command":{"prompt":"hello"}}}}
{"payload_type":"runtime.session","payload":{"kind":"run","run_id":"run-r1","event":{"kind":"assistant_message_committed","message_id":"m1","text":"hi there"}}}
{"payload_type":"runtime.session","payload":{"kind":"run","run_id":"run-r1","event":{"kind":"goal_usage_attribution","record":{"usage_family":"provider","quantity":{"unit":"tokens","reported":true,"input_tokens":11,"output_tokens":7,"cached_tokens":3,"reasoning_tokens":0},"owner":{"run_id":"run-r1"}}}}}
{"payload_type":"runtime.session","payload":{"kind":"run","run_id":"run-r2","event":{"kind":"goal_usage_attribution","record":{"usage_family":"provider","quantity":{"unit":"tokens","reported":true,"input_tokens":99,"output_tokens":99,"cached_tokens":0,"reasoning_tokens":0},"owner":{"run_id":"run-r2"}}}}}
{"payload_type":"session.end","payload":{"kind":"session_end"}}
not-json
`

func writeMuseSampleLog(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, []byte(museSampleSessionJSONL), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	return path
}

func TestReadMuseTranscriptUsageFiltersRun(t *testing.T) {
	usage, ok := readMuseTranscriptUsage(writeMuseSampleLog(t), "run-r1")
	if !ok {
		t.Fatal("want ok=true for matching run")
	}
	if usage.InputTokens != 11 || usage.OutputTokens != 7 || usage.TotalTokens != 18 {
		t.Fatalf("usage = %+v, want 11/7/18", usage)
	}
	if usage.CacheTokens == nil || *usage.CacheTokens != 3 {
		t.Fatalf("cache = %+v, want 3", usage.CacheTokens)
	}
	if usage.ReasoningTokens != nil {
		t.Fatalf("reasoning = %v, want nil for zero", *usage.ReasoningTokens)
	}
	if _, ok := readMuseTranscriptUsage(writeMuseSampleLog(t), "run-unknown"); ok {
		t.Fatal("want ok=false when no row matches")
	}
}

func TestReadMuseTranscriptMessagesInOrder(t *testing.T) {
	msgs, ok := readMuseTranscriptMessages(writeMuseSampleLog(t), "run-r1")
	if !ok {
		t.Fatal("want ok=true for readable log")
	}
	if len(msgs) != 2 {
		t.Fatalf("messages = %d, want human+assistant", len(msgs))
	}
	if msgs[0].Role != llmtypes.ChatMessageTypeHuman || msgs[1].Role != llmtypes.ChatMessageTypeAI {
		t.Fatalf("roles = %q/%q, want human/ai", msgs[0].Role, msgs[1].Role)
	}
	if text := messageText(msgs[1]); !strings.Contains(text, "hi there") {
		t.Fatalf("assistant text = %q", text)
	}
	if _, ok := readMuseTranscriptMessages(filepath.Join(t.TempDir(), "missing.jsonl"), "run-r1"); ok {
		t.Fatal("want ok=false for unreadable log")
	}
}

func TestReadMuseTranscriptMessagesAcceptsPersistentUserIntent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	content := `{"payload_type":"runtime.user_intent.accepted","payload":{"intent_id":"run-live","model_messages":[{"content":[{"kind":"text","text":"duplicate copy"}]}],"refill_blocks":[{"kind":"text","text":"follow up from chat"}]}}` + "\n" +
		`{"payload_type":"runtime.session","payload":{"kind":"run","run_id":"run-live","event":{"kind":"assistant_message_committed","text":"retained answer"}}}` + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	messages, ok := readMuseTranscriptMessages(path, "run-live")
	if !ok || len(messages) != 2 {
		t.Fatalf("messages = %+v, ok=%v; want one human and one assistant", messages, ok)
	}
	if got := messageText(messages[0]); got != "follow up from chat" {
		t.Fatalf("human text = %q", got)
	}
	if got := messageText(messages[1]); got != "retained answer" {
		t.Fatalf("assistant text = %q", got)
	}
}

func messageText(m llmtypes.MessageContent) string {
	var b strings.Builder
	for _, part := range m.Parts {
		switch c := part.(type) {
		case llmtypes.TextContent:
			b.WriteString(c.Text)
		case *llmtypes.TextContent:
			if c != nil {
				b.WriteString(c.Text)
			}
		}
	}
	return b.String()
}

// #6831: incremental byte-offset reads skip previously scanned bytes and pre-filter
// streaming delta lines without json.Unmarshal, while handling partial trailing lines cleanly.
func TestReadMuseTranscriptMessagesIncrementalAppendAndPrefilter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	initial := `{"payload_type":"runtime.command_intake.received","payload":{"record":{"command_id":"r1","command":{"prompt":"hello"}}}}` + "\n" +
		`{"payload_type":"runtime.session","payload":{"kind":"run","run_id":"r1","event":{"kind":"text_delta","text":"chunk-1"}}}` + "\n"
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	msgs, ok, st := readMuseTranscriptMessagesWithStats(path, "", false)
	if !ok || len(msgs) != 1 || messageText(msgs[0]) != "hello" {
		t.Fatalf("initial read = (%+v, %v), want 1 human msg", msgs, ok)
	}
	if st.mode != "full" || st.reason != "cold" || st.linesTotal != 2 || st.linesParsed != 1 {
		t.Fatalf("initial stats = %+v, want full/cold linesTotal=2 linesParsed=1", st)
	}

	// Unchanged poll reads zero bytes.
	msgs, ok, st = readMuseTranscriptMessagesWithStats(path, "", false)
	if !ok || len(msgs) != 1 || st.mode != "unchanged" || st.bytesRead != 0 || st.bytesSkipped != int64(len(initial)) {
		t.Fatalf("unchanged read = (len=%d, ok=%v, stats=%+v)", len(msgs), ok, st)
	}

	// Append streaming deltas + an incomplete trailing assistant line (no newline yet).
	delta := `{"payload_type":"runtime.session","payload":{"kind":"run","run_id":"r1","event":{"kind":"text_delta","text":"chunk-2"}}}` + "\n"
	partialPrefix := `{"payload_type":"runtime.session","payload":{"kind":"run","run_id":"r1","event":{"kind":"assistant_message_committed",`
	partialSuffix := `"text":"final answer"}}}` + "\n"
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(delta + partialPrefix); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()

	msgs, ok, st = readMuseTranscriptMessagesWithStats(path, "", false)
	if !ok || len(msgs) != 1 {
		t.Fatalf("delta+partial read = (%+v, %v), want still 1 msg", msgs, ok)
	}
	if st.mode != "incremental" || st.bytesSkipped != int64(len(initial)) || st.bytesRead != int64(len(delta)+len(partialPrefix)) {
		t.Fatalf("delta+partial stats = %+v, want incremental skipping %d bytes", st, len(initial))
	}

	// Complete the partial trailing line: reader re-reads from before partialPrefix and emits it once.
	f, err = os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(partialSuffix); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()

	msgs, ok, st = readMuseTranscriptMessagesWithStats(path, "", false)
	if !ok || len(msgs) != 2 || messageText(msgs[1]) != "final answer" {
		t.Fatalf("completed read = (%+v, %v), want 2 msgs with final answer", msgs, ok)
	}
	if st.mode != "incremental" || st.bytesSkipped != int64(len(initial)+len(delta)) || st.linesParsed != 1 {
		t.Fatalf("completed stats = %+v, want incremental skipping %d bytes linesParsed=1", st, len(initial)+len(delta))
	}
}

// #6831: truncation, file rotation (new inode), and in-place larger rewrites fall back cleanly to a full re-read.
func TestReadMuseTranscriptMessagesTruncationAndRotationFallback(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	v1 := `{"payload_type":"runtime.command_intake.received","payload":{"record":{"command_id":"r1","command":{"prompt":"first prompt with padding"}}}}` + "\n" +
		`{"payload_type":"runtime.session","payload":{"kind":"run","run_id":"r1","event":{"kind":"assistant_message_committed","text":"first answer with padding"}}}` + "\n"
	if err := os.WriteFile(path, []byte(v1), 0o600); err != nil {
		t.Fatal(err)
	}
	msgs, ok, _ := readMuseTranscriptMessagesWithStats(path, "", false)
	if !ok || len(msgs) != 2 {
		t.Fatalf("v1 read = (%+v, %v), want 2", msgs, ok)
	}

	// 1. Truncation to a shorter file triggers full re-read with reason=truncated.
	v2 := `{"payload_type":"runtime.command_intake.received","payload":{"record":{"command_id":"r2","command":{"prompt":"short"}}}}` + "\n"
	if err := os.WriteFile(path, []byte(v2), 0o600); err != nil {
		t.Fatal(err)
	}
	msgs, ok, st := readMuseTranscriptMessagesWithStats(path, "", false)
	if !ok || len(msgs) != 1 || messageText(msgs[0]) != "short" {
		t.Fatalf("truncated read = (%+v, %v), want [short]", msgs, ok)
	}
	if st.mode != "full" || st.reason != "truncated" {
		t.Fatalf("truncated stats = %+v, want full/truncated", st)
	}

	// 2. In-place overwrite to a larger file (same inode, changed bytes before offset) triggers reason=rewritten.
	v3 := `{"payload_type":"runtime.command_intake.received","payload":{"record":{"command_id":"r3","command":{"prompt":"rewritten prompt much longer than v2"}}}}` + "\n"
	if err := os.WriteFile(path, []byte(v3), 0o600); err != nil {
		t.Fatal(err)
	}
	msgs, ok, st = readMuseTranscriptMessagesWithStats(path, "", false)
	if !ok || len(msgs) != 1 || messageText(msgs[0]) != "rewritten prompt much longer than v2" {
		t.Fatalf("rewritten read = (%+v, %v)", msgs, ok)
	}
	if st.mode != "full" || st.reason != "rewritten" {
		t.Fatalf("rewritten stats = %+v, want full/rewritten", st)
	}

	// 3. File rotation (atomic rename of a new file with new inode, larger than v3) triggers reason=rotated.
	tmp := filepath.Join(dir, "session.jsonl.new")
	v4 := `{"payload_type":"runtime.command_intake.received","payload":{"record":{"command_id":"r4","command":{"prompt":"rotated prompt even longer than rewritten v3"}}}}` + "\n" +
		`{"payload_type":"runtime.session","payload":{"kind":"run","run_id":"r4","event":{"kind":"assistant_message_committed","text":"rotated reply"}}}` + "\n"
	if err := os.WriteFile(tmp, []byte(v4), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
	msgs, ok, st = readMuseTranscriptMessagesWithStats(path, "", false)
	if !ok || len(msgs) != 2 || messageText(msgs[0]) != "rotated prompt even longer than rewritten v3" || messageText(msgs[1]) != "rotated reply" {
		t.Fatalf("rotated read = (%+v, %v)", msgs, ok)
	}
	if st.mode != "full" || st.reason != "rotated" {
		t.Fatalf("rotated stats = %+v, want full/rotated", st)
	}
}

// #6831 follow-up: cursor state drops on ReleaseNativeTranscriptCursor, sweeps
// after idle TTL, and stays capped at museTranscriptCacheMaxEntries (16).
func TestMuseTranscriptCursorReleaseIdleSweepAndCap(t *testing.T) {
	museTranscriptCacheMu.Lock()
	museTranscriptCache = map[museTranscriptCacheKey]*museTranscriptReaderState{}
	museTranscriptLastLoggedEntries = -1
	museTranscriptLastLoggedBucket = -1
	museTranscriptLastCursorLog = time.Time{}
	museTranscriptCacheMu.Unlock()

	dir := t.TempDir()
	line := `{"payload_type":"runtime.command_intake.received","payload":{"record":{"command_id":"r1","command":{"prompt":"hi"}}}}` + "\n"
	paths := make([]string, museTranscriptCacheMaxEntries+4)
	for i := range paths {
		p := filepath.Join(dir, "s-"+string(rune('a'+i))+".jsonl")
		if err := os.WriteFile(p, []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
		paths[i] = p
		if _, ok := readMuseTranscriptMessages(p, ""); !ok {
			t.Fatalf("read %s failed", p)
		}
	}

	museTranscriptCacheMu.Lock()
	count := len(museTranscriptCache)
	museTranscriptCacheMu.Unlock()
	if count > museTranscriptCacheMaxEntries {
		t.Fatalf("cache entries = %d, want <= %d", count, museTranscriptCacheMaxEntries)
	}

	// ReleaseNativeTranscriptCursor immediately drops the target path.
	target := paths[len(paths)-1]
	ReleaseNativeTranscriptCursor(target)
	museTranscriptCacheMu.Lock()
	_, stillPresent := museTranscriptCache[museTranscriptCacheKey{logPath: target}]
	museTranscriptCacheMu.Unlock()
	if stillPresent {
		t.Fatalf("expected %s to be dropped by ReleaseNativeTranscriptCursor", target)
	}

	// Idle sweep drops entries older than museTranscriptCacheIdleTTL.
	idlePath := paths[len(paths)-2]
	museTranscriptCacheMu.Lock()
	if st, ok := museTranscriptCache[museTranscriptCacheKey{logPath: idlePath}]; ok {
		st.lastUsed = time.Now().Add(-museTranscriptCacheIdleTTL - time.Second)
	}
	museSweepIdleTranscriptStatesLocked(time.Now())
	_, idleStillPresent := museTranscriptCache[museTranscriptCacheKey{logPath: idlePath}]
	museTranscriptCacheMu.Unlock()
	if idleStillPresent {
		t.Fatalf("expected idle entry %s to be swept", idlePath)
	}
}

// #7048: fast cold first reads stay quiet; slow cold reads and non-first
// fallback full reads (rotated/truncated/rewritten) are logged.
func TestMuseTranscriptReadLoggingPolicy(t *testing.T) {
	if museShouldLogRead("full", "cold", 15*time.Millisecond, 1024, 2, false, 0) {
		t.Fatal("fast cold full read should not log")
	}
	if !museShouldLogRead("full", "cold", museTranscriptSlowFullRead, 9<<20, 100, false, 0) {
		t.Fatal("slow cold full read should log")
	}
	for _, reason := range []string{"rotated", "truncated", "rewritten"} {
		if !museShouldLogRead("full", reason, 5*time.Millisecond, 1024, 1, false, 0) {
			t.Fatalf("non-first full read reason=%s should log", reason)
		}
	}
	if museShouldLogRead("unchanged", "unchanged", time.Millisecond, 0, 0, true, 0) {
		t.Fatal("unchanged read should not log")
	}
}

// #7048: rapid cursor cache churn emits at most one cursor_state line per interval.
func TestMuseTranscriptCursorStateRateLimited(t *testing.T) {
	museTranscriptCacheMu.Lock()
	museTranscriptCache = map[museTranscriptCacheKey]*museTranscriptReaderState{}
	museTranscriptLastLoggedEntries = -1
	museTranscriptLastLoggedBucket = -1
	museTranscriptLastCursorLog = time.Time{}
	museTranscriptCacheMu.Unlock()

	var buf bytes.Buffer
	prevOut := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(prevOut)

	now := time.Now()
	museTranscriptCacheMu.Lock()
	for i := 0; i < 10; i++ {
		museTranscriptCache[museTranscriptCacheKey{logPath: string(rune('a' + i))}] = &museTranscriptReaderState{lastUsed: now}
		museLogCursorStateLocked(now.Add(time.Duration(i) * time.Second))
	}
	// After the interval elapses, another state change logs once more.
	museTranscriptCache[museTranscriptCacheKey{logPath: "after-interval"}] = &museTranscriptReaderState{lastUsed: now}
	museLogCursorStateLocked(now.Add(museTranscriptCursorLogInterval + time.Second))
	museTranscriptCacheMu.Unlock()

	if got := strings.Count(buf.String(), "[MUSE_TRANSCRIPT] event=cursor_state"); got != 2 {
		t.Fatalf("cursor_state lines = %d, want 2:\n%s", got, buf.String())
	}
}
