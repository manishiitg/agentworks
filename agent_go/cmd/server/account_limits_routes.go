package server

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"
)

// This quota-only projection deliberately does not embed ProviderConnection:
// admin visibility here grants neither account management nor model use.
type accountLimitsView struct {
	AccountID    string                `json:"account_id"`
	Provider     string                `json:"provider"`
	Name         string                `json:"name"`
	Owner        string                `json:"owner"`
	SharedServer bool                  `json:"shared_server"`
	AccentColor  string                `json:"accent_color,omitempty"`
	Paused       bool                  `json:"paused,omitempty"`
	Snapshot     *accountLimitSnapshot `json:"snapshot,omitempty"`
	// SignIn is set while the account's login is being rejected.
	SignIn *accountSignIn `json:"sign_in,omitempty"`
	// Status is the one line people read first: Paused, Sign-in needed, Limit
	// reached, Ready or Not checked yet.
	Status string `json:"status"`
	// Billing is api_key (billed per use) or subscription (plan limits).
	Billing string `json:"billing,omitempty"`
	// Spend is set for API-key accounts: what they cost today and this week.
	Spend *accountSpend `json:"spend,omitempty"`
}

func accountStatus(view accountLimitsView) string {
	if view.Paused {
		return "Paused"
	}
	if view.SignIn != nil && view.SignIn.Needed {
		return "Sign-in needed"
	}
	if view.Snapshot == nil {
		return "Not checked yet"
	}
	for _, window := range view.Snapshot.Windows {
		if window.UsedPercent >= 100 {
			return "Limit reached"
		}
	}
	return "Ready"
}

func (api *StreamingAPI) handleAccountLimits(w http.ResponseWriter, r *http.Request) {
	api.serveAccountLimits(w, r, true)
}

// handleAccountSignInNeeded is the header badge's count. It reuses the same
// visibility but never starts quota probes, so polling it costs nothing.
func (api *StreamingAPI) handleAccountSignInNeeded(w http.ResponseWriter, r *http.Request) {
	api.serveAccountLimits(w, r, false)
}

func (api *StreamingAPI) serveAccountLimits(w http.ResponseWriter, r *http.Request, probe bool) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	userID, ok := requireSignedIn(w, r)
	if !ok {
		return
	}
	admin := currentUserIsAdmin(r)
	ctx := r.Context()
	providerConnectionsMu.Lock()
	records, err := loadProviderConnections(ctx)
	providerConnectionsMu.Unlock()
	if err != nil {
		http.Error(w, "cannot load account limits", http.StatusInternalServerError)
		return
	}
	accountSettings, _ := loadProviderAccountSettings(ctx)
	keys := MergedProviderAPIKeys(ctx)
	run := api.describeProviderAccountRun(ctx, providerAccountScope{Principal: userID})

	// Resolve effective accent colours across the exact same accounts visible to userID in
	// /api/provider-connections (own + admitted shared accounts; never other people's private
	// accounts even for admins) so /api/provider-accounts/limits shows identical dots and never
	// flaps [ACCOUNT_COLOR] between default_assigned and default_cleared (#8727).
	colorInputs := []accountAccentColorInput{}
	for _, provider := range serverAccountProviders() {
		var configuredPtr *bool
		configured, conclusive, _ := providerAuthConfiguredState(provider, keys)
		if conclusive {
			c := configured
			configuredPtr = &c
		} else if _, _, err := detectProviderRuntime(provider); err != nil {
			no := false
			configuredPtr = &no
		}
		colorInputs = append(colorInputs, accountAccentColorInput{
			ID:          "global:" + provider,
			Provider:    provider,
			Relation:    "server",
			AccentColor: accountSettings.AccentColors[provider],
			Configured:  configuredPtr,
		})
	}
	for _, record := range records {
		if record.Removed || !providerEnabled(record.Provider) {
			continue
		}
		own := record.OwnerUserID == userID
		if !own && api.userAccountAdmission(ctx, record, userID, run) == "" {
			continue
		}
		colorInputs = append(colorInputs, accountAccentColorInput{
			ID:            record.ID,
			Provider:      record.Provider,
			Relation:      "user",
			ViaConnection: record.ViaConnection,
			AccentColor:   record.AccentColor,
		})
	}
	resolvedColors := resolveAccountAccentColors(userID, colorInputs)

	views := []accountLimitsView{}
	var spends map[string]*accountSpend
	appendView := func(id, provider, name, owner, probePrincipal, accentColor string, paused, server bool) {
		// Admission above chooses this quota-only probe target. Provider calls remain
		// asynchronous, using only the selected account environment.
		if probe && !paused {
			api.probedChatLimits(probePrincipal, provider, id, userID)
		}
		view := accountLimitsView{AccountID: id, Provider: provider, Name: name, Owner: owner, SharedServer: server, AccentColor: accentColor, Paused: paused}
		if snapshot, found := subscriptionLimits.get(provider, id); found {
			view.Snapshot = &snapshot
		}
		if signIn, needed := accountSignIns.get(provider, id); needed {
			view.SignIn = &signIn
		}
		view.Status = accountStatus(view)
		view.Billing = accountBilling(ctx, provider, id)
		if view.Billing == billingAPIKey && probe {
			if spends == nil {
				spends = api.accountSpends(userID, admin)
			}
			view.Spend = spends[id]
			if view.Spend == nil {
				view.Spend = &accountSpend{OwnShare: !admin}
			}
		}
		views = append(views, view)
	}
	for _, provider := range serverAccountProviders() {
		if !admin && !api.serverAccountAvailableToCaller(ctx, userID, provider) {
			continue
		}
		id := "global:" + provider
		appendView(id, provider, adminManagedProviderAccountName, "Shared server account", userID, resolvedColors[id].Color, accountSettings.Paused[provider], true)
	}
	for _, record := range records {
		if !providerEnabled(record.Provider) {
			continue
		}
		if record.ViaConnection != "" {
			// Synced company/server-login records hold local proxy placeholders, not real
			// provider credentials; their plan limits and sign-in health come from the
			// company server's own /api/provider-accounts/limits endpoint.
			continue
		}
		own := record.OwnerUserID == userID
		if !admin && !own && (personalProviderConnectionsLocked(record.Provider) || api.userAccountAdmission(ctx, record, userID, run) == "") {
			continue
		}
		probePrincipal := userID
		if admin {
			// Quota-only admin access is not general account-use admission. The
			// selected owner's environment is resolved inside the guarded probe;
			// neither credentials nor a runtime handle leave this handler.
			probePrincipal = record.OwnerUserID
		}
		color := resolvedColors[record.ID].Color
		if _, inResolved := resolvedColors[record.ID]; !inResolved {
			color = strings.ToLower(strings.TrimSpace(record.AccentColor))
		}
		appendView(record.ID, record.Provider, record.DisplayName, logUsernameForUserID(record.OwnerUserID), probePrincipal, color, record.Paused, false)
	}
	// Accounts that need someone come first; the rest keep their order.
	sort.SliceStable(views, func(i, j int) bool {
		return views[i].SignIn != nil && views[j].SignIn == nil
	})
	if !probe {
		_ = json.NewEncoder(w).Encode(map[string]any{"sign_in_needed": signInNeededAccounts(views)})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"accounts": views, "sign_in_needed": signInNeededAccounts(views)})
}
