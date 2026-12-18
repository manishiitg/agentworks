package cursorcli

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/multi-llm-provider-go/internal/clisandbox"
	"github.com/manishiitg/multi-llm-provider-go/llmerrors"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/internal/instructions"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/internal/procshutdown"
	"github.com/manishiitg/multi-llm-provider-go/pkg/codingready"
	"github.com/manishiitg/multi-llm-provider-go/pkg/sessiontransfer"
)

// The Cursor SDK transport (CURSOR_CLI_TRANSPORT=sdk) runs the official @cursor/sdk local agent in a
// node bridge, one per chat, kept between turns. It steers a running turn: run.steer adds
// the message at the next safe step (owner decision 2026-10-27, PLAT-872).

//go:embed cursor_sdk_bridge.cjs
var cursorSDKBridge []byte

const cursorSDKMarker = "\x01aw "

type cursorSDKEvent struct {
	DurationMS  int64           `json:"duration_ms"`
	Type        string          `json:"type"`
	InputID     string          `json:"input_id"`
	RunID       string          `json:"run_id"`
	ParentRunID string          `json:"parent_run_id"`
	EventType   string          `json:"event_type"`
	Phase       string          `json:"phase"`
	AgentID     string          `json:"agent_id"`
	Resumed     bool            `json:"resumed"`
	Kind        string          `json:"kind"`
	Text        string          `json:"text"`
	CallID      string          `json:"call_id"`
	Name        string          `json:"name"`
	Status      string          `json:"status"`
	Args        json.RawMessage `json:"args"`
	Result      json.RawMessage `json:"result"`
	Usage       *cursorSDKUsage `json:"usage"`
	ID          string          `json:"id"`
	Accepted    bool            `json:"accepted"`
	Error       string          `json:"error"`
	// Stale is how the bridge cleared a run an earlier bridge left active: cancelled or new_agent.
	Stale      string `json:"stale"`
	StaleAgent string `json:"stale_agent"`
	Action     string `json:"action"`
	// ModelCatalog is how the bridge found the account's default model settings: ok, not_needed, timeout, empty or
	// error; ModelParams the settings it sent.
	ModelCatalog  string `json:"model_catalog"`
	ModelLookupMS *int   `json:"model_lookup_ms"`
	ModelParams   string `json:"model_params"`
	// ModelID and From name a per-message model switch ("model" event, agentworks#3135).
	ModelID string `json:"model_id"`
	From    string `json:"from"`
	// SDKVersion is the @cursor/sdk version the bridge loaded.
	SDKVersion string `json:"sdk_version"`
	// Typed SDK failure details: Go classifies usage and rate limits from them.
	ErrorCode   string `json:"error_code"`
	ErrorName   string `json:"error_name"`
	ErrorStatus int    `json:"error_status"`
	// Context fill from the agent's latest checkpoint ("context"), and compaction outcomes.
	Used          int    `json:"used"`
	Max           int    `json:"max"`
	SummaryStatus string `json:"summary_status"`
	Fallback      bool   `json:"fallback"`
	BeforeUsed    int    `json:"before_used"`
	AfterUsed     int    `json:"after_used"`
	// shell_output: live output of one of Cursor's background shells (#3131); shell_delta: a running
	// shell call's output as Cursor streams it (CallID, Text, Done).
	ShellID string `json:"shell_id"`
	Label   string `json:"label"`
	Dropped bool   `json:"dropped"`
	Done    bool   `json:"done"`
	// reconnect: the SDK's own transport retry (SDK 1.5); Attempt is the 1-based attempt about to start.
	Attempt int `json:"attempt"`
	// mcp_blocked: MCP servers the team's Cursor policy refused; the bridge runs without them.
	Servers []string `json:"servers"`
	// tool_approval (SDK 1.6 onToolApproval): one operation Auto-review asks the attending person about.
	RequestID string          `json:"request_id"`
	Approval  json.RawMessage `json:"approval"`
}

// cursorRememberedParams keeps, per Cursor account and model, the default settings a start found in the account's
// catalog (PLAT-872-93). A later chat sends them itself, so it starts without waiting for the lookup; after a day
// the next start asks Cursor again.
var cursorRememberedParams = struct {
	sync.Mutex
	byKey map[string]cursorParamsEntry
}{byKey: map[string]cursorParamsEntry{}}

type cursorParamsEntry struct {
	params string
	at     time.Time
}

const cursorRememberedParamsTTL = 24 * time.Hour

// cursorAccountKey names the Cursor account a launch uses, from the environment the bridge really gets (the selected
// account's key or login paths replace the adapter's own) plus the login home a confined launch reads.
func (c *CursorCLIAdapter) cursorAccountKey(opts *llmtypes.CallOptions) string {
	sum := sha256.New()
	for _, entry := range llmtypes.MergeCodingAgentSecretEnvironment(buildCursorStructuredEnv(c.apiKey), opts) {
		switch key, _, _ := strings.Cut(entry, "="); key {
		case "CURSOR_API_KEY", "CURSOR_AUTH_TOKEN", "HOME", "XDG_CONFIG_HOME":
			sum.Write([]byte(entry + "\n"))
		}
	}
	if opts != nil && opts.CLISecurity != nil {
		sum.Write([]byte("login=" + strings.TrimSpace(opts.CLISecurity.CredentialHome)))
	}
	return hex.EncodeToString(sum.Sum(nil)[:8])
}

// withRememberedParams adds the remembered settings to a bare model; explicit settings are kept.
func withRememberedParams(model map[string]any, account string, now time.Time) (map[string]any, bool) {
	if _, explicit := model["params"]; explicit {
		return model, false
	}
	id, _ := model["id"].(string)
	cursorRememberedParams.Lock()
	entry, ok := cursorRememberedParams.byKey[account+"\x00"+id]
	cursorRememberedParams.Unlock()
	if !ok || entry.params == "" || now.Sub(entry.at) > cursorRememberedParamsTTL {
		return model, false
	}
	return cursorSDKModel(id + "[" + entry.params + "]"), true
}

func rememberParams(account, id, params string, now time.Time) {
	if params == "" {
		return
	}
	cursorRememberedParams.Lock()
	cursorRememberedParams.byKey[account+"\x00"+id] = cursorParamsEntry{params: params, at: now}
	cursorRememberedParams.Unlock()
}

type cursorSDKUsage struct {
	InputTokens      int  `json:"inputTokens"`
	OutputTokens     int  `json:"outputTokens"`
	CacheReadTokens  int  `json:"cacheReadTokens"`
	CacheWriteTokens int  `json:"cacheWriteTokens"`
	TotalTokens      int  `json:"totalTokens"`
	ReasoningTokens  *int `json:"reasoningTokens,omitempty"`
}

type cursorSDKProcess struct {
	images      map[string]*cursorImageSource
	imageActive bool
	observe     func(cursorSDKEvent)
	cmd         *exec.Cmd
	stdin       io.WriteCloser
	writeMu     sync.Mutex
	events      chan cursorSDKEvent
	done        chan struct{}
	exited      chan struct{}
	process     *llmtypes.AgentProcess
	once        sync.Once
	mu          sync.Mutex
	err         error
	acks        map[string]chan bool
	stop        context.CancelFunc
	// liveShell batches the live output of this bridge's running shell calls (shell_delta).
	liveShell *llmtypes.BackgroundOutputStream
}

type cursorSDKSession struct {
	turnMu      sync.Mutex
	mu          sync.Mutex
	proc        *cursorSDKProcess
	agentID     string
	cwd, model  string
	account     string // the Cursor account the bridge runs as (remembered model settings)
	fingerprint [32]byte
	// Context fill Cursor last reported for this agent: tokens used of the window (0 = unknown).
	contextUsed, contextWindow int
	// parts names which launch setting changed when the process is replaced (#2886).
	parts        map[string][32]byte
	instructions instructions.Tracker
	idle         *time.Timer
	hasHistory   bool
	running      bool
	prompted     bool // the bridge has this turn's prompt: a steer handed over now cannot be lost to a failed launch
	// lostResume: the native Cursor agent that was missing on resume and replaced
	// with a fresh agent; the next non-slash prompt carries the recovered context (#5598).
	lostResume string
}

