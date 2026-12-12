package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"time"
)

// ai_accounts: the AI accounts screen as one tool, for MCP and for the project's own chat. Every action goes through
// the screen's own handler with the caller's identity, so the same ownership and admin rules apply; no login or key
// value is ever returned. Signing in still happens in the person's browser.
const providerAccountsTool = "ai_accounts"

func providerAccountsToolDefinition(add func(string, string, bool, bool, map[string]any, ...string)) {
	add(providerAccountsTool, "Your AI accounts (Claude, Codex, Cursor, Muse, Pi and the others), as on the AI accounts screen. "+
		"list: every account you can see, with whose it is, how it signs in, whether it is set up, who it is signed in as, its health, current access/sharing, paused state, and (on the Mac app) your connected servers. Pass server on Mac to inspect a connected server's accounts directly. "+
		"targets: list people (users) you can share an account with (on Mac, forwards to the connected server). "+
		"status: run the account's free sign-in check now (verify=true also sends one small model request; managers only). "+
		"sign_in: start the sign-in; returns a link (and code) for the person to approve in their browser. "+
		"sign_out: sign the account's program out; the account stays. remove: delete one of your own accounts. "+
		"add_on_server (Mac app): add one of your accounts on this Mac to your accounts on a connected server; a key is copied, a browser login needs one sign-in there (the returned link). Pass auth_method=\"cli_login\" to add a browser-login account even when a local API key is set. "+
		"move_to_server (Mac app, Codex browser login): move the login to your server so the Mac and your online agents share one login. "+
		"promote_to_company (admin only): promote your own personal server login to the server's company account (global:<provider>) so it can be shared with chosen people or everyone. "+
		"share: set who may use an account (your own personal account, including a personal server login, or a company account if you are an admin) and optionally pause/resume it. "+
		"set_models: restrict which models may run on a personal account (owner) or a company account (admin); pass models=[] (or all_models=true) for all models; for company accounts, pass user_id or email to set a per-person override. "+
		"list_models: browse and filter live models for a BYOK account (account_id) or public BYOK service (service, e.g. openrouter, nvidia), with optional query, free_only, recommended_only, and limit (default 30, max 100). "+
		"try_model: send one short tool-calling probe to verify that model on your own BYOK account_id can call tools as an agent (owner only). "+
		"set_limits (admin only): set daily and/or weekly token limits or max_effort on a company account (global:<provider>) as the account default, a per-model cap (model), or a per-person override (user_id/email); omit account_id with user_id/email for a person's overall cap. 0 = unlimited/default, -1 = unlimited override for a person; max_effort caps reasoning effort (minimal/low/medium/high/xhigh/max/ultra/persistent, or \"\" to clear). "+
		"usage (admin/reviewer): read per-person daily/weekly token usage, effective limits, and allowed models on company accounts (optionally filtered by account_id, user_id/email). "+
		"set_key: save or replace the API key or setup token on a company account (global:<provider>, admin only) or on one of your own API-key accounts (owner only). Pass key directly or secret_name from your Vault (resolved without exposing the value). "+
		"use_mine: bring your own account for a provider (claude-code, codex-cli, cursor-cli, pi-cli, muse-cli, agy-cli) to a place (mac, or a connected server/machine id from list); moves Codex, copies API keys, or starts a sign-in session. "+
		"Use account_id from list and user IDs from targets.", true, false, map[string]any{
		"action":           map[string]any{"type": "string", "enum": []any{"list", "targets", "status", "sign_in", "sign_out", "remove", "add_on_server", "move_to_server", "share", "promote_to_company", "set_models", "list_models", "try_model", "set_limits", "usage", "set_key", "use_mine"}},
		"account_id":       externalString("Account id from list; required except for list, targets, usage, list_models (when service is given), and overall per-person set_limits."),
		"server":           externalString("Connected server id or name from list (servers). On Mac: destination for add_on_server/move_to_server, or target server for list/targets/share/promote_to_company/set_models/list_models/try_model/set_limits/usage/set_key/status/sign_in/sign_out/remove."),
		"auth_method":      map[string]any{"type": "string", "enum": []any{"cli_login"}, "description": "add_on_server: pass \"cli_login\" to add a browser-login account on the server even when a local API key is set."},
		"verify":           map[string]any{"type": "boolean", "description": "status: also send one small model request to prove the login works."},
		"access":           map[string]any{"type": "string", "enum": []any{"private", "people", "all"}, "description": "share: private (only you on personal accounts, admins only on company accounts), people (chosen users), or all (everyone, company accounts only)."},
		"users":            map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "share: user IDs from targets when access is people."},
		"paused":           map[string]any{"type": "boolean", "description": "share: pause (true) or resume (false) the account."},
		"user_id":          externalString("set_models/set_limits/usage: target person's user_id from targets (company accounts only for set_models/set_limits)."),
		"email":            externalString("set_models/set_limits/usage: target person's email (alternative to user_id)."),
		"models":           map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "set_models: allowed model IDs (empty [] allows all models; [\"*\"] allows all models on a per-person override)."},
		"all_models":       map[string]any{"type": "boolean", "description": "set_models: allow all models on the account (or for the named person on a company account)."},
		"model":            externalString("set_limits: set a per-model daily/weekly cap on a company account (no user_id/email); try_model: model ID to probe (from list_models, e.g. openrouter/nvidia/nemotron-3-ultra-550b-a55b:free)."),
		"service":          externalString("list_models: public BYOK service id (e.g. openrouter, nvidia) to browse without an account_id."),
		"query":            externalString("list_models: case-insensitive substring filter on model_id or model_name."),
		"free_only":        map[string]any{"type": "boolean", "description": "list_models: return only free models."},
		"recommended_only": map[string]any{"type": "boolean", "description": "list_models: return only models recommended for agents (tool-capable)."},
		"limit":            map[string]any{"type": "integer", "minimum": 1, "maximum": 100, "description": "list_models: max models to return (default 30, max 100)."},
		"daily":            map[string]any{"type": "integer", "minimum": -1, "description": "set_limits: daily token cap (UTC day; 0 = unlimited or inherit default, -1 = unlimited override for a person)."},
		"weekly":           map[string]any{"type": "integer", "minimum": -1, "description": "set_limits: weekly token cap (Monday-start UTC week; 0 = unlimited or inherit default, -1 = unlimited override for a person)."},
		"max_effort":       map[string]any{"type": "string", "enum": []any{"", "minimal", "low", "medium", "high", "xhigh", "max", "ultra", "persistent"}, "description": "set_limits: cap maximum reasoning effort on a company account (global:<provider>); empty string clears the cap."},
		"key":              externalString("set_key: API key or setup token to save on account_id (never logged or returned)."),
		"secret_name":      externalString("set_key: name of a secret in your Vault whose value should be saved on account_id (alternative to key; never logged or returned)."),
		"place":            externalString("use_mine: target place id (\"mac\" or a connected server/machine id from list; defaults to server when given)."),
		"provider":         externalString("use_mine: coding CLI provider id (claude-code, codex-cli, cursor-cli, pi-cli, muse-cli, agy-cli)."),
	}, "action")
}

