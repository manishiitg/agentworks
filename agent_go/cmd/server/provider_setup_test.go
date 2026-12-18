package server

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manishiitg/mcpagent/llm"
)

func environmentValue(environment []string, name string) (string, bool) {
	prefix := name + "="
	for _, entry := range environment {
		if strings.HasPrefix(entry, prefix) {
			return strings.TrimPrefix(entry, prefix), true
		}
	}
	return "", false
}

func TestServerClaudeSetupEnvironmentUsesChatCredentialWithoutOtherSecrets(t *testing.T) {
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "ambient-token")
	t.Setenv("CLAUDE_CONFIG_DIR", "/server/claude")
	t.Setenv("ANTHROPIC_API_KEY", "unrelated-api-key")
	t.Setenv("CODEX_API_KEY", "unrelated-codex-key")
	t.Setenv("AUTH_SECRET", "unrelated-server-secret")
	token := "resolved-chat-token"
	environment := serverClaudeSetupEnvironment(&llm.ProviderAPIKeys{ClaudeCodeOAuthToken: &token})
	if value, _ := environmentValue(environment, "CLAUDE_CODE_OAUTH_TOKEN"); value != token {
		t.Fatal("usage terminal did not receive the resolved chat credential")
	}
	if value, _ := environmentValue(environment, "CLAUDE_CONFIG_DIR"); value != "/server/claude" {
		t.Fatal("usage terminal lost the server account's config directory")
	}
	for _, name := range []string{"ANTHROPIC_API_KEY", "CODEX_API_KEY", "AUTH_SECRET"} {
		if _, present := environmentValue(environment, name); present {
			t.Fatalf("unrelated variable %s reached the Claude terminal", name)
		}
	}
	if _, present := environmentValue(serverClaudeSetupEnvironment(&llm.ProviderAPIKeys{}), "CLAUDE_CODE_OAUTH_TOKEN"); present {
		t.Fatal("an absent resolved token fell back to an ambient credential")
	}
	// Issue #6322: Console API keys (sk-ant-api / sk-ant-usr-) route to ANTHROPIC_API_KEY, not CLAUDE_CODE_OAUTH_TOKEN.
	for _, apiKey := range []string{"sk-ant-usr-example-key", "sk-ant-api03-example-key"} {
		key := apiKey
		env := serverClaudeSetupEnvironment(&llm.ProviderAPIKeys{ClaudeCodeOAuthToken: &key})
		if value, _ := environmentValue(env, "ANTHROPIC_API_KEY"); value != key {
			t.Fatalf("API key %q did not route to ANTHROPIC_API_KEY (got %q)", key, value)
		}
		if _, present := environmentValue(env, "CLAUDE_CODE_OAUTH_TOKEN"); present {
			t.Fatalf("API key %q unexpectedly set CLAUDE_CODE_OAUTH_TOKEN", key)
		}
	}
}

func TestWorkflowProviderSetupEnvironmentUsesClaudeTokenInIsolation(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "ambient-api-key")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "ambient-auth-token")
	t.Setenv("ANTHROPIC_BASE_URL", "https://ambient.invalid")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "ambient-setup-token")
	t.Setenv("CLAUDE_CONFIG_DIR", "/ambient/claude")
	token := "workflow-setup-token"

	environment, cleanup, err := workflowProviderSetupEnvironment("claude-code", &llm.ProviderAPIKeys{ClaudeCodeOAuthToken: &token})
	if err != nil {
		t.Fatalf("workflowProviderSetupEnvironment: %v", err)
	}
	configDir, ok := environmentValue(environment, "CLAUDE_CONFIG_DIR")
	if !ok || configDir == "" || configDir == "/ambient/claude" {
		t.Fatalf("CLAUDE_CONFIG_DIR = %q, want isolated temporary directory", configDir)
	}
	if value, _ := environmentValue(environment, "CLAUDE_CODE_OAUTH_TOKEN"); value != token {
		t.Fatalf("CLAUDE_CODE_OAUTH_TOKEN = %q, want workflow token", value)
	}
	for _, name := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL"} {
		if value, present := environmentValue(environment, name); present {
			t.Fatalf("%s leaked into workflow terminal as %q", name, value)
		}
	}
	cleanup()
	if _, statErr := os.Stat(configDir); !os.IsNotExist(statErr) {
		t.Fatalf("temporary Claude config directory was not removed: %v", statErr)
	}
}

