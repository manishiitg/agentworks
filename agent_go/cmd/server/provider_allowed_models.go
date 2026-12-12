package server

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/llmguard"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/picli"
	"github.com/manishiitg/multi-llm-provider-go/pkg/modelspecs"
)

// Allowed models per provider account (the decisions log, 2026-10-03).
//
// Every account (the installed or admin-managed "global:<provider>" account
// and every personal account) may carry a list of model ids. An empty list is
// the default and means every model. The list is enforced where a model is
// bound or resolved for an account, never only in the UI:
//
//   - an explicit change to a disallowed model is refused (checkAccountModel);
//   - a saved selection that names a disallowed model runs on the first
//     allowed model instead (resolveAccountModel), so an old workflow or
//     project setting never fails the chat.
//
// A person may have their own list for a shared server account (users.json
// account_allowed_models, PLAT-714): it replaces the account's list for them,
// and ["*"] means every model for them. The person is the one the turn's
// token limits count toward (tokenLimitOwnerForScope): the signed-in person,
// or for a Slack channel bot turn the owner it is billed to.

const (
	maxAllowedModels      = 200
	maxAllowedModelIDSize = 200
)

// normalizeAllowedModels trims, de-duplicates (case-insensitively) and drops
// empty ids. The result is nil when no model remains, which means "all".
func normalizeAllowedModels(models []string) []string {
	var out []string
	for _, raw := range models {
		model := strings.TrimSpace(raw)
		if model == "" || containsFold(out, model) {
			continue
		}
		out = append(out, model)
	}
	return out
}

// validateAllowedModels checks a list an admin or owner submitted.
func validateAllowedModels(models []string) ([]string, error) {
	normalized := normalizeAllowedModels(models)
	if len(normalized) > maxAllowedModels {
		return nil, fmt.Errorf("allowed_models may list at most %d models", maxAllowedModels)
	}
	for _, model := range normalized {
		if len(model) > maxAllowedModelIDSize {
			return nil, fmt.Errorf("a model id in allowed_models is too long")
		}
	}
	return normalized, nil
}

// allModelsMarker in a person's override means every model for them.
const allModelsMarker = "*"

// normalizePersonAllowedModels is a person's override as stored: nil (no
// override: the account's list applies), ["*"] (every model), or a list.
func normalizePersonAllowedModels(models []string) ([]string, error) {
	if containsFold(models, allModelsMarker) {
		return []string{allModelsMarker}, nil
	}
	return validateAllowedModels(models)
}

// effectiveAllowedModels is a person's list on a shared account: their
// override when they have one ("*" = every model, nil), else the account's.
func effectiveAllowedModels(account, override []string) []string {
	return effectiveAllowedModelsForProvider("", account, override)
}

func effectiveAllowedModelsForProvider(provider string, account, override []string) []string {
	switch {
	case len(override) == 0:
		return currentAllowedModels(provider, account)
	case containsFold(override, allModelsMarker):
		return nil
	}
	return currentAllowedModels(provider, override)
}

// currentAllowedModels swaps retired model ids in a saved list for their
// replacement from the shared retired-model table, so an admin's list keeps
// offering the model family without being re-saved.
func currentAllowedModels(provider string, models []string) []string {
	if len(models) == 0 {
		return models
	}
	out := make([]string, 0, len(models))
	for _, model := range models {
		if current := llmtypes.CurrentModelID(provider, model); current != "" && !containsFold(out, current) {
			out = append(out, current)
		}
	}
	return out
}

type modelLimitPersonKey struct{}

// withModelLimitPerson names the person whose allowed models a model
// resolution under ctx uses, where the caller knows it better than ctx.
func withModelLimitPerson(ctx context.Context, person string) context.Context {
	if strings.TrimSpace(person) == "" {
		return ctx
	}
	return context.WithValue(ctx, modelLimitPersonKey{}, strings.TrimSpace(person))
}

// modelLimitPerson is the person a shared account's allowed models are read
// for: the one named by withModelLimitPerson, else the signed-in principal
// of ctx (a Slack channel bot turn resolves to the owner it is billed to,
// like its token limits). "" when ctx names nobody: the account's list.
func modelLimitPerson(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if person, ok := ctx.Value(modelLimitPersonKey{}).(string); ok && person != "" {
		return person
	}
	principal := ""
	if claims := GetUserFromContext(ctx); claims != nil {
		principal = strings.TrimSpace(claims.UserID)
	}
	if principal == "" {
		if id, ok := ctx.Value(common.UserIDKey).(string); ok {
			principal = strings.TrimSpace(id)
		}
	}
	if principal == "" {
		return ""
	}
	return tokenLimitOwnerForScope(ctx, providerAccountScope{Principal: principal})
}

