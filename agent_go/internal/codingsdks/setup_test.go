package codingsdks

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// This runs only on the build host, using the same embedded installer as the
// packaged backend. It installs real SDKs but never calls a model or agent.
func TestRealCodingSDKProvisioning(t *testing.T) {
	if os.Getenv("AGENTWORKS_TEST_REAL_CODING_SDKS") != "1" {
		t.Skip("real SDK install is opt-in on the build host")
	}
	t.Setenv("CLAUDE_AGENT_SDK_PATH", "")
	t.Setenv("CURSOR_SDK_PATH", "")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	m, err := New(ctx, filepath.Join(t.TempDir(), "sdk components"), true, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	m.Start()
	for provider, variable := range map[string]string{"claude-code": "CLAUDE_AGENT_SDK_PATH", "cursor-cli": "CURSOR_SDK_PATH"} {
		if err := m.Ensure(ctx, provider); err != nil {
			t.Fatal(err)
		}
		entry := os.Getenv(variable)
		info, err := os.Stat(entry)
		if err != nil || !filepath.IsAbs(entry) {
			t.Fatalf("%s not ready: %v", provider, err)
		}
		if err := m.Ensure(ctx, provider); err != nil {
			t.Fatal(err)
		}
		after, err := os.Stat(entry)
		if err != nil || !info.ModTime().Equal(after.ModTime()) {
			t.Fatalf("healthy %s was reinstalled", provider)
		}
		t.Logf("%s entry=%s; verified/imported without inference", provider, entry)
	}
}

func TestFailedSDKSetupRetriesWithoutLeakingSecrets(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("Node required for embedded provisioner")
	}
	entry := filepath.Join(t.TempDir(), "configured sdk.mjs")
	t.Setenv("CLAUDE_AGENT_SDK_PATH", entry)
	t.Setenv("SECRET_SDK_SETUP_TEST", "must-not-reach-installer")
	m, err := New(context.Background(), t.TempDir(), false, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Ensure(context.Background(), "claude-code"); err == nil || !strings.Contains(err.Error(), "configured component") {
		t.Fatalf("missing explicit SDK: %v", err)
	}
	if err := os.WriteFile(entry, []byte("if (process.env.SECRET_SDK_SETUP_TEST) throw Error('unexpected secret'); export function query() {}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.Ensure(context.Background(), "claude-code"); err != nil {
		t.Fatalf("retry after repair: %v", err)
	}
}

type logRecorder struct {
	mu    sync.Mutex
	lines []string
}

func (l *logRecorder) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *logRecorder) joined() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

func TestTimeoutKillsProcessGroupAndReportsSetupInProgress(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("Node required")
	}
	t.Setenv("CLAUDE_AGENT_SDK_PATH", "")
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	var logs logRecorder
	m, err := New(context.Background(), dir, true, logs.logf)
	if err != nil {
		t.Fatal(err)
	}
	m.prepareTimeout = 350 * time.Millisecond
	m.recheckTimeout = 200 * time.Millisecond
	script := fmt.Sprintf(`
const fs = require('node:fs');
const { spawn } = require('node:child_process');
if (process.argv.includes('--check-only')) {
  console.log(JSON.stringify({ entries: {}, errors: ['Claude: missing'], reason: 'check_only_missing' }));
  process.exit(1);
}
const child = spawn(process.execPath, ['-e', 'setInterval(() => {}, 10000)'], { stdio: 'ignore' });
fs.writeFileSync(%q, String(child.pid));
setInterval(() => {}, 10000);
`, pidFile)
	if err := os.WriteFile(m.script, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}

	err = m.Ensure(context.Background(), "claude-code")
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if !strings.Contains(err.Error(), "Claude is still being set up. Try again in a minute.") {
		t.Fatalf("unexpected error message: %v", err)
	}
	if strings.Contains(err.Error(), "Update the app") {
		t.Fatalf("timeout should not ask to update the app: %v", err)
	}
	output := logs.joined()
	if !strings.Contains(output, "event=prepare_start") || !strings.Contains(output, "reason=timeout") || !strings.Contains(output, "ready=false") {
		t.Fatalf("expected structured timeout logs, got:\n%s", output)
	}

	if runtime.GOOS != "windows" {
		raw, readErr := os.ReadFile(pidFile)
		if readErr != nil {
			t.Fatalf("child pid file missing: %v", readErr)
		}
		pid, parseErr := strconv.Atoi(strings.TrimSpace(string(raw)))
		if parseErr != nil {
			t.Fatalf("invalid child pid %q: %v", string(raw), parseErr)
		}
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) && processAlive(pid) {
			time.Sleep(20 * time.Millisecond)
		}
		if processAlive(pid) {
			t.Fatalf("child process %d survived timeout (orphaned)", pid)
		}
	}
}

