package browser

import (
	"context"
	"encoding/json"
	"github.com/gorilla/websocket"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/browserrelay"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestWorkflowBrowserSurvivesWorkflowCleanupAndCaptureProtectsLifetime(t *testing.T) {
	session := common.WorkflowBrowserSessionNamespace("Workflow/one") + "--browser"
	tracker := &SessionTracker{sessions: map[string]*browserSessionInfo{}}
	tracker.Touch(session, "builder", "run")
	tracker.Touch(session, "step", "run")
	tracker.SetCapture(session, true, "run", "Workflow/one")
	tracker.CloseAllForWorkflow("run", nil)
	if tracker.Count() != 1 || !tracker.Recording(session) {
		t.Fatal("workflow completion discarded shared browser/capture")
	}
	if len(tracker.RemoveAllForAgent("step")) != 0 {
		t.Fatal("agent cleanup discarded user browser")
	}
	if got := tracker.GetOldestSession(); got != "" {
		t.Fatal("active recording eligible for eviction")
	}
	if tracker.CaptureConflict(session, "run", "Workflow/one", "click") != "" {
		t.Fatal("own run blocked")
	}
	for _, command := range []string{"close", "reset"} {
		if tracker.CaptureConflict(session, "run", "Workflow/one", command) == "" {
			t.Fatal("recording can be destroyed")
		}
	}
	if tracker.CaptureConflict(session, "other", "Workflow/one", "click") == "" {
		t.Fatal("unrelated run can contaminate footage")
	}
	tracker.SetCapture(session, false, "", "")
	if tracker.CaptureConflict(session, "other", "Workflow/two", "click") != "" {
		t.Fatal("finished recording blocks browser")
	}
}
func TestWorkflowBrowserCommandsShareGateAcrossUsersAndChatAliases(t *testing.T) {
	for _, id := range []string{"one", "two"} {
		common.BindSessionBrowserIsolationForWorkflow(id, "Workflow/research")
		defer common.ClearSessionShellConfig(id)
	}
	release, err := AcquireBrowserAutomation(context.Background(), common.ResolveBrowserSessionID("one", "main"))
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if other, err := AcquireBrowserAutomation(ctx, common.ResolveBrowserSessionID("two", "ai-news")); err == nil {
		other()
		t.Fatal("same workflow's commands ran concurrently")
	}
	other, err := AcquireBrowserAutomation(context.Background(), common.SessionBrowserSessionNamespace("other-chat")+"--browser")
	if err != nil {
		t.Fatal(err)
	}
	other()
}

func TestProductWorkspaceBrowserIsNotCollapsedIntoSharedBrowser(t *testing.T) {
	t.Setenv("AGENT_BROWSER_SHARED_PROFILE", "/data/browser-profile")
	t.Setenv("AGENT_BROWSER_CDP_ENABLED", "false")
	const owner = "crew-chat"
	common.BindSessionBrowserIsolationForProject(owner, "_users/alice/Chats/Work/projects/crew-a")
	defer common.ClearSessionShellConfig(owner)
	expected := common.ResolveBrowserSessionID(owner, "default")
	defer GetSessionTracker().Remove(expected)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req ShellExecuteRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if !strings.Contains(req.Command, "--session "+expected) || strings.Contains(req.Command, "--session "+SharedSessionName) {
			t.Errorf("Crew browser collapsed into shared runtime: %s", req.Command)
		}
		if !strings.Contains(req.Command, "/data/browser-profile-projects/"+expected) {
			t.Errorf("Crew browser did not receive an isolated persistent profile: %s", req.Command)
		}
		_ = json.NewEncoder(w).Encode(APIResponse{Success: true, Data: ShellExecuteResponse{Stdout: `{"success":true}`, ExitCode: 0}})
	}))
	defer server.Close()

	ctx := context.WithValue(context.Background(), common.ChatSessionIDKey, owner)
	if _, err := NewExecutor(NewClient(server.URL)).HandleAgentBrowser(ctx, map[string]interface{}{
		"session": "default", "command": "open", "args": []interface{}{"https://example.com"},
	}); err != nil {
		t.Fatal(err)
	}
	for _, item := range GetSessionTracker().ActiveSessions() {
		if item["browser_session"] == expected && item["last_action"] != "Opened https://example.com" {
			t.Fatalf("last action = %q", item["last_action"])
		}
	}
}

