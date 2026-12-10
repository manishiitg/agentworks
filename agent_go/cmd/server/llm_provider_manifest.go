package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
	llm "github.com/manishiitg/multi-llm-provider-go"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/picli"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/utils"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
)

// providerManifestEntry is the per-provider metadata returned by the manifest endpoint.
type providerManifestEntry struct {
	ID                    string                            `json:"id"`
	DisplayName           string                            `json:"display_name"`
	Description           string                            `json:"description"`
	Kind                  string                            `json:"kind"`
	IntegrationKind       string                            `json:"integration_kind"`
	ModelSelectionMode    string                            `json:"model_selection_mode"`
	AuthDescription       string                            `json:"auth_description"`
	RuntimeCommand        string                            `json:"runtime_command,omitempty"`
	RuntimeAvailable      *bool                             `json:"runtime_available,omitempty"`
	InstallCommand        string                            `json:"install_command,omitempty"`
	InstallAvailable      bool                              `json:"install_available"`
	InstalledVersion      string                            `json:"installed_version,omitempty"`
	MinSupportedVersion   string                            `json:"min_supported_version,omitempty"`
	UpdateStatus          string                            `json:"update_status,omitempty"`
	AuthConfigured        bool                              `json:"auth_configured"`
	AuthSource            string                            `json:"auth_source,omitempty"`
	Usable                bool                              `json:"usable"`
	SetupHint             string                            `json:"setup_hint,omitempty"`
	RequiresAPIKey        bool                              `json:"requires_api_key"`
	SupportsDynamicModels bool                              `json:"supports_dynamic_models"`
	DefaultModelID        string                            `json:"default_model_id"`
	DefaultTierModels     *llm.CodingAgentDefaultTierModels `json:"default_tier_models,omitempty"`
	Models                []*llmtypes.ModelMetadata         `json:"models"`
	Capabilities          []string                          `json:"capabilities"`
	CodingAgent           *providerCodingAgentInfo          `json:"coding_agent,omitempty"`
	APIKeyEnv             string                            `json:"api_key_env,omitempty"`
	APIKeyURL             string                            `json:"api_key_url,omitempty"`
}

type providerCodingAgentInfo = apicontract.ProviderCodingAgentInfo
type integrationKindInfo = apicontract.IntegrationKindInfo

type providerManifestResponse struct {
	Providers         []providerManifestEntry        `json:"providers"`
	IntegrationKinds  map[string]integrationKindInfo `json:"integration_kinds"`
	ProviderOrder     []string                       `json:"provider_order"`
	RuntimeSearchDirs []string                       `json:"runtime_search_dirs,omitempty"`
}

type dynamicModelEntry = apicontract.DynamicModelEntry
type dynamicModelsResponse = apicontract.DynamicModelsResponse

// --- Provider static metadata ---

type providerStaticInfo struct {
	displayName     string
	description     string
	integrationKind string
	authDescription string
	requiresAPIKey  bool
	apiKeyEnv       string
	apiKeyURL       string
}

var providerStaticInfoMap = map[string]providerStaticInfo{
	"codex-cli": {
		displayName:     "OpenAI Codex CLI",
		description:     "Uses the locally installed codex CLI. Authentication via codex login or CODEX_API_KEY.",
		integrationKind: "coding_agent",
		authDescription: "Local CLI (API key optional)",
		requiresAPIKey:  false,
	},
	"cursor-cli": {
		displayName:     "Cursor CLI",
		description:     "Uses your Cursor account for coding chats.",
		integrationKind: "coding_agent",
		authDescription: "Local CLI (API key optional)",
		requiresAPIKey:  false,
	},
	"pi-cli": {
		displayName:     "Pi CLI",
		description:     "Uses Pi CLI through native RPC for Pi model IDs across Gemini, Z.AI, Kimi, MiniMax, DeepSeek, and custom Pi providers.",
		integrationKind: "coding_agent",
		authDescription: "Local CLI (Pi provider API key)",
		requiresAPIKey:  false,
		apiKeyEnv:       "Provider-specific: GEMINI_API_KEY, ZAI_API_KEY, KIMI_API_KEY, MINIMAX_API_KEY, DEEPSEEK_API_KEY, etc.",
		apiKeyURL:       "https://pi.dev/docs/latest/providers",
	},
	"muse-cli": {
		displayName:     "Muse",
		description:     "Uses the locally installed muse CLI (Meta). Authentication via muse login or META_API_KEY.",
		integrationKind: "coding_agent",
		authDescription: "Local CLI (Meta login or API key)",
		requiresAPIKey:  false,
		apiKeyEnv:       "META_API_KEY",
	},
	"agy-cli": {
		displayName:     "Antigravity CLI",
		description:     "Uses the locally installed agy CLI (Google Antigravity). The terminal shows live progress; assistant text and tool receipts appear after each turn. Sign in with Google in the guided terminal, or use API-key mode for unattended setups (see the setup guide).",
		integrationKind: "coding_agent",
		authDescription: "Local CLI (Google sign-in)",
		requiresAPIKey:  false,
	},
	"claude-code": {
		displayName:     "Claude Code",
		description:     "Uses the locally installed claude CLI. Handles its own authentication, model selection, and tool execution.",
		integrationKind: "coding_agent",
		authDescription: "Local CLI (no API key)",
		requiresAPIKey:  false,
	},
}

func providerModelSelectionMode(provider string) string {
	switch provider {
	case "cursor-cli", "pi-cli":
		return "dynamic"
	default:
		return "fixed_tier"
	}
}

func providerKind(provider string) string {
	if common.IsCLIProvider(provider) {
		return "local_cli"
	}
	return "api"
}

