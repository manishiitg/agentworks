package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

const externalUsersTool = "users"

func externalUsersAllowed(c *UserClaims) bool {
	return c != nil && c.Scope == "" && claimsIsAdmin(c) &&
		(c.AccessToken == nil || c.AccessToken.BoundAgentID == "" && c.AccessToken.Allows("users:manage"))
}

func externalUsersDefinition(add func(string, string, bool, bool, map[string]any, ...string)) {
	products := map[string]any{"type": "array", "maxItems": 100, "items": externalString("Assignable product ID from list. AgentBridge, Brain and Vault are available to everyone where installed; product lists do not revoke their access.")}
	props := map[string]any{
		"action":   map[string]any{"type": "string", "enum": []any{"list", "get", "update", "delete"}},
		"user_id":  externalString("Existing account ID; required for get/update/delete."),
		"role":     map[string]any{"type": "string", "enum": []any{"admin", "member"}, "description": "admin: everything, including managing people. member: creates and owns their own projects and workflows and works in what is shared with them."},
		"products": products, "create_products": products,
		"clear_create_products": map[string]any{"type": "boolean"},
		"disabled":              map[string]any{"type": "boolean"},
		"experience_mode":       map[string]any{"type": "string", "enum": []any{"basic", "expert"}, "description": "Default UI profile: basic (simpler workspace) or expert (full workspace; default)."},
		"crew_reviewer":         map[string]any{"type": "boolean", "description": "May inspect projects through the existing audited review access."},
		"vault_reader":          map[string]any{"type": "boolean", "description": "May inspect Vault through its existing access rules."},
		"password":              map[string]any{"type": "string", "minLength": 8, "description": "For update: a new password supplied by the person. Never repeat or log it; only its hash is stored."},
		"confirm":               externalString("Repeat user_id to confirm a change to administrator access."),
		"request_id":            map[string]any{"type": "string", "minLength": 1, "maxLength": 128, "description": "Stable mutation retry ID; reuse only with identical arguments within 7 days. After expiration it is a new update."},
	}
	teamsHelp := ""
	// Company Teams (#8127): offered only where the flag is on (fixed per installation, so the tool list stays stable).
	if companyTeamsOn() {
		props["teams"] = map[string]any{"type": "array", "maxItems": 20, "items": externalString("A company Team's name, such as Engineering."),
			"description": "For update: the person's company Teams by name. Replaces their Teams; a Team that doesn't exist yet is made; [] takes them out of every Team."}
		teamsHelp = " update's teams sets the person's company Teams (made when missing); list/get show each person's teams."
	}
	add(externalUsersTool, "Administrator account access management, using the Users page's current rules and existing users:manage consent. list/get return account identity, sign-in method, role, products, create permissions, status and review flags; never credentials. update changes existing access or sets a person-supplied password through the app handler. delete removes the account while preserving its files. Use the account tool for AI usage, token limits and allowed models. Omitted fields stay unchanged; clear_create_products restores role defaults. Changing administrator access requires confirm=user_id. Self-demotion, self-disable and removing the last active administrator are refused. update/delete require a stable request_id: for 7 days an identical retry returns the recorded result and different arguments with the same ID are refused. After 7 days the ID is a new update; inspect current access before resending. Every new change is audited with its caller. Builder/Run product access continues to follow existing roles. Accounts are provisioned separately."+teamsHelp, false, false, props, "action")
}

// Explicit projection: additions to the app account response never expand MCP.
type externalUserView struct {
	ID             string    `json:"id"`
	Username       string    `json:"username"`
	Email          string    `json:"email,omitempty"`
	SignInMethod   string    `json:"sign_in_method"`
	Role           string    `json:"role"`
	Products       []string  `json:"products"`
	CreateProducts *[]string `json:"create_products"`
	Disabled       bool      `json:"disabled"`
	ExperienceMode string    `json:"experience_mode,omitempty"`
	CrewReviewer   bool      `json:"crew_reviewer"`
	VaultReader    bool      `json:"vault_reader"`
	// Teams are the person's company Teams by name, where company Teams are on (#8127).
	Teams []string `json:"teams,omitempty"`
}

// Sign-in words match the Users page: the identity provider's name is not
// something administrators act on, so every SSO account reads "sso" and only
// a plain password account reads "password" (856-81).
func externalSignInMethod(v userAdminView) string {
	// viewOf already normalizes a password account's provider to "password"
	// (older records may carry "simple"); everything else is an SSO provider.
	if v.Invited || (v.Provider != "" && v.Provider != "password" && v.Provider != "simple") {
		return "sso"
	}
	return "password"
}

func externalUserOf(v userAdminView) externalUserView {
	return externalUserView{ID: v.ID, Username: v.Username, Email: v.Email, SignInMethod: externalSignInMethod(v), Role: v.Role, Products: v.Products, CreateProducts: v.CreateProducts,
		Disabled: v.Disabled, ExperienceMode: v.ExperienceMode, CrewReviewer: v.CrewReviewer, VaultReader: v.VaultReader, Teams: companyTeamNamesByPerson()[v.ID]}
}

