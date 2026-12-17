package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

const externalCompanySecretsTool = "company_secrets"

// externalCompanySecretsDefinition registers the standalone company_secrets tool in the external MCP catalog
// (and folded into the `vault` tool in project chats via agent-actions.json), matching company_skills parity
// across AgentWorks project chats and external Claude Code MCP.
func externalCompanySecretsDefinition(add func(string, string, bool, bool, map[string]any, ...string)) {
	add(externalCompanySecretsTool, "Organization Vault secrets (Organization › Vault). action=list returns accessible organization secret names, env var names ($SECRET_<NAME>) and access scopes (never values); action=list_targets returns active Company Teams and people for scoping access (Vault admins); action=set saves or rotates a secret value with access=\"organization\" (default, everyone) or access=\"scoped\" with allowed_teams and/or allowed_users (Vault admins; values are encrypted and never repeated); action=set_access changes who can use an existing secret without modifying its value (Vault admins); action=delete removes a secret (Vault admins; repeat name in confirm).", true, false, map[string]any{
		"action": map[string]any{
			"type":        "string",
			"enum":        []string{"list", "list_targets", "set", "set_access", "delete"},
			"description": "Operation to run on Organization Vault secrets.",
		},
		"name": externalString("Secret name (letters, digits, underscores, e.g. STRIPE_API_KEY). Required for set, set_access, delete."),
		"value": map[string]any{
			"type":        "string",
			"description": "Secret value to store for action=set. Encrypted immediately and never repeated or returned.",
		},
		"access": map[string]any{
			"type":        "string",
			"enum":        []string{"organization", "scoped"},
			"description": "Who can use the secret: \"organization\" (everyone on the server) or \"scoped\" (specific Teams and/or people via allowed_teams / allowed_users). Omit on set to keep existing access (new keys default to organization).",
		},
		"allowed_teams": map[string]any{
			"type":        "array",
			"items":       map[string]any{"type": "string"},
			"description": "Company Team IDs or names (from action=list_targets) granted access when access=\"scoped\".",
		},
		"allowed_users": map[string]any{
			"type":        "array",
			"items":       map[string]any{"type": "string"},
			"description": "User IDs, emails, or usernames (from action=list_targets) granted access when access=\"scoped\".",
		},
		"confirm": externalString("For action=delete: repeat the exact secret name to confirm permanent removal."),
		"query":   map[string]any{"type": "string", "description": "Optional filter string for action=list or action=list_targets."},
	}, "action")
}

