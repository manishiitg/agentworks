package server

import (
	"context"
	"errors"
	"strings"
	"time"
)

// Only a proxy already backed by this exact connection has a portable account
// route. Never match private logins by name, email, plan label or local ID.
func sourceAIRoute(ctx context.Context, user string, conn desktopConnection, needs agentRequirements) (string, error) {
	if needs.connection == "" || strings.HasPrefix(needs.connection, "global:") || conn.Kind == desktopConnectionKindSSH {
		return "", nil
	}
	providerConnectionsMu.Lock()
	records, err := loadProviderConnections(ctx)
	providerConnectionsMu.Unlock()
	if err != nil {
		return "", err
	}
	account, found := companyAccountOnMac(records, needs.connection)
	if !found || account.ViaConnection != conn.ID || account.OwnerUserID != user || account.Provider != needs.Provider {
		return "", nil
	}
	if account.OwnOnServer {
		return "personal", nil
	}
	return "company", nil
}

// Match the proxy's own-server-login-first rule. A newly linked personal
// subscription must not silently replace a previously chosen company account.
func matchDestinationAccount(route string, needs agentRequirements, accounts []providerAccountView) (string, string) {
	if route == "" {
		return "", "no_shared_route"
	}
	var match *providerAccountView
	for i := range accounts {
		row := &accounts[i]
		if row.Provider != needs.Provider {
			continue
		}
		personal := row.Relation == "own" && row.AuthMethod == providerAuthServerLogin
		if personal && route == "company" {
			return "", "route_changed"
		}
		company := row.Relation == "server" && row.ID == "global:"+needs.Provider
		if !(personal && route == "personal" || company && route == "company") {
			continue
		}
		if match != nil {
			return "", "ambiguous_account"
		}
		match = row
	}
	if match == nil || match.ID == "" {
		return "", "account_missing"
	}
	if !match.Usable || match.Paused {
		return "", "account_unavailable"
	}
	if match.Configured == nil {
		return "", "not_verified"
	}
	if !*match.Configured || match.Health == "sign_in_needed" {
		return "", "sign_in_needed"
	}
	if needs.Model != "" && !modelAllowed(match.AllowedModels, needs.Model) {
		return "", "model_not_allowed"
	}
	return match.ID, "same_server_route"
}

// Only the destination account reference travels with the request. The normal
// side_open handler checks the caller, project, provider, model and effort.
type destinationModel struct {
	Provider   string `json:"provider"`
	Connection string `json:"connection_id"`
	Model      string `json:"model_id"`
	Effort     string `json:"reasoning_effort"`
}

func (api *StreamingAPI) applyDestinationModel(ctx context.Context, user, project string, choice destinationModel, args map[string]any) error {
	profile, err := api.agentProfiles.Resolve(crewProfileID, 0, user)
	if err != nil {
		return err
	}
	if choice.Connection == "" || choice.Provider == "" {
		return errors.New("incomplete destination model")
	}
	for _, option := range profile.Runtime.ProviderOptions {
		if option.Provider != choice.Provider || option.ID == "" {
			continue
		}
		scope := providerAccountScope{Principal: user, WorkspacePath: crewProjectRootByID(project), Product: crewProfileID}
		account, err := api.admitProviderAccount(ctx, scope, choice.Provider, choice.Connection)
		if err != nil {
			return err
		}
		if account != nil && (account.OwnerUserID != user || account.AuthMethod != providerAuthServerLogin) {
			return errors.New("not your server login")
		}
		if account == nil && choice.Connection != "global:"+choice.Provider {
			return errors.New("not a server account")
		}
		if choice.Model != "" {
			if err := checkAccountModel(withModelLimitPerson(ctx, user), choice.Provider, choice.Connection, choice.Model); err != nil {
				return err
			}
		}
		args["engine"], args["model_id"], args["reasoning_effort"], args["connection_id"] = option.ID, choice.Model, choice.Effort, choice.Connection
		return nil
	}
	return errors.New("provider not offered")
}

func (api *StreamingAPI) resolveDestinationAI(ctx context.Context, user string, conn desktopConnection, report *agentDestinationReport) {
	report.AccountScope = "source_account_portability_only"
	needs := report.Source
	report.AccountReason = "no_source_provider"
	if needs.Provider == "" {
		return
	}
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	place, views := api.remoteAIPlaceAccounts(probe, user, conn, nil)
	report.ProviderState = destinationProviderState(place, needs.Provider)
	if !place.Reachable || report.ProviderState == "not_installed" || report.ProviderState == "unknown" {
		report.AccountReason = report.ProviderState
		return
	}
	route, err := sourceAIRoute(probe, user, conn, needs)
	if err != nil {
		report.AccountReason = "source_unavailable"
		return
	}
	id, reason := matchDestinationAccount(route, needs, views)
	report.AccountReason = reason
	if id != "" {
		report.SameAccountVerified = true
		report.model = &destinationModel{Provider: needs.Provider, Connection: id, Model: needs.Model, Effort: needs.Effort}
	}
}