func TestWorkflowProviderSetupEnvironmentUsesCursorKeyInIsolation(t *testing.T) {
	t.Setenv("CURSOR_API_KEY", "ambient-api-key")
	t.Setenv("CURSOR_AUTH_TOKEN", "ambient-auth-token")
	key := "workflow-cursor-key"

	environment, cleanup, err := workflowProviderSetupEnvironment("cursor-cli", &llm.ProviderAPIKeys{CursorCLI: &key})
	if err != nil {
		t.Fatalf("workflowProviderSetupEnvironment: %v", err)
	}
	defer cleanup()
	if value, _ := environmentValue(environment, "CURSOR_API_KEY"); value != key {
		t.Fatalf("CURSOR_API_KEY = %q, want workflow key", value)
	}
	if value, present := environmentValue(environment, "CURSOR_AUTH_TOKEN"); present {
		t.Fatalf("CURSOR_AUTH_TOKEN leaked into workflow terminal as %q", value)
	}
}

func TestWorkflowProviderSetupEnvironmentRequiresScopedCredential(t *testing.T) {
	for _, provider := range []string{"claude-code", "cursor-cli"} {
		if _, _, err := workflowProviderSetupEnvironment(provider, &llm.ProviderAPIKeys{}); err == nil {
			t.Fatalf("%s accepted a workflow terminal without its credential", provider)
		}
	}
}

func TestProviderSetupSessionPassesSuppliedEnvironmentToTerminalProcess(t *testing.T) {
	original := providerSetupCommands
	providerSetupCommands = map[string]map[string]providerSetupCommand{
		"cursor-cli": {
			"inspect": {
				command: "/bin/sh",
				args:    []string{"-c", `printf 'scope:%s' "$CURSOR_API_KEY"`},
			},
		},
	}
	t.Cleanup(func() { providerSetupCommands = original })

	manager := newProviderSetupManager()
	session, err := manager.start(
		"owner-1",
		"cursor-cli",
		"inspect",
		100,
		24,
		[]string{"CURSOR_API_KEY=workflow-key"},
		nil,
		false,
	)
	if err != nil {
		t.Fatalf("start setup: %v", err)
	}
	defer manager.remove(session.id, true)

	seed, chunks, unsubscribe := session.subscribe()
	defer unsubscribe()
	output := string(seed)
	deadline := time.After(5 * time.Second)
	for !strings.Contains(output, "scope:workflow-key") {
		select {
		case chunk, ok := <-chunks:
			if !ok {
				t.Fatalf("session ended before expected environment output: %q", output)
			}
			output += string(chunk)
		case <-deadline:
			t.Fatalf("timed out waiting for environment output: %q", output)
		}
	}
}

func TestProviderSetupRejectsCommandsOutsideAllowlist(t *testing.T) {
	originalOS := providerInstallHostOS
	providerInstallHostOS = "linux"
	t.Cleanup(func() { providerInstallHostOS = originalOS })
	manager := newProviderSetupManager()
	if _, err := manager.start("owner-1", "unknown", "install", 100, 24, nil, nil, false); err == nil {
		t.Fatal("expected unsupported provider error")
	}
	if _, err := manager.start("owner-1", "codex-cli", "shell", 100, 24, nil, nil, false); err == nil {
		t.Fatal("expected unsupported action error")
	}
	if _, err := manager.start("owner-1", "codex-cli", "install", 100, 24, nil, nil, false); err == nil {
		t.Fatal("provider installation belongs to deployment, not an interactive setup session")
	}
}

