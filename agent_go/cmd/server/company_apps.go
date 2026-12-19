package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspaceref"
	"github.com/manishiitg/mcpagent/mcpclient"
)

// Company apps (#6340, owner 8 Dec 2026): an administrator picks the catalog apps the company uses (Linear, Notion,
// Jira, ...) in Company › Apps, and every project's Connections list then offers each one with a one-click Connect.
// Each person connects their own account into their own Vault; nobody else can use it. Apps that need a company
// OAuth app (no self-registration) are set up once on the same tab through the sign-in app store
// (mcp_sign_in_apps.go); until then people see "Waiting for your admin".
//
// Google and Slack are not company apps: every project already lists "Google apps" and "Slack as me", whose company
// apps are the Sign-in apps on the same tab, so the picker leaves their catalog servers out.
//
// Each person can minimize the list for themselves (owner, 8 Dec): fold the section, or hide single apps. That is a
// display choice on their account only; hiding never disconnects an account, and agents still use connected apps.
//
// The list is read only when someone opens Connections or the Company tab, never by the panel's poll.

// companyApp is one entry of the company's list. Name is the catalog app's name, as connect takes it.
type companyApp struct {
	Name    string `json:"name"`
	AddedBy string `json:"added_by,omitempty"`
	AddedAt string `json:"added_at,omitempty"`
	// SignsIn is who signs in: "" (each person, their own account) or "company" (one company account from the company
	// Vault, owner 9 Dec). A company account is the Vault item VaultKind ("mcp" connection or "shared_secret" key) /
	// VaultItem (connection ID or secret name); people reach it through the Vault's own sharing (company_apps_shared.go).
	SignsIn      string   `json:"signs_in,omitempty"`
	VaultKind    string   `json:"vault_kind,omitempty"`
	VaultItem    string   `json:"vault_item,omitempty"`
	VaultLabel   string   `json:"vault_label,omitempty"`
	Access       string   `json:"access,omitempty"`
	AllowedTeams []string `json:"allowed_teams,omitempty"`
	AllowedUsers []string `json:"allowed_users,omitempty"`
	// LinkedKey is an optional Organization Vault key name (e.g. SENTRY_AUTH_TOKEN) automatically linked
	// when a teammate installs/connects this MCP in a project (#8818).
	LinkedKey   string            `json:"linked_key,omitempty"`
	Custom      bool              `json:"custom,omitempty"`
	URL         string            `json:"url,omitempty"`
	Protocol    string            `json:"protocol,omitempty"`
	Command     string            `json:"command,omitempty"`
	Args        []string          `json:"args,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	Description string            `json:"description,omitempty"`
}

func companyAppAllowedForPerson(app companyApp, person string) bool {
	if strings.ToLower(strings.TrimSpace(app.Access)) != companyMCPAccessScoped {
		return true
	}
	p := strings.TrimSpace(person)
	if p == "" {
		return false
	}
	for _, uid := range app.AllowedUsers {
		if strings.TrimSpace(uid) == p {
			return true
		}
	}
	if len(app.AllowedTeams) > 0 {
		teamSet := make(map[string]bool, len(app.AllowedTeams))
		for _, tid := range app.AllowedTeams {
			teamSet[strings.TrimSpace(tid)] = true
		}
		if teams, err := readCompanyTeams(); err == nil {
			for _, t := range teams {
				if !teamSet[t.ID] {
					continue
				}
				for _, member := range t.Members {
					if strings.TrimSpace(member) == p {
						return true
					}
				}
			}
		}
	}
	return false
}

func (a companyApp) companyAccount() bool { return a.SignsIn == companySignsInCompany }

var companyAppsMu sync.Mutex

func companyAppsPath() string {
	return filepath.Join(mcpagentTokensRoot(), platformMCPTokenUserID, "company_apps.json")
}

// readCompanyApps returns the company's list; a missing file is an empty list.
func readCompanyApps() ([]companyApp, error) {
	data, err := os.ReadFile(companyAppsPath())
	if errors.Is(err, os.ErrNotExist) {
		return []companyApp{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read company apps: %w", err)
	}
	var saved struct {
		Apps []companyApp `json:"apps"`
	}
	if err := json.Unmarshal(data, &saved); err != nil {
		return nil, fmt.Errorf("unreadable company apps")
	}
	if saved.Apps == nil {
		saved.Apps = []companyApp{}
	}
	return saved.Apps, nil
}

// writeCompanyApps replaces the list atomically (temp file, then rename).
func writeCompanyApps(apps []companyApp) error {
	path := companyAppsPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(map[string]any{"apps": apps}, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".company_apps-*.json")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// companyAppCatalogInfo is what the server knows about one catalog app from this installation's catalog.
type companyAppCatalogInfo struct {
	Canonical string
	// AppKey is the sign-in app key a company OAuth app is stored under ("" when the app needs none or its key is shared).
	AppKey string
	// NeedsCompanyApp: the app signs in with OAuth but cannot register itself and carries no client.
	NeedsCompanyApp bool
}

// companyAppCatalog resolves catalog names against this installation's MCP catalog.
type companyAppCatalog struct {
	config *mcpclient.MCPConfig
	keys   map[string]string
}

func (api *StreamingAPI) loadCompanyAppCatalog() (companyAppCatalog, error) {
	config, err := mcpclient.LoadMergedConfig(api.mcpConfigPath, api.logger)
	if err != nil {
		return companyAppCatalog{}, err
	}
	return companyAppCatalog{config: config, keys: mcpAppKeyIndex(config.MCPServers)}, nil
}

// info reports whether name is a catalog app, and what it needs.
func (c companyAppCatalog) info(name string) (companyAppCatalogInfo, bool) {
	if c.config == nil {
		return companyAppCatalogInfo{}, false
	}
	canonical, cfg, err := c.config.ResolveServer(name)
	if err != nil {
		// People and admins type "linear" for "Linear".
		for configured, server := range c.config.MCPServers {
			if strings.EqualFold(configured, strings.TrimSpace(name)) {
				canonical, cfg, err = configured, server, nil
				break
			}
		}
	}
	if err != nil || canonical == "" {
		return companyAppCatalogInfo{}, false
	}
	out := companyAppCatalogInfo{Canonical: canonical, AppKey: c.keys[canonical]}
	if cfg.OAuth != nil && strings.TrimSpace(cfg.OAuth.ClientID) == "" {
		out.NeedsCompanyApp = cfg.OAuth.RegistrationEndpoint == "" || requiresRegisteredMCPClientSecret(canonical)
	}
	return out, true
}

// signInListed: Google, Slack and GitHub are built-in company apps (company_apps_builtin.go), listed for everyone
// once their sign-in app is set, so the picker leaves their catalog servers out.
func (i companyAppCatalogInfo) signInListed() bool {
	return i.AppKey == "google" || i.AppKey == "slack" || i.AppKey == "github"
}

// ready reports whether people can connect the app now.
func (i companyAppCatalogInfo) ready() bool {
	if !i.NeedsCompanyApp {
		return true
	}
	if i.AppKey == "" {
		return false
	}
	app, err := readMCPApp(i.AppKey)
	return err == nil && app != nil
}

// companyAppKeys are the sign-in app keys of company apps that need a company OAuth app, so Company › Apps (and
// the sign-in app tools) can set them up (adminSignInApps).
func (api *StreamingAPI) companyAppKeys() map[string]bool {
	apps, err := readCompanyApps()
	if err != nil || len(apps) == 0 {
		return nil
	}
	catalog, err := api.loadCompanyAppCatalog()
	if err != nil {
		return nil
	}
	keys := map[string]bool{}
	for _, app := range apps {
		if info, ok := catalog.info(app.Name); ok && info.NeedsCompanyApp && info.AppKey != "" {
			keys[info.AppKey] = true
		}
	}
	return keys
}

// adminCompanyApp is one row of Company › Apps / Organization › Vault › MCPs.
type adminCompanyApp struct {
	Name            string                         `json:"name"`
	NeedsCompanyApp bool                           `json:"needs_company_app"`
	AppKey          string                         `json:"app_key,omitempty"`
	Ready           bool                           `json:"ready"`
	InCatalog       bool                           `json:"in_catalog"`
	AddedBy         string                         `json:"added_by,omitempty"`
	AddedAt         string                         `json:"added_at,omitempty"`
	SignsIn         string                         `json:"signs_in,omitempty"`
	VaultKind       string                         `json:"vault_kind,omitempty"`
	VaultItem       string                         `json:"vault_item,omitempty"`
	VaultLabel      string                         `json:"vault_label,omitempty"`
	Access          string                         `json:"access,omitempty"`
	AllowedTeams    []apicontract.CompanyKeyTarget `json:"allowed_teams,omitempty"`
	AllowedUsers    []apicontract.CompanyKeyTarget `json:"allowed_users,omitempty"`
	AudienceLabel   string                         `json:"audience_label,omitempty"`
	LinkedKey       string                         `json:"linked_key,omitempty"`
	Custom          bool                           `json:"custom,omitempty"`
	URL             string                         `json:"url,omitempty"`
	Protocol        string                         `json:"protocol,omitempty"`
	Command         string                         `json:"command,omitempty"`
	Args            []string                       `json:"args,omitempty"`
	Description     string                         `json:"description,omitempty"`
}

// adminCatalogApp is one app the admin can add.
type adminCatalogApp struct {
	Name            string `json:"name"`
	NeedsCompanyApp bool   `json:"needs_company_app"`
}

type adminCompanyAppsView struct {
	Apps        []adminCompanyApp `json:"apps"`
	Catalog     []adminCatalogApp `json:"catalog"`
	RedirectURI string            `json:"redirect_uri,omitempty"`
	// Builtins are the apps every project gets without a pick (Google, Slack, GitHub, Brain).
	Builtins []adminBuiltinApp `json:"builtins"`
	// Requests are people's open asks for access to a company app (Brain or a company account).
	Requests       []adminCompanyAppRequest       `json:"requests"`
	AvailableTeams []apicontract.CompanyKeyTarget `json:"available_teams,omitempty"`
	AvailableUsers []apicontract.CompanyKeyTarget `json:"available_users,omitempty"`
	AvailableKeys  []string                       `json:"available_keys,omitempty"`
}

// adminCompanyApps lists the company's apps and the catalog apps that can be added.
func (api *StreamingAPI) adminCompanyApps() (adminCompanyAppsView, error) {
	teams, users := companyKeyTargetsForAdmin()
	teamMap := make(map[string]apicontract.CompanyKeyTarget, len(teams))
	for _, t := range teams {
		teamMap[t.ID] = t
	}
	userMap := make(map[string]apicontract.CompanyKeyTarget, len(users))
	for _, u := range users {
		userMap[u.ID] = u
	}
	out := adminCompanyAppsView{
		Apps:           []adminCompanyApp{},
		Catalog:        []adminCatalogApp{},
		AvailableTeams: teams,
		AvailableUsers: users,
		AvailableKeys:  availableCompanyKeyNames(),
	}
	apps, err := readCompanyApps()
	if err != nil {
		return out, err
	}
	catalog, err := api.loadCompanyAppCatalog()
	if err != nil {
		return out, errors.New("the app catalog could not be read")
	}
	listed := map[string]bool{}
	for _, app := range apps {
		info, ok := catalog.info(app.Name)
		listed[strings.ToLower(info.Canonical)] = ok
		ok = ok && api.companyAppConnectable(info.Canonical)
		accessMode := companyMCPAccessOrg
		if strings.ToLower(strings.TrimSpace(app.Access)) == companyMCPAccessScoped {
			accessMode = companyMCPAccessScoped
		}
		policy := companyMCPAccessPolicy{Access: accessMode, AllowedTeams: app.AllowedTeams, AllowedUsers: app.AllowedUsers}
		mapped := buildCompanyMCPAccessItem(app.Name, policy, teamMap, userMap)
		row := adminCompanyApp{
			Name: app.Name, InCatalog: ok, AddedBy: logUsernameForUserID(app.AddedBy), AddedAt: app.AddedAt,
			SignsIn: app.SignsIn, VaultKind: app.VaultKind, VaultItem: app.VaultItem, VaultLabel: app.VaultLabel,
			Access: mapped.Access, AllowedTeams: mapped.AllowedTeams, AllowedUsers: mapped.AllowedUsers,
			AudienceLabel: mapped.AudienceLabel, LinkedKey: app.LinkedKey,
			Custom: app.Custom, URL: app.URL, Protocol: app.Protocol, Command: app.Command, Args: app.Args, Description: app.Description,
		}
		if app.Custom {
			row.Ready = strings.TrimSpace(app.URL) != "" || strings.TrimSpace(app.Command) != ""
		} else if app.companyAccount() {
			row.InCatalog, row.Ready = true, app.VaultItem != "" // no personal sign-in: the Vault item is the setup
		} else if ok {
			row.NeedsCompanyApp, row.AppKey, row.Ready = info.NeedsCompanyApp, info.AppKey, info.ready()
		}
		out.Apps = append(out.Apps, row)
	}
	for name, cfg := range catalog.config.MCPServers {
		if cfg.URL == "" || listed[strings.ToLower(name)] {
			continue // only remote apps people connect with an account
		}
		info, ok := catalog.info(name)
		if !ok || info.signInListed() || !api.companyAppConnectable(name) {
			continue
		}
		out.Catalog = append(out.Catalog, adminCatalogApp{Name: name, NeedsCompanyApp: info.NeedsCompanyApp})
	}
	sort.Slice(out.Catalog, func(i, j int) bool {
		return strings.ToLower(out.Catalog[i].Name) < strings.ToLower(out.Catalog[j].Name)
	})
	out.Builtins = adminBuiltinApps()
	out.Requests = adminCompanyAppRequests()
	return out, nil
}

// companyAppConnectable: the app is in the catalog people connect from (mcp_catalog.go), so Connect can start.
func (api *StreamingAPI) companyAppConnectable(name string) bool {
	_, ok := api.mcpCatalogEntry(name)
	return ok
}

// addCompanyApp puts a catalog or custom MCP on the organization's list. It returns the canonical name.
func (api *StreamingAPI) addCompanyApp(ctx context.Context, actor, name, via string, who companyAppSignIn) (string, error) {
	refuse := func(reason, message string) (string, error) {
		log.Printf("[COMPANY_APPS] event=refused action=add name=%q actor=%s via=%s reason=%s", name, actor, via, reason)
		return "", errors.New(message)
	}
	trimmedName := strings.TrimSpace(name)
	if trimmedName == "" {
		return refuse("empty_name", "name the MCP to add")
	}
	hasCustomSpec := strings.TrimSpace(who.URL) != "" || strings.TrimSpace(who.Command) != ""
	catalog, catalogErr := api.loadCompanyAppCatalog()
	var info companyAppCatalogInfo
	var inCatalog bool
	if catalogErr == nil {
		info, inCatalog = catalog.info(trimmedName)
	}
	if inCatalog && info.signInListed() {
		return refuse("sign_in_app", "Google, Slack and GitHub are already company apps; set up their sign-in apps instead")
	}
	existingApps, _ := readCompanyApps()
	var existingCustom *companyApp
	for i := range existingApps {
		if strings.EqualFold(existingApps[i].Name, trimmedName) && existingApps[i].Custom {
			existingCustom = &existingApps[i]
			break
		}
	}
	isCustom := hasCustomSpec || (!inCatalog && existingCustom != nil)
	canonical := trimmedName
	if !isCustom {
		if catalogErr != nil {
			return refuse("catalog_unreadable", "the app catalog could not be read")
		}
		if !inCatalog || catalog.config.MCPServers[info.Canonical].URL == "" {
			return refuse("not_in_catalog", "that app is not in this server's catalog; pass url or command to add a custom MCP")
		}
		canonical = info.Canonical
	} else {
		lowerName := strings.ToLower(trimmedName)
		if lowerName == "google" || lowerName == "slack" || lowerName == "github" {
			return refuse("sign_in_app", "Google, Slack and GitHub are built-in organization apps")
		}
		if rawURL := strings.TrimSpace(who.URL); rawURL != "" {
			parsed, err := url.Parse(rawURL)
			if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
				return refuse("bad_url", "custom MCP url must be a valid http:// or https:// address")
			}
		}
	}
	entry := companyApp{Name: canonical, AddedBy: actor, AddedAt: time.Now().UTC().Format(time.RFC3339), Custom: isCustom}
	if isCustom {
		entry.URL = strings.TrimSpace(who.URL)
		entry.Protocol = strings.TrimSpace(who.Protocol)
		entry.Command = strings.TrimSpace(who.Command)
		entry.Args = who.Args
		entry.Headers = who.Headers
		entry.Env = who.Env
		entry.Description = strings.TrimSpace(who.Description)
	} else if who.SignsIn == companySignsInCompany {
		// One company account: the Vault item must be one the company Vault holds (a connection or a key).
		item, err := companyVaultItem(ctx, actor, who.VaultKind, who.VaultItem)
		if err != nil {
			return refuse("vault_item", err.Error())
		}
		entry.SignsIn, entry.VaultKind, entry.VaultItem, entry.VaultLabel = companySignsInCompany, item.Kind, item.ID, item.Label
	} else if who.SignsIn != "" && who.SignsIn != companySignsInEach {
		return refuse("bad_signs_in", `who signs in must be "each" or "company"`)
	} else if !api.companyAppConnectable(canonical) {
		return refuse("not_connectable", "people can't connect that app on this server; check its catalog entry")
	}
	hasAccessUpdate := strings.TrimSpace(who.Access) != "" || who.AllowedTeams != nil || who.AllowedUsers != nil
	if hasAccessUpdate {
		accessMode := strings.ToLower(strings.TrimSpace(who.Access))
		if accessMode == "" {
			if len(who.AllowedTeams) > 0 || len(who.AllowedUsers) > 0 {
				accessMode = companyMCPAccessScoped
			} else {
				accessMode = companyMCPAccessOrg
			}
		}
		if accessMode != companyMCPAccessOrg && accessMode != companyMCPAccessScoped {
			return refuse("bad_access", `access must be "organization" or "scoped"`)
		}
		entry.Access = accessMode
		if accessMode == companyMCPAccessScoped {
			entry.AllowedTeams = resolveCompanyKeyAllowedTeams(who.AllowedTeams)
			entry.AllowedUsers = resolveCompanyKeyAllowedUsers(who.AllowedUsers)
		}
	}
	hasLinkedKeyUpdate := who.LinkedKey != nil
	if hasLinkedKeyUpdate {
		lk, err := validateLinkedCompanyKey(*who.LinkedKey)
		if err != nil {
			return refuse("bad_linked_key", err.Error())
		}
		entry.LinkedKey = lk
	}
	companyAppsMu.Lock()
	defer companyAppsMu.Unlock()
	apps, err := readCompanyApps()
	if err != nil {
		return refuse("read_failed", err.Error())
	}
	for i, app := range apps {
		if strings.EqualFold(app.Name, canonical) {
			if who.SignsIn == "" && !hasAccessUpdate && !hasLinkedKeyUpdate && !hasCustomSpec && strings.TrimSpace(who.Description) == "" {
				log.Printf("[COMPANY_APPS] event=added name=%s actor=%s via=%s already=true", canonical, actor, via)
				return canonical, nil // no choice given: keep as is
			}
			// Already listed: update only the supplied fields (sign-in mode, audience, linked Vault key, custom spec).
			if who.SignsIn != "" && !isCustom {
				apps[i].SignsIn, apps[i].VaultKind, apps[i].VaultItem, apps[i].VaultLabel = entry.SignsIn, entry.VaultKind, entry.VaultItem, entry.VaultLabel
			}
			if hasAccessUpdate {
				apps[i].Access, apps[i].AllowedTeams, apps[i].AllowedUsers = entry.Access, entry.AllowedTeams, entry.AllowedUsers
			}
			if hasLinkedKeyUpdate {
				apps[i].LinkedKey = entry.LinkedKey
			}
			if isCustom {
				apps[i].Custom = true
				if entry.URL != "" {
					apps[i].URL = entry.URL
				}
				if entry.Protocol != "" {
					apps[i].Protocol = entry.Protocol
				}
				if entry.Command != "" {
					apps[i].Command = entry.Command
				}
				if who.Args != nil {
					apps[i].Args = entry.Args
				}
				if who.Headers != nil {
					apps[i].Headers = entry.Headers
				}
				if who.Env != nil {
					apps[i].Env = entry.Env
				}
				if entry.Description != "" {
					apps[i].Description = entry.Description
				}
			}
			if err := writeCompanyApps(apps); err != nil {
				return refuse("write_failed", "could not save the company's apps")
			}
			log.Printf("[COMPANY_APPS] event=changed name=%s actor=%s via=%s custom=%t signs_in=%s access=%s teams=%d users=%d linked_key=%q",
				canonical, actor, via, apps[i].Custom, apps[i].signsInLabel(), apps[i].Access, len(apps[i].AllowedTeams), len(apps[i].AllowedUsers), apps[i].LinkedKey)
			return canonical, nil
		}
	}
	apps = append(apps, entry)
	if err := writeCompanyApps(apps); err != nil {
		return refuse("write_failed", "could not save the company's apps")
	}
	log.Printf("[COMPANY_APPS] event=added name=%s actor=%s via=%s custom=%t signs_in=%s access=%s linked_key=%q count=%d",
		canonical, actor, via, entry.Custom, entry.signsInLabel(), entry.Access, entry.LinkedKey, len(apps))
	return canonical, nil
}

// removeCompanyApp takes an app off the list. Accounts people already connected stay.
func removeCompanyApp(actor, name, via string) (bool, error) {
	companyAppsMu.Lock()
	defer companyAppsMu.Unlock()
	apps, err := readCompanyApps()
	if err != nil {
		log.Printf("[COMPANY_APPS] event=refused action=remove name=%q actor=%s via=%s reason=read_failed", name, actor, via)
		return false, err
	}
	kept := apps[:0]
	removed := false
	for _, app := range apps {
		if strings.EqualFold(app.Name, strings.TrimSpace(name)) {
			removed = true
			continue
		}
		kept = append(kept, app)
	}
	if removed {
		if err := writeCompanyApps(kept); err != nil {
			log.Printf("[COMPANY_APPS] event=refused action=remove name=%q actor=%s via=%s reason=write_failed", name, actor, via)
			return false, errors.New("could not save the company's apps")
		}
	}
	log.Printf("[COMPANY_APPS] event=removed name=%q actor=%s via=%s existed=%t count=%d", name, actor, via, removed, len(kept))
	return removed, nil
}

// GET /api/admin/company-apps
func (api *StreamingAPI) handleListCompanyApps(w http.ResponseWriter, r *http.Request) {
	person := GetUserIDFromContext(r.Context())
	if IsLocalMode() {
		if conn, ok := companyKeysRemoteServerFor(person, ""); ok {
			status, data, err := companyKeysRemoteDo(r.Context(), person, conn, http.MethodGet, "/api/admin/company-apps", nil)
			if err == nil {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Cache-Control", "no-store")
				w.WriteHeader(status)
				_, _ = w.Write(data)
				return
			}
		}
	}
	view, err := api.adminCompanyApps()
	if err != nil {
		writeAgentProfileError(w, http.StatusInternalServerError, err.Error())
		return
	}
	view.RedirectURI = deriveOAuthRedirectURI(r)
	writeAgentProfileJSON(w, http.StatusOK, view)
}

// PUT /api/admin/company-apps/{name} adds the catalog app; DELETE removes it.
func (api *StreamingAPI) handlePutCompanyApp(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(mux.Vars(r)["name"])
	person := GetUserIDFromContext(r.Context())
	actor := sanitizeUserIDForPath(strings.TrimSpace(person))
	if IsLocalMode() {
		if conn, ok := companyKeysRemoteServerFor(person, ""); ok {
			var payload any
			if r.Method == http.MethodPut && r.ContentLength != 0 {
				var who companyAppSignIn
				if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&who) == nil {
					payload = who
				}
			}
			status, data, err := companyKeysRemoteDo(r.Context(), person, conn, r.Method, "/api/admin/company-apps/"+url.PathEscape(name), payload)
			if err != nil {
				writeAgentProfileError(w, http.StatusBadGateway, "Your company server could not be reached.")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(status)
			_, _ = w.Write(data)
			return
		}
	}
	if r.Method == http.MethodDelete {
		removed, err := removeCompanyApp(actor, name, "web")
		if err != nil {
			writeAgentProfileError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeAgentProfileJSON(w, http.StatusOK, map[string]any{"removed": removed})
		return
	}
	var who companyAppSignIn
	if r.ContentLength != 0 {
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&who) // no body: add for each person
	}
	canonical, err := api.addCompanyApp(r.Context(), actor, name, "web", who)
	if err != nil {
		writeAgentProfileError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeAgentProfileJSON(w, http.StatusOK, map[string]any{"added": canonical})
}

// companyAppsView is one person's minimize choices (owner, 8 Dec), on their account for every project.
type companyAppsView struct {
	Hidden    []string `json:"hidden,omitempty"`
	Collapsed bool     `json:"collapsed,omitempty"`
	// PanelHidden hides the "Company apps" row on the project panel (owner, 8 Dec: A + B); Connections still lists
	// the apps and the plug button still shows its dot.
	PanelHidden bool `json:"panel_hidden,omitempty"`
}

var companyAppsViewMu sync.Mutex

// changed hides or shows one app (by name) and folds or opens the section; nil keeps a choice as it is.
func (v companyAppsView) changed(name string, hidden, collapsed *bool) companyAppsView {
	name = strings.TrimSpace(name)
	if hidden != nil && name != "" && len(name) <= 200 {
		v.Hidden = slices.DeleteFunc(slices.Clone(v.Hidden), func(existing string) bool { return strings.EqualFold(existing, name) })
		if *hidden {
			v.Hidden = append(v.Hidden, name)
		}
	}
	if collapsed != nil {
		v.Collapsed = *collapsed
	}
	return v
}

func companyAppsViewPath(user string) string {
	return filepath.ToSlash(filepath.Join(workspaceref.PhysicalPath(user, "preferences"), "company_apps.json"))
}

func loadCompanyAppsView(ctx context.Context, user string) companyAppsView {
	var view companyAppsView
	if user == "" {
		return view
	}
	if raw, exists, err := readFileFromWorkspace(ctx, companyAppsViewPath(user)); err == nil && exists {
		_ = json.Unmarshal([]byte(raw), &view)
	}
	return view
}

// personCompanyApp is one company app as one person sees it in a project's Connections list.
type personCompanyApp struct {
	Name string `json:"name"`
	// State: connected | use_here (connected, not used by this project yet) | sign_in_again | connect | waiting_for_admin |
	// ask_access (Brain or a company account the person has no access to; they can ask) | asked (they asked) |
	// not_here (a company account that is theirs but this project can't use, or the Vault couldn't be checked).
	State        string `json:"state"`
	ConnectionID string `json:"connection_id,omitempty"`
	Hidden       bool   `json:"hidden,omitempty"`
	// NeedsYou: one click from the person makes the app work here (Connect, Sign in again, Use here), and they have
	// not hidden it. The project panel lists these and the plug button counts them.
	NeedsYou bool `json:"needs_you,omitempty"`
	// Opens: Connect for this app is its own setup screen in the project (Google apps, Slack as me).
	Opens string `json:"opens,omitempty"`
	// CompanyAccount: the app is one company account from the company Vault; nobody signs in.
	CompanyAccount bool `json:"company_account,omitempty"`
	// LinkedKey is an optional Organization Vault key linked automatically when the person connects this MCP (#8818).
	LinkedKey string `json:"linked_key,omitempty"`
	// connectionKind is the Vault item kind of ConnectionID, which Use here selects (built-ins and company accounts).
	connectionKind string
}

type personCompanyAppsView struct {
	Apps        []personCompanyApp `json:"apps"`
	Collapsed   bool               `json:"collapsed"`
	PanelHidden bool               `json:"panel_hidden"`
	ToConnect   int                `json:"to_connect"`
	// VaultShared is what the company Vault gives the person, for a project (company_apps_vault_shared.go). Info only:
	// it never counts toward ToConnect.
	VaultShared []companyVaultSharedItem `json:"vault_shared"`
}

// withPrefs applies a person's minimize choices and decides which apps need them.
func (v personCompanyAppsView) withPrefs(pref companyAppsView) personCompanyAppsView {
	v.Collapsed, v.PanelHidden, v.ToConnect = pref.Collapsed, pref.PanelHidden, 0
	for i := range v.Apps {
		app := &v.Apps[i]
		app.Hidden = slices.ContainsFunc(pref.Hidden, func(name string) bool { return strings.EqualFold(name, app.Name) })
		app.NeedsYou = !app.Hidden && (app.State == "connect" || app.State == "sign_in_again" || app.State == "use_here" || app.State == "ask_access")
		if app.NeedsYou {
			v.ToConnect++
		}
	}
	return v
}

// personCompanyApps decides each company app's state for the person in one project, from their Vault inventory.
func (api *StreamingAPI) personCompanyApps(ctx context.Context, person, workspace string) (personCompanyAppsView, projectVaultInventory, error) {
	started := time.Now()
	out := personCompanyAppsView{Apps: []personCompanyApp{}}
	tRead := time.Now()
	apps, err := readCompanyApps()
	readMS := time.Since(tRead).Milliseconds()
	if err != nil {
		return out, projectVaultInventory{}, err
	}
	tMac := time.Now()
	apps = api.macServerCompanyApps(ctx, person, workspace, apps)
	macServerMS := time.Since(tMac).Milliseconds()
	pref := loadCompanyAppsView(ctx, person)
	builtins := readyCompanyBuiltins()
	// Brain is per project (its Brain access); a names-only list without a project leaves it out.
	brainOn := strings.TrimSpace(workspace) != "" && companyBrainOffered(person)
	if len(apps) == 0 && len(builtins) == 0 && !brainOn {
		return out.withPrefs(pref), projectVaultInventory{}, nil
	}
	// Without a project (a Mac asking for its signed-in server's list) only the names and readiness are answered.
	var inventory projectVaultInventory
	var vaultMS int64
	if strings.TrimSpace(workspace) != "" {
		tVault := time.Now()
		inventory, err = api.projectVaultInventory(ctx, person, workspace)
		vaultMS = time.Since(tVault).Milliseconds()
		if err != nil {
			return out, inventory, err
		}
	}
	// Google, Slack and GitHub first, when their sign-in app is set (company_apps_builtin.go).
	tBuiltins := time.Now()
	for _, builtin := range builtins {
		if row, ok := builtin.row(ctx, person, workspace, inventory); ok {
			out.Apps = append(out.Apps, row)
		}
	}
	if brainOn {
		if row, ok := companyBrainRow(ctx, person, workspace); ok {
			out.Apps = append(out.Apps, row)
		}
	}
	builtinsMS := time.Since(tBuiltins).Milliseconds()
	tCatalog := time.Now()
	catalog, _ := api.loadCompanyAppCatalog()
	catalogMS := time.Since(tCatalog).Milliseconds()
	tApps := time.Now()
	var share *companyVaultShare // read once, only when a company account is listed
	for _, app := range apps {
		if companyBuiltinFor(app.Name) != nil {
			continue // an older list may name a built-in app; it is listed once, above
		}
		if !companyAppAllowedForPerson(app, person) {
			continue
		}
		if app.companyAccount() {
			if share == nil {
				got := companyVaultShareFor(ctx, person)
				share = &got
			}
			row := companyAccountRow(app, inventory, workspace != "", *share)
			if row.LinkedKey == "" {
				row.LinkedKey = app.LinkedKey
			}
			if row.LinkedKey == "" && app.VaultKind == "mcp" {
				row.LinkedKey = linkedKeyForCompanyMCP(app.VaultItem)
			}
			out.Apps = append(out.Apps, row)
			continue
		}
		if !api.companyAppConnectable(app.Name) {
			// Connect would fail (RTS, 9 Dec: Jam's server entry had no sign-in); Company › Apps tells the admin.
			logOnChange("company_apps_unconnectable|"+app.Name, "[COMPANY_APPS] event=app_skipped name=%s reason=not_connectable", app.Name)
			continue
		}
		row := personCompanyApp{Name: app.Name, LinkedKey: app.LinkedKey}
		row.State, row.ConnectionID = companyAppState(inventory, app.Name)
		if row.State == "connect" {
			if info, ok := catalog.info(app.Name); ok && !info.ready() {
				row.State = "waiting_for_admin"
			}
		}
		out.Apps = append(out.Apps, row)
	}
	out.Apps = withAccessRequests(person, out.Apps)
	appsMS := time.Since(tApps).Milliseconds()
	if totalMS := time.Since(started).Milliseconds(); totalMS >= 150 {
		log.Printf("[COMPANY_APPS] event=slow_build workspace=%q apps=%d total_ms=%d read_ms=%d mac_server_ms=%d vault_ms=%d builtins_ms=%d catalog_ms=%d apps_ms=%d",
			workspace, len(out.Apps), totalMS, readMS, macServerMS, vaultMS, builtinsMS, catalogMS, appsMS)
	}
	return out.withPrefs(pref), inventory, nil
}

// companyAppState picks the best of the person's matching Vault connections: used here and working, used here but
// signed out, working but not used here yet, or none.
func companyAppState(inventory projectVaultInventory, name string) (string, string) {
	return companyItemState(inventory, func(item projectVaultItem) bool {
		return item.Kind == "mcp" && (strings.EqualFold(item.Provider, name) || item.Provider == "" && strings.EqualFold(item.Name, name))
	})
}

// companyItemState is companyAppState for any Vault items (Google and Slack accounts too).
func companyItemState(inventory projectVaultInventory, match func(projectVaultItem) bool) (string, string) {
	rank := map[string]int{"connected": 4, "sign_in_again": 3, "use_here": 2}
	state, id := "connect", ""
	for _, group := range inventory.Vaults {
		for _, item := range group.Items {
			if !match(item) {
				continue
			}
			next := ""
			// An online project lists the person's own Vault apps unticked ("Your personal vault"), yet they join the
			// person's own chats there (RTS, 9 Dec: Jam signed in, the session used it, the panel said Not connected).
			usedHere := item.Selected || inventory.ProjectVaultMode && item.Source == "you" && item.Kind == "mcp"
			switch {
			case usedHere && item.Status == "connected":
				next = "connected"
			case usedHere:
				next = "sign_in_again"
			case item.Status == "connected" && item.CanSelect && !inventory.ProjectVaultMode:
				next = "use_here"
			default:
				continue
			}
			if rank[next] > rank[state] {
				state, id = next, item.ID
			}
		}
	}
	return state, id
}

// companyAppsWorkspace is the project a request means: its workspace_path, else (on the server, for a Mac project
// paired with a server project) the project with crew_id. Neither means no project: the list answers names only.
func companyAppsWorkspace(workspace, crewID string) (string, error) {
	workspace, crewID = strings.TrimSpace(workspace), strings.TrimSpace(crewID)
	if workspace != "" || crewID == "" || IsLocalMode() {
		return workspace, nil
	}
	if root := crewProjectRootByID(crewID); root != "" {
		return root, nil
	}
	return "", errors.New("that project was not found on this server")
}

// GET /api/company-apps?workspace_path=... (or crew_id=...): the company's apps as the signed-in person sees them in that project.
func (api *StreamingAPI) handlePersonCompanyApps(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	if claims == nil || claims.UserID == "" {
		writeUsersError(w, http.StatusUnauthorized, "sign in first")
		return
	}
	workspace, err := companyAppsWorkspace(r.URL.Query().Get("workspace_path"), r.URL.Query().Get("crew_id"))
	if err != nil {
		log.Printf("[COMPANY_APPS] event=list_refused person=%s crew=%q reason=unknown_project", logUsernameForUserID(claims.UserID), r.URL.Query().Get("crew_id"))
		writeUsersError(w, http.StatusNotFound, err.Error())
		return
	}
	if view, handled, result := api.pairedCompanyApps(r.Context(), claims.UserID, workspace); handled {
		if result != "ok" {
			writeUsersError(w, http.StatusBadGateway, "Your company server could not be reached")
			return
		}
		// The server can't see Google or Slack accounts on this Mac; they count here (company_apps_mac_builtins.go).
		view = api.withMacBuiltins(r.Context(), claims.UserID, workspace, view)
		logCompanyAppsShown(claims.UserID, workspace, "paired_server", view)
		w.Header().Set("Cache-Control", "no-store")
		writeUsersJSON(w, http.StatusOK, view)
		return
	}
	view, inventory, err := api.personCompanyApps(r.Context(), claims.UserID, workspace)
	if err == nil {
		logCompanyAppsShown(claims.UserID, workspace, "local", view)
		logCompanyAppStates(claims.UserID, workspace, view, nil)
		view.VaultShared = api.vaultSharedFor(r.Context(), claims.UserID, workspace, inventory)
	}
	if err != nil {
		log.Printf("[COMPANY_APPS] event=list_refused person=%s reason=%q", logUsernameForUserID(claims.UserID), err.Error())
		writeUsersError(w, http.StatusForbidden, err.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeUsersJSON(w, http.StatusOK, view)
}

// companyAppsForWorkspace resolves the Organization apps view for person in workspace across both
// paired Mac projects (with Mac Google/Slack builtin overlay) and server/unpaired projects.
func (api *StreamingAPI) companyAppsForWorkspace(ctx context.Context, person, workspace string) (personCompanyAppsView, error) {
	if view, handled, result := api.pairedCompanyApps(ctx, person, workspace); handled {
		if result != "ok" {
			return personCompanyAppsView{}, errors.New("Your company server could not be reached")
		}
		return api.withMacBuiltins(ctx, person, workspace, view), nil
	}
	view, _, err := api.personCompanyApps(ctx, person, workspace)
	return view, err
}

// logCompanyAppsShown records, when it changes, what the person's project panel and Connections show: how many company
// apps, how many need them (the plug button's dot), and whether they hid the panel row.
func logCompanyAppsShown(person, workspace, source string, view personCompanyAppsView) {
	// Each app's state is listed too: a row stuck on Not connected must be answerable from this line (RTS, 9 Dec).
	states := make([]string, 0, len(view.Apps))
	for _, app := range view.Apps {
		states = append(states, app.Name+":"+app.State)
	}
	logOnChange("company_apps_shown|"+person+"|"+workspace, "[COMPANY_APPS] event=shown person=%s workspace=%q project_id=%s source=%s apps=%d to_connect=%d panel_row=%t states=%s", logUsernameForUserID(person), workspace, crewProjectIDOfRoot(workspace), source, len(view.Apps), view.ToConnect, view.ToConnect > 0 && !view.PanelHidden, strings.Join(states, ","))
}

// POST /api/company-apps/view {name?, hidden?, collapsed?}: the person's own minimize choices.
func (api *StreamingAPI) handleCompanyAppsView(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	if claims == nil || claims.UserID == "" {
		writeUsersError(w, http.StatusUnauthorized, "sign in first")
		return
	}
	var body struct {
		Name        string `json:"name"`
		Hidden      *bool  `json:"hidden"`
		Collapsed   *bool  `json:"collapsed"`
		PanelHidden *bool  `json:"panel_hidden"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		writeUsersError(w, http.StatusBadRequest, "invalid request")
		return
	}
	name := strings.TrimSpace(body.Name)
	if !(body.Hidden != nil && name != "" && len(name) <= 200) && body.Collapsed == nil && body.PanelHidden == nil {
		writeUsersError(w, http.StatusBadRequest, "invalid request")
		return
	}
	companyAppsViewMu.Lock()
	defer companyAppsViewMu.Unlock()
	view := loadCompanyAppsView(r.Context(), claims.UserID).changed(name, body.Hidden, body.Collapsed)
	if body.PanelHidden != nil {
		view.PanelHidden = *body.PanelHidden
	}
	raw, _ := json.Marshal(view)
	if err := writeRawFileToWorkspace(r.Context(), companyAppsViewPath(claims.UserID), string(raw)); err != nil {
		writeUsersError(w, http.StatusInternalServerError, "could not save")
		return
	}
	log.Printf("[COMPANY_APPS] event=view_saved person=%s hidden=%d collapsed=%t panel_hidden=%t", logUsernameForUserID(claims.UserID), len(view.Hidden), view.Collapsed, view.PanelHidden)
	writeUsersJSON(w, http.StatusOK, view)
}