// personAccountAllowedModels is the person's override for provider's shared
// account (nil when none, or the person is unknown).
func personAccountAllowedModels(person, provider string) []string {
	if strings.TrimSpace(person) == "" {
		return nil
	}
	rec := directoryUserFor(person, "", "")
	if rec == nil {
		return nil
	}
	return rec.AccountAllowedModels[provider]
}

// modelAllowed reports whether model may run on an account whose list is
// allowed. An empty list admits every model.
func modelAllowed(allowed []string, model string) bool {
	return len(allowed) == 0 || containsFold(allowed, strings.TrimSpace(model))
}

func disallowedModelError(model, accountName string, allowed []string) error {
	if strings.TrimSpace(accountName) == "" {
		accountName = adminManagedProviderAccountName
	}
	return fmt.Errorf("%s is not allowed on %s; allowed: %s", strings.TrimSpace(model), accountName, strings.Join(allowed, ", "))
}

// serverAccountModels is the list of models a provider's server account allows: the administrator's, else, for Pi on a
// deployment that supplies its own Pi models (PI_CLI_AGENT_TEMPLATE_DIR), those models, because the deployment has a key
// for them only. One list for every reader (the chat's model before its runtime binds, the pickers, the account view, the
// usage report), so the running CLI, the saved request and live input (steering) all name the same model.
func serverAccountModels(settings providerAccountSettings, provider string) []string {
	if list := settings.AllowedModels[provider]; len(list) > 0 {
		return list
	}
	if provider != "pi-cli" {
		return nil
	}
	var models []string
	for _, model := range deploymentPiModels(false) {
		models = append(models, model.ModelID)
	}
	return models
}

// userAccountAllowedModels returns the effective allowed-model list for a
// user-owned provider connection. A Pi Google AI Ultra CLI-login account
// defaults to the Google AI Ultra plan models so model pickers and turns route
// to google-ai-ultra/* rather than unrelated API-key providers.
func userAccountAllowedModels(record storedProviderConnection) []string {
	if len(record.AllowedModels) > 0 {
		return currentAllowedModels(record.Provider, record.AllowedModels)
	}
	if record.Provider == "pi-cli" && record.AuthMethod == "cli_login" && strings.EqualFold(strings.TrimSpace(record.UnderlyingProvider), "google-ai-ultra") {
		return picli.GoogleAIUltraModels()
	}
	return nil
}

// accountAllowedModels returns the allowed-model list of the account a model
// runs on and the account's display name. An empty connectionID, a
// "global:<provider>" id and the server-default marker all mean the
// provider's server account, whose list is the effective one of the person
// modelLimitPerson(ctx) names. A list is a plain lookup: who may use the
// account is decided separately by admitProviderAccount.
func accountAllowedModels(ctx context.Context, provider, connectionID string) ([]string, string, error) {
	provider, connectionID = strings.TrimSpace(provider), strings.TrimSpace(connectionID)
	if connectionID == "" || strings.HasPrefix(connectionID, "global:") || strings.HasPrefix(connectionID, llmguard.ServerDefaultConnectionPrefix) {
		if provider == "" {
			return nil, adminManagedProviderAccountName, nil
		}
		settings, err := loadProviderAccountSettings(ctx)
		if err != nil {
			return nil, adminManagedProviderAccountName, err
		}
		allowed := effectiveAllowedModelsForProvider(provider, serverAccountModels(settings, provider), personAccountAllowedModels(modelLimitPerson(ctx), provider))
		return allowed, adminManagedProviderAccountName, nil
	}
	providerConnectionsMu.Lock()
	records, err := loadProviderConnections(ctx)
	providerConnectionsMu.Unlock()
	if err != nil {
		return nil, "", err
	}
	for _, record := range records {
		if record.ID == connectionID && (provider == "" || record.Provider == provider) {
			return userAccountAllowedModels(record), record.DisplayName, nil
		}
	}
	return nil, "", nil
}

// checkAccountModel refuses a model the account does not allow. An empty model
// (the provider's own default) passes: resolveAccountModel picks the model.
func checkAccountModel(ctx context.Context, provider, connectionID, model string) error {
	model = strings.TrimSpace(model)
	if model == "" {
		return nil
	}
	model = llmtypes.CurrentModelID(provider, model)
	allowed, name, err := accountAllowedModels(ctx, provider, connectionID)
	if err != nil {
		return fmt.Errorf("cannot read the allowed models of the account: %w", err)
	}
	if !modelAllowed(allowed, model) {
		return disallowedModelError(model, name, allowed)
	}
	return nil
}