func TestDescribeBrowserActionNeverLeaksValues(t *testing.T) {
	for _, c := range []struct {
		command string
		args    []string
		want    string
	}{
		{"open", []string{"https://user:pw@example.com/login?token=abc#frag"}, "Opened https://example.com/login"},
		{"click", []string{"@e12"}, `Clicked "@e12"`},
		{"fill", []string{"#password", "hunter2"}, `Typed into "#password"`},
		{"type", []string{"@e3", "secret text"}, `Typed into "@e3"`},
		{"select", []string{"#plan", "enterprise"}, `Selected an option in "#plan"`},
		{"eval", []string{"document.cookie"}, "Ran a script on the page"},
		{"find", []string{"role", "button", "click", "--name", "Sign in"}, `Used "Sign in"`},
		{"press", []string{"Enter"}, "Pressed Enter"},
		{"snapshot", []string{"-i"}, ""},
		{"get", []string{"text", "@e1"}, ""},
	} {
		if got := describeBrowserAction(c.command, c.args); got != c.want {
			t.Errorf("%s %v = %q, want %q", c.command, c.args, got, c.want)
		}
	}
	tracker := &SessionTracker{sessions: map[string]*browserSessionInfo{}}
	tracker.Touch("s", "a", "w")
	tracker.RecordAction("s", "click", []string{"@e1"})
	tracker.RecordAction("s", "snapshot", nil)
	if item := tracker.ActiveSessions()[0]; item["last_action"] != `Clicked "@e1"` || item["last_action_at"] == "" {
		t.Fatalf("read-only command replaced the last action: %v", item)
	}
}

func TestWorkflowBrowserExecutorSharesBuilderWorkflowAndCapture(t *testing.T) {
	t.Setenv("AGENT_BROWSER_SHARED_PROFILE", "/data/browser-profile")
	t.Setenv("AGENT_BROWSER_CDP_ENABLED", "false")
	const parent, child = "routing-builder", "routing-step"
	common.BindSessionBrowserIsolationForWorkflow(parent, "Workflow/demo")
	common.SetSessionBrowserNamespace(child, common.GetSessionShellConfig(parent).BrowserSessionNamespace)
	common.SetSessionBrowserSessionID(child, "old-workflow-specific-browser")
	for _, id := range []string{parent, child} {
		common.SetSessionWorkingDir(id, "Workflow/demo")
		common.SetSessionWorkflowPath(id, "Workflow/demo")
		common.SetSessionFolderGuard(id, []string{"Workflow/demo"}, []string{"Workflow/demo"})
		defer common.ClearSessionShellConfig(id)
	}
	expected := common.ResolveBrowserSessionID(parent, "main")
	defer GetSessionTracker().Remove(expected)
	opens, captures := 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/execute" {
			var req ShellExecuteRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			// Per-conversation tab selection (session_tabs.go) adds `tab` calls
			// in the same browser; count the navigations themselves.
			if strings.Contains(req.Command, " open ") {
				opens++
			}
			if !strings.Contains(req.Command, "--session "+expected) || !strings.Contains(req.Command, "/data/browser-profile-workflows/"+expected) {
				t.Errorf("wrong browser/profile: %s", req.Command)
			}
			_ = json.NewEncoder(w).Encode(APIResponse{Success: true, Data: ShellExecuteResponse{Stdout: `{"success":true}`, ExitCode: 0}})
		} else {
			captures++
			if r.URL.Path != "/api/browser/live/"+expected+"/recording" {
				t.Errorf("capture diverged: %s", r.URL.Path)
			}
			_, _ = w.Write([]byte(`{"recording":false}`))
		}
	}))
	defer server.Close()
	executor := NewExecutor(NewClient(server.URL))
	for i, id := range []string{parent, child} {
		ctx := context.WithValue(context.Background(), common.ChatSessionIDKey, id)
		ctx = context.WithValue(ctx, common.WorkflowSessionIDKey, parent)
		label := []string{"main", "ai-news"}[i]
		for _, cmd := range []string{"open", "capture"} {
			args := []string{"https://example.com"}
			if cmd == "capture" {
				args = []string{"status"}
			}
			if _, err := executor.HandleAgentBrowser(ctx, map[string]interface{}{"command": cmd, "session": label, "args": args}); err != nil {
				t.Fatalf("%s/%s: %v", id, cmd, err)
			}
		}
	}
	if opens != 2 || captures != 2 {
		t.Fatalf("unexpected calls: %d/%d", opens, captures)
	}
}

