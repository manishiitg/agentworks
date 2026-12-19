package server

import (
	"slices"
	"testing"
)

// Other people read what an agent runs on its card, but never its person's private watchers or anything that is off.
func TestPublicRunLinesLeaveOutWatchersAndPausedRuns(t *testing.T) {
	got := publicRunLines([]crewTabAutomation{
		{Kind: "Schedule", Name: "[Share:notion] Release notes", Line: "every Friday at 17:00 · next in 3 h", On: true},
		{Kind: "Watcher", Name: "My private inbox", Line: "when an email arrives", On: true},
		{Kind: "Schedule", Name: "Old digest", Line: "every day · off"},
		{Kind: "Workflow", Name: "Publish", Line: crewWorkflowByHand},
	})
	want := []string{"Release notes · every Friday at 17:00", "Publish · run by hand"}
	if !slices.Equal(got, want) {
		t.Fatalf("lines = %q, want %q", got, want)
	}
}

// A busy worker marks only the agent it works for, so people who can't open workers see "Working on it" there.
func TestCrewAgentWorkerBusyIsTheParentsOnly(t *testing.T) {
	agents := []crewTeamAgent{{Tab: "parent"}, {Tab: "w", worker: true, forkedFrom: "parent", Activity: "running"}, {Tab: "fork", forkedFrom: "other", Activity: "running"}}
	if !crewAgentWorkerBusy(agents, "parent") || crewAgentWorkerBusy(agents, "other") {
		t.Fatal("only the worker's parent is busy")
	}
}