// resolveAccountModel returns the model a turn runs on: model itself when the
// account allows it (or has no list), else the first allowed model. changed
// reports a substitution. A model that names nothing resolves to the first
// allowed model when the account has a list.
func resolveAccountModel(ctx context.Context, provider, connectionID, model string) (resolved string, changed bool, err error) {
	resolved, changed, err = resolveAllowedModel(ctx, provider, connectionID, model)
	if err != nil {
		return resolved, changed, err
	}
	// A model whose own token limit the person has used up is replaced like a disallowed one.
	allowed, _, _ := accountAllowedModels(ctx, provider, connectionID)
	capped, cappedChanged, err := applyModelTokenLimit(ctx, provider, connectionID, resolved, allowed)
	if err != nil {
		return resolved, changed, err
	}
	return capped, changed || cappedChanged, nil
}

func resolveAllowedModel(ctx context.Context, provider, connectionID, model string) (resolved string, changed bool, err error) {
	model = strings.TrimSpace(model)
	remapped := false
	if next, retired := llmtypes.ResolveRetiredModelID(provider, model); retired {
		accountID := canonicalProviderConnectionID(provider, connectionID)
		logOnChange("cli_models|retired|"+provider+"|"+accountID+"|"+model+"|"+next,
			"[CLI_MODELS] event=retired_model_remapped provider=%s account=%s from=%s to=%s",
			provider, accountID, model, next)
		model = next
		remapped = true
	}
	allowed, _, err := accountAllowedModels(ctx, provider, connectionID)
	if err != nil {
		return model, remapped, fmt.Errorf("cannot read the allowed models of the account: %w", err)
	}
	if len(allowed) == 0 || (model != "" && modelAllowed(allowed, model)) {
		return model, remapped, nil
	}
	replacement := allowed[0]
	if _, suffix, ok := strings.Cut(model, "/"); ok && suffix != "" {
		for _, candidate := range allowed {
			if _, candSuffix, candOK := strings.Cut(candidate, "/"); candOK && strings.EqualFold(candSuffix, suffix) {
				replacement = candidate
				break
			}
		}
	}
	if model != "" {
		accountID := canonicalProviderConnectionID(provider, connectionID)
		logOnChange("provider_account|substituted|"+provider+"|"+accountID+"|"+model+"|"+replacement,
			"[PROVIDER_ACCOUNT] event=model_substituted provider=%s account=%s requested=%s substituted=%s reason=model_not_allowed",
			provider, accountID, model, replacement)
	}
	return replacement, true, nil
}

// constrainProductChatModel applies the account's list to a product chat turn (Crew, Code, Goals, ...) before its runtime is bound. A model the
// account does not allow runs on the first allowed one instead: the turn never fails. It used to refuse a model that differed from the conversation's
// bound one, but after one fallback the conversation is bound to the allowed model while the browser keeps re-sending the saved one, so every later message
// was refused with a 422 (Code on server B, 2026-10-04). The pickers only offer allowed models, so a refusal protected nothing the fallback does not.
func constrainProductChatModel(ctx context.Context, query *QueryRequest) error {
	if strings.TrimSpace(query.Provider) == "" {
		return nil
	}
	model, changed, err := resolveAccountModel(ctx, query.Provider, query.ConnectionID, query.ModelID)
	if err != nil {
		return err
	}
	if changed {
		query.ModelID = model
		if query.LLMConfig != nil {
			configCopy := *query.LLMConfig
			configCopy.Primary.ModelID = model
			query.LLMConfig = &configCopy
		}
	}
	return nil
}

// constrainServerDefaultModels moves a product default whose model the
// provider's server account does not allow onto the first allowed model.
func constrainServerDefaultModels(defaults map[string]productDefault, settings providerAccountSettings) {
	for product, value := range defaults {
		allowed := serverAccountModels(settings, value.Provider)
		if len(allowed) > 0 && !modelAllowed(allowed, value.Model) {
			value.Model = allowed[0]
			defaults[product] = value
		}
	}
}

