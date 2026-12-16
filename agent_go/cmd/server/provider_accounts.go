package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/livefeed"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/llmguard"
)

// Provider accounts (docs/design/provider_accounts.md).
//
// Two kinds of account per provider:
//   - the server account ("global:<provider>"): installed by the deployment
//     (.env, the CLI login in the service HOME) or admin-configured (a key
//     saved on the Providers page). Who may use it comes from the
//     installation policy AGENTWORKS_PROVIDER_POLICY, which an admin may
//     override from the UI unless the installation pins it;
//   - user accounts: added by a person, private or shared with workflows,
//     Crews and people.
//
// connectionAPIKeys admits an account for one run scope on every turn; a
// denied account errors and never falls back to another account.

const providerAccountSettingsPath = "config/provider-account-settings.json"

// Product IDs used by account attribution and product defaults.
const (
	productWorkflows = "agentworks"
	productCrews     = "work"
)

var providerAccountSettingsMu sync.Mutex

// ---- availability ----------------------------------------------------------

// providerAvailability names people, never products. Admins always have access.
type providerAvailability struct {
	All   bool
	Users []string
}

type providerAvailabilityObject struct {
	Users []string `json:"users"`
}

func (a providerAvailability) MarshalJSON() ([]byte, error) {
	if a.All {
		return json.Marshal("all")
	}
	if len(a.Users) == 0 {
		return json.Marshal("admins")
	}
	return json.Marshal(providerAvailabilityObject{Users: a.Users})
}

func (a *providerAvailability) UnmarshalJSON(data []byte) error {
	var word string
	if json.Unmarshal(data, &word) == nil {
		switch word {
		case "all":
			*a = providerAvailability{All: true}
			return nil
		case "admins":
			*a = providerAvailability{}
			return nil
		}
		return fmt.Errorf(`available_to must be "all", "admins", or {"users":[person IDs]}`)
	}
	var object providerAvailabilityObject
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&object); err != nil || object.Users == nil {
		return fmt.Errorf(`available_to must be "all", "admins", or {"users":[person IDs]}; product grants must be migrated before starting this version`)
	}
	result := providerAvailability{}
	for _, user := range object.Users {
		if user = strings.TrimSpace(user); user != "" {
			result.Users = appendUniqueFold(result.Users, user)
		}
	}
	*a = result
	return nil
}

func normalizePolicyProduct(raw string) (string, bool) {
	product := strings.ToLower(strings.TrimSpace(raw))
	switch product {
	case "workflows", "workflow":
		product = productWorkflows
	case "crews", "crew":
		product = productCrews
	}
	if product == "" {
		return "", false
	}
	if product == productWorkflows || product == productCrews {
		return product, true
	}
	for _, known := range knownProductIDs() {
		if strings.EqualFold(known, product) {
			return product, true
		}
	}
	return "", false
}

func appendUniqueFold(values []string, value string) []string {
	for _, existing := range values {
		if strings.EqualFold(existing, value) {
			return values
		}
	}
	return append(values, value)
}

func productDisplayName(product string) string {
	switch strings.ToLower(product) {
	case productWorkflows:
		return "Workflows"
	case productCrews:
		return "Projects"
	}
	if product == "" {
		return product
	}
	return strings.ToUpper(product[:1]) + product[1:]
}

// Describe says who may use the account, in words for the UI.
func (a providerAvailability) Describe() string {
	if a.All {
		return "Everyone in the company"
	}
	if len(a.Users) == 0 {
		return "Only admins"
	}
	return "Chosen people"
}

func (a providerAvailability) admits(principal string) bool {
	if a.All {
		return true
	}
	if strings.TrimSpace(principal) == "" {
		return false
	}
	return principalIsAdmin(principal) || principalMatchesAny(principal, a.Users)
}

// ---- principals ------------------------------------------------------------

// principalClaims builds claims for a run principal from the user directory,
// so identity-keyed grants (username, email) match as they do for requests.
func principalClaims(userID string) *UserClaims {
	userID = strings.TrimSpace(userID)
	claims := &UserClaims{UserID: userID}
	if rec := directoryUserFor(userID, "", ""); rec != nil {
		claims.Username = rec.Username
		claims.Email = rec.Email
	}
	return claims
}

// principalIsAdmin mirrors currentUserIsAdmin for a principal without a
// request (scheduled and triggered runs).
func principalIsAdmin(userID string) bool {
	claims := principalClaims(userID)
	acc := userAccessForClaims(claims)
	if acc.Known {
		return acc.Admin && !acc.Disabled
	}
	return acc.Admin || workflowPermissionInfoForClaims(claims).CanManageWorkflowAccess
}

func principalIdentities(userID string) []string {
	identities := []string{}
	add := func(value string) {
		if value = normalizeWorkflowPermissionKey(value); value != "" {
			identities = appendUniqueFold(identities, value)
		}
	}
	add(userID)
	if rec := directoryUserFor(strings.TrimSpace(userID), "", ""); rec != nil {
		add(rec.ID)
		add(rec.Username)
		add(rec.Email)
	}
	return identities
}

