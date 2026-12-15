package step_based_workflow

import (
	"path/filepath"
	"testing")

func TestResolveDependencyPathCandidatesRepairsProducerIDDependency(t *testing.T) {
	steps := []PlanStepInterface{
		&ScriptedPlanStep{Type: StepTypeScripted, CommonStepFields: CommonStepFields{
			ID: "step-engagement-performance", ContextOutput: FlexibleContextOutput("performance_checked.json"),
		}},
		&ScriptedPlanStep{Type: StepTypeScripted, CommonStepFields: CommonStepFields{
			ID: "step-performance-analytics", ContextDependencies: []string{"step-engagement-performance"},
		}},
	}
	// Paths resolve through the real docs folder, so it must exist.
	docs := existingDocsRoot(t)
	candidates := ResolveDependencyPathCandidates(
		"step-engagement-performance", 1, "step-2", steps,
		"Workflow/linkedin/runs/iteration-0/execution", docs, nil,
	)
	want := filepath.Join(docs, "Workflow/linkedin/runs/iteration-0/execution", "step-engagement-performance", "performance_checked.json")
	if len(candidates) == 0 || candidates[0] != want {
		t.Fatalf("producer-ID dependency candidates = %#v, want first candidate %q", candidates, want)
	}
}

func TestToAbsPathsLeavesAbsoluteHostPathsUntouched(t *testing.T) {
	docs := existingDocsRoot(t)
	got := toAbsPaths(docs, []string{
		"Workflow/demo/execution",
		"/home/example/Downloads",
	})

	if got[0] != filepath.Join(docs, "Workflow/demo/execution") {
		t.Fatalf("expected workspace-relative path to be rooted, got %q", got[0])
	}
	if got[1] != "/home/example/Downloads" {
		t.Fatalf("expected absolute host path to stay untouched, got %q", got[1])
	}
}

// existingDocsRoot is a real docs folder: workspace paths are resolved through
// it (symlinks included), so a made-up folder resolves to nothing.
func existingDocsRoot(t *testing.T) string {
	t.Helper()
	docs, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return docs
}
