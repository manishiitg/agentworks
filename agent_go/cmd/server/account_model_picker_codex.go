package server

import (
	"context"
	"regexp"
	"strconv"
	"strings"

	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/codexcli"
)

// codexAccountModelsFn is overridden in tests to inject deterministic
// app-server model/list responses without spawning a codex process.
var codexAccountModelsFn = codexcli.ListAccountModels

func listCodexAccountModels(ctx context.Context, target providerAccountTarget) ([]dynamicModelEntry, string, error) {
	items, raw, err := codexAccountModelsFn(ctx, nonInteractiveCLIEnv(target.Env))
	if err != nil {
		return nil, raw, err
	}
	models := make([]dynamicModelEntry, 0, len(items))
	for _, item := range items {
		id := strings.TrimSpace(item.ID)
		if id == "" || item.Hidden {
			continue
		}
		models = append(models, dynamicModelEntry{
			ModelID:       id,
			ModelName:     formatCodexAccountModelName(item.DisplayName),
			Group:         "Codex",
			IsDefault:     item.IsDefault,
			SupportsTools: true,
			Older:         strings.TrimSpace(item.Upgrade) != "",
		})
	}
	return models, raw, nil
}

// formatCodexAccountModelName turns Codex's hyphenated display names like
// "GPT-6.2-Sol" into "GPT-6.2 Sol" while preserving names that already have
// spaces (e.g. "GPT-6.1 Terra").
func formatCodexAccountModelName(display string) string {
	display = strings.TrimSpace(display)
	if display == "" {
		return ""
	}
	if strings.Contains(display, " ") {
		return display
	}
	// Keep the leading "GPT-" prefix hyphenated, turn trailing family hyphen into space.
	if strings.HasPrefix(strings.ToUpper(display), "GPT-") {
		rest := display[4:]
		if idx := strings.IndexByte(rest, '-'); idx > 0 {
			return display[:4+idx] + " " + strings.ReplaceAll(rest[idx+1:], "-", " ")
		}
	}
	return display
}

var codexModelVersionRe = regexp.MustCompile(`\d+(?:\.\d+)*`)

func codexModelSeriesAndVersion(modelID string) (series string, version []int, ok bool) {
	id := strings.ToLower(strings.TrimSpace(modelID))
	loc := codexModelVersionRe.FindStringIndex(id)
	if loc == nil {
		return "", nil, false
	}
	token := id[loc[0]:loc[1]]
	for _, part := range strings.Split(token, ".") {
		n, err := strconv.Atoi(part)
		if err != nil {
			return "", nil, false
		}
		version = append(version, n)
	}
	stripped := id[:loc[0]] + id[loc[1]:]
	for strings.Contains(stripped, "--") {
		stripped = strings.ReplaceAll(stripped, "--", "-")
	}
	series = strings.Trim(stripped, "- ")
	if series == "" {
		return "", nil, false
	}
	return series, version, true
}

// codexModelChoices groups Codex models by family and marks superseded versions
// in each series with Older: true (respecting owner decision #6775: show only
// the latest version per family by default while keeping exact runnable IDs).
func codexModelChoices(models []dynamicModelEntry) []dynamicModelEntry {
	if len(models) == 0 {
		return models
	}
	newest := map[string][]int{}
	type parsedInfo struct {
		series  string
		version []int
		ok      bool
	}
	parsed := make([]parsedInfo, len(models))
	for i, m := range models {
		series, ver, ok := codexModelSeriesAndVersion(m.ModelID)
		parsed[i] = parsedInfo{series: series, version: ver, ok: ok}
		if ok && versionNewer(ver, newest[series]) {
			newest[series] = ver
		}
	}
	out := make([]dynamicModelEntry, len(models))
	for i, m := range models {
		if strings.TrimSpace(m.Group) == "" {
			m.Group = "Codex"
		}
		if strings.TrimSpace(m.Family) == "" {
			if strings.TrimSpace(m.ModelName) != "" {
				m.Family = m.ModelName
			} else {
				m.Family = m.ModelID
			}
		}
		if parsed[i].ok && versionNewer(newest[parsed[i].series], parsed[i].version) {
			m.Older = true
		}
		out[i] = m
	}
	return out
}