func principalMatchesAny(userID string, list []string) bool {
	if strings.TrimSpace(userID) == "" || len(list) == 0 {
		return false
	}
	identities := principalIdentities(userID)
	for _, entry := range list {
		entry = normalizeWorkflowPermissionKey(entry)
		for _, identity := range identities {
			if entry == identity {
				return true
			}
		}
	}
	return false
}

// ---- installation policy and admin settings --------------------------------

type providerPolicyEntry struct {
	AvailableTo *providerAvailability `json:"available_to"`
	Pinned      bool                  `json:"pinned,omitempty"`
}

// installationProviderPolicy reads AGENTWORKS_PROVIDER_POLICY. Absent means
// every provider is available to everyone (today's behaviour).
func installationProviderPolicy() (map[string]providerPolicyEntry, error) {
	raw := strings.TrimSpace(os.Getenv("AGENTWORKS_PROVIDER_POLICY"))
	if raw == "" {
		return nil, nil
	}
	var parsed map[string]providerPolicyEntry
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return nil, fmt.Errorf("AGENTWORKS_PROVIDER_POLICY is not valid: %w", err)
	}
	policy := make(map[string]providerPolicyEntry, len(parsed))
	for provider, entry := range parsed {
		provider = strings.ToLower(strings.TrimSpace(provider))
		if entry.AvailableTo == nil {
			return nil, fmt.Errorf("AGENTWORKS_PROVIDER_POLICY: %s needs available_to", provider)
		}
		policy[provider] = entry
	}
	return policy, nil
}

type productDefault struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Account  string `json:"account,omitempty"`
	Pinned   bool   `json:"pinned,omitempty"`
}

// installationProductDefaults reads AGENTWORKS_PRODUCT_DEFAULTS.
func installationProductDefaults() (map[string]productDefault, error) {
	raw := strings.TrimSpace(os.Getenv("AGENTWORKS_PRODUCT_DEFAULTS"))
	if raw == "" {
		return nil, nil
	}
	var parsed map[string]productDefault
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return nil, fmt.Errorf("AGENTWORKS_PRODUCT_DEFAULTS is not valid: %w", err)
	}
	defaults := make(map[string]productDefault, len(parsed))
	for product, value := range parsed {
		normalized, ok := normalizePolicyProduct(product)
		if !ok {
			return nil, fmt.Errorf("AGENTWORKS_PRODUCT_DEFAULTS names an unknown product %q", product)
		}
		value.Provider = strings.TrimSpace(value.Provider)
		value.Model = strings.TrimSpace(value.Model)
		value.Account = strings.TrimSpace(value.Account)
		defaults[normalized] = value
	}
	return defaults, nil
}

// providerAccountSettings is the admin-editable, non-secret part: who may
// use each server account and each product's default. Stored in plain JSON.
type providerAccountSettings struct {
	AvailableTo     map[string]*providerAvailability `json:"available_to,omitempty"`
	ProductDefaults map[string]productDefault        `json:"product_defaults,omitempty"`
	// AllowedModels is, per provider, the models the server account allows;
	// absent means every model.
	AllowedModels map[string][]string `json:"allowed_models,omitempty"`
	// TokenLimits is, per provider, the default per-person daily and weekly
	// token limit on that server account (PLAT-693); absent is unlimited.
	TokenLimits map[string]*UserTokenLimits `json:"token_limits,omitempty"`
	// ModelTokenLimits is, per provider and then lower-cased model ID, the
	// default per-person daily and weekly token limit on that one model of
	// the server account; absent is no limit beyond the account's. A person
	// at one is moved to another allowed model (resolveAccountModel).
	ModelTokenLimits map[string]map[string]*UserTokenLimits `json:"model_token_limits,omitempty"`
	// AccentColors is an optional #RRGGBB badge color per server account.
	AccentColors map[string]string `json:"accent_colors,omitempty"`
	// Paused marks server accounts temporarily paused by an admin without signing out.
	Paused map[string]bool `json:"paused,omitempty"`
	// MaxEffort caps the maximum reasoning effort allowed on a server account (e.g. "medium"); absent means uncapped.
	MaxEffort map[string]string `json:"max_effort,omitempty"`
	// DisplayNames holds an optional admin-chosen label per server account (empty falls back to default).
	DisplayNames map[string]string `json:"display_names,omitempty"`
}

// The settings are cached in memory like the account registry: loaded once
// (at start, else on first use), updated in place on every save through the
// API. A read error with a cached value keeps the cached value.
var providerAccountSettingsCache struct {
	sync.Mutex
	url    string
	loaded bool
	value  providerAccountSettings
}