func providerCodingAgentManifestInfo(provider, modelID string) *providerCodingAgentInfo {
	contract, ok := llm.GetCodingAgentProviderContract(llm.Provider(provider), modelID)
	if !ok {
		return nil
	}
	return &providerCodingAgentInfo{
		Transport:               string(contract.Transport),
		SupportsLiveInput:       contract.SupportsLiveInput,
		SupportsInterrupt:       contract.SupportsInterrupt,
		SupportsStatusLine:      contract.SupportsStatusLine,
		SupportsTerminalStream:  contract.SupportsTerminalStream,
		UsesMCPBridge:           contract.UsesMCPBridge,
		SupportsBridgeOnlyTools: contract.SupportsBridgeOnlyTools,
		SupportsNativeResume:    contract.SupportsNativeResume,
		HandlesTmuxSessionLoss:  contract.HandlesTmuxSessionLoss,
	}
}

// providerInstallCommandForOS returns the allowlisted install command for a
// coding provider on the given OS from the single coding-agent contract table,
// or "" when provider is not a registered coding agent.
func providerInstallCommandForOS(provider, goos string) string {
	return llm.CodingAgentInstallCommandForOS(llm.Provider(normalizeManagedProvider(provider)), goos)
}

// providerInstallCommand returns the allowlisted install command for coding
// providers on the current host OS, or "" for API providers / unsupported OSes.
func providerInstallCommand(provider string) string {
	return providerInstallCommandForOS(provider, providerInstallHostOS)
}

// codingCLIVersion describes one probed CLI for the manifest.
type codingCLIVersion struct {
	installed string
	floor     string
	status    string // supported|unsupported|unknown
}

// probeCodingCLIVersions probes installed versions for coding providers in
// parallel. "unknown" means the probe failed (missing binary, timeout);
// the page shows RuntimeAvailable=false alongside it.
// cliVersionWaitBudget is how long the provider list waits for --version
// probes. The version only drives "update available", so a slow probe (a
// small box busy self-updating CLIs right after start) must not hold the
// list: it finishes in the background and fills the cache for the next load.
var cliVersionWaitBudget = 2 * time.Second

func probeCodingCLIVersions(ctx context.Context, providers []string) map[string]codingCLIVersion {
	out := make(map[string]codingCLIVersion, len(providers))
	var mu sync.Mutex
	var wg sync.WaitGroup
	// Probes outlive the request when they run past the wait budget.
	bg := context.WithoutCancel(ctx)
	for _, provider := range providers {
		contract, ok := llm.GetCodingAgentProviderContract(llm.Provider(provider), "")
		if !ok {
			continue
		}
		wg.Add(1)
		go func(provider, floor, binary string) {
			defer wg.Done()
			started := time.Now()
			probeCtx, cancel := context.WithTimeout(bg, 15*time.Second)
			defer cancel()
			version, err := cachedCodingCLIVersion(probeCtx, provider, binary)
			if took := time.Since(started); took > cliVersionWaitBudget {
				log.Printf("[CLI_VERSION] event=probe_slow provider=%s duration_ms=%d ok=%t", provider, took.Milliseconds(), err == nil)
			}
			result := codingCLIVersion{floor: floor, status: "unknown"}
			if err == nil {
				result.installed = version
				result.status = cliUpdateStatus(version, floor)
			}
			mu.Lock()
			out[provider] = result
			mu.Unlock()
		}(provider, contract.MinCLIVersion, contract.RuntimeBinary)
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(cliVersionWaitBudget):
	}
	mu.Lock()
	defer mu.Unlock()
	snapshot := make(map[string]codingCLIVersion, len(out))
	for provider, result := range out {
		snapshot[provider] = result
	}
	return snapshot
}

// cliUpdateStatus maps an installed version against the certified floor.
func cliUpdateStatus(installed, floor string) string {
	if strings.TrimSpace(installed) == "" {
		return "unknown"
	}
	if llm.CompareCodingAgentCLIVersions(installed, floor) < 0 {
		return "unsupported"
	}
	return "supported"
}

func providerWorkflowTierDefaults(provider string) *llm.CodingAgentDefaultTierModels {
	if providerStaticInfoMap[provider].integrationKind != "coding_agent" {
		return nil
	}
	defaults, ok := llm.GetCodingAgentDefaultTierModels(llm.Provider(provider))
	if !ok {
		return nil
	}
	return defaults
}

func allProviderModelMetadata() []*llmtypes.ModelMetadata {
	return agentprofiles.PlatformModelMetadata()
}

func providerModelMetadata(provider string) []*llmtypes.ModelMetadata {
	provider = strings.ToLower(strings.TrimSpace(provider))
	var models []*llmtypes.ModelMetadata
	for _, model := range allProviderModelMetadata() {
		if model == nil || strings.ToLower(strings.TrimSpace(model.Provider)) != provider {
			continue
		}
		models = append(models, model)
	}
	return models
}

func providerModelIDs(provider string) []string {
	models := providerModelMetadata(provider)
	ids := make([]string, 0, len(models))
	for _, model := range models {
		if model == nil || strings.TrimSpace(model.ModelID) == "" {
			continue
		}
		ids = append(ids, model.ModelID)
	}
	return ids
}