// providerAccountsToolAllowed: any signed-in person manages their own accounts. A token bound to an agent never does;
// other tokens need crews:read to look and crews:write to change.
func providerAccountsToolAllowed(c *UserClaims) bool {
	if c == nil || c.Scope != "" {
		return false
	}
	return c.AccessToken == nil || c.AccessToken.BoundAgentID == "" && (c.AccessToken.Allows("crews:read") || c.AccessToken.Allows("crews:write"))
}

func (api *StreamingAPI) externalProviderAccountsCall(w http.ResponseWriter, r *http.Request, args map[string]any) {
	claims := GetUserFromContext(r.Context())
	if !providerAccountsToolAllowed(claims) {
		externalError(w, http.StatusForbidden, "forbidden", "This connection cannot manage AI accounts. Use AI accounts in Settings.")
		return
	}
	action := externalArg(args, "action")
	id := strings.TrimSpace(externalArg(args, "account_id"))
	if action != "list" && action != "targets" && action != "status" && action != "usage" && action != "list_models" && claims.AccessToken != nil && !claims.AccessToken.Allows("crews:write") {
		log.Printf("[AI_ACCOUNTS] event=tool_refused actor=%s action=%s account=%s reason=read_only_token", claims.UserID, action, id)
		externalError(w, http.StatusForbidden, "forbidden", "This connection can look at AI accounts but not change them. Use AI accounts in Settings.")
		return
	}
	if action != "list" && action != "targets" && action != "usage" && action != "set_limits" && action != "list_models" && action != "use_mine" && id == "" {
		externalError(w, http.StatusBadRequest, "invalid_arguments", "Give account_id from ai_accounts action=list.")
		return
	}

	// On the Mac app, forward server-targeted calls to the connected server's own ai_accounts tool so the server
	// enforces authoritative ownership and admin rules.
	if desktopBootstrapHost != "" && action != "add_on_server" && action != "move_to_server" && action != "use_mine" {
		if handled := api.maybeForwardProviderAccountsToServer(w, r, claims, action, id, args); handled {
			return
		}
	}

	vars := map[string]string{"connectionID": id}
	path := "/api/provider-connections/" + url.PathEscape(id)
	var status int
	var body string
	switch action {
	case "list":
		api.providerAccountsList(w, r)
		return
	case "targets":
		status, body = api.providerAccountsForward(r, http.MethodGet, "/api/provider-connections/share-targets", nil, nil, api.handleProviderShareTargets)
	case "status":
		verify := ""
		if v, _ := args["verify"].(bool); v {
			verify = "?verify=1"
		}
		status, body = api.providerAccountsForward(r, http.MethodGet, path+"/status"+verify, vars, nil, api.handleProviderAccountStatus)
	case "sign_in":
		if _, ok := ownServerLoginAccountByID(r.Context(), claims.UserID, id); ok {
			status, body = api.providerAccountsForward(r, http.MethodPost, path+"/server-login", vars, map[string]string{"action": "sign_in"}, api.handleServerLogin)
			break
		}
		provider := ""
		if target, err := api.resolveProviderAccountTarget(r.Context(), id, ""); err == nil {
			provider = target.Provider
		}
		link := getBaseURL(r) + "/settings/ai-accounts?" + url.Values{"provider": {provider}, "sign_in": {id}}.Encode()
		externalJSON(w, map[string]any{"sign_in_url": link, "next": "Open the link and approve the sign-in in your browser; the account is ready once it shows signed in. On the Mac app, open AI accounts in Settings and press Sign in on this account."})
		return
	case "sign_out":
		status, body = api.providerAccountsForward(r, http.MethodPost, path+"/sign-out", vars, nil, api.handleProviderAccountSignOut)
	case "remove":
		status, body = api.providerAccountsForward(r, http.MethodDelete, path, vars, nil, api.handleProviderConnection)
	case "share":
		api.providerAccountsShare(w, r, claims, id, path, vars, args)
		return
	case "promote_to_company":
		status, body = api.providerAccountsForward(r, http.MethodPost, path+"/promote-to-company", vars, nil, api.handlePromoteServerLoginToCompany)
	case "set_models":
		api.providerAccountsSetModels(w, r, claims, id, path, vars, args)
		return
	case "list_models":
		api.providerAccountsListModels(w, r, claims, id, args)
		return
	case "try_model":
		api.providerAccountsTryModel(w, r, claims, id, args)
		return
	case "set_limits":
		api.providerAccountsSetLimits(w, r, id, path, vars, args)
		return
	case "usage":
		api.providerAccountsUsage(w, r, id, args)
		return
	case "set_key":
		api.providerAccountsSetKey(w, r, claims, id, path, vars, args)
		return
	case "use_mine":
		place := firstNonEmptyTrimmed(externalArg(args, "place"), externalArg(args, "server"))
		provider := strings.TrimSpace(externalArg(args, "provider"))
		if place == "" || provider == "" {
			externalError(w, http.StatusBadRequest, "invalid_arguments", "Give place (mac or connected server/machine id) and provider (e.g. claude-code, codex-cli).")
			return
		}
		status, body = api.providerAccountsForward(r, http.MethodPost, "/api/ai-places/use-mine", nil, aiPlaceUseMineRequest{Place: place, Provider: provider}, api.handleAIPlaceUseMine)
	case "add_on_server", "move_to_server":
		server, err := providerAccountsServer(claims.UserID, externalArg(args, "server"))
		if err != nil {
			externalError(w, http.StatusBadRequest, "invalid_arguments", err.Error())
			return
		}
		if action == "move_to_server" {
			status, body = api.providerAccountsForward(r, http.MethodPost, path+"/move-to-server", vars, map[string]string{"server": server}, api.handleMoveLoginToServer)
			break
		}
		payload := map[string]string{"account_id": id}
		if authMethod := strings.TrimSpace(externalArg(args, "auth_method")); authMethod != "" {
			payload["auth_method"] = authMethod
		}
		status, body = api.providerAccountsForward(r, http.MethodPost, "/api/desktop-connections/"+url.PathEscape(server)+"/provider-accounts", nil, payload, func(w http.ResponseWriter, r *http.Request) {
			api.copyProviderAccountToServer(w, r, server)
		})
	default:
		externalError(w, http.StatusBadRequest, "invalid_arguments", "Use list, targets, status, sign_in, sign_out, remove, add_on_server, move_to_server, share, promote_to_company, set_models, list_models, try_model, set_limits, usage or set_key.")
		return
	}
	if status >= 300 {
		externalError(w, status, "refused", laptopActionErrorText(body))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(body))
}

