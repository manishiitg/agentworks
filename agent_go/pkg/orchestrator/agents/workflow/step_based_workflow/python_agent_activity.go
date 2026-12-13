package step_based_workflow

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/redaction"
	"github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
)

// PythonAgentEvidence is one agent() call of a Python run, saved on the run
// record (#6485) so the Runs page can show which step it belongs to and read
// what the agent did from its provider transcript.
type PythonAgentEvidence struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Provider        string `json:"provider,omitempty"`
	Model           string `json:"model,omitempty"`
	SourceCall      string `json:"source_call,omitempty"`
	StepExecutionID string `json:"step_execution_id,omitempty"`
	StepName        string `json:"step_name,omitempty"`
	ConversationID  string `json:"conversation_id,omitempty"`
	StartedAt       string `json:"started_at"`
	CompletedAt     string `json:"completed_at,omitempty"`
	DurationMs      int64  `json:"duration_ms"`
	Status          string `json:"status"`
	Detail          string `json:"detail,omitempty"`
}

func (hcpo *StepBasedWorkflowOrchestrator) savePythonAgentEvidence(ctx context.Context, event PythonAgentEvidence) error {
	event.Name = boundedRunEvidenceText(event.Name)
	event.Provider = boundedRunEvidenceText(event.Provider)
	event.Model = boundedRunEvidenceText(event.Model)
	event.SourceCall = boundedRunEvidenceText(event.SourceCall)
	event.StepName = boundedRunEvidenceText(event.StepName)
	event.Detail = boundedRunEvidenceText(event.Detail)
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return hcpo.upsertRunMetadata(saveCtx, hcpo.selectedRunFolder, func(meta map[string]interface{}) {
		agents, _ := meta["python_agents"].(map[string]interface{})
		if agents == nil {
			agents = map[string]interface{}{}
		}
		agents[event.ID] = event
		meta["python_agents"] = agents
	})
}

