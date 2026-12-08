package step_based_workflow

import "testing"

// #6485: a failed run names the step it failed at. The innermost step fails
// first; outer steps fail after it as the error bubbles up.
func TestRunFailureStepPicksTheFirstFailedStep(t *testing.T) {
	steps := map[string]interface{}{
		"outer": map[string]interface{}{"id": "outer", "name": "Triage", "status": "failed", "completed_at": "2026-12-09T10:31:25Z", "detail": "ValueError: bad"},
		"inner": map[string]interface{}{"id": "inner", "name": "Fetch logs", "status": "failed", "completed_at": "2026-12-09T10:31:24Z", "detail": "TimeoutError: no answer"},
		"done":  map[string]interface{}{"id": "done", "name": "Setup", "status": "completed", "completed_at": "2026-12-09T10:31:00Z"},
	}
	step, detail := runFailureStep(steps)
	if step.ID != "inner" || detail != "TimeoutError: no answer" {
		t.Fatalf("failed step = %+v, detail %q", step, detail)
	}
	running, detail := runFailureStep(map[string]interface{}{"now": map[string]interface{}{"id": "now", "name": "Write report", "status": "running", "started_at": "2026-12-09T10:32:00Z"}})
	if running.ID != "now" || detail != "" {
		t.Fatalf("stopped run's step = %+v, detail %q", running, detail)
	}
}