func TestTimeoutRecoversWhenRecheckFindsInstalledSDK(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("Node required")
	}
	t.Setenv("CLAUDE_AGENT_SDK_PATH", "")
	dir := t.TempDir()
	entry := filepath.Join(dir, "sdk.mjs")
	if err := os.WriteFile(entry, []byte("export function query() {}"), 0600); err != nil {
		t.Fatal(err)
	}
	var logs logRecorder
	m, err := New(context.Background(), dir, true, logs.logf)
	if err != nil {
		t.Fatal(err)
	}
	m.prepareTimeout = 200 * time.Millisecond
	m.recheckTimeout = 2 * time.Second
	script := fmt.Sprintf(`
if (process.argv.includes('--check-only')) {
  console.log(JSON.stringify({
    entries: { CLAUDE_AGENT_SDK_PATH: %q },
    sources: { 'claude-code': 'prefix' },
    ready: ['Claude'],
    errors: [],
    node: process.execPath,
    npm: 'not needed'
  }));
  process.exit(0);
}
setInterval(() => {}, 10000);
`, entry)
	if err := os.WriteFile(m.script, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	errs := make([]error, 3)
	for i := range errs {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			errs[idx] = m.Ensure(context.Background(), "claude-code")
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("caller %d failed: %v", i, err)
		}
	}
	if got := os.Getenv("CLAUDE_AGENT_SDK_PATH"); got != entry {
		t.Fatalf("CLAUDE_AGENT_SDK_PATH = %q, want %q", got, entry)
	}
	if !strings.Contains(logs.joined(), "reason=recovered_after_timeout") {
		t.Fatalf("expected recovered_after_timeout log, got:\n%s", logs.joined())
	}
}

func TestWaitingCallersRetryOnceAfterInFlightTimeout(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("Node required")
	}
	t.Setenv("CLAUDE_AGENT_SDK_PATH", "")
	dir := t.TempDir()
	entry := filepath.Join(dir, "sdk.mjs")
	if err := os.WriteFile(entry, []byte("export function query() {}"), 0600); err != nil {
		t.Fatal(err)
	}
	countFile := filepath.Join(dir, "attempts.txt")
	startedFile := filepath.Join(dir, "attempt1.started")
	var logs logRecorder
	m, err := New(context.Background(), dir, true, logs.logf)
	if err != nil {
		t.Fatal(err)
	}
	m.prepareTimeout = 350 * time.Millisecond
	m.recheckTimeout = 300 * time.Millisecond
	script := fmt.Sprintf(`
const fs = require('node:fs');
if (process.argv.includes('--check-only')) {
  console.log(JSON.stringify({ entries: {}, errors: ['Claude: missing'], reason: 'check_only_missing' }));
  process.exit(1);
}
let n = 0;
try { n = Number(fs.readFileSync(%q, 'utf8').trim()) || 0; } catch {}
n += 1;
fs.writeFileSync(%q, String(n));
if (n === 1) {
  fs.writeFileSync(%q, '1');
  setInterval(() => {}, 10000);
} else {
  setTimeout(() => {
    console.log(JSON.stringify({
      entries: { CLAUDE_AGENT_SDK_PATH: %q },
      sources: { 'claude-code': 'installed' },
      ready: ['Claude'],
      errors: [],
      node: process.execPath,
      npm: 'npm'
    }));
    process.exit(0);
  }, 50);
}
`, countFile, countFile, startedFile, entry)
	if err := os.WriteFile(m.script, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}

	firstDone := make(chan error, 1)
	go func() { firstDone <- m.ensure(context.Background(), "claude-code", "startup") }()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(startedFile); err == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if _, err := os.Stat(startedFile); err != nil {
		t.Fatalf("first attempt did not start: %v", err)
	}

	var wg sync.WaitGroup
	errs := make([]error, 3)
	for i := range errs {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			errs[idx] = m.Ensure(context.Background(), "claude-code")
		}(i)
	}
	wg.Wait()
	<-firstDone

	for i, err := range errs {
		if err != nil {
			t.Fatalf("waiting caller %d failed after retry: %v", i, err)
		}
	}
	raw, err := os.ReadFile(countFile)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(raw)); got != "2" {
		t.Fatalf("expected 2 total installer runs (1 timed out + 1 shared retry), got %s", got)
	}
	output := logs.joined()
	if !strings.Contains(output, "event=wait_inflight") || !strings.Contains(output, "event=retry_after_inflight_timeout") {
		t.Fatalf("expected inflight wait and retry logs, got:\n%s", output)
	}
}

