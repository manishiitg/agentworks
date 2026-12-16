// Package codingsdks prepares native transport dependencies outside chat folders.
package codingsdks

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/noderuntime"
)

//go:embed coding-sdks.cjs
var installer []byte

const (
	defaultPrepareTimeout = 12 * time.Minute
	defaultRecheckTimeout = 15 * time.Second
)

type setup struct {
	done      chan struct{}
	startedAt time.Time
	err       error
	entry     string
	timedOut  bool
}

type installerResult struct {
	Entries     map[string]string `json:"entries"`
	Sources     map[string]string `json:"sources"`
	Errors      []string          `json:"errors"`
	Node        string            `json:"node"`
	NPM         string            `json:"npm"`
	Reason      string            `json:"reason"`
	NPMExitCode *int              `json:"npm_exit_code"`
	NPMSignal   string            `json:"npm_signal"`
	// Bun is the claude.ai link runtime's install state (#8241): present, installed, failed, or empty when not needed.
	Bun string `json:"bun"`
}

type Manager struct {
	root, script         string
	ctx                  context.Context
	log                  func(string, ...any)
	allowInstall         bool
	prepareTimeout       time.Duration
	recheckTimeout       time.Duration
	startupRetryBackoffs []time.Duration
	mu                   sync.Mutex
	runs                 map[string]*setup
}