// Regression for #5448: closing a chat's only visible tab in extension mode
// must close it through the scoped relay target command instead of letting
// agent-browser refuse with "Cannot close the last tab".
func TestExtensionTabCloseLastTabClosesTarget(t *testing.T) {
	m, err := browserrelay.NewPersistent(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	previous := browserrelay.Default
	browserrelay.Default = m
	defer func() {
		m.Close()
		browserrelay.Default = previous
	}()

	const chatSession = "ext-close-last-tab-chat"
	common.BindSessionBrowserIsolationForProject(chatSession, "_users/alice/Crew/ext-close-last-tab")
	common.SetSessionWorkingDir(chatSession, "Crew/ext-close-last-tab")
	defer common.ClearSessionShellConfig(chatSession)
	scope := common.SandboxBrowserSession(chatSession)

	token, err := m.PairForProfile("alice", scope, "Sales", "work")
	if err != nil {
		t.Fatal(err)
	}
	relayServer := httptest.NewServer(http.HandlerFunc(m.ServeExtension))
	defer relayServer.Close()

	extConn, _, err := websocket.DefaultDialer.Dial(
		strings.Replace(relayServer.URL, "http", "ws", 1),
		http.Header{"Origin": []string{"chrome-extension://test"}},
	)
	if err != nil {
		t.Fatal(err)
	}
	defer extConn.Close()

	if err := extConn.WriteJSON(map[string]interface{}{
		"type":     "pair",
		"features": []string{"chat-clients"},
		"token":    token,
		"scope":    scope,
	}); err != nil {
		t.Fatal(err)
	}
	var paired map[string]interface{}
	if err := extConn.ReadJSON(&paired); err != nil || paired["type"] != "paired" {
		t.Fatalf("pair reply: err=%v msg=%v", err, paired)
	}

	var mu sync.Mutex
	var closedTargets []string
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			var msg map[string]interface{}
			if err := extConn.ReadJSON(&msg); err != nil {
				return
			}
			switch msg["type"] {
			case "client-register":
				_ = extConn.WriteJSON(map[string]interface{}{
					"type":      "client-ready",
					"client_id": msg["client_id"],
					"tabs":      1,
				})
			case "target-command":
				targetID, _ := msg["target_id"].(string)
				clientID, _ := msg["client_id"].(string)
				mu.Lock()
				closedTargets = append(closedTargets, targetID)
				mu.Unlock()
				_ = extConn.WriteJSON(map[string]interface{}{
					"type":      "tabs",
					"client_id": clientID,
					"tabs":      0,
				})
				_ = extConn.WriteJSON(map[string]interface{}{
					"type":       "target-result",
					"request_id": msg["request_id"],
					"target_id":  targetID,
				})
			}
		}
	}()

	shellServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req ShellExecuteRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if strings.Contains(req.Command, " tab close") {
			t.Errorf("last-tab close was forwarded to agent-browser CLI: %s", req.Command)
			_ = json.NewEncoder(w).Encode(APIResponse{Success: true, Data: ShellExecuteResponse{Stderr: "Cannot close the last tab", ExitCode: 1}})
			return
		}
		_ = json.NewEncoder(w).Encode(APIResponse{
			Success: true,
			Data: ShellExecuteResponse{
				Stdout:   `{"success":true,"data":{"tabs":[{"tabId":"t1","targetId":"tab-42","url":"https://example.com","active":true}]}}`,
				ExitCode: 0,
			},
		})
	}))
	defer shellServer.Close()

	executor := NewExecutor(NewClient(shellServer.URL), WithBrowserRuntimeConfig(NewBrowserRuntimeConfig("extension", nil)))
	ctx := context.WithValue(context.Background(), common.ChatSessionIDKey, chatSession)
	ctx = context.WithValue(ctx, common.UserIDKey, "alice")

	// Unknown tab reference must fail without closing the live tab.
	if _, err := executor.HandleAgentBrowser(ctx, map[string]interface{}{
		"command": "tab",
		"args":    []interface{}{"close", "t999"},
	}); err == nil || !strings.Contains(err.Error(), "CHROME_TAB_REFERENCE_NOT_FOUND") {
		t.Fatalf("unknown tab close = %v, want CHROME_TAB_REFERENCE_NOT_FOUND", err)
	}
	mu.Lock()
	if len(closedTargets) != 0 {
		t.Fatalf("unknown ref closed targets: %v", closedTargets)
	}
	mu.Unlock()

	// Closing the chat's only tab by its tabId must close target tab-42 via relay.
	out, err := executor.HandleAgentBrowser(ctx, map[string]interface{}{
		"command": "tab",
		"args":    []interface{}{"close", "t1"},
	})
	if err != nil {
		t.Fatalf("close last tab: %v", err)
	}
	if !strings.Contains(out, `"closed":true`) || !strings.Contains(out, `"targetId":"tab-42"`) || !strings.Contains(out, `"remaining":0`) {
		t.Fatalf("unexpected close output: %s", out)
	}
	mu.Lock()
	gotClosed := append([]string(nil), closedTargets...)
	mu.Unlock()
	if len(gotClosed) != 1 || gotClosed[0] != "tab-42" {
		t.Fatalf("closed targets = %v, want [tab-42]", gotClosed)
	}
	extConn.Close()
	<-done
}