func (api *StreamingAPI) externalCompanySecretsCall(w http.ResponseWriter, r *http.Request, args map[string]any) {
	claims := GetUserFromContext(r.Context())
	if claims == nil || strings.TrimSpace(claims.UserID) == "" || !activeMCPPerson(claims.UserID) {
		externalError(w, http.StatusForbidden, "forbidden", "An active AgentWorks account is required.")
		return
	}
	action := strings.ToLower(strings.TrimSpace(externalArg(args, "action")))
	if IsLocalMode() {
		api.externalCompanySecretsRemoteCall(w, r, claims.UserID, action, args)
		return
	}
	person := claims.UserID
	switch action {
	case "list":
		view, err := api.companyKeysFor(r.Context(), person)
		if err != nil {
			externalError(w, http.StatusServiceUnavailable, "vault_unavailable", "Organization keys could not be loaded: Vault isn't answering.")
			return
		}
		q := strings.ToLower(strings.TrimSpace(externalArg(args, "query")))
		items := make([]map[string]any, 0, len(view.Items))
		for _, item := range view.Items {
			if q != "" && !strings.Contains(strings.ToLower(item.Name+" "+item.AudienceLabel), q) {
				continue
			}
			row := map[string]any{
				"name":           item.Name,
				"env_var":        "$SECRET_" + item.Name,
				"access":         item.Access,
				"audience_label": item.AudienceLabel,
				"updated_at":     item.UpdatedAt,
				"updated_by":     item.UpdatedBy,
			}
			if len(item.AllowedTeams) > 0 {
				row["allowed_teams"] = item.AllowedTeams
			}
			if len(item.AllowedUsers) > 0 {
				row["allowed_users"] = item.AllowedUsers
			}
			items = append(items, row)
		}
		externalJSON(w, map[string]any{
			"admin": view.Admin,
			"on":    view.On,
			"keys":  items,
			"note":  "Values stay encrypted in Organization Vault and are never returned. Scripts read each key as $SECRET_<NAME>.",
		})
	case "list_targets":
		if !canManageGlobalSecrets(person) {
			log.Printf("[COMPANY_KEYS] event=refused action=list_targets actor=%s reason=not_admin", logUsernameForUserID(person))
			externalError(w, http.StatusForbidden, "forbidden", "Only Vault admins can manage Organization Vault access.")
			return
		}
		teams, users := companyKeyTargetsForAdmin()
		if q := strings.ToLower(strings.TrimSpace(externalArg(args, "query"))); q != "" {
			ft := make([]apicontract.CompanyKeyTarget, 0, len(teams))
			for _, t := range teams {
				if strings.Contains(strings.ToLower(t.Name+" "+t.ID), q) {
					ft = append(ft, t)
				}
			}
			fu := make([]apicontract.CompanyKeyTarget, 0, len(users))
			for _, u := range users {
				if strings.Contains(strings.ToLower(u.Name+" "+u.Email+" "+u.ID), q) {
					fu = append(fu, u)
				}
			}
			teams, users = ft, fu
		}
		externalJSON(w, map[string]any{"teams": teams, "users": users})
	case "set":
		if !canManageGlobalSecrets(person) {
			log.Printf("[COMPANY_KEYS] event=refused action=set name=%s actor=%s reason=not_admin", externalArg(args, "name"), logUsernameForUserID(person))
			externalError(w, http.StatusForbidden, "forbidden", "Only Vault admins can add or update Organization Vault secrets.")
			return
		}
		name := strings.TrimSpace(externalArg(args, "name"))
		value, _ := args["value"].(string)
		if name == "" || !globalSecretNamePattern.MatchString(name) || isVaultSecretName(name) || len(name) > 128 {
			externalError(w, http.StatusBadRequest, "invalid_arguments", "Give a valid plain secret name (letters, digits, underscores; not starting with VLT_).")
			return
		}
		if value == "" {
			externalError(w, http.StatusBadRequest, "invalid_arguments", "Give a non-empty secret value, or use action=set_access to change access without changing the value.")
			return
		}
		rawAccess := externalArg(args, "access")
		rawTeams := parseStringSliceArg(args["allowed_teams"])
		rawUsers := parseStringSliceArg(args["allowed_users"])
		updateAccess := rawAccess != "" || len(rawTeams) > 0 || len(rawUsers) > 0
		if updateAccess {
			if rawAccess == "" {
				rawAccess = companyKeyAccessScoped
			}
			if _, _, _, err := normalizeCompanyKeyAccess(rawAccess, rawTeams, rawUsers); err != nil {
				externalError(w, http.StatusBadRequest, "invalid_arguments", err.Error())
				return
			}
		}
		if err := api.saveManagedGlobalSecretWithPolicy(r.Context(), person, name, value, false, rawAccess, rawTeams, rawUsers, updateAccess); err != nil {
			vaultSecretFail(w, err)
			return
		}
		items := companyKeyItemsFor(person, true, []string{name})
		var saved any
		if len(items) > 0 {
			saved = items[0]
		}
		externalJSON(w, map[string]any{
			"saved":   name,
			"env_var": "$SECRET_" + name,
			"key":     saved,
			"note":    fmt.Sprintf("Saved %s in Organization Vault. Matching teammates receive $SECRET_%s automatically. Never repeat the value.", name, name),
		})
	case "set_access":
		if !canManageGlobalSecrets(person) {
			log.Printf("[COMPANY_KEYS] event=refused action=set_access name=%s actor=%s reason=not_admin", externalArg(args, "name"), logUsernameForUserID(person))
			externalError(w, http.StatusForbidden, "forbidden", "Only Vault admins can change Organization Vault secret access.")
			return
		}
		name := strings.TrimSpace(externalArg(args, "name"))
		if name == "" {
			externalError(w, http.StatusBadRequest, "invalid_arguments", "name is required.")
			return
		}
		rawAccess := externalArg(args, "access")
		rawTeams := parseStringSliceArg(args["allowed_teams"])
		rawUsers := parseStringSliceArg(args["allowed_users"])
		if rawAccess == "" && (len(rawTeams) > 0 || len(rawUsers) > 0) {
			rawAccess = companyKeyAccessScoped
		}
		if _, err := recordCompanyKeyAccess(name, person, rawAccess, rawTeams, rawUsers); err != nil {
			vaultSecretFail(w, err)
			return
		}
		items := companyKeyItemsFor(person, true, []string{name})
		var updated any
		if len(items) > 0 {
			updated = items[0]
		}
		externalJSON(w, map[string]any{
			"updated": name,
			"key":     updated,
			"note":    fmt.Sprintf("Updated access for %s. Matching teammates receive the update right away.", name),
		})
	case "delete":
		if !canManageGlobalSecrets(person) {
			log.Printf("[COMPANY_KEYS] event=refused action=delete name=%s actor=%s reason=not_admin", externalArg(args, "name"), logUsernameForUserID(person))
			externalError(w, http.StatusForbidden, "forbidden", "Only Vault admins can delete Organization Vault secrets.")
			return
		}
		name := strings.TrimSpace(externalArg(args, "name"))
		if name == "" || externalArg(args, "confirm") != name {
			externalError(w, http.StatusBadRequest, "invalid_arguments", "delete requires name and confirm repeating the exact secret name.")
			return
		}
		if err := api.deleteManagedGlobalSecret(r.Context(), person, name); err != nil {
			vaultSecretFail(w, err)
			return
		}
		externalJSON(w, map[string]any{
			"deleted": name,
			"note":    fmt.Sprintf("Removed %s from Organization Vault. Projects stop receiving $SECRET_%s on their next message.", name, name),
		})
	default:
		externalError(w, http.StatusBadRequest, "invalid_arguments", "action must be list, list_targets, set, set_access, or delete.")
	}
}

