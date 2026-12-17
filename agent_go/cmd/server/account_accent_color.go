package server

import (
	"sort"
	"strings"
	"time"
)

// defaultAccountAccentPalette matches ACCOUNT_ACCENT_COLORS in the frontend swatch picker so every
// server-assigned default colour corresponds to a familiar, high-contrast dot. Extra fallbacks
// keep 7+ accounts for the same provider distinct if the core 6 are all taken.
var defaultAccountAccentPalette = []string{
	"#2f5d46",
	"#7c5cd6",
	"#2563eb",
	"#c2410c",
	"#b45309",
	"#0f766e",
	"#be185d",
	"#4f46e5",
}

type accountAccentColorInput struct {
	ID            string
	Provider      string
	Relation      string
	ViaConnection string
	AccentColor   string
	Configured    *bool
}

type accountAccentColorResult struct {
	Color   string
	Default bool
}

const accountColorLogKeyPrefix = "account_color|"

func resetLoggedAccountDefaultColorsForTest() {
	logOnChangeLast.Range(func(k, _ any) bool {
		if key, ok := k.(string); ok && strings.HasPrefix(key, accountColorLogKeyPrefix) {
			logOnChangeLast.Delete(key)
		}
		return true
	})
}

func isActiveAccountForAccentColor(item accountAccentColorInput) bool {
	if item.Relation != "server" {
		return true
	}
	return item.Configured != nil && *item.Configured
}

// resolveAccountAccentColors decides the effective accent colour for every account visible to userID
// in this place (Mac, SSH machine, or server):
//   - A colour the person explicitly picked always wins.
//   - When a provider has 2+ active accounts in this place, unpicked accounts automatically get distinct
//     default colours from defaultAccountAccentPalette, skipping any colours picked on sibling accounts.
//   - A provider with a single active account gets no default colour (empty string, no dot).
//   - Logs [ACCOUNT_COLOR] when a default is assigned, changes, or clears — quiet on unchanged polls.
func resolveAccountAccentColors(userID string, items []accountAccentColorInput) map[string]accountAccentColorResult {
	return resolveAccountAccentColorsForScope(userID, "", items)
}

func resolveAccountAccentColorsForScope(userID, scopeKey string, items []accountAccentColorInput) map[string]accountAccentColorResult {
	result := make(map[string]accountAccentColorResult, len(items))
	byProvider := map[string][]accountAccentColorInput{}
	for _, item := range items {
		picked := strings.ToLower(strings.TrimSpace(item.AccentColor))
		if !isActiveAccountForAccentColor(item) {
			result[item.ID] = accountAccentColorResult{Color: picked}
			continue
		}
		key := strings.ToLower(strings.TrimSpace(item.Provider))
		byProvider[key] = append(byProvider[key], item)
	}

	person := firstNonEmptyTrimmed(userID, "default")
	scopeKey = strings.TrimSpace(scopeKey)
	for _, group := range byProvider {
		if len(group) < 2 {
			for _, item := range group {
				picked := strings.ToLower(strings.TrimSpace(item.AccentColor))
				result[item.ID] = accountAccentColorResult{Color: picked}
				recordAccountDefaultColorLog(person, scopeKey, item.Provider, item.ID, "", len(group))
			}
			continue
		}

		// Deterministic ordering so every screen and endpoint assigns the exact same colour:
		// local/server default account first, then local/own accounts, then synced company accounts,
		// tie-broken by stable account ID.
		sort.SliceStable(group, func(i, j int) bool {
			a, b := group[i], group[j]
			aServer, bServer := a.Relation == "server", b.Relation == "server"
			if aServer != bServer {
				return aServer
			}
			aVia, bVia := a.ViaConnection != "", b.ViaConnection != ""
			if aVia != bVia {
				return !aVia
			}
			return a.ID < b.ID
		})

		used := map[string]bool{}
		for _, item := range group {
			if picked := strings.ToLower(strings.TrimSpace(item.AccentColor)); picked != "" {
				used[picked] = true
				result[item.ID] = accountAccentColorResult{Color: picked}
				recordAccountDefaultColorLog(person, scopeKey, item.Provider, item.ID, "", len(group))
			}
		}

		fallbackIdx := 0
		for _, item := range group {
			if strings.TrimSpace(item.AccentColor) != "" {
				continue
			}
			assigned := ""
			for _, candidate := range defaultAccountAccentPalette {
				if !used[candidate] {
					assigned = candidate
					break
				}
			}
			if assigned == "" {
				assigned = defaultAccountAccentPalette[fallbackIdx%len(defaultAccountAccentPalette)]
				fallbackIdx++
			}
			used[assigned] = true
			result[item.ID] = accountAccentColorResult{Color: assigned, Default: true}
			recordAccountDefaultColorLog(person, scopeKey, item.Provider, item.ID, assigned, len(group))
		}
	}
	return result
}

func recordAccountDefaultColorLog(person, scopeKey, provider, accountID, assigned string, providerCount int) {
	key := accountColorLogKeyPrefix + person + "|" + scopeKey + "|" + accountID
	if assigned != "" {
		logOnChangeEvery(key, 0,
			"[ACCOUNT_COLOR] event=default_assigned person=%s provider=%s account=%s color=%s provider_accounts=%d",
			person, provider, accountID, assigned, providerCount)
		return
	}
	if providerCount < 2 {
		if prev, ok := logOnChangeLast.Load(key); ok && strings.Contains(prev.(logOnChangeEntry).line, "event=default_assigned ") {
			logOnChangeEvery(key, 0,
				"[ACCOUNT_COLOR] event=default_cleared person=%s provider=%s account=%s provider_accounts=%d reason=single_account",
				person, provider, accountID, providerCount)
		}
		return
	}
	// Explicitly picked colour: clear any prior default_assigned marker silently so a later drop to
	// single_account does not emit a misleading default_cleared line.
	logOnChangeLast.Store(key, logOnChangeEntry{line: "explicit", at: time.Now()})
}

func applyProviderViewAccentColors(userID string, views []providerAccountView) {
	applyProviderViewAccentColorsForScope(userID, "", views)
}

func applyProviderViewAccentColorsForScope(userID, scopeKey string, views []providerAccountView) {
	inputs := make([]accountAccentColorInput, len(views))
	for i, v := range views {
		inputs[i] = accountAccentColorInput{
			ID:            v.ID,
			Provider:      v.Provider,
			Relation:      v.Relation,
			ViaConnection: v.ViaConnection,
			AccentColor:   v.AccentColor,
			Configured:    v.Configured,
		}
	}
	resolved := resolveAccountAccentColorsForScope(userID, scopeKey, inputs)
	for i := range views {
		if res, ok := resolved[views[i].ID]; ok {
			views[i].AccentColor = res.Color
			views[i].AccentColorDefault = res.Default
		}
	}
}
