//go:build !windows

package codingsdks

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A slow first SDK install once hit the setup deadline: every waiting chat was
// told to update the app and the npm child was orphaned. A timeout must say
// setup is still running and stop the installer's whole process tree.
func TestSetupTimeoutSaysStillSettingUpAndStopsInstall(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("Node required for the installer")
	}
	t.Setenv("CLAUDE_AGENT_SDK_PATH", "")
	m, err := New(context.Background(), t.TempDir(), true, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	slow := `const {spawn} = require('node:child_process');
const child = spawn('sleep', ['60'], {stdio: 'ignore'});
require('node:fs').writeFileSync(process.env.PID_FILE, String(child.pid));
setTimeout(() => {}, 60000);`
	slow = strings.Replace(slow, "process.env.PID_FILE", strconv.Quote(pidFile), 1)
	if err := os.WriteFile(m.script, []byte(slow), 0600); err != nil {
		t.Fatal(err)
	}
	m.timeout = 2 * time.Second
	err = m.Ensure(context.Background(), "claude-code")
	if err == nil || !strings.Contains(err.Error(), "still being set up") {
		t.Fatalf("timeout error = %v", err)
	}
	raw, readErr := os.ReadFile(pidFile)
	if readErr != nil {
		t.Fatalf("installer child never started: %v", readErr)
	}
	pid, _ := strconv.Atoi(string(raw))
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if syscall.Kill(pid, 0) != nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("install child %d outlived the setup timeout", pid)
		}
	}
}