// POST /api/company-apps/connect {workspace_path, name}: the one-click Connect. The server decides what it does from
// the person's current state: start the app's own sign-in into their own Vault and use it in this project, use an
// account they already connected, or sign an account in again.
func (api *StreamingAPI) handleConnectCompanyApp(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	if claims == nil || claims.UserID == "" {
		writeUsersError(w, http.StatusUnauthorized, "sign in first")
		return
	}
	var body struct {
		WorkspacePath string `json:"workspace_path"`
		CrewID        string `json:"crew_id"`
		Name          string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil || strings.TrimSpace(body.Name) == "" {
		writeUsersError(w, http.StatusBadRequest, "invalid request")
		return
	}
	person := claims.UserID
	who := logUsernameForUserID(person)
	refuse := func(status int, reason, message string) {
		log.Printf("[COMPANY_APPS] event=connect_refused name=%q person=%s workspace=%q crew=%q reason=%s", body.Name, who, body.WorkspacePath, body.CrewID, reason)
		writeUsersError(w, status, message)
	}
	workspace, err := companyAppsWorkspace(body.WorkspacePath, body.CrewID)
	if err != nil {
		refuse(http.StatusNotFound, "unknown_project", err.Error())
		return
	}
	if strings.TrimSpace(workspace) == "" {
		refuse(http.StatusBadRequest, "no_project", "Open a project first, then connect the app there.")
		return
	}
	body.WorkspacePath = workspace
	// Google or Slack already on this Mac: use it here on the Mac instead of a new sign-in on the server.
	if api.connectMacBuiltin(w, r, person, workspace, body.Name) {
		return
	}
	if api.forwardCompanyAppConnect(w, r.Context(), person, workspace, body.Name) {
		return
	}
	view, inventory, err := api.personCompanyApps(r.Context(), person, body.WorkspacePath)
	if err != nil {
		refuse(http.StatusForbidden, "no_project_access", err.Error())
		return
	}
	var app *personCompanyApp
	for i := range view.Apps {
		if strings.EqualFold(view.Apps[i].Name, body.Name) {
			app = &view.Apps[i]
		}
	}
	if app == nil {
		refuse(http.StatusNotFound, "not_a_company_app", "that app is not one of your company's apps")
		return
	}
	// Asking for access, Brain and company accounts need no Vault of the person's own (company_apps_shared.go).
	if app.State == "ask_access" || app.State == "asked" || app.Name == companyBrainName || app.CompanyAccount {
		api.connectCompanyShared(w, r, person, body.WorkspacePath, *app)
		return
	}
	if !personVaultActive(person) {
		refuse(http.StatusForbidden, "no_vault", "Your account cannot keep its own connections. Ask an administrator for access.")
		return
	}
	if companyAppIsGitHub(app.Name) {
		api.connectCompanyGitHub(w, r, person, body.WorkspacePath, *app)
		return
	}
	if builtin := companyBuiltinFor(app.Name); builtin != nil {
		api.connectCompanyBuiltin(w, r, person, body.WorkspacePath, *builtin, *app)
		return
	}
	ctx := context.WithValue(r.Context(), vaultScreenRedirectKey{}, deriveOAuthRedirectURI(r))
	reply := map[string]any{"name": app.Name}
	signInStarted := false
	switch app.State {
	case "connected":
		reply["connected"] = true
	case "waiting_for_admin":
		refuse(http.StatusConflict, "needs_company_app", "Your admin hasn't set up "+app.Name+" yet.")
		return
	case "use_here":
		if _, err := api.selectProjectVaultItem(ctx, person, body.WorkspacePath, "mcp", app.ConnectionID, true); err != nil {
			refuse(http.StatusBadRequest, "select_failed", err.Error())
			return
		}
		reply["connected"] = true
	case "sign_in_again", "connect":
		args := map[string]any{"_screen": true}
		if app.State == "sign_in_again" {
			args["operation"], args["connection_id"] = "sign_in", app.ConnectionID
		} else {
			args["operation"], args["provider"], args["label"] = "connect", app.Name, app.Name
		}
		result, err := api.myVaultsOperation(ctx, person, args)
		if err != nil {
			refuse(http.StatusBadRequest, "connect_failed", err.Error())
			return
		}
		var started companyAppConnectStart
		_ = json.Unmarshal([]byte(result), &started)
		if started.ConnectionID != "" && app.State == "connect" && !inventory.ProjectVaultMode {
			// Use the new account in this project now; its tools arrive when sign-in finishes.
			if _, err := api.selectProjectVaultItem(ctx, person, body.WorkspacePath, "mcp", started.ConnectionID, true); err != nil {
				log.Printf("[COMPANY_APPS] event=connect_select_failed name=%s person=%s connection_id=%s reason=%q", app.Name, who, started.ConnectionID, err.Error())
			}
		}
		signInStarted = started.AuthURL != ""
		reply["connection_id"], reply["auth_url"], reply["connected"], reply["message"] = started.ConnectionID, started.AuthURL, started.Connected, started.Message
		if started.Setup != nil {
			reply["setup"] = started.Setup
		}
	}
	if linked := api.attachLinkedVaultKey(ctx, person, body.WorkspacePath, app.LinkedKey, app.Name); linked != "" {
		reply["linked_key"] = linked
	}
	log.Printf("[COMPANY_APPS] event=connect name=%s person=%s workspace=%q from_state=%s sign_in_started=%t project_vault=%t linked_key=%q", app.Name, who, body.WorkspacePath, app.State, signInStarted, inventory.ProjectVaultMode, app.LinkedKey)
	publishCrewPanelForPerson(person)
	w.Header().Set("Cache-Control", "no-store")
	writeUsersJSON(w, http.StatusOK, reply)
}

// attachLinkedVaultKey selects an MCP's linked Organization Vault key in the project when the person
// installs/connects the MCP, strictly respecting the key's own Organization/Team/User access policy (#8818).
func (api *StreamingAPI) attachLinkedVaultKey(ctx context.Context, person, workspace, keyName, mcpName string) string {
	key := strings.TrimSpace(keyName)
	if key == "" || strings.TrimSpace(workspace) == "" {
		return ""
	}
	if !companyKeyAllowedForPerson(key, person) {
		log.Printf("[VAULT_MCP] event=linked_key_skipped mcp=%q key=%s person=%s workspace=%q reason=not_authorized", mcpName, key, logUsernameForUserID(person), workspace)
		return ""
	}
	if _, err := api.selectProjectVaultItem(ctx, person, workspace, "shared_secret", key, true); err != nil {
		log.Printf("[VAULT_MCP] event=linked_key_failed mcp=%q key=%s person=%s workspace=%q reason=%q", mcpName, key, logUsernameForUserID(person), workspace, err.Error())
		return ""
	}
	log.Printf("[VAULT_MCP] event=linked_key_attached mcp=%q key=%s person=%s workspace=%q", mcpName, key, logUsernameForUserID(person), workspace)
	return key
}

// companyAppConnectStart is the part of a connect/sign_in result the one-click Connect passes on.
type companyAppConnectStart struct {
	ConnectionID string          `json:"connection_id"`
	AuthURL      string          `json:"auth_url"`
	Connected    bool            `json:"connected"`
	Message      string          `json:"message"`
	Setup        json.RawMessage `json:"setup,omitempty"`
}