func TestProviderSetupCanReplaceRunningSession(t *testing.T) {
	original := providerSetupCommands
	providerSetupCommands = map[string]map[string]providerSetupCommand{
		"codex-cli": {
			"authenticate": {command: "/bin/sh", args: []string{"-c", "read answer"}},
		},
	}
	t.Cleanup(func() { providerSetupCommands = original })

	manager := newProviderSetupManager()
	first, err := manager.start("owner-1", "codex-cli", "authenticate", 100, 24, nil, nil, false)
	if err != nil {
		t.Fatalf("start first setup: %v", err)
	}
	if _, err := manager.start("owner-1", "codex-cli", "authenticate", 100, 24, nil, nil, false); err == nil {
		t.Fatal("expected a conflict without replacement")
	} else {
		var conflict *providerSetupConflictError
		if !errors.As(err, &conflict) {
			t.Fatalf("expected providerSetupConflictError, got %T: %v", err, err)
		}
	}

	replacement, err := manager.start("owner-1", "codex-cli", "authenticate", 100, 24, nil, nil, true)
	if err != nil {
		t.Fatalf("replace setup: %v", err)
	}
	defer manager.remove(replacement.id, true)
	if first.snapshot().Status != "cancelled" {
		t.Fatalf("first setup status = %q, want cancelled", first.snapshot().Status)
	}
	if replacement.id == first.id || !replacement.isRunning() {
		t.Fatalf("replacement was not started: %+v", replacement.snapshot())
	}
}

func TestProviderSetupAllowlistIncludesReviewedProviderActions(t *testing.T) {
	want := map[string]providerSetupCommand{
		"claude-code": {command: "claude", args: []string{"auth", "login"}},
		"codex-cli":   {command: "codex", args: []string{"login", "--device-auth"}},
		"cursor-cli":  {command: "cursor-agent", args: []string{"login"}},
		"pi-cli":      {command: "pi"},
		"muse-cli":    {command: "muse", args: []string{"login"}},
		"agy-cli":     {command: "agy", args: []string{"acp", "--login"}},
	}
	for provider, expected := range want {
		actions, ok := providerSetupCommands[provider]
		if !ok {
			t.Fatalf("%s is missing from the guided setup allowlist", provider)
		}
		if _, exists := actions["install"]; exists {
			t.Fatalf("%s unexpectedly exposes installation through the user terminal", provider)
		}
		authenticate := actions["authenticate"]
		if authenticate.command != expected.command || strings.Join(authenticate.args, "\x00") != strings.Join(expected.args, "\x00") {
			t.Fatalf("unexpected %s authentication command: %#v", provider, authenticate)
		}
	}

	inspect := map[string]providerSetupCommand{
		"claude-code": {command: "claude", args: []string{"--tools", ""}},
		"codex-cli":   {command: "codex", args: []string{"--no-daemon", "--sandbox", "read-only", "--ask-for-approval", "never"}},
		"cursor-cli":  {command: "cursor-agent", args: []string{"--mode", "ask", "--sandbox", "enabled"}},
		"pi-cli":      {command: "pi"},
		"muse-cli":    {command: "muse", args: []string{"--disable-shell", "--disable-write"}},
		"agy-cli":     {command: "agy", args: []string{"--sandbox"}},
	}
	for provider, expected := range inspect {
		actual, ok := providerSetupCommands[provider]["inspect"]
		if !ok {
			t.Fatalf("%s is missing its reviewed inspection command", provider)
		}
		if actual.command != expected.command || strings.Join(actual.args, "\x00") != strings.Join(expected.args, "\x00") {
			t.Fatalf("unexpected %s inspection command: %#v", provider, actual)
		}
	}
}

// The usage and inspect terminals start on the account's first allowed model, not the CLI's own default.
func TestProviderSetupTerminalStartsOnAnAllowedModel(t *testing.T) {
	if got := providerSetupModelArgs("codex-cli", []string{"gpt-6-luna", "gpt-6-sol"}); len(got) != 2 || got[0] != "-m" || got[1] != "gpt-6-luna" {
		t.Fatalf("codex: %v", got)
	}
	if got := providerSetupModelArgs("claude-code", []string{"claude-haiku-5-5"}); len(got) != 2 || got[0] != "--model" || got[1] != "claude-haiku-5-5" {
		t.Fatalf("claude: %v", got)
	}
	if providerSetupModelArgs("codex-cli", nil) != nil || providerSetupModelArgs("cursor-cli", []string{"x"}) != nil {
		t.Fatal("no model flag when every model is allowed or the provider's flag is unknown")
	}
}

type providerSetupLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *providerSetupLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *providerSetupLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *providerSetupLogBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

func TestProviderSetupFinishReasonClassification(t *testing.T) {
	// Synthesize real *exec.ExitError values for exit_code > 0 and exit_code == -1 (signaled).
	nonzeroErr := exec.Command("/bin/sh", "-c", "exit 2").Run()
	if nonzeroErr == nil {
		t.Fatal("expected non-zero exit error")
	}
	killedCtx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	killedErr := exec.CommandContext(killedCtx, "/bin/sh", "-c", "exec sleep 5").Run()
	if killedErr == nil {
		t.Fatal("expected killed exit error")
	}

	cases := []struct {
		name     string
		waitErr  error
		ctxErr   error
		exitCode int
		want     string
	}{
		{name: "ok", waitErr: nil, ctxErr: nil, exitCode: 0, want: "ok"},
		{name: "timeout_via_ctx_with_sigkill", waitErr: killedErr, ctxErr: context.DeadlineExceeded, exitCode: -1, want: "timeout"},
		{name: "timeout_via_err", waitErr: context.DeadlineExceeded, ctxErr: nil, exitCode: -1, want: "timeout"},
		{name: "canceled_via_ctx_with_sigkill", waitErr: killedErr, ctxErr: context.Canceled, exitCode: -1, want: "canceled"},
		{name: "canceled_via_err", waitErr: context.Canceled, ctxErr: nil, exitCode: -1, want: "canceled"},
		{name: "launch_exec_err", waitErr: &exec.Error{Name: "missing-cli", Err: exec.ErrNotFound}, ctxErr: nil, exitCode: -1, want: "launch_failed"},
		{name: "launch_path_err", waitErr: &os.PathError{Op: "fork/exec", Path: "/nonexistent/cli", Err: os.ErrNotExist}, ctxErr: nil, exitCode: -1, want: "launch_failed"},
		{name: "exit_nonzero", waitErr: nonzeroErr, ctxErr: nil, exitCode: 2, want: "exit_failed"},
		{name: "signaled_without_ctx_err", waitErr: killedErr, ctxErr: nil, exitCode: -1, want: "signaled"},
		{name: "other_wait_err", waitErr: errors.New("unexpected wait failure with secret-value"), ctxErr: nil, exitCode: -1, want: "wait_failed"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := providerSetupFinishReason(tc.waitErr, tc.ctxErr, tc.exitCode); got != tc.want {
				t.Fatalf("providerSetupFinishReason() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestProviderSetupFinishLogsSafeReasonWithoutRawOutput(t *testing.T) {
	originalCommands := providerSetupCommands
	originalMaxDuration := providerSetupMaxDuration
	t.Cleanup(func() {
		providerSetupCommands = originalCommands
		providerSetupMaxDuration = originalMaxDuration
	})

	logs := &providerSetupLogBuffer{}
	origOut := log.Writer()
	log.SetOutput(logs)
	t.Cleanup(func() { log.SetOutput(origOut) })

	waitDone := func(t *testing.T, session *providerSetupSession) {
		t.Helper()
		select {
		case <-session.done:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for provider setup session to finish")
		}
	}

	t.Run("exit_failed_no_raw_output", func(t *testing.T) {
		logs.Reset()
		providerSetupMaxDuration = 10 * time.Second
		providerSetupCommands = map[string]map[string]providerSetupCommand{
			"codex-cli": {
				"authenticate": {command: "/bin/sh", args: []string{"-c", "printf 'secret-token-value-12345'; exit 2"}, noPTY: true},
			},
		}
		manager := newProviderSetupManager()
		session, err := manager.start("owner-1", "codex-cli", "authenticate", 80, 24, nil, nil, false)
		if err != nil {
			t.Fatalf("start: %v", err)
		}
		waitDone(t, session)
		out := logs.String()
		want := "[PROVIDER_SETUP] session=" + session.id + " provider=codex-cli action=authenticate finished status=failed exit_code=2 reason=exit_failed"
		if !strings.Contains(out, want) {
			t.Fatalf("missing expected log %q in:\n%s", want, out)
		}
		if strings.Contains(out, "secret-token-value-12345") {
			t.Fatalf("raw command output leaked into log:\n%s", out)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		logs.Reset()
		providerSetupMaxDuration = 120 * time.Millisecond
		providerSetupCommands = map[string]map[string]providerSetupCommand{
			"codex-cli": {
				"authenticate": {command: "/bin/sh", args: []string{"-c", "exec sleep 5"}, noPTY: true},
			},
		}
		manager := newProviderSetupManager()
		session, err := manager.start("owner-1", "codex-cli", "authenticate", 80, 24, nil, nil, false)
		if err != nil {
			t.Fatalf("start: %v", err)
		}
		waitDone(t, session)
		out := logs.String()
		want := "[PROVIDER_SETUP] session=" + session.id + " provider=codex-cli action=authenticate finished status=failed exit_code=-1 reason=timeout"
		if !strings.Contains(out, want) {
			t.Fatalf("missing expected timeout log %q in:\n%s", want, out)
		}
	})

	t.Run("canceled", func(t *testing.T) {
		logs.Reset()
		providerSetupMaxDuration = 10 * time.Second
		providerSetupCommands = map[string]map[string]providerSetupCommand{
			"codex-cli": {
				"authenticate": {command: "/bin/sh", args: []string{"-c", "exec sleep 5"}, noPTY: true},
			},
		}
		manager := newProviderSetupManager()
		session, err := manager.start("owner-1", "codex-cli", "authenticate", 80, 24, nil, nil, false)
		if err != nil {
			t.Fatalf("start: %v", err)
		}
		session.stop()
		waitDone(t, session)
		out := logs.String()
		want := "[PROVIDER_SETUP] session=" + session.id + " provider=codex-cli action=authenticate finished status=cancelled exit_code=-1 reason=canceled"
		if strings.Count(out, want) != 1 {
			t.Fatalf("expected exactly 1 canceled log %q, got:\n%s", want, out)
		}
	})

	t.Run("launch_failed", func(t *testing.T) {
		logs.Reset()
		providerSetupMaxDuration = 10 * time.Second
		providerSetupCommands = map[string]map[string]providerSetupCommand{
			"codex-cli": {
				"authenticate": {command: "agentworks-nonexistent-provider-cli-binary", noPTY: true},
			},
		}
		manager := newProviderSetupManager()
		if _, err := manager.start("owner-1", "codex-cli", "authenticate", 80, 24, nil, nil, false); err == nil {
			t.Fatal("expected launch error for nonexistent binary")
		}
		out := logs.String()
		want := "[PROVIDER_SETUP] provider=codex-cli action=authenticate finished status=failed exit_code=-1 reason=launch_failed"
		if !strings.Contains(out, want) {
			t.Fatalf("missing expected launch_failed log %q in:\n%s", want, out)
		}
	})

	t.Run("signaled", func(t *testing.T) {
		logs.Reset()
		providerSetupMaxDuration = 10 * time.Second
		providerSetupCommands = map[string]map[string]providerSetupCommand{
			"codex-cli": {
				"authenticate": {command: "/bin/sh", args: []string{"-c", "kill -TERM $$"}, noPTY: true},
			},
		}
		manager := newProviderSetupManager()
		session, err := manager.start("owner-1", "codex-cli", "authenticate", 80, 24, nil, nil, false)
		if err != nil {
			t.Fatalf("start: %v", err)
		}
		waitDone(t, session)
		out := logs.String()
		want := "[PROVIDER_SETUP] session=" + session.id + " provider=codex-cli action=authenticate finished status=failed exit_code=-1 reason=signaled"
		if !strings.Contains(out, want) {
			t.Fatalf("missing expected signaled log %q in:\n%s", want, out)
		}
	})
}
