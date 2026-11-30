package agentprofiles

import (
	"sync/atomic"
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

func TestPlatformModelMetadataCachesSourcesAndOffersModel(t *testing.T) {
	origSources := platformModelSourcesFn
	platformModelCatalogMu.Lock()
	origCache := platformModelCatalogCache
	platformModelCatalogCache = nil
	platformModelCatalogMu.Unlock()
	t.Cleanup(func() {
		platformModelSourcesFn = origSources
		platformModelCatalogMu.Lock()
		platformModelCatalogCache = origCache
		platformModelCatalogMu.Unlock()
	})

	var calls atomic.Int32
	platformModelSourcesFn = func() [][]*llmtypes.ModelMetadata {
		calls.Add(1)
		return [][]*llmtypes.ModelMetadata{
			{
				{Provider: "openai", ModelID: "gpt-5"},
				{Provider: "openai", ModelID: "gpt-5"}, // duplicate
				{Provider: "muse-cli", ModelID: "muse-wonder-full-1.0"}, // filtered out
				{Provider: "muse-cli", ModelID: "muse-ok"},
			},
		}
	}

	first := PlatformModelMetadata()
	if len(first) != 2 {
		t.Fatalf("expected 2 offered models, got %d", len(first))
	}
	// Mutating returned slice must not corrupt the cached slice.
	first[0] = nil

	second := PlatformModelMetadata()
	if len(second) != 2 || second[0] == nil {
		t.Fatalf("cached slice was mutated by caller: %+v", second)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected sources to be built once within TTL, got %d", calls.Load())
	}

	if !PlatformProviderOffersModel("OpenAI", "GPT-5") {
		t.Fatal("expected OpenAI/GPT-5 to be offered")
	}
	if PlatformProviderOffersModel("openai", "nonexistent-model") {
		t.Fatal("expected unknown model for known provider to be rejected")
	}
	if PlatformProviderOffersModel("muse-cli", "muse-wonder-full-1.0") {
		t.Fatal("expected filtered muse-wonder-full-1.0 to be rejected")
	}
	if !PlatformProviderOffersModel("custom-unknown-provider", "anything") {
		t.Fatal("expected unknown provider to accept any model ID")
	}
	if calls.Load() != 1 {
		t.Fatalf("expected lookup calls to reuse cache, got %d builds", calls.Load())
	}
}

func TestPlatformProviderOffersModelZeroAllocs(t *testing.T) {
	// Warm the real catalog once.
	_ = PlatformModelMetadata()
	allocs := testing.AllocsPerRun(50, func() {
		_ = PlatformProviderOffersModel("openai", "gpt-5")
		_ = PlatformProviderOffersModel("unknown-provider", "any-model")
	})
	if allocs > 0 {
		t.Fatalf("expected 0 allocs per warm PlatformProviderOffersModel call, got %.2f", allocs)
	}
}