var cursorSDKSharedStoreStart sync.Mutex

var cursorSDKSessions = struct {
	sync.Mutex
	sessions map[string]*cursorSDKSession
}{sessions: map[string]*cursorSDKSession{}}

func (p *cursorSDKProcess) send(v any) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if stream, ok := v.(cursorSDKStreamingParams); ok {
		err := stream.writeJSON(p.stdin)
		if err == nil {
			_, err = io.WriteString(p.stdin, "\n")
		}
		if err != nil {
			p.finish(fmt.Errorf("Cursor image frame write failed"))
		}
		return err
	}
	return json.NewEncoder(p.stdin).Encode(v)
}

func (p *cursorSDKProcess) finish(err error) {
	p.once.Do(func() {
		p.clearImages()
		p.mu.Lock()
		p.err = err
		p.mu.Unlock()
		close(p.done)
		p.stop()
		if p.cmd.Process != nil {
			_ = procshutdown.KillGroup(p.cmd.Process.Pid)
		}
		_ = p.stdin.Close()
	})
}

func (p *cursorSDKProcess) failure() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return p.err
	}
	return fmt.Errorf("Cursor SDK bridge closed")
}

// close lets the bridge cancel its in-flight run before it is killed: a SIGKILL first left the run
// active in Cursor's agent store, and every later turn of that chat failed "already has active run".
func (p *cursorSDKProcess) close() {
	_ = p.stdin.Close()
	select {
	case <-p.exited:
	case <-time.After(5 * time.Second):
	}
	p.finish(fmt.Errorf("Cursor SDK bridge closed"))
	<-p.exited
}

// read keeps only marked protocol lines: the SDK logs to the same stdout, and that text is never kept.
func (p *cursorSDKProcess) read(stdout io.Reader) {
	defer func() {
		if p.observe != nil {
			p.observe(cursorSDKEvent{Type: "helper_runtime_closed"})
		}
	}()
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line, ok := bytes.CutPrefix(scanner.Bytes(), []byte(cursorSDKMarker))
		if !ok {
			continue
		}
		var event cursorSDKEvent
		if err := json.Unmarshal(line, &event); err != nil {
			p.finish(fmt.Errorf("invalid Cursor SDK bridge event: %w", err))
			return
		}
		if event.Type == "image_notice" {
			p.imageNotice(event.InputID)
			continue
		}
		if event.Type == "image_fetch" {
			p.fetchImages(event)
			continue
		}
		if event.Type == "background_meta" || event.Type == "helper" || event.Type == "shell_output" || event.Type == "shell_delta" || event.Type == "helper_progress" || event.Type == "send_aborted" {
			// Metadata never enters the foreground event queue: the bridge
			// can report a late signal when no prompt is consuming it.
			if p.observe != nil {
				p.observe(event)
			}
			continue
		}
		if event.Type == "steer_accepted" || event.Type == "shell_stopped" {
			p.mu.Lock()
			ack := p.acks[event.ID]
			delete(p.acks, event.ID)
			p.mu.Unlock()
			if ack != nil {
				ack <- event.Accepted
			}
			continue
		}
		select {
		case p.events <- event:
		case <-p.done:
			return
		}
	}
	if err := scanner.Err(); err != nil {
		p.finish(fmt.Errorf("read Cursor SDK bridge: %w", err))
	}
}