// externalCompanySecretsRemoteCall forwards company_secrets from a local-mode Mac to the signed-in company server.
func (api *StreamingAPI) externalCompanySecretsRemoteCall(w http.ResponseWriter, r *http.Request, person, action string, args map[string]any) {
	conn, ok := companyKeysRemoteServerFor(person, "")
	if !ok {
		externalError(w, http.StatusServiceUnavailable, "no_company_server", "Sign in to your company server in Settings to manage Organization Vault secrets.")
		return
	}
	switch action {
	case "list", "list_targets":
		status, data, err := companyKeysRemoteDo(r.Context(), person, conn, http.MethodGet, "/api/vault/company-keys", nil)
		if err != nil {
			externalError(w, http.StatusBadGateway, "server_unreachable", "Your company server could not be reached.")
			return
		}
		if status != http.StatusOK {
			externalError(w, status, "vault_operation_failed", remoteCompanyKeyErrorText(data, "Could not load Organization Vault secrets."))
			return
		}
		var view apicontract.CompanyKeys
		if json.Unmarshal(data, &view) != nil {
			externalError(w, http.StatusBadGateway, "invalid_response", "Invalid response from company server.")
			return
		}
		if action == "list_targets" {
			if !view.Admin {
				externalError(w, http.StatusForbidden, "forbidden", "Only Vault admins can manage Organization Vault access.")
				return
			}
			externalJSON(w, map[string]any{"teams": view.AvailableTeams, "users": view.AvailableUsers})
			return
		}
		q := strings.ToLower(strings.TrimSpace(externalArg(args, "query")))
		items := make([]map[string]any, 0, len(view.Items))
		for _, item := range view.Items {
			if q != "" && !strings.Contains(strings.ToLower(item.Name+" "+item.AudienceLabel), q) {
				continue
			}
			row := map[string]any{
				"name":           item.Name,
				"env_var":        "$SECRET_" + item.Name,
				"access":         item.Access,
				"audience_label": item.AudienceLabel,
				"updated_at":     item.UpdatedAt,
				"updated_by":     item.UpdatedBy,
			}
			if len(item.AllowedTeams) > 0 {
				row["allowed_teams"] = item.AllowedTeams
			}
			if len(item.AllowedUsers) > 0 {
				row["allowed_users"] = item.AllowedUsers
			}
			items = append(items, row)
		}
		externalJSON(w, map[string]any{"admin": view.Admin, "on": view.On, "keys": items})
	case "set":
		name := strings.TrimSpace(externalArg(args, "name"))
		value, _ := args["value"].(string)
		if name == "" || value == "" {
			externalError(w, http.StatusBadRequest, "invalid_arguments", "set requires name and non-empty value.")
			return
		}
		// Encrypt on the target company server so ciphertext opens there (#7990).
		encStatus, encData, err := companyKeysRemoteDo(r.Context(), person, conn, http.MethodPost, "/api/secrets/encrypt", apicontract.SecretEncryptRequest{Value: value})
		if err != nil || encStatus != http.StatusOK {
			externalError(w, http.StatusBadGateway, "encrypt_failed", "Could not encrypt secret on the company server.")
			return
		}
		var encResp apicontract.SecretEncryptResponse
		if json.Unmarshal(encData, &encResp) != nil || encResp.Encrypted == "" {
			externalError(w, http.StatusBadGateway, "encrypt_failed", "Could not encrypt secret on the company server.")
			return
		}
		body := apicontract.SaveCompanyKeyRequest{
			EncryptedValue: encResp.Encrypted,
			Access:         externalArg(args, "access"),
			AllowedTeams:   parseStringSliceArg(args["allowed_teams"]),
			AllowedUsers:   parseStringSliceArg(args["allowed_users"]),
		}
		status, data, err := companyKeysRemoteDo(r.Context(), person, conn, http.MethodPut, "/api/vault/company-keys/"+url.PathEscape(name), body)
		if err != nil {
			externalError(w, http.StatusBadGateway, "server_unreachable", "Your company server could not be reached.")
			return
		}
		if status < 200 || status >= 300 {
			externalError(w, status, "vault_operation_failed", remoteCompanyKeyErrorText(data, "Could not save Organization Vault secret."))
			return
		}
		invalidateMacCompanyKeysCache()
		externalJSON(w, json.RawMessage(data))
	case "set_access":
		name := strings.TrimSpace(externalArg(args, "name"))
		if name == "" {
			externalError(w, http.StatusBadRequest, "invalid_arguments", "name is required.")
			return
		}
		body := apicontract.UpdateCompanyKeyAccessRequest{
			Access:       externalArg(args, "access"),
			AllowedTeams: parseStringSliceArg(args["allowed_teams"]),
			AllowedUsers: parseStringSliceArg(args["allowed_users"]),
		}
		status, data, err := companyKeysRemoteDo(r.Context(), person, conn, http.MethodPut, "/api/vault/company-keys/"+url.PathEscape(name)+"/access", body)
		if err != nil {
			externalError(w, http.StatusBadGateway, "server_unreachable", "Your company server could not be reached.")
			return
		}
		if status < 200 || status >= 300 {
			externalError(w, status, "vault_operation_failed", remoteCompanyKeyErrorText(data, "Could not update Organization Vault secret access."))
			return
		}
		invalidateMacCompanyKeysCache()
		externalJSON(w, json.RawMessage(data))
	case "delete":
		name := strings.TrimSpace(externalArg(args, "name"))
		if name == "" || externalArg(args, "confirm") != name {
			externalError(w, http.StatusBadRequest, "invalid_arguments", "delete requires name and confirm repeating the exact secret name.")
			return
		}
		status, data, err := companyKeysRemoteDo(r.Context(), person, conn, http.MethodDelete, "/api/vault/company-keys/"+url.PathEscape(name), nil)
		if err != nil {
			externalError(w, http.StatusBadGateway, "server_unreachable", "Your company server could not be reached.")
			return
		}
		if status < 200 || status >= 300 {
			externalError(w, status, "vault_operation_failed", remoteCompanyKeyErrorText(data, "Could not delete Organization Vault secret."))
			return
		}
		invalidateMacCompanyKeysCache()
		externalJSON(w, map[string]any{"deleted": name})
	default:
		externalError(w, http.StatusBadRequest, "invalid_arguments", "action must be list, list_targets, set, set_access, or delete.")
	}
}

func remoteCompanyKeyErrorText(data []byte, fallback string) string {
	var parsed struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(data, &parsed) == nil {
		if s := strings.TrimSpace(parsed.Error); s != "" {
			return s
		}
		if s := strings.TrimSpace(parsed.Message); s != "" {
			return s
		}
	}
	if s := strings.TrimSpace(string(data)); s != "" && len(s) <= 300 && !strings.HasPrefix(s, "<") {
		return s
	}
	return fallback
}

// errNotAdminOrNotFound is a helper used by saveManagedGlobalSecretWithPolicy callers.
func isCompanyKeyAdminErr(err error) bool {
	return errors.Is(err, errGlobalAdmin)
}