func cloneProviderAccountSettings(in providerAccountSettings) providerAccountSettings {
	out := providerAccountSettings{}
	if in.AvailableTo != nil {
		out.AvailableTo = make(map[string]*providerAvailability, len(in.AvailableTo))
		for key, value := range in.AvailableTo {
			if value != nil {
				copied := *value
				out.AvailableTo[key] = &copied
			}
		}
	}
	if in.ProductDefaults != nil {
		out.ProductDefaults = make(map[string]productDefault, len(in.ProductDefaults))
		for key, value := range in.ProductDefaults {
			out.ProductDefaults[key] = value
		}
	}
	if in.AllowedModels != nil {
		out.AllowedModels = make(map[string][]string, len(in.AllowedModels))
		for key, value := range in.AllowedModels {
			out.AllowedModels[key] = append([]string(nil), value...)
		}
	}
	if in.TokenLimits != nil {
		out.TokenLimits = make(map[string]*UserTokenLimits, len(in.TokenLimits))
		for key, value := range in.TokenLimits {
			if value != nil {
				copied := *value
				out.TokenLimits[key] = &copied
			}
		}
	}
	if in.ModelTokenLimits != nil {
		out.ModelTokenLimits = make(map[string]map[string]*UserTokenLimits, len(in.ModelTokenLimits))
		for provider, models := range in.ModelTokenLimits {
			out.ModelTokenLimits[provider] = make(map[string]*UserTokenLimits, len(models))
			for model, value := range models {
				if value != nil {
					copied := *value
					out.ModelTokenLimits[provider][model] = &copied
				}
			}
		}
	}
	if in.AccentColors != nil {
		out.AccentColors = make(map[string]string, len(in.AccentColors))
		for key, value := range in.AccentColors {
			out.AccentColors[key] = value
		}
	}
	if in.Paused != nil {
		out.Paused = make(map[string]bool, len(in.Paused))
		for key, value := range in.Paused {
			out.Paused[key] = value
		}
	}
	if in.MaxEffort != nil {
		out.MaxEffort = make(map[string]string, len(in.MaxEffort))
		for key, value := range in.MaxEffort {
			out.MaxEffort[key] = value
		}
	}
	if in.DisplayNames != nil {
		out.DisplayNames = make(map[string]string, len(in.DisplayNames))
		for key, value := range in.DisplayNames {
			out.DisplayNames[key] = value
		}
	}
	return out
}

func loadProviderAccountSettings(ctx context.Context) (providerAccountSettings, error) {
	url := getWorkspaceAPIURL()
	providerAccountSettingsCache.Lock()
	cached, hasCache := providerAccountSettingsCache.value, providerAccountSettingsCache.loaded && providerAccountSettingsCache.url == url
	providerAccountSettingsCache.Unlock()
	if hasCache {
		return cloneProviderAccountSettings(cached), nil
	}
	settings := providerAccountSettings{}
	raw, exists, err := readFileFromWorkspace(ctx, providerAccountSettingsPath)
	if err != nil {
		return settings, err
	}
	if exists && strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &settings); err != nil {
			return providerAccountSettings{}, fmt.Errorf("invalid provider account settings")
		}
	}
	providerAccountSettingsCache.Lock()
	providerAccountSettingsCache.url, providerAccountSettingsCache.loaded, providerAccountSettingsCache.value = url, true, cloneProviderAccountSettings(settings)
	providerAccountSettingsCache.Unlock()
	return settings, nil
}

// preloadProviderAccountSettings fills the caches at server start so no
// turn reads them; a failure here only means the first use reads them.
func preloadProviderAccountSettings() {
	if _, err := loadProviderAccountSettings(context.Background()); err != nil {
		log.Printf("[PROVIDER_ACCOUNT] event=load_failed target=settings reason=startup_read error=%v", err)
	}
	if _, err := loadProviderConnections(context.Background()); err != nil {
		log.Printf("[PROVIDER_ACCOUNT] event=load_failed target=registry reason=startup_read error=%v", err)
	}
}

func saveProviderAccountSettings(ctx context.Context, settings providerAccountSettings) error {
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileToWorkspace(ctx, providerAccountSettingsPath, string(data)); err != nil {
		return err
	}
	providerAccountSettingsCache.Lock()
	providerAccountSettingsCache.url, providerAccountSettingsCache.loaded, providerAccountSettingsCache.value = getWorkspaceAPIURL(), true, cloneProviderAccountSettings(settings)
	providerAccountSettingsCache.Unlock()
	return nil
}

// serverAccountAvailability is the effective "Available to" of a server
// account: a pinned installation entry, else the admin's setting, else the
// installation entry, else everyone.
type serverAccountAvailability struct {
	AvailableTo providerAvailability `json:"available_to"`
	Text        string               `json:"text"`
	Source      string               `json:"source"` // default | installation | admin
	Pinned      bool                 `json:"pinned"`
}

