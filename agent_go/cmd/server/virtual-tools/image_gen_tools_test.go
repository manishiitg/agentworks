package virtualtools

import (
	"context"
	"strings"
	"testing"

	llm "github.com/manishiitg/multi-llm-provider-go"
)

func TestNormalizeImageProviderAndModelSupportsAgyCLI(t *testing.T) {
	provider, modelID, err := normalizeImageProviderAndModel("agy-cli", "")
	if err != nil {
		t.Fatalf("normalizeImageProviderAndModel(agy-cli) error = %v", err)
	}
	if provider != "agy-cli" || modelID != "agy-cli" {
		t.Fatalf("got (%q, %q), want (agy-cli, agy-cli)", provider, modelID)
	}

	provider, modelID, err = normalizeImageProviderAndModel("", "agy-cli")
	if err != nil {
		t.Fatalf("inferred agy-cli error = %v", err)
	}
	if provider != "agy-cli" || modelID != "agy-cli" {
		t.Fatalf("inferred got (%q, %q), want (agy-cli, agy-cli)", provider, modelID)
	}

	if got := inferImageProviderFromModel("gemini-nano-banana-3"); got != "agy-cli" {
		t.Fatalf("inferImageProviderFromModel(gemini-nano-banana-3) = %q, want agy-cli", got)
	}

	provider, modelID, err = normalizeImageProviderAndModel("codex-cli", "")
	if err != nil || provider != "codex-cli" || modelID != "codex-cli" {
		t.Fatalf("codex-cli got (%q, %q, %v)", provider, modelID, err)
	}
}

func TestImageGenArgsAndAPIKeyRoutingForAgyCLI(t *testing.T) {
	cfg := ImageGenExecutorConfig{Provider: "codex-cli", ModelID: "codex-cli"}
	overridden := applyImageGenArgsOverride(cfg, map[string]any{"provider": "agy-cli"})
	if overridden.Provider != "agy-cli" || overridden.ModelID != "" {
		t.Fatalf("override = %+v, want provider=agy-cli modelID=''", overridden)
	}

	provider, modelID, _, err := resolveImageGenerationTarget(context.Background(), overridden)
	if err != nil {
		t.Fatalf("resolveImageGenerationTarget error = %v", err)
	}
	if provider != "agy-cli" || modelID != "agy-cli" {
		t.Fatalf("resolved = (%q, %q), want (agy-cli, agy-cli)", provider, modelID)
	}

	key := "secret-test-key"
	keys := &llm.ProviderAPIKeys{}
	applyExplicitImageProviderAPIKey("agy-cli", keys, &key)
	if keys.AgyCLI == nil || *keys.AgyCLI != key || keys.CodexCLI != nil {
		t.Fatalf("agy-cli key routed wrongly: %+v", keys)
	}

	_, agyNote := imageGenerationCostMetadata("agy-cli", "agy-cli")
	if !strings.Contains(agyNote, "Antigravity") {
		t.Fatalf("agy cost note = %q, want mention of Antigravity", agyNote)
	}
}
