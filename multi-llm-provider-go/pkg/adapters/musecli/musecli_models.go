package musecli

import (
	"fmt"
	"log"
	"strings"

	"github.com/manishiitg/multi-llm-provider-go/interfaces"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// DefaultModelID is the default concrete Muse model id when a caller omits one
// or passes the provider placeholder ("muse-cli"). Always pass it explicitly
// to the Muse CLI so Muse never falls back to its own default model.
const DefaultModelID = "muse-spark-1.3-contributor"

// museConcreteModel returns the concrete non-echo model id to request from
// Muse. Empty values and the provider placeholder ("muse-cli") resolve to
// DefaultModelID.
func museConcreteModel(modelID string) string {
	modelID = CurrentMuseModelID(modelID)
	if modelID == "" || modelID == "muse-cli" {
		return DefaultModelID
	}
	return modelID
}

// retiredMuseModels maps a model AgentWorks no longer offers to the one that
// replaced it, so saved chats, workflows and allowed lists keep working.
var retiredMuseModels = map[string]string{
	"muse-ember-1.0": "muse-ember-1.1", // owner, 2026-12-10: offer only Ember 1.1
}

// CurrentMuseModelID returns the replacement for a retired Muse model id, or
// the trimmed id unchanged.
func CurrentMuseModelID(modelID string) string {
	modelID = strings.TrimSpace(modelID)
	if next, ok := retiredMuseModels[strings.ToLower(modelID)]; ok {
		return next
	}
	return modelID
}

// resolvedModel returns the concrete model id for this turn (call option
// override, else adapter model, else DefaultModelID).
func (a *MuseCLIAdapter) resolvedModel(opts *llmtypes.CallOptions) string {
	model := ""
	if a != nil {
		model = strings.TrimSpace(a.modelID)
	}
	if opts != nil && strings.TrimSpace(opts.Model) != "" {
		model = strings.TrimSpace(opts.Model)
	}
	return museConcreteModel(model)
}

// logMuseModelMismatch records when Muse ran a different model than requested.
func logMuseModelMismatch(logger interfaces.Logger, lane, sessionID, requested, actual string) {
	requested = strings.TrimSpace(requested)
	actual = strings.TrimSpace(actual)
	if requested == "" || actual == "" || strings.EqualFold(requested, actual) {
		return
	}
	msg := fmt.Sprintf("[MUSE] event=model_mismatch lane=%s session=%s requested=%s actual=%s", lane, sessionID, requested, actual)
	if logger != nil {
		logger.Infof("%s", msg)
	} else {
		log.Printf("%s", msg)
	}
}

type knownMuseModel struct {
	id      string
	name    string
	context int
	output  int
	// Per-1M-token USD rates (input, output, cached input). Contributor
	// rows carry the data-sharing tier; standard rows the full API rate.
	// Sources 2026-09-10: Vercel AI Gateway changelog + VentureBeat +
	// DataCamp (contributor 0.10/0.20/0.002, standard 1.25/4.25/0.15;
	// standard unchanged 1.2 -> 1.3).
	input  float64
	out    float64
	cached float64
}

var knownMuseCLIModels = []knownMuseModel{
	{id: "muse-wonder-1.0", name: "Muse Wonder"},
	{id: "muse-wonder-full-1.0", name: "Muse Wonder Full (Muse Code subscribers)"},
	// Ember 1.1 (released 2026-12-08, replaces Ember 1.0; dev.meta.ai/models/muse-ember): 0.07 input,
	// 0.35 output, 0.002 cached input per 1M tokens, no long-prompt premium,
	// 1M context. Checked: Muse Code 1.4.25 runs it with --model muse-ember-1.1.
	{id: "muse-ember-1.1", name: "Muse Ember 1.1", context: 1007997, output: 128000, input: 0.07, out: 0.35, cached: 0.002},
	{id: "muse-spark-1.3-contributor", name: "Muse Spark 1.3 Contributor", context: 1007997, output: 128000, input: 0.10, out: 0.20, cached: 0.002},
	{id: "muse-spark-1.3", name: "Muse Spark 1.3", context: 1007997, output: 128000, input: 1.25, out: 4.25, cached: 0.15},
}

// museReasoningEffortLevels mirrors `muse exec --help`: Meta reasoning
// effort none|minimal|low|medium|high|xhigh|max|ultra (default high).
var museReasoningEffortLevels = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"}

// GetMuseModelMetadata returns catalog metadata for known ids. Unknown ids
// pass through with the provider set (the CLI resolves them); context and
// pricing stay zero there, not guesses.
func GetMuseModelMetadata(modelID string) (*llmtypes.ModelMetadata, error) {
	modelID = CurrentMuseModelID(modelID)
	if modelID == "" {
		modelID = DefaultModelID
	}
	for _, known := range knownMuseCLIModels {
		if known.id == modelID {
			return &llmtypes.ModelMetadata{
				Provider:                   "muse-cli",
				ModelID:                    known.id,
				ModelName:                  known.name,
				ContextWindow:              known.context,
				ModelSelectionMode:         "dynamic",
				InputCostPer1MTokens:       known.input,
				OutputCostPer1MTokens:      known.out,
				CachedInputCostPer1MTokens: known.cached,
				SupportsToolCalls:          true,
				SupportsReasoningEffort:    true,
				ReasoningEffortLevels:      append([]string(nil), museReasoningEffortLevels...),
			}, nil
		}
	}
	return &llmtypes.ModelMetadata{
		Provider:  "muse-cli",
		ModelID:   modelID,
		ModelName: "Muse (" + modelID + ")",
	}, nil
}

// GetAllMuseCLIModels returns the catalog models for listings and the
// tier-defaults published check.
func GetAllMuseCLIModels() []*llmtypes.ModelMetadata {
	models := make([]*llmtypes.ModelMetadata, 0, len(knownMuseCLIModels))
	adapter := &MuseCLIAdapter{}
	for _, known := range knownMuseCLIModels {
		meta, err := adapter.GetModelMetadata(known.id)
		if err != nil || meta == nil {
			continue
		}
		models = append(models, meta)
	}
	return models
}
