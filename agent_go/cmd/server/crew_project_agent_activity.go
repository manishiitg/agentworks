package server

import (
	"encoding/json"
	"strings"

	"github.com/google/uuid"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/redaction"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// #7833: AgentStart nests the main user message and ConversationTurn
// nests work and completion again. Trace depth is not execution ownership.
// Never treat an unowned nested event, child or workflow as the main agent.
func mainChatEvent(session, execution, kind string, depth int) bool {
	switch kind {
	case "main_agent", "main", "chat":
		return session != "" && execution == "main:"+session || depth == 0 && execution == ""
	case "":
		return depth == 0 && (execution == "" || (session != "" && execution == "main:"+session))
	}
	return false
}

func (e codeChatEventRecord) mainChat() bool {
	return mainChatEvent(e.SessionID, e.ExecutionID, e.ExecutionKind, e.Data.HierarchyLevel)
}

// Match only receipts stamped by the project dispatch path. A promoted personal
// chat shares its earlier messages, not the owner's private tool activity.
func projectSubmission(e codeChatEventRecord) string {
	m := e.Data.Data.Metadata
	if e.Type != "user_message" || m.Source != "team_pair" || m.SenderUserID == "" || m.DisplayContent == "" {
		return ""
	}
	return projectInputID(m.ClientMessageID, m.SenderUserID)
}

func projectInputID(id, sender string) string {
	suffix, ok := strings.CutPrefix(id, "project-"+sender+"-")
	if _, err := uuid.Parse(suffix); !ok || err != nil || sender == "" {
		return ""
	}
	return id
}

type projectChatActivity struct {
	Type string         `json:"type"`
	At   string         `json:"timestamp,omitempty"`
	Data map[string]any `json:"data"`
}

func projectActivityKind(kind string) bool {
	switch kind {
	case "tool_call_start", "tool_call_end", "tool_call_error", "llm_generation_end", "coding_agent_plan", "streaming_chunk", "context_cancelled", "agent_error":
		return true
	}
	return false
}

// Emit the normal transcript event shapes, never the underlying execution
// record, tool arguments/results, provider metadata or terminal/reasoning stream.
func projectActivity(e codeChatEventRecord) (projectChatActivity, bool) {
	d := e.Data.Data
	out := projectChatActivity{Type: e.Type, At: e.Timestamp, Data: map[string]any{}}
	switch e.Type {
	case "tool_call_start", "tool_call_end", "tool_call_error":
		name := firstNonEmptyTrimmed(d.ToolName, d.ServerName)
		if name == "" {
			return out, false
		}
		// Some CLIs put a command line in tool_name instead of a tool ID.
		if strings.ContainsAny(name, " \t\r\n/=") || len(name) > 128 {
			name = "command"
		}
		out.Data["tool_name"] = redaction.Text(name)
		if d.ToolCallID != "" {
			out.Data["tool_call_id"] = appDigest(d.ToolCallID)
		}
		var duration int64
		if json.Unmarshal(d.Duration, &duration) == nil && duration > 0 {
			out.Data["duration"] = duration
		}
		if e.Type == "tool_call_error" {
			out.Data["error"] = "Tool failed"
		}
	case "coding_agent_plan":
		var items []llmtypes.CodingAgentPlanItem
		if d.PlanID == "" || json.Unmarshal(d.Items, &items) != nil || items == nil {
			return out, false
		}
		for i, item := range items {
			if item.Status != "pending" && item.Status != "completed" && item.Status != "running" {
				return out, false
			}
			items[i].ID = appDigest(item.ID)
			items[i].Text = redaction.Text(item.Text)
		}
		out.Data["plan_id"] = appDigest(d.PlanID)
		out.Data["items"] = items
	case "streaming_chunk", "llm_generation_end":
		if d.IsDelta || d.IsToolCall || strings.TrimSpace(d.Content) == "" {
			return out, false
		}
		if e.Type == "streaming_chunk" {
			if d.Source != "transcript" {
				return out, false
			}
			out.Data["source"] = "transcript"
		}
		out.Data["content"] = redaction.Text(d.Content)
	case "context_cancelled":
		out.Data["message"] = "Stopped"
	case "agent_error":
		out.Data["error"] = "The agent could not finish this turn."
	default:
		return out, false
	}
	return out, true
}

// Associate work with its input, not a text match or a client-provided agent ID.
// The saved UI trace and live tail can straddle a single turn.
func attachProjectActivity(lines []projectChatLine, windows ...[]codeChatEventRecord) int {
	inputs := map[string]*projectChatLine{}
	for i := range lines {
		if id := lines[i].submission; id != "" {
			inputs[id] = &lines[i]
		}
	}
	var input *projectChatLine
	count := 0
	for _, events := range windows {
		for _, e := range events {
			if !e.mainChat() {
				continue
			}
			switch e.Type {
			case "user_message":
				input = inputs[projectSubmission(e)]
			case "unified_completion":
				input = nil
			default:
				if input == nil {
					continue
				}
				if step, ok := projectActivity(e); ok {
					input.Activity = append(input.Activity, step)
					count++
				}
			}
		}
	}
	return count
}
