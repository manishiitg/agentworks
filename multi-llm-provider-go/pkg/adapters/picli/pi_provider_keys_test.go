package picli

import (
	"strings"
	"testing"
)

func TestResolvePiProviderModelPreservesNestedOpenRouterModel(t *testing.T) {
	gotProvider, gotModel := resolvePiProviderModel("openrouter/minimax/minimax-m3-20260531", "")
	if gotProvider != "openrouter" || gotModel != "minimax/minimax-m3-20260531" {
		t.Fatalf("resolvePiProviderModel() = %q/%q, want openrouter/minimax/minimax-m3-20260531", gotProvider, gotModel)
	}
}

func TestPiAPIKeyEnvSupportsProviderSpecificKeys(t *testing.T) {
	tests := []struct {
		provider string
		want     []string
	}{
		{provider: "google", want: []string{"GEMINI_API_KEY=test-key", "GOOGLE_API_KEY=test-key", "PI_API_KEY=test-key"}},
		{provider: "openrouter", want: []string{"OPENROUTER_API_KEY=test-key"}},
		{provider: "zai", want: []string{"ZAI_API_KEY=test-key"}},
		{provider: "zai-coding-cn", want: []string{"ZAI_CODING_CN_API_KEY=test-key"}},
		{provider: "kimi-coding", want: []string{"KIMI_API_KEY=test-key"}},
		{provider: "moonshotai", want: []string{"MOONSHOT_API_KEY=test-key"}},
		{provider: "minimax-cn", want: []string{"MINIMAX_CN_API_KEY=test-key"}},
		{provider: "deepseek", want: []string{"DEEPSEEK_API_KEY=test-key"}},
		{provider: "opencode-go", want: []string{"OPENCODE_API_KEY=test-key"}},
		{provider: "qwen-token-plan", want: []string{"QWEN_TOKEN_PLAN_TEAM_API_KEY=test-key", "QWEN_TOKEN_PLAN_API_KEY=test-key"}},
		{provider: "qwen-token-plan-cn", want: []string{"QWEN_TOKEN_PLAN_TEAM_CN_API_KEY=test-key", "QWEN_TOKEN_PLAN_CN_API_KEY=test-key"}},
		{provider: "qwen-token-plan-individual", want: []string{"QWEN_TOKEN_PLAN_INDIVIDUAL_API_KEY=test-key"}},
		{provider: "qwen-token-plan-individual-cn", want: []string{"QWEN_TOKEN_PLAN_INDIVIDUAL_CN_API_KEY=test-key"}},
		{provider: "custom-provider", want: []string{"CUSTOM_PROVIDER_API_KEY=test-key"}},
	}
	for _, tt := range tests {
		t.Run(tt.provider, func(t *testing.T) {
			got := piAPIKeyEnv(tt.provider, "test-key")
			if strings.Join(got, "\n") != strings.Join(tt.want, "\n") {
				t.Fatalf("piAPIKeyEnv(%q) = %#v, want %#v", tt.provider, got, tt.want)
			}
		})
	}
}