func effectiveServerAccountAvailability(ctx context.Context, provider string) (serverAccountAvailability, error) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	policy, err := installationProviderPolicy()
	if err != nil {
		return serverAccountAvailability{}, err
	}
	result := serverAccountAvailability{AvailableTo: providerAvailability{All: true}, Source: "default"}
	entry, hasEntry := policy[provider]
	if hasEntry {
		result.AvailableTo, result.Source, result.Pinned = *entry.AvailableTo, "installation", entry.Pinned
	}
	if !result.Pinned {
		// A cached value is always used; only a never-loaded settings file can
		// fail to read. Then the installation policy (or everyone, without
		// one) applies, so a deployment with no settings never fails a turn.
		settings, settingsErr := loadProviderAccountSettings(ctx)
		if settingsErr != nil {
			log.Printf("[PROVIDER_ACCOUNT] event=settings_fallback provider=%s reason=settings_unreadable error=%v", provider, settingsErr)
		}
		if override := settings.AvailableTo[provider]; override != nil {
			result.AvailableTo, result.Source = *override, "admin"
		}
	}
	result.Text = result.AvailableTo.Describe()
	return result, nil
}

// effectiveProductDefaults is the installation defaults with the admin's
// settings on top, except where the installation pins a product.
func effectiveProductDefaults(ctx context.Context) (map[string]productDefault, error) {
	installed, err := installationProductDefaults()
	if err != nil {
		return nil, err
	}
	result := make(map[string]productDefault, len(installed))
	for product, value := range installed {
		result[product] = value
	}
	settings, err := loadProviderAccountSettings(ctx)
	if err != nil {
		return result, err
	}
	for product, value := range settings.ProductDefaults {
		if current, ok := result[product]; ok && current.Pinned {
			continue
		}
		value.Pinned = false
		result[product] = value
	}
	// A product's default model must be one the server account allows.
	constrainServerDefaultModels(result, settings)
	return result, nil
}

// validateProductDefault checks a default against the enabled providers and
// the selected server account. Each person's access is checked at run time.
func validateProductDefault(product string, value productDefault) error {
	if value.Provider == "" || value.Model == "" {
		return fmt.Errorf("the %s default needs a provider and a model", productDisplayName(product))
	}
	enabled := false
	for _, candidate := range getSupportedProviders() {
		if candidate == value.Provider {
			enabled = true
		}
	}
	if !enabled {
		return fmt.Errorf("the %s default names %s, which this server does not enable", productDisplayName(product), value.Provider)
	}
	if value.Account != "" && value.Account != "global:"+value.Provider {
		return fmt.Errorf("the %s default account must be the %s server account (global:%s)", productDisplayName(product), value.Provider, value.Provider)
	}

	return nil
}

// validateProviderAccountInstallation runs at server start: a broken policy
// or invalid product default stops the server before it accepts work.
func validateProviderAccountInstallation() error {
	_, err := installationProviderPolicy()
	if err != nil {
		return err
	}
	defaults, err := installationProductDefaults()
	if err != nil {
		return err
	}
	for product, value := range defaults {
		if err := validateProductDefault(product, value); err != nil {
			return fmt.Errorf("AGENTWORKS_PRODUCT_DEFAULTS: %w", err)
		}
	}
	return nil
}

// ---- run scope and admission -----------------------------------------------

// providerAccountScope is who runs a turn and where. The principal is the
// person who started the turn; scheduled and triggered runs use the workflow
// owner. WorkspacePath is the run's workflow folder, Crew root or Code root
// (any path inside it works). Product names the surface when the path does
// not (a product chat outside a project).
type providerAccountScope struct {
	Principal     string
	WorkspacePath string
	Product       string
	// TokenOwner is whose shared-account token limits the turn counts toward
	// when that is not Principal: the target owner of a Slack channel turn
	// (botRouteTokenOwner). Empty resolves it from ctx, else Principal.
	TokenOwner string
	// AccountAccessFor is whose access to a company (server) account is checked, when not Principal: the maker of a
	// Team agent whose chat a Can type teammate typed into (#8602, owner: "it's my chat that is paired"). Token
	// limits, costs and every personal account still go by Principal and TokenOwner.
	AccountAccessFor string
}

// providerAccountRun is what admission needs to know about a scope.
type providerAccountRun struct {
	Product      string
	WorkflowID   string
	WorkflowPath string
	CrewRoot     string
	Label        string
}

func (api *StreamingAPI) describeProviderAccountRun(ctx context.Context, scope providerAccountScope) providerAccountRun {
	run := providerAccountRun{Product: strings.ToLower(strings.TrimSpace(scope.Product)), Label: "this run"}
	path := strings.Trim(filepath.ToSlash(strings.TrimSpace(scope.WorkspacePath)), "/")

	if path != "" {
		if ref, ok := resolveCrewPath(ctx, scope.Principal, path); ok {
			run.Product = productCrews
			run.CrewRoot = ref.Root
			run.Label = "Crew " + filepath.Base(ref.Root)
			return run
		}

		if root := livefeed.WorkflowRoot(path); strings.HasPrefix(root, "Workflow/") {
			run.Product = productWorkflows
			run.WorkflowPath = root
			run.Label = "workflow " + strings.TrimPrefix(root, "Workflow/")
			if manifest, exists, err := ReadWorkflowManifest(ctx, root); err == nil && exists && manifest != nil {
				run.WorkflowID = strings.TrimSpace(manifest.ID)
				if label := strings.TrimSpace(manifest.Label); label != "" {
					run.Label = "workflow " + label
				}
			}
			return run
		}
	}
	if run.Product == "" {
		run.Product = productWorkflows
	}
	return run
}

