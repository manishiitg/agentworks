package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/costledger"
)

func resetProcessMonitorCachesForTest() {
	processMonitorCostCache.Range(func(k, _ any) bool {
		processMonitorCostCache.Delete(k)
		return true
	})
	processMonitorGitCache.Range(func(k, _ any) bool {
		processMonitorGitCache.Delete(k)
		return true
	})
}

func TestProcessMonitorTelemetry_CostTokensAndTurns(t *testing.T) {
	resetProcessMonitorCachesForTest()
	ledger, err := costledger.NewSQLiteLedger(filepath.Join(t.TempDir(), "costs.db"))
	if err != nil {
		t.Fatalf("NewSQLiteLedger: %v", err)
	}
	defer ledger.Close()

	now := time.Now().UTC()
	// Older lifetime spend from yesterday should not be included in the current run.
	if err := ledger.Append(costledger.Entry{
		EventID:          "pm-cost-old",
		IdempotencyKey:   "pm-cost-old",
		Timestamp:        now.Add(-26 * time.Hour),
		SessionID:        "sess-cost-1",
		UserID:           "user-1",
		Provider:         "anthropic",
		ModelID:          "claude-sonnet-4-5",
		PromptTokens:     500000,
		CompletionTokens: 100000,
		LLMCallCount:     120,
		TotalCostUSD:     45.00,
		BillingBasis:     "provider_actual",
	}); err != nil {
		t.Fatalf("ledger.Append(old): %v", err)
	}
	if err := ledger.Append(costledger.Entry{
		EventID:          "pm-cost-1",
		IdempotencyKey:   "pm-cost-1",
		Timestamp:        now,
		SessionID:        "sess-cost-1",
		UserID:           "user-1",
		Provider:         "anthropic",
		ModelID:          "claude-sonnet-4-5",
		PromptTokens:     12000,
		CompletionTokens: 3000,
		LLMCallCount:     4,
		TotalCostUSD:     0.42,
		BillingBasis:     "provider_actual",
	}); err != nil {
		t.Fatalf("ledger.Append: %v", err)
	}

	api := &StreamingAPI{costLedger: ledger}
	info := &ActiveSessionInfo{
		SessionID:    "sess-cost-1",
		Status:       "running",
		LastActivity: now,
		RuntimeState: &RuntimeSnapshot{StartedAt: now.Add(-1 * time.Minute)},
	}
	api.populateProcessMonitorTelemetry(info)

	if info.TurnCount != 4 {
		t.Fatalf("TurnCount = %d, want 4", info.TurnCount)
	}
	if info.TotalTokens != 15000 {
		t.Fatalf("TotalTokens = %d, want 15000", info.TotalTokens)
	}
	if info.CostUSD < 0.419 || info.CostUSD > 0.421 {
		t.Fatalf("CostUSD = %v, want ~0.42", info.CostUSD)
	}
	if info.StuckReason != "" {
		t.Fatalf("StuckReason = %q, want empty", info.StuckReason)
	}
}

func TestProcessMonitorTelemetry_GitBranchAndTouchedFiles(t *testing.T) {
	resetProcessMonitorCachesForTest()
	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "feat/process-monitor")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "a.txt")
	runGit("commit", "-m", "init")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	api := &StreamingAPI{}
	info := &ActiveSessionInfo{
		SessionID:     "sess-git-1",
		WorkspacePath: dir,
		Status:        "running",
		LastActivity:  time.Now(),
	}
	api.populateProcessMonitorTelemetry(info)

	if info.GitBranch != "feat/process-monitor" {
		t.Fatalf("GitBranch = %q, want feat/process-monitor", info.GitBranch)
	}
	if info.TouchedFilesCount != 2 {
		t.Fatalf("TouchedFilesCount = %d, want 2", info.TouchedFilesCount)
	}
}

