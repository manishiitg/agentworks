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