// cursorSDKEntry checks the explicit path, managed CLI prefix, then global npm root.
func cursorSDKEntry() (string, error) {
	if path := strings.TrimSpace(os.Getenv("CURSOR_SDK_PATH")); path != "" {
		if _, err := os.Stat(path); err != nil {
			return "", errors.New("Cursor needs a component that is unavailable. Update the app and try again")
		}
		return filepath.Abs(path)
	}
	if binary, err := exec.LookPath("cursor-agent"); err == nil {
		path := filepath.Join(filepath.Dir(binary), "..", "lib", "node_modules", "@cursor", "sdk", "dist", "cjs", "index.js")
		if _, err := os.Stat(path); err == nil {
			return path, nil
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "npm", "root", "-g").Output(); err == nil {
		path := filepath.Join(strings.TrimSpace(string(out)), "@cursor", "sdk", "dist", "cjs", "index.js")
		if _, err := os.Stat(path); err == nil {
			return path, nil
		}
	}
	return "", errors.New("Cursor needs a component that isn't installed. Update the app and try again")
}

// cursorSDKModel turns a Cursor selector ("claude-opus-4-8[effort=high,fast=false]") into the SDK's
// {id, params} form.
func cursorSDKModel(selector string) map[string]any {
	base, parameters, ok := strings.Cut(strings.TrimSpace(selector), "[")
	model := map[string]any{"id": base}
	if !ok {
		return model
	}
	params := []map[string]string{}
	for _, setting := range strings.Split(strings.TrimSuffix(parameters, "]"), ",") {
		if key, value, found := strings.Cut(strings.TrimSpace(setting), "="); found && key != "" {
			params = append(params, map[string]string{"id": key, "value": value})
		}
	}
	if len(params) > 0 {
		model["params"] = params
	}
	return model
}

func (c *CursorCLIAdapter) launchSDK(ctx context.Context, opts *llmtypes.CallOptions, cwd, owner, system, model, resume string) (*cursorSDKProcess, string, bool, error) {
	if err := llmtypes.PrepareCodingSDK(ctx, "cursor-cli", opts.StreamChan); err != nil {
		return nil, "", false, err
	}
	// Rules, MCP and skills go to the private runtime for a Crew bound to a person's own
	// folder (PLAT-856-145), never .cursor/ inside that folder.
	artifacts := llmtypes.CLIArtifactDirectory(opts, cwd)
	privateArtifacts := ""
	// A server chat's working folder is already its own runtime folder (…/cli-runtimes/v1/<id>), private to that
	// chat: its .cursor files stay there, where the SDK reads the project's MCP servers and tool permissions.
	// Moving them out (a temporary folder passed as local.dirs) left the SDK without api-bridge on Linux servers:
	// "MCP server does not exist: api-bridge" on every tool call (PLAT-872-97).
	if artifacts == cwd && !cursorChatRuntimeFolder(cwd) {
		// Never write this chat's .cursor files into the working folder either: the SDK merges the MCP
		// servers of every project folder it loads, so a folder two chats share gave each chat the other's
		// servers. This chat's own folder is passed as an extra root (local.dirs), as with a private runtime.
		dir, err := os.MkdirTemp("", "agentworks-cursor-chat-*")
		if err != nil {
			return nil, "", false, err
		}
		privateArtifacts, artifacts = dir, dir
	}
	ensureMetadata(opts)
	opts.Metadata.Custom[metadataKeySDKSubagents] = true
	cleanup, err := prepareCursorProjectFiles(artifacts, system, opts, owner)
	if err != nil {
		if privateArtifacts != "" {
			_ = os.RemoveAll(privateArtifacts)
		}
		return nil, "", false, err
	}
	if privateArtifacts != "" {
		cleanup = func(inner func()) func() { return func() { inner(); _ = os.RemoveAll(privateArtifacts) } }(cleanup)
	}
	storeRoot := ""
	if llmtypes.CLIHasPrivateRuntime(opts) {
		storeRoot, err = sessiontransfer.PathDirectory(opts.CLIRuntimeDir, ".sandbox-cache/cursor-sdk-state", true)
		if err != nil {
			cleanup()
			return nil, "", false, err
		}
	}
	if skills := llmtypes.AttachedSkillsFromOptions(opts); len(skills) > 0 {
		if err = c.ProjectSkills(artifacts, skills); err != nil {
			cleanup()
			return nil, "", false, err
		}
	}
	entry, err := cursorSDKEntry()
	if err != nil {
		cleanup()
		return nil, "", false, err
	}
	node, err := exec.LookPath("node")
	if err != nil {
		cleanup()
		return nil, "", false, fmt.Errorf("Cursor SDK requires Node.js: %w", err)
	}
	dir, err := os.MkdirTemp("", "cursor-sdk-*")
	if err != nil {
		cleanup()
		return nil, "", false, err
	}
	cleanup = func(inner func()) func() { return func() { inner(); _ = os.RemoveAll(dir) } }(cleanup)
	bridge := filepath.Join(dir, "bridge.cjs")
	if err = os.WriteFile(bridge, cursorSDKBridge, 0o600); err != nil {
		cleanup()
		return nil, "", false, err
	}
	processCtx, stop := context.WithCancel(context.Background())
	cmd := exec.CommandContext(processCtx, node, bridge, entry)
	cmd.Dir = cwd
	procshutdown.SetGroup(cmd)
	procshutdown.KillGroupOnCancel(cmd)
	cmd.Env = append(llmtypes.MergeCodingAgentSecretEnvironment(buildCursorStructuredEnv(c.apiKey), opts), "NO_OPEN_BROWSER=1")
	if llmtypes.CLIHasPrivateRuntime(opts) {
		configDir, configErr := prepareCursorPrivateRuntime(opts, cmd.Env)
		if configErr != nil {
			stop()
			cleanup()
			return nil, "", false, configErr
		}
		cmd.Env = append(cmd.Env, "CURSOR_CONFIG_DIR="+configDir)
	}
	// Clear any stale readiness marker before building Landlock reads and launching a fresh SDK bridge.
	if opts != nil && opts.Metadata != nil {
		_ = codingready.PrepareColdLaunch(codingready.MCPReadyFileFromMetadata(opts.Metadata.Custom))
	}
	// The agent loop runs in node itself, so node is the confined process (no spawned CLI child).
	sdkPackages := cursorSDKReadRoot(entry)
	reads := append(cursorLandlockReads(opts, nil, cwd), bridge, sdkPackages, artifacts)
	sandboxCleanup, err := clisandbox.LandlockCmd(opts.CLISecurity, cmd, cwd, reads, nil)
	if err != nil {
		stop()
		cleanup()
		return nil, "", false, err
	}
	allCleanup := func() { sandboxCleanup(); cleanup() }
	stderr := &clisandbox.StderrTail{}
	cmd.Stderr = stderr
	// The SDK reports MCP server and tool-host start failures only on stderr. Keep its MCP, error and warning
	// lines (bounded), or a missing bridge or a tool host that cannot start leaves no reason in the log.
	if c.logger != nil {
		cmd.Stderr = io.MultiWriter(stderr, &cursorSDKStderrLog{logger: c.logger, owner: owner})
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		stop()
		allCleanup()
		return nil, "", false, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stop()
		stdin.Close()
		allCleanup()
		return nil, "", false, err
	}
	p := &cursorSDKProcess{cmd: cmd, stdin: stdin, events: make(chan cursorSDKEvent, 4096), done: make(chan struct{}), exited: make(chan struct{}), acks: map[string]chan bool{}, stop: stop, process: llmtypes.NewAgentProcess("cursor-cli", owner), liveShell: llmtypes.NewBackgroundOutputStream("cursor-cli", owner)}
	observeHelpers := c.sdkHelperObserver(owner)
	p.observe = func(event cursorSDKEvent) {
		if event.Type == "shell_output" {
			recordCursorShellOutput(owner, p, event)
			return
		}
		if event.Type == "shell_delta" {
			recordCursorShellDelta(p.liveShell, event)
			return
		}
		if event.Type == "helper_progress" {
			recordCursorHelperProgress(owner, event.AgentID, event)
			return
		}
		if event.Type == "send_aborted" {
			// Stop while the turn was still starting: the SDK cancels the run it was starting (1.6.1 send signal).
			if c.logger != nil {
				c.logger.Infof("[CURSOR_SDK] event=send_aborted owner=%s reason=%s", owner, event.Action)
			}
			return
		}
		if event.Type == "helper_runtime_closed" {
			endCursorShells(owner, p)
			endCursorHelpers(owner)
		}
		if event.Type == "helper" || event.Type == "helper_runtime_closed" {
			observeHelpers(event)
			return
		}
		if c.logger != nil {
			c.logger.Infof("[CURSOR_BACKGROUND] owner=%s agent=%s run=%s parent_run=%s call=%s action=observed kind=%s event=%s status=%s phase=%s", owner, event.AgentID, event.RunID, event.ParentRunID, event.CallID, event.Kind, event.EventType, event.Status, event.Phase)
		}
	}

	if err = cmd.Start(); err != nil {
		stop()
		stdin.Close()
		stdout.Close()
		allCleanup()
		return nil, "", false, err
	}
	go p.read(stdout)
	go func() {
		err := cmd.Wait()
		if err == nil {
			err = fmt.Errorf("Cursor SDK bridge exited")
		}
		// The launcher's own refusal (a slot launch, PLAT-872-86) is only on stderr; without it an exit read as a bare 125.
		if tail := strings.TrimSpace(stderr.String()); tail != "" {
			err = fmt.Errorf("%w: %s", err, tail)
		}
		exitReason := "process_exited"
		if processCtx.Err() != nil {
			exitReason = "stopped"
		}
		p.process.Exited(c.logger, exitReason)
		p.finish(err)
		allCleanup()
		close(p.exited)
	}()
	account := c.cursorAccountKey(opts)
	startModel, remembered := withRememberedParams(cursorSDKModel(model), account, time.Now())
	start := map[string]any{"type": "start", "cwd": cwd, "model": startModel}
	if storeRoot != "" {
		start["store_root"] = storeRoot
		if resume != "" && len(opts.CodingProviderHistory) == 0 {
			start["require_native_resume"] = true
		}
		if _, err := os.Stat(filepath.Join(storeRoot, ".agentworks-native-handoff.json")); err == nil {
			start["require_native_resume"] = resume != ""
		}
	}
	if artifacts != cwd {
		start["dirs"] = []string{artifacts}
	}
	if llmtypes.CodingAgentAutoReviewForSession(ctx, owner) {
		start["auto_review"] = true
	}
	// Seatbelt already confines this bridge on a Mac, and macOS refuses Cursor's own sandbox inside it: with a
	// ~/.cursor/sandbox.json every tool failed before it ran ("Tool failed", "Command failed to spawn").
	if cursorSandboxUnderSeatbelt(opts, "") == "disabled" {
		start["sandbox_off"] = true
		if c.logger != nil {
			c.logger.Infof("[CURSOR_SDK] event=own_sandbox_off owner=%s reason=seatbelt user_sandbox_config=%t", owner, cursorUserSandboxConfig())
		}
	}
	// Pass this chat's own MCP servers (with the AgentWorks bridge) explicitly, from the files prepared for
	// it above. Those files are always in this chat's own folder (never a shared working folder): the SDK
	// merges the MCP servers of every project folder it loads.
	if raw, readErr := os.ReadFile(filepath.Join(artifacts, ".cursor", "mcp.json")); readErr == nil {
		var mcp struct {
			Servers map[string]any `json:"mcpServers"`
		}
		if json.Unmarshal(raw, &mcp) == nil && len(mcp.Servers) > 0 {
			start["mcp_servers"] = mcp.Servers
		}
	}
	// Only an SDK agent handle can be resumed; any other ID starts a new agent with saved history.
	if strings.HasPrefix(resume, "agent-") {
		start["agent_id"] = resume
	}
	if mode := cursorMetaString(opts, MetadataKeyMode); mode == "plan" {
		start["mode"] = mode
	}
	mcpOnly := cursorMetaBool(opts, MetadataKeyDenyBuiltinTools) && !cursorFullNativeFromOptions(opts)
	if mcpOnly {
		start["tools"] = []string{"mcp"}
	}
	// The person's own ~/.cursor/agents, which the SDK never loads itself (Cursor-app parity).
	userAgents := cursorStartUserSubagents(opts, cmd.Env, cwd, mcpOnly, os.Getenv("MULTI_USER_MODE") == "true", serverHomeDir())
	if len(userAgents.agents) > 0 {
		start["agents"] = userAgents.agents
	}
	c.logUserSubagents(owner, userAgents)
	if storeRoot == "" {
		// Without a private runtime every bridge opens the SDK's one shared store; two opening it at the same
		// moment fail with "database is locked". Start them one at a time; runs still go in parallel.
		cursorSDKSharedStoreStart.Lock()
		defer cursorSDKSharedStoreStart.Unlock()
	}
	if err = p.send(start); err != nil {
		p.close()
		return nil, "", false, err
	}
	readyCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	select {
	case event := <-p.events:
		if event.Type != "ready" || event.AgentID == "" {
			p.close()
			if err := cursorSDKFailure(event.Error, event.ErrorCode, event.ErrorName, event.ErrorStatus, model, time.Now()); err != nil {
				return nil, "", false, err
			}
			return nil, "", false, fmt.Errorf("Cursor SDK did not start: %s", event.Error)
		}
		if event.Stale != "" && c.logger != nil {
			c.logger.Infof("[CURSOR_SDK] stale_active_run agent=%s action=%s new=%s", event.StaleAgent, event.Stale, event.AgentID)
		}
		catalog := event.ModelCatalog
		if remembered {
			catalog = "remembered"
		} else if catalog == "ok" {
			rememberParams(account, startModel["id"].(string), event.ModelParams, time.Now())
		}
		if c.logger != nil {
			servers, _ := start["mcp_servers"].(map[string]any)
			names := make([]string, 0, len(servers))
			for name := range servers {
				names = append(names, name)
			}
			sort.Strings(names)
			// Names only: which MCP servers this agent was given ("MCP server does not exist" shows here).
			c.logger.Infof("[CURSOR_SDK] mcp agent=%s servers=%v artifacts_private=%t", event.AgentID, names, artifacts != cwd)
			lookup := "-"
			if event.ModelLookupMS != nil {
				lookup = fmt.Sprintf("%dms", *event.ModelLookupMS)
			}
			sdkVersion := event.SDKVersion
			if sdkVersion == "" {
				sdkVersion = "-"
			}
			c.logger.Infof("[CURSOR_SDK] start agent=%s sdk=%s model=%s catalog=%s lookup=%s params=%q", event.AgentID, sdkVersion, startModel["id"], catalog, lookup, event.ModelParams)
			c.logger.Infof("[CURSOR_BACKGROUND] owner=%s agent=%s action=skipped reason=detached_shell_wake_unavailable policy=foreground_wait", owner, event.AgentID)
		}
		return p, event.AgentID, event.Resumed, nil
	case <-p.done:
		return nil, "", false, p.failure()
	case <-readyCtx.Done():
		p.close()
		return nil, "", false, readyCtx.Err()
	}
}

func closeCursorSDKInstance(owner string, expected *cursorSDKSession) {
	cursorSDKSessions.Lock()
	s := cursorSDKSessions.sessions[owner]
	if expected != nil && s != expected {
		cursorSDKSessions.Unlock()
		return
	}
	delete(cursorSDKSessions.sessions, owner)
	cursorSDKSessions.Unlock()
	if s != nil {
		s.mu.Lock()
		p := s.proc
		if s.idle != nil {
			s.idle.Stop()
		}
		s.mu.Unlock()
		if p != nil {
			p.close()
		}
	}
}

func (c *CursorCLIAdapter) generateContentSDK(ctx context.Context, messages []llmtypes.MessageContent, opts *llmtypes.CallOptions) (response *llmtypes.ContentResponse, err error) {
	if opts.StreamChan != nil {
		defer close(opts.StreamChan)
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Minute)
	defer cancel()
	emit := func(chunk llmtypes.StreamChunk) {
		if opts.StreamChan != nil {
			select {
			case opts.StreamChan <- chunk:
			case <-ctx.Done():
			}
		}
	}
	cwd := cursorWorkingDirFromOptions(opts)
	if cwd == "" {
		if cwd, err = os.Getwd(); err != nil {
			return nil, err
		}
	}
	if cwd, err = filepath.Abs(cwd); err != nil {
		return nil, err
	}
	owner := cursorInteractiveSessionIDFromOptions(opts)
	if owner == "" {
		owner = fmt.Sprintf("cursor-sdk-%d", time.Now().UnixNano())
	}
	ctx = llmtypes.ScopeCodingAgentQuestions(ctx, "cursor-cli", owner)
	system, conversation := splitCursorSystemPrompt(messages)
	if system == "" {
		system = llmtypes.CodingProviderLaunchSystemPromptFromOptions(opts)
	}
	// PLAT-746-999: the SDK finishes the run without notifying us when a detached shell exits.
	if system != "" {
		system += "\n\n"
	}
	system += "For shell commands expected to finish within about 10 minutes, wait in the foreground until they finish; detached shell completion does not wake this chat."
	model := cursorModelWithReasoning(cursorCLIModelForLaunch(c.modelID), opts)
	if override := cursorMetaString(opts, MetadataKeyCursorModel); override != "" {
		model = cursorModelWithReasoning(override, opts)
	}
	// agentworks#3135: the model is not a launch setting. A changed model keeps this chat's bridge and native
	// agent; the next message is sent with it (SDK send({ model })).
	// Instruction changes go in the turn message via instructions.Tracker instead of restarting (#4560).
	config := map[string]any{"cwd": cwd, "runtime": opts.CLIRuntimeDir, "instructions_empty": strings.TrimSpace(system) == "", "env": llmtypes.MergeCodingAgentSecretEnvironment(buildCursorStructuredEnv(c.apiKey), opts), "security": opts.CLISecurity}
	if opts.Metadata != nil {
		for k, v := range opts.Metadata.Custom {
			if k != MetadataKeyResumeSessionID && k != llmtypes.CodingProviderLaunchOnlyMetadataKey && k != MetadataKeyCursorModel && k != llmtypes.CodingProviderIdleCompactMetadataKey && k != llmtypes.CodingProviderLaunchSystemPromptMetadataKey && k != llmtypes.AttachedSkillsMetadataKey {
				config[k] = v
			}
		}
	}
	// Auto-review (the chat's access mode): Cursor's own classifier runs safe tool calls and refuses the rest.
	// It is a launch setting, so a changed mode restarts the bridge, which resumes the same Cursor agent.
	if llmtypes.CodingAgentAutoReviewForSession(ctx, owner) {
		config["auto_review"] = true
	}
	raw, err := json.Marshal(config)
	if err != nil {
		return nil, err
	}
	fingerprint := sha256.Sum256(raw)
	parts := llmtypes.AgentProcessDigests(config)
	cursorSDKSessions.Lock()
	s := cursorSDKSessions.sessions[owner]
	if s == nil {
		s = &cursorSDKSession{}
		cursorSDKSessions.sessions[owner] = s
	}
	cursorSDKSessions.Unlock()
	if !s.turnMu.TryLock() {
		return nil, fmt.Errorf("Cursor is already working; queue this message")
	}
	defer s.turnMu.Unlock()
	// The turn takes steering from its first moment, including while the bridge starts and before the
	// prompt is sent: a message 2s in otherwise fell back to an after-turn injection (server A 2026-10-27).
	s.mu.Lock()
	s.running = true
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.running, s.prompted = false, false; s.mu.Unlock() }()
	s.mu.Lock()
	if s.idle != nil {
		s.idle.Stop()
	}
	p, agentID, old, hasHistory, oldParts := s.proc, s.agentID, s.fingerprint, s.hasHistory, s.parts
	s.mu.Unlock()
	defer func() {
		if !cursorPersistentInteractiveFromOptions(opts) || err != nil {
			closeCursorSDKInstance(owner, s)
			return
		}
		s.mu.Lock()
		s.idle = time.AfterFunc(cursorInteractiveIdleTimeout(), func() {
			if s.turnMu.TryLock() {
				defer s.turnMu.Unlock()
				closeCursorSDKInstance(owner, s)
			}
		})
		s.mu.Unlock()
	}()
	resume := cursorResumeSessionIDFromOptions(opts)
	idleCompact := llmtypes.CodingProviderIdleCompactFromOptions(opts)
	if idleCompact && p == nil && resume == "" && agentID == "" {
		return llmtypes.IdleCompactSkipResponse("cursor-cli", llmtypes.IdleCompactReasonNoSession), nil
	}
	launchReason := "first"
	if p != nil {
		select {
		case <-p.done:
			p.close()
			p = nil
			launchReason = "process_exited"
		default:
		}
	}
	if p != nil && (old != fingerprint || (resume != "" && resume != agentID)) {
		launchReason = "other_conversation"
		if old != fingerprint {
			launchReason = "launch_changed:" + llmtypes.AgentProcessChanged(oldParts, parts)
		}
		p.close()
		p = nil
	}
	if p == nil {
		if old != ([32]byte{}) && old != fingerprint {
			agentID = ""
		}
		if resume != "" {
			agentID = resume
		}
		requested := agentID
		var resumed bool
		if p, agentID, resumed, err = c.launchSDK(ctx, opts, cwd, owner, system, model, agentID); err != nil {
			return nil, err
		}
		hasHistory = resumed
		s.mu.Lock()
		s.proc, s.agentID, s.cwd, s.model, s.fingerprint, s.hasHistory, s.parts = p, agentID, cwd, model, fingerprint, hasHistory, parts
		s.account, s.contextUsed, s.contextWindow = c.cursorAccountKey(opts), 0, 0
		s.mu.Unlock()
		s.instructions.Started(system)
		p.process.Launched(c.logger, launchReason)
		if requested != "" && !resumed {
			s.mu.Lock()
			s.lostResume = requested
			s.mu.Unlock()
			if c.logger != nil {
				c.logger.Infof("[CURSOR_SDK] resume_missing fallback=new chat=%q requested=%q new=%q", owner, requested, agentID)
			}
		}
		if opts.OnCodingProviderSession != nil {
			opts.OnCodingProviderSession(cursorSDKSessionHandle(s))
		}
	} else {
		p.process.Reused(c.logger, "launch_unchanged")
	}
	if llmtypes.CodingProviderLaunchOnlyFromOptions(opts) {
		return cursorSDKResponse(s, "", nil), nil
	}
	if idleCompact {
		if !hasHistory {
			return llmtypes.IdleCompactSkipResponse("cursor-cli", llmtypes.IdleCompactReasonNothing), nil
		}
		resp, compactErr := c.compactSDK(ctx, s, p, emit)
		if compactErr == nil {
			s.instructions.Compacted()
		}
		return resp, compactErr
	}
	// The model chosen for this message, when it differs from the one the bridge runs.
	var switchModel map[string]any
	s.mu.Lock()
	if model != s.model {
		switchModel, _ = withRememberedParams(cursorSDKModel(model), s.account, time.Now())
	}
	s.mu.Unlock()
	resumePrompt := ""
	if hasHistory {
		resumePrompt = agentID
	} else if len(opts.CodingProviderHistory) > 0 {
		_, conversation = splitCursorSystemPrompt(opts.CodingProviderHistory)
	}
	conversation, goal, endGoal, goalErr := cursorGoalTurn(ctx, owner, conversation)
	if goalErr != nil {
		return nil, goalErr
	}
	prompt := buildCursorStructuredPrompt("", conversation, resumePrompt)
	ctx = cursorSDKImageContext(ctx, owner, conversation)
	if strings.TrimSpace(prompt) == "" && len(llmtypes.NativeImageInputsForSession(ctx, owner)) == 0 {
		return nil, fmt.Errorf("Cursor prompt is empty")
	}
	s.mu.Lock()
	lost := s.lostResume
	s.mu.Unlock()
	if lost != "" && !strings.HasPrefix(strings.TrimSpace(prompt), "/") {
		if handoff := llmtypes.CodingAgentResumeFallbackForSession(ctx, owner); handoff != nil {
			prompt = handoff(prompt)
			if c.logger != nil {
				c.logger.Infof("[CURSOR_SDK] session=%s event=recovered_context lost=%s native_session=%s", owner, lost, agentID)
			}
			s.mu.Lock()
			s.lostResume = ""
			s.mu.Unlock()
		}
	}
	delivery, deliveredInstructions := s.instructions.Next(system)
	prompt = instructions.InMessage(delivery, prompt)
	if goal != nil || endGoal {
		ctx = context.WithValue(ctx, cursorGoalTurnKey{}, cursorGoalTurnState{goal: goal, end: endGoal})
	}
	response, err = c.consumeSDKTurn(ctx, s, p, prompt, switchModel, model, emit, owner)
	if err == nil {
		deliveredInstructions()
		s.mu.Lock()
		s.hasHistory = true
		s.mu.Unlock()
	}
	return response, err
}

