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
	candidates := ResolveDependencyPathCandidates(
		"step-engagement-performance", 1, "step-2", steps,
		"Workflow/linkedin/runs/iteration-0/execution", "/workspace-docs", nil,
	)
	want := filepath.Join("/workspace-docs", "Workflow/linkedin/runs/iteration-0/execution", "step-engagement-performance", "performance_checked.json")
	if len(candidates) == 0 || candidates[0] != want {
		t.Fatalf("producer-ID dependency candidates = %#v, want first candidate %q", candidates, want)
	}
}

func TestToAbsPathsLeavesAbsoluteHostPathsUntouched(t *testing.T) {
	got := toAbsPaths("/app/workspace-docs", []string{
		"Workflow/demo/execution",
		"/Users/mipl/Downloads",
	})

	if got[0] != "/app/workspace-docs/Workflow/demo/execution" {
		t.Fatalf("expected workspace-relative path to be rooted, got %q", got[0])
	}
	if got[1] != "/Users/mipl/Downloads" {
		t.Fatalf("expected absolute host path to stay untouched, got %q", got[1])
	}
}