// providerAccountsShare applies sharing/availability and optional paused state to either a company account
// (global:<provider>) or a user-owned account (API key, CLI login, or personal server_login).
func (api *StreamingAPI) providerAccountsShare(w http.ResponseWriter, r *http.Request, claims *UserClaims, id, path string, vars map[string]string, args map[string]any) {
	access := strings.TrimSpace(externalArg(args, "access"))
	users := providerAccountsStringSlice(args["users"])
	paused, hasPaused := args["paused"].(bool)
	if access == "" && !hasPaused {
		externalError(w, http.StatusBadRequest, "invalid_arguments", "Give access (private, people, or all) and/or paused (true or false).")
		return
	}
	payload := map[string]any{}
	if strings.HasPrefix(id, "global:") {
		switch access {
		case "":
		case "all":
			payload["available_to"] = "all"
		case "private":
			payload["available_to"] = "admins"
		case "people":
			if len(users) == 0 {
				externalError(w, http.StatusBadRequest, "invalid_arguments", "Give users (user IDs from ai_accounts action=targets) when access is people.")
				return
			}
			payload["available_to"] = map[string]any{"users": users}
		default:
			externalError(w, http.StatusBadRequest, "invalid_arguments", "access must be private, people, or all.")
			return
		}
	} else {
		switch access {
		case "":
		case "private":
			payload["sharing"] = ProviderConnectionSharing{Mode: providerSharingPrivate}
		case "people":
			if len(users) == 0 {
				externalError(w, http.StatusBadRequest, "invalid_arguments", "Give users (user IDs from ai_accounts action=targets) when access is people.")
				return
			}
			payload["sharing"] = ProviderConnectionSharing{Mode: providerSharingShared, Users: users}
		case "all":
			externalError(w, http.StatusBadRequest, "invalid_arguments", "Personal accounts can be shared with chosen people (access=people with users), not everyone. To share with everyone, an admin can promote it to a company account first.")
			return
		default:
			externalError(w, http.StatusBadRequest, "invalid_arguments", "access must be private or people for a personal account.")
			return
		}
	}
	if hasPaused {
		payload["paused"] = paused
	}
	status, body := api.providerAccountsForward(r, http.MethodPatch, path, vars, payload, api.handleProviderConnection)
	if status >= 300 {
		log.Printf("[PROVIDER_ACCOUNT] event=tool_share_refused actor=%s account=%s access=%s users=%d status=%d", claims.UserID, id, access, len(users), status)
		externalError(w, status, "refused", laptopActionErrorText(body))
		return
	}
	log.Printf("[PROVIDER_ACCOUNT] event=tool_share actor=%s account=%s access=%s users=%d paused_set=%v", claims.UserID, id, access, len(users), hasPaused)
	result := map[string]any{"ok": true, "account_id": id}
	if access != "" {
		result["access"] = access
	}
	if len(users) > 0 {
		result["users"] = users
	}
	if hasPaused {
		result["paused"] = paused
	}
	externalJSON(w, result)
}