// applyAccountAllowedModels merges an admin's per-account model overrides
// into rec: each named account's override is replaced; null or [] removes it.
func applyAccountAllowedModels(rec *UserRecord, requested map[string][]string) error {
	if len(requested) == 0 {
		return nil
	}
	next := map[string][]string{}
	for provider, models := range rec.AccountAllowedModels {
		next[provider] = models
	}
	for provider, models := range requested {
		provider = strings.TrimSpace(provider)
		if !validTokenLimitAccount(provider) {
			return fmt.Errorf("unknown shared account %q", provider)
		}
		normalized, err := normalizePersonAllowedModels(models)
		if err != nil {
			return err
		}
		if len(normalized) == 0 {
			delete(next, provider)
			continue
		}
		next[provider] = normalized
	}
	if len(next) == 0 {
		next = nil
	}
	rec.AccountAllowedModels = next
	return nil
}

// accountAllowedModelsSummary is a log line like "codex-cli=gpt-6|gpt-6-luna".
func accountAllowedModelsSummary(in map[string][]string) string {
	if len(in) == 0 {
		return "none"
	}
	parts := make([]string, 0, len(in))
	for provider, models := range in {
		parts = append(parts, provider+"="+strings.Join(models, "|"))
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

// knownProviderModelIDs is the provider's model catalog as the pickers list
// it (live account-listed / dynamic models merged with the code catalog);
// empty when the server knows none.
func knownProviderModelIDs(provider string) []string {
	if providerModelSelectionMode(provider) == "dynamic" {
		var ids []string
		seen := map[string]bool{}
		if resp := getDynamicModels(provider, true, false); resp != nil {
			for _, model := range resp.Models {
				id := strings.TrimSpace(model.ModelID)
				key := strings.ToLower(id)
				if key == "" || seen[key] || llmtypes.IsRetiredModelID(provider, id) {
					continue
				}
				seen[key] = true
				ids = append(ids, id)
			}
		}
		return ids
	}
	models, _ := catalogModelsForProvider(provider)
	ids := make([]string, 0, len(models))
	for _, model := range models {
		ids = append(ids, model.ModelID)
	}
	return ids
}

// checkKnownModels refuses a model id the provider's catalog does not list,
// when the provider has a catalog. "*" always passes.
func checkKnownModels(provider string, models []string) error {
	catalog := knownProviderModelIDs(provider)
	if len(catalog) == 0 {
		return nil
	}
	var unknown []string
	for _, model := range models {
		current := llmtypes.CurrentModelID(provider, model)
		if current != allModelsMarker && !containsFold(catalog, current) {
			unknown = append(unknown, model)
		}
	}
	if len(unknown) > 0 {
		return fmt.Errorf("unknown %s model(s): %s; known: %s", provider, strings.Join(unknown, ", "), strings.Join(catalog, ", "))
	}
	return nil
}

// personOwnProviders lists the providers the person has an account of their own for, read once per request: their own
// account's model list is its own, so the shared account's list does not narrow what they are offered.
func personOwnProviders(ctx context.Context, person string) map[string]bool {
	own := map[string]bool{}
	if strings.TrimSpace(person) == "" {
		return own
	}
	providerConnectionsMu.Lock()
	records, err := loadProviderConnections(ctx)
	providerConnectionsMu.Unlock()
	if err != nil {
		return own
	}
	for _, record := range records {
		if !record.Removed && record.OwnerUserID == person {
			own[record.Provider] = true
		}
	}
	return own
}

// limitProfileModelsToAccount narrows each engine of the profile a person reads to the models their account allows, in
// the profile's Models field (what the composer's model switcher offers): when the shared server account has an
// allowed-model list, an engine offers just those models (the server already runs a disallowed choice on the first
// allowed model, so offering the rest picked a model that never ran). This copy only changes the response, the
// picker's choices: the server enforces the allowed list separately, against its own registry profile. An engine that
// curates its own Models keeps the ones the account allows; a person with their own account for the provider keeps
// the profile as is. The registry's profile is shared: the options are copied, never edited.
func limitProfileModelsToAccount(ctx context.Context, person string, profile agentprofiles.Profile) agentprofiles.Profile {
	if len(profile.Runtime.ProviderOptions) == 0 {
		return profile
	}
	ctx = withModelLimitPerson(ctx, person)
	own := personOwnProviders(ctx, person)
	options := make([]agentprofiles.ProviderOption, len(profile.Runtime.ProviderOptions))
	copy(options, profile.Runtime.ProviderOptions)
	changed := false
	for i := range options {
		provider := strings.TrimSpace(options[i].Provider)
		if provider == "" || own[provider] {
			if provider != "" {
				logOnChange("model_limit|profile|"+person+"|"+provider,
					"[MODEL_LIMIT] event=unlimited surface=profile person=%s provider=%s reason=own_account", person, provider)
			}
			continue
		}
		allowed, _, err := accountAllowedModels(ctx, provider, "")
		if err != nil || len(allowed) == 0 {
			if err != nil {
				logOnChange("model_limit|profile|"+person+"|"+provider,
					"[MODEL_LIMIT] event=unlimited surface=profile person=%s provider=%s allowed=%d reason=read_error error=%v", person, provider, len(allowed), err)
			} else {
				logOnChange("model_limit|profile|"+person+"|"+provider,
					"[MODEL_LIMIT] event=unlimited surface=profile person=%s provider=%s allowed=0 reason=none", person, provider)
			}
			continue
		}
		logOnChange("model_limit|profile|"+person+"|"+provider,
			"[MODEL_LIMIT] event=limited surface=profile person=%s provider=%s models=%d", person, provider, len(allowed))
		var models []string
		if len(options[i].Models) > 0 {
			for _, model := range options[i].Models {
				if modelAllowed(allowed, model) {
					models = append(models, model)
				}
			}
		}
		if len(models) == 0 {
			models = append([]string(nil), allowed...)
		}
		options[i].Models = models
		changed = true
	}
	for i := range options {
		provider := strings.TrimSpace(options[i].Provider)
		if provider == "" || own[provider] || len(options[i].ReasoningEfforts) == 0 {
			continue
		}
		if maxEffort := accountMaxEffort(ctx, provider, ""); maxEffort != "" {
			filtered := filterReasoningEfforts(options[i].ReasoningEfforts, maxEffort)
			if len(filtered) > 0 && len(filtered) != len(options[i].ReasoningEfforts) {
				options[i].ReasoningEfforts = filtered
				changed = true
			}
		}
	}
	if changed {
		profile.Runtime.ProviderOptions = options
	}
	return profile
}

// reasoningEffortRank orders supported reasoning effort levels from lowest to highest.
var reasoningEffortRank = map[string]int{
	"minimal":    1,
	"low":        2,
	"medium":     3,
	"high":       4,
	"xhigh":      5,
	"max":        6,
	"ultra":      7,
	"persistent": 8,
}

// normalizeMaxEffort validates and normalizes a company account's max_effort setting.
// Empty string clears the cap (uncapped).
func normalizeMaxEffort(raw string) (string, error) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return "", nil
	}
	if _, ok := reasoningEffortRank[trimmed]; !ok {
		return "", fmt.Errorf("max_effort must be one of minimal, low, medium, high, xhigh, max, ultra, persistent (or empty to clear)")
	}
	return trimmed, nil
}

