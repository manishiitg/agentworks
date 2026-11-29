package codexcli

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"strconv"
	"strings"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// Codex reports two things the chat should show and the turn's items don't
// carry (#4602, checked against codex-cli 0.172.0's app-server schema):
//
//	hook/completed                  {threadId, turnId|null, run:{id, eventName, status, statusMessage, entries:[{kind, text}]}}
//	mcpServer/startupStatus/updated {threadId|null, name, status:"starting"|"ready"|"failed"|"cancelled", error, failureReason}
//
// A hook that blocked or stopped the turn, or failed, and an MCP server that
// failed to start, each become one finished row in the chat saying why.
// Startup statuses arrive while the thread starts, before any turn reads
// events, so the reader keeps failed ones for the next turn.

const codexMaxKeptStartupNotices = 20

type codexHookRun struct {
	ID            string `json:"id"`
	EventName     string `json:"eventName"`
	Status        string `json:"status"`
	StatusMessage string `json:"statusMessage"`
	Entries       []struct {
		Kind string `json:"kind"`
		Text string `json:"text"`
	} `json:"entries"`
}

type codexMcpStartup struct {
	ThreadID      string `json:"threadId"`
	Name          string `json:"name"`
	Status        string `json:"status"`
	Error         string `json:"error"`
	FailureReason string `json:"failureReason"`
}

// codexMcpStartupFailed reads a startup status that is a failure of this thread
// (or of the process, when it names no thread).
func codexMcpStartupFailed(params json.RawMessage, thread string) (codexMcpStartup, bool) {
	var status codexMcpStartup
	if json.Unmarshal(params, &status) != nil || status.Status != "failed" || strings.TrimSpace(status.Name) == "" {
		return status, false
	}
	return status, status.ThreadID == "" || thread == "" || status.ThreadID == thread
}

// keepStartupNotice keeps a notice that arrived between turns (a failed MCP
// startup, a Codex or config warning) for the next turn to show.
func (r *codexRPC) keepStartupNotice(msg codexRPCMessage) bool {
	if !codexThreadlessNotice(msg.Method) {
		return false
	}
	if rows, _ := codexStartupNoticeRows(msg, "", nil); len(rows) > 0 {
		r.mu.Lock()
		if len(r.startupNotices) < codexMaxKeptStartupNotices {
			r.startupNotices = append(r.startupNotices, msg)
		}
		r.mu.Unlock()
	}
	return true
}

// codexThreadlessNotice: notices that may name no thread or turn.
func codexThreadlessNotice(method string) bool {
	switch method {
	case "mcpServer/startupStatus/updated", "warning", "configWarning", "deprecationNotice":
		return true
	}
	return false
}

// codexStartupNoticeRows turns a notice that may name no thread into its
// finished row: a failed MCP server start, a Codex warning (for this thread or
// none), a problem in the person's Codex config, or a deprecation. handled is
// true for every such method, even when it shows nothing.
func codexStartupNoticeRows(msg codexRPCMessage, thread string, metadata map[string]any) (rows []llmtypes.StreamChunk, handled bool) {
	switch msg.Method {
	case "mcpServer/startupStatus/updated":
		if status, failed := codexMcpStartupFailed(msg.Params, thread); failed {
			return codexMcpStartupRow(status, metadata), true
		}
		return nil, true
	case "warning":
		var w struct {
			ThreadID string `json:"threadId"`
			Message  string `json:"message"`
		}
		if json.Unmarshal(msg.Params, &w) != nil || strings.TrimSpace(w.Message) == "" || (w.ThreadID != "" && thread != "" && w.ThreadID != thread) {
			return nil, true
		}
		return codexNoticeRow("warning-"+codexNoticeKey(w.Message), "codex_warning", "Codex warning", strings.TrimSpace(w.Message), metadata), true
	case "configWarning", "deprecationNotice":
		var w struct {
			Summary string `json:"summary"`
			Details string `json:"details"`
			Path    string `json:"path"`
		}
		if json.Unmarshal(msg.Params, &w) != nil || strings.TrimSpace(w.Summary) == "" {
			return nil, true
		}
		label, name := "Problem in your Codex settings", "codex_config_warning"
		if msg.Method == "deprecationNotice" {
			label, name = "Codex: something you use is going away", "codex_deprecation"
		}
		lines := []string{strings.TrimSpace(w.Summary)}
		if d := strings.TrimSpace(w.Details); d != "" {
			lines = append(lines, d)
		}
		if p := strings.TrimSpace(w.Path); p != "" {
			lines = append(lines, "File: "+p)
		}
		return codexNoticeRow(name+"-"+codexNoticeKey(w.Summary), name, label, strings.Join(lines, "\n"), metadata), true
	}
	return nil, false
}