// fallbackProviderModelIDs lists a coding-agent provider's own models when
// the metadata registry has none: Claude Code's capability list first, then
// the distinct tier-default model ids every coding provider publishes.
func fallbackProviderModelIDs(provider string) []string {
	if provider == "claude-code" {
		if ids := claudeCodeCapabilityModels(); len(ids) > 0 {
			return ids
		}
	}
	defaults, ok := llm.GetCodingAgentDefaultTierModels(llm.Provider(provider))
	if !ok {
		return nil
	}
	seen := map[string]bool{}
	var ids []string
	for _, ref := range []llm.CodingAgentTierModelRef{defaults.Main, defaults.High, defaults.Medium, defaults.Low} {
		if id := strings.TrimSpace(ref.ModelID); id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids
}

func claudeCodeCapabilityModels() []string {
	ids := providerModelIDs("claude-code")
	if len(ids) == 0 {
		// Mirrors claudecode.knownClaudeCodeModels (multi-llm-provider-go) as a
		// safety net if that metadata source is ever unavailable. Keep in sync
		// with it -- this fallback going stale is exactly what happened when
		// the 4.x model family was retired in favor of Claude 5 (this list
		// still named claude-opus-4-8/4-7/4-6 and claude-sonnet-4-6 for
		// months after they stopped being offered).
		return []string{
			"claude-code",
			"claude-fable-5-2",
			"claude-fable-5-1",
			"claude-opus-5-5",
			"claude-sonnet-5-5",
			"claude-haiku-5-5",
		}
	}
	return ids
}

// handleGetProviderManifest returns the full provider manifest for the frontend.
func (api *StreamingAPI) handleGetProviderManifest(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	keys := MergedProviderAPIKeys(ctx)
	allMetadata := allProviderModelMetadata()

	metadataByProvider := map[string][]*llmtypes.ModelMetadata{}
	for _, m := range allMetadata {
		if m == nil {
			continue
		}
		metadataByProvider[m.Provider] = append(metadataByProvider[m.Provider], m)
	}

	capabilitiesByProvider := buildProviderCapabilities(ctx)

	providerOrder := []string{
		"claude-code", "codex-cli", "cursor-cli", "pi-cli", "muse-cli", "agy-cli",
	}

	supported := getSupportedProviders()
	supportedSet := make(map[string]bool, len(supported))
	for _, p := range supported {
		supportedSet[p] = true
	}

	cliVersions := probeCodingCLIVersions(ctx, providerOrder)

	entries := make([]providerManifestEntry, 0, len(providerOrder))
	for _, provider := range providerOrder {
		if !supportedSet[provider] {
			continue
		}

		info, ok := providerStaticInfoMap[provider]
		if !ok {
			continue
		}

		authConfigured, authSource := providerAuthConfigured(provider, keys)
		usable, runtimeCommand, runtimeOK := providerUsable(provider, authConfigured)

		setupHint := ""
		if runtimeOK != nil && !*runtimeOK {
			setupHint = discoverySetupHint(provider, true)
		} else if !usable {
			setupHint = discoverySetupHint(provider, false)
		}

		defaultModel := llm.GetDefaultModel(llm.Provider(provider))
		if defaultModel == "" {
			opts := discoveryModelOptions(provider)
			if len(opts) > 0 {
				defaultModel = opts[0]
			}
		}

		models := metadataByProvider[provider]
		if models == nil {
			models = []*llmtypes.ModelMetadata{}
		}

		selectionMode := providerModelSelectionMode(provider)

		caps := capabilitiesByProvider[provider]
		if caps == nil {
			caps = []string{}
		}
		if hasAccountModelLister(provider) && !stringSliceContains(caps, "account_models") {
			caps = append(append([]string(nil), caps...), "account_models")
		}

		entry := providerManifestEntry{
			ID:                    provider,
			DisplayName:           info.displayName,
			Description:           info.description,
			Kind:                  providerKind(provider),
			IntegrationKind:       info.integrationKind,
			ModelSelectionMode:    selectionMode,
			AuthDescription:       info.authDescription,
			RuntimeCommand:        runtimeCommand,
			RuntimeAvailable:      runtimeOK,
			InstallCommand:        providerInstallCommand(provider),
			InstallAvailable:      providerInstallAvailable(provider),
			InstalledVersion:      cliVersions[provider].installed,
			MinSupportedVersion:   cliVersions[provider].floor,
			UpdateStatus:          cliVersions[provider].status,
			AuthConfigured:        authConfigured,
			AuthSource:            authSource,
			Usable:                usable,
			SetupHint:             setupHint,
			RequiresAPIKey:        info.requiresAPIKey,
			SupportsDynamicModels: selectionMode == "dynamic",
			DefaultModelID:        defaultModel,
			DefaultTierModels:     providerWorkflowTierDefaults(provider),
			Models:                models,
			Capabilities:          caps,
			CodingAgent:           providerCodingAgentManifestInfo(provider, defaultModel),
			APIKeyEnv:             info.apiKeyEnv,
			APIKeyURL:             info.apiKeyURL,
		}
		entries = append(entries, entry)
	}

	entries = limitManifestModelsToAccount(r, entries)

	var runtimeSearchDirs []string
	if IsLocalMode() && !IsMultiUserMode() {
		runtimeSearchDirs = runtimeFallbackDirs()
	}
	resp := providerManifestResponse{
		Providers: entries,
		IntegrationKinds: map[string]integrationKindInfo{
			"coding_agent": {Label: "Coding Agents", Description: "Local agent CLI runtimes"},
		},
		ProviderOrder:     providerOrder,
		RuntimeSearchDirs: runtimeSearchDirs,
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

// --- Dynamic model listing ---

var (
	dynamicModelCache   = map[string]*cachedDynamicModels{}
	dynamicModelCacheMu sync.RWMutex
)

type cachedDynamicModels struct {
	response  *dynamicModelsResponse
	fetchedAt time.Time
}

const dynamicModelCacheTTL = 5 * time.Minute

func (api *StreamingAPI) handleGetProviderModels(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	provider := vars["provider"]
	if provider == "" {
		http.Error(w, "provider is required", http.StatusBadRequest)
		return
	}
	if macProject := strings.TrimSpace(r.URL.Query().Get("mac_project")); macProject != "" {
		if api.routeCrewMacProviderModels(w, r, provider, macProject) {
			return
		}
	}

	if _, listed := accountModelListers[provider]; listed && r.URL.Query().Get("latest") == "true" {
		api.handleAccountModelPicker(w, r, provider)
		return
	}

	mode := providerModelSelectionMode(provider)

	if mode == "dynamic" {
		full := r.URL.Query().Get("full") == "true"
		availableOnly := r.URL.Query().Get("available_only") == "true"
		resp := limitProviderModelsToAccount(r, provider, full, getDynamicModels(provider, full, availableOnly))
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
		return
	}

	// Fixed tier / API — merge any cached live CLI models (from the shared
	// server account) with the code catalog so admin pickers (Allowed models)
	// see newly released CLI models without a deploy, while retired IDs stay hidden.
	allMetadata := allProviderModelMetadata()
	models := make([]dynamicModelEntry, 0)
	seen := map[string]bool{}
	source := "metadata_registry"
	if hasAccountModelLister(provider) {
		if live := cachedAccountModelsForProvider(provider); len(live) > 0 {
			for _, m := range live {
				key := strings.ToLower(strings.TrimSpace(m.ModelID))
				if key == "" || seen[key] || llmtypes.IsRetiredModelID(provider, m.ModelID) {
					continue
				}
				seen[key] = true
				models = append(models, m)
			}
			source = "cli_account_cached+metadata_registry"
		}
	}
	defaultModel := llm.GetDefaultModel(llm.Provider(provider))
	for _, m := range allMetadata {
		if m == nil || m.Provider != provider {
			continue
		}
		id := strings.TrimSpace(m.ModelID)
		key := strings.ToLower(id)
		if key == "" || seen[key] || llmtypes.IsRetiredModelID(provider, id) {
			continue
		}
		seen[key] = true
		models = append(models, dynamicModelEntry{
			ModelID:       id,
			ModelName:     m.ModelName,
			IsDefault:     id == defaultModel,
			ContextWindow: m.ContextWindow,
			CostInput:     m.InputCostPer1MTokens,
			CostOutput:    m.OutputCostPer1MTokens,
		})
	}
	if len(models) == 0 {
		// A local CLI provider whose metadata registry has no rows would
		// otherwise offer an empty Models list; fall back to the models the
		// CLI itself runs (capability list, then tier defaults).
		for _, id := range fallbackProviderModelIDs(provider) {
			models = append(models, dynamicModelEntry{ModelID: id, ModelName: id, IsDefault: id == defaultModel})
		}
	}

	resp := &dynamicModelsResponse{
		Provider:           provider,
		ModelSelectionMode: mode,
		Models:             models,
		Source:             source,
	}
	resp = limitProviderModelsToAccount(r, provider, r.URL.Query().Get("full") == "true", resp)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

// limitProviderModelsToAccount offers a person only the models their account may run: when the shared server account
// has an allowed-model list, the model pickers show just those (the server already runs a disallowed choice on the
// first allowed model, so offering the rest picked a model that never ran). An administrator asking for the full
// catalog (the Accounts page, where the list is set) still gets every model, and a person with their own account for
// the provider keeps every model. The response may be a shared cached one: it is copied, never edited.
func limitProviderModelsToAccount(r *http.Request, provider string, full bool, resp *dynamicModelsResponse) *dynamicModelsResponse {
	if resp == nil {
		return resp
	}
	if full && currentUserIsAdmin(r) {
		return resp
	}
	person := GetUserIDFromContext(r.Context())
	ctx := withModelLimitPerson(r.Context(), person)
	if personOwnProviders(ctx, person)[provider] {
		return resp
	}
	allowed, _, err := accountAllowedModels(ctx, provider, "")
	if err != nil || len(allowed) == 0 {
		return resp
	}
	limited := *resp
	limited.Models = make([]dynamicModelEntry, 0, len(allowed))
	seen := map[string]bool{}
	for _, model := range resp.Models {
		if modelAllowed(allowed, model.ModelID) {
			limited.Models = append(limited.Models, model)
			seen[strings.ToLower(strings.TrimSpace(model.ModelID))] = true
		}
	}
	// An allowed model the catalog does not list (a deployment's own model) is still offered.
	for _, id := range allowed {
		if !seen[strings.ToLower(strings.TrimSpace(id))] {
			limited.Models = append(limited.Models, dynamicModelEntry{ModelID: id, ModelName: id})
		}
	}
	return &limited
}

func getDynamicModels(provider string, full, availableOnly bool) *dynamicModelsResponse {
	cacheKey := provider
	if full {
		cacheKey = provider + ":full"
	}
	if availableOnly {
		cacheKey = provider + ":available"
	}

	dynamicModelCacheMu.RLock()
	cached, ok := dynamicModelCache[cacheKey]
	dynamicModelCacheMu.RUnlock()

	cacheTTL := dynamicModelCacheTTL
	if availableOnly {
		cacheTTL = 30 * time.Second
	}
	if ok && time.Since(cached.fetchedAt) < cacheTTL {
		return cached.response
	}

	var resp *dynamicModelsResponse
	switch provider {
	case "cursor-cli":
		resp = fetchCursorCLIModels()
	case "pi-cli":
		if availableOnly {
			resp = fetchAvailablePiCLIModels()
		} else {
			resp = fetchPiCLIModels(full)
		}
	default:
		resp = &dynamicModelsResponse{
			Provider:           provider,
			ModelSelectionMode: "dynamic",
			Models:             []dynamicModelEntry{},
			Source:             "unknown",
		}
	}

	dynamicModelCacheMu.Lock()
	dynamicModelCache[cacheKey] = &cachedDynamicModels{
		response:  resp,
		fetchedAt: time.Now(),
	}
	dynamicModelCacheMu.Unlock()

	return resp
}

func fetchAvailablePiCLIModels() *dynamicModelsResponse {
	resp := &dynamicModelsResponse{
		Provider:           "pi-cli",
		ModelSelectionMode: "dynamic",
		Models:             []dynamicModelEntry{},
		Source:             "cli_available",
		CacheTTLSeconds:    30,
		CachedAt:           time.Now().UTC().Format(time.RFC3339),
	}
	models, err := listPiCLIModelsFn()
	if err != nil && len(deploymentPiModels(true)) > 0 {
		// The deployment's own provider is available even when Pi's listing is not.
		models, err = nil, nil
	}
	if err != nil {
		resp.Source = "cli_available_error"
		resp.Error = err.Error()
		return resp
	}
	models = withDeploymentPiModels(models, true)
	resp.Models = models
	resp.Groups = dynamicModelGroups(models)
	return resp
}

func invalidatePiProviderCaches() {
	dynamicModelCacheMu.Lock()
	delete(dynamicModelCache, "pi-cli")
	delete(dynamicModelCache, "pi-cli:full")
	delete(dynamicModelCache, "pi-cli:available")
	dynamicModelCacheMu.Unlock()

	piCLIAuthProbeCache.Lock()
	piCLIAuthProbeCache.checkedAt = time.Time{}
	piCLIAuthProbeCache.authenticated = false
	piCLIAuthProbeCache.conclusive = false
	piCLIAuthProbeCache.Unlock()
}

func fetchCursorCLIModels() *dynamicModelsResponse {
	resp := &dynamicModelsResponse{
		Provider:           "cursor-cli",
		ModelSelectionMode: "dynamic",
		SupportsCustom:     true,
		CustomModelHint:    "Enter a model ID (e.g., gpt-5.5-high)",
		Source:             "cli_dynamic",
		CacheTTLSeconds:    300,
		CachedAt:           time.Now().UTC().Format(time.RFC3339),
	}

	_, err := runtimeAvailableForProvider("cursor-cli")
	if err != nil {
		resp.Source = "fallback_metadata"
		resp.Models = cursorFallbackModels()
		return resp
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	spec, err := cursorAccountCommand(ctx, "models")
	if err != nil {
		resp.Source = "fallback_metadata"
		resp.Models = cursorFallbackModels()
		return resp
	}
	listCmd := exec.CommandContext(ctx, spec.command, spec.args...)
	listCmd.Env = append(minimalChildEnv(), passthroughChildEnv("CURSOR_API_KEY")...)
	out, err := listCmd.Output()
	if err != nil {
		resp.Source = "fallback_metadata"
		resp.Models = cursorFallbackModels()
		return resp
	}

	models, groups := parseCursorModelList(string(out))
	if len(models) == 0 {
		resp.Source = "fallback_metadata"
		resp.Models = cursorFallbackModels()
		return resp
	}

	resp.Models = models
	resp.Groups = groups
	return resp
}

func parseCursorModelList(output string) ([]dynamicModelEntry, []string) {
	lines := strings.Split(output, "\n")
	models := make([]dynamicModelEntry, 0, len(lines))
	groupSet := map[string]bool{}
	groupOrder := []string{}

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "Available") || strings.HasPrefix(line, "Tip:") {
			continue
		}

		parts := strings.SplitN(line, " - ", 2)
		if len(parts) != 2 {
			continue
		}

		modelID := strings.TrimSpace(parts[0])
		modelName := strings.TrimSpace(parts[1])
		group := inferCursorModelGroup(modelID, modelName)

		if !groupSet[group] {
			groupSet[group] = true
			groupOrder = append(groupOrder, group)
		}

		models = append(models, dynamicModelEntry{
			ModelID:   modelID,
			ModelName: modelName,
			Group:     group,
			IsDefault: strings.Contains(strings.ToLower(modelName), "default"),
		})
	}

	return models, groupOrder
}

func inferCursorModelGroup(modelID, _ string) string {
	id := strings.ToLower(modelID)

	switch {
	case strings.HasPrefix(id, "composer"):
		return "Composer"
	case strings.Contains(id, "codex"):
		return "Codex"
	case strings.HasPrefix(id, "gpt-5.5"):
		return "GPT-5.5"
	case strings.HasPrefix(id, "gpt-5.4-nano"):
		return "GPT-5.4 Nano"
	case strings.HasPrefix(id, "gpt-5.4-mini"):
		return "GPT-5.4 Mini"
	case strings.HasPrefix(id, "gpt-5.4"):
		return "GPT-5.4"
	case strings.HasPrefix(id, "gpt-5.3"):
		return "GPT-5.3"
	case strings.HasPrefix(id, "gpt-5.2"):
		return "GPT-5.2"
	case strings.HasPrefix(id, "gpt-5.1"):
		return "GPT-5.1"
	case strings.HasPrefix(id, "gpt-5"):
		return "GPT-5"
	case strings.Contains(id, "claude-opus-5") || strings.Contains(id, "opus-5"):
		return "Claude Opus 5"
	case strings.Contains(id, "claude-opus-4-8") || strings.Contains(id, "opus-4-8"):
		return "Claude Opus 4.8"
	case strings.Contains(id, "claude-opus-4-7") || strings.Contains(id, "opus-4-7"):
		return "Claude Opus 4.7"
	case strings.Contains(id, "claude-4.6-opus") || strings.Contains(id, "opus-4-6"):
		return "Claude Opus 4.6"
	case strings.Contains(id, "claude-4.5-opus"):
		return "Claude Opus 4.5"
	case strings.Contains(id, "claude-sonnet-5-5"):
		return "Claude Sonnet 5.5"
	case strings.Contains(id, "claude-sonnet-5") || strings.Contains(id, "claude-5-sonnet"):
		return "Claude Sonnet 5"
	case strings.Contains(id, "claude-4.6-sonnet"):
		return "Claude Sonnet 4.6"
	case strings.Contains(id, "claude-4.5-sonnet"):
		return "Claude Sonnet 4.5"
	case strings.Contains(id, "claude-4-sonnet") || strings.Contains(id, "claude-sonnet-4"):
		return "Claude Sonnet 4"
	case strings.Contains(id, "claude"):
		return "Claude"
	case strings.Contains(id, "gemini"):
		return "Gemini"
	case strings.Contains(id, "grok"):
		return "Grok"
	case strings.Contains(id, "kimi"):
		return "Kimi"
	default:
		return "Other"
	}
}

func cursorFallbackModels() []dynamicModelEntry {
	allMetadata := utils.GetAllModelMetadata()
	models := make([]dynamicModelEntry, 0)
	for _, m := range allMetadata {
		if m == nil || m.Provider != "cursor-cli" {
			continue
		}
		models = append(models, dynamicModelEntry{
			ModelID:   m.ModelID,
			ModelName: m.ModelName,
			Group:     "Default",
			IsDefault: m.ModelID == "cursor-cli",
		})
	}
	return models
}

func fetchPiCLIModels(full bool) *dynamicModelsResponse {
	var models []dynamicModelEntry
	var source string

	if full {
		// Curated shortlist first (keeps pinned picks like the free Ox Alpha
		// model prominent), then the live OpenRouter catalog -- fetched fresh
		// from OpenRouter itself, so it carries real pricing/IsFree data --
		// and only then pi's own --list-models output. Order matters here:
		// mergePiModelEntries keeps the FIRST occurrence per ModelID, and
		// pi's own listing can legitimately include the same OpenRouter model
		// IDs with no pricing info at all (it doesn't know IsFree). Merging
		// cliModels in last means it can only ever ADD models neither other
		// source already covered, never silently mask a live-verified
		// IsFree=true with a pricing-blind duplicate.
		models = piFallbackModels()
		source = "curated_latest"
		if orModels, orErr := fetchOpenRouterCatalog(); orErr == nil && len(orModels) > 0 {
			models = mergePiModelEntries(models, orModels)
			source += "+openrouter_live"
		}
		if cliModels, err := listPiCLIModelsFn(); err == nil && len(cliModels) > 0 {
			models = mergePiModelEntries(models, cliModels)
			source += "+cli_full_catalog"
		}
	} else {
		models = piFallbackModels()
		source = "curated_latest"
	}

	if _, err := runtimeAvailableForProvider("pi-cli"); err == nil && !full {
		source = "curated_latest_runtime_available"
	}
	models = withDeploymentPiModels(models, false)

	resp := &dynamicModelsResponse{
		Provider:           "pi-cli",
		ModelSelectionMode: "dynamic",
		Models:             models,
		Groups:             dynamicModelGroups(models),
		SupportsCustom:     len(deploymentPiModels(false)) == 0, // a deployment's own models are the only ones with a key
		CustomModelHint:    "Enter any Pi model as provider/model, e.g. google/gemini-3.8-flash, zai/glm-5.3, or openrouter/minimax/minimax-m3-20260531",
		Source:             source,
		CacheTTLSeconds:    300,
		CachedAt:           time.Now().UTC().Format(time.RFC3339),
	}
	return resp
}

// openRouterModelsAPIURL is a package-level var (not a const) so a test can
// point it at an httptest.NewServer instead of the real OpenRouter API.
var openRouterModelsAPIURL = "https://openrouter.ai/api/v1/models"

type openRouterModelsResponse struct {
	Data []struct {
		ID            string `json:"id"`
		Name          string `json:"name"`
		ContextLength int    `json:"context_length"`
		Pricing       struct {
			Prompt     string `json:"prompt"`
			Completion string `json:"completion"`
		} `json:"pricing"`
		SupportedParameters []string `json:"supported_parameters"`
	} `json:"data"`
}

// fetchOpenRouterCatalog fetches OpenRouter's public, unauthenticated model
// catalog and maps it onto Pi's own "openrouter/<vendor>/<model>" model ID
// convention (OpenRouter's own id is already "<vendor>/<model>"; Pi's own
// "openrouter/" prefix is prepended the same way the existing hardcoded
// OpenRouter entries in piFallbackModels already do). A model is only
// IsFree when OpenRouter's own pricing reports both prompt and completion
// cost as exactly zero -- distinct from cost fields simply being unset,
// which the existing hardcoded shortlist entries mostly are (unknown cost,
// not confirmed free).
func fetchOpenRouterCatalog() ([]dynamicModelEntry, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, openRouterModelsAPIURL, nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 8 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("openrouter models API returned status %d", resp.StatusCode)
	}

	var parsed openRouterModelsResponse
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, err
	}

	models := make([]dynamicModelEntry, 0, len(parsed.Data))
	for _, m := range parsed.Data {
		if strings.TrimSpace(m.ID) == "" {
			continue
		}
		promptCost, promptErr := strconv.ParseFloat(strings.TrimSpace(m.Pricing.Prompt), 64)
		completionCost, completionErr := strconv.ParseFloat(strings.TrimSpace(m.Pricing.Completion), 64)
		isFree := promptErr == nil && completionErr == nil && promptCost == 0 && completionCost == 0
		models = append(models, dynamicModelEntry{
			ModelID:       "openrouter/" + m.ID,
			ModelName:     m.Name,
			Group:         "OpenRouter",
			IsFree:        isFree,
			SupportsTools: containsFold(m.SupportedParameters, "tools"),
			ContextWindow: m.ContextLength,
			CostInput:     promptCost * 1_000_000,
			CostOutput:    completionCost * 1_000_000,
		})
	}
	return models, nil
}

// listPiCLIModelsFn is a package-level var (not a direct call) so a test can
// substitute a canned pi --list-models result without shelling out to a real
// pi binary.
var listPiCLIModelsFn = listPiCLIModels

func listPiCLIModels() ([]dynamicModelEntry, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	runtimePath, err := runtimeAvailableForProvider("pi-cli")
	if err != nil {
		return nil, err
	}
	args := []string{"--list-models"}
	if filepath.Base(runtimePath) == "npx" {
		args = []string{"--yes", "@earendil-works/pi-coding-agent", "--list-models"}
	}
	cmd := exec.CommandContext(ctx, runtimePath, args...)
	cmd.Env = append(minimalChildEnv(), passthroughChildEnv("PI_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY")...)
	output, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	return parsePiCLIModelList(string(output)), nil
}

func parsePiCLIModelList(output string) []dynamicModelEntry {
	lines := strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n")
	models := make([]dynamicModelEntry, 0, len(lines))
	seen := map[string]bool{}
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if strings.EqualFold(fields[0], "provider") || strings.EqualFold(fields[0], "no") {
			continue
		}
		provider := strings.TrimSpace(fields[0])
		model := strings.TrimSpace(fields[1])
		if provider == "" || model == "" {
			continue
		}
		modelID := provider + "/" + model
		if seen[modelID] {
			continue
		}
		seen[modelID] = true
		entry := dynamicModelEntry{
			ModelID:   modelID,
			ModelName: piModelDisplayName(provider, model),
			Group:     piModelGroup(provider),
			IsDefault: modelID == picli.DefaultModelID,
		}
		if len(fields) >= 3 {
			entry.ContextWindow = parsePiCompactCount(fields[2])
		}
		models = append(models, entry)
	}
	return models
}