// accountMaxEffort returns the configured max_effort cap for a server/company account (including
// a synced company account on a linked desktop/SSH machine), or "" when uncapped.
func accountMaxEffort(ctx context.Context, provider, connectionID string) string {
	provider, connectionID = strings.TrimSpace(provider), strings.TrimSpace(connectionID)
	if provider == "" {
		return ""
	}
	if connectionID != "" && !strings.HasPrefix(connectionID, "global:") && !strings.HasPrefix(connectionID, llmguard.ServerDefaultConnectionPrefix) {
		providerConnectionsMu.Lock()
		records, err := loadProviderConnections(ctx)
		providerConnectionsMu.Unlock()
		if err == nil {
			for _, record := range records {
				if record.ID == connectionID && record.ViaConnection != "" {
					return strings.ToLower(strings.TrimSpace(record.MaxEffort))
				}
			}
		}
		return ""
	}
	settings, err := loadProviderAccountSettings(ctx)
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(settings.MaxEffort[provider]))
}

// clampReasoningEffort enforces maxEffort on a requested reasoning effort level.
// If requested is empty or exceeds maxEffort, it returns maxEffort and changed=true.
func clampReasoningEffort(requested, maxEffort string) (string, bool) {
	maxLevel := strings.ToLower(strings.TrimSpace(maxEffort))
	maxRank, ok := reasoningEffortRank[maxLevel]
	if !ok {
		return requested, false
	}
	reqLevel := strings.ToLower(strings.TrimSpace(requested))
	if reqLevel == "" {
		return maxLevel, true
	}
	reqRank, known := reasoningEffortRank[reqLevel]
	if !known || reqRank > maxRank {
		return maxLevel, true
	}
	return reqLevel, false
}

