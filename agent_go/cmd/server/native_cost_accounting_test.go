package server

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/costledger"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/costobserver"
)

// A chat's native cost counting runs only around its turns. Before this, every
// chat that ever used a native CLI kept a 1-second poller forever and every
// checkpoint restarted at server start (139 on one server, 515 on a laptop).
func TestNativeCostCountingRunsOnlyAroundTurnsAndResumesFromCheckpoint(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	oldIdle := nativeCostIdleStop
	nativeCostIdleStop = 50 * time.Millisecond
	t.Cleanup(func() { nativeCostIdleStop = oldIdle })
	t.Cleanup(func() { costobserver.SetNativeAccountingFactory(nil) })

	newAPI := func() *StreamingAPI { return &StreamingAPI{costLedger: costledger.NewLedger("http://127.0.0.1:1")} }
	floor := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	base := costledger.Entry{SessionID: "chat-1", UserID: "user-1", Timestamp: floor}

	api := newAPI()
	acc := api.nativeCostAccounting(base, "claude-code").(*nativeCostAccountant)
	running := func(a *nativeCostAccountant) bool { a.mu.Lock(); defer a.mu.Unlock(); return a.running }
	waitStopped := func(a *nativeCostAccountant) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for running(a) {
			if time.Now().After(deadline) {
				t.Fatal("counting still running after the turn ended and the idle wait passed")
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	if !running(acc) {
		t.Fatal("turn started but counting is not running")
	}
	waitStopped(acc)
	s, ok := readNativeCostCheckpoint(acc.file)
	if !ok || s.Active {
		t.Fatalf("checkpoint after stop: ok=%v active=%v, want kept and inactive", ok, s.Active)
	}

	// The next turn resumes the same accountant from its saved floor.
	acc.Begin(costledger.Entry{SessionID: "chat-1", UserID: "user-1", Timestamp: time.Now()})
	if !running(acc) {
		t.Fatal("next turn did not resume counting")
	}
	if !acc.state.Floor.Equal(floor) {
		t.Fatalf("floor moved to %v, want %v (records before it would be missed or counted twice)", acc.state.Floor, floor)
	}
	waitStopped(acc)

	// A restart starts nothing for an idle chat; its next turn loads the checkpoint.
	api.stopNativeCostAccounting()
	restarted := newAPI()
	restarted.initNativeCostAccounting()
	if n := len(restarted.nativeCosts); n != 0 {
		t.Fatalf("restart started %d accountants, want 0", n)
	}
	again := restarted.nativeCostAccounting(costledger.Entry{SessionID: "chat-1", UserID: "user-1", Timestamp: time.Now()}, "claude-code").(*nativeCostAccountant)
	if !again.state.Floor.Equal(floor) {
		t.Fatalf("after restart floor = %v, want checkpoint floor %v", again.state.Floor, floor)
	}

	// Counting still running at shutdown restarts with the server.
	restarted.stopNativeCostAccounting()
	third := newAPI()
	third.initNativeCostAccounting()
	if n := len(third.nativeCosts); n != 1 {
		t.Fatalf("restart with a running chat started %d accountants, want 1", n)
	}
	third.stopNativeCostAccounting()
	if _, err := os.Stat(filepath.Join(os.Getenv("AGENTWORKS_STATE_ROOT"), "native-cost")); err != nil {
		t.Fatalf("checkpoint folder: %v", err)
	}
}

func TestNativeCostPollIncrementalLogsAndStopsNonRunningSession(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AGENTWORKS_STATE_ROOT", dir)

	mainPath := filepath.Join(dir, "native.jsonl")
	subDir := filepath.Join(dir, "native", "subagents")
	if err := os.MkdirAll(subDir, 0o700); err != nil {
		t.Fatal(err)
	}
	childPath := filepath.Join(subDir, "agent-sub1.jsonl")

	// Include one malformed line so s.Gaps > 0; verify pollLocked stamps after
	// reading to EOF and does not spin re-reading unchanged files.
	initial := "not-json\n" +
		`{"type":"assistant","sessionId":"native-1","timestamp":"2026-12-06T12:00:00Z","message":{"id":"m1","model":"model-a","usage":{"input_tokens":10,"output_tokens":5}}}` + "\n"
	child := `{"type":"assistant","sessionId":"native-1","timestamp":"2026-12-06T12:00:01Z","message":{"id":"c1","model":"model-b","usage":{"input_tokens":3,"output_tokens":1}}}` + "\n"
	if err := os.WriteFile(mainPath, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(childPath, []byte(child), 0o600); err != nil {
		t.Fatal(err)
	}

	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	api := &StreamingAPI{costLedger: costledger.NewLedger("http://127.0.0.1:1")}
	a := &nativeCostAccountant{
		api:  api,
		file: filepath.Join(dir, "native-cost", "chat-dead.json"),
		state: nativeCostState{
			Current:  costledger.Entry{SessionID: "chat-dead", UserID: "user-1", Timestamp: time.Now()},
			Provider: "claude-code",
			NativeID: "native-1",
			Path:     mainPath,
			Active:   true,
			Contexts: map[string]costledger.Entry{},
		},
		running:    true,
		done:       make(chan struct{}),
		lastActive: time.Now(),
	}

	// First poll reads both files, logs event=poll, stamps despite historical gap,
	// and stops immediately because chat-dead has no live session and no active background tasks.
	if keepRunning := a.poll(); keepRunning {
		t.Fatal("expected dead bound session to stop polling after final caught-up read")
	}
	firstLog := logBuf.String()
	if !strings.Contains(firstLog, "[NATIVE_COST] event=poll") || !strings.Contains(firstLog, "files=2") || !strings.Contains(firstLog, "skipped_unchanged=0") {
		t.Fatalf("expected initial poll telemetry log, got:\n%s", firstLog)
	}
	if !strings.Contains(firstLog, "reason=session_not_running") {
		t.Fatalf("expected session_not_running stop reason, got:\n%s", firstLog)
	}

	// Re-arm and poll with unchanged files: stamp matches so 0 bytes read and no event=poll spam.
	logBuf.Reset()
	a.mu.Lock()
	a.pollLocked()
	a.mu.Unlock()
	if strings.Contains(logBuf.String(), "event=poll") {
		t.Fatalf("expected quiet unchanged poll, got:\n%s", logBuf.String())
	}

	// Append 1 line to mainPath only: child file is skipped unchanged, only tail bytes read.
	tail := `{"type":"assistant","sessionId":"native-1","timestamp":"2026-12-06T12:01:00Z","message":{"id":"m2","model":"model-a","usage":{"input_tokens":15,"output_tokens":4}}}` + "\n"
	f, err := os.OpenFile(mainPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(tail)
	_ = f.Close()

	logBuf.Reset()
	a.mu.Lock()
	a.pollLocked()
	a.mu.Unlock()
	appendLog := logBuf.String()
	if !strings.Contains(appendLog, "[NATIVE_COST] event=poll") || !strings.Contains(appendLog, "skipped_unchanged=1") {
		t.Fatalf("expected incremental append log with skipped_unchanged=1, got:\n%s", appendLog)
	}
}