func providerAccountsMappedTargetArgs(id string, args map[string]any) (map[string]any, error) {
	mapped := map[string]any{}
	if id != "" {
		if !strings.HasPrefix(id, "global:") {
			return nil, fmt.Errorf("expected a company account id (global:<provider>)")
		}
		mapped["account"] = strings.TrimPrefix(id, "global:")
	}
	for _, k := range []string{"user_id", "email", "model", "models", "all_models", "daily", "weekly"} {
		if v, ok := args[k]; ok {
			mapped[k] = v
		}
	}
	return mapped, nil
}

// providerAccountsSetModels restricts allowed models on either a company account (delegating to set_allowed_models
// for catalog validation, audit logging, and optional per-person overrides) or a personal account.
func (api *StreamingAPI) providerAccountsSetModels(w http.ResponseWriter, r *http.Request, claims *UserClaims, id, path string, vars map[string]string, args map[string]any) {
	if strings.HasPrefix(id, "global:") {
		mapped, err := providerAccountsMappedTargetArgs(id, args)
		if err != nil {
			externalError(w, http.StatusBadRequest, "invalid_arguments", err.Error())
			return
		}
		api.externalTokenLimitCall(w, r, "set_allowed_models", mapped)
		return
	}
	if strings.TrimSpace(externalArg(args, "user_id")) != "" || strings.TrimSpace(externalArg(args, "email")) != "" {
		externalError(w, http.StatusBadRequest, "invalid_arguments", "Per-person model overrides apply to company accounts (global:<provider>); personal accounts have one allowed_models list for everyone they are shared with.")
		return
	}
	var models []string
	if allModels, _ := args["all_models"].(bool); allModels {
		models = []string{}
	} else if _, hasModels := args["models"]; hasModels {
		models = providerAccountsStringSlice(args["models"])
		if models == nil {
			models = []string{}
		}
	} else {
		externalError(w, http.StatusBadRequest, "invalid_arguments", "Give models (array of model IDs, or [] for all models) or all_models=true.")
		return
	}
	status, body := api.providerAccountsForward(r, http.MethodPatch, path, vars, map[string]any{"allowed_models": models}, api.handleProviderConnection)
	if status >= 300 {
		log.Printf("[PROVIDER_ACCOUNT] event=tool_set_models_refused actor=%s account=%s count=%d status=%d", claims.UserID, id, len(models), status)
		externalError(w, status, "refused", laptopActionErrorText(body))
		return
	}
	log.Printf("[PROVIDER_ACCOUNT] event=tool_set_models actor=%s account=%s count=%d", claims.UserID, id, len(models))
	externalJSON(w, map[string]any{"ok": true, "account_id": id, "allowed_models": models})
}

// providerAccountsListModels lists and filters live models for a BYOK account or public BYOK service
// through handleByok so catalog caching, ownership and sharing rules match the UI.
func (api *StreamingAPI) providerAccountsListModels(w http.ResponseWriter, r *http.Request, claims *UserClaims, id string, args map[string]any) {
	service := strings.TrimSpace(externalArg(args, "service"))
	if id == "" && service == "" {
		log.Printf("[AI_ACCOUNTS] event=list_models_refused actor=%s reason=missing_target", claims.UserID)
		externalError(w, http.StatusBadRequest, "invalid_arguments", "Give account_id (from ai_accounts action=list) or service (e.g. openrouter).")
		return
	}
	payload := byokRequestBody{ConnectionID: id, Service: service}
	if id != "" {
		payload.Service = ""
	}
	status, body := api.providerAccountsForward(r, http.MethodPost, "/api/byok/models", map[string]string{"action": "models"}, payload, api.handleByok)
	if status >= 300 {
		log.Printf("[AI_ACCOUNTS] event=list_models_refused actor=%s account=%s service=%s status=%d reason=byok_error", claims.UserID, id, service, status)
		externalError(w, status, "refused", laptopActionErrorText(body))
		return
	}
	var parsed struct {
		Models       []byokModel `json:"models"`
		DefaultModel string      `json:"default_model"`
	}
	if err := json.Unmarshal([]byte(body), &parsed); err != nil {
		log.Printf("[AI_ACCOUNTS] event=list_models_refused actor=%s account=%s service=%s reason=decode_error", claims.UserID, id, service)
		externalError(w, http.StatusBadGateway, "unavailable", "Could not read the model list.")
		return
	}
	query := strings.ToLower(strings.TrimSpace(externalArg(args, "query")))
	freeOnly, _ := args["free_only"].(bool)
	recommendedOnly, _ := args["recommended_only"].(bool)
	limit := providerAccountsIntArg(args["limit"], 30, 1, 100)

	filtered := make([]byokModel, 0, len(parsed.Models))
	for _, m := range parsed.Models {
		if freeOnly && !m.IsFree {
			continue
		}
		if recommendedOnly && !m.Recommended {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(m.ModelID), query) && !strings.Contains(strings.ToLower(m.ModelName), query) {
			continue
		}
		filtered = append(filtered, m)
	}
	total := len(filtered)
	truncated := total > limit
	if truncated {
		filtered = filtered[:limit]
	}
	log.Printf("[AI_ACCOUNTS] event=list_models actor=%s account=%s service=%s total=%d returned=%d truncated=%t free_only=%t recommended_only=%t", claims.UserID, id, service, total, len(filtered), truncated, freeOnly, recommendedOnly)
	externalJSON(w, map[string]any{
		"models":        filtered,
		"default_model": parsed.DefaultModel,
		"total":         total,
		"returned":      len(filtered),
		"truncated":     truncated,
	})
}

