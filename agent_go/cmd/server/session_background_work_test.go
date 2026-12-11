package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/claudecode"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/codexcli"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/musecli"
)

// PLAT-705: the chat's background-work list and per-item Stop are scoped to the
// session's own user; another user can neither see nor stop that work.
func TestSessionBackgroundWorkIsOwnerScoped(t *testing.T) {
	api := lifecycleTestAPI()
	api.activeSessions = map[string]*ActiveSessionInfo{"chat-a": {SessionID: "chat-a", UserID: "alice"}}
	canceled := false
	step := &BackgroundAgent{ID: "workflow-step-0-x", Name: "Weekly knowledge refresh", Kind: "workflow_step", Status: BGAgentRunning, CreatedAt: time.Now(), cancel: func() { canceled = true }}
	api.bgAgentRegistry.Register("chat-a", step)
	step.MarkTerminalNotified() // no event store in this test
	// A child of the step is stopped with it and not listed on its own.
	child := &BackgroundAgent{ID: "child", Name: "Collect sources", ParentExecutionID: step.ID, Status: BGAgentRunning, CreatedAt: time.Now()}
	api.bgAgentRegistry.Register("chat-a", child)
	child.MarkTerminalNotified()

	// A task Claude started itself (PLAT-872) is one more item of the same list.
	var stoppedTasks []string
	oldTasks, oldStop := claudeBackgroundTasks, stopClaudeBackgroundTask
	defer func() { claudeBackgroundTasks, stopClaudeBackgroundTask = oldTasks, oldStop }()
	claudeBackgroundTasks = func(owner string) []claudecode.SDKBackgroundTask {
		if owner != "chat-a" {
			return nil
		}
		return []claudecode.SDKBackgroundTask{{TaskID: "t1", Description: "Start the dev server", Command: "npm run dev", StartedAt: time.Now()}}
	}
	stopClaudeBackgroundTask = func(owner, taskID string) bool {
		stoppedTasks = append(stoppedTasks, owner+"/"+taskID)
		return true
	}

	// #3131: a Codex command that outlived its turn is one more item, with its own Stop.
	var stoppedCommands []string
	oldCommands, oldStopCommand := codexBackgroundCommands, stopCodexBackgroundCommand
	defer func() { codexBackgroundCommands, stopCodexBackgroundCommand = oldCommands, oldStopCommand }()
	codexBackgroundCommands = func(owner string) []codexcli.CodexBackgroundCommand {
		if owner != "chat-a" {
			return nil
		}
		return []codexcli.CodexBackgroundCommand{{ID: "exec-1", Label: "npm run dev", StartedAt: time.Now()}}
	}
	stopCodexBackgroundCommand = func(owner, id string) bool {
		stoppedCommands = append(stoppedCommands, owner+"/"+id)
		return true
	}

	// #4711: a Muse background command is listed and stopped the same way.
	var stoppedMuse []string
	oldMuse, oldStopMuse := museBackgroundCommands, stopMuseBackgroundCommand
	defer func() { museBackgroundCommands, stopMuseBackgroundCommand = oldMuse, oldStopMuse }()
	museBackgroundCommands = func(owner string) []musecli.MuseBackgroundCommand {
		if owner != "chat-a" {
			return nil
		}
		return []musecli.MuseBackgroundCommand{{ID: "task-1", Label: "npm start", StartedAt: time.Now()}}
	}
	stopMuseBackgroundCommand = func(owner, id string) bool {
		stoppedMuse = append(stoppedMuse, owner+"/"+id)
		return true
	}

	router := mux.NewRouter()
	router.HandleFunc("/api/sessions/{session_id}/background-work", api.handleGetSessionBackgroundWork).Methods("GET")
	router.HandleFunc("/api/sessions/{session_id}/background-work/{execution_id}/stop", api.handleStopSessionBackgroundWork).Methods("POST")
	router.HandleFunc("/api/sessions/{session_id}/subagents/{tool_call_id}", api.handleGetSessionSubagent).Methods("GET")
	// #3132: a running subagent's conversation, opened from its helper row.
	oldChild := nativeSubagentConversation
	defer func() { nativeSubagentConversation = oldChild }()
	nativeSubagentConversation = func(owner, toolCallID string) (llmtypes.NativeSubagentTranscript, bool) {
		if owner != "chat-a" || toolCallID != "call-1" {
			return llmtypes.NativeSubagentTranscript{}, false
		}
		return llmtypes.NativeSubagentTranscript{ID: "agent-1", Name: "Check the logs", Provider: "claude-code", Status: "running", StartedAt: time.Now(),
			Messages: []llmtypes.MessageContent{{Role: llmtypes.ChatMessageTypeHuman, Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: "Check the logs"}}}}}, true
	}
	call := func(method, path, user string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		r = r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: user}))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}

	if w := call("GET", "/api/sessions/chat-a/background-work", "mallory"); w.Code != http.StatusNotFound {
		t.Fatalf("another user listed the chat's work: %d", w.Code)
	}
	if w := call("POST", "/api/sessions/chat-a/background-work/workflow-step-0-x/stop", "mallory"); w.Code != http.StatusNotFound || canceled {
		t.Fatalf("another user stopped the chat's work: code=%d canceled=%v", w.Code, canceled)
	}
	if w := call("POST", "/api/sessions/chat-a/background-work/claude-task:t1/stop", "mallory"); w.Code != http.StatusNotFound || len(stoppedTasks) != 0 {
		t.Fatalf("another user stopped Claude's task: code=%d stopped=%v", w.Code, stoppedTasks)
	}
	if w := call("POST", "/api/sessions/chat-a/background-work/codex-command:exec-1/stop", "mallory"); w.Code != http.StatusNotFound || len(stoppedCommands) != 0 {
		t.Fatalf("another user stopped the Codex command: code=%d stopped=%v", w.Code, stoppedCommands)
	}

	if w := call("GET", "/api/sessions/chat-a/subagents/call-1", "mallory"); w.Code != http.StatusNotFound {
		t.Fatalf("another user read the chat's subagent: %d", w.Code)
	}
	if w := call("GET", "/api/sessions/chat-a/subagents/call-1", "alice"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"running":true`) || !strings.Contains(w.Body.String(), "Check the logs") {
		t.Fatalf("owner read of the subagent: %d %s", w.Code, w.Body.String())
	}

	w := call("GET", "/api/sessions/chat-a/background-work", "alice")
	var body struct {
		Items []SessionBackgroundWorkItem `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || len(body.Items) != 4 {
		t.Fatalf("owner list = %d %s", w.Code, w.Body.String())
	}
	kinds, byID := map[string]SessionBackgroundWorkItem{}, map[string]SessionBackgroundWorkItem{}
	for _, item := range body.Items {
		if item.ID != "muse-command:task-1" {
			kinds[item.Kind] = item
		}
		byID[item.ID] = item
	}
	if muse := byID["muse-command:task-1"]; muse.Kind != "native_command" || !muse.CanStop || muse.Label != "npm start" {
		t.Fatalf("Muse command in the owner list = %+v", muse)
	}
	if w := call("POST", "/api/sessions/chat-a/background-work/muse-command:task-1/stop", "mallory"); w.Code != http.StatusNotFound || len(stoppedMuse) != 0 {
		t.Fatalf("another user stopped the Muse command: code=%d stopped=%v", w.Code, stoppedMuse)
	}
	if w := call("POST", "/api/sessions/chat-a/background-work/muse-command:task-1/stop", "alice"); w.Code != http.StatusOK || len(stoppedMuse) != 1 || stoppedMuse[0] != "chat-a/task-1" {
		t.Fatalf("owner stop of the Muse command: code=%d stopped=%v", w.Code, stoppedMuse)
	}
	if step := kinds["step"]; !step.CanStop || step.Status != "Working on Collect sources" {
		t.Fatalf("owner list = %s", w.Body.String())
	}
	if task := kinds["claude_task"]; task.ID != "claude-task:t1" || !task.CanStop || task.Label != "Start the dev server" || task.Status != "npm run dev" {
		t.Fatalf("Claude's task in the owner list = %+v", task)
	}
	if command := kinds["native_command"]; command.ID != "codex-command:exec-1" || !command.CanStop || command.Label != "npm run dev" {
		t.Fatalf("Codex command in the owner list = %+v", command)
	}
	if w := call("POST", "/api/sessions/chat-a/background-work/codex-command:exec-1/stop", "alice"); w.Code != http.StatusOK || len(stoppedCommands) != 1 || stoppedCommands[0] != "chat-a/exec-1" {
		t.Fatalf("owner stop of the Codex command: code=%d stopped=%v", w.Code, stoppedCommands)
	}
	if w := call("POST", "/api/sessions/chat-a/background-work/claude-task:t1/stop", "alice"); w.Code != http.StatusOK || len(stoppedTasks) != 1 || stoppedTasks[0] != "chat-a/t1" {
		t.Fatalf("owner stop of Claude's task: code=%d stopped=%v", w.Code, stoppedTasks)
	}
	if w := call("POST", "/api/sessions/chat-a/background-work/workflow-step-0-x/stop", "alice"); w.Code != http.StatusOK || !canceled {
		t.Fatalf("owner stop: code=%d canceled=%v", w.Code, canceled)
	}
	if step.GetStatus() != BGAgentCanceled || child.GetStatus() != BGAgentCanceled {
		t.Fatalf("step=%s child=%s, want both canceled", step.GetStatus(), child.GetStatus())
	}
}