// codexNoticeKey is a short stable id part for a notice's text, so the same
// warning repeated is one row.
func codexNoticeKey(text string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(text))
	return strconv.FormatUint(uint64(h.Sum32()), 16)
}

// codexRerouteRow is the finished row for a turn Codex moved to another model.
func codexRerouteRow(params json.RawMessage, turn string, metadata map[string]any) []llmtypes.StreamChunk {
	var e struct {
		TurnID    string `json:"turnId"`
		FromModel string `json:"fromModel"`
		ToModel   string `json:"toModel"`
		Reason    string `json:"reason"`
	}
	if json.Unmarshal(params, &e) != nil || e.ToModel == "" || (e.TurnID != "" && e.TurnID != turn) {
		return nil
	}
	why := "Codex gave no reason."
	switch e.Reason {
	case "highRiskCyberActivity":
		why = "Codex's safety checks flagged this request as possible high-risk security activity."
	case "":
	default:
		why = "Codex's reason: " + e.Reason
	}
	from := e.FromModel
	if from == "" {
		from = "the chosen model"
	}
	label := fmt.Sprintf("Codex switched this turn from %s to %s", from, e.ToModel)
	return codexNoticeRow("reroute-"+e.TurnID+"-"+e.ToModel, "codex_model_rerouted", label, why, metadata)
}

func (r *codexRPC) takeStartupNotices() []codexRPCMessage {
	r.mu.Lock()
	defer r.mu.Unlock()
	kept := r.startupNotices
	r.startupNotices = nil
	return kept
}

// codexMcpStartupRow is the finished row for a failed MCP server.
func codexMcpStartupRow(status codexMcpStartup, metadata map[string]any) []llmtypes.StreamChunk {
	why := strings.TrimSpace(status.Error)
	if status.FailureReason == "reauthenticationRequired" {
		why = "It needs you to sign in to it again."
	}
	if why == "" {
		why = "Codex gave no reason."
	}
	label := fmt.Sprintf("MCP server %s didn't start", status.Name)
	return codexNoticeRow("mcp-start-"+status.Name, "codex_mcp_server_start", label, why, metadata)
}

// codexHookRow is the finished row for a hook run that blocked, stopped or
// failed; nil for one that just ran.
func codexHookRow(params json.RawMessage, metadata map[string]any) []llmtypes.StreamChunk {
	var event struct {
		Run codexHookRun `json:"run"`
	}
	if json.Unmarshal(params, &event) != nil {
		return nil
	}
	run := event.Run
	var label string
	switch run.Status {
	case "blocked":
		label = "A Codex hook blocked this step"
	case "stopped":
		label = "A Codex hook stopped the turn"
	case "failed":
		label = "A Codex hook failed"
	default:
		return nil
	}
	if run.EventName != "" {
		label += " (" + run.EventName + ")"
	}
	var lines []string
	if message := strings.TrimSpace(run.StatusMessage); message != "" {
		lines = append(lines, message)
	}
	for _, entry := range run.Entries {
		if text := strings.TrimSpace(entry.Text); text != "" && entry.Kind != "context" {
			lines = append(lines, text)
		}
	}
	if len(lines) == 0 {
		lines = append(lines, "The hook gave no reason.")
	}
	return codexNoticeRow("hook-"+run.ID, "codex_hook", label, strings.Join(lines, "\n"), metadata)
}

func codexNoticeRow(id, name, label, result string, metadata map[string]any) []llmtypes.StreamChunk {
	return []llmtypes.StreamChunk{
		{Type: llmtypes.StreamChunkTypeToolCallStart, Content: label, ToolName: name, ToolCallID: id, Metadata: metadata},
		{Type: llmtypes.StreamChunkTypeToolCallEnd, Content: label, ToolName: name, ToolCallID: id, ToolResult: result, Metadata: metadata},
	}
}