func TestProcessMonitorTelemetry_StuckAndLoopDetection(t *testing.T) {
	resetProcessMonitorCachesForTest()
	api := &StreamingAPI{}
	now := time.Now()

	stalled := &ActiveSessionInfo{
		SessionID:     "sess-stalled",
		Status:        "running",
		DisplayStatus: "busy",
		LastWorkedAt:  now.Add(-12 * time.Minute),
		LastActivity:  now,
	}
	if got := api.deriveSessionStuckReason(stalled, now); got != "No progress >10m" {
		t.Fatalf("deriveSessionStuckReason(stalled) = %q, want No progress >10m", got)
	}

	normalBuild := &ActiveSessionInfo{
		SessionID:     "sess-build",
		Status:        "running",
		DisplayStatus: "busy",
		LastWorkedAt:  now.Add(-5 * time.Minute),
		LastActivity:  now,
	}
	if got := api.deriveSessionStuckReason(normalBuild, now); got != "" {
		t.Fatalf("deriveSessionStuckReason(5m build) = %q, want empty", got)
	}

	waiting := &ActiveSessionInfo{
		SessionID:      "sess-waiting",
		Status:         "running",
		NeedsUserInput: true,
		LastWorkedAt:   now.Add(-10 * time.Minute),
	}
	if got := api.deriveSessionStuckReason(waiting, now); got != "" {
		t.Fatalf("deriveSessionStuckReason(waiting) = %q, want empty", got)
	}

	bgWaiting := &ActiveSessionInfo{
		SessionID:                  "sess-bg-wait",
		Status:                     "running",
		DisplayStatus:              "busy",
		HasRunningBackgroundAgents: true,
		LastWorkedAt:               now.Add(-28 * time.Minute),
		LastActivity:               now,
	}
	if got := api.deriveSessionStuckReason(bgWaiting, now); got != "" {
		t.Fatalf("deriveSessionStuckReason(background wait) = %q, want empty", got)
	}

	reg := NewBackgroundAgentRegistry()
	reg.Register("sess-bg-step", &BackgroundAgent{
		ID:        "bg-1",
		SessionID: "sess-bg-step",
		Name:      "Wait for a prod deploy containing #786",
		Status:    BGAgentRunning,
		StartedAt: now.Add(-15 * time.Minute),
	})
	bgAPI := &StreamingAPI{bgAgentRegistry: reg}
	bgInfo := &ActiveSessionInfo{
		SessionID:                  "sess-bg-step",
		Status:                     "running",
		DisplayStatus:              "busy",
		HasRunningBackgroundAgents: true,
		CurrentExecutionName:       "[Background command stopped] The app restarted and stopped the watcher.",
		LastWorkedAt:               now.Add(-15 * time.Minute),
		LastActivity:               now,
	}
	bgAPI.populateProcessMonitorTelemetry(bgInfo)
	if bgInfo.StuckReason != "" {
		t.Fatalf("bgInfo.StuckReason = %q, want empty", bgInfo.StuckReason)
	}
	if bgInfo.CurrentExecutionName != "Wait for a prod deploy containing #786" {
		t.Fatalf("bgInfo.CurrentExecutionName = %q, want live background task name", bgInfo.CurrentExecutionName)
	}

	loopingEvents := []events.Event{
		{Type: "tool_call_error", Error: "permission denied"},
		{Type: "tool_call_error", Error: "permission denied"},
		{Type: "tool_call_error", Error: "permission denied"},
		{Type: "tool_call_error", Error: "permission denied"},
	}
	if !detectToolCallLoop(loopingEvents) {
		t.Fatalf("detectToolCallLoop = false, want true")
	}
	resetEvents := append(loopingEvents, events.Event{Type: "user_message"})
	if detectToolCallLoop(resetEvents) {
		t.Fatalf("detectToolCallLoop after user_message = true, want false")
	}
	spacedEvents := []events.Event{
		{Type: "tool_call_error", Error: "timeout"},
		{Type: "tool_call_error", Error: "timeout"},
		{Type: "tool_call_end"},
		{Type: "tool_call_error", Error: "timeout"},
		{Type: "tool_call_error", Error: "timeout"},
	}
	if detectToolCallLoop(spacedEvents) {
		t.Fatalf("detectToolCallLoop with tool_call_end between errors = true, want false")
	}

	stepEvents := []events.Event{
		{Type: "tool_call_start", Data: nil},
	}
	if got := deriveLiveExecutionStep(stepEvents); got != "" {
		t.Fatalf("deriveLiveExecutionStep(empty) = %q, want empty", got)
	}
}
