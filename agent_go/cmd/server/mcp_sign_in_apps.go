package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/mcpagent/mcpclient"
	"github.com/manishiitg/mcpagent/oauth"
)

// Sign-in apps (docs/design/code_private_mcp.md, "Sign-in apps"). Providers
// without automatic app registration (Google, GitHub, Slack, ...) need an
// OAuth app. An admin sets one up per provider once for the deployment; every
// person's Connect then goes straight to the provider's consent screen and
// signs in as themselves. The app only identifies this server to the provider.
//
// The app (client ID and secret) is kept in one sealed file under the tokens
// root (the credential sealer covers it, bound to its path); a personal
// server records only the app's key and reads the app when it connects or
// refreshes, so rotating the app reaches everyone. A client a person enters
// for their own app always wins.

var mcpAppKeyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)

// mcpAppKeyFor groups catalog servers that share one provider app: every
// Google server uses the same OAuth app, as do a provider's other servers.
// Anything else is its own app, named after the catalog entry.
func mcpAppKeyFor(catalogName string, cfg *oauth.OAuthConfig) string {
	if cfg != nil {
		// The parsed host, never a substring: "notslack.com" is not Slack.
		if u, err := url.Parse(cfg.AuthURL); err == nil && u.Scheme == "https" {
			host := strings.ToLower(u.Hostname())
			switch {
			case host == "accounts.google.com":
				return "google"
			case host == "github.com" && strings.HasPrefix(u.Path, "/login/oauth"):
				return "github"
			case host == "slack.com" || strings.HasSuffix(host, ".slack.com"):
				return "slack"
			}
		}
	}
	key := strings.Trim(mcpCatalogNameCleaner.ReplaceAllString(strings.ToLower(catalogName), "_"), "_")
	if len(key) > 40 {
		key = key[:40]
	}
	return key
}

var mcpAppLabels = map[string]string{"google": "Google", "github": "GitHub", "slack": "Slack"}

// mcpAppFocusKeys are the providers whose sign-in app an admin manages on the Sign-in apps card
// and with `set-mcp-app`. Google and Slack have no automatic app registration.
// The deployment's Google
// app is the OAuth client people sign in through to connect their own Google accounts (Gmail,
// Drive, Calendar, Docs, Sheets, Slides, used through the server-side gog tool; see
// docs/design/google_accounts_gog.md). Slack uses its confidential user OAuth
// endpoints through an internal or Marketplace app. GitHub is the OAuth App people sign in through
// to connect their own GitHub account for Git work (github_vault_oauth.go); it serves no
// MCP server, so it is always listed (mcpAppStandaloneKeys).
var mcpAppFocusKeys = map[string]bool{"google": true, "slack": true, "github": true}

// mcpAppStandaloneKeys are sign-in apps used outside the MCP catalog, listed even when no catalog
// server needs them.
var mcpAppStandaloneKeys = []string{"github"}