// claudeModelSupportsEffort reports whether an Anthropic model is known to accept
// output_config.effort. Small/background models (Haiku, older Claude 3.x) reject it.
func claudeModelSupportsEffort(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	if m == "" || strings.Contains(m, "haiku") {
		return false
	}
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	for _, prefix := range []string{
		"claude-opus-4-5", "claude-opus-4-6", "claude-opus-4-7", "claude-opus-4-8", "claude-opus-4-9", "claude-opus-5", "claude-opus-6",
		"claude-sonnet-4-5", "claude-sonnet-4-6", "claude-sonnet-4-7", "claude-sonnet-4-8", "claude-sonnet-4-9", "claude-sonnet-5", "claude-sonnet-6",
		"claude-fable-5", "claude-fable-6",
	} {
		if strings.HasPrefix(m, prefix) {
			return true
		}
	}
	return false
}

// providerEffortForCap translates a generic account max_effort cap (minimal..persistent)
// into the highest reasoning effort accepted by the target provider/model that does not
// exceed the cap (or the provider's lowest accepted level when the cap is below it).
func providerEffortForCap(provider, model, maxEffort string) string {
	capLevel := strings.ToLower(strings.TrimSpace(maxEffort))
	capRank, ok := reasoningEffortRank[capLevel]
	if !ok {
		return ""
	}
	var allowed []string
	switch provider {
	case "claude-code":
		// Anthropic output_config.effort accepts low, medium, high, max.
		allowed = []string{"low", "medium", "high", "max"}
	case "codex-cli":
		if spec, ok := modelspecs.For(model, "codex-cli"); ok && len(spec.ReasoningEffortLevels) > 0 {
			for _, lvl := range spec.ReasoningEffortLevels {
				if l := strings.ToLower(strings.TrimSpace(lvl)); l != "" && l != "none" {
					allowed = append(allowed, l)
				}
			}
		}
		if len(allowed) == 0 {
			allowed = []string{"low", "medium", "high", "xhigh"}
		}
	case "pi-cli":
		if spec, ok := modelspecs.For(model, "pi-cli"); ok && len(spec.ReasoningEffortLevels) > 0 {
			for _, lvl := range spec.ReasoningEffortLevels {
				if l := strings.ToLower(strings.TrimSpace(lvl)); l != "" && l != "none" {
					allowed = append(allowed, l)
				}
			}
		}
		if len(allowed) == 0 {
			allowed = []string{"low", "medium", "high"}
		}
	default:
		return capLevel
	}
	best, bestRank := "", 0
	lowest, lowestRank := "", 0
	for _, lvl := range allowed {
		rank, known := reasoningEffortRank[lvl]
		if !known {
			continue
		}
		if lowest == "" || rank < lowestRank {
			lowest, lowestRank = lvl, rank
		}
		if rank <= capRank && rank > bestRank {
			best, bestRank = lvl, rank
		}
	}
	if best != "" {
		return best
	}
	return lowest
}

// clampProviderReasoningEffort enforces maxEffort on a requested effort while translating
// any written value into one accepted by provider/model. When requested is empty, it injects
// the translated cap only if allowInject is true.
func clampProviderReasoningEffort(provider, model, requested, maxEffort string, allowInject bool) (string, bool) {
	capLevel := strings.ToLower(strings.TrimSpace(maxEffort))
	capRank, ok := reasoningEffortRank[capLevel]
	if !ok {
		return requested, false
	}
	effectiveCap := providerEffortForCap(provider, model, capLevel)
	if effectiveCap == "" {
		return requested, false
	}
	reqLevel := strings.ToLower(strings.TrimSpace(requested))
	if reqLevel == "" {
		if !allowInject {
			return requested, false
		}
		return effectiveCap, true
	}
	reqRank, known := reasoningEffortRank[reqLevel]
	if known && reqRank <= capRank {
		return reqLevel, false
	}
	if reqLevel == effectiveCap {
		return reqLevel, false
	}
	return effectiveCap, true
}

// filterReasoningEfforts drops effort levels higher than maxEffort while preserving order.
func filterReasoningEfforts(levels []string, maxEffort string) []string {
	maxRank, ok := reasoningEffortRank[strings.ToLower(strings.TrimSpace(maxEffort))]
	if !ok {
		return levels
	}
	out := make([]string, 0, len(levels))
	for _, level := range levels {
		if rank, known := reasoningEffortRank[strings.ToLower(strings.TrimSpace(level))]; known && rank <= maxRank {
			out = append(out, level)
		}
	}
	return out
}