func New(ctx context.Context, root string, allowInstall bool, log func(string, ...any)) (*Manager, error) {
	if !filepath.IsAbs(root) {
		return nil, errors.New("AI component destination must be absolute")
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	script := filepath.Join(root, "coding-sdks.cjs")
	if err := os.WriteFile(script, installer, 0600); err != nil {
		return nil, err
	}
	return &Manager{
		root:           root,
		script:         script,
		ctx:            ctx,
		allowInstall:   allowInstall,
		prepareTimeout: defaultPrepareTimeout,
		recheckTimeout: defaultRecheckTimeout,
		log:            log,
		runs:           map[string]*setup{},
	}, nil
}

// Start warms every pinned SDK in the background right after startup so version
// bumps install before the first chat turn, retrying transient failures briefly.
func (m *Manager) Start() {
	for _, provider := range []string{"claude-code", "cursor-cli"} {
		go m.startProvider(provider)
	}
}

func (m *Manager) startProvider(provider string) {
	backoffs := m.startupRetryBackoffs
	if backoffs == nil {
		backoffs = []time.Duration{15 * time.Second, 60 * time.Second}
	}
	for i := 0; ; i++ {
		err := m.ensure(m.ctx, provider, "startup")
		if err == nil || !m.allowInstall || m.ctx.Err() != nil || i >= len(backoffs) {
			return
		}
		m.report("[CODING SDK] event=startup_retry_scheduled provider=%s attempt=%d delay=%s", provider, i+1, backoffs[i])
		timer := time.NewTimer(backoffs[i])
		select {
		case <-m.ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// Ensure shares an in-flight setup, retries a failed setup on the next request,
// retries once on a shared run if an in-flight setup timed out while waiting,
// and lets a cancelled chat stop waiting without cancelling app provisioning.
func (m *Manager) Ensure(ctx context.Context, provider string) error {
	return m.ensure(ctx, provider, "turn")
}

func (m *Manager) ensure(ctx context.Context, provider, trigger string) error {
	if provider != "claude-code" && provider != "cursor-cli" {
		return nil
	}
	for attempt := 0; attempt < 2; attempt++ {
		m.mu.Lock()
		run := m.runs[provider]
		joined := false
		if run != nil {
			select {
			case <-run.done:
				if run.err != nil {
					run = nil
				} else if _, err := os.Stat(run.entry); err != nil {
					run = nil
				}
			default:
				joined = true
			}
		}
		if run == nil {
			run = &setup{done: make(chan struct{}), startedAt: time.Now()}
			m.runs[provider] = run
			runTrigger := trigger
			if attempt > 0 {
				runTrigger = "retry"
			}
			go m.prepare(provider, run, runTrigger)
		}
		m.mu.Unlock()
		if joined {
			m.report("[CODING SDK] event=wait_inflight provider=%s trigger=%s elapsed_ms=%d", provider, trigger, time.Since(run.startedAt).Milliseconds())
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-run.done:
			if run.err == nil {
				return nil
			}
			if joined && run.timedOut && attempt == 0 && m.ctx.Err() == nil && ctx.Err() == nil {
				m.report("[CODING SDK] event=retry_after_inflight_timeout provider=%s trigger=%s", provider, trigger)
				continue
			}
			return run.err
		}
	}
	return nil
}

func (m *Manager) prepare(provider string, run *setup, trigger string) {
	defer close(run.done)
	started := time.Now()
	timeout := m.prepareTimeout
	if timeout <= 0 {
		timeout = defaultPrepareTimeout
	}
	variable, label := providerMetadata(provider)
	m.report("[CODING SDK] event=prepare_start provider=%s trigger=%s allow_install=%t timeout=%s", provider, trigger, m.allowInstall, timeout)

	ctx, cancel := context.WithTimeout(m.ctx, timeout)
	defer cancel()
	if err := noderuntime.EnsureDefault(ctx); err != nil {
		reason := "noderuntime_error"
		if m.ctx.Err() != nil {
			reason = "canceled"
			run.err = m.ctx.Err()
		} else if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			reason = "timeout"
			run.timedOut = true
			run.err = fmt.Errorf("%s is still being set up. Try again in a minute.", label)
		} else {
			run.err = err
		}
		m.report("[CODING SDK] event=prepare_done provider=%s trigger=%s node=%q npm=%q ready=false reason=%s duration_ms=%d",
			provider, trigger, "", "", reason, time.Since(started).Milliseconds())
		m.report("[CODING SDK] %s: %v", provider, run.err)
		return
	}
	node, err := exec.LookPath("node")
	if err != nil {
		run.err = errors.New("Node.js and npm are needed. Install Node.js, then open AgentWorks again.")
		m.report("[CODING SDK] event=prepare_done provider=%s trigger=%s node=%q npm=%q ready=false reason=node_missing duration_ms=%d",
			provider, trigger, "", "", time.Since(started).Milliseconds())
		m.report("[CODING SDK] %s: %v", provider, run.err)
		return
	}

	output, commandErr, exitCode, signal := m.runInstaller(ctx, node, provider, m.allowInstall)
	var result installerResult
	reason := ""
	source := ""

	switch {
	case m.ctx.Err() != nil:
		reason = "canceled"
		run.err = m.ctx.Err()
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		if entry, checkResult, ok := m.recheckInstalled(node, provider, variable); ok {
			result = checkResult
			run.entry = entry
			run.err = os.Setenv(variable, run.entry)
			source = checkResult.Sources[provider]
			reason = "recovered_after_timeout"
		} else {
			run.timedOut = true
			reason = "timeout"
			run.err = fmt.Errorf("%s is still being set up. Try again in a minute.", label)
		}
	case json.Unmarshal(output, &result) != nil:
		if len(bytes.TrimSpace(output)) == 0 {
			reason = "empty_output"
			if signal != "" {
				run.timedOut = true
				run.err = fmt.Errorf("%s is still being set up. Try again in a minute.", label)
			} else {
				run.err = fmt.Errorf("%s setup could not finish. Try again in a minute.", label)
			}
		} else {
			reason = "bad_json"
			run.err = fmt.Errorf("%s needs a component that could not be prepared. Update the app and try again", label)
		}
	case result.Reason == "npm_timeout":
		run.timedOut = true
		reason = "npm_timeout"
		run.err = fmt.Errorf("%s is still being set up. Try again in a minute.", label)
	case len(result.Errors) > 0:
		reason = result.Reason
		if reason == "" {
			reason = "installer_error"
		}
		run.err = errors.New(strings.Join(result.Errors, " "))
	case commandErr != nil || result.Entries[variable] == "":
		if commandErr != nil {
			reason = "npm_exit"
		} else {
			reason = "missing_entry"
		}
		run.err = fmt.Errorf("%s setup could not finish. Check your internet connection and try again", label)
	default:
		run.entry = result.Entries[variable]
		run.err = os.Setenv(variable, run.entry)
		source = result.Sources[provider]
		if run.err != nil {
			reason = "setenv_error"
		} else {
			reason = "ok"
		}
	}

	durationMS := time.Since(started).Milliseconds()
	if run.err == nil {
		// SDK discovery can select a different prefix. Both Claude helpers
		// need the verified app-owned runtime, not a change to the user's PATH.
		if provider == "claude-code" && m.allowInstall && (result.Bun == "installed" || result.Bun == "present") {
			if err := os.Setenv("AGENTWORKS_CLAUDE_BUN", filepath.Join(m.root, provider, "bin", "bun")); err != nil {
				m.report("[CODING SDK] event=bun_unavailable reason=setenv_error")
			}
		}
		m.report("[CODING SDK] event=prepare_done provider=%s trigger=%s node=%q npm=%q source=%q ready=true reason=%s duration_ms=%d bun=%q",
			provider, trigger, result.Node, result.NPM, source, reason, durationMS, result.Bun)
		return
	}
	npmExit := "none"
	if result.NPMExitCode != nil {
		npmExit = fmt.Sprintf("%d", *result.NPMExitCode)
	}
	m.report("[CODING SDK] event=prepare_done provider=%s trigger=%s node=%q npm=%q ready=false reason=%s duration_ms=%d exit_code=%d signal=%q npm_exit_code=%s npm_signal=%q output_bytes=%d",
		provider, trigger, result.Node, result.NPM, reason, durationMS, exitCode, signal, npmExit, result.NPMSignal, len(output))
	m.report("[CODING SDK] %s: %v", provider, run.err)
}

func (m *Manager) runInstaller(ctx context.Context, node, provider string, allowInstall bool) (output []byte, err error, exitCode int, signal string) {
	// Separate npm prefixes let either provider finish without waiting on the other.
	args := []string{m.script, "--prefix", filepath.Join(m.root, provider), "--provider", provider, "--prefer-global"}
	if !allowInstall {
		args = append(args, "--check-only")
	}
	cmd := exec.CommandContext(ctx, node, args...)
	cmd.Env = environment()
	cmd.WaitDelay = 5 * time.Second
	killTreeOnCancel(cmd)
	output, err = cmd.Output()
	if err == nil {
		return output, nil, 0, ""
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ProcessState != nil {
		return output, err, exitErr.ProcessState.ExitCode(), exitSignal(exitErr.ProcessState)
	}
	return output, err, -1, ""
}

func (m *Manager) recheckInstalled(node, provider, variable string) (string, installerResult, bool) {
	if m.ctx.Err() != nil {
		return "", installerResult{}, false
	}
	timeout := m.recheckTimeout
	if timeout <= 0 {
		timeout = defaultRecheckTimeout
	}
	checkCtx, cancel := context.WithTimeout(m.ctx, timeout)
	defer cancel()
	output, err, _, _ := m.runInstaller(checkCtx, node, provider, false)
	if err != nil {
		return "", installerResult{}, false
	}
	var result installerResult
	if json.Unmarshal(output, &result) != nil || len(result.Errors) > 0 {
		return "", installerResult{}, false
	}
	entry := result.Entries[variable]
	if entry == "" {
		return "", installerResult{}, false
	}
	return entry, result, true
}

func providerMetadata(provider string) (variable, label string) {
	if provider == "cursor-cli" {
		return "CURSOR_SDK_PATH", "Cursor"
	}
	return "CLAUDE_AGENT_SDK_PATH", "Claude"
}

func (m *Manager) report(format string, args ...any) {
	if m.log != nil {
		m.log(format, args...)
	}
}

// Installation receives normal runtime/proxy paths, never model or workflow secrets.
func environment() []string {
	allowed := map[string]bool{}
	for _, key := range strings.Fields("HOME USER LOGNAME PATH SHELL TMPDIR TEMP TMP USERPROFILE APPDATA LOCALAPPDATA SYSTEMROOT WINDIR COMSPEC PATHEXT PROGRAMFILES PROGRAMFILES(X86) XDG_CONFIG_HOME XDG_DATA_HOME XDG_CACHE_HOME HTTP_PROXY HTTPS_PROXY NO_PROXY SSL_CERT_FILE SSL_CERT_DIR NODE_EXTRA_CA_CERTS CLAUDE_AGENT_SDK_PATH CURSOR_SDK_PATH") {
		allowed[key] = true
	}
	var env []string
	for _, item := range os.Environ() {
		key, _, _ := strings.Cut(item, "=")
		upper := strings.ToUpper(key)
		if allowed[upper] || upper == "LANG" || strings.HasPrefix(upper, "LC_") {
			env = append(env, item)
		}
	}
	return env
}