// providerAccountMismatch is the refusal for a chat whose account belongs to another coding agent than the turn runs on.
// Users saw only "provider connection does not match selected provider" (server B 2026-10-09, Pi key accounts) and the
// server logged nothing, so the pairing could not be seen. It logs both providers and says what to do.
func providerAccountMismatch(principal, id, turnProvider, accountProvider string, run providerAccountRun) error {
	log.Printf("[PROVIDER_ACCOUNT] event=refused provider=%s account=%s account_provider=%s person=%s run=%s reason=provider_mismatch", turnProvider, id, accountProvider, principal, run.Label)
	return fmt.Errorf("this chat is set to a %s account but is running on %s. Pick the account again in the model menu in the message box; your next message uses it", providerAccountProductName(accountProvider), providerAccountProductName(turnProvider))
}

// providerAccountUnavailable is the one error a denied account produces.
func providerAccountUnavailable(run providerAccountRun) error {
	return fmt.Errorf("the account this chat was set to run on no longer exists (it was removed or replaced) for %s. Pick an account again in the model menu in the message box; your next message uses it", run.Label)
}

// providerAccountNotShared is the denial for an account that exists but is private to its owner
// (or not shared with this person or place). It says what to do; there is no fallback to another
// account.
// Users saw "the account workflow X is set to run on is private to its owner" and could not tell whose account it was
// or what to do (server B 2026-10-07): it now names the owner and the provider.
func providerAccountNotShared(run providerAccountRun, record storedProviderConnection) error {
	owner := "its owner"
	if rec := directoryUserFor(record.OwnerUserID, "", ""); rec != nil {
		if name := firstNonEmptyTrimmed(rec.Username, rec.Email); name != "" {
			owner = name
		}
	}
	label := run.Label
	if label != "" {
		label = strings.ToUpper(label[:1]) + label[1:]
	}
	return fmt.Errorf("%s runs on %s's personal %s account, which only they can use. Ask %s to share it with %s (Providers → the account → Who can use it), or pick another account for it in the model menu in the message box", label, owner, providerAccountProductName(record.Provider), owner, run.Label)
}

func providerAccountProductName(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "claude-code":
		return "Claude Code"
	case "codex-cli":
		return "Codex"
	case "cursor-cli":
		return "Cursor"
	case "muse-cli":
		return "Muse"
	case "pi-cli":
		return "Pi"
	case "agy-cli":
		return "Antigravity"
	}
	return provider
}

// serverAccountNotChosenError: the company account of a provider is limited to chosen people (or admins) and the turn's
// person is not one of them. A Team agent's turn can only use the company account, so its sender gets a different next
// step than "use your own account" (#8602).
type serverAccountNotChosenError struct{ product, msg string }

func (e *serverAccountNotChosenError) Error() string { return e.msg }

