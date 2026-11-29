package modelspecs_test

import (
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/utils"
	"github.com/manishiitg/multi-llm-provider-go/pkg/modelspecs"
)

// Real bug: Opus 5.5 showed a 200K limit from one provider's list while Claude Code served it with 1M. Every
// provider that lists a model the shared table knows must agree with it on the context window.
func TestProvidersAgreeWithTheSharedTable(t *testing.T) {
	for _, m := range utils.GetAllModelMetadata() {
		spec, ok := modelspecs.For(m.ModelID, m.Provider)
		if !ok || m.Provider == "minimax-coding-plan" { // MiniMax serves its own copies of Claude models
			continue
		}
		if m.ContextWindow != spec.ContextWindow {
			t.Errorf("%s via %s: context window %d, shared table %d", m.ModelID, m.Provider, m.ContextWindow, spec.ContextWindow)
		}
	}
}

// Regression (#4905): dated snapshot and [1m] context-tagged IDs logged by CLIs must
// resolve to their base model rate card while preserving the requested ModelID.
func TestForNormalizesDatedAndContextTaggedModelIDs(t *testing.T) {
	cases := []struct {
		id         string
		wantInput  float64
		wantWindow int
	}{
		{"claude-sonnet-5-5-20260929", 2, 1000000},
		{"claude-opus-4-6[1m]", 5, 1000000},
		{"gpt-5.5-2026-04-23", 5, 1050000},
	}
	for _, tc := range cases {
		spec, ok := modelspecs.For(tc.id, "claude-code")
		if !ok {
			t.Fatalf("modelspecs.For(%q) = false, want priced base spec", tc.id)
		}
		if spec.ModelID != tc.id || spec.InputCostPer1MTokens != tc.wantInput || spec.ContextWindow != tc.wantWindow {
			t.Fatalf("modelspecs.For(%q) = {id:%q in:%v ctx:%d}, want {id:%q in:%v ctx:%d}",
				tc.id, spec.ModelID, spec.InputCostPer1MTokens, spec.ContextWindow, tc.id, tc.wantInput, tc.wantWindow)
		}
	}
	if _, ok := modelspecs.For("totally-unknown-model-20260929", "claude-code"); ok {
		t.Fatal("unknown dated model unexpectedly matched a spec")
	}
}