func mergePiModelEntries(primary, secondary []dynamicModelEntry) []dynamicModelEntry {
	merged := make([]dynamicModelEntry, 0, len(primary)+len(secondary))
	seen := map[string]bool{}
	for _, group := range [][]dynamicModelEntry{primary, secondary} {
		for _, model := range group {
			modelID := strings.TrimSpace(model.ModelID)
			if modelID == "" || seen[modelID] {
				continue
			}
			seen[modelID] = true
			merged = append(merged, model)
		}
	}
	return merged
}

func parsePiCompactCount(value string) int {
	value = strings.TrimSpace(strings.ToUpper(value))
	if value == "" {
		return 0
	}
	multiplier := 1.0
	switch {
	case strings.HasSuffix(value, "K"):
		multiplier = 1_000
		value = strings.TrimSuffix(value, "K")
	case strings.HasSuffix(value, "M"):
		multiplier = 1_000_000
		value = strings.TrimSuffix(value, "M")
	}
	n, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return 0
	}
	return int(n * multiplier)
}

func piModelDisplayName(provider, model string) string {
	return model + " (" + provider + ")"
}

func piModelGroup(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "google":
		return "Gemini"
	case "google-vertex":
		return "Google Vertex"
	case "anthropic":
		return "Anthropic"
	case "openai":
		return "OpenAI"
	case "openrouter":
		return "OpenRouter"
	case "bedrock":
		return "Amazon Bedrock"
	case "deepseek":
		return "DeepSeek"
	case "zai", "zai-coding-cn":
		return "Z.AI"
	case "minimax", "minimax-cn":
		return "MiniMax"
	case "kimi-coding", "moonshotai", "moonshotai-cn":
		return "Kimi"
	case "xai":
		return "xAI"
	case "nvidia":
		return "NVIDIA"
	case "qwen", "qwen-token-plan", "qwen-token-plan-cn", "qwen-token-plan-individual", "qwen-token-plan-individual-cn":
		return "Qwen"
	default:
		if provider == "" {
			return "Other"
		}
		return provider
	}
}