// Protects multi-mode browser routing (#5881): a project keeps one primary mode
// and may enable additional modes via browser_also_modes; unenabled modes are
// refused explicitly without silent fallback.
func TestMultiBrowserModeRouting(t *testing.T) {
	cfg := NewBrowserRuntimeConfig("extension", []int{9222}, "cdp", "headless", "extension", "none", "cdp")
	if got := cfg.AlsoModes(); len(got) != 2 || got[0] != "cdp" || got[1] != "headless" {
		t.Fatalf("AlsoModes = %v, want [cdp headless]", got)
	}
	if !cfg.AllowsMode("extension") || !cfg.AllowsMode("cdp") || !cfg.AllowsMode("headless") || cfg.AllowsMode("none") {
		t.Fatalf("AllowsMode mismatch for %v", cfg.AlsoModes())
	}

	// Multiple named CDP ports (#5912): deduplicate, trim names, cap at MaxCDPPorts, resolve by name.
	entries := NormalizeCDPEntries(9222, []CDPEntry{
		{Port: 9222, Name: "  Sales Portal  "},
		{Port: 9223, Name: "Admin"},
		{Port: 9222, Name: "Duplicate"},
		{Port: 9224, Name: "QA"},
		{Port: 9225, Name: "Staging"},
		{Port: 9226, Name: "Overflow"},
	})
	if len(entries) != MaxCDPPorts || entries[0].Name != "Sales Portal" || entries[3].Port != 9225 {
		t.Fatalf("NormalizeCDPEntries = %+v, want 4 entries ending at 9225", entries)
	}
	multiCDP := NewBrowserRuntimeConfig("extension", []int{9222, 9223}, "cdp")
	multiCDP.SetCDPNames(entries)
	if port, ok := multiCDP.CDPPortByName("sales portal"); !ok || port != 9222 {
		t.Fatalf("CDPPortByName(sales portal) = (%d, %v), want (9222, true)", port, ok)
	}
	if port, ok := multiCDP.CDPPortByName("Admin"); !ok || port != 9223 {
		t.Fatalf("CDPPortByName(Admin) = (%d, %v), want (9223, true)", port, ok)
	}

	// Single-mode extension executor refuses explicit cdp and headless requests.
	extOnly := NewExecutor(NewClient("http://127.0.0.1:1"), WithBrowserRuntimeConfig(NewBrowserRuntimeConfig("extension", nil)))
	if _, err := extOnly.HandleAgentBrowser(context.Background(), map[string]interface{}{
		"command": "status",
		"session": "default",
		"browser": "cdp",
	}); err == nil || !strings.Contains(err.Error(), "CDP_NOT_ENABLED") {
		t.Fatalf("cdp without also_mode = %v, want CDP_NOT_ENABLED", err)
	}
	if _, err := extOnly.HandleAgentBrowser(context.Background(), map[string]interface{}{
		"command": "status",
		"session": "default",
		"browser": "headless",
	}); err == nil || !strings.Contains(err.Error(), "HEADLESS_NOT_ENABLED") {
		t.Fatalf("headless without also_mode = %v, want HEADLESS_NOT_ENABLED", err)
	}

	// Single-mode headless executor refuses explicit extension requests.
	headlessOnly := NewExecutor(NewClient("http://127.0.0.1:1"), WithBrowserRuntimeConfig(NewBrowserRuntimeConfig("headless", nil)))
	if _, err := headlessOnly.HandleAgentBrowser(context.Background(), map[string]interface{}{
		"command": "status",
		"session": "default",
		"browser": "Edge",
	}); err == nil || !strings.Contains(err.Error(), "EXTENSION_NOT_ENABLED") {
		t.Fatalf("extension without also_mode = %v, want EXTENSION_NOT_ENABLED", err)
	}

	// Multi-mode extension + headless: when ManagedEnabled(), browser="headless"
	// routes to headless status while default status stays extension.
	if ManagedEnabled() {
		multi := NewExecutor(NewClient("http://127.0.0.1:1"), WithBrowserRuntimeConfig(NewBrowserRuntimeConfig("extension", nil, "headless")))
		out, err := multi.HandleAgentBrowser(context.Background(), map[string]interface{}{
			"command": "status",
			"session": "default",
			"browser": "headless",
		})
		if err != nil {
			t.Fatalf("status browser=headless: %v", err)
		}
		if !strings.Contains(out, `"effective_mode": "headless"`) || !strings.Contains(out, `"also_modes"`) {
			t.Fatalf("unexpected headless status: %s", out)
		}

		// Primary headless + also_modes=["extension"] reports also_modes on default status.
		multiHeadless := NewExecutor(NewClient("http://127.0.0.1:1"), WithBrowserRuntimeConfig(NewBrowserRuntimeConfig("headless", nil, "extension")))
		out, err = multiHeadless.HandleAgentBrowser(context.Background(), map[string]interface{}{
			"command": "status",
			"session": "default",
		})
		if err != nil {
			t.Fatalf("status default headless: %v", err)
		}
		if !strings.Contains(out, `"effective_mode": "headless"`) || !strings.Contains(out, `"extension"`) {
			t.Fatalf("unexpected default headless status: %s", out)
		}
	}
}
