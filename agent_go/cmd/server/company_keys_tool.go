package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

const externalCompanySecretsTool = "company_secrets"

// externalCompanySecretsDefinition registers the standalone company_secrets tool in the external MCP catalog
// (and folded into the `vault` tool in project chats via agent-actions.json), matching company_skills parity
// across AgentWorks project chats and external Claude Code MCP.
func externalCompanySecretsDefinition(add func(string, string, bool, bool, map[string]any, ...string)) {
	add(externalCompanySecretsTool, "Organization Vault secrets (Organization › Vault). action=list returns accessible organization secret names, env var names ($SECRET_<NAME>) and access scopes (never values); action=list_targets returns active Company Teams and people for scoping access (Vault admins); action=set saves or rotates a secret value with access=\"organization\" (default, everyone) or access=\"scoped\" with allowed_teams and/or allowed_users (Vault admins; values are encrypted and never repeated); action=set_access changes who can use an existing secret without modifying its value (Vault admins); action=delete removes a secret (Vault admins; repeat name in confirm).", true, false, map[string]any{
		"action": map[string]any{
			"type":        "string",
			"enum":        []any{"list", "list_targets", "set", "set_access", "delete"},
			"description": "Operation to run on Organization Vault secrets.",
		},
		"name": externalString("Secret name (letters, digits, underscores, e.g. STRIPE_API_KEY). Required for set, set_access, delete."),
		"value": map[string]any{
			"type":        "string",
			"description": "Secret value to store for action=set. Encrypted immediately and never repeated or returned.",
		},
		"access": map[string]any{
			"type":        "string",
			"enum":        []any{"organization", "scoped"},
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

// createCompanySecretsTools registers company_secrets for in-app project chats so
// platformtools.Project folds company_secrets_list/targets/set/set_access/delete
// into the chat's `vault` tool (same behavior & admin checks as external MCP).
func createCompanySecretsTools(userID, workspace string) ([]llmtypes.Tool, map[string]interface{}, map[string]string) {
	params := &llmtypes.Parameters{
		Type: "object",
		Properties: map[string]interface{}{
			"action": map[string]interface{}{
				"type":        "string",
				"enum":        []string{"list", "list_targets", "set", "set_access", "delete"},
				"description": "Operation to run on Organization Vault secrets.",
			},
			"name": map[string]interface{}{
				"type":        "string",
				"description": "Secret name (letters, digits, underscores, e.g. STRIPE_API_KEY). Required for set, set_access, delete.",
			},
			"value": map[string]interface{}{
				"type":        "string",
				"description": "Secret value to store for action=set. Encrypted immediately and never repeated or returned.",
			},
			"access": map[string]interface{}{
				"type":        "string",
				"enum":        []string{"organization", "scoped"},
				"description": "Who can use the secret: \"organization\" (everyone on the server) or \"scoped\" (specific Teams and/or people via allowed_teams / allowed_users). Omit on set to keep existing access (new keys default to organization).",
			},
			"allowed_teams": map[string]interface{}{
				"type":        "array",
				"items":       map[string]interface{}{"type": "string"},
				"description": "Company Team IDs or names (from list_targets) granted access when access=\"scoped\".",
			},
			"allowed_users": map[string]interface{}{
				"type":        "array",
				"items":       map[string]interface{}{"type": "string"},
				"description": "User IDs, emails, or usernames (from list_targets) granted access when access=\"scoped\".",
			},
			"confirm": map[string]interface{}{
				"type":        "string",
				"description": "For action=delete: repeat the exact secret name to confirm permanent removal.",
			},
			"query": map[string]interface{}{
				"type":        "string",
				"description": "Optional filter string for list or list_targets.",
			},
		},
		Required: []string{"action"},
	}

	tool := llmtypes.Tool{
		Type: "function",
		Function: &llmtypes.FunctionDefinition{
			Name:        externalCompanySecretsTool,
			Description: "Organization Vault secrets (Organization › Vault). List accessible secret names and scopes (never values), list Company Teams/people targets, save/rotate secrets, change Team/person access, or delete secrets (admin-only writes).",
			Parameters:  params,
		},
	}

	exec := func(ctx context.Context, args map[string]interface{}) (string, error) {
		claims := GetUserFromContext(ctx)
		if claims == nil || strings.TrimSpace(claims.UserID) == "" {
			if trimmed := strings.TrimSpace(userID); trimmed != "" {
				claims = &UserClaims{UserID: trimmed}
			} else {
				return "", errors.New("An active AgentWorks account is required.")
			}
		}
		if !activeMCPPerson(claims.UserID) {
			return "", errors.New("An active AgentWorks account is required.")
		}
		action := strings.ToLower(strings.TrimSpace(externalArg(args, "action")))
		if action != "list" && (crewAskInputFromContext(ctx) != nil || ctx.Value(crewMacSharedAskKey{}) != nil || ctx.Value(directWebhookExecutionKey{}) != nil) {
			log.Printf("[COMPANY_KEYS] event=refused action=%s actor=%s reason=delegated_turn", action, logUsernameForUserID(claims.UserID))
			return "", errors.New("Organization Vault secret changes require the administrator's own interactive chat.")
		}
		if IsLocalMode() {
			ws := strings.TrimSpace(workspace)
			if ws == "" {
				ws = externalArg(args, "workspace_path")
			}
			raw, _, _, err := runCompanySecretsRemote(ctx, claims.UserID, ws, action, args)
			if err != nil {
				return "", err
			}
			return string(raw), nil
		}
		api := &StreamingAPI{chatStore: activeManagedGlobalsStore(nil)}
		payload, _, _, err := runCompanySecretsLocal(ctx, api, claims.UserID, action, args)
		if err != nil {
			return "", err
		}
		b, err := json.Marshal(payload)
		if err != nil {
			return "", err
		}
		return string(b), nil
	}

	return []llmtypes.Tool{tool},
		map[string]interface{}{externalCompanySecretsTool: exec},
		map[string]string{externalCompanySecretsTool: "secret_tools"}
}

func runCompanySecretsLocal(ctx context.Context, api *StreamingAPI, person, action string, args map[string]any) (any, int, string, error) {
	switch action {
	case "list":
		view, err := api.companyKeysFor(ctx, person)
		if err != nil {
			return nil, http.StatusServiceUnavailable, "vault_unavailable", errors.New("Organization keys could not be loaded: Vault isn't answering.")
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
		return map[string]any{
			"admin": view.Admin,
			"on":    view.On,
			"keys":  items,
			"note":  "Values stay encrypted in Organization Vault and are never returned. Scripts read each key as $SECRET_<NAME>.",
		}, http.StatusOK, "", nil
	case "list_targets":
		if !canManageGlobalSecrets(person) {
			log.Printf("[COMPANY_KEYS] event=refused action=list_targets actor=%s reason=not_admin", logUsernameForUserID(person))
			return nil, http.StatusForbidden, "forbidden", errors.New("Only Vault admins can manage Organization Vault access.")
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
		return map[string]any{"teams": teams, "users": users}, http.StatusOK, "", nil
	case "set":
		if !canManageGlobalSecrets(person) {
			log.Printf("[COMPANY_KEYS] event=refused action=set name=%s actor=%s reason=not_admin", externalArg(args, "name"), logUsernameForUserID(person))
			return nil, http.StatusForbidden, "forbidden", errors.New("Only Vault admins can add or update Organization Vault secrets.")
		}
		name := strings.TrimSpace(externalArg(args, "name"))
		value, _ := args["value"].(string)
		if name == "" || !globalSecretNamePattern.MatchString(name) || isVaultSecretName(name) || len(name) > 128 {
			return nil, http.StatusBadRequest, "invalid_arguments", errors.New("Give a valid plain secret name (letters, digits, underscores; not starting with VLT_).")
		}
		if value == "" {
			return nil, http.StatusBadRequest, "invalid_arguments", errors.New("Give a non-empty secret value, or use action=set_access to change access without changing the value.")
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
				return nil, http.StatusBadRequest, "invalid_arguments", err
			}
		}
		if err := api.saveManagedGlobalSecretWithPolicy(ctx, person, name, value, false, rawAccess, rawTeams, rawUsers, updateAccess); err != nil {
			return nil, http.StatusBadRequest, "vault_secret_fail", err
		}
		items := companyKeyItemsFor(person, true, []string{name})
		var saved any
		if len(items) > 0 {
			saved = items[0]
		}
		return map[string]any{
			"saved":   name,
			"env_var": "$SECRET_" + name,
			"key":     saved,
			"note":    fmt.Sprintf("Saved %s in Organization Vault. Matching teammates receive $SECRET_%s automatically. Never repeat the value.", name, name),
		}, http.StatusOK, "", nil
	case "set_access":
		if !canManageGlobalSecrets(person) {
			log.Printf("[COMPANY_KEYS] event=refused action=set_access name=%s actor=%s reason=not_admin", externalArg(args, "name"), logUsernameForUserID(person))
			return nil, http.StatusForbidden, "forbidden", errors.New("Only Vault admins can change Organization Vault secret access.")
		}
		name := strings.TrimSpace(externalArg(args, "name"))
		if name == "" {
			return nil, http.StatusBadRequest, "invalid_arguments", errors.New("name is required.")
		}
		rawAccess := externalArg(args, "access")
		rawTeams := parseStringSliceArg(args["allowed_teams"])
		rawUsers := parseStringSliceArg(args["allowed_users"])
		if rawAccess == "" && (len(rawTeams) > 0 || len(rawUsers) > 0) {
			rawAccess = companyKeyAccessScoped
		}
		if _, err := recordCompanyKeyAccess(name, person, rawAccess, rawTeams, rawUsers); err != nil {
			return nil, http.StatusBadRequest, "vault_secret_fail", err
		}
		items := companyKeyItemsFor(person, true, []string{name})
		var updated any
		if len(items) > 0 {
			updated = items[0]
		}
		return map[string]any{
			"updated": name,
			"key":     updated,
			"note":    fmt.Sprintf("Updated access for %s. Matching teammates receive the update right away.", name),
		}, http.StatusOK, "", nil
	case "delete":
		if !canManageGlobalSecrets(person) {
			log.Printf("[COMPANY_KEYS] event=refused action=delete name=%s actor=%s reason=not_admin", externalArg(args, "name"), logUsernameForUserID(person))
			return nil, http.StatusForbidden, "forbidden", errors.New("Only Vault admins can delete Organization Vault secrets.")
		}
		name := strings.TrimSpace(externalArg(args, "name"))
		if name == "" || externalArg(args, "confirm") != name {
			return nil, http.StatusBadRequest, "invalid_arguments", errors.New("delete requires name and confirm repeating the exact secret name.")
		}
		if err := api.deleteManagedGlobalSecret(ctx, person, name); err != nil {
			return nil, http.StatusBadRequest, "vault_secret_fail", err
		}
		return map[string]any{
			"deleted": name,
			"note":    fmt.Sprintf("Removed %s from Organization Vault. Projects stop receiving $SECRET_%s on their next message.", name, name),
		}, http.StatusOK, "", nil
	default:
		return nil, http.StatusBadRequest, "invalid_arguments", errors.New("action must be list, list_targets, set, set_access, or delete.")
	}
}

func runCompanySecretsRemote(ctx context.Context, person, workspace, action string, args map[string]any) ([]byte, int, string, error) {
	conn, ok := companyKeysRemoteServerForCtx(ctx, person, workspace)
	if !ok {
		return nil, http.StatusServiceUnavailable, "no_company_server", errors.New("Sign in to your company server in Settings to manage Organization Vault secrets.")
	}
	switch action {
	case "list", "list_targets":
		status, data, err := companyKeysRemoteDo(ctx, person, conn, http.MethodGet, "/api/vault/company-keys", nil)
		if err != nil {
			return nil, http.StatusBadGateway, "server_unreachable", errors.New("Your company server could not be reached.")
		}
		if status != http.StatusOK {
			return nil, status, "vault_operation_failed", errors.New(remoteCompanyKeyErrorText(data, "Could not load Organization Vault secrets."))
		}
		var view apicontract.CompanyKeys
		if json.Unmarshal(data, &view) != nil {
			return nil, http.StatusBadGateway, "invalid_response", errors.New("Invalid response from company server.")
		}
		if action == "list_targets" {
			if !view.Admin {
				return nil, http.StatusForbidden, "forbidden", errors.New("Only Vault admins can manage Organization Vault access.")
			}
			out, _ := json.Marshal(map[string]any{"teams": view.AvailableTeams, "users": view.AvailableUsers})
			return out, http.StatusOK, "", nil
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
		out, _ := json.Marshal(map[string]any{"admin": view.Admin, "on": view.On, "keys": items})
		return out, http.StatusOK, "", nil
	case "set":
		name := strings.TrimSpace(externalArg(args, "name"))
		value, _ := args["value"].(string)
		if name == "" || value == "" {
			return nil, http.StatusBadRequest, "invalid_arguments", errors.New("set requires name and non-empty value.")
		}
		// Encrypt on the target company server so ciphertext opens there (#7990).
		encStatus, encData, err := companyKeysRemoteDo(ctx, person, conn, http.MethodPost, "/api/secrets/encrypt", apicontract.SecretEncryptRequest{Value: value})
		if err != nil || encStatus != http.StatusOK {
			return nil, http.StatusBadGateway, "encrypt_failed", errors.New("Could not encrypt secret on the company server.")
		}
		var encResp apicontract.SecretEncryptResponse
		if json.Unmarshal(encData, &encResp) != nil || encResp.Encrypted == "" {
			return nil, http.StatusBadGateway, "encrypt_failed", errors.New("Could not encrypt secret on the company server.")
		}
		body := apicontract.SaveCompanyKeyRequest{
			EncryptedValue: encResp.Encrypted,
			Access:         externalArg(args, "access"),
			AllowedTeams:   parseStringSliceArg(args["allowed_teams"]),
			AllowedUsers:   parseStringSliceArg(args["allowed_users"]),
		}
		status, data, err := companyKeysRemoteDo(ctx, person, conn, http.MethodPut, "/api/vault/company-keys/"+url.PathEscape(name), body)
		if err != nil {
			return nil, http.StatusBadGateway, "server_unreachable", errors.New("Your company server could not be reached.")
		}
		if status < 200 || status >= 300 {
			return nil, status, "vault_operation_failed", errors.New(remoteCompanyKeyErrorText(data, "Could not save Organization Vault secret."))
		}
		invalidateMacCompanyKeysCache()
		return data, http.StatusOK, "", nil
	case "set_access":
		name := strings.TrimSpace(externalArg(args, "name"))
		if name == "" {
			return nil, http.StatusBadRequest, "invalid_arguments", errors.New("name is required.")
		}
		body := apicontract.UpdateCompanyKeyAccessRequest{
			Access:       externalArg(args, "access"),
			AllowedTeams: parseStringSliceArg(args["allowed_teams"]),
			AllowedUsers: parseStringSliceArg(args["allowed_users"]),
		}
		status, data, err := companyKeysRemoteDo(ctx, person, conn, http.MethodPut, "/api/vault/company-keys/"+url.PathEscape(name)+"/access", body)
		if err != nil {
			return nil, http.StatusBadGateway, "server_unreachable", errors.New("Your company server could not be reached.")
		}
		if status < 200 || status >= 300 {
			return nil, status, "vault_operation_failed", errors.New(remoteCompanyKeyErrorText(data, "Could not update Organization Vault secret access."))
		}
		invalidateMacCompanyKeysCache()
		return data, http.StatusOK, "", nil
	case "delete":
		name := strings.TrimSpace(externalArg(args, "name"))
		if name == "" || externalArg(args, "confirm") != name {
			return nil, http.StatusBadRequest, "invalid_arguments", errors.New("delete requires name and confirm repeating the exact secret name.")
		}
		status, data, err := companyKeysRemoteDo(ctx, person, conn, http.MethodDelete, "/api/vault/company-keys/"+url.PathEscape(name), nil)
		if err != nil {
			return nil, http.StatusBadGateway, "server_unreachable", errors.New("Your company server could not be reached.")
		}
		if status < 200 || status >= 300 {
			return nil, status, "vault_operation_failed", errors.New(remoteCompanyKeyErrorText(data, "Could not delete Organization Vault secret."))
		}
		invalidateMacCompanyKeysCache()
		out, _ := json.Marshal(map[string]any{"deleted": name})
		return out, http.StatusOK, "", nil
	default:
		return nil, http.StatusBadRequest, "invalid_arguments", errors.New("action must be list, list_targets, set, set_access, or delete.")
	}
}

func (api *StreamingAPI) externalCompanySecretsCall(w http.ResponseWriter, r *http.Request, args map[string]any) {
	claims := GetUserFromContext(r.Context())
	if claims == nil || strings.TrimSpace(claims.UserID) == "" || !activeMCPPerson(claims.UserID) {
		externalError(w, http.StatusForbidden, "forbidden", "An active AgentWorks account is required.")
		return
	}
	action := strings.ToLower(strings.TrimSpace(externalArg(args, "action")))
	if IsLocalMode() {
		workspace := strings.TrimSpace(r.URL.Query().Get("workspace_path"))
		if workspace == "" {
			workspace = externalArg(args, "workspace_path")
		}
		raw, status, code, err := runCompanySecretsRemote(r.Context(), claims.UserID, workspace, action, args)
		if err != nil {
			externalError(w, status, code, err.Error())
			return
		}
		externalJSON(w, json.RawMessage(raw))
		return
	}
	payload, status, code, err := runCompanySecretsLocal(r.Context(), api, claims.UserID, action, args)
	if err != nil {
		if code == "vault_secret_fail" {
			vaultSecretFail(w, err)
			return
		}
		externalError(w, status, code, err.Error())
		return
	}
	externalJSON(w, payload)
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
