package server

import (
	"testing"
	"time"
)

// #6485: the Runs page pages and filters on the server, and its header counts
// every run of the week, not only the page shown.
func TestFilterWorkflowRunsCountsEveryRunAndPagesTheFilteredList(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	run := func(name, status, preset string, age time.Duration) RunFolderInfo {
		return RunFolderInfo{Name: name, Metadata: &RunMetadata{Status: status, InputPreset: preset, StartedAt: now.Add(-age)}}
	}
	all := []RunFolderInfo{
		run("run-a", "running", "triage", time.Hour),
		run("run-b", "failed", "triage", 2*time.Hour),
		run("run-c", "completed", "report", 3*time.Hour),
		run("run-d", "failed", "report", 8*24*time.Hour),
	}
	got := filterWorkflowRuns(all, "failed", "", 1, 0, now)
	if got.Summary.WeekRuns != 3 || got.Summary.WeekFailed != 1 || got.Summary.Running != 1 || got.Summary.Failed != 2 || got.Summary.Total != 4 {
		t.Fatalf("summary = %+v", got.Summary)
	}
	if got.Matched != 2 || len(got.Folders) != 1 || got.Folders[0].Name != "run-b" {
		t.Fatalf("first failed page = %d matched, %+v", got.Matched, got.Folders)
	}
	if next := filterWorkflowRuns(all, "failed", "", 1, 1, now); len(next.Folders) != 1 || next.Folders[0].Name != "run-d" {
		t.Fatalf("second failed page = %+v", next.Folders)
	}
	if byTask := filterWorkflowRuns(all, "", "report", 25, 0, now); byTask.Matched != 2 || len(byTask.Tasks) != 2 {
		t.Fatalf("task filter = %d matched, tasks %v", byTask.Matched, byTask.Tasks)
	}
}
