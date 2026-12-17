package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// HTTP surface for provider accounts (docs/design/provider_accounts.md).
// Credentials never leave the server: every response carries metadata only.

const adminManagedProviderAccountName = "Admin-managed account"

// providerAccountView is one account as the caller may see it.
type providerAccountView struct {
	ProviderConnection
	// Kind is installed, admin (a key saved on the Providers page) or user.
	Kind string `json:"kind"`
	// Relation is how the caller reaches the account: server, own,
	// shared_with_you, shared_with_workflow, shared_with_crew, or
	// admin_view (an admin looking at someone else's account).
	Relation  string `json:"relation"`
	OwnerName string `json:"owner_name,omitempty"`
	// Source says where a server account's login or key comes from; never
	// the value.
	Source               string                     `json:"source,omitempty"`
	Availability         *serverAccountAvailability `json:"availability,omitempty"`
	AvailabilityEditable bool                       `json:"availability_editable,omitempty"`
	// TokenLimits is a server account's default per-person token limit.
	TokenLimits *UserTokenLimits `json:"token_limits,omitempty"`
	// DefaultAllowedModels is a server account's own model list (empty =
	// every model). allowed_models on a server account is the caller's
	// effective list: their per-person override when an admin set one
	// (PLAT-714), so every picker offers only what their turns may run.
	DefaultAllowedModels *[]string `json:"default_allowed_models,omitempty"`
	// Usable reports whether the caller may select the account for the
	// requested workflow, Crew, Code or product.
	Usable bool `json:"usable"`
	// Configured reports whether the account is set up: signed in, or has
	// a key. Absent when a check could not tell; that never blocks use.
	Configured *bool `json:"configured,omitempty"`
	// Identity is who the account is signed in as (an email or plan name
	// the CLI reports), so people can see whose login a shared account uses.
	Identity           string     `json:"identity,omitempty"`
	CanManage          bool       `json:"can_manage"`
	Health             string     `json:"health,omitempty"`
	LastWorkedAt       *time.Time `json:"last_worked_at,omitempty"`
	AccentColorDefault bool       `json:"accent_color_default,omitempty"`
	// DuplicateOf names an earlier configured account for the same provider that is signed in
	// with the exact same email identity, so the UI can warn about accidental duplicates.
	DuplicateOf string `json:"duplicate_of,omitempty"`
	// ClaudeAILinkEligible reports whether a Claude account may use the claude.ai
	// link / Remote Control session APIs (personal claude.ai subscription on this Mac only).
	ClaudeAILinkEligible bool `json:"claude_ai_link_eligible,omitempty"`
	// ClaudeAILinkReason is the machine reason when a Claude account is ineligible
	// (api_key, proxy, shared_org, server_login, not_owner, not_signed_in, server_host).
	ClaudeAILinkReason string `json:"claude_ai_link_reason,omitempty"`
}

// serverAccountEnvNames lists the installation variables that carry a
// provider's server credential, in precedence order.
var serverAccountEnvNames = map[string][]string{
	"claude-code": {"CLAUDE_CODE_OAUTH_TOKEN"},
	"codex-cli":   {"CODEX_API_KEY"},
	"cursor-cli":  {"CURSOR_API_KEY"},
	"muse-cli":    {"META_API_KEY"},
	"pi-cli":      {"PI_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY"},
	"agy-cli":     {"GEMINI_API_KEY"},
}

// serverAccountSource says whether a server account is admin-configured
// (a key saved on the Providers page) or installed, and where its login or
// key comes from.
func serverAccountSource(provider string, stored *StoredProviderKeys) (kind, source string) {
	if stored != nil {
		value := ""
		switch provider {
		case "claude-code":
			value = stored.ClaudeCode
		case "codex-cli":
			value = stored.CodexCLI
		case "cursor-cli":
			value = stored.CursorCLI
		case "pi-cli":
			value = stored.PiCLI
			if value == "" && len(stored.PiProviderKeys) > 0 {
				value = "set"
			}
		}
		if strings.TrimSpace(value) != "" {
			return "admin", "Admin-configured: key saved on the Providers page"
		}
	}
	for _, name := range serverAccountEnvNames[provider] {
		if strings.TrimSpace(os.Getenv(name)) != "" {
			return "installed", "Installation (.env: " + name + ")"
		}
	}
	return "installed", "Installation (CLI login on the server)"
}

func requireSignedIn(w http.ResponseWriter, r *http.Request) (string, bool) {
	userID := GetUserIDFromContext(r.Context())
	if userID == "" {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return "", false
	}
	return userID, true
}

func providerEnabled(provider string) bool {
	for _, candidate := range getSupportedProviders() {
		if candidate == provider {
			return true
		}
	}
	return false
}

// serverAccountProviders lists the enabled providers that can be run on a
// named account at all.
func serverAccountProviders() []string {
	// Every offered CLI can use its installation's account. Support for
	// personal credentials is a separate contract and must not hide it.
	return getSupportedProviders()
}

