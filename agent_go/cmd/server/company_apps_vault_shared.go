package server

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

// "From the company Vault" (owner, 9 Dec 2026: "so users can see what they get"): each person sees, in a project's
// Connections, the company Vault connections and keys shared with them (their company groups' grants, plus the company
// keys everyone gets), by name only, and whether this project uses each. Admins see the same sharing per item on
// Company › Apps. Both only read the Vault's own sharing; nothing new is stored.

// companyVaultSharedItem is one company Vault connection or key shared with the person.
type companyVaultSharedItem struct {
	Kind string `json:"kind"` // "mcp" or "shared_secret"
	ID   string `json:"id"`
	Name string `json:"name"`
	// From is where it comes from: the company groups that share it, or "everyone" for a company key.
	From []string `json:"from"`
	// State: used_here, use_here (one click selects it), automatic (an online project's company key) or not_here.
	State string `json:"state"`
}

// companyVaultSharedList is what the company Vault gives the person, and its state in this project. Their own vaults and
// what is lent to one project are not company sharing and are left out.
func companyVaultSharedList(access vaultAccessInventory, inventory projectVaultInventory) []companyVaultSharedItem {
	return companyVaultSharedListFor("", access, inventory)
}

func companyVaultSharedListFor(person string, access vaultAccessInventory, inventory projectVaultInventory) []companyVaultSharedItem {
	byKey := map[string]*companyVaultSharedItem{}
	add := func(kind, id, name, from string) {
		key := kind + "\x00" + id
		item := byKey[key]
		if item == nil {
			item = &companyVaultSharedItem{Kind: kind, ID: id, Name: name, From: []string{}}
			byKey[key] = item
		}
		for _, existing := range item.From {
			if existing == from {
				return
			}
		}
		item.From = append(item.From, from)
	}
	companyKey := map[string]bool{}
	if companyKeysOn() {
		for _, name := range companyKeyNames() {
			if person != "" && !companyKeyAllowedForPerson(name, person) {
				continue
			}
			companyKey[name] = true
		}
	}
	for _, group := range access.Groups {
		if group.Kind == "vault" || group.ProjectRoot != "" {
			continue
		}
		name := strings.TrimSpace(group.Name)
		if name == "" {
			name = group.ID
		}
		for _, server := range group.Servers {
			label := strings.TrimSpace(server.Label)
			if label == "" {
				label = server.Provider
			}
			add("mcp", server.ID, label, name)
		}
		for _, secret := range group.Secrets {
			// With company keys on (#4148), every company secret is a company key; other rows are leftovers.
			if secret.VaultID != "" || strings.TrimSpace(secret.Name) == "" || isVaultSecretName(secret.Name) || (companyKeysOn() && !companyKey[secret.Name]) {
				continue
			}
			add("shared_secret", secret.Name, secret.Name, name)
		}
	}
	for name := range companyKey {
		add("shared_secret", name, name, "everyone")
	}
	out := make([]companyVaultSharedItem, 0, len(byKey))
	for _, item := range byKey {
		if item.Kind == "shared_secret" && companyKey[item.ID] {
			item.From = []string{"everyone"} // reaches everyone, whatever else shares it
		}
		item.State = companyVaultSharedState(*item, inventory, companyKey[item.ID] && item.Kind == "shared_secret")
		out = append(out, *item)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind == "mcp"
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

func companyVaultSharedState(item companyVaultSharedItem, inventory projectVaultInventory, companyKey bool) string {
	if inventory.ProjectVaultMode {
		// An online project uses company keys by itself and only its own Project vault otherwise.
		if companyKey {
			return "automatic"
		}
		return "not_here"
	}
	state := "not_here"
	for _, group := range inventory.Vaults {
		for _, entry := range group.Items {
			if entry.Kind != item.Kind || entry.ID != item.ID {
				continue
			}
			if entry.Selected {
				return "used_here"
			}
			if entry.CanSelect {
				state = "use_here"
			}
		}
	}
	return state
}

// vaultSharedFor reads the person's company Vault sharing for this project, or nil (logged) when it can't.
func (api *StreamingAPI) vaultSharedFor(ctx context.Context, person, workspace string, inventory projectVaultInventory) []companyVaultSharedItem {
	who := logUsernameForUserID(person)
	if !vaultConfigured() || strings.TrimSpace(workspace) == "" {
		return nil
	}
	if inventory.Incomplete {
		logOnChange("company_vault_shared|"+person+"|"+workspace, "[COMPANY_APPS] event=vault_shared_skipped person=%s workspace=%q reason=inventory_incomplete", who, workspace)
		return nil
	}
	access, err := vaultAccessFor(ctx, person)
	if err != nil {
		logOnChange("company_vault_shared|"+person+"|"+workspace, "[COMPANY_APPS] event=vault_shared_skipped person=%s workspace=%q reason=vault_unreadable", who, workspace)
		return nil
	}
	items := companyVaultSharedListFor(person, access, inventory)
	counts := map[string]int{}
	for _, item := range items {
		counts[item.State]++
	}
	logOnChange("company_vault_shared|"+person+"|"+workspace, "[COMPANY_APPS] event=vault_shared_shown person=%s workspace=%q items=%d used_here=%d use_here=%d automatic=%d not_here=%d online=%t",
		who, workspace, len(items), counts["used_here"], counts["use_here"], counts["automatic"], counts["not_here"], inventory.ProjectVaultMode)
	return items
}

// POST /api/company-apps/vault-use {workspace_path, kind, id}: Use here for one company Vault item shared with the person.
func (api *StreamingAPI) handleCompanyVaultUse(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	if claims == nil || claims.UserID == "" {
		writeUsersError(w, http.StatusUnauthorized, "sign in first")
		return
	}
	var body struct {
		WorkspacePath string `json:"workspace_path"`
		Kind          string `json:"kind"`
		ID            string `json:"id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil || (body.Kind != "mcp" && body.Kind != "shared_secret") || strings.TrimSpace(body.ID) == "" {
		writeUsersError(w, http.StatusBadRequest, "invalid request")
		return
	}
	person := claims.UserID
	who := logUsernameForUserID(person)
	refuse := func(status int, reason, message string) {
		log.Printf("[COMPANY_APPS] event=vault_use_refused person=%s workspace=%q kind=%s item=%s reason=%s", who, body.WorkspacePath, body.Kind, vaultSecretShortName(body.ID), reason)
		writeUsersError(w, status, message)
	}
	if strings.TrimSpace(body.WorkspacePath) == "" {
		refuse(http.StatusBadRequest, "no_project", "Open a project first.")
		return
	}
	inventory, err := api.projectVaultInventory(r.Context(), person, body.WorkspacePath)
	if err != nil {
		refuse(http.StatusForbidden, "no_project_access", err.Error())
		return
	}
	var item *companyVaultSharedItem
	for _, shared := range api.vaultSharedFor(r.Context(), person, body.WorkspacePath, inventory) {
		if shared.Kind == body.Kind && shared.ID == body.ID {
			item = &shared
			break
		}
	}
	switch {
	case item == nil:
		refuse(http.StatusNotFound, "not_shared", "That isn't shared with you from the company Vault.")
		return
	case item.State == "used_here" || item.State == "automatic":
		w.Header().Set("Cache-Control", "no-store")
		writeUsersJSON(w, http.StatusOK, map[string]any{"used": true})
		return
	case item.State != "use_here":
		refuse(http.StatusConflict, "not_available_here", "This project can't use it. Online projects use their own Project vault.")
		return
	}
	if _, err := api.selectProjectVaultItem(r.Context(), person, body.WorkspacePath, body.Kind, body.ID, true); err != nil {
		refuse(http.StatusBadRequest, "select_failed", err.Error())
		return
	}
	log.Printf("[COMPANY_APPS] event=vault_use person=%s workspace=%q kind=%s item=%s", who, body.WorkspacePath, body.Kind, vaultSecretShortName(body.ID))
	publishCrewPanelForPerson(person)
	w.Header().Set("Cache-Control", "no-store")
	writeUsersJSON(w, http.StatusOK, map[string]any{"used": true})
}

// adminVaultSharedItem is one company Vault item as Company › Apps lists it: who it is shared with and how many people.
type adminVaultSharedItem struct {
	Kind     string   `json:"kind"`
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Groups   []string `json:"groups"`
	People   int      `json:"people"`
	Everyone bool     `json:"everyone,omitempty"`
}

// adminVaultGroupGrants is one company group's members and what it is given.
type adminVaultGroupGrants struct {
	Name    string
	Members []string
	Servers []string
	Secrets []string
}

// adminVaultSharedList joins the company Vault's items with its groups' grants. Items nobody gets are left out.
func adminVaultSharedList(options []companyVaultOption, groups []adminVaultGroupGrants, companyKeys []string) []adminVaultSharedItem {
	everyone := map[string]bool{}
	for _, name := range companyKeys {
		everyone[name] = true
	}
	out := []adminVaultSharedItem{}
	for _, option := range options {
		item := adminVaultSharedItem{Kind: option.Kind, ID: option.ID, Name: option.Label, Groups: []string{}}
		if option.Kind == "shared_secret" && everyone[option.ID] {
			item.Everyone = true
			out = append(out, item)
			continue
		}
		people := map[string]bool{}
		for _, group := range groups {
			given := group.Servers
			if option.Kind == "shared_secret" {
				given = group.Secrets
			}
			for _, id := range given {
				if id == option.ID {
					item.Groups = append(item.Groups, group.Name)
					for _, member := range group.Members {
						people[member] = true
					}
					break
				}
			}
		}
		if len(item.Groups) == 0 {
			continue
		}
		item.People = len(people)
		out = append(out, item)
	}
	return out
}

// GET /api/admin/company-apps-vault-shared: what the company Vault shares, with whom (admins; names only).
func (api *StreamingAPI) handleCompanyAppsVaultShared(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	claims := GetUserFromContext(r.Context())
	actor := ""
	if claims != nil {
		actor = claims.UserID
	}
	if !vaultConfigured() || !vaultAdminActive(actor) {
		log.Printf("[COMPANY_APPS] event=vault_shared_admin_refused actor=%s reason=no_vault_admin", logUsernameForUserID(actor))
		writeUsersJSON(w, http.StatusOK, map[string]any{"items": []adminVaultSharedItem{}, "available": false})
		return
	}
	items, err := adminVaultShared(r.Context(), actor)
	if err != nil {
		log.Printf("[COMPANY_APPS] event=vault_shared_admin_refused actor=%s reason=vault_unreadable", logUsernameForUserID(actor))
		writeUsersError(w, http.StatusBadGateway, "The company Vault could not be read. Try again.")
		return
	}
	logOnChange("company_vault_shared_admin|"+actor, "[COMPANY_APPS] event=vault_shared_admin_shown actor=%s items=%d", logUsernameForUserID(actor), len(items))
	writeUsersJSON(w, http.StatusOK, map[string]any{"items": items, "available": true})
}

func adminVaultShared(ctx context.Context, actor string) ([]adminVaultSharedItem, error) {
	options, err := companyVaultOptions(ctx, actor)
	if err != nil {
		return nil, err
	}
	data, err := vaultServiceRequest(ctx, actor, http.MethodGet, "/api/admin/groups", nil)
	if err != nil {
		return nil, err
	}
	var listed struct {
		Groups []struct {
			ID, Name, Kind, ProjectRoot string
		} `json:"groups"`
	}
	if json.Unmarshal(data, &listed) != nil {
		return nil, errors.New("the company Vault answered oddly")
	}
	groups := []adminVaultGroupGrants{}
	for _, g := range listed.Groups {
		if g.Kind == "vault" || g.ProjectRoot != "" {
			continue // someone's own vault, or lent to one project
		}
		grants := adminVaultGroupGrants{Name: g.Name}
		if grants.Name == "" {
			grants.Name = g.ID
		}
		base := "/api/admin/groups/" + url.PathEscape(g.ID)
		var members struct {
			Members []string `json:"members"`
		}
		var servers struct {
			Servers []string `json:"servers"`
		}
		var secrets struct {
			Secrets []vaultSecretMetadata `json:"secrets"`
		}
		for _, read := range []struct {
			path string
			into any
		}{{base + "/members", &members}, {base + "/servers", &servers}, {base + "/secrets", &secrets}} {
			data, err := vaultServiceRequest(ctx, actor, http.MethodGet, read.path, nil)
			if err != nil {
				return nil, err
			}
			if json.Unmarshal(data, read.into) != nil {
				return nil, errors.New("the company Vault answered oddly")
			}
		}
		grants.Members, grants.Servers = members.Members, servers.Servers
		for _, secret := range secrets.Secrets {
			grants.Secrets = append(grants.Secrets, secret.Name)
		}
		groups = append(groups, grants)
	}
	var keys []string
	if companyKeysOn() {
		keys = companyKeyNames()
	}
	return adminVaultSharedList(options, groups, keys), nil
}