func (c *CursorCLIAdapter) consumeSDKTurn(ctx context.Context, s *cursorSDKSession, p *cursorSDKProcess, prompt string, switchModel map[string]any, selector string, emit func(llmtypes.StreamChunk), owners ...string) (*llmtypes.ContentResponse, error) {
	owner := ""
	if len(owners) > 0 {
		owner = owners[0]
	}
	meta := map[string]any{"cursor_session_id": s.agentID, "cursor_stream_source": "sdk"}
	p.mu.Lock()
	p.imageActive = true
	p.mu.Unlock()
	defer p.clearImages()
	imageID, imageErr := p.registerImages(ctx, owner)
	if imageErr != nil {
		return nil, imageErr
	}
	request := map[string]any{"type": "prompt", "text": prompt, "image_id": imageID}
	if switchModel != nil {
		request["model"] = switchModel
	}
	if llmtypes.NativePlanModeForSession(ctx, owner) {
		// /plan: Cursor's own plan mode for this message; the bridge returns to the chat's mode on the next one.
		request["mode"] = "plan"
		if c.logger != nil {
			c.logger.Infof("[PLAN_MODE] provider=cursor-cli session=%s action=plan_turn", owner)
		}
	}
	goalTurn, _ := ctx.Value(cursorGoalTurnKey{}).(cursorGoalTurnState)
	if goalTurn.goal != nil {
		request["goal_report"] = true
	} else if goalTurn.end {
		request["goal_end"] = cursorGoalEndNote
	}
	// SDK 1.6: in an Auto-review chat with someone watching this turn, what Auto-review would refuse is asked of
	// them instead. Unattended turns (schedules, agent messages) keep Auto-review's refusal (#6887).
	approvals := llmtypes.CodingAgentAutoReviewForSession(ctx, owner) && llmtypes.CodingAgentQuestionsAvailable(ctx)
	if approvals {
		request["approvals"] = true
	}
	if c.logger != nil && llmtypes.CodingAgentAutoReviewForSession(ctx, owner) {
		c.logger.Infof("[NATIVE_APPROVAL] provider=cursor-cli session=%s event=turn approvals=%t", owner, approvals)
	}
	if err := p.send(request); err != nil {
		return nil, err
	}
	if goalTurn.goal != nil {
		seconds := int64(0)
		// The intent reason releases a Stop's guard against late goal frames (server prepareNativeGoalEvent).
		reason := "intent_" + goalTurn.goal.action
		goalTurn.goal.log(s.agentID, "active", reason)
		emit(llmtypes.NativeGoalChunk(llmtypes.NativeGoalUpdate{Provider: "cursor-cli", NativeSessionID: s.agentID, Goal: &llmtypes.NativeGoal{Objective: goalTurn.goal.objective, Status: "active", TimeUsedSeconds: &seconds}, Reason: reason}))
	}
	s.mu.Lock()
	s.prompted = true
	s.mu.Unlock()
	emit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypePromptAccepted, Metadata: meta})
	var text strings.Builder
	afterTool := false
	type tool struct {
		name, args string
		started    time.Time
		ended      bool
	}
	tools := map[string]*tool{}
	var subagents []llmtypes.NativeSubagentTranscript
	var retry *llmtypes.NativeRetry // an SDK reconnect still in progress in this turn
	for {
		select {
		case event := <-p.events:
			switch event.Type {
			case "tool_approval":
				// Answered off the event loop: the run keeps streaming while the card waits.
				go func(id string, raw json.RawMessage) {
					approved, reason := cursorToolApproval(ctx, owner, raw)
					_ = p.send(map[string]any{"type": "tool_approval_answer", "request_id": id, "approved": approved, "reason": reason})
				}(event.RequestID, event.Approval)
				continue
			case "tool_approval_cancel":
				continue
			case "delta":
				kind := llmtypes.StreamChunkTypeContent
				if event.Kind == "thinking" {
					kind = llmtypes.StreamChunkTypeReasoning
				} else {
					// Text written after a tool step is a new paragraph, not glued to the last sentence.
					if afterTool && text.Len() > 0 && !strings.HasSuffix(text.String(), "\n") {
						event.Text = "\n\n" + event.Text
					}
					afterTool = false
					text.WriteString(event.Text)
				}
				emit(llmtypes.StreamChunk{Type: kind, Content: event.Text, Metadata: map[string]any{"cursor_session_id": s.agentID, "cursor_stream_source": "sdk", llmtypes.ContentDeltaMetadataKey: true}})
			case "plan":
				if plan, ok := llmtypes.ParseCodingAgentPlan(event.Args, "todos"); ok {
					plan.Provider, plan.PlanID = "cursor-cli", s.agentID
					emit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeCodingAgentPlan, CodingAgentPlan: plan, Metadata: meta})
				}
			case "tool":
				afterTool = true
				t := tools[event.CallID]
				if t == nil {
					args := string(event.Args)
					if args == "" || args == "null" {
						args = "{}"
					}
					name := event.Name
					name, args = cursorSDKMCPToolCall(name, args)
					t = &tool{name: name, args: args, started: time.Now()}
					tools[event.CallID] = t
					emit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeToolCallStart, ToolCallID: event.CallID, ToolName: t.name, ToolArgs: t.args, Metadata: meta})
				}
				if !t.ended && (event.Status == "completed" || event.Status == "error") {
					t.ended = true
					result := string(event.Result)
					var plain string
					if json.Unmarshal(event.Result, &plain) == nil {
						result = plain
					} else if text, ok := cursorSDKMCPToolResult(event.Result); ok {
						result = text
					}
					if t.name == "task" {
						if child, answer, ok := cursorSDKSubagent(s.agentID, event.CallID, t.args, event.Result, event.Status == "error"); ok {
							result = answer
							finishCursorHelper(owner, event.CallID, child)
							subagents = append(subagents, child)
							if c.logger != nil {
								c.logger.Infof("[CURSOR_SDK] subagent agent=%s child=%s status=%s messages=%d", s.agentID, child.ID, child.Status, len(child.Messages))
							}
							emit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeNativeSubagentTranscript, Metadata: map[string]interface{}{"native_subagents": subagents}})
						}
					}
					emit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeToolCallEnd, ToolCallID: event.CallID, ToolName: t.name, ToolArgs: t.args, ToolResult: result, ToolDuration: time.Since(t.started), Metadata: meta})
					// Cursor ends its run once a plan is made, waiting for approval. The plan lives only in the
					// tool's arguments, so the person saw a bare "retrying" line; make the plan the reply.
					if plan := cursorSDKPlanText(t.name, t.args); plan != "" && event.Status == "completed" {
						if text.Len() > 0 && !strings.HasSuffix(text.String(), "\n") {
							plan = "\n\n" + plan
						}
						afterTool = false
						text.WriteString(plan)
						emit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeContent, Content: plan, Metadata: map[string]any{"cursor_session_id": s.agentID, "cursor_stream_source": "sdk", llmtypes.ContentDeltaMetadataKey: true}})
					}
				}
			case "reconnect":
				// Cursor is retrying its connection inside this run; shown like Claude's and Codex's own retries.
				if event.Status == "reconnecting" {
					attempt := event.Attempt - 1
					if attempt < 1 {
						attempt = 1
					}
					retry = &llmtypes.NativeRetry{Provider: "cursor-cli", NativeSessionID: s.agentID, Phase: "start", Attempt: attempt}
					emit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeNativeRetry, NativeRetry: retry})
				} else if retry != nil {
					end := *retry
					end.Phase, end.Success = "end", true
					emit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeNativeRetry, NativeRetry: &end})
					retry = nil
				}
				if c.logger != nil {
					c.logger.Infof("[CURSOR_SDK] reconnect agent=%s state=%s attempt=%d", s.agentID, event.Status, event.Attempt)
				}
			case "mcp_blocked":
				if c.logger != nil {
					c.logger.Infof("[CURSOR_SDK] mcp_blocked agent=%s servers=%q: the team's Cursor MCP policy refused them; running without", s.agentID, event.Servers)
				}
			case "stale":
				if c.logger != nil {
					c.logger.Infof("[CURSOR_SDK] stale_active_run agent=%s action=%s", event.AgentID, event.Action)
				}
			case "model":
				// The bridge switched this native agent's model for this message; no new bridge or agent.
				s.mu.Lock()
				from := s.model
				s.model = selector
				account := s.account
				s.mu.Unlock()
				if event.ModelCatalog == "ok" {
					rememberParams(account, event.ModelID, event.ModelParams, time.Now())
				}
				if c.logger != nil {
					c.logger.Infof("[CURSOR_SDK] model_changed agent=%s from=%s to=%s catalog=%s params=%q", s.agentID, from, selector, event.ModelCatalog, event.ModelParams)
				}
			case "context":
				emit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeStatusLine, StatusLine: c.cursorSDKContext(s, event), Metadata: meta})
			case "goal":
				// Cursor's own goal, read from the agent's checkpoint (cursorcli_sdk_goal.go).
				if update, ok := cursorGoalUpdate(s.agentID, goalTurn.goal, event); ok {
					status := "none"
					if update.Goal != nil {
						status = update.Goal.Status
					}
					goalTurn.goal.log(s.agentID, status, update.Reason)
					emit(llmtypes.NativeGoalChunk(update))
				}
			case "goal_ended":
				if c.logger != nil {
					c.logger.Infof("[AGENT_GOAL] session=%s provider=cursor-cli native=%s action=end_asked reason=goal_stopped", owner, s.agentID)
				}
			case "compaction":
				if chunk, ok := cursorSDKCompactionChunk(event, "auto"); ok {
					emit(chunk)
				}
				if c.logger != nil {
					c.logger.Infof("[CURSOR_SDK] compaction agent=%s trigger=auto status=%s fallback=%t", s.agentID, event.Status, event.Fallback)
				}
			case "turn_ended":
				// Cursor says its turn ended; the run itself may still be open (see the bridge).
				if c.logger != nil {
					c.logger.Infof("[CURSOR_SDK] turn_ended agent=%s chars=%d tools=%d", s.agentID, text.Len(), len(tools))
				}
			case "turn_end_settled":
				// The bridge finished a turn Cursor had ended but whose run stayed open ("quiet", after
				// the quiet period), ended with the SDK's resume "no progress" error ("no_progress"), gave up reconnecting
				// after it ("connection_failed") or hit an
				// SDK fault after the turn ended ("sdk_rejection").
				if c.logger != nil {
					c.logger.Infof("[CURSOR_SDK] turn_end_settled agent=%s reason=%s detail=%s chars=%d", s.agentID, event.Action, event.Status, text.Len())
				}
			case "sdk_rejection":
				// agentworks#3128: an SDK promise nobody awaited, or a throw from its timers. The bridge keeps
				// running: "recovering" is the SDK's own stall retry, "run_failed" ends only this turn.
				if c.logger != nil {
					c.logger.Infof("[CURSOR_SDK] sdk_rejection agent=%s kind=%s action=%s error=%q", s.agentID, event.Kind, event.Action, event.Error)
				}
			case "image_order":
				reason := event.Status
				if reason == "" {
					reason = "receipt_order"
				}
				log.Printf("[CHAT_IMAGE] session=%s provider=cursor-cli steer=%s action=%s reason=%s", owner, event.ID, event.Action, reason)
			case "steer_outcome":
				// Whether the running run took a mid-turn message ("complete_delivered") or the bridge answers
				// it as a follow-up in this turn (any other outcome).
				if c.logger != nil {
					c.logger.Infof("[CURSOR_SDK] steer_outcome agent=%s steer=%s outcome=%s", s.agentID, event.ID, event.Status)
				}
			case "result":
				if retry != nil {
					end := *retry
					end.Phase, end.Success = "end", event.Status == "finished"
					emit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeNativeRetry, NativeRetry: &end})
					retry = nil
				}
				// A message sent after this point starts the next turn rather than joining this one.
				s.mu.Lock()
				s.running, s.prompted = false, false
				s.mu.Unlock()
				switch event.Status {
				case "finished":
				case "cancelled":
					return nil, fmt.Errorf("Cursor turn cancelled")
				default:
					if err := cursorSDKFailure(event.Error, event.ErrorCode, event.ErrorName, event.ErrorStatus, s.model, time.Now()); err != nil {
						if c.logger != nil {
							c.logger.Infof("[CURSOR_SDK] turn_failed agent=%s class=%s code=%q name=%q status=%d", s.agentID, llmerrors.KindOf(err), event.ErrorCode, event.ErrorName, event.ErrorStatus)
						}
						return nil, err
					}
					return nil, fmt.Errorf("Cursor SDK turn failed: %s", event.Error)
				}
				if len(tools) == 0 {
					if err := cursorPlanFailure(text.String(), s.model); err != nil {
						return nil, err
					}
				}
				// The streamed text spans every run of this turn: a steer the SDK did not take is answered
				// by a follow-up run, and its result alone would drop the first run's answer.
				final := text.String()
				if strings.TrimSpace(final) == "" {
					_ = json.Unmarshal(event.Result, &final)
				}
				if strings.TrimSpace(final) == "" && len(tools) == 0 {
					return nil, fmt.Errorf("Cursor returned no answer")
				}
				if err := cursorTransportFailure(final, s.model); err != nil {
					if c.logger != nil {
						c.logger.Infof("[CURSOR_SDK] transport_failure agent=%s: the turn's whole reply was a transport error", s.agentID)
					}
					return nil, err
				}
				response := cursorSDKResponse(s, final, event.Usage)
				if len(subagents) > 0 {
					gi := response.Choices[0].GenerationInfo
					if gi.Additional == nil {
						gi.Additional = map[string]interface{}{}
					}
					gi.Additional["native_subagents"] = subagents
				}
				return response, nil
			}
		case <-ctx.Done():
			_ = p.send(map[string]any{"type": "cancel"})
			p.close()
			return nil, ctx.Err()
		case <-p.done:
			return nil, p.failure()
		}
	}
}