// providerAccountsTryModel runs a one-request tool-calling probe on a BYOK account's model through
// handleByok so the owner-only key check is enforced and no credential is ever exposed.
func (api *StreamingAPI) providerAccountsTryModel(w http.ResponseWriter, r *http.Request, claims *UserClaims, id string, args map[string]any) {
	model := strings.TrimSpace(externalArg(args, "model"))
	if model == "" {
		log.Printf("[AI_ACCOUNTS] event=try_model_refused actor=%s account=%s reason=missing_model", claims.UserID, id)
		externalError(w, http.StatusBadRequest, "invalid_arguments", "Give model (a model ID from ai_accounts action=list_models).")
		return
	}
	status, body := api.providerAccountsForward(r, http.MethodPost, "/api/byok/try-model", map[string]string{"action": "try-model"}, byokRequestBody{ConnectionID: id, Model: model}, api.handleByok)
	if status >= 300 {
		log.Printf("[AI_ACCOUNTS] event=try_model_refused actor=%s account=%s model=%s status=%d reason=byok_error", claims.UserID, id, model, status)
		externalError(w, status, "refused", laptopActionErrorText(body))
		return
	}
	log.Printf("[AI_ACCOUNTS] event=try_model actor=%s account=%s model=%s", claims.UserID, id, model)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(body))
}

func providerAccountsIntArg(raw any, fallback, minVal, maxVal int) int {
	val := fallback
	switch v := raw.(type) {
	case int:
		val = v
	case int64:
		val = int(v)
	case float64:
		val = int(v)
	case json.Number:
		if n, err := v.Int64(); err == nil {
			val = int(n)
		}
	default:
		return fallback
	}
	if val < minVal {
		return minVal
	}
	if val > maxVal {
		return maxVal
	}
	return val
}

// providerAccountsSetLimits delegates to set_token_limits for company account defaults, per-model caps, per-person
// overrides, or overall per-person caps, and also handles max_effort on company accounts.
func (api *StreamingAPI) providerAccountsSetLimits(w http.ResponseWriter, r *http.Request, id, path string, vars map[string]string, args map[string]any) {
	if rawEffort, hasEffort := args["max_effort"]; hasEffort {
		if !strings.HasPrefix(id, "global:") {
			externalError(w, http.StatusBadRequest, "invalid_arguments", "max_effort applies to company accounts (global:<provider>).")
			return
		}
		effortStr, _ := rawEffort.(string)
		normalized, err := normalizeMaxEffort(effortStr)
		if err != nil {
			externalError(w, http.StatusBadRequest, "invalid_arguments", err.Error())
			return
		}
		status, body := api.providerAccountsForward(r, http.MethodPatch, path, vars, map[string]any{"max_effort": normalized}, api.handleProviderConnection)
		if status >= 300 {
			externalError(w, status, "refused", laptopActionErrorText(body))
			return
		}
		_, hasDaily := args["daily"]
		_, hasWeekly := args["weekly"]
		if !hasDaily && !hasWeekly {
			externalJSON(w, map[string]any{"ok": true, "account_id": id, "max_effort": normalized})
			return
		}
	}
	mapped, err := providerAccountsMappedTargetArgs(id, args)
	if err != nil {
		externalError(w, http.StatusBadRequest, "invalid_arguments", "Token limits apply to company accounts (global:<provider>) or a person's overall cap (omit account_id with user_id/email).")
		return
	}
	api.externalTokenLimitCall(w, r, "set_token_limits", mapped)
}

// providerAccountsUsage delegates to get_token_usage for company account usage, effective limits, and allowed models.
func (api *StreamingAPI) providerAccountsUsage(w http.ResponseWriter, r *http.Request, id string, args map[string]any) {
	mapped, err := providerAccountsMappedTargetArgs(id, args)
	if err != nil {
		externalError(w, http.StatusBadRequest, "invalid_arguments", "Usage applies to company accounts (global:<provider>) or omit account_id for all company accounts.")
		return
	}
	api.externalTokenLimitCall(w, r, "get_token_usage", mapped)
}