// admitProviderAccount decides whether scope may use account id of provider.
// It returns the stored user account (nil for the server account).
func (api *StreamingAPI) admitProviderAccount(ctx context.Context, scope providerAccountScope, provider, id string) (*storedProviderConnection, error) {
	// A model that names no account keeps today's provider rules; an account
	// named explicitly must belong to an enabled provider.
	if !strings.HasPrefix(id, llmguard.ServerDefaultConnectionPrefix) && !providerEnabled(provider) {
		logOnChange("provider_account|refused|disabled|"+provider+"|"+scope.Principal,
			"[PROVIDER_ACCOUNT] event=refused provider=%s person=%s reason=provider_disabled", provider, scope.Principal)
		return nil, fmt.Errorf("provider is not enabled")
	}
	run := api.describeProviderAccountRun(ctx, scope)
	if id == "" || strings.HasPrefix(id, "global:") || strings.HasPrefix(id, llmguard.ServerDefaultConnectionPrefix) {
		if id != "" && id != "global:"+provider && id != llmguard.ServerDefaultConnectionPrefix+provider {
			return nil, providerAccountMismatch(scope.Principal, id, provider, strings.TrimPrefix(strings.TrimPrefix(id, "global:"), llmguard.ServerDefaultConnectionPrefix), run)
		}
		availability, err := effectiveServerAccountAvailability(ctx, provider)
		if err != nil {
			log.Printf("[PROVIDER_ACCOUNT] event=denied provider=%s account=global:%s person=%s reason=policy_unreadable error=%v", provider, provider, scope.Principal, err)
			return nil, fmt.Errorf("the %s server account policy cannot be read", provider)
		}
		accessFor := firstNonEmptyTrimmed(scope.AccountAccessFor, scope.Principal)
		if accessFor != scope.Principal {
			logOnChange("provider_account|access_for|"+provider+"|"+scope.Principal+"|"+accessFor,
				"[PROVIDER_ACCOUNT] event=access_checked_as_maker provider=%s account=global:%s person=%s maker=%s allowed=%t",
				provider, provider, scope.Principal, accessFor, availability.AvailableTo.admits(accessFor))
		}
		if !availability.AvailableTo.admits(accessFor) {
			name, audience, reason := providerAccountProductName(provider), "chosen people", "not_chosen"
			if len(availability.AvailableTo.Users) == 0 {
				audience, reason = "admins", "admins_only"
			}
			logOnChange("provider_account|denied|"+provider+"|"+scope.Principal,
				"[PROVIDER_ACCOUNT] event=denied provider=%s account=global:%s person=%s product=%s reason=%s",
				provider, provider, scope.Principal, run.Product, reason)
			return nil, &serverAccountNotChosenError{product: name, msg: fmt.Sprintf("The company %s sign-in is only for %s, and you are not one of them. Sign in with your own %s account (Settings → AI accounts → Add your account), or pick another AI program for this chat in Models", name, audience, name)}
		}
		if settings, err := loadProviderAccountSettings(ctx); err == nil && settings.Paused[provider] {
			name := providerAccountProductName(provider)
			logOnChange("provider_account|refused|paused|global:"+provider+"|"+scope.Principal,
				"[PROVIDER_ACCOUNT] event=refused provider=%s account=global:%s person=%s product=%s reason=paused",
				provider, provider, scope.Principal, run.Product)
			return nil, fmt.Errorf("The company %s account is paused. Resume it in Settings → AI accounts, or pick another account for this chat", name)
		}
		// Per-user token limits count and cap server accounts only: this
		// account's own limit, then the overall cap (PLAT-683, PLAT-693).
		// A Slack channel turn is limited by its target's owner (PLAT-698).
		if owner := tokenLimitOwnerForScope(ctx, scope); owner != scope.Principal {
			if err := api.botRouteTokenLimitRefusal(ctx, owner, provider, run); err != nil {
				log.Printf("[PROVIDER_ACCOUNT] event=refused provider=%s account=global:%s person=%s owner=%s product=%s reason=owner_token_limit", provider, provider, scope.Principal, owner, run.Product)
				return nil, err
			}
		} else if err := api.sharedAccountTokenLimitRefusal(ctx, scope.Principal, provider); err != nil {
			log.Printf("[PROVIDER_ACCOUNT] event=refused provider=%s account=global:%s person=%s product=%s reason=token_limit", provider, provider, scope.Principal, run.Product)
			return nil, err
		}
		return nil, nil
	}
	principal := strings.TrimSpace(scope.Principal)
	if principal == "" {
		return nil, fmt.Errorf("provider connection requires an execution principal")
	}
	providerConnectionsMu.Lock()
	records, err := loadProviderConnections(ctx)
	providerConnectionsMu.Unlock()
	if err != nil {
		return nil, err
	}
	for i := range records {
		record := records[i]
		if record.ID != id {
			continue
		}
		if record.Provider != provider {
			return nil, providerAccountMismatch(principal, record.ID, provider, record.Provider, run)
		}
		if personalProviderConnectionsLocked(provider) {
			logOnChange("provider_account|refused|locked|"+provider+"|"+principal,
				"[PROVIDER_ACCOUNT] event=refused provider=%s account=%s person=%s run=%s reason=personal_locked",
				provider, record.ID, principal, run.Label)
			return nil, fmt.Errorf("personal provider connections are locked by administrator")
		}
		if record.Paused {
			logOnChange("provider_account|refused|paused|"+record.ID+"|"+principal,
				"[PROVIDER_ACCOUNT] event=refused provider=%s account=%s owner=%s person=%s run=%s reason=paused",
				provider, record.ID, record.OwnerUserID, principal, run.Label)
			return nil, fmt.Errorf("%s is paused. Resume it in Settings → AI accounts, or pick another account for this chat", record.DisplayName)
		}
		if how := api.userAccountAdmission(ctx, record, principal, run); how != "" {
			if how != "owner" {
				logOnChange("provider_account|admitted|"+record.ID+"|"+principal+"|"+how,
					"[PROVIDER_ACCOUNT] event=admitted provider=%s account=%s owner=%s person=%s via=%s run=%s",
					provider, record.ID, record.OwnerUserID, principal, how, run.Label)
			}
			return &record, nil
		}
		logOnChange("provider_account|denied|"+record.ID+"|"+principal,
			"[PROVIDER_ACCOUNT] event=denied provider=%s account=%s owner=%s person=%s run=%s reason=not_shared",
			provider, record.ID, record.OwnerUserID, principal, run.Label)
		return nil, providerAccountNotShared(run, record)
	}
	// The chat or project still names an account that was removed (a re-added key gets a new ID). Logged, since the
	// refusal was otherwise silent on the server (server B 2026-10-08).
	logOnChange("provider_account|refused|not_found|"+id+"|"+principal,
		"[PROVIDER_ACCOUNT] event=refused provider=%s account=%s person=%s run=%s reason=not_found",
		provider, id, principal, run.Label)
	return nil, providerAccountUnavailable(run)
}