func (hcpo *StepBasedWorkflowOrchestrator) updatePythonAgentEvidenceModel(ctx context.Context, agentID, provider, model string) {
	provider = boundedRunEvidenceText(strings.TrimSpace(provider))
	model = boundedRunEvidenceText(strings.TrimSpace(model))
	if agentID == "" || (provider == "" && model == "") {
		return
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_ = hcpo.upsertRunMetadata(saveCtx, hcpo.selectedRunFolder, func(meta map[string]interface{}) {
		agents, _ := meta["python_agents"].(map[string]interface{})
		if agents == nil {
			return
		}
		raw, ok := agents[agentID]
		if !ok {
			return
		}
		switch rec := raw.(type) {
		case map[string]interface{}:
			if provider != "" {
				rec["provider"] = provider
			}
			if model != "" {
				rec["model"] = model
			}
			agents[agentID] = rec
		case PythonAgentEvidence:
			if provider != "" {
				rec.Provider = provider
			}
			if model != "" {
				rec.Model = model
			}
			agents[agentID] = rec
		}
	})
}

// PythonAgentActivity is one thing an agent did, as a short line for people:
// a tool it ran, something it said, or the message it was given. Tool start and
// end records share an ID so a reader can replace the running line.
type PythonAgentActivity struct {
	At         string `json:"at"`
	Kind       string `json:"kind"` // "tool", "said", "asked", "thinking"
	ID         string `json:"id,omitempty"`
	Tool       string `json:"tool,omitempty"`
	Text       string `json:"text"`
	Args       string `json:"args,omitempty"`
	Status     string `json:"status,omitempty"` // tools: "running", "completed", "error"
	Result     string `json:"result,omitempty"`
	FullResult string `json:"full_result,omitempty"`
	Delta      bool   `json:"delta,omitempty"`
}

const (
	pythonAgentActivityReadLimit = 4 << 20
	pythonAgentActivityMaxEvents = 400
)

var pythonAgentIDPattern = regexp.MustCompile(`^python-[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// ReadPythonAgentActivity is called only after the server authorizes the
// workspace. It reads one agent() call's provider transcript from byte offset
// after, returns its lines as activity, and the offset to continue from. Only
// complete lines are read, so a live transcript is never read half-written.
func ReadPythonAgentActivity(docs, workspace, runFolder, agentID string, after int64) ([]PythonAgentActivity, int64, error) {
	if err := ValidateWorkflowRunFolder(runFolder); err != nil {
		return nil, after, err
	}
	if !pythonAgentIDPattern.MatchString(agentID) {
		return nil, after, fmt.Errorf("choose an AI step from this run")
	}
	if after < 0 {
		after = 0
	}
	view := workflowfiles.WorkflowFS{Docs: docs, Root: workspace}
	file, err := view.Open(path.Join("runs", runFolder, "logs", "helpers", agentID+"-provider.log"))
	if errors.Is(err, fs.ErrNotExist) {
		return []PythonAgentActivity{}, after, nil
	}
	if err != nil {
		return nil, after, err
	}
	defer file.Close()
	if after > 0 {
		seeker, ok := file.(io.Seeker)
		if !ok {
			return nil, after, fmt.Errorf("this transcript cannot be read from an offset")
		}
		if _, err := seeker.Seek(after, io.SeekStart); err != nil {
			return nil, after, err
		}
	}
	items, consumed := parsePythonAgentActivity(io.LimitReader(file, pythonAgentActivityReadLimit))
	return items, after + consumed, nil
}

// parsePythonAgentActivity reads runlog lines ("<RFC3339Nano> [<kind>] <data>")
// and returns the activity they hold and how many bytes of complete lines it
// read. Streamed chunks, prompts, process notes and request records are left out.
func parsePythonAgentActivity(reader io.Reader) ([]PythonAgentActivity, int64) {
	items := []PythonAgentActivity{}
	var consumed int64
	var rawThinking string
	buffered := bufio.NewReader(reader)
	for len(items) < pythonAgentActivityMaxEvents {
		line, err := buffered.ReadBytes('\n')
		if err != nil {
			break // EOF or the read limit: an unfinished line is read on the next call.
		}
		consumed += int64(len(line))
		if item, raw, ok := pythonAgentActivityLine(bytes.TrimRight(line, "\r\n")); ok {
			if item.Kind == "thinking" && item.Delta && len(items) > 0 && items[len(items)-1].Kind == "thinking" && items[len(items)-1].Delta {
				rawThinking += raw
				items[len(items)-1].Text = pythonActivityRichText(rawThinking, 8000)
				items[len(items)-1].At = item.At
				continue
			}
			if item.Kind == "thinking" && item.Delta {
				rawThinking = raw
			} else {
				rawThinking = ""
			}
			items = append(items, item)
		}
	}
	filtered := items[:0]
	for _, item := range items {
		if item.Kind == "thinking" && item.Text == "" {
			continue
		}
		filtered = append(filtered, item)
	}
	return filtered, consumed
}

func pythonAgentActivityLine(line []byte) (PythonAgentActivity, string, bool) {
	space := bytes.IndexByte(line, ' ')
	if space < 0 || len(line) < space+3 || line[space+1] != '[' {
		return PythonAgentActivity{}, "", false
	}
	at := string(line[:space])
	rest := line[space+2:]
	end := bytes.IndexByte(rest, ']')
	if end < 0 || len(rest) < end+2 {
		return PythonAgentActivity{}, "", false
	}
	kind, data := string(rest[:end]), rest[end+2:]
	if _, err := time.Parse(time.RFC3339Nano, at); err != nil {
		return PythonAgentActivity{}, "", false
	}
	var event struct {
		Timestamp time.Time `json:"timestamp"`
		Text      string    `json:"text"`
		Delta     bool      `json:"delta"`
		ToolCall  *struct {
			ID        string `json:"tool_call_id"`
			Name      string `json:"tool_name"`
			Arguments string `json:"arguments"`
			Result    string `json:"result"`
			Error     string `json:"error"`
			Status    string `json:"status"`
		} `json:"tool_call"`
	}
	switch kind {
	case "assistant_message", "user_message", "tool_call", "thinking":
		if json.Unmarshal(data, &event) != nil {
			return PythonAgentActivity{}, "", false
		}
	default:
		return PythonAgentActivity{}, "", false
	}
	if !event.Timestamp.IsZero() {
		at = event.Timestamp.UTC().Format(time.RFC3339Nano)
	}
	switch kind {
	case "assistant_message":
		text := pythonActivityRichText(event.Text, 8000)
		return PythonAgentActivity{At: at, Kind: "said", Text: text}, "", text != ""
	case "user_message":
		text := pythonActivityRichText(event.Text, 8000)
		return PythonAgentActivity{At: at, Kind: "asked", Text: text}, "", text != ""
	case "thinking":
		raw := redaction.Text(event.Text)
		if event.Delta {
			if raw == "" {
				return PythonAgentActivity{}, "", false
			}
			return PythonAgentActivity{At: at, Kind: "thinking", Text: pythonActivityRichText(raw, 8000), Delta: true}, raw, true
		}
		text := pythonActivityRichText(raw, 8000)
		return PythonAgentActivity{At: at, Kind: "thinking", Text: text}, "", text != ""
	}
	call := event.ToolCall
	if call == nil || strings.TrimSpace(call.Name) == "" {
		return PythonAgentActivity{}, "", false
	}
	item := PythonAgentActivity{
		At:     at,
		Kind:   "tool",
		ID:     call.ID,
		Tool:   pythonActivityText(call.Name, 80),
		Text:   pythonToolSummary(call.Arguments),
		Args:   pythonActivityRichText(call.Arguments, 4000),
		Status: call.Status,
	}
	if call.Error != "" {
		item.Status = "error"
		item.Result = pythonActivityFirstLine(call.Error)
		item.FullResult = pythonActivityRichText(call.Error, 8000)
	} else if call.Result != "" {
		item.Result = pythonActivityFirstLine(call.Result)
		item.FullResult = pythonActivityRichText(call.Result, 8000)
	}
	return item, "", true
}

// The argument people recognise first: the command, file, query or address.
var pythonToolSummaryKeys = []string{
	"command", "CommandLine", "cmd",
	"file_path", "path", "Path", "filename", "Target",
	"toolSummary", "sql", "query", "url", "pattern", "action", "tool_name", "name",
}

func pythonToolSummary(arguments string) string {
	var values map[string]interface{}
	if json.Unmarshal([]byte(arguments), &values) != nil {
		return ""
	}
	for _, key := range pythonToolSummaryKeys {
		if text, ok := values[key].(string); ok && strings.TrimSpace(text) != "" {
			return pythonActivityText(text, 200)
		}
	}
	return ""
}

func pythonActivityFirstLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) != "" {
			return pythonActivityText(line, 160)
		}
	}
	return ""
}

func pythonActivityText(text string, limit int) string {
	text = strings.Join(strings.Fields(redaction.Text(text)), " ")
	runes := []rune(text)
	if len(runes) > limit {
		return string(runes[:limit-1]) + "…"
	}
	return text
}

// pythonActivityRichText preserves line breaks for full prompts, thinking, replies,
// tool arguments and tool results shown inline in the unified conversation view (#7648).
func pythonActivityRichText(text string, limit int) string {
	text = strings.TrimSpace(strings.ReplaceAll(redaction.Text(text), "\r\n", "\n"))
	runes := []rune(text)
	if len(runes) > limit {
		return string(runes[:limit-1]) + "…"
	}
	return text
}