func userAccessHash(value any) string {
	raw, _ := json.Marshal(value)
	hash := sha256.Sum256(raw)
	return hex.EncodeToString(hash[:])
}

func (api *StreamingAPI) externalUsersCall(w http.ResponseWriter, r *http.Request, args map[string]any) {
	claims := GetUserFromContext(r.Context())
	if !externalUsersAllowed(claims) || !currentUserIsAdmin(r) {
		externalError(w, 403, "insufficient_scope", "Administrator access and users:manage consent are required.")
		return
	}
	action, id := externalArg(args, "action"), externalArg(args, "user_id")
	if action == "list" || action == "get" {
		if action == "get" && id == "" {
			externalError(w, 400, "invalid_arguments", "get requires user_id.")
			return
		}
		for key := range args {
			if key != "action" && key != "user_id" {
				externalError(w, 400, "invalid_arguments", "Account changes are accepted only with action=update.")
				return
			}
		}
		status, body := api.externalForward(r, http.MethodGet, "/api/admin/users", nil, nil, requireAdmin(api.handleAdminListUsers))
		if status != http.StatusOK {
			externalError(w, status, "users_failed", body)
			return
		}
		var response struct {
			Users          []userAdminView `json:"users"`
			Products       []string        `json:"products"`
			SharedProducts []string        `json:"shared_products"`
		}
		if json.Unmarshal([]byte(body), &response) != nil {
			externalError(w, 502, "users_failed", "Invalid account response.")
			return
		}
		views := []externalUserView{}
		for _, user := range response.Users {
			if action == "list" || user.ID == id {
				views = append(views, externalUserOf(user))
			}
		}
		if action == "get" && len(views) == 0 {
			externalError(w, 404, "not_found", "Account not found.")
			return
		}
		if err := recordCodeAdminView(r.Context(), claims, "user_directory_read", id, "", action); err != nil {
			externalError(w, 503, "audit_unavailable", "The account read could not be audited.")
			return
		}
		if action == "get" {
			externalJSON(w, map[string]any{"user": views[0], "shared_products": response.SharedProducts})
		} else {
			externalJSON(w, map[string]any{"users": views, "products": response.Products, "shared_products": response.SharedProducts})
		}
		return
	}
	if action != "update" && action != "delete" {
		externalError(w, 400, "invalid_arguments", "action must be list, get, update or delete.")
		return
	}
	requestID := externalArg(args, "request_id")
	if id == "" || requestID == "" || len(requestID) > 128 || strings.TrimSpace(requestID) != requestID {
		externalError(w, 400, "invalid_arguments", "update/delete require user_id and a stable request_id (at most 128 characters).")
		return
	}
	payload := map[string]any{}
	fields := []string{}
	for _, field := range []string{"role", "products", "create_products", "clear_create_products", "disabled", "experience_mode", "crew_reviewer", "vault_reader", "password", "teams"} {
		if value, exists := args[field]; exists {
			payload[field] = value
			fields = append(fields, field)
		}
	}
	if action == "delete" {
		for key := range args {
			if key != "action" && key != "user_id" && key != "request_id" && key != "confirm" {
				externalError(w, 400, "invalid_arguments", "delete accepts only user_id, request_id and confirm.")
				return
			}
		}
		fields = []string{"account"}
	} else if len(fields) == 0 || args["create_products"] != nil && args["clear_create_products"] == true {
		externalError(w, 400, "invalid_arguments", "Supply access fields; create_products and clear_create_products cannot both be set.")
		return
	}
	sort.Strings(fields)
	mutation := &userAccessMutation{Key: userAccessHash([]string{claims.UserID, requestID}), Hash: userAccessHash(args), Confirm: externalArg(args, "confirm"), RequestID: requestID, Fields: strings.Join(fields, ",")}
	r = r.WithContext(context.WithValue(r.Context(), userAccessMutationKey{}, mutation))
	method, handler := http.MethodPut, api.handleAdminUpdateUser
	if action == "delete" {
		method, handler = http.MethodDelete, api.handleAdminDeleteUser
	}
	status, body := api.externalForward(r, method, "/api/admin/users/"+url.PathEscape(id), map[string]string{"id": id}, payload, requireAdmin(handler))
	if status != http.StatusOK {
		externalError(w, status, "users_failed", body)
		return
	}
	if action == "delete" {
		externalJSON(w, map[string]any{"user_id": id, "deleted": true, "request_id": requestID})
		return
	}
	var user userAdminView
	if json.Unmarshal([]byte(body), &user) != nil {
		externalError(w, 502, "users_failed", "Invalid account response.")
		return
	}
	externalJSON(w, map[string]any{"user": externalUserOf(user), "request_id": requestID})
}
