package server

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/redaction"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// agent_status returns an agent's recent chat (#3532): messages plus tool calls with their results, newest last,
// so another agent can see what it is working on without asking it. Default 5 items; the caller may ask for more.
const (
	agentRecentDefault  = 5
	agentRecentMax      = 50
	agentRecentTextMax  = 1500
	agentRecentToolArgs = 400
	agentRecentToolOut  = 800
	// agentRecentSlowAfter is when reading one chat's recent items is worth an [AGENT_STATUS] line.
	agentRecentSlowAfter = 100 * time.Millisecond
)

type agentRecentItem struct {
	Role   string `json:"role"`           // "user", "assistant" or "tool"
	Text   string `json:"text,omitempty"` // a message, or the tool's name and arguments
	Result string `json:"result,omitempty"`
	Error  bool   `json:"error,omitempty"`
}

func agentRecentLimit(n int) int {
	if n <= 0 {
		return agentRecentDefault
	}
	return min(n, agentRecentMax)
}

func agentRecentClip(text string, limit int) string {
	text = strings.TrimSpace(redaction.Text(text))
	if runes := []rune(text); len(runes) > limit {
		return string(runes[:limit-1]) + "…"
	}
	return text
}

// agentRecentItems is the last n visible items of a saved history: what people see in the chat, with each tool
// call paired with its result. Secrets are blanked and long text is cut. It walks back from the newest message and
// stops at n, so a long chat is not redacted whole on every read; a call's result comes after it, so it is seen first.
func agentRecentItems(history []llmtypes.MessageContent, n int) []agentRecentItem {
	w := newAgentRecentWalk(n)
	for i := len(history) - 1; i >= 0 && !w.full(); i-- {
		w.add(history[i])
	}
	return w.items()
}

// agentRecentItemsFromJSON is agentRecentItems over a saved chat file. It splits the history into raw messages and
// decodes only the newest ones it needs, so agent status no longer decodes a whole long chat per read (#9122).
// total is the history's message count (what a full decode read before), decoded what this read decoded.
// complete is false when data is a header's recent tail ("history_tail") that ran out before n items were found: the
// caller then reads the whole record.
func agentRecentItemsFromJSON(data []byte, n int) (items []agentRecentItem, total, decoded int, complete bool, err error) {
	var record struct {
		History []json.RawMessage `json:"conversation_history"`
		Tail    bool              `json:"history_tail"`
		Total   int               `json:"history_total"`
	}
	if err := json.Unmarshal(data, &record); err != nil {
		return nil, 0, 0, false, err
	}
	total = len(record.History)
	if record.Tail && record.Total > total {
		total = record.Total
	}
	w := newAgentRecentWalk(n)
	for i := len(record.History) - 1; i >= 0 && !w.full(); i-- {
		var message llmtypes.MessageContent
		if err := json.Unmarshal(record.History[i], &message); err != nil {
			return nil, total, decoded, false, err
		}
		decoded++
		w.add(message)
	}
	return w.items(), total, decoded, w.full() || total <= len(record.History), nil
}

// agentRecentWalk collects recent items one message at a time, newest first.
type agentRecentWalk struct {
	n       int
	results map[string]llmtypes.ToolCallResponse
	out     []agentRecentItem
}

func newAgentRecentWalk(n int) *agentRecentWalk {
	return &agentRecentWalk{n: agentRecentLimit(n), results: map[string]llmtypes.ToolCallResponse{}}
}

func (w *agentRecentWalk) full() bool { return len(w.out) >= w.n }

func (w *agentRecentWalk) add(message llmtypes.MessageContent) {
	role := strings.ToLower(string(message.Role))
	switch role {
	case "human":
		role = "user"
	case "ai":
		role = "assistant"
	}
	visible := role == "user" || role == "assistant"
	for j := len(message.Parts) - 1; j >= 0 && !w.full(); j-- {
		switch p := message.Parts[j].(type) {
		case llmtypes.ToolCallResponse:
			if p.ToolCallID != "" {
				w.results[p.ToolCallID] = p
			}
		case llmtypes.TextContent:
			if !visible {
				continue
			}
			if text := continuityText(role, p.Text); text != "" && !isClaudeLocalCommandMessage(role, text) {
				w.out = append(w.out, agentRecentItem{Role: role, Text: agentRecentClip(text, agentRecentTextMax)})
			}
		case llmtypes.ToolCall:
			if !visible || p.FunctionCall == nil {
				continue
			}
			item := agentRecentItem{Role: "tool", Text: agentRecentClip(p.FunctionCall.Name+" "+p.FunctionCall.Arguments, agentRecentToolArgs)}
			if r, ok := w.results[p.ID]; ok {
				item.Result, item.Error = agentRecentClip(r.Content, agentRecentToolOut), r.IsError
			}
			w.out = append(w.out, item)
		}
	}
}

// items returns what was collected, oldest first.
func (w *agentRecentWalk) items() []agentRecentItem {
	out := slices.Clone(w.out)
	slices.Reverse(out)
	return out
}