// providerAccountsSetKey saves or replaces an API key or setup token on a company account (global:<provider>, admin
// only) or a user-owned API-key account (owner only). Never logs or returns the credential value.
func (api *StreamingAPI) providerAccountsSetKey(w http.ResponseWriter, r *http.Request, claims *UserClaims, id, path string, vars map[string]string, args map[string]any) {
	key := strings.TrimSpace(externalArg(args, "key"))
	secretName := strings.TrimSpace(externalArg(args, "secret_name"))
	source := "direct"
	if key == "" && secretName != "" {
		resolved, found, err := resolveProviderAccountSecretValue(r.Context(), claims.UserID, secretName)
		if err != nil || !found {
			reason := "secret_not_found"
			msg := fmt.Sprintf("Secret %q was not found in your Vault.", secretName)
			if err != nil {
				reason = "secret_unavailable"
				msg = err.Error()
			}
			log.Printf("[PROVIDER_ACCOUNT] event=tool_set_key_refused actor=%s account=%s reason=%s", claims.UserID, id, reason)
			externalError(w, http.StatusBadRequest, "invalid_arguments", msg)
			return
		}
		key = resolved
		source = "vault"
	}
	if key == "" {
		log.Printf("[PROVIDER_ACCOUNT] event=tool_set_key_refused actor=%s account=%s reason=missing_key", claims.UserID, id)
		externalError(w, http.StatusBadRequest, "invalid_arguments", "Give key or secret_name to save on this account.")
		return
	}
	if key == "__DELETE__" || isMaskedProviderKey(key) {
		log.Printf("[PROVIDER_ACCOUNT] event=tool_set_key_refused actor=%s account=%s reason=invalid_key", claims.UserID, id)
		externalError(w, http.StatusBadRequest, "invalid_arguments", "Give a valid API key or setup token; use action=sign_out to clear a company account key.")
		return
	}

	if strings.HasPrefix(id, "global:") {
		if !currentUserIsAdmin(r) {
			log.Printf("[PROVIDER_ACCOUNT] event=tool_set_key_refused actor=%s account=%s reason=not_admin", claims.UserID, id)
			externalError(w, http.StatusForbidden, "forbidden", "Only admins can set a key on a company account.")
			return
		}
		provider := strings.TrimPrefix(id, "global:")
		if !providerEnabled(provider) {
			log.Printf("[PROVIDER_ACCOUNT] event=tool_set_key_refused actor=%s account=%s reason=provider_disabled", claims.UserID, id)
			externalError(w, http.StatusBadRequest, "invalid_arguments", "That provider is not enabled on this server.")
			return
		}
		var incoming StoredProviderKeys
		if !setStoredProviderAPIKey(&incoming, provider, key) {
			log.Printf("[PROVIDER_ACCOUNT] event=tool_set_key_refused actor=%s account=%s reason=unsupported_provider", claims.UserID, id)
			externalError(w, http.StatusBadRequest, "invalid_arguments", "Company account keys can be set for claude-code, codex-cli, cursor-cli, and pi-cli.")
			return
		}
		status, body := api.providerAccountsForward(r, http.MethodPut, "/api/provider-keys", nil, incoming, api.handleSaveProviderKeys)
		if status >= 300 {
			log.Printf("[PROVIDER_ACCOUNT] event=tool_set_key_refused actor=%s account=%s status=%d reason=save_failed", claims.UserID, id, status)
			externalError(w, status, "refused", laptopActionErrorText(body))
			return
		}
		forgetProviderAccountStatus(id)
		accountSignIns.record(provider, id, false, "", time.Now().UTC())
		log.Printf("[PROVIDER_ACCOUNT] event=tool_set_key actor=%s account=%s source=%s", claims.UserID, id, source)
		externalJSON(w, map[string]any{"ok": true, "account_id": id, "saved": true, "next": "Run ai_accounts action=status verify=true on this account to verify the key works."})
		return
	}

	status, body := api.providerAccountsForward(r, http.MethodPatch, path, vars, map[string]any{"credential": key}, api.handleProviderConnection)
	if status >= 300 {
		log.Printf("[PROVIDER_ACCOUNT] event=tool_set_key_refused actor=%s account=%s status=%d reason=save_failed", claims.UserID, id, status)
		externalError(w, status, "refused", laptopActionErrorText(body))
		return
	}
	forgetProviderAccountStatus(id)
	log.Printf("[PROVIDER_ACCOUNT] event=tool_set_key actor=%s account=%s source=%s", claims.UserID, id, source)
	externalJSON(w, map[string]any{"ok": true, "account_id": id, "saved": true, "next": "Run ai_accounts action=status verify=true on this account to verify the key works."})
}

// resolveProviderAccountSecretValue looks up a secret permitted to userID by exact or short Vault name.
func resolveProviderAccountSecretValue(ctx context.Context, userID, secretName string) (string, bool, error) {
	secretName = strings.TrimSpace(secretName)
	if secretName == "" {
		return "", false, nil
	}
	entries, err := permittedGlobalSecrets(ctx, userID)
	if err != nil {
		return "", false, fmt.Errorf("could not read Vault secrets right now")
	}
	var shortMatches []globalSecretEntry
	for _, entry := range entries {
		if entry.Name == secretName {
			val := strings.TrimSpace(entry.Value)
			if val == "" {
				return "", false, fmt.Errorf("secret %q has no value", secretName)
			}
			return val, true, nil
		}
		if vaultSecretShortName(entry.Name) == secretName {
			shortMatches = append(shortMatches, entry)
		}
	}
	if len(shortMatches) == 1 {
		val := strings.TrimSpace(shortMatches[0].Value)
		if val == "" {
			return "", false, fmt.Errorf("secret %q has no value", secretName)
		}
		return val, true, nil
	}
	if len(shortMatches) > 1 {
		return "", false, fmt.Errorf("multiple Vault secrets match %q; pass the full secret name or key directly", secretName)
	}
	return "", false, nil
}

