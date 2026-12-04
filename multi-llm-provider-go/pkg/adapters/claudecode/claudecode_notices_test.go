package claudecode

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

func TestClaudeWarningsShowAsNoticeRows(t *testing.T) {
	var ev claudeStreamEvent
	line := `{"type":"system","subtype":"informational","level":"warning","tag":"settings_not_in_effect","content":"Settings file ~/.claude/settings.json failed validation and is not in effect"}`
	if err := json.Unmarshal([]byte(line), &ev); err != nil {
		t.Fatal(err)
	}
	var notices claudeNotices
	rows := notices.warning(ev)
	if len(rows) != 2 || rows[0].Type != llmtypes.StreamChunkTypeToolCallStart || rows[1].Type != llmtypes.StreamChunkTypeToolCallEnd {
		t.Fatalf("rows = %+v", rows)
	}
	if rows[0].ToolName != claudeNoticeTool || rows[0].Content != "Some Claude settings are not in effect" || !strings.Contains(rows[1].ToolResult, "failed validation") || rows[0].ToolCallID != rows[1].ToolCallID {
		t.Fatalf("rows = %+v", rows)
	}
	if again := notices.warning(ev); again != nil {
		t.Fatalf("the same warning showed twice: %+v", again)
	}
	for _, other := range []string{
		`{"type":"system","subtype":"informational","level":"notice","content":"Compacted"}`,
		`{"type":"system","subtype":"informational","level":"warning","content":"   "}`,
		`{"type":"system","subtype":"init","content":"x"}`,
	} {
		var o claudeStreamEvent
		if err := json.Unmarshal([]byte(other), &o); err != nil {
			t.Fatal(err)
		}
		if rows := notices.warning(o); rows != nil {
			t.Fatalf("%s showed %+v", other, rows)
		}
	}
	// Events whose content is not a string must still decode.
	var local claudeStreamEvent
	if err := json.Unmarshal([]byte(`{"type":"system","subtype":"informational","level":"warning","content":[{"type":"text","text":"x"}]}`), &local); err != nil {
		t.Fatal(err)
	}
	if rows := notices.warning(local); rows != nil {
		t.Fatalf("non-text content showed %+v", rows)
	}
}

func TestClaudeRefusedModeShowsNotice(t *testing.T) {
	var ev claudeStreamEvent
	if err := json.Unmarshal([]byte(`{"type":"sdk_permission_mode","permission_mode_wanted":"auto","permission_mode_in_effect":"default"}`), &ev); err != nil {
		t.Fatal(err)
	}
	rows := claudePermissionModeNotice(ev.PermissionModeWanted, ev.PermissionModeInEffect)
	if len(rows) != 2 || rows[0].Content != "Claude is in Ask first mode, not Auto-review" || !strings.Contains(rows[1].ToolResult, "did not switch to Auto-review") {
		t.Fatalf("rows = %+v", rows)
	}
	if rows := claudePermissionModeNotice("plan", "plan"); rows != nil {
		t.Fatalf("same mode showed %+v", rows)
	}
}

func TestClaudeSlowHookShowsAsStep(t *testing.T) {
	var start, end claudeStreamEvent
	if err := json.Unmarshal([]byte(`{"type":"sdk_hook","hook_phase":"start","hook_id":"h1","hook_name":"PreToolUse:Bash","hook_event":"PreToolUse"}`), &start); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"type":"sdk_hook","hook_phase":"end","hook_id":"h1","hook_name":"PreToolUse:Bash","hook_event":"PreToolUse","hook_outcome":"error","hook_seconds":8,"hook_error":"lint failed"}`), &end); err != nil {
		t.Fatal(err)
	}
	open, ok := claudeSlowHookChunk(start)
	if !ok || open.Type != llmtypes.StreamChunkTypeToolCallStart || open.Content != "Running hook PreToolUse:Bash" || open.ToolName != claudeHookTool {
		t.Fatalf("start = %+v", open)
	}
	closed, ok := claudeSlowHookChunk(end)
	if !ok || closed.Type != llmtypes.StreamChunkTypeToolCallEnd || closed.ToolCallID != open.ToolCallID || closed.ToolResult != "Failed after 8s: lint failed" {
		t.Fatalf("end = %+v", closed)
	}
	if _, ok := claudeSlowHookChunk(claudeStreamEvent{Type: "sdk_hook", HookPhase: "start"}); ok {
		t.Fatal("a hook without an id showed")
	}
}

// A 1M model now compacts near 400K (SDK 0.3.334): the context bar must be measured against where Claude
// compacts, or a chat about to compact reads 40% full. Both transports: the SDK's getContextUsage window and
// the terminal status line, whose used_percentage counts against the compaction window since 2.1.336.
func TestClaudeContextBarMeasuresAgainstCompactWindow(t *testing.T) {
	u := &claudeLiveUsage{model: "m", context: 200_000, window: 1_000_000}
	if !u.observeCompactWindow(400_000) || u.statusLine().Metadata[llmtypes.ContextWindowTokensMetaKey] != 400_000 {
		t.Fatalf("SDK bar window = %v", u.statusLine().Metadata[llmtypes.ContextWindowTokensMetaKey])
	}
	u.observeModel("other")
	if u.measuredWindow() != 0 {
		t.Fatal("a model change kept the old compaction window")
	}
	if got := claudeStatusLineWindow(200_000, 1_000_000, 50.0); got != 400_000 {
		t.Fatalf("status line window = %d", got)
	}
	if got := claudeStatusLineWindow(4_000, 1_000_000, 1.0); got != 1_000_000 {
		t.Fatalf("a coarse low percentage changed the window: %d", got)
	}
}

// A conversation Claude can't find to resume must keep the wording mcpagent matches to start the turn as a
// fresh conversation; terms to accept say what the person does.
func TestClaudeStartupFailureText(t *testing.T) {
	if got := claudeStartupFailureText("resume_target_not_found", "abc", nil); !strings.Contains(strings.ToLower(got), "no conversation found with session id") {
		t.Fatalf("resume text = %q", got)
	}
	if got := claudeStartupFailureText("consumer_terms_accept_on_web", "abc", []string{"https://example.com/terms"}); !strings.Contains(got, "https://example.com/terms") {
		t.Fatalf("terms link dropped: %q", got)
	}
	if claudeStartupFailureText("cwd_unavailable", "abc", []string{"x"}) != "" {
		t.Fatal("other reasons keep Claude's own text")
	}
}