// #7099: POST /api/sessions/{session_id}/background-work/{tool_call_id}/background
// is strictly owner-only (outsiders get 404), maps not-found vs failure cleanly,
// and translates "_active" into targeting the active foreground command.
func TestBackgroundSessionCommandOwnerScopedAndOutcomes(t *testing.T) {
	api := lifecycleTestAPI()
	api.activeSessions = map[string]*ActiveSessionInfo{"chat-a": {SessionID: "chat-a", UserID: "alice"}}

	var calls []string
	oldCan, oldBg := canBackgroundSessionCommand, backgroundSessionCommand
	defer func() { canBackgroundSessionCommand, backgroundSessionCommand = oldCan, oldBg }()
	canBackgroundSessionCommand = func(owner string) bool { return owner == "chat-a" }
	backgroundSessionCommand = func(_ context.Context, owner, toolCallID string) error {
		calls = append(calls, owner+"/"+toolCallID)
		switch toolCallID {
		case "missing":
			return claudecode.ErrBackgroundTaskNotFound
		case "broken":
			return errors.New("sdk rejected")
		default:
			return nil
		}
	}

	router := mux.NewRouter()
	router.HandleFunc("/api/sessions/{session_id}/background-work", api.handleGetSessionBackgroundWork).Methods("GET")
	router.HandleFunc("/api/sessions/{session_id}/background-work/{tool_call_id}/background", api.handleBackgroundSessionCommand).Methods("POST")
	call := func(method, path, user string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		r = r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: user}))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}

	// Outsider cannot move a running command and gets 404 (no existence leak).
	if w := call("POST", "/api/sessions/chat-a/background-work/tool-1/background", "mallory"); w.Code != http.StatusNotFound || len(calls) != 0 {
		t.Fatalf("outsider background: code=%d calls=%v", w.Code, calls)
	}
	// Owner sees can_background_command=true in GET /background-work.
	w := call("GET", "/api/sessions/chat-a/background-work", "alice")
	var listBody struct {
		CanBackgroundCommand bool `json:"can_background_command"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listBody); err != nil || !listBody.CanBackgroundCommand {
		t.Fatalf("owner background-work capability: code=%d body=%s", w.Code, w.Body.String())
	}
	// Owner succeeds on explicit tool_call_id.
	if w := call("POST", "/api/sessions/chat-a/background-work/tool-1/background", "alice"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"backgrounded":true`) {
		t.Fatalf("owner background tool-1: code=%d body=%s", w.Code, w.Body.String())
	}
	// "_active" translates to empty toolCallID (background active foreground Bash command).
	if w := call("POST", "/api/sessions/chat-a/background-work/_active/background", "alice"); w.Code != http.StatusOK {
		t.Fatalf("owner background _active: code=%d body=%s", w.Code, w.Body.String())
	}
	// Not found returns 404; generic failure returns 409.
	if w := call("POST", "/api/sessions/chat-a/background-work/missing/background", "alice"); w.Code != http.StatusNotFound {
		t.Fatalf("missing command: code=%d body=%s", w.Code, w.Body.String())
	}
	if w := call("POST", "/api/sessions/chat-a/background-work/broken/background", "alice"); w.Code != http.StatusConflict {
		t.Fatalf("failed background: code=%d body=%s", w.Code, w.Body.String())
	}
	want := []string{"chat-a/tool-1", "chat-a/", "chat-a/missing", "chat-a/broken"}
	if strings.Join(calls, ",") != strings.Join(want, ",") {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
}