// mcpApp is what an admin stores for one provider.
type mcpApp struct {
	ProjectID    string `json:"project_id,omitempty"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	UpdatedAt    string `json:"updated_at,omitempty"`
	UpdatedBy    string `json:"updated_by,omitempty"`
}

func mcpAppFile(key string) (string, error) {
	if !mcpAppKeyPattern.MatchString(key) {
		return "", fmt.Errorf("invalid app name")
	}
	return filepath.Join(mcpagentTokensRoot(), platformMCPTokenUserID, "apps", key+".json"), nil
}

// readMCPApp returns the deployment's app for a provider, or nil when none
// has been set up.
func readMCPApp(key string) (*mcpApp, error) {
	path, err := mcpAppFile(key)
	if err != nil {
		return nil, err
	}
	data, err := oauth.ReadTokenFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read sign-in app: %w", err)
	}
	var app mcpApp
	if err := json.Unmarshal(data, &app); err != nil || app.ClientID == "" {
		return nil, fmt.Errorf("unreadable sign-in app")
	}
	return &app, nil
}

// writeMCPApp seals the app for its own path and replaces the file
// atomically (temp file in the same folder, then rename), so a read during a
// save sees the old app or the new one, never a torn file.
func writeMCPApp(key string, app mcpApp) error {
	path, err := mcpAppFile(key)
	if err != nil {
		return err
	}
	data, err := json.Marshal(app)
	if err != nil {
		return err
	}
	sealed, err := (platformClientSealer{}).Seal(path, data)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".app-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // gone after the rename; cleans up on failure
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(sealed); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// mcpAppKeyIndex maps each catalog server to its sign-in app key, leaving out
// a server whose key is shared with another server that signs in at a
// different token URL (two catalog names can clean to one key): one app's
// secret must never go to another provider's token endpoint.
func mcpAppKeyIndex(servers map[string]mcpclient.MCPServerConfig) map[string]string {
	tokenURLs := map[string]map[string]bool{}
	keys := map[string]string{}
	for name, cfg := range servers {
		if cfg.OAuth == nil {
			continue
		}
		key := mcpAppKeyFor(name, cfg.OAuth)
		keys[name] = key
		if tokenURLs[key] == nil {
			tokenURLs[key] = map[string]bool{}
		}
		tokenURLs[key][cfg.OAuth.TokenURL] = true
	}
	for name, key := range keys {
		if len(tokenURLs[key]) > 1 {
			keys[name] = ""
		}
	}
	return keys
}

// mcpAppGroup is one provider's servers as the admin card lists them.
type mcpAppGroup struct {
	Key        string   `json:"key"`
	Label      string   `json:"label"`
	Servers    []string `json:"servers"`
	Scopes     []string `json:"scopes,omitempty"`
	Configured bool     `json:"configured"`
	ClientID   string   `json:"client_id,omitempty"`
	UpdatedAt  string   `json:"updated_at,omitempty"`
	// Required: the provider has no dynamic registration, so people cannot
	// connect without an app (their own or this one).
	Required bool `json:"required"`
	// SetDuringDeploy: the operator stored it with `set-mcp-app` (no person
	// saved it), shown as "Set during deployment" on Company › Sign-in apps.
	SetDuringDeploy bool `json:"set_during_deploy,omitempty"`
	// Manifest is a ready app manifest (YAML) for providers that take one (Slack, slack_app_manifest.go).
	Manifest string `json:"manifest,omitempty"`
}

// mcpAppGroups lists the providers of the catalog's remote sign-in servers
// that need an app, and whether the deployment has set one up.
func (api *StreamingAPI) mcpAppGroups() []mcpAppGroup {
	catalog, err := mcpclient.LoadMergedConfig(api.mcpConfigPath, api.logger)
	if err != nil {
		return nil
	}
	return mcpAppGroupsFor(catalog.MCPServers)
}

// mcpAppGroupsFor groups a catalog's sign-in servers by the app they need and
// marks which of those apps the deployment has set up.
func mcpAppGroupsFor(servers map[string]mcpclient.MCPServerConfig) []mcpAppGroup {
	return mcpAppGroupsForKeys(servers, nil)
}

// mcpAppGroupsForKeys also lists the providers in extra: company apps that need a company OAuth app (company_apps.go).
func mcpAppGroupsForKeys(servers map[string]mcpclient.MCPServerConfig, extra map[string]bool) []mcpAppGroup {
	byKey := map[string]*mcpAppGroup{}
	keys := mcpAppKeyIndex(servers)
	for name, cfg := range servers {
		if cfg.OAuth == nil || cfg.URL == "" || len(cfg.Headers) > 0 {
			continue
		}
		if cfg.OAuth.ClientID != "" || cfg.OAuth.RegistrationEndpoint != "" && !(extra[keys[name]] && requiresRegisteredMCPClientSecret(name)) {
			continue // registers itself, or carries its own app (a company app that needs a hand-made client still counts)
		}
		key := keys[name]
		if key == "" {
			continue // its key is shared with a server that signs in elsewhere
		}
		if !mcpAppFocusKeys[key] && !extra[key] {
			continue // no sign-in app card for this provider (see mcpAppFocusKeys) and not a company app
		}
		group := byKey[key]
		if group == nil {
			label := mcpAppLabels[key]
			if label == "" {
				label = name
			}
			group = &mcpAppGroup{Key: key, Label: label, Required: true}
			byKey[key] = group
		}
		group.Servers = append(group.Servers, name)
		for _, scope := range cfg.OAuth.Scopes {
			found := false
			for _, existing := range group.Scopes {
				if existing == scope {
					found = true
					break
				}
			}
			if !found {
				group.Scopes = append(group.Scopes, scope)
			}
		}
	}
	for _, key := range mcpAppStandaloneKeys {
		if byKey[key] == nil && mcpAppFocusKeys[key] {
			byKey[key] = &mcpAppGroup{Key: key, Label: mcpAppLabels[key], Required: true, Servers: []string{}}
		}
	}
	out := make([]mcpAppGroup, 0, len(byKey))
	for _, group := range byKey {
		sort.Strings(group.Servers)
		sort.Strings(group.Scopes)
		fillMCPAppGroupState(group)
		out = append(out, *group)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	return out
}

// fillMCPAppGroupState marks whether the deployment has stored this provider's app, and by whom.
func fillMCPAppGroupState(group *mcpAppGroup) {
	if app, err := readMCPApp(group.Key); err == nil && app != nil {
		group.Configured, group.ClientID, group.UpdatedAt = true, app.ClientID, app.UpdatedAt
		group.SetDuringDeploy = app.UpdatedBy == mcpAppOperator
	}
}

// mcpAppOperator is UpdatedBy for an app the operator stored from the server shell (set-mcp-app).
const mcpAppOperator = "operator"

// adminSignInApps is the list Company › Sign-in apps and the sign-in app tools show an administrator (#6306): the
// catalog's apps, plus the Google app even when no Google server is in the catalog, because people's own Google
// accounts (Gmail, Drive, Calendar, Docs, Sheets, Slides through gog) sign in through it (gmail_google_app_routes.go).
// It is only this list: whether Google sign-in is ready elsewhere (signInAppReady) still follows the catalog.
// Company apps that need a company OAuth app (#6340) are listed too, so Company › Apps can set them up.
func (api *StreamingAPI) adminSignInApps() []mcpAppGroup {
	catalog, err := mcpclient.LoadMergedConfig(api.mcpConfigPath, api.logger)
	if err != nil {
		return withGoogleAccountsApp(nil)
	}
	return withGoogleAccountsApp(mcpAppGroupsForKeys(catalog.MCPServers, api.companyAppKeys()))
}

func withGoogleAccountsApp(groups []mcpAppGroup) []mcpAppGroup {
	if !mcpAppFocusKeys["google"] {
		return groups
	}
	for _, group := range groups {
		if group.Key == "google" {
			return groups
		}
	}
	google := mcpAppGroup{Key: "google", Label: mcpAppLabels["google"], Required: true, Servers: []string{}}
	fillMCPAppGroupState(&google)
	groups = append(groups, google)
	sort.Slice(groups, func(i, j int) bool { return groups[i].Label < groups[j].Label })
	return groups
}

// GET /api/admin/mcp-apps: the providers that need a sign-in app, whether one
// is set up, and the callback URL to register on it. Never the secret.
func (api *StreamingAPI) handleListMCPApps(w http.ResponseWriter, r *http.Request) {
	person := GetUserIDFromContext(r.Context())
	if IsLocalMode() {
		if conn, ok := companyKeysRemoteServerFor(person, ""); ok {
			status, data, err := companyKeysRemoteDo(r.Context(), person, conn, http.MethodGet, "/api/admin/mcp-apps", nil)
			if err == nil {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Cache-Control", "no-store")
				w.WriteHeader(status)
				_, _ = w.Write(data)
				return
			}
		}
	}
	writeAgentProfileJSON(w, http.StatusOK, map[string]interface{}{
		"apps":         withSlackAppManifest(api.adminSignInApps(), deriveOAuthRedirectURI(r)),
		"redirect_uri": deriveOAuthRedirectURI(r),
	})
}

// PUT /api/admin/mcp-apps/{key} {client_id, client_secret}; DELETE removes it.
func (api *StreamingAPI) handlePutMCPApp(w http.ResponseWriter, r *http.Request) {
	key := strings.ToLower(strings.TrimSpace(mux.Vars(r)["key"]))
	person := GetUserIDFromContext(r.Context())
	actor := sanitizeUserIDForPath(strings.TrimSpace(person))
	if IsLocalMode() {
		if conn, ok := companyKeysRemoteServerFor(person, ""); ok {
			var payload any
			if r.Method == http.MethodPut && r.ContentLength != 0 {
				var body map[string]any
				if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body) == nil {
					payload = body
				}
			}
			status, data, err := companyKeysRemoteDo(r.Context(), person, conn, r.Method, "/api/admin/mcp-apps/"+url.PathEscape(key), payload)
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
	refuse := func(status int, reason, message string) {
		log.Printf("[SIGN_IN_APPS] event=refused key=%q actor=%s method=%s reason=%s", key, actor, r.Method, reason)
		writeAgentProfileError(w, status, message)
	}
	known := false
	for _, group := range api.adminSignInApps() {
		if group.Key == key {
			known = true
		}
	}
	// Removing is allowed for any valid key, so a stored app can always be
	// cleared even after its provider leaves the catalog.
	if !known && r.Method != http.MethodDelete {
		refuse(http.StatusNotFound, "unknown_provider", "no sign-in app is needed for that provider")
		return
	}
	previous, _ := readMCPApp(key)
	if r.Method == http.MethodDelete {
		path, err := mcpAppFile(key)
		if err != nil {
			refuse(http.StatusBadRequest, "invalid_key", err.Error())
			return
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			refuse(http.StatusInternalServerError, "remove_failed", err.Error())
			return
		}
		api.closePersonalConnectionsForApp(key)
		log.Printf("[SIGN_IN_APPS] event=removed key=%s actor=%s existed=%t", key, actor, previous != nil)
		writeAgentProfileJSON(w, http.StatusOK, map[string]interface{}{"removed": key})
		return
	}
	var body struct {
		ProjectID    string `json:"project_id,omitempty"`
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&body); err != nil {
		refuse(http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	app := mcpApp{ProjectID: strings.TrimSpace(body.ProjectID), ClientID: strings.TrimSpace(body.ClientID), ClientSecret: strings.TrimSpace(body.ClientSecret),
		UpdatedAt: time.Now().UTC().Format(time.RFC3339), UpdatedBy: actor}
	if app.ClientID == "" || len(app.ClientID) > 300 || strings.ContainsAny(app.ClientID, " \r\n\t") {
		refuse(http.StatusBadRequest, "invalid_client_id", "enter the app's client ID")
		return
	}
	if app.ClientSecret == "" || len(app.ClientSecret) > 300 {
		refuse(http.StatusBadRequest, "invalid_client_secret", "enter the app's client secret")
		return
	}
	if err := writeMCPApp(key, app); err != nil {
		refuse(http.StatusInternalServerError, "write_failed", err.Error())
		return
	}
	// A rotated app reaches everyone: pooled connections reconnect with it.
	api.closePersonalConnectionsForApp(key)
	// client_changed: a different app (not a rotated secret) signs Google connections out at their next use.
	log.Printf("[SIGN_IN_APPS] event=saved key=%s actor=%s had_app=%t client_changed=%t", key, actor, previous != nil, previous != nil && previous.ClientID != app.ClientID)
	writeAgentProfileJSON(w, http.StatusOK, map[string]interface{}{"saved": key, "client_id": app.ClientID})
}

// closePersonalConnectionsForApp drops the pooled connections of every
// personal server that uses the app, so they reconnect with the current one.
func (api *StreamingAPI) closePersonalConnectionsForApp(key string) {
	root, err := mcpConnectionsRoot()
	if err != nil {
		return
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		var servers []placeMCPServer
		if readPlaceMCPJSON(filepath.Join(root, entry.Name(), "servers.json"), &servers) != nil {
			continue
		}
		for _, server := range servers {
			if server.AppKey == key {
				mcpclient.GetSessionRegistry().CloseSessionServer("global", "u"+entry.Name()+"__"+server.Name)
			}
		}
	}
}

// mcpAppKeyOf is a catalog server's sign-in app key, or "" when it has none
// or its key is shared with a server at another token URL.
func (api *StreamingAPI) mcpAppKeyOf(catalogName string) string {
	catalog, err := mcpclient.LoadMergedConfig(api.mcpConfigPath, api.logger)
	if err != nil {
		return ""
	}
	return mcpAppKeyIndex(catalog.MCPServers)[catalogName]
}
