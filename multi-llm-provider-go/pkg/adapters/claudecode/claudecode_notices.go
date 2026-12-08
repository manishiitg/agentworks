package claudecode

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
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

type claudeUncheckedActions struct {
	Count  int    `json:"count"`
	Reason string `json:"reason"`
}

// claudeUncheckedActionsNotice tells the person that Auto-review refused actions it could not check (its safety
// check was off for the session or gave no answer); they were not run, and the reply above is Claude's own.
func claudeUncheckedActionsNotice(unchecked claudeUncheckedActions) []llmtypes.StreamChunk {
	if unchecked.Count <= 0 {
		return nil
	}
	label := "Auto-review could not check 1 action, so it was not run"
	if unchecked.Count > 1 {
		label = fmt.Sprintf("Auto-review could not check %d actions, so they were not run", unchecked.Count)
	}
	detail := "Claude's safety check gave no answer, for example during an outage. Send the message again to retry, or switch the chat to another mode."
	if unchecked.Reason == "no_check_in_session" {
		detail = "Claude's safety check does not run for this session. Switch the chat to another mode to let Claude do this."
	}
	return claudeNoticeRow(label, detail, map[string]any{"auto_mode_unchecked": unchecked.Count, "auto_mode_unchecked_reason": unchecked.Reason})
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

// claudeHookTool names the step a slow Claude hook shows as.
const claudeHookTool = "claude_hook"

// claudeSlowHookChunk turns the bridge's sdk_hook event into a step: it opens when a hook has run a few seconds and
// closes when the hook ends, with Claude's error text when it failed.
func claudeSlowHookChunk(ev claudeStreamEvent) (llmtypes.StreamChunk, bool) {
	if ev.HookID == "" {
		return llmtypes.StreamChunk{}, false
	}
	name := strings.TrimSpace(ev.HookName)
	if name == "" {
		name = strings.TrimSpace(ev.HookEvent)
	}
	label := "Running hook " + name
	id := "claude-hook-" + ev.HookID
	metadata := map[string]any{"hook_event": ev.HookEvent, "hook_name": ev.HookName}
	switch ev.HookPhase {
	case "start":
		return llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeToolCallStart, Content: label, ToolName: claudeHookTool, ToolCallID: id, Metadata: metadata}, true
	case "end":
		result := "Finished"
		switch ev.HookOutcome {
		case "error":
			result = "Failed"
		case "cancelled":
			result = "Stopped"
		}
		if ev.HookSeconds > 0 {
			result += fmt.Sprintf(" after %ds", ev.HookSeconds)
		}
		if detail := strings.TrimSpace(ev.HookError); detail != "" {
			result += ": " + detail
		}
		metadata["hook_outcome"] = ev.HookOutcome
		return llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeToolCallEnd, Content: label, ToolName: claudeHookTool, ToolCallID: id, ToolResult: result, Metadata: metadata}, true
	}
	return llmtypes.StreamChunk{}, false
}

// claudeStartupFailureText words the startup failures a person can fix themselves (SDK 0.3.334). A missing
// conversation keeps the "No conversation found with session ID" wording, which starts the turn as a fresh
// conversation (mcpagent isMissingCodingProviderNativeSessionError). Other reasons keep Claude's own text.
func claudeStartupFailureText(reason, sessionID string, errs []string) string {
	detail := strings.TrimSpace(strings.Join(errs, " "))
	switch reason {
	case "consumer_terms_review_in_terminal":
		return "Claude needs you to review its updated Consumer Terms. Open Terminal, run claude, answer the terms, then send your message again."
	case "consumer_terms_accept_on_web":
		text := "Claude needs you to accept its updated Consumer Terms on claude.ai, then send your message again."
		if detail != "" {
			text += " " + detail
		}
		return text
	case "resume_target_not_found":
		return "No conversation found with session ID: " + sessionID
	}
	return ""
}