// SendCursorSDKInput steers the running turn. Delivery is the bridge's receipt: the SDK adds the
// message at its next safe step, or the bridge answers it right after the run in the same turn.
func SendCursorSDKInput(ctx context.Context, owner, message string) error {
	cursorSDKSessions.Lock()
	s := cursorSDKSessions.sessions[strings.TrimSpace(owner)]
	cursorSDKSessions.Unlock()
	if s == nil {
		return fmt.Errorf("%w: no active Cursor SDK turn", llmtypes.ErrCodingAgentInputNotSent)
	}
	// While the turn is still starting, wait until the bridge holds its prompt. If the launch fails first,
	// the turn stops running and the message is reported not sent, so the host keeps it (never a lost ack).
	var p *cursorSDKProcess
	for {
		s.mu.Lock()
		proc, running, prompted := s.proc, s.running, s.prompted
		s.mu.Unlock()
		if !running {
			return fmt.Errorf("%w: no active Cursor SDK turn", llmtypes.ErrCodingAgentInputNotSent)
		}
		if proc != nil && prompted {
			p = proc
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	token := make([]byte, 8)
	_, _ = rand.Read(token)
	id := hex.EncodeToString(token)
	ack := make(chan bool, 1)
	p.mu.Lock()
	p.acks[id] = ack
	p.mu.Unlock()
	defer func() { p.mu.Lock(); delete(p.acks, id); p.mu.Unlock() }()
	imageID, imageErr := p.registerImages(ctx, owner)
	if imageErr != nil {
		return imageErr
	}
	if err := p.send(map[string]any{"type": "steer", "id": id, "text": message, "image_id": imageID}); err != nil {
		return fmt.Errorf("%w: %v", llmtypes.ErrCodingAgentInputNotSent, err)
	}
	select {
	case accepted := <-ack:
		if !accepted {
			return fmt.Errorf("%w: the Cursor turn had finished", llmtypes.ErrCodingAgentInputNotSent)
		}
		return nil
	case <-p.done:
		return errors.Join(llmtypes.ErrCodingAgentInputNotSent, p.failure())
	case <-ctx.Done():
		return ctx.Err()
	}
}

func cursorSDKSessionHandle(s *cursorSDKSession) llmtypes.CodingProviderSessionHandle {
	return llmtypes.CodingProviderSessionHandle{Provider: "cursor-cli", Transport: "sdk", NativeSessionID: s.agentID, WorkingDir: s.cwd, Model: s.model, Status: llmtypes.CodingProviderSessionStatusIdle}
}

func cursorSDKResponse(s *cursorSDKSession, text string, sdkUsage *cursorSDKUsage) *llmtypes.ContentResponse {
	gi := &llmtypes.GenerationInfo{Additional: map[string]any{"cursor_session_id": s.agentID}}
	s.mu.Lock()
	if s.contextUsed > 0 {
		gi.Additional[llmtypes.ContextUsedTokensMetaKey] = s.contextUsed
		if s.contextWindow > 0 {
			gi.Additional[llmtypes.ContextWindowTokensMetaKey] = s.contextWindow
		}
	}
	s.mu.Unlock()
	var usage *llmtypes.Usage
	if sdkUsage != nil {
		cached := sdkUsage.CacheReadTokens
		usage = &llmtypes.Usage{
			InputTokens:  sdkUsage.InputTokens,
			OutputTokens: sdkUsage.OutputTokens,
			TotalTokens:  sdkUsage.TotalTokens,
			CacheTokens:  &cached,
		}
		// SDK 1.5.7 TokenUsage: reasoningTokens is optional and is a subset of outputTokens,
		// so map it to ThoughtsTokens without adding it to OutputTokens or TotalTokens.
		if sdkUsage.ReasoningTokens != nil && *sdkUsage.ReasoningTokens > 0 {
			reasoning := *sdkUsage.ReasoningTokens
			usage.ThoughtsTokens = &reasoning
		}
		// The SDK's inputTokens already contains cache reads and cache writes (its totalTokens is
		// input + output; only the Cursor CLI subtracts cache). Without this flag the cost ledger
		// would count cache reads and writes a second time.
		gi.Additional["prompt_tokens_include_cache"] = true
		gi.Additional["cache_read_input_tokens"] = sdkUsage.CacheReadTokens
		if sdkUsage.CacheWriteTokens > 0 {
			gi.Additional["cache_creation_input_tokens"] = sdkUsage.CacheWriteTokens
		}
	}
	llmtypes.AttachCodingProviderSessionHandle(gi, cursorSDKSessionHandle(s))
	return &llmtypes.ContentResponse{Choices: []*llmtypes.ContentChoice{{Content: text, StopReason: "stop", GenerationInfo: gi}}, Usage: usage}
}

// SDKRuntimeAvailable checks the installed component without starting an agent.
func SDKRuntimeAvailable() error { _, err := cursorSDKEntry(); return err }

// cursorModelRefusal matches the Cursor SDK's refusal of a model missing from the account's model list.
var cursorModelRefusal = regexp.MustCompile(`Cannot use this model: ([^.\s]+(?:\.[^.\s]+)*)\. Available models: ([^.]*(?:\.[0-9][^.]*)*)\.`)

// cursorSDKMCPToolCall names an MCP call by its server and tool (mcp__<server>__<tool>) with the tool's own
// arguments, as people and receipts expect; the SDK reports every MCP call as "mcp" with a wrapper.
func cursorSDKMCPToolCall(name, args string) (string, string) {
	var mcp struct {
		Server string          `json:"providerIdentifier"`
		Tool   string          `json:"toolName"`
		Args   json.RawMessage `json:"args"`
	}
	if json.Unmarshal([]byte(args), &mcp) != nil || mcp.Server == "" || mcp.Tool == "" {
		return name, args
	}
	inner := string(mcp.Args)
	if inner == "" || inner == "null" {
		inner = "{}"
	}
	return "mcp__" + mcp.Server + "__" + mcp.Tool, inner
}

// cursorSDKMCPToolResult returns the text of an MCP result the SDK wraps as
// {"status":"success","value":{"content":[{"text":{"text":"..."}}]}}.
func cursorSDKMCPToolResult(raw json.RawMessage) (string, bool) {
	var wrapped struct {
		Status string `json:"status"`
		Value  struct {
			Content []struct {
				Text struct {
					Text string `json:"text"`
				} `json:"text"`
			} `json:"content"`
		} `json:"value"`
		Error any `json:"error"`
	}
	if json.Unmarshal(raw, &wrapped) != nil || wrapped.Status == "" || len(wrapped.Value.Content) == 0 {
		return "", false
	}
	parts := make([]string, 0, len(wrapped.Value.Content))
	for _, c := range wrapped.Value.Content {
		if c.Text.Text != "" {
			parts = append(parts, c.Text.Text)
		}
	}
	if len(parts) == 0 {
		return "", false
	}
	return strings.Join(parts, "\n"), true
}

// cursorChatRuntimeFolder reports whether dir is a per-chat runtime folder the application made for this chat
// (state/cli-runtimes/v1/<id>, in the app's or a slot's state), never a folder two chats share.
func cursorChatRuntimeFolder(dir string) bool {
	parent := filepath.Dir(filepath.Clean(dir))
	return filepath.Base(parent) == "v1" && filepath.Base(filepath.Dir(parent)) == "cli-runtimes"
}

// cursorSDKPlanText returns the reply text for a plan Cursor made with its createPlan tool, or "". The plan is
// marked (llmtypes.MarkNativePlan) so the chat folds it to one plan line, as for Codex (#3711).
func cursorSDKPlanText(name, args string) string {
	if name != "createPlan" {
		return ""
	}
	var plan struct {
		Plan     string `json:"plan"`
		Overview string `json:"overview"`
	}
	if json.Unmarshal([]byte(args), &plan) != nil {
		return ""
	}
	body := strings.TrimSpace(plan.Plan)
	if body == "" {
		body = strings.TrimSpace(plan.Overview)
	}
	if body == "" {
		return ""
	}
	return llmtypes.MarkNativePlan(body) + "\n\nReply \"go\" to build this plan, or say what to change."
}

// cursorSDKContext records the context fill the bridge read from the agent's latest checkpoint and returns it as
// a status line, as other providers report it (used of the model's window).
func (c *CursorCLIAdapter) cursorSDKContext(s *cursorSDKSession, event cursorSDKEvent) *llmtypes.StatusLine {
	s.mu.Lock()
	s.contextUsed, s.contextWindow = event.Used, event.Max
	model := s.model
	s.mu.Unlock()
	status := &llmtypes.StatusLine{Provider: "cursor-cli", Model: model, Metadata: map[string]interface{}{"cursor_session_id": s.agentID}}
	status.SetContextUsage(event.Used, event.Max)
	if c.logger != nil {
		c.logger.Infof("[CURSOR_CONTEXT] agent=%s used=%d max=%d", s.agentID, event.Used, event.Max)
	}
	return status
}

// cursorSDKCompactionChunk maps Cursor's summary status (SDK 1.3: running, completed, error) to a compaction event.
func cursorSDKCompactionChunk(event cursorSDKEvent, trigger string) (llmtypes.StreamChunk, bool) {
	now := time.Now()
	compaction := llmtypes.ContextCompaction{Provider: "cursor-cli", Trigger: trigger}
	switch event.Status {
	case "running":
		compaction.Phase, compaction.StartedAt = llmtypes.ContextCompactionPhaseStart, now
	case "completed":
		compaction.Phase, compaction.Outcome, compaction.EndedAt = llmtypes.ContextCompactionPhaseEnd, llmtypes.ContextCompactionOutcomeSuccess, now
	case "error":
		compaction.Phase, compaction.Outcome, compaction.EndedAt = llmtypes.ContextCompactionPhaseEnd, llmtypes.ContextCompactionOutcomeFailed, now
	default:
		return llmtypes.StreamChunk{}, false
	}
	return llmtypes.ContextCompactionChunk(compaction), true
}

// compactSDK is idle compaction (PLAT-872) for a Cursor SDK chat: Cursor's own /summarize on the kept native agent
// (SDK 1.3 agent.summarize()). No person message is sent.
func (c *CursorCLIAdapter) compactSDK(ctx context.Context, s *cursorSDKSession, p *cursorSDKProcess, emit func(llmtypes.StreamChunk)) (*llmtypes.ContentResponse, error) {
	if err := p.send(map[string]any{"type": "summarize"}); err != nil {
		return nil, err
	}
	meta := map[string]any{"cursor_session_id": s.agentID, "cursor_stream_source": "sdk"}
	started := time.Now()
	for {
		select {
		case event := <-p.events:
			switch event.Type {
			case "compaction":
				// The end is emitted with the result, which carries the token counts.
				if event.Status == "running" {
					emit(llmtypes.ContextCompactionChunk(llmtypes.ContextCompaction{Provider: "cursor-cli", Phase: llmtypes.ContextCompactionPhaseStart, Trigger: "idle", StartedAt: started}))
				}
			case "context":
				emit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeStatusLine, StatusLine: c.cursorSDKContext(s, event), Metadata: meta})
			case "sdk_rejection":
				if c.logger != nil {
					c.logger.Infof("[CURSOR_SDK] sdk_rejection agent=%s kind=%s action=%s error=%q", s.agentID, event.Kind, event.Action, event.Error)
				}
			case "summarize_result":
				if c.logger != nil {
					c.logger.Infof("[CURSOR_SDK] summarize agent=%s status=%s summary=%s fallback=%t before=%d after=%d ms=%d error=%q", s.agentID, event.Status, event.SummaryStatus, event.Fallback, event.BeforeUsed, event.AfterUsed, time.Since(started).Milliseconds(), event.Error)
				}
				switch {
				case event.Status == "unsupported":
					return llmtypes.IdleCompactSkipResponse("cursor-cli", llmtypes.IdleCompactReasonUnsupported), nil
				// The SDK refuses before the agent has a saved conversation: nothing to compact yet.
				case event.Status == "error" && event.ErrorName == "ConfigurationError":
					return llmtypes.IdleCompactSkipResponse("cursor-cli", llmtypes.IdleCompactReasonNothing), nil
				case event.Status != "finished" || event.SummaryStatus == "error":
					emit(llmtypes.ContextCompactionChunk(llmtypes.ContextCompaction{Provider: "cursor-cli", Phase: llmtypes.ContextCompactionPhaseEnd, Trigger: "idle", Outcome: llmtypes.ContextCompactionOutcomeFailed, StartedAt: started, EndedAt: time.Now()}))
					if err := cursorSDKFailure(event.Error, event.ErrorCode, event.ErrorName, event.ErrorStatus, s.model, time.Now()); err != nil {
						return nil, err
					}
					return nil, fmt.Errorf("Cursor could not compact this chat: %s", event.Error)
				}
				emit(llmtypes.ContextCompactionChunk(llmtypes.ContextCompaction{Provider: "cursor-cli", Phase: llmtypes.ContextCompactionPhaseEnd, Trigger: "idle", Outcome: llmtypes.ContextCompactionOutcomeSuccess,
					TokensBefore: event.BeforeUsed, TokensAfter: event.AfterUsed, StartedAt: started, EndedAt: time.Now(), DurationMs: time.Since(started).Milliseconds()}))
				resp := cursorSDKResponse(s, "", event.Usage)
				result := llmtypes.IdleCompactResult{Compacted: true, Reason: llmtypes.IdleCompactReasonCompacted, TokensBefore: event.BeforeUsed, TokensAfter: event.AfterUsed}
				if event.Usage != nil {
					result.CacheReadTokens = event.Usage.CacheReadTokens
					result.CacheWriteTokens = event.Usage.CacheWriteTokens
				}
				llmtypes.AttachIdleCompactResult(resp.Choices[0].GenerationInfo, result)
				return resp, nil
			}
		case <-ctx.Done():
			_ = p.send(map[string]any{"type": "cancel"})
			p.close()
			return nil, ctx.Err()
		case <-p.done:
			return nil, p.failure()
		}
	}
}