// maybeForwardProviderAccountsToServer routes Mac app ai_accounts calls to a connected server when server is named,
// when action=targets (which only exists on a server), or when account_id refers to a server-synced account mirror.
func (api *StreamingAPI) maybeForwardProviderAccountsToServer(w http.ResponseWriter, r *http.Request, claims *UserClaims, action, id string, args map[string]any) bool {
	namedServer := strings.TrimSpace(externalArg(args, "server"))
	var conn *desktopConnection
	remoteID := id

	if namedServer != "" {
		c, err := providerAccountsDesktopConnection(claims.UserID, namedServer)
		if err != nil {
			externalError(w, http.StatusBadRequest, "invalid_arguments", err.Error())
			return true
		}
		conn = &c
	} else if action == "targets" || action == "usage" {
		c, err := providerAccountsDesktopConnection(claims.UserID, "")
		if err != nil {
			externalError(w, http.StatusBadRequest, "invalid_arguments", err.Error())
			return true
		}
		conn = &c
	} else if id != "" && (action == "share" || action == "promote_to_company" || action == "set_models" || action == "list_models" || action == "try_model" || action == "set_limits" || action == "set_key" || action == "status" || action == "sign_out") {
		if view, ok := api.findMacSyncedAccountView(r.Context(), claims.UserID, currentUserIsAdmin(r), id); ok {
			c, err := providerAccountsDesktopConnection(claims.UserID, view.ViaConnection)
			if err != nil {
				externalError(w, http.StatusBadRequest, "invalid_arguments", err.Error())
				return true
			}
			conn = &c
			if view.Relation == "server" {
				remoteID = "global:" + view.Provider
			} else if view.OwnOnServer || view.AuthMethod == providerAuthServerLogin {
				resolved, err := resolveRemoteOwnServerLoginID(r.Context(), claims.UserID, c, view.Provider)
				if err != nil {
					externalError(w, http.StatusBadGateway, "unavailable", err.Error())
					return true
				}
				remoteID = resolved
			}
		}
	}
	if conn == nil {
		return false
	}

	forwarded := map[string]any{}
	for k, v := range args {
		if k == "server" {
			continue
		}
		forwarded[k] = v
	}
	if remoteID != "" {
		forwarded["account_id"] = remoteID
	}
	if action == "set_key" && strings.TrimSpace(externalArg(forwarded, "key")) == "" {
		if secretName := strings.TrimSpace(externalArg(forwarded, "secret_name")); secretName != "" {
			resolved, found, err := resolveProviderAccountSecretValue(r.Context(), claims.UserID, secretName)
			if err != nil {
				log.Printf("[PROVIDER_ACCOUNT] event=tool_set_key_refused actor=%s account=%s reason=secret_unavailable", claims.UserID, remoteID)
				externalError(w, http.StatusBadRequest, "invalid_arguments", err.Error())
				return true
			}
			if found {
				forwarded["key"] = resolved
				delete(forwarded, "secret_name")
			}
		}
	}
	result, err := callServerTool(r.Context(), claims.UserID, *conn, providerAccountsTool, forwarded)
	if err != nil {
		externalError(w, http.StatusBadGateway, "refused", err.Error())
		return true
	}
	if action == "promote_to_company" || action == "share" || action == "set_models" || action == "set_limits" || action == "set_key" || action == "sign_out" || action == "remove" {
		forgetCompanySync(claims.UserID)
	}
	externalJSON(w, result)
	return true
}

func (api *StreamingAPI) findMacSyncedAccountView(ctx context.Context, userID string, admin bool, id string) (providerAccountView, bool) {
	views, err := api.listProviderAccountViews(ctx, userID, admin, providerAccountScope{Principal: userID})
	if err != nil {
		return providerAccountView{}, false
	}
	for _, v := range views {
		if v.ID == id && v.ViaConnection != "" {
			return v, true
		}
	}
	return providerAccountView{}, false
}

func resolveRemoteOwnServerLoginID(ctx context.Context, owner string, conn desktopConnection, provider string) (string, error) {
	views, status, err := remoteAccountViews(ctx, owner, conn)
	if err != nil {
		return "", fmt.Errorf("%s could not be reached; try again", conn.Name)
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("%s refused account lookup (HTTP %d)", conn.Name, status)
	}
	for _, v := range views {
		if v.Relation == "own" && v.AuthMethod == providerAuthServerLogin && v.Provider == provider {
			return v.ID, nil
		}
	}
	return "", fmt.Errorf("could not find your %s server login on %s; pass server=%s and the account_id from ai_accounts action=list server=%s", providerAccountProductName(provider), conn.Name, conn.ID, conn.ID)
}

func providerAccountsStringSlice(raw any) []string {
	switch v := raw.(type) {
	case []string:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s := strings.TrimSpace(item); s != "" {
				out = append(out, s)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					out = append(out, trimmed)
				}
			}
		}
		return out
	default:
		return nil
	}
}

// providerAccountsForward runs one AI accounts handler as the caller, keeping any query string.
func (api *StreamingAPI) providerAccountsForward(r *http.Request, method, target string, vars map[string]string, payload any, handler http.HandlerFunc) (int, string) {
	path, query, _ := strings.Cut(target, "?")
	status, body := api.externalForward(r, method, path, vars, payload, func(w http.ResponseWriter, sub *http.Request) {
		sub.URL.RawQuery = query
		handler(w, sub)
	})
	if status == 0 {
		status = http.StatusOK
	}
	return status, body
}

// providerAccountsDesktopConnection picks a connected server by id or name, or the only connected server when unnamed.
func providerAccountsDesktopConnection(owner, named string) (desktopConnection, error) {
	if desktopBootstrapHost == "" {
		return desktopConnection{}, fmt.Errorf("Only the Mac app connects to another server. On the server, omit server.")
	}
	desktopConnectionsMu.Lock()
	connections, err := readDesktopConnections(owner)
	desktopConnectionsMu.Unlock()
	if err != nil || len(connections) == 0 {
		return desktopConnection{}, fmt.Errorf("This Mac is not connected to a server yet. Connect one in Settings, then try again.")
	}
	for _, c := range connections {
		if c.ID == named || strings.EqualFold(c.Name, named) {
			return c, nil
		}
	}
	if named == "" && len(connections) == 1 {
		return connections[0], nil
	}
	return desktopConnection{}, fmt.Errorf("Choose a server: give server as one of the ids in ai_accounts action=list (servers).")
}

// providerAccountsServer picks the connected server id for add/move: the one named, or the only one.
func providerAccountsServer(owner, named string) (string, error) {
	if desktopBootstrapHost == "" {
		return "", fmt.Errorf("Only the Mac app adds or moves an account to a server. On the server, add the account in AI accounts there.")
	}
	c, err := providerAccountsDesktopConnection(owner, named)
	if err != nil {
		return "", err
	}
	return c.ID, nil
}

