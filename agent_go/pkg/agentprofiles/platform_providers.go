package agentprofiles

import (
	"strings"
	"sync"
	"time"

	llm "github.com/manishiitg/multi-llm-provider-go"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/claudecode"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/musecli"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/utils"
)

// WithPlatformCodingProviders offers the platform registry and model catalog,
// retaining only this product's default overrides. Accounts remain platform-owned.
func WithPlatformCodingProviders(profile Profile) Profile {
	overrides := map[string]ProviderOption{}
	for _, option := range profile.Runtime.ProviderOptions {
		overrides[option.Provider] = option
	}
	var options []ProviderOption
	models := PlatformModelMetadata()
	for _, contract := range llm.CodingAgentProviderContracts() {
		provider := string(contract.Provider)
		defaults, ok := llm.GetCodingAgentDefaultTierModels(contract.Provider)
		if !ok {
			continue
		}
		option, overridden := overrides[provider]
		if !overridden {
			option = ProviderOption{ID: provider, Provider: provider, Label: contract.DisplayName, ModelID: defaults.Main.ModelID, Options: defaults.Main.Options}
		}
		option.Models = nil
		fallbackEfforts := option.ReasoningEfforts
		option.ReasoningEfforts = nil
		seen := map[string]bool{}
		for _, model := range models {
			if model.Provider != provider {
				continue
			}
			for _, effort := range model.ReasoningEffortLevels {
				if !seen[effort] {
					seen[effort] = true
					option.ReasoningEfforts = append(option.ReasoningEfforts, effort)
				}
			}
		}
		if len(option.ReasoningEfforts) == 0 {
			option.ReasoningEfforts = fallbackEfforts
			for _, tier := range []llm.CodingAgentTierModelRef{defaults.Low, defaults.Medium, defaults.High, defaults.Main} {
				effort, _ := tier.Options["reasoning_effort"].(string)
				if effort != "" && !seen[effort] {
					seen[effort] = true
					found := false
					for _, existing := range option.ReasoningEfforts {
						if existing == effort {
							found = true
						}
					}
					if !found {
						option.ReasoningEfforts = append(option.ReasoningEfforts, effort)
					}
				}
			}
		}
		options = append(options, option)
	}
	profile.Runtime.ProviderOptions = options
	return profile
}

const platformModelMetadataCacheTTL = 60 * time.Second

type platformModelCatalog struct {
	models         []*llmtypes.ModelMetadata
	providerModels map[string]map[string]struct{}
	expires        time.Time
}

var (
	platformModelCatalogMu    sync.RWMutex
	platformModelCatalogCache *platformModelCatalog
	platformModelSourcesFn    = func() [][]*llmtypes.ModelMetadata {
		return [][]*llmtypes.ModelMetadata{
			utils.GetAllModelMetadata(),
			claudecode.GetAllClaudeCodeModels(),
			musecli.GetAllMuseCLIModels(),
		}
	}
)

func loadPlatformModelCatalog() *platformModelCatalog {
	now := time.Now()
	platformModelCatalogMu.RLock()
	cached := platformModelCatalogCache
	platformModelCatalogMu.RUnlock()
	if cached != nil && now.Before(cached.expires) {
		return cached
	}

	platformModelCatalogMu.Lock()
	defer platformModelCatalogMu.Unlock()
	now = time.Now()
	if platformModelCatalogCache != nil && now.Before(platformModelCatalogCache.expires) {
		return platformModelCatalogCache
	}

	var models []*llmtypes.ModelMetadata
	seen := make(map[string]bool, 128)
	providerModels := make(map[string]map[string]struct{}, 16)
	for _, source := range platformModelSourcesFn() {
		for _, model := range source {
			if model == nil {
				continue
			}
			providerTrim := strings.TrimSpace(model.Provider)
			modelIDTrim := strings.TrimSpace(model.ModelID)
			if providerTrim == "" || modelIDTrim == "" {
				continue
			}
			if !IsModelChoiceOffered(providerTrim, modelIDTrim) {
				continue
			}
			providerLower := strings.ToLower(providerTrim)
			key := providerLower + "\x00" + modelIDTrim
			if !seen[key] {
				seen[key] = true
				models = append(models, model)
			}
			byModel := providerModels[providerLower]
			if byModel == nil {
				byModel = make(map[string]struct{}, 16)
				providerModels[providerLower] = byModel
			}
			byModel[strings.ToLower(modelIDTrim)] = struct{}{}
		}
	}
	built := &platformModelCatalog{
		models:         models,
		providerModels: providerModels,
		expires:        now.Add(platformModelMetadataCacheTTL),
	}
	platformModelCatalogCache = built
	return built
}

// PlatformModelMetadata is the shared catalog used by provider manifests and
// product runtime choices, including the native Claude CLI models.
func PlatformModelMetadata() []*llmtypes.ModelMetadata {
	cached := loadPlatformModelCatalog()
	return append([]*llmtypes.ModelMetadata(nil), cached.models...)
}

// PlatformProviderOffersModel reports whether the platform's model catalog
// lists modelID under provider. Unknown providers accept any modelID.
func PlatformProviderOffersModel(provider, modelID string) bool {
	cached := loadPlatformModelCatalog()
	byModel, known := cached.providerModels[strings.ToLower(strings.TrimSpace(provider))]
	if !known {
		return true
	}
	_, ok := byModel[strings.ToLower(modelID)]
	return ok
}

// IsModelChoiceOffered filters product choices without changing saved runtime
// configurations or the provider library's support for existing sessions.
func IsModelChoiceOffered(provider, modelID string) bool {
	return !(strings.EqualFold(strings.TrimSpace(provider), "muse-cli") &&
		strings.TrimSpace(modelID) == "muse-wonder-full-1.0")
}
