package step_based_workflow

import (
	"testing"

	loggerv2 "github.com/manishiitg/mcpagent/logger/v2"
)

func TestClearingAnOpsDecisionClearsItsReason(t *testing.T) {
	// A reason that outlives its decision reads as pre-approval for a future
	// re-pin nobody reviewed.
	for _, tc := range []struct {
		field    string
		seed     func(*AgentConfigs)
		stillSet func(*AgentConfigs) bool
	}{
		{
			field:    "execution_tier",
			seed:     func(ac *AgentConfigs) { ac.ExecutionTier = "low"; ac.ExecutionTierReason = "PUL-1: stable" },
			stillSet: func(ac *AgentConfigs) bool { return ac.ExecutionTier != "" || ac.ExecutionTierReason != "" },
		},
		{
			field: "execution_llm",
			seed: func(ac *AgentConfigs) {
				ac.ExecutionLLM = &AgentLLMConfig{Provider: "anthropic", ModelID: "x"}
				ac.ExecutionLLMReason = "PUL-2: cheaper"
			},
			stillSet: func(ac *AgentConfigs) bool { return ac.ExecutionLLM != nil || ac.ExecutionLLMReason != "" },
		},
	} {
		sc := &StepConfig{AgentConfigs: &AgentConfigs{}}
		tc.seed(sc.AgentConfigs)
		if !clearStepConfigField(sc, tc.field) {
			t.Fatalf("clearStepConfigField did not recognize %q", tc.field)
		}
		if tc.stillSet(sc.AgentConfigs) {
			t.Errorf("clearing %q left the decision or its reason behind", tc.field)
		}
	}
}

func TestOpsReasonsSurviveConfigMerge(t *testing.T) {
	// The reason has to travel with the decision, or a later reviewer sees a
	// pinned tier with no justification and reports a gap that does not exist.
	source := &AgentConfigs{
		ExecutionTier:       "medium",
		ExecutionTierReason: "PUL-77: quality-equivalent on 20 samples",
		ExecutionLLMReason:  "PUL-78: pin required for tool-calling fidelity",
	}
	target := &AgentConfigs{}

	MergeAgentConfigFields(target, source, "step-x", loggerv2.NewNoop())

	if target.ExecutionTierReason != source.ExecutionTierReason {
		t.Errorf("tier reason did not merge: %q", target.ExecutionTierReason)
	}
	if target.ExecutionLLMReason != source.ExecutionLLMReason {
		t.Errorf("llm reason did not merge: %q", target.ExecutionLLMReason)
	}
}