func dynamicModelGroups(models []dynamicModelEntry) []string {
	seen := map[string]bool{}
	groups := make([]string, 0)
	for _, model := range models {
		group := strings.TrimSpace(model.Group)
		if group == "" {
			group = "Other"
		}
		if seen[group] {
			continue
		}
		seen[group] = true
		groups = append(groups, group)
	}
	return groups
}

func piFallbackModels() []dynamicModelEntry {
	additional := []dynamicModelEntry{
		{
			ModelID:       "zai-coding-cn/glm-5.3",
			ModelName:     "GLM-5.3 (CN)",
			Group:         "Z.AI",
			ContextWindow: 1000000,
			CostInput:     1.4,
			CostOutput:    4.4,
		},
		{
			ModelID:       "minimax/MiniMax-M3",
			ModelName:     "MiniMax M3",
			Group:         "MiniMax",
			ContextWindow: 512000,
			CostInput:     0.6,
			CostOutput:    2.4,
		},
		{
			ModelID:       "minimax-cn/MiniMax-M3",
			ModelName:     "MiniMax M3 (CN)",
			Group:         "MiniMax",
			ContextWindow: 512000,
			CostInput:     0.6,
			CostOutput:    2.4,
		},
		{
			ModelID:       "kimi-coding/k3",
			ModelName:     "Kimi K3",
			Group:         "Kimi",
			ContextWindow: 1048576,
		},
		{
			ModelID:       "deepseek/deepseek-v4-pro",
			ModelName:     "DeepSeek V4 Pro",
			Group:         "DeepSeek",
			ContextWindow: 1048576,
			CostInput:     0.435,
			CostOutput:    0.87,
		},
		{
			// Pi's DeepSeek catalog names V4.1 Flash "deepseek-flash"; "deepseek-v4-flash" is a retired alias
			// (remapped in llmtypes' retired-model table).
			ModelID:       "deepseek/deepseek-flash",
			ModelName:     "DeepSeek V4.1 Flash",
			Group:         "DeepSeek",
			ContextWindow: 1000000,
			CostInput:     0.3,
			CostOutput:    1.2,
		},
		{
			ModelID:       "openrouter/openrouter/free",
			ModelName:     "Free Models Router",
			Group:         "OpenRouter",
			IsFree:        true,
			SupportsTools: true,
			ContextWindow: 200000,
		},
		{
			ModelID:       "openrouter/nvidia/nemotron-3-ultra-550b-a55b:free",
			ModelName:     "NVIDIA Nemotron 3 Ultra (free)",
			Group:         "OpenRouter",
			IsFree:        true,
			SupportsTools: true,
			ContextWindow: 1000000,
		},
		{
			ModelID:   "openrouter/minimax/minimax-m3-20260531",
			ModelName: "MiniMax M3",
			Group:     "OpenRouter",
		},
		{
			ModelID:   "openrouter/deepseek/deepseek-v4-flash-20260423",
			ModelName: "DeepSeek V4 Flash",
			Group:     "OpenRouter",
		},
		{
			ModelID:   "openrouter/deepseek/deepseek-v4-pro-20260423",
			ModelName: "DeepSeek V4 Pro",
			Group:     "OpenRouter",
		},
		{
			ModelID:   "openrouter/openrouter/owl-alpha",
			ModelName: "Owl Alpha",
			Group:     "OpenRouter",
		},
		{
			ModelID:   "openrouter/anthropic/claude-4.8-opus-20260528",
			ModelName: "Claude 4.8 Opus",
			Group:     "OpenRouter",
		},
		{
			ModelID:   "openrouter/anthropic/claude-4.6-sonnet-20260217",
			ModelName: "Claude 4.6 Sonnet",
			Group:     "OpenRouter",
		},
		{
			ModelID:   "openrouter/openai/gpt-5.5-20260423",
			ModelName: "GPT-5.5",
			Group:     "OpenRouter",
		},
		{
			ModelID:   "openrouter/xiaomi/mimo-v2.6-pro",
			ModelName: "MiMo V2.6 Pro",
			Group:     "OpenRouter",
		},
		{
			ModelID:   "openrouter/moonshotai/kimi-k3",
			ModelName: "Kimi K3",
			Group:     "OpenRouter",
		},
	}
	return mergePiModelEntries(piProviderCatalogModels(), additional)
}

