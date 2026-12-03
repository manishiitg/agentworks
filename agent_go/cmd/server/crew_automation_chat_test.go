package server

import (
	"testing"
	"time"
)

// Regression guard for #5555: webhook and schedule chat receipts carry structured
// automation metadata so the chat UI can render a single compact run pill and
// open the run without scraping raw file paths.
func TestBuildCrewAutomationMetadataWebhookAndSchedule(t *testing.T) {
	started := time.Date(2026, 12, 3, 14, 0, 0, 0, time.UTC)
	finished := started.Add(14 * time.Second)

	webhookCtx := &ScheduleContext{
		WorkflowID:     "wf_pr_review",
		WorkspacePath:  "Workflow/pr-review",
		CrewExecutable: &crewExecutableBinding{CrewID: "crew_demo"},
		Schedule:       WorkflowSchedule{ID: "wh_1", Name: "GitHub PR opened", ScheduleType: "webhook"},
	}
	startMeta := buildCrewAutomationMetadata(webhookCtx, "run_1", "started", started, crewAutomationReceiptMeta{StartedAt: started})
	if startMeta["trigger_kind"] != "webhook" || startMeta["trigger_name"] != "GitHub PR opened" || startMeta["crew_id"] != "crew_demo" {
		t.Fatalf("unexpected start metadata: %#v", startMeta)
	}
	if startMeta["started_at"] != "2026-12-03T14:00:00Z" {
		t.Fatalf("expected started_at RFC3339, got %#v", startMeta["started_at"])
	}
	if _, hasDuration := startMeta["duration_ms"]; hasDuration {
		t.Fatalf("did not expect duration_ms on started receipt: %#v", startMeta)
	}

	doneMeta := buildCrewAutomationMetadata(webhookCtx, "run_1", "completed", finished, crewAutomationReceiptMeta{
		RunFolder: "run-20261203-1400",
		StartedAt: started,
	})
	if doneMeta["status"] != "completed" || doneMeta["run_folder"] != "run-20261203-1400" || doneMeta["workspace_path"] != "Workflow/pr-review" {
		t.Fatalf("unexpected completed metadata: %#v", doneMeta)
	}
	if doneMeta["duration_ms"] != int64(14000) {
		t.Fatalf("expected duration_ms=14000, got %#v", doneMeta["duration_ms"])
	}

	scheduleCtx := &ScheduleContext{
		WorkflowID:     "wf_digest",
		WorkspacePath:  "Workflow/daily-digest",
		CrewExecutable: &crewExecutableBinding{CrewID: "crew_demo"},
		Schedule:       WorkflowSchedule{ID: "sch_1", Name: "Morning digest"},
	}
	failMeta := buildCrewAutomationMetadata(scheduleCtx, "run_2", "failed", finished, crewAutomationReceiptMeta{
		RunFolder: "run-20261203-1401",
		Error:     "timeout waiting for upstream",
		StartedAt: started,
	})
	if failMeta["trigger_kind"] != "schedule" || failMeta["error"] != "timeout waiting for upstream" {
		t.Fatalf("unexpected failed schedule metadata: %#v", failMeta)
	}
}