func TestFailureReasonsAreDistinguishedInLogs(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("Node required")
	}
	cases := []struct {
		name           string
		script         string
		wantErr        string
		forbidErr      string
		wantLog        []string
		forbidLog      string
	}{
		{
			name:      "bad_json",
			script:    `console.log('proxy-secret-do-not-log'); process.exit(1);`,
			wantErr:   "Update the app",
			wantLog:   []string{"reason=bad_json", "exit_code=1"},
			forbidLog: "proxy-secret-do-not-log",
		},
		{
			name:      "empty_output",
			script:    `process.exit(1);`,
			wantErr:   "Try again in a minute",
			forbidErr: "Update the app",
			wantLog:   []string{"reason=empty_output", "exit_code=1", "output_bytes=0"},
		},
		{
			name:    "npm_exit",
			script:  `console.log(JSON.stringify({ entries: {}, errors: ['Claude: Setup could not finish. Check your internet connection and try again.'], reason: 'npm_exit', npm_exit_code: 1, npm: 'npm' })); process.exit(1);`,
			wantErr: "Check your internet connection",
			wantLog: []string{"reason=npm_exit", "npm_exit_code=1"},
		},
		{
			name:      "npm_timeout",
			script:    `console.log(JSON.stringify({ entries: {}, errors: ['Claude: Still being set up. Try again in a minute.'], reason: 'npm_timeout', npm: 'npm' })); process.exit(1);`,
			wantErr:   "Claude is still being set up. Try again in a minute.",
			forbidErr: "Update the app",
			wantLog:   []string{"reason=npm_timeout"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CLAUDE_AGENT_SDK_PATH", "")
			var logs logRecorder
			m, err := New(context.Background(), t.TempDir(), true, logs.logf)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(m.script, []byte(tc.script), 0600); err != nil {
				t.Fatal(err)
			}
			err = m.Ensure(context.Background(), "claude-code")
			if err == nil {
				t.Fatal("expected error")
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %q, want substring %q", err.Error(), tc.wantErr)
			}
			if tc.forbidErr != "" && strings.Contains(err.Error(), tc.forbidErr) {
				t.Fatalf("err = %q, must not contain %q", err.Error(), tc.forbidErr)
			}
			output := logs.joined()
			for _, want := range tc.wantLog {
				if !strings.Contains(output, want) {
					t.Fatalf("logs missing %q:\n%s", want, output)
				}
			}
			if tc.forbidLog != "" && strings.Contains(output, tc.forbidLog) {
				t.Fatalf("logs leaked %q:\n%s", tc.forbidLog, output)
			}
		})
	}
}

func TestStartRetriesTransientFailureInBackground(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("Node required")
	}
	t.Setenv("CLAUDE_AGENT_SDK_PATH", "")
	t.Setenv("CURSOR_SDK_PATH", "")
	dir := t.TempDir()
	claudeEntry := filepath.Join(dir, "claude.mjs")
	cursorEntry := filepath.Join(dir, "cursor.js")
	if err := os.WriteFile(claudeEntry, []byte("export function query() {}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cursorEntry, []byte("module.exports = { Agent: class {} };"), 0600); err != nil {
		t.Fatal(err)
	}
	countFile := filepath.Join(dir, "claude-attempts.txt")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var logs logRecorder
	m, err := New(ctx, dir, true, logs.logf)
	if err != nil {
		t.Fatal(err)
	}
	m.startupRetryBackoffs = []time.Duration{25 * time.Millisecond}
	script := fmt.Sprintf(`
const fs = require('node:fs');
const provider = process.argv[process.argv.indexOf('--provider') + 1];
if (provider === 'cursor-cli') {
  console.log(JSON.stringify({ entries: { CURSOR_SDK_PATH: %q }, sources: { 'cursor-cli': 'prefix' }, ready: ['Cursor'], errors: [], node: process.execPath, npm: 'not needed' }));
  process.exit(0);
}
let n = 0;
try { n = Number(fs.readFileSync(%q, 'utf8').trim()) || 0; } catch {}
n += 1;
fs.writeFileSync(%q, String(n));
if (n === 1) {
  console.log(JSON.stringify({ entries: {}, errors: ['Claude: transient'], reason: 'npm_exit', npm_exit_code: 1 }));
  process.exit(1);
}
console.log(JSON.stringify({ entries: { CLAUDE_AGENT_SDK_PATH: %q }, sources: { 'claude-code': 'installed' }, ready: ['Claude'], errors: [], node: process.execPath, npm: 'npm' }));
`, cursorEntry, countFile, countFile, claudeEntry)
	if err := os.WriteFile(m.script, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}

	m.Start()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		ready := false
		for _, line := range strings.Split(logs.joined(), "\n") {
			if strings.Contains(line, "event=prepare_done") && strings.Contains(line, "provider=claude-code") && strings.Contains(line, "ready=true") {
				ready = true
				break
			}
		}
		if ready {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if err := m.Ensure(context.Background(), "claude-code"); err != nil {
		t.Fatalf("expected startup background retry to prepare claude-code: %v\nlogs:\n%s", err, logs.joined())
	}
	output := logs.joined()
	if !strings.Contains(output, "event=startup_retry_scheduled") {
		t.Fatalf("expected startup_retry_scheduled log, got:\n%s", output)
	}
}