func piProviderCatalogModels() []dynamicModelEntry {
	metadata := picli.GetAllPiCLIModels()
	models := make([]dynamicModelEntry, 0, len(metadata))
	for _, model := range metadata {
		if model == nil || strings.TrimSpace(model.ModelID) == "" {
			continue
		}
		provider, _, _ := strings.Cut(model.ModelID, "/")
		group := piModelGroup(provider)
		name := strings.TrimSpace(model.ModelName)
		if strings.HasPrefix(name, "Pi CLI (") && strings.HasSuffix(name, ")") {
			name = strings.TrimSuffix(strings.TrimPrefix(name, "Pi CLI ("), ")")
		}
		models = append(models, dynamicModelEntry{
			ModelID:       model.ModelID,
			ModelName:     name,
			Group:         group,
			IsDefault:     model.ModelID == picli.DefaultModelID,
			ContextWindow: model.ContextWindow,
			CostInput:     model.InputCostPer1MTokens,
			CostOutput:    model.OutputCostPer1MTokens,
		})
	}
	return models
}

func piCuratedModelIDs() []string {
	models := piFallbackModels()
	ids := make([]string, 0, len(models))
	for _, model := range models {
		if strings.TrimSpace(model.ModelID) != "" {
			ids = append(ids, model.ModelID)
		}
	}
	return ids
}

