package claudecode

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// claudeNoticeTool names the small row a Claude notice shows as in the chat,
// the same row shape Codex uses for its own warnings.
const claudeNoticeTool = "claude_notice"

// claudeNotices turns Claude Code's warnings into chat rows, once per text in a turn.
type claudeNotices struct {
	seen map[string]bool
}

// warning returns the row for a system/informational line at warning level:
// a settings file not in effect, company hooks that did not load, a hook that
// gave no answer and the like. Other levels are status lines a person needn't see.
func (n *claudeNotices) warning(ev claudeStreamEvent) []llmtypes.StreamChunk {
	if ev.Type != "system" || ev.Subtype != "informational" || ev.NoticeLevel != "warning" {
		return nil
	}
	var text string
	if json.Unmarshal(ev.NoticeContent, &text) != nil {
		return nil
	}
	text = strings.TrimSpace(text)
	if text == "" || n.seen[text] {
		return nil
	}
	if n.seen == nil {
		n.seen = map[string]bool{}
	}
	n.seen[text] = true
	label := "Claude Code warning"
	switch ev.NoticeTag {
	case "settings_not_in_effect":
		label = "Some Claude settings are not in effect"
	case "managed_hooks_not_loaded":
		label = "Company Claude hooks did not load"
	case "hook_no_verdict":
		label = "A Claude hook gave no answer"
	case "managed_mcp_arrived":
		label = "Company MCP settings replaced your MCP servers"
	}
	return claudeNoticeRow(label, text, map[string]any{"claude_notice_tag": ev.NoticeTag})
}

// claudePermissionModeNotice tells the person Claude is not in the mode they
// chose, for example when company settings turn Auto off.
func claudePermissionModeNotice(wanted, inEffect string) []llmtypes.StreamChunk {
	wanted, inEffect = strings.TrimSpace(wanted), strings.TrimSpace(inEffect)
	if wanted == "" || inEffect == "" || wanted == inEffect {
		return nil
	}
	label := "Claude is in " + claudeModeName(inEffect) + " mode, not " + claudeModeName(wanted)
	detail := "Claude Code did not switch to " + claudeModeName(wanted) + " mode, usually because its settings (such as a company's managed settings) do not allow it. It is working in " + claudeModeName(inEffect) + " mode."
	return claudeNoticeRow(label, detail, map[string]any{"permission_mode_wanted": wanted, "permission_mode_in_effect": inEffect})
}

func claudeModeName(mode string) string {
	switch mode {
	case "default":
		return "Ask first"
	case "plan":
		return "Plan"
	case "auto":
		// Claude's own reviewer: the chat's Auto-review mode.
		return "Auto-review"
	case "acceptEdits":
		return "Accept edits"
	case "bypassPermissions":
		return "Full access"
	case "dontAsk":
		return "Don't ask"
	}
	return mode
}

func claudeNoticeRow(label, detail string, metadata map[string]any) []llmtypes.StreamChunk {
	var b [6]byte
	_, _ = rand.Read(b[:])
	id := "claude-notice-" + hex.EncodeToString(b[:])
	return []llmtypes.StreamChunk{
		{Type: llmtypes.StreamChunkTypeToolCallStart, Content: label, ToolName: claudeNoticeTool, ToolCallID: id, Metadata: metadata},
		{Type: llmtypes.StreamChunkTypeToolCallEnd, Content: label, ToolName: claudeNoticeTool, ToolCallID: id, ToolResult: detail, Metadata: metadata},
	}
}