// providerAccountsList is the screen's list in plain fields, plus which accounts need a new sign-in and, on the Mac
// app, the connected servers an account can be added to.
func (api *StreamingAPI) providerAccountsList(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	views, err := api.listProviderAccountViews(r.Context(), claims.UserID, currentUserIsAdmin(r), providerAccountScope{Principal: claims.UserID})
	if err != nil {
		externalError(w, http.StatusInternalServerError, "unavailable", "Cannot read the AI accounts right now. Try again.")
		return
	}
	_, limitsBody := api.externalForward(r, http.MethodGet, "/api/provider-accounts/sign-in-needed", nil, nil, api.handleAccountSignInNeeded)
	var limits struct {
		Accounts []accountLimitsView `json:"accounts"`
	}
	_ = json.Unmarshal([]byte(limitsBody), &limits)
	health := map[string]accountLimitsView{}
	for _, view := range limits.Accounts {
		health[view.AccountID] = view
	}
	accountSettings, _ := loadProviderAccountSettings(r.Context())
	accounts := []map[string]any{}
	for _, v := range views {
		if v.Relation == "server" && !v.Usable && !v.CanManage {
			continue
		}
		row := map[string]any{"id": v.ID, "program": providerAccountProductName(v.Provider), "provider": v.Provider, "name": v.DisplayName,
			"whose": v.Relation, "signs_in_with": v.AuthMethod, "can_use": v.Usable, "can_manage": v.CanManage}
		if v.Configured != nil {
			row["set_up"] = *v.Configured
		}
		if v.Identity != "" {
			row["signed_in_as"] = v.Identity
		}
		if v.OwnerName != "" && v.Relation != "own" {
			row["owner"] = v.OwnerName
		}
		if v.ViaConnection != "" {
			row["runs_through_server"] = v.ViaConnection
		}
		if v.OwnOnServer {
			row["own_login_on_server"] = true
		}
		if v.Paused {
			row["paused"] = true
		}
		if len(v.AllowedModels) > 0 {
			row["allowed_models"] = v.AllowedModels
		}
		if v.TokenLimits != nil && (v.TokenLimits.Daily != 0 || v.TokenLimits.Weekly != 0) {
			row["token_limits"] = v.TokenLimits
		}
		if v.Relation == "server" {
			if me := strings.TrimSpace(accountSettings.MaxEffort[v.Provider]); me != "" {
				row["max_effort"] = me
			}
		}
		if v.Availability != nil {
			switch {
			case v.Availability.AvailableTo.All:
				row["access"] = "all"
			case len(v.Availability.AvailableTo.Users) > 0:
				row["access"] = "people"
				row["shared_with_users"] = v.Availability.AvailableTo.Users
			default:
				row["access"] = "admins_only"
			}
			if v.Availability.Pinned {
				row["access_pinned"] = true
			}
		} else if v.Sharing != nil && v.Sharing.Mode == providerSharingShared {
			row["access"] = "people"
			if len(v.Sharing.Users) > 0 {
				row["shared_with_users"] = v.Sharing.Users
			}
			if len(v.Sharing.Crews) > 0 {
				row["shared_with_crews"] = v.Sharing.Crews
			}
			if len(v.Sharing.Workflows) > 0 {
				row["shared_with_workflows"] = v.Sharing.Workflows
			}
		} else if v.Relation == "own" {
			row["access"] = "private"
		}
		if h, ok := health[v.ID]; ok {
			row["health"] = h.Status
			if h.SignIn != nil && h.SignIn.Needed {
				row["needs_sign_in"] = true
				if h.SignIn.Reason != "" {
					row["sign_in_problem"] = h.SignIn.Reason
				}
			}
			if h.Billing != "" {
				row["billing"] = h.Billing
			}
		}
		accounts = append(accounts, row)
	}
	result := map[string]any{"accounts": accounts, "note": "whose: own = yours, server = the company account on this installation (on the Mac app, This Mac's own login), shared_* = shared with you."}
	if desktopBootstrapHost != "" {
		desktopConnectionsMu.Lock()
		connections, _ := readDesktopConnections(claims.UserID)
		desktopConnectionsMu.Unlock()
		servers := []map[string]string{}
		for _, c := range connections {
			servers = append(servers, map[string]string{"id": c.ID, "name": c.Name})
		}
		result["servers"] = servers
	}
	externalJSON(w, result)
}

// registerProviderAccountsChatTool gives the project's own chat the same ai_accounts tool, for the person in it.
func (api *StreamingAPI) registerProviderAccountsChatTool(reg definitionToolRegistrar, gate *productToolGate, claims *UserClaims, readOnly bool, baseURL string) error {
	if claims == nil || claims.UserID == "" || readOnly {
		return nil
	}
	var description string
	var props map[string]any
	providerAccountsToolDefinition(func(_ string, d string, _ bool, _ bool, p map[string]any, _ ...string) {
		description, props = d, p
	})
	gate.Declare(providerAccountsTool)
	return reg.RegisterCustomToolWithTimeout(providerAccountsTool, description, map[string]any{"type": "object", "properties": props, "required": []string{"action"}}, func(ctx context.Context, args map[string]any) (string, error) {
		body, _ := json.Marshal(args)
		r := httptest.NewRequest(http.MethodPost, baseURL+"/", bytes.NewReader(body)).WithContext(context.WithValue(ctx, UserContextKey, claims))
		w := httptest.NewRecorder()
		api.externalProviderAccountsCall(w, r, args)
		if w.Code >= 300 {
			return "", fmt.Errorf("%s", laptopActionErrorText(w.Body.String()))
		}
		return w.Body.String(), nil
	}, 2*time.Minute, "workspace_advanced")
}