// limitManifestModelsToAccount narrows each provider's model catalog in the manifest to the models the person's
// account allows: the Code and Crew model pickers list the catalog, so a shared account limited to one model otherwise
// still showed every model of the provider while the server ran the allowed one (2026-10-15: eight Pi models). A
// provider with no list, or where the person has their own account, keeps its whole catalog. An allowed model the
// catalog does not list is added with its id as its name. The metadata entries are shared: only the slice is new.
func limitManifestModelsToAccount(r *http.Request, entries []providerManifestEntry) []providerManifestEntry {
	person := GetUserIDFromContext(r.Context())
	ctx := withModelLimitPerson(r.Context(), person)
	own := personOwnProviders(ctx, person)
	for i := range entries {
		provider := entries[i].ID
		if provider == "" || own[provider] {
			continue
		}
		allowed, _, err := accountAllowedModels(ctx, provider, "")
		if err != nil || len(allowed) == 0 {
			continue
		}
		models := make([]*llmtypes.ModelMetadata, 0, len(allowed))
		seen := map[string]bool{}
		for _, model := range entries[i].Models {
			if model != nil && modelAllowed(allowed, model.ModelID) {
				models = append(models, model)
				seen[strings.ToLower(strings.TrimSpace(model.ModelID))] = true
			}
		}
		for _, id := range allowed {
			if !seen[strings.ToLower(strings.TrimSpace(id))] {
				models = append(models, &llmtypes.ModelMetadata{Provider: provider, ModelID: id, ModelName: id})
			}
		}
		entries[i].Models = models
		logOnChange("model_limit|manifest|"+person+"|"+provider,
			"[MODEL_LIMIT] event=limited surface=manifest person=%s provider=%s models=%d", person, provider, len(models))
	}
	return entries
}
