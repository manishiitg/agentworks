package llmtypes

import "strings"

// retiredModelAliases maps (lowercase provider -> lowercase retired model ID -> replacement model ID).
// Add one entry here when retiring any coding-agent CLI model so adapters,
// saved chats/workflows, and account allowed-models lists automatically resolve
// to the replacement without per-CLI glue.
var retiredModelAliases = map[string]map[string]string{
	"muse-cli": {
		"muse-ember-1.0": "muse-ember-1.1", // owner, 2026-12-10: offer only Ember 1.1
	},
	"pi-cli": {
		// Pi's DeepSeek catalog dropped the V4 Flash alias for V4.1 Flash (#6808).
		"deepseek/deepseek-v4-flash": "deepseek/deepseek-flash",
	},
}

// ResolveRetiredModelID returns the replacement model ID if modelID is retired
// for provider (case-insensitive), following chained replacements safely.
// When provider is empty, all providers' tables are checked.
// Non-retired IDs are returned trimmed and unchanged with retired=false.
func ResolveRetiredModelID(provider, modelID string) (current string, retired bool) {
	trimmed := strings.TrimSpace(modelID)
	if trimmed == "" {
		return "", false
	}
	normProvider := strings.ToLower(strings.TrimSpace(provider))
	cur := trimmed
	const maxChainDepth = 8
	for step := 0; step < maxChainDepth; step++ {
		next, ok := lookupRetiredModel(normProvider, strings.ToLower(cur))
		if !ok || strings.EqualFold(next, cur) {
			break
		}
		cur = next
		retired = true
	}
	return cur, retired
}

func lookupRetiredModel(normProvider, lowerModelID string) (string, bool) {
	if normProvider != "" {
		if table := retiredModelAliases[normProvider]; table != nil {
			next, ok := table[lowerModelID]
			return next, ok
		}
		return "", false
	}
	for _, table := range retiredModelAliases {
		if next, ok := table[lowerModelID]; ok {
			return next, true
		}
	}
	return "", false
}

// CurrentModelID returns the active replacement for a retired model ID, or the
// trimmed model ID unchanged.
func CurrentModelID(provider, modelID string) string {
	current, _ := ResolveRetiredModelID(provider, modelID)
	return current
}

// IsRetiredModelID reports whether modelID has a retired-model replacement
// registered for provider (or any provider when provider is empty).
func IsRetiredModelID(provider, modelID string) bool {
	_, retired := ResolveRetiredModelID(provider, modelID)
	return retired
}
