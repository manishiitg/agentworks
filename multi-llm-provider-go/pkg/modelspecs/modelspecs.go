package modelspecs

import (
	"regexp"
	"slices"
	"strings"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

var (
	datedCompactSuffix = regexp.MustCompile(`-\d{8}$`)
	datedHyphenSuffix  = regexp.MustCompile(`-\d{4}-\d{2}-\d{2}$`)
	contextTagSuffix   = regexp.MustCompile(`\[(\d+[km])\]$`)
)

func lookupSpec(id string) (llmtypes.ModelMetadata, bool) {
	if spec, ok := specs[id]; ok {
		return spec, true
	}
	normalized := strings.ToLower(strings.TrimSpace(id))
	if normalized == "" {
		return llmtypes.ModelMetadata{}, false
	}
	has1M := strings.HasSuffix(normalized, "[1m]")
	normalized = contextTagSuffix.ReplaceAllString(normalized, "")
	if spec, ok := specs[normalized]; ok {
		if has1M && spec.ContextWindow < 1000000 {
			spec.ContextWindow = 1000000
		}
		return spec, true
	}
	base := datedCompactSuffix.ReplaceAllString(normalized, "")
	base = datedHyphenSuffix.ReplaceAllString(base, "")
	if base != normalized {
		if spec, ok := specs[base]; ok {
			if has1M && spec.ContextWindow < 1000000 {
				spec.ContextWindow = 1000000
			}
			return spec, true
		}
	}
	return llmtypes.ModelMetadata{}, false
}

// For is id's entry as provider serves it; false when the table has no entry.
// Dated snapshot suffixes (-YYYYMMDD, -YYYY-MM-DD) and context tags ([1m])
// resolve to their base model entry while preserving id as ModelID.
func For(id, provider string) (*llmtypes.ModelMetadata, bool) {
	spec, ok := lookupSpec(id)
	if !ok {
		return nil, false
	}
	spec.ModelID, spec.Provider = id, provider
	spec.ReasoningEffortLevels = slices.Clone(spec.ReasoningEffortLevels)
	return &spec, true
}

// Has reports whether the table has an entry for id.
func Has(id string) bool {
	_, ok := lookupSpec(id)
	return ok
}