// GET  /api/provider-connections[?workspace_path=&product=] lists the
// accounts the caller may see, marking which they may use there.
// POST /api/provider-connections adds a user account.
func (api *StreamingAPI) handleProviderConnections(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	userID, ok := requireSignedIn(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		// Matching company accounts with remote servers asks each server; run it in the background on normal
		// loads so the accounts list returns immediately from local state, and only wait inline on refresh=true.
		listCtx := r.Context()
		if r.URL.Query().Get("refresh") == "true" {
			listCtx = withProviderAccountConfiguredWait(listCtx)
			forgetCompanySync(userID)
			log.Printf("[DESKTOP_ACCOUNT] event=sync_forced owner=%s reason=refresh_requested", userID)
			synced := make(chan struct{})
			go func() { api.syncCompanyAccounts(context.Background(), userID); close(synced) }()
			select {
			case <-synced:
			case <-time.After(3 * time.Second):
			}
		} else {
			go api.syncCompanyAccounts(context.Background(), userID)
		}
		connections, err := api.listProviderAccountViews(listCtx, userID, currentUserIsAdmin(r), providerAccountScope{Principal: userID, WorkspacePath: r.URL.Query().Get("workspace_path"), Product: r.URL.Query().Get("product")})
		if err != nil {
			http.Error(w, "cannot load provider connections", http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"connections": connections})
	case http.MethodPost:
		api.createProviderConnection(w, r, userID)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (api *StreamingAPI) listProviderAccountViews(ctx context.Context, userID string, admin bool, scope providerAccountScope) ([]providerAccountView, error) {
	providerConnectionsMu.Lock()
	records, err := loadProviderConnections(ctx)
	providerConnectionsMu.Unlock()
	if err != nil {
		return nil, err
	}
	run := api.describeProviderAccountRun(ctx, scope)
	stored, _ := LoadProviderKeys(ctx)
	accountSettings, _ := loadProviderAccountSettings(ctx)
	views := []providerAccountView{}
	for _, provider := range serverAccountProviders() {
		availability, err := effectiveServerAccountAvailability(ctx, provider)
		if err != nil {
			return nil, err
		}
		kind, source := serverAccountSource(provider, stored)
		_, credentialErr := connectionCredentialKeys(storedProviderConnection{ProviderConnection: ProviderConnection{Provider: provider, UnderlyingProvider: "placeholder"}, Credential: "placeholder"})
		allowed := credentialErr == nil && !personalProviderConnectionsLocked(provider)
		paused := accountSettings.Paused[provider]
		usable := availability.AvailableTo.admits(userID) && !paused
		defaultModels := serverAccountModels(accountSettings, provider)
		view := providerAccountView{
			ProviderConnection: ProviderConnection{
				PersonalAccountsAllowed: &allowed,
				ID:                      "global:" + provider,
				Provider:                provider,
				DisplayName:             firstNonEmptyTrimmed(accountSettings.DisplayNames[provider], adminManagedProviderAccountName),
				Scope:                   "global",
				AuthMethod:              "server",
				AllowedModels:           effectiveAllowedModels(accountSettings.AllowedModels[provider], personAccountAllowedModels(userID, provider)),
				AccentColor:             accountSettings.AccentColors[provider],
				Paused:                  paused,
				MaxEffort:               accountSettings.MaxEffort[provider],
			},
			DefaultAllowedModels: &defaultModels,
			Kind:                 kind, Relation: "server", Source: source, Availability: &availability,
			TokenLimits:          accountSettings.TokenLimits[provider].normalized(),
			AvailabilityEditable: admin && !availability.Pinned,
			Usable:               usable,
			CanManage:            admin,
		}
		views = append(views, view)
	}
	for _, record := range records {
		if !providerEnabled(record.Provider) {
			continue
		}
		view := providerAccountView{ProviderConnection: record.ProviderConnection, Kind: "user"}
		view.AllowedModels = userAccountAllowedModels(record)
		own := record.OwnerUserID == userID
		switch {
		case own:
			view.Relation = "own"
		default:
			how := api.userAccountAdmission(ctx, record, userID, run)
			switch how {
			case "user":
				view.Relation = "shared_with_you"
			case "workflow":
				view.Relation = "shared_with_workflow"
			case "crew":
				view.Relation = "shared_with_crew"
			}
			// A private account is private to its owner, admins included.
			if view.Relation == "" {
				continue
			}
			view.OwnerName = logUsernameForUserID(record.OwnerUserID)
		}
		view.Usable = !personalProviderConnectionsLocked(record.Provider) && !record.Paused
		view.CanManage = own
		if !view.CanManage {
			view.Sharing = nil
			view.OwnerUserID = ""
		} else if view.Sharing = effectiveProviderSharing(record); view.Sharing == nil {
			view.Sharing = &ProviderConnectionSharing{Mode: providerSharingPrivate}
		}
		views = append(views, view)
	}
	api.fillProviderAccountConfigured(ctx, views, records)
	fillProviderAccountHealth(views)
	applyProviderViewAccentColorsForScope(userID, firstNonEmptyTrimmed(run.CrewRoot, run.WorkflowPath), views)
	fillProviderAccountDuplicateIdentities(views)
	fillProviderAccountClaudeAILink(views)
	return views, nil
}

// fillProviderAccountDuplicateIdentities marks secondary accounts that share the exact same
// email identity with an earlier configured account for the same provider.
func fillProviderAccountDuplicateIdentities(views []providerAccountView) {
	firstByProviderEmail := map[string]struct{ id, name string }{}
	for i := range views {
		v := &views[i]
		if v.Configured != nil && !*v.Configured {
			continue
		}
		email := strings.ToLower(strings.TrimSpace(v.Identity))
		if email == "" || !strings.Contains(email, "@") {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(v.Provider)) + "\x00" + email
		if first, exists := firstByProviderEmail[key]; exists {
			v.DuplicateOf = first.name
			logOnChange("provider_account|dup_identity|"+v.ID+"|"+first.id,
				"[PROVIDER_ACCOUNT] event=duplicate_identity provider=%s account=%s other=%s", v.Provider, v.ID, first.id)
		} else {
			firstByProviderEmail[key] = struct{ id, name string }{id: v.ID, name: firstNonEmptyTrimmed(v.DisplayName, v.ID)}
		}
	}
}

// fillProviderAccountHealth sets each account's server-decided health state
// (paused, sign_in_needed, limit_reached, not_configured, ready) and its
// last_worked_at timestamp from real turns / company-proxy completions.
func fillProviderAccountHealth(views []providerAccountView) {
	for i := range views {
		v := &views[i]
		localWorked := accountSignIns.lastWorkedAt(v.Provider, v.ID)
		if v.ViaConnection != "" {
			if remote, ok := syncedAccountHealthFor(v.ViaConnection, v.Provider, v.OwnOnServer); ok {
				v.Health = remote.Health
				if remote.LastWorkedAt != nil {
					t := *remote.LastWorkedAt
					v.LastWorkedAt = &t
				}
			}
			if !localWorked.IsZero() && (v.LastWorkedAt == nil || localWorked.After(*v.LastWorkedAt)) {
				t := localWorked
				v.LastWorkedAt = &t
			}
			if v.Paused {
				v.Health = "paused"
			}
			continue
		}
		if !localWorked.IsZero() {
			t := localWorked
			v.LastWorkedAt = &t
		}
		switch {
		case v.Paused:
			v.Health = "paused"
		case func() bool { _, needed := accountSignIns.get(v.Provider, v.ID); return needed }():
			v.Health = "sign_in_needed"
		case func() bool {
			snap, ok := subscriptionLimits.get(v.Provider, v.ID)
			if !ok {
				return false
			}
			for _, w := range snap.Windows {
				if w.UsedPercent >= 100 {
					return true
				}
			}
			return false
		}():
			v.Health = "limit_reached"
		case v.Configured != nil && !*v.Configured:
			v.Health = "not_configured"
		case (v.Configured != nil && *v.Configured) || v.LastWorkedAt != nil:
			v.Health = "ready"
		}
	}
}

type providerConnectionRequest struct {
	Provider           string  `json:"provider"`
	DisplayName        *string `json:"display_name"`
	Credential         *string `json:"credential"`
	UnderlyingProvider string  `json:"underlying_provider"`
	// BaseURL is an OpenAI-compatible account's endpoint (PLAT-717).
	BaseURL    string                     `json:"base_url"`
	AuthMethod string                     `json:"auth_method"`
	Sharing    *ProviderConnectionSharing `json:"sharing"`
	// AvailableTo is the admin setting for a server account; JSON null
	// clears it back to the installation policy.
	AvailableTo json.RawMessage `json:"available_to"`
	// AllowedModels limits the models that may run on the account; [] means
	// every model. Absent leaves the current list alone.
	AllowedModels *[]string `json:"allowed_models"`
	// TokenLimits is a server account's default per-person daily and weekly
	// limit (admin only); zeros clear it. Absent leaves it alone.
	TokenLimits *UserTokenLimits `json:"token_limits"`
	// ModelTokenLimits sets the default per-person limit on single models of
	// a server account, by model ID; a limit of zeros removes that model's.
	// Models not named keep theirs. Absent leaves all alone.
	ModelTokenLimits map[string]*UserTokenLimits `json:"model_token_limits"`
	// AccentColor is an optional #RRGGBB badge color ("" clears it).
	AccentColor *string `json:"accent_color"`
	// Paused stops new turns from using the account without signing out.
	Paused *bool `json:"paused"`
	// MaxEffort caps the maximum reasoning effort on a server account ("" clears it).
	MaxEffort *string `json:"max_effort"`
}

func validProviderAccentColor(raw *string) (string, error) {
	if raw == nil {
		return "", nil
	}
	trimmed := strings.TrimSpace(*raw)
	if trimmed == "" {
		return "", nil
	}
	if len(trimmed) != 7 || trimmed[0] != '#' {
		return "", fmt.Errorf("accent_color must be a #RRGGBB hex color")
	}
	for _, ch := range trimmed[1:] {
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')) {
			return "", fmt.Errorf("accent_color must be a #RRGGBB hex color")
		}
	}
	return strings.ToLower(trimmed), nil
}

func validProviderAccountName(name *string) (string, error) {
	if name == nil {
		return "", fmt.Errorf("account name is required (maximum 120 characters)")
	}
	trimmed := strings.TrimSpace(*name)
	if trimmed == "" || len(trimmed) > 120 {
		return "", fmt.Errorf("account name is required (maximum 120 characters)")
	}
	return trimmed, nil
}

func (api *StreamingAPI) createProviderConnection(w http.ResponseWriter, r *http.Request, userID string) {
	var request providerConnectionRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&request); err != nil {
		http.Error(w, "invalid connection request", http.StatusBadRequest)
		return
	}
	name, err := validProviderAccountName(request.DisplayName)
	if err != nil {
		http.Error(w, "connection name is required (maximum 120 characters)", http.StatusBadRequest)
		return
	}
	if personalProviderConnectionsLocked(request.Provider) {
		http.Error(w, "personal provider connections are locked by administrator", http.StatusForbidden)
		return
	}
	if !providerEnabled(request.Provider) {
		http.Error(w, "provider is not enabled", http.StatusBadRequest)
		return
	}
	sharing, err := api.normalizeProviderSharing(r.Context(), userID, request.Sharing)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var allowedModels []string
	if request.AllowedModels != nil {
		if allowedModels, err = validateAllowedModels(*request.AllowedModels); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	accentColor, err := validProviderAccentColor(request.AccentColor)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	credential := ""
	if request.Credential != nil {
		credential = strings.TrimSpace(*request.Credential)
	}
	record := storedProviderConnection{ProviderConnection: ProviderConnection{ID: uuid.NewString(), Provider: request.Provider, DisplayName: name, OwnerUserID: userID, Scope: "user", AuthMethod: "api_key", UnderlyingProvider: strings.TrimSpace(request.UnderlyingProvider), UpdatedAt: time.Now().UTC(), Sharing: sharing, AllowedModels: allowedModels, AccentColor: accentColor}, Credential: credential}
	if record.Provider == "pi-cli" && record.UnderlyingProvider == byokCustomProvider {
		if record.BaseURL, err = validateByokBaseURL(request.BaseURL); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	if request.AuthMethod == providerAuthServerLogin {
		// Signed in once on this server, used by the owner's server agents and Mac (personal_server_login.go).
		if !serverLoginOffered(request.Provider) {
			http.Error(w, "this server cannot hold a "+providerAccountProductName(request.Provider)+" login; add it with a browser login or a key", http.StatusBadRequest)
			return
		}
		placeholder, err := newServerLoginPlaceholder()
		if err != nil {
			http.Error(w, "cannot create the account", http.StatusInternalServerError)
			return
		}
		record.AuthMethod, record.Credential = providerAuthServerLogin, placeholder
	} else if request.AuthMethod == "cli_login" {
		record.AuthMethod = "cli_login"
		record.Credential = ""
	} else if request.Provider == "claude-code" {
		record.AuthMethod = "oauth_token"
	}
	if _, err := connectionCredentialKeys(record); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	providerConnectionsMu.Lock()
	defer providerConnectionsMu.Unlock()
	records, err := loadProviderConnections(r.Context())
	if err != nil {
		http.Error(w, "cannot load provider connections", http.StatusInternalServerError)
		return
	}
	if record.AuthMethod == providerAuthServerLogin {
		if err := serverLoginAccountCheck(records, record); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
	}
	if err := saveProviderConnections(r.Context(), append(records, record)); err != nil {
		http.Error(w, "cannot save provider connection", http.StatusInternalServerError)
		return
	}
	log.Printf("[PROVIDER_ACCOUNT] %s added %s account %s (%s, %s)", userID, record.Provider, record.ID, record.AuthMethod, sharingSummary(record.Sharing))
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(record.ProviderConnection)
}

func sharingSummary(sharing *ProviderConnectionSharing) string {
	if sharing == nil || sharing.Mode != providerSharingShared {
		return "private"
	}
	return fmt.Sprintf("shared with %d workflows, %d projects, %d people", len(sharing.Workflows), len(sharing.Crews), len(sharing.Users))
}

// PATCH  /api/provider-connections/{id} edits an account: a user account's
// name, credential or sharing (owner or admin), or a server account's
// "Available to" (admin, unless the installation pins it).
// DELETE /api/provider-connections/{id} removes a user account (owner or
// admin) and its login files.
func (api *StreamingAPI) handleProviderConnection(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	userID, ok := requireSignedIn(w, r)
	if !ok {
		return
	}
	id := mux.Vars(r)["connectionID"]
	admin := currentUserIsAdmin(r)
	if strings.HasPrefix(id, "global:") {
		api.updateServerAccount(w, r, strings.TrimPrefix(id, "global:"), admin)
		return
	}
	var request providerConnectionRequest
	if r.Method != http.MethodDelete {
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&request) != nil {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
	}
	providerConnectionsMu.Lock()
	records, err := loadProviderConnections(r.Context())
	providerConnectionsMu.Unlock()
	if err != nil {
		http.Error(w, "cannot load connections", http.StatusInternalServerError)
		return
	}
	index := -1
	for i := range records {
		if records[i].ID == id && records[i].OwnerUserID == userID {
			index = i
		}
	}
	if index < 0 {
		http.Error(w, "connection unavailable", http.StatusNotFound)
		return
	}
	target := records[index]
	var sharing *ProviderConnectionSharing
	var allowedModels []string
	if r.Method != http.MethodDelete {
		if request.AllowedModels != nil {
			if allowedModels, err = validateAllowedModels(*request.AllowedModels); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if personalProviderConnectionsLocked(target.Provider) {
			http.Error(w, "personal connections are locked", http.StatusForbidden)
			return
		}
		// Sharing is checked against what the OWNER can see, also when an
		// admin edits it.
		if request.Sharing != nil {
			if sharing, err = api.normalizeProviderSharing(r.Context(), target.OwnerUserID, request.Sharing); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
	}
	providerConnectionsMu.Lock()
	defer providerConnectionsMu.Unlock()
	// Re-read under the lock so a concurrent edit is not lost.
	records, err = loadProviderConnections(r.Context())
	if err != nil {
		http.Error(w, "cannot load connections", http.StatusInternalServerError)
		return
	}
	for i := range records {
		record := &records[i]
		if record.ID != id || (record.OwnerUserID != userID && !admin) {
			continue
		}
		if r.Method == http.MethodDelete {
			history, err := loadProviderConnectionHistory(r.Context())
			if err != nil {
				http.Error(w, "cannot load account history", http.StatusInternalServerError)
				return
			}
			// A prior attempt may have saved history before the active registry
			// write failed. Replace that entry when the deletion is retried.
			replaced := false
			for j := range history {
				if history[j].ID == record.ID {
					history[j] = providerConnectionHistory{ID: record.ID, Provider: record.Provider, DisplayName: record.DisplayName, OwnerUserID: record.OwnerUserID}
					replaced = true
					break
				}
			}
			if !replaced {
				history = append(history, providerConnectionHistory{ID: record.ID, Provider: record.Provider, DisplayName: record.DisplayName, OwnerUserID: record.OwnerUserID})
			}
			if err := saveProviderConnectionHistory(r.Context(), history); err != nil {
				http.Error(w, "cannot save account history", http.StatusInternalServerError)
				return
			}
			records = append(records[:i], records[i+1:]...)
		} else {
			// A login the server holds for its owner has no API key to replace (sharing with colleagues is allowed).
			if record.AuthMethod == providerAuthServerLogin && request.Credential != nil {
				http.Error(w, "this account is signed in on the server; it cannot be given a key", http.StatusBadRequest)
				return
			}
			if request.DisplayName != nil {
				name, err := validProviderAccountName(request.DisplayName)
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				record.DisplayName = name
			}
			if request.Credential != nil {
				record.Credential = strings.TrimSpace(*request.Credential)
				if _, err := connectionCredentialKeys(*record); err != nil {
					http.Error(w, "invalid credential", http.StatusBadRequest)
					return
				}
			}
			if request.Sharing != nil {
				record.Sharing = sharing
			}
			if request.AllowedModels != nil {
				record.AllowedModels = allowedModels
			}
			if request.AccentColor != nil {
				accent, err := validProviderAccentColor(request.AccentColor)
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				record.AccentColor = accent
				if record.ViaConnection != "" {
					record.AccentColorOverride = true
				}
			}
			if request.Paused != nil {
				record.Paused = *request.Paused
			}
			record.UpdatedAt = time.Now().UTC()
		}
		if saveProviderConnections(r.Context(), records) != nil {
			http.Error(w, "cannot save connections", http.StatusInternalServerError)
			return
		}
		if r.Method == http.MethodDelete {
			// Cancel any in-progress sign-in / setup PTY bound to this account so no orphaned
			// setup session lingers after removal.
			api.providerSetupManager().stopForBinding(id, "account_deleted")
			// Stop the CLIs still running on this account before its HOME
			// (their login files) goes away.
			closed := api.closeSessionsOnProviderAccount(id)
			if closed > 0 {
				log.Printf("[PROVIDER_ACCOUNT] closed %d session(s) on removed account %s", closed, id)
			}
			if home, err := providerConnectionHome(id); err == nil {
				_ = os.RemoveAll(filepath.Dir(home))
			}
			if target.AuthMethod == providerAuthServerLogin {
				modelProxyFor(target.OwnerUserID).signOut(target.Provider)
				log.Printf("[SERVER_LOGIN] %s's own %s login removed with account %s", target.OwnerUserID, target.Provider, id)
			}
			forgetProviderAccountStatus(id)
			accountSignIns.clear(target.Provider, id, "account_deleted")
			log.Printf("[PROVIDER_ACCOUNT] %s removed account %s (owner %s)", userID, id, target.OwnerUserID)
		} else {
			if request.Credential != nil {
				forgetProviderAccountStatus(id)
				accountSignIns.clear(target.Provider, id, "credential_updated")
			}
			if request.AllowedModels != nil {
				log.Printf("[PROVIDER_ACCOUNT] %s set the allowed models of account %s (owner %s): %d", userID, id, target.OwnerUserID, len(allowedModels))
			} else if request.Sharing != nil {
				log.Printf("[PROVIDER_ACCOUNT] %s set sharing of account %s (owner %s): %s", userID, id, target.OwnerUserID, sharingSummary(sharing))
			}
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Error(w, "connection unavailable", http.StatusNotFound)
}

func (api *StreamingAPI) updateServerAccount(w http.ResponseWriter, r *http.Request, provider string, admin bool) {
	if r.Method != http.MethodPatch {
		http.Error(w, "the server account cannot be removed here", http.StatusMethodNotAllowed)
		return
	}
	if !admin {
		writeWorkflowPermissionDenied(w, "admin")
		return
	}
	if !providerEnabled(provider) {
		http.Error(w, "provider is not enabled", http.StatusBadRequest)
		return
	}
	var request providerConnectionRequest
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&request) != nil || (len(request.AvailableTo) == 0 && request.AllowedModels == nil && request.TokenLimits == nil && len(request.ModelTokenLimits) == 0 && request.AccentColor == nil && request.Paused == nil && request.MaxEffort == nil && request.DisplayName == nil) {
		http.Error(w, "available_to, allowed_models, token_limits, model_token_limits, accent_color, paused, max_effort or display_name is required", http.StatusBadRequest)
		return
	}
	if len(request.AvailableTo) == 0 {
		api.updateServerAccountSettings(w, r, provider, request.AllowedModels, request.TokenLimits, request.ModelTokenLimits, request.AccentColor, request.Paused, request.MaxEffort, request.DisplayName)
		return
	}
	current, err := effectiveServerAccountAvailability(r.Context(), provider)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if current.Pinned {
		http.Error(w, "the installation pins who may use this account; change AGENTWORKS_PROVIDER_POLICY instead", http.StatusConflict)
		return
	}
	var next *providerAvailability
	if strings.TrimSpace(string(request.AvailableTo)) != "null" {
		next = &providerAvailability{}
		if err := json.Unmarshal(request.AvailableTo, next); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	providerAccountSettingsMu.Lock()
	defer providerAccountSettingsMu.Unlock()
	settings, err := loadProviderAccountSettings(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if settings.AvailableTo == nil {
		settings.AvailableTo = map[string]*providerAvailability{}
	}
	if next == nil {
		delete(settings.AvailableTo, provider)
	} else {
		settings.AvailableTo[provider] = next
	}
	if request.AllowedModels != nil {
		models, err := validateAllowedModels(*request.AllowedModels)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		setServerAccountAllowedModels(&settings, provider, models)
	}
	if request.TokenLimits != nil {
		setServerAccountTokenLimits(&settings, provider, request.TokenLimits)
	}
	if request.AccentColor != nil {
		accent, err := validProviderAccentColor(request.AccentColor)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		setServerAccountAccentColor(&settings, provider, accent)
	}
	if request.Paused != nil {
		setServerAccountPaused(&settings, provider, *request.Paused)
	}
	if request.MaxEffort != nil {
		maxEffort, err := normalizeMaxEffort(*request.MaxEffort)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		setServerAccountMaxEffort(&settings, provider, maxEffort)
	}
	if request.DisplayName != nil {
		label, err := validServerAccountDisplayName(request.DisplayName)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		setServerAccountDisplayName(&settings, provider, label)
	}
	if err := saveProviderAccountSettings(r.Context(), settings); err != nil {
		http.Error(w, "cannot save provider settings", http.StatusInternalServerError)
		return
	}
	log.Printf("[PROVIDER_ACCOUNT] %s set who may use the %s server account", GetUserIDFromContext(r.Context()), provider)
	w.WriteHeader(http.StatusNoContent)
}

func setServerAccountAllowedModels(settings *providerAccountSettings, provider string, models []string) {
	if len(models) == 0 {
		delete(settings.AllowedModels, provider)
		return
	}
	if settings.AllowedModels == nil {
		settings.AllowedModels = map[string][]string{}
	}
	settings.AllowedModels[provider] = models
}

// setServerAccountTokenLimits sets the provider's server account default
// per-person token limits; no limit removes them.
func setServerAccountTokenLimits(settings *providerAccountSettings, provider string, limits *UserTokenLimits) {
	if limits = limits.normalized(); limits == nil {
		delete(settings.TokenLimits, provider)
		return
	}
	if settings.TokenLimits == nil {
		settings.TokenLimits = map[string]*UserTokenLimits{}
	}
	settings.TokenLimits[provider] = limits
}

// setServerAccountModelTokenLimits sets the default per-person token limit
// on one model of the provider's server account; no limit removes it.
func setServerAccountModelTokenLimits(settings *providerAccountSettings, provider, model string, limits *UserTokenLimits) {
	model = strings.ToLower(strings.TrimSpace(model))
	if model == "" {
		return
	}
	if limits = limits.normalized(); limits == nil {
		delete(settings.ModelTokenLimits[provider], model)
		if len(settings.ModelTokenLimits[provider]) == 0 {
			delete(settings.ModelTokenLimits, provider)
		}
		return
	}
	if settings.ModelTokenLimits == nil {
		settings.ModelTokenLimits = map[string]map[string]*UserTokenLimits{}
	}
	if settings.ModelTokenLimits[provider] == nil {
		settings.ModelTokenLimits[provider] = map[string]*UserTokenLimits{}
	}
	settings.ModelTokenLimits[provider][model] = limits
}

func setServerAccountAccentColor(settings *providerAccountSettings, provider, color string) {
	if color == "" {
		delete(settings.AccentColors, provider)
		return
	}
	if settings.AccentColors == nil {
		settings.AccentColors = map[string]string{}
	}
	settings.AccentColors[provider] = color
}

func setServerAccountPaused(settings *providerAccountSettings, provider string, paused bool) {
	if !paused {
		delete(settings.Paused, provider)
		return
	}
	if settings.Paused == nil {
		settings.Paused = map[string]bool{}
	}
	settings.Paused[provider] = true
}

func setServerAccountMaxEffort(settings *providerAccountSettings, provider, maxEffort string) {
	if maxEffort == "" {
		delete(settings.MaxEffort, provider)
		return
	}
	if settings.MaxEffort == nil {
		settings.MaxEffort = map[string]string{}
	}
	settings.MaxEffort[provider] = maxEffort
}

func validServerAccountDisplayName(raw *string) (string, error) {
	if raw == nil {
		return "", nil
	}
	trimmed := strings.TrimSpace(*raw)
	if trimmed == "" {
		return "", nil
	}
	if len(trimmed) > 120 {
		return "", fmt.Errorf("display_name is too long")
	}
	return trimmed, nil
}

func setServerAccountDisplayName(settings *providerAccountSettings, provider, name string) {
	if name == "" {
		delete(settings.DisplayNames, provider)
		return
	}
	if settings.DisplayNames == nil {
		settings.DisplayNames = map[string]string{}
	}
	settings.DisplayNames[provider] = name
}

// updateServerAccountSettings sets which models the provider's server
// account allows (empty means every model), default per-person token limits,
// accent color, paused state, max reasoning effort, and/or display label (admin only; the caller checked).
func (api *StreamingAPI) updateServerAccountSettings(w http.ResponseWriter, r *http.Request, provider string, requested *[]string, limits *UserTokenLimits, modelLimits map[string]*UserTokenLimits, accentColor *string, paused *bool, maxEffortPtr *string, displayNamePtr *string) {
	var models []string
	if requested != nil {
		var err error
		if models, err = validateAllowedModels(*requested); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	var accent string
	if accentColor != nil {
		var err error
		if accent, err = validProviderAccentColor(accentColor); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	var maxEffort string
	if maxEffortPtr != nil {
		var err error
		if maxEffort, err = normalizeMaxEffort(*maxEffortPtr); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	var displayName string
	if displayNamePtr != nil {
		var err error
		if displayName, err = validServerAccountDisplayName(displayNamePtr); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	providerAccountSettingsMu.Lock()
	defer providerAccountSettingsMu.Unlock()
	settings, err := loadProviderAccountSettings(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if requested != nil {
		setServerAccountAllowedModels(&settings, provider, models)
	}
	if limits != nil {
		setServerAccountTokenLimits(&settings, provider, limits)
	}
	if len(modelLimits) > 0 {
		for model, modelLimit := range modelLimits {
			setServerAccountModelTokenLimits(&settings, provider, model, modelLimit)
		}
	}
	if accentColor != nil {
		setServerAccountAccentColor(&settings, provider, accent)
	}
	if paused != nil {
		setServerAccountPaused(&settings, provider, *paused)
	}
	if maxEffortPtr != nil {
		setServerAccountMaxEffort(&settings, provider, maxEffort)
	}
	if displayNamePtr != nil {
		setServerAccountDisplayName(&settings, provider, displayName)
	}
	if err := saveProviderAccountSettings(r.Context(), settings); err != nil {
		http.Error(w, "cannot save provider settings", http.StatusInternalServerError)
		return
	}
	if displayNamePtr != nil {
		log.Printf("[PROVIDER_ACCOUNT] event=set_display_name actor=%s provider=%s", GetUserIDFromContext(r.Context()), provider)
	}
	if maxEffortPtr != nil {
		log.Printf("[PROVIDER_ACCOUNT] event=set_max_effort actor=%s provider=%s max_effort=%q", GetUserIDFromContext(r.Context()), provider, maxEffort)
	}
	if len(modelLimits) > 0 {
		log.Printf("[PROVIDER_ACCOUNT] %s set per-model token limits on the %s server account: %d model(s)", GetUserIDFromContext(r.Context()), provider, len(modelLimits))
	}
	if requested != nil {
		log.Printf("[PROVIDER_ACCOUNT] %s set the allowed models of the %s server account: %d", GetUserIDFromContext(r.Context()), provider, len(models))
	}
	if limits != nil {
		normalized := limits.normalized()
		if normalized == nil {
			normalized = &UserTokenLimits{}
		}
		log.Printf("[PROVIDER_ACCOUNT] %s set the per-person token limits of the %s server account: daily=%d weekly=%d", GetUserIDFromContext(r.Context()), provider, normalized.Daily, normalized.Weekly)
	}
	w.WriteHeader(http.StatusNoContent)
}

// GET /api/provider-connections/share-targets lists what the caller may
// share an account with: workflows and Crews they can see, and people.
func (api *StreamingAPI) handleProviderShareTargets(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	userID, ok := requireSignedIn(w, r)
	if !ok {
		return
	}
	type target = apicontract.ProviderShareTarget
	claims := principalClaims(userID)
	workflows := []target{}
	if discovered, err := DiscoverWorkflowManifests(r.Context()); err == nil {
		for _, item := range discovered {
			if item.Manifest == nil || strings.TrimSpace(item.Manifest.ID) == "" {
				continue
			}
			if !userAllowedWorkflowID(claims, item.Manifest.ID) || workflowAccessForManifest(claims, item.Manifest) == WorkflowAccessNone {
				continue
			}
			name := strings.TrimSpace(item.Manifest.Label)
			if name == "" {
				name = strings.TrimPrefix(item.WorkspacePath, "Workflow/")
			}
			workflows = append(workflows, target{ID: item.Manifest.ID, Name: name})
		}
	}
	crews := []target{}
	if api.agentProfiles != nil && userAllowedProduct(claims, productCrews) {
		if profile, err := api.agentProfiles.Resolve(crewProfileID, 0, userID); err == nil {
			owners := append([]string{sanitizeUserIDForPath(userID)}, crewProjectOwnerCandidates(userID)...)
			var callerTeamSet *crewCallerTeamProjectSet
			if !IsLocalMode() {
				callerTeamSet = buildCrewCallerTeamProjectSet(userID)
			}
			seen := map[string]bool{}
			for _, owner := range owners {
				for _, row := range listSharedProjectsForOwnerWithTeamSet(r.Context(), claims, profile, owner, callerTeamSet) {
					ref, ok := resolveCrewPath(r.Context(), userID, row.WorkspacePath)
					if !ok || seen[ref.Root] {
						continue
					}
					seen[ref.Root] = true
					name := strings.TrimSpace(row.Title)
					if name == "" {
						name = row.ID
					}
					crews = append(crews, target{ID: ref.Root, Name: name, Owner: logUsernameForUserID(row.OwnerID)})
				}
			}
		}
	}
	// People: the same list every signed-in user already sees in the
	// workflow and Code share dialogs (/api/users/directory: enabled
	// accounts).
	people := []target{}
	if dir, err := loadUserDirectory(); err == nil && dir != nil {
		for i := range dir.Users {
			rec := dir.Users[i]
			if rec.Disabled {
				continue
			}
			// The caller is listed too, marked self: sharing your own account
			// hides it (you always have it), but an admin narrowing the shared
			// server account may pick themselves.
			people = append(people, target{ID: rec.ID, Name: rec.Username, Email: rec.Email, Self: rec.ID == userID})
		}
	}
	for _, list := range [][]target{workflows, crews, people} {
		sort.Slice(list, func(i, j int) bool { return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name) })
	}
	_ = json.NewEncoder(w).Encode(apicontract.ProviderShareTargets{Workflows: workflows, Crews: crews, Users: people})
}

// GET /api/provider-accounts/product-defaults shows each product's default
// provider, model and account. PUT sets the admin's defaults (products the
// installation pins stay as they are).
func (api *StreamingAPI) handleProductDefaults(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if _, ok := requireSignedIn(w, r); !ok {
		return
	}
	if r.Method == http.MethodPut {
		if !currentUserIsAdmin(r) {
			writeWorkflowPermissionDenied(w, "admin")
			return
		}
		var request struct {
			ProductDefaults map[string]*productDefault `json:"product_defaults"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&request) != nil {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		installed, err := installationProductDefaults()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		providerAccountSettingsMu.Lock()
		defer providerAccountSettingsMu.Unlock()
		settings, err := loadProviderAccountSettings(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if settings.ProductDefaults == nil {
			settings.ProductDefaults = map[string]productDefault{}
		}
		for rawProduct, value := range request.ProductDefaults {
			product, ok := normalizePolicyProduct(rawProduct)
			if !ok {
				http.Error(w, fmt.Sprintf("unknown product %q", rawProduct), http.StatusBadRequest)
				return
			}
			if installed[product].Pinned {
				http.Error(w, fmt.Sprintf("the installation pins the %s default", productDisplayName(product)), http.StatusConflict)
				return
			}
			if value == nil {
				delete(settings.ProductDefaults, product)
				continue
			}
			value.Provider, value.Model, value.Account, value.Pinned = strings.TrimSpace(value.Provider), strings.TrimSpace(value.Model), strings.TrimSpace(value.Account), false
			if err := validateProductDefault(product, *value); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if err := api.productDefaultAllowedByProfile(product, *value); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			settings.ProductDefaults[product] = *value
		}
		if err := saveProviderAccountSettings(r.Context(), settings); err != nil {
			http.Error(w, "cannot save provider settings", http.StatusInternalServerError)
			return
		}
	} else if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	defaults, err := effectiveProductDefaults(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"product_defaults": productDefaultsResponse(defaults)})
}

// productDefaultsResponse is the wire shape: connection_id is always the
// provider's server account.
func productDefaultsResponse(defaults map[string]productDefault) map[string]map[string]any {
	out := make(map[string]map[string]any, len(defaults))
	for product, value := range defaults {
		out[product] = map[string]any{"provider": value.Provider, "model_id": value.Model, "connection_id": "global:" + value.Provider, "pinned": value.Pinned}
	}
	return out
}

// closeSessionsOnProviderAccount stops every retained session whose last
// turn ran on account id and returns how many it stopped.
func (api *StreamingAPI) closeSessionsOnProviderAccount(id string) int {
	type target struct{ session, provider string }
	targets := []target{}
	api.lastQueryMu.RLock()
	for session, request := range api.lastQueryRequests {
		provider, connectionID := queryTurnConnection(request)
		// The server account also runs every turn that names no account.
		serverTurn := strings.HasPrefix(id, "global:") && provider == strings.TrimPrefix(id, "global:") && connectionID == ""
		if connectionID == id || serverTurn {
			targets = append(targets, target{session, provider})
		}
	}
	api.lastQueryMu.RUnlock()
	for _, t := range targets {
		api.interruptWorkflowPolicySession(t.session, t.provider)
	}
	return len(targets)
}
