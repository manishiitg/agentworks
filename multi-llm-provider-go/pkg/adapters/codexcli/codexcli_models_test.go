package codexcli

import (
	"slices"
	"testing"
)

func TestCodexCatalogOmitsOlderModelsButPreservesSavedSessionMetadata(t *testing.T) {
	models := GetAllCodexCLIModels()
	seen := map[string]bool{}
	for _, model := range models {
		seen[model.ModelID] = true
		if model.ModelID == "gpt-6.3-astra" && !slices.Contains(model.ReasoningEffortLevels, "persistent") {
			t.Fatalf("gpt-6.3-astra missing persistent reasoning effort: %v", model.ReasoningEffortLevels)
		}
	}
	for _, want := range []string{"gpt-6.3-astra", "gpt-6.2-sol", "gpt-6.1-terra", "gpt-6-luna"} {
		if !seen[want] {
			t.Fatalf("selectable catalog missing latest model %s", want)
		}
	}
	for _, removed := range []string{"gpt-6.2-astra", "gpt-6.1-sol", "gpt-6-sol", "gpt-6-astra", "gpt-5.5", "gpt-5.4"} {
		if seen[removed] {
			t.Fatalf("selectable catalog includes removed model %s", removed)
		}
		meta, err := (&CodexCLIAdapter{}).GetModelMetadata(removed)
		if err != nil || meta == nil {
			t.Fatalf("saved session metadata for %s is unavailable: %v", removed, err)
		}
	}
}