// providerAccountRemoved reports whether id names a stored account that no longer exists. Server and
// company accounts are never "removed"; a read error is not treated as removal.
func providerAccountRemoved(ctx context.Context, id string) bool {
	if id == "" || strings.HasPrefix(id, "global:") || strings.HasPrefix(id, llmguard.ServerDefaultConnectionPrefix) {
		return false
	}
	providerConnectionsMu.Lock()
	records, err := loadProviderConnections(ctx)
	providerConnectionsMu.Unlock()
	if err != nil {
		return false
	}
	for _, record := range records {
		if record.ID == id {
			return false
		}
	}
	return true
}

// userAccountAdmission returns how a user account is admitted for principal
// in run ("owner", "user", "workflow", "crew"), or "" when it is not.
func (api *StreamingAPI) userAccountAdmission(ctx context.Context, record storedProviderConnection, principal string, run providerAccountRun) string {
	if record.OwnerUserID == principal {
		return "owner"
	}
	// A member owner's account reaches at most 10 named people (PLAT-715).
	sharing := effectiveProviderSharing(record)
	if sharing == nil || sharing.Mode != providerSharingShared {
		return ""
	}
	if principalMatchesAny(principal, sharing.Users) {
		return "user"
	}
	claims := principalClaims(principal)
	if run.WorkflowID != "" && containsFold(sharing.Workflows, run.WorkflowID) {
		manifest, exists, err := ReadWorkflowManifest(ctx, run.WorkflowPath)
		if err == nil && exists && userAllowedWorkflowID(claims, run.WorkflowID) && workflowAccessForManifest(claims, manifest) != WorkflowAccessNone {
			return "workflow"
		}
	}
	if run.CrewRoot != "" {
		for _, shared := range sharing.Crews {
			ref, ok := resolveCrewPath(ctx, record.OwnerUserID, shared)
			if !ok || ref.Root != run.CrewRoot {
				continue
			}
			runRef, _ := resolveCrewPath(ctx, principal, run.CrewRoot)
			if crewAccessFor(claims, runRef) != crewAccessNone {
				return "crew"
			}
		}
	}
	return ""
}

func containsFold(values []string, value string) bool {
	for _, candidate := range values {
		if strings.EqualFold(strings.TrimSpace(candidate), strings.TrimSpace(value)) {
			return true
		}
	}
	return false
}

// ---- sharing -----------------------------------------------------------------

const (
	providerSharingPrivate = "private"
	providerSharingShared  = "shared"
)

// ProviderConnectionSharing says who besides the owner may use a user
// account. Workflows are workflow IDs, Crews are Crew roots, users are
// user IDs.
type ProviderConnectionSharing = apicontract.ProviderAccountSharing

// errProviderSharingAdminOnly refuses a member's workflow or Crew share.
var errProviderSharingAdminOnly = errors.New("Only an admin can share a provider account with workflows or projects; you can share it with up to 10 named colleagues.")

// memberShareUserLimit is how many named people a member's account may be
// shared with; an admin's account takes up to the general 200 entries.
const memberShareUserLimit = 10

// effectiveProviderSharing is the sharing that counts for an account: an
// admin owner's as saved; a member owner's keeps only its first 10 named
// people (workflow and Crew entries, saved before PLAT-715 or while the owner
// was an admin, are ignored). Nil or private stays as is.
func effectiveProviderSharing(record storedProviderConnection) *ProviderConnectionSharing {
	sharing := record.Sharing
	if sharing == nil || sharing.Mode != providerSharingShared || principalIsAdmin(record.OwnerUserID) {
		return sharing
	}
	users := sharing.Users
	if len(users) > memberShareUserLimit {
		users = users[:memberShareUserLimit]
	}
	if len(users) == 0 {
		return &ProviderConnectionSharing{Mode: providerSharingPrivate}
	}
	return &ProviderConnectionSharing{Mode: providerSharingShared, Users: append([]string(nil), users...)}
}

