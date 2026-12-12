package acpcli

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// When an ACP process crashes with empty stderr (like agy writing Go panics to
// crashes/crash_*.log), [CLI_EXIT] must capture CrashSummary before Release
// deletes the temp home.
func TestCLIExitLogsCrashSummaryBeforeRelease(t *testing.T) {
	home := t.TempDir()
	crashPath := filepath.Join(home, "crash.log")
	if err := os.WriteFile(crashPath, []byte("panic: boom token=SECRET_VAL_123 (server.go:42)\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	agent := Agent{ID: "agy", Label: "Antigravity", Binary: "sh"}
	spec := &LaunchSpec{
		Args: []string{"-c", "exit 2"},
		Env:  []string{"PATH=" + os.Getenv("PATH"), "API_TOKEN=SECRET_VAL_123"},
		CrashSummary: func() string {
			raw, err := os.ReadFile(crashPath)
			if err != nil {
				return ""
			}
			return strings.TrimSpace(string(raw))
		},
		Release: func() {
			_ = os.RemoveAll(home)
		},
	}

	conn, _, err := startAgentProcess(agent, nil, "sess-crash", t.TempDir(), false, nil, spec)
	if err != nil {
		t.Fatalf("startAgentProcess: %v", err)
	}
	select {
	case <-conn.exited:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for child exit")
	}

	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatalf("Release did not remove temp home %s", home)
	}
	logged := logBuf.String()
	if !strings.Contains(logged, "[CLI_EXIT]") || !strings.Contains(logged, "exit_code=2") {
		t.Fatalf("missing [CLI_EXIT] line: %s", logged)
	}
	if !strings.Contains(logged, "panic: boom") || !strings.Contains(logged, "(server.go:42)") {
		t.Fatalf("CrashSummary missing from [CLI_EXIT] last_error: %s", logged)
	}
	if strings.Contains(logged, "SECRET_VAL_123") {
		t.Fatalf("secret env value leaked in [CLI_EXIT]: %s", logged)
	}
}
