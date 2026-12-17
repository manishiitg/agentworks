package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// A server that stops mid-run leaves the run saved as "running" for good. The next start closes it as a stopped run,
// and leaves alone a run that is really going and one started since.
func TestSettleInterruptedRunsClosesOnlyRunsNobodyIsRunning(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	f, _ := newExternalCrewCommandFixture(t)
	const root = "Workflow/settle-workflow"
	f.write(t, root+"/workflow.json", `{"id":"settle-workflow","label":"Example workflow","created_by":"owner"}`)
	serverStarted := time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)
	record := func(folder string) string { return root + "/runs/" + folder + "/run_metadata.json" }
	save := func(folder, status, started string) {
		t.Helper()
		raw := fmt.Sprintf(`{"status":%q,"started_at":%q,"plan_revision":"kept","python_steps":{
			"a":{"id":"a","name":"Fetch","status":"completed","started_at":"2026-12-13T08:00:00Z","completed_at":"2026-12-13T08:01:00Z"},
			"b":{"id":"b","name":"Write report","status":"running","started_at":"2026-12-13T08:02:00Z"}}}`, status, started)
		if err := writeFileToWorkspace(t.Context(), record(folder), raw); err != nil {
			t.Fatal(err)
		}
	}
	save("run-orphan", "running", "2026-12-13T08:00:00Z")
	save("run-live", "running", "2026-12-13T08:00:00Z")
	save("run-new", "running", "2026-12-17T09:00:05Z")
	save("run-done", "completed", "2026-12-13T08:00:00Z")
	f.api.trackedWorkflowExecutions = map[string]*TrackedWorkflowExecution{"live-query": {ExecutionID: "live-query", SessionID: "live-session",
		Source: trackedExecutionSourceWorkflowRun, Status: trackedExecutionStatusRunning, WorkspacePath: root, RunFolder: "run-live"}}

	logBuffer := captureLogs(t)
	logs := logBuffer.String
	sum := f.api.settleInterruptedRuns(t.Context(), serverStarted)
	if sum.Runs != 4 || sum.Running != 3 || sum.Settled != 1 || sum.Live != 1 || sum.Newer != 1 || sum.Failed != 0 {
		t.Fatalf("summary = %+v\n%s", sum, logs())
	}
	read := func(folder string) map[string]any {
		t.Helper()
		raw, found, err := readFileFromWorkspace(t.Context(), record(folder))
		if err != nil || !found {
			t.Fatalf("read %s: found=%t err=%v", folder, found, err)
		}
		var meta map[string]any
		if err := json.Unmarshal([]byte(raw), &meta); err != nil {
			t.Fatal(err)
		}
		return meta
	}
	orphan := read("run-orphan")
	step := orphan["python_steps"].(map[string]any)["b"].(map[string]any)
	if orphan["status"] != "failed" || orphan["stopped"] != true || orphan["error"] != "interrupted: server restarted" ||
		orphan["failed_step"].(map[string]any)["name"] != "Write report" || step["status"] != "failed" {
		t.Fatalf("orphan not settled as stopped: %v", orphan)
	}
	// Unknown fields stay, and the run ends at the last thing it recorded, not days later.
	if orphan["plan_revision"] != "kept" || orphan["duration_ms"] != float64(2*time.Minute/time.Millisecond) {
		t.Fatalf("orphan record lost a field or its real length: %v", orphan)
	}
	for folder, want := range map[string]string{"run-live": "running", "run-new": "running", "run-done": "completed"} {
		if got := read(folder)["status"]; got != want {
			t.Fatalf("%s status = %v, want %s", folder, got, want)
		}
	}
	for _, line := range []string{
		"event=settled workflow=settle-workflow run=run-orphan live_execution=false from=running to=stopped reason=interrupted",
		"event=kept workflow=settle-workflow run=run-live live_execution=true execution=live-query reason=live_execution",
		"event=kept workflow=settle-workflow run=run-new live_execution=false reason=started_after_server",
		"saved_running=3 settled=1 live=1 kept=1 failed=0",
	} {
		if !strings.Contains(logs(), line) {
			t.Fatalf("log is missing %q:\n%s", line, logs())
		}
	}
	// A second start finds nothing left to close.
	if again := f.api.settleInterruptedRuns(t.Context(), serverStarted); again.Settled != 0 || again.Running != 2 {
		t.Fatalf("second pass = %+v", again)
	}
}