// normalizeProviderSharing validates a sharing request against what the
// owner can see: only workflows, Crews and people visible to the owner may
// be named. A private account keeps no lists.
func (api *StreamingAPI) normalizeProviderSharing(ctx context.Context, ownerID string, request *ProviderConnectionSharing) (*ProviderConnectionSharing, error) {
	if request == nil {
		return nil, nil
	}
	mode := strings.ToLower(strings.TrimSpace(request.Mode))
	if mode == "" || mode == providerSharingPrivate {
		return &ProviderConnectionSharing{Mode: providerSharingPrivate}, nil
	}
	if mode != providerSharingShared {
		return nil, fmt.Errorf("sharing mode must be private or shared")
	}
	// A member may share their own account with up to 10 named colleagues;
	// only an admin may share with workflows or Crews (which reach everyone
	// who can run them) or with more people (PLAT-715).
	if !principalIsAdmin(ownerID) {
		if len(request.Workflows)+len(request.Crews) > 0 {
			return nil, errProviderSharingAdminOnly
		}
		if len(request.Users) > memberShareUserLimit {
			return nil, fmt.Errorf("you can share a provider account with up to %d named colleagues; only an admin can share it more widely", memberShareUserLimit)
		}
	}
	if len(request.Workflows)+len(request.Crews)+len(request.Users) > 200 {
		return nil, fmt.Errorf("too many sharing entries")
	}
	owner := principalClaims(ownerID)
	result := &ProviderConnectionSharing{Mode: providerSharingShared}
	if len(request.Workflows) > 0 {
		discovered, err := DiscoverWorkflowManifests(ctx)
		if err != nil {
			return nil, fmt.Errorf("cannot list workflows")
		}
		for _, raw := range request.Workflows {
			id := strings.TrimSpace(raw)
			found := false
			for _, item := range discovered {
				if item.Manifest == nil || !strings.EqualFold(strings.TrimSpace(item.Manifest.ID), id) {
					continue
				}
				if userAllowedWorkflowID(owner, item.Manifest.ID) && workflowAccessForManifest(owner, item.Manifest) != WorkflowAccessNone {
					result.Workflows = appendUniqueFold(result.Workflows, item.Manifest.ID)
					found = true
				}
				break
			}
			if !found {
				return nil, fmt.Errorf("workflow %q is unavailable to you", id)
			}
		}
	}
	for _, raw := range request.Crews {
		ref, ok := resolveCrewPath(ctx, ownerID, raw)
		if !ok || ref.Rest != "" || crewAccessFor(owner, ref) == crewAccessNone {
			return nil, fmt.Errorf("crew %q is unavailable to you", strings.TrimSpace(raw))
		}
		result.Crews = appendUniqueFold(result.Crews, ref.Root)
	}
	for _, raw := range request.Users {
		raw = strings.TrimSpace(raw)
		rec := directoryUserFor(raw, raw, raw)
		if rec == nil || rec.Disabled {
			return nil, fmt.Errorf("person %q is not a known user", raw)
		}
		if rec.ID == ownerID {
			continue
		}
		result.Users = appendUniqueFold(result.Users, rec.ID)
	}
	if len(result.Workflows)+len(result.Crews)+len(result.Users) == 0 {
		return nil, fmt.Errorf("choose at least one workflow, project or person to share with, or keep the account private")
	}
	sort.Strings(result.Workflows)
	sort.Strings(result.Crews)
	sort.Strings(result.Users)
	return result, nil
}

// queryProviderAccountScope is the account scope of a /api/query turn: the
// signed-in principal, the workflow folder for a workflow run, else the
// selected folder (Crew or Code root), and the product of its profile.
func queryProviderAccountScope(req QueryRequest, principal string, profile *resolvedAgentProfile) providerAccountScope {
	scope := providerAccountScope{Principal: principal, WorkspacePath: req.SelectedFolder, Product: req.AgentProfileID}
	if profile != nil && strings.TrimSpace(profile.Definition.Product) != "" {
		scope.Product = profile.Definition.Product
	}
	return scope
}

// queryTurnConnection is the account a query names: the LLM config's
// primary connection, else the request's.
func queryTurnConnection(req QueryRequest) (provider, connectionID string) {
	provider, connectionID = strings.TrimSpace(req.Provider), strings.TrimSpace(req.ConnectionID)
	if req.LLMConfig != nil {
		if p := strings.TrimSpace(req.LLMConfig.Primary.Provider); p != "" {
			provider = p
		}
		if c := strings.TrimSpace(req.LLMConfig.Primary.ConnectionID); c != "" {
			connectionID = c
		}
	}
	return provider, connectionID
}

// queryTurnConnectionForSession is the account a turn runs on: what the
// request names, else what the session's last full request named (a
// lightweight follow-up to a retained CLI carries no model settings).
func (api *StreamingAPI) queryTurnConnectionForSession(req QueryRequest, sessionID string) (provider, connectionID string) {
	provider, connectionID = queryTurnConnection(req)
	if provider != "" || connectionID != "" || api == nil {
		return provider, connectionID
	}
	api.lastQueryMu.RLock()
	previous, ok := api.lastQueryRequests[sessionID]
	api.lastQueryMu.RUnlock()
	if ok {
		return queryTurnConnection(previous)
	}
	return "", ""
}

// finalQueryTurnConnection returns the current turn's selected account, or its retained request's account.
func (api *StreamingAPI) finalQueryTurnConnection(_ context.Context, req QueryRequest, sessionID string) (provider, connectionID string) {
	return api.queryTurnConnectionForSession(req, sessionID)
}

// serverDefaultConnectionID is the marker a model naming no account resolves
// through (see llmguard.WithServerAccountAdmission).
func serverDefaultConnectionID(provider string) string {
	return llmguard.ServerDefaultConnectionPrefix + provider
}
