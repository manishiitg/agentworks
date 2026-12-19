package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/livefeed"
	"github.com/manishiitg/mcpagent/mcpclient"
	"github.com/manishiitg/mcpagent/netguard"
	"github.com/manishiitg/mcpagent/oauth"
	"golang.org/x/oauth2"
)

// These records contain provider registration metadata, not group permissions.
// Both metadata and tokens use the platform's existing sealed credential store.
type vaultOAuthConnection struct {
	ID, Provider, OAuthServer, OAuthCredentialID, UpstreamURL, Label, Status string
	// VaultID is the person-owned vault the connection belongs to (PLAT-507); empty for a platform connection.
	VaultID string
}

// "c1" is the starter connection older Vault installs added by themselves; it stays removable from the screen.
var vaultConnectionID = regexp.MustCompile(`^(c-[a-f0-9]{8,32}|c1)$`)
var vaultOAuthGenerations sync.Map         // connection ID -> uint64; accessed under its OAuth mutex
func vaultCredentialName(id string) string { return "vault_" + id }
func vaultCredentialConfigPath(id string) string {
	return getUserTokenFilePath(platformMCPTokenUserID, vaultCredentialName(id)+".connection")
}

func vaultServiceRequest(ctx context.Context, actor, method, path string, payload []byte) ([]byte, error) {
	return vaultServiceRequestAs(ctx, actor, false, method, path, payload)
}

// vaultPersonRequest is a call on behalf of a person the platform already authenticated: the vault routes act only for
// that person and check the vault's owners (PLAT-507).
func vaultPersonRequest(ctx context.Context, person, method, path string, payload []byte) ([]byte, error) {
	return vaultServiceRequestAs(ctx, person, true, method, path, payload)
}

func vaultServiceRequestAs(ctx context.Context, actor string, platformUser bool, method, path string, payload []byte) ([]byte, error) {
	status := 0
	defer logSlowVaultRequest(ctx, "service", time.Now(), &status)
	call := vaultServiceCall{Method: method, Path: path, Body: payload, Actor: actor, Timeout: 90 * time.Second, Limit: 2 * 1024 * 1024, Changes: method != http.MethodGet && method != http.MethodHead}
	if platformUser {
		call.Headers = map[string]string{"X-Vault-Platform-User": "1"}
	}
	var body []byte
	var err error
	status, body, err = call.do(ctx)
	switch {
	case errors.Is(err, errVaultServiceNotConfigured), errors.Is(err, errVaultServiceUnavailable):
		return nil, err
	case err != nil:
		return nil, errors.New("invalid Vault response")
	}
	if status < 200 || status >= 300 {
		// The Vault service's own refusal text (for example "only an owner of this vault can do that") helps the caller.
		var refusal struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(body, &refusal) == nil && strings.TrimSpace(refusal.Error) != "" && len(refusal.Error) <= 2000 {
			return nil, fmt.Errorf("Vault operation failed (%d): %s", status, strings.TrimSpace(refusal.Error))
		}
		return nil, fmt.Errorf("Vault operation failed (%d)", status)
	}
	if call.Changes {
		markSecretStateChanged()
	}
	return body, nil
}
func vaultSavedConnection(ctx context.Context, id string) (vaultOAuthConnection, error) {
	var c vaultOAuthConnection
	if !vaultConnectionID.MatchString(id) {
		return c, errors.New("invalid connection ID")
	}
	data, err := vaultServiceRequest(ctx, "", http.MethodGet, "/api/admin/connectors/"+id, nil)
	if err != nil {
		return c, err
	}
	if json.Unmarshal(data, &c) != nil || c.ID != id {
		return c, errors.New("OAuth connection unavailable")
	}
	return c, nil
}
func vaultConnection(ctx context.Context, id string) (vaultOAuthConnection, error) {
	c, err := vaultSavedConnection(ctx, id)
	if err != nil {
		return c, err
	}
	if c.OAuthCredentialID != id || c.OAuthServer == "" {
		return c, errors.New("connection does not use OAuth")
	}
	return c, nil
}
func (api *StreamingAPI) vaultOAuthTemplate(ctx context.Context, id, name, resource string) (mcpclient.MCPServerConfig, error) {
	c, err := vaultConnection(ctx, id)
	if err != nil {
		return mcpclient.MCPServerConfig{}, err
	}
	if isCustomVaultOAuthServer(c.OAuthServer) {
		if name != c.OAuthServer || (resource != "" && resource != c.UpstreamURL) {
			return mcpclient.MCPServerConfig{}, errors.New("connection does not match the configured OAuth provider")
		}
		return customVaultOAuthTemplate(ctx, id, c.UpstreamURL)
	}
	config, err := mcpclient.LoadMergedConfig(api.mcpConfigPath, api.logger)
	if err != nil {
		return mcpclient.MCPServerConfig{}, err
	}
	canonical, cfg, err := config.ResolveServer(c.OAuthServer)
	if err != nil || cfg.OAuth == nil || canonical != name || cfg.URL != c.UpstreamURL || (resource != "" && cfg.URL != resource) {
		return mcpclient.MCPServerConfig{}, errors.New("connection does not match the configured OAuth provider")
	}
	copied := *cfg.OAuth
	copied.ExtraAuthParams = defaultOAuthExtraParams(copied.AuthURL, copied.ExtraAuthParams)
	cfg.OAuth = &copied
	cfg.OAuth.TokenFile = getUserTokenFilePath(platformMCPTokenUserID, vaultCredentialName(id))
	return cfg, nil
}

// defaultOAuthExtraParams merges provider-required authorization query defaults
// (such as Dropbox's token_access_type=offline so it issues a refresh token
// instead of a 4-hour access-only token) without overwriting caller-set keys.
func defaultOAuthExtraParams(authURL string, existing map[string]string) map[string]string {
	var out map[string]string
	if len(existing) > 0 {
		out = make(map[string]string, len(existing)+1)
		for k, v := range existing {
			out[k] = v
		}
	}
	if u, err := url.Parse(strings.TrimSpace(authURL)); err == nil && strings.EqualFold(u.Scheme, "https") {
		host := strings.ToLower(u.Hostname())
		if host == "dropbox.com" || host == "www.dropbox.com" {
			if out == nil {
				out = make(map[string]string, 1)
			}
			if strings.TrimSpace(out["token_access_type"]) == "" {
				out["token_access_type"] = "offline"
			}
		}
	}
	return out
}

func (api *StreamingAPI) vaultOAuthConfig(ctx context.Context, id, name, resource string) (mcpclient.MCPServerConfig, error) {
	cfg, err := api.vaultOAuthTemplate(ctx, id, name, resource)
	if err != nil {
		return cfg, err
	}
	return vaultSavedOAuthConfig(id, cfg)
}

// vaultSavedOAuthConfig reads the connection's saved sign-in onto cfg. A
// token refresh calls it again once it holds the connection's lock, so a
// sign-out or new sign-in that finished while it waited is what it uses.
func vaultSavedOAuthConfig(id string, cfg mcpclient.MCPServerConfig) (mcpclient.MCPServerConfig, error) {
	data, err := oauth.ReadTokenFile(vaultCredentialConfigPath(id))
	if err != nil {
		return cfg, errors.New("sign in to this connection first")
	}
	var saved oauth.OAuthConfig
	if json.Unmarshal(data, &saved) != nil || saved.AuthURL != cfg.OAuth.AuthURL || saved.TokenURL != cfg.OAuth.TokenURL || saved.Resource != cfg.OAuth.Resource {
		return cfg, errors.New("connection OAuth configuration changed; sign in again")
	}
	// Ignore saved paths: the live connector ID owns all file locations.
	saved.TokenFile = cfg.OAuth.TokenFile
	saved.ClientSecretFile = ""
	saved.PublicOnly = cfg.OAuth.PublicOnly
	// Merge catalog/provider default extra auth params (e.g. Dropbox offline refresh)
	// so existing saved connections pick up refresh params on reconnect.
	mergedExtra := defaultOAuthExtraParams(saved.AuthURL, cfg.OAuth.ExtraAuthParams)
	if len(saved.ExtraAuthParams) > 0 {
		if mergedExtra == nil {
			mergedExtra = make(map[string]string, len(saved.ExtraAuthParams))
		}
		for k, v := range saved.ExtraAuthParams {
			mergedExtra[k] = v
		}
	}
	saved.ExtraAuthParams = mergedExtra
	cfg.OAuth = &saved
	return cfg, nil
}

// Status exposes a plain category, never a provider response containing credentials.
func vaultOAuthSignInProblem(id string, setup bool, err error) string {
	code, detail := "refresh_unavailable", "the saved account could not be refreshed. Try again or reconnect it in Vault."
	oauthCode, httpStatus := "", 0
	var retrieveErr *oauth2.RetrieveError
	if err != nil && errors.As(err, &retrieveErr) {
		oauthCode = strings.ToLower(strings.TrimSpace(retrieveErr.ErrorCode))
		if retrieveErr.Response != nil {
			httpStatus = retrieveErr.Response.StatusCode
		}
	}
	if setup {
		code, detail = "saved_setup_unavailable", "the saved sign-in setup is unavailable. Connect the account in Vault."
		if err != nil && strings.Contains(err.Error(), "configuration changed") {
			code, detail = "configuration_changed", "the saved sign-in setup no longer matches this connection. Reconnect the account in Vault."
		}
	} else if err != nil {
		lower := strings.ToLower(err.Error())
		if oauthCode == "invalid_grant" || oauthCode == "invalid_client" || oauthCode == "unauthorized_client" ||
			strings.Contains(lower, "invalid_grant") ||
			strings.Contains(lower, "did not issue a refresh token") {
			code, detail = "refresh_rejected", "the saved sign-in expired or was revoked. Reconnect the account in Vault."
		}
	}
	if oauthCode != "" || httpStatus != 0 {
		log.Printf("[VAULT_OAUTH_STATUS] connection=%s authenticated=false reason=%s oauth_error=%s http_status=%d", id, code, oauthCode, httpStatus)
	} else {
		log.Printf("[VAULT_OAUTH_STATUS] connection=%s authenticated=false reason=%s", id, code)
	}
	return "Sign-in needed: " + detail
}
func vaultAdminActive(userID string) bool {
	claims := &UserClaims{UserID: userID}
	access := userAccessForClaims(claims)
	return userID != "" && access.Admin && !access.Disabled && userAllowedProduct(claims, "mcp-gateway")
}
func currentVaultOAuthGeneration(id string) uint64 {
	value, _ := vaultOAuthGenerations.Load(id)
	n, _ := value.(uint64)
	return n
}
func advanceVaultOAuthGeneration(id string) uint64 {
	n := currentVaultOAuthGeneration(id) + 1
	vaultOAuthGenerations.Store(id, n)
	return n
}
func (api *StreamingAPI) beginVaultConnectionOAuth(ctx context.Context, userID, sessionID, id, name, redirect, clientID, clientSecret string) (*OAuthStartResponse, *OAuthDiscoveryResponse, error) {
	if !api.vaultActorCanManage(ctx, userID, id) {
		return nil, nil, errors.New("Vault management requires an administrator account or ownership of this vault")
	}
	if _, err := api.vaultOAuthTemplate(ctx, id, name, ""); err != nil {
		return nil, nil, err
	}
	// Starting a sign-in changes nothing yet: the current sign-in, if any, keeps working until a new one
	// completes, and the completing flow's sync then replaces the upstream session. Dropping it here let a second
	// click, or an abandoned "Sign in again", undo a sign-in that had already finished.
	mutex := platformMCPOAuthMutex("vault:" + id)
	mutex.Lock()
	defer mutex.Unlock()
	cfg, err := api.vaultOAuthTemplate(ctx, id, name, "")
	if err != nil {
		return nil, nil, err
	}
	if redirect == "" {
		return nil, nil, errors.New("connect from the UI or configure PUBLIC_URL for chat sign-in")
	}
	if cfg.OAuth.AuthURL == "" || cfg.OAuth.TokenURL == "" {
		return nil, nil, errors.New("provider OAuth endpoints are not configured")
	}
	// Reuse only this connection's registration. Never reuse another account's token.
	if saved, e := api.vaultOAuthConfig(ctx, id, name, ""); e == nil {
		cfg = saved
	} else if cfg.OAuth.RegistrationEndpoint != "" {
		cfg.OAuth.ClientID = ""
		cfg.OAuth.ClientSecret = ""
		cfg.OAuth.ClientSecretFile = ""
	}
	// A client saved with another callback (an older config from another port
	// or host) cannot sign in here; register a fresh one instead.
	if dropClientForOtherRedirect(cfg.OAuth, redirect) {
		log.Printf("[VAULT_OAUTH] provider=%s connection=%s saved client was for another callback; registering for %s", name, id, redirect)
	}
	if clientID != "" {
		cfg.OAuth.ClientID = clientID
		cfg.OAuth.ClientSecret = strings.TrimSpace(clientSecret)
		cfg.OAuth.ClientSecretFile = ""
	}
	if cfg.OAuth.ClientID == "" {
		config, e := mcpclient.LoadMergedConfig(api.mcpConfigPath, api.logger)
		if e == nil {
			if key := mcpAppKeyIndex(config.MCPServers)[name]; key != "" {
				if app, e := readMCPApp(key); e == nil && app != nil {
					cfg.OAuth.ClientID = app.ClientID
					cfg.OAuth.ClientSecret = app.ClientSecret
					cfg.OAuth.ClientSecretFile = ""
				}
			}
		}
	}
	if cfg.OAuth.ClientSecretFile != "" {
		secret, e := oauth.ReadClientSecretFile(cfg.OAuth.ClientSecretFile)
		if e != nil {
			return nil, nil, e
		}
		cfg.OAuth.ClientSecret = secret
		cfg.OAuth.ClientSecretFile = ""
	}
	cfg.OAuth.RedirectURL = redirect
	if requiresRegisteredMCPClientSecret(name) && (cfg.OAuth.ClientID == "" || !hasRegisteredMCPClientSecret(cfg.OAuth)) {
		return nil, &OAuthDiscoveryResponse{Status: "needs_client_id", ServerName: name, RedirectURI: redirect, NeedsClientSecret: true, Message: "Provide the missing OAuth app client ID and secret in this chat. Register the returned callback URL with the provider; credentials are stored encrypted and never repeated."}, nil
	}
	// Flows started together share a generation, so whichever the person finishes wins; only a sign-out or removal
	// (advanceVaultOAuthGeneration) cancels flows that are still waiting.
	generation := currentVaultOAuthGeneration(id)
	started := noteVaultSignInStarted(id)
	notificationID := "vault-oauth:" + id + ":" + newSteerMessageID()
	discoverer := oauth.Discoverer{Client: &http.Client{Timeout: 15 * time.Second}}
	if cfg.OAuth.PublicOnly {
		discoverer = oauth.Discoverer{Client: netguard.Client(15 * time.Second)}
	}
	start, discovery, flowErr := api.runOAuthFlow(sessionID, redirect, oauthFlowTarget{
		Person: userID, Name: name, Config: cfg, ClientFile: getUserClientFilePath(platformMCPTokenUserID, vaultCredentialName(id)), ConnectionID: id, LockKey: "vault:" + id, Discoverer: discoverer,
		// BeforeExchange saved the rejected client as this connection's setup; drop it so the next connect registers again.
		ForgetClient: func() { _ = os.Remove(vaultCredentialConfigPath(id)) },
		BeforeExchange: func(flow *OAuthFlowState) error {
			if currentVaultOAuthGeneration(id) != generation || !api.vaultActorCanManage(context.Background(), userID, id) {
				return errors.New("this connection was signed out or removed while the sign-in was open, or your access changed")
			}
			if _, err := api.vaultOAuthTemplate(context.Background(), id, name, cfg.URL); err != nil {
				return err
			}
			data, err := json.Marshal(flow.ServerConfig.OAuth)
			if err != nil {
				return err
			}
			return oauth.WriteTokenFile(vaultCredentialConfigPath(id), data)
		},
		AfterExchange: func(flow *OAuthFlowState) error {
			if !api.vaultActorCanManage(context.Background(), userID, id) {
				return errors.New("administrator or vault ownership changed")
			}
			// Sync runs outside the credential mutex: upstream discovery calls
			// the broker, which uses that same mutex to serialize refresh.
			syncStarted := time.Now()
			// The tool sync after a sign-in can take a minute or two (ClickUp: 88 s on one server), and the app only turns active once it ends.
			// Say so in the list meanwhile, instead of "Needs sign-in" (PLAT-722).
			vaultSyncing.Store(id, syncStarted)
			defer vaultSyncing.Delete(id)
			_, syncErr := vaultServiceRequest(context.Background(), userID, http.MethodPost, "/api/admin/connectors/"+id+"/sync", nil)
			log.Printf("[VAULT_SIGNIN] connection=%s app=%s tool sync after sign-in took %s ok=%t err=%v", id, name, time.Since(syncStarted).Round(time.Millisecond), syncErr == nil, syncErr)
			if err := syncErr; err != nil {
				return errors.New(vaultSyncProblem(name, err))
			}
			if strings.EqualFold(name, "slack") || strings.EqualFold(cfg.URL, "https://mcp.slack.com/mcp") {
				_ = os.Remove(vaultSlackIdentityPath(id))
				vaultSlackIdentityMiss.Delete(id)
				_ = api.refreshVaultSlackIdentity(context.Background(), id)
			}
			completeMCPURLSignIn(flow.State, id)
			return nil
		},
		Notify: func(success bool, detail string) {
			shown := detail
			if strings.Contains(detail, "did not complete authorization") {
				shown = "the sign-in page was not finished within 5 minutes; sign in again"
			}
			log.Printf("[VAULT_SIGNIN] connection=%s app=%s sign-in finished after %s ok=%t detail=%q", id, name, time.Since(started).Round(time.Second), success, shown)
			recordVaultSignInOutcome(id, started, success, shown)
			// A project vault's app list is cached briefly (crewVaultContentsTTL); read it fresh now that the sign-in
			// ended, or the project keeps showing "Sign in again" (RTS, 9 Dec: Notion signed in, still listed signed out).
			if saved, err := vaultSavedConnection(context.Background(), id); err == nil && saved.VaultID != "" {
				if project := crewProjectIDForVault(saved.VaultID); project != "" {
					forgetCrewVaultContents(project)
					log.Printf("[VAULT_SIGNIN] connection=%s project=%s event=project_vault_refreshed", id, project)
				}
			}
			publishCrewPanelForPerson(userID)
			livefeed.Default.PublishToUser(livefeed.VaultConnections, userID, "")
			if sessionID == "" {
				return
			}
			status := "completed"
			message := fmt.Sprintf("Vault connection %q (%s) is signed in and tools were discovered. No group access was assigned. Inspect this connection before assigning its tools to a group.", name, id)
			if !success {
				status = "failed"
				message = fmt.Sprintf("Vault sign-in for connection %s failed: %s. Report this and offer to retry this connection.", id, detail)
			}
			api.emitSyntheticTurnReady(sessionID, notificationID, name, status, message)
			// The shared browser chat queue owns continuation. It reconstructs the
			// product query after a restart and queues behind any running user turn.

		},
	})
	return start, discovery, flowErr
}

// The last sign-in outcome per connection, so the Apps list can say why a connection still needs
// a sign-in instead of only "Needs sign-in". In memory: a restart forgets it, and the status still shows.
type vaultSignInOutcome struct {
	ok     bool
	reason string
	at     time.Time
}

var vaultSignInOutcomes sync.Map // connection ID -> vaultSignInOutcome
var vaultSyncing sync.Map        // connection ID -> time.Time the post-sign-in tool sync started; present only while it runs
var vaultSignInStarts sync.Map   // connection ID -> time.Time of the newest sign-in start

// noteVaultSignInStarted marks a new attempt: an earlier failure no longer describes the connection.
func noteVaultSignInStarted(id string) time.Time {
	now := time.Now()
	vaultSignInStarts.Store(id, now)
	if prior, ok := vaultSignInOutcomes.Load(id); ok && !prior.(vaultSignInOutcome).ok {
		vaultSignInOutcomes.Delete(id)
	}
	return now
}

// recordVaultSignInOutcome keeps the newest outcome. Any flow may succeed, but only the newest attempt's failure is
// shown: a link from an earlier click that is left open and times out, before or after a later sign-in finished,
// says nothing about the connection.
func recordVaultSignInOutcome(id string, flowStarted time.Time, success bool, detail string) {
	if latest, ok := vaultSignInStarts.Load(id); ok && !success && flowStarted.Before(latest.(time.Time)) {
		return
	}
	if prior, ok := vaultSignInOutcomes.Load(id); ok {
		if p := prior.(vaultSignInOutcome); p.ok && !success && p.at.After(flowStarted) {
			return
		}
	}
	vaultSignInOutcomes.Store(id, vaultSignInOutcome{ok: success, reason: strings.TrimSpace(detail), at: time.Now()})
}

// withVaultSignInErrors adds sign_in_error to each connection in a vault view (inspect or list) whose last sign-in
// failed and that still needs a sign-in, or whose sign-in succeeded but whose tools could not be loaded.
func withVaultSignInErrors(data []byte) []byte {
	var generic any
	if json.Unmarshal(data, &generic) != nil {
		return data
	}
	changed := false
	var walk func(any)
	walk = func(node any) {
		switch value := node.(type) {
		case map[string]any:
			if list, ok := value["connections"].([]any); ok {
				for _, item := range list {
					c, ok := item.(map[string]any)
					if !ok {
						continue
					}
					id, _ := c["id"].(string)
					status, _ := c["status"].(string)
					if _, syncing := vaultSyncing.Load(id); syncing && status != "active" {
						c["sign_in_syncing"] = true
						changed = true
					}
					if outcome, ok := vaultSignInOutcomes.Load(id); ok {
						if o := outcome.(vaultSignInOutcome); !o.ok && o.reason != "" && status != "active" {
							c["sign_in_error"] = o.reason
							changed = true
						}
					}
				}
			}
			for _, child := range value {
				walk(child)
			}
		case []any:
			for _, child := range value {
				walk(child)
			}
		}
	}
	walk(generic)
	if !changed {
		return data
	}
	out, err := json.Marshal(generic)
	if err != nil {
		return data
	}
	return out
}
func (api *StreamingAPI) vaultConnectionOAuthStatus(w http.ResponseWriter, r *http.Request, id, name string) {
	w.Header().Set("Cache-Control", "no-store")
	if state := r.URL.Query().Get("state"); state != "" {
		oauthFlowsMu.RLock()
		flow := oauthFlows[state]
		outcome := ""
		matches := flow != nil && flow.ConnectionID == id
		if matches {
			outcome = flow.Outcome
		}
		oauthFlowsMu.RUnlock()
		if !matches || outcome != "completed" {
			writeUsersJSON(w, 200, map[string]any{"server_name": name, "valid": false, "flow_status": outcome})
			return
		}
	}
	cfg, err := api.vaultOAuthConfig(r.Context(), id, name, "")
	if err != nil {
		writeUsersJSON(w, 200, map[string]any{"server_name": name, "valid": false, "sign_in_error": vaultOAuthSignInProblem(id, true, err)})
		return
	}
	mutex := platformMCPOAuthMutex("vault:" + id)
	mutex.Lock()
	defer mutex.Unlock()
	if cfg, err = vaultSavedOAuthConfig(id, cfg); err != nil {
		writeUsersJSON(w, 200, map[string]any{"server_name": name, "valid": false, "sign_in_error": vaultOAuthSignInProblem(id, true, err)})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	token, err := oauth.NewManager(cfg.OAuth, api.logger).GetAccessToken(ctx)
	result := map[string]any{"server_name": name, "valid": err == nil && token != "", "has_oauth": true}
	if err != nil || token == "" {
		result["sign_in_error"] = vaultOAuthSignInProblem(id, false, err)
	}
	writeUsersJSON(w, 200, result)
}
func removeVaultCredentialFiles(id string) {
	vaultSignInOutcomes.Delete(id)
	vaultSignInStarts.Delete(id)
	vaultSlackIdentityMiss.Delete(id)
	for _, path := range []string{getUserTokenFilePath(platformMCPTokenUserID, vaultCredentialName(id)), vaultCredentialConfigPath(id), getUserClientFilePath(platformMCPTokenUserID, vaultCredentialName(id)), vaultSlackIdentityPath(id)} {
		_ = os.Remove(path)
	}
}
func (api *StreamingAPI) logoutVaultConnection(ctx context.Context, userID, id, name string) error {
	mutex := platformMCPOAuthMutex("vault:" + id)
	mutex.Lock()
	if _, err := api.vaultOAuthTemplate(ctx, id, name, ""); err != nil {
		mutex.Unlock()
		return err
	}
	advanceVaultOAuthGeneration(id)
	removeVaultCredentialFiles(id)
	mutex.Unlock()
	_, err := vaultServiceRequest(ctx, userID, http.MethodPost, "/api/admin/connectors/"+id+"/oauth/disconnect", nil)
	return err
}

// capLayerCompanyRemoteAccess forwards Organization Vault MCP/App operations from Mac local-mode
// chats to the connected company server (matching the HTTP routes in company_apps.go,
// company_mcp_access.go, and mcp_sign_in_apps.go). Standalone Macs with no company server return
// handled=false and fall through to the local store.
func capLayerCompanyRemoteAccess(ctx context.Context, userID, operation string, args json.RawMessage) (string, bool, error) {
	switch operation {
	case "list_mcp_access", "set_mcp_access", "sign_in_apps", "company_apps", "configure_company_app", "configure_sign_in_app":
	default:
		return "", false, nil
	}
	conn, ok := companyKeysRemoteServerForCtx(ctx, userID, "")
	if !ok {
		return "", false, nil
	}
	serverLabel := strings.TrimSpace(conn.Name)
	if serverLabel == "" {
		serverLabel = strings.TrimSpace(conn.Server)
	}
	switch operation {
	case "list_mcp_access":
		status, data, err := companyKeysRemoteDo(ctx, userID, conn, http.MethodGet, "/api/vault/company-mcps/access", nil)
		if err != nil {
			log.Printf("[COMPANY_APPS] event=mac_proxy op=%s server=%s reason=server_unreachable", operation, serverLabel)
			return "", true, errors.New("Your company server could not be reached.")
		}
		if status < 200 || status >= 300 {
			log.Printf("[COMPANY_APPS] event=mac_proxy op=%s server=%s status=%d reason=remote_status", operation, serverLabel, status)
			return "", true, errors.New(remoteCompanyKeyErrorText(data, "Could not load Organization MCP access."))
		}
		return string(data), true, nil
	case "set_mcp_access":
		var in struct {
			ConnectorID  string   `json:"connector_id"`
			Access       string   `json:"access"`
			AllowedTeams []string `json:"allowed_teams,omitempty"`
			AllowedUsers []string `json:"allowed_users,omitempty"`
			ReadOnly     bool     `json:"read_only,omitempty"`
			LinkedKey    string   `json:"linked_key,omitempty"`
		}
		if json.Unmarshal(args, &in) != nil || strings.TrimSpace(in.ConnectorID) == "" {
			return "", true, errors.New(`specify connector_id (ID or label), access ("organization" or "scoped"), and optional allowed_teams/allowed_users/read_only/linked_key`)
		}
		reqBody := companyMCPAccessUpdateRequest{
			Access:       in.Access,
			AllowedTeams: in.AllowedTeams,
			AllowedUsers: in.AllowedUsers,
			ReadOnly:     in.ReadOnly,
			LinkedKey:    in.LinkedKey,
		}
		status, data, err := companyKeysRemoteDo(ctx, userID, conn, http.MethodPut, "/api/vault/company-mcps/"+url.PathEscape(strings.TrimSpace(in.ConnectorID))+"/access", reqBody)
		if err != nil {
			log.Printf("[COMPANY_APPS] event=mac_proxy op=%s server=%s connector=%q reason=server_unreachable", operation, serverLabel, in.ConnectorID)
			return "", true, errors.New("Your company server could not be reached.")
		}
		log.Printf("[COMPANY_APPS] event=mac_proxy op=%s server=%s connector=%q status=%d", operation, serverLabel, in.ConnectorID, status)
		if status < 200 || status >= 300 {
			return "", true, errors.New(remoteCompanyKeyErrorText(data, "Could not update Organization MCP access."))
		}
		return string(data), true, nil
	case "sign_in_apps":
		status, data, err := companyKeysRemoteDo(ctx, userID, conn, http.MethodGet, "/api/admin/mcp-apps", nil)
		if err != nil {
			log.Printf("[SIGN_IN_APPS] event=mac_proxy op=%s server=%s reason=server_unreachable", operation, serverLabel)
			return "", true, errors.New("Your company server could not be reached.")
		}
		if status < 200 || status >= 300 {
			log.Printf("[SIGN_IN_APPS] event=mac_proxy op=%s server=%s status=%d reason=remote_status", operation, serverLabel, status)
			return "", true, errors.New(remoteCompanyKeyErrorText(data, "Could not load Organization sign-in apps."))
		}
		return string(data), true, nil
	case "company_apps":
		status, data, err := companyKeysRemoteDo(ctx, userID, conn, http.MethodGet, "/api/admin/company-apps", nil)
		if err != nil {
			log.Printf("[COMPANY_APPS] event=mac_proxy op=%s server=%s reason=server_unreachable", operation, serverLabel)
			return "", true, errors.New("Your company server could not be reached.")
		}
		if status < 200 || status >= 300 {
			log.Printf("[COMPANY_APPS] event=mac_proxy op=%s server=%s status=%d reason=remote_status", operation, serverLabel, status)
			return "", true, errors.New(remoteCompanyKeyErrorText(data, "Could not load Organization MCPs."))
		}
		return string(data), true, nil
	case "configure_company_app":
		var in struct {
			Name   string `json:"name"`
			Remove bool   `json:"remove"`
			companyAppSignIn
		}
		if json.Unmarshal(args, &in) != nil || strings.TrimSpace(in.Name) == "" {
			return "", true, errors.New(`name the MCP to add or update, for example {"name":"Notion","access":"organization"} or {"name":"Sentry","url":"https://mcp.sentry.dev/mcp","linked_key":"SENTRY_AUTH_TOKEN"}`)
		}
		targetName := strings.TrimSpace(in.Name)
		route := "/api/admin/company-apps/" + url.PathEscape(targetName)
		if in.Remove {
			status, data, err := companyKeysRemoteDo(ctx, userID, conn, http.MethodDelete, route, nil)
			if err != nil {
				log.Printf("[COMPANY_APPS] event=mac_proxy op=%s server=%s name=%q remove=true reason=server_unreachable", operation, serverLabel, targetName)
				return "", true, errors.New("Your company server could not be reached.")
			}
			log.Printf("[COMPANY_APPS] event=mac_proxy op=%s server=%s name=%q remove=true status=%d", operation, serverLabel, targetName, status)
			if status < 200 || status >= 300 {
				return "", true, errors.New(remoteCompanyKeyErrorText(data, "Could not remove Organization MCP."))
			}
			var resp struct {
				Removed bool `json:"removed"`
			}
			if json.Unmarshal(data, &resp) == nil && !resp.Removed {
				return fmt.Sprintf("%s was not in Organization MCPs on %s.", targetName, serverLabel), true, nil
			}
			return fmt.Sprintf("Removed %s from Organization MCPs on %s. Accounts people already connected keep working.", targetName, serverLabel), true, nil
		}
		status, data, err := companyKeysRemoteDo(ctx, userID, conn, http.MethodPut, route, in.companyAppSignIn)
		if err != nil {
			log.Printf("[COMPANY_APPS] event=mac_proxy op=%s server=%s name=%q remove=false reason=server_unreachable", operation, serverLabel, targetName)
			return "", true, errors.New("Your company server could not be reached.")
		}
		log.Printf("[COMPANY_APPS] event=mac_proxy op=%s server=%s name=%q remove=false status=%d", operation, serverLabel, targetName, status)
		if status < 200 || status >= 300 {
			return "", true, errors.New(remoteCompanyKeyErrorText(data, "Could not save Organization MCP."))
		}
		name := targetName
		var resp struct {
			Added string `json:"added"`
		}
		if json.Unmarshal(data, &resp) == nil && strings.TrimSpace(resp.Added) != "" {
			name = strings.TrimSpace(resp.Added)
		}
		if in.SignsIn == companySignsInCompany {
			return fmt.Sprintf("Saved %s on %s as one company account (%s %s). People the Vault item is shared with use it in a project with Use here; others can ask for access.", name, serverLabel, in.VaultKind, in.VaultItem), true, nil
		}
		if strings.TrimSpace(in.URL) != "" || strings.TrimSpace(in.Command) != "" {
			return fmt.Sprintf("Saved custom Organization MCP %s on %s. It now appears in Organization › Vault › MCPs for the selected audience.", name, serverLabel), true, nil
		}
		return fmt.Sprintf("Saved %s in Organization › Vault › MCPs on %s. Teammates in its audience can now connect it in their projects.", name, serverLabel), true, nil
	case "configure_sign_in_app":
		var in struct {
			Key          string `json:"key"`
			ProjectID    string `json:"project_id,omitempty"`
			ClientID     string `json:"client_id"`
			ClientSecret string `json:"client_secret"`
			Remove       bool   `json:"remove"`
		}
		if json.Unmarshal(args, &in) != nil {
			return "", true, errors.New("invalid sign-in app details")
		}
		key := strings.ToLower(strings.TrimSpace(in.Key))
		if key == "" || !mcpAppKeyPattern.MatchString(key) {
			return "", true, errors.New("use an app key from sign_in_apps")
		}
		route := "/api/admin/mcp-apps/" + url.PathEscape(key)
		if in.Remove {
			status, data, err := companyKeysRemoteDo(ctx, userID, conn, http.MethodDelete, route, nil)
			if err != nil {
				log.Printf("[SIGN_IN_APPS] event=mac_proxy op=%s server=%s key=%s remove=true reason=server_unreachable", operation, serverLabel, key)
				return "", true, errors.New("Your company server could not be reached.")
			}
			log.Printf("[SIGN_IN_APPS] event=mac_proxy op=%s server=%s key=%s remove=true status=%d", operation, serverLabel, key, status)
			if status < 200 || status >= 300 {
				return "", true, errors.New(remoteCompanyKeyErrorText(data, "Could not remove Organization sign-in app."))
			}
			return fmt.Sprintf("Removed the shared sign-in app registration on %s.", serverLabel), true, nil
		}
		if strings.TrimSpace(in.ClientID) == "" || len(in.ClientID) > 300 || strings.ContainsAny(in.ClientID, " \r\n\t") || len(in.ClientSecret) > 8192 {
			return "", true, errors.New("provide the app client ID and required secret")
		}
		body := map[string]any{
			"project_id":    strings.TrimSpace(in.ProjectID),
			"client_id":     strings.TrimSpace(in.ClientID),
			"client_secret": in.ClientSecret,
		}
		status, data, err := companyKeysRemoteDo(ctx, userID, conn, http.MethodPut, route, body)
		if err != nil {
			log.Printf("[SIGN_IN_APPS] event=mac_proxy op=%s server=%s key=%s remove=false reason=server_unreachable", operation, serverLabel, key)
			return "", true, errors.New("Your company server could not be reached.")
		}
		log.Printf("[SIGN_IN_APPS] event=mac_proxy op=%s server=%s key=%s remove=false status=%d", operation, serverLabel, key, status)
		if status < 200 || status >= 300 {
			return "", true, errors.New(remoteCompanyKeyErrorText(data, "Could not save Organization sign-in app."))
		}
		return fmt.Sprintf("Stored the shared sign-in app encrypted on %s. Existing accounts and grants are retained; credential values are never returned.", serverLabel), true, nil
	}
	return "", false, nil
}

// Chat uses the exact same connection OAuth flow as the shared UI.
func (api *StreamingAPI) capLayerConnectionAccess(ctx context.Context, userID, operation string, args json.RawMessage) (string, error) {
	if level := vaultPersonLevel(userID); level == vaultNone || (level == vaultRead && !vaultReadOperations["manage_vault_access"][operation]) {
		return "", errors.New("Vault management requires an administrator account")
	}
	if (operation == "set_mcp_access" || operation == "configure_company_app" || operation == "configure_sign_in_app") &&
		(crewAskInputFromContext(ctx) != nil || ctx.Value(crewMacSharedAskKey{}) != nil || ctx.Value(directWebhookExecutionKey{}) != nil) {
		log.Printf("[COMPANY_APPS] event=refused op=%s actor=%s via=chat reason=delegated_turn", operation, logUsernameForUserID(userID))
		return "", errors.New("Organization Vault and MCP changes require the administrator's own interactive chat.")
	}
	if IsLocalMode() {
		if result, handled, err := capLayerCompanyRemoteAccess(ctx, userID, operation, args); handled {
			return result, err
		}
	}
	if operation == "list_mcp_access" {
		view, err := api.companyMCPAccessFor(ctx, userID)
		if err != nil {
			return "", err
		}
		data, _ := json.Marshal(view)
		return string(data), nil
	}
	if operation == "set_mcp_access" {
		var in struct {
			ConnectorID  string   `json:"connector_id"`
			Access       string   `json:"access"`
			AllowedTeams []string `json:"allowed_teams,omitempty"`
			AllowedUsers []string `json:"allowed_users,omitempty"`
			ReadOnly     bool     `json:"read_only,omitempty"`
			LinkedKey    string   `json:"linked_key,omitempty"`
		}
		if json.Unmarshal(args, &in) != nil || strings.TrimSpace(in.ConnectorID) == "" {
			return "", errors.New(`specify connector_id (ID or label), access ("organization" or "scoped"), and optional allowed_teams/allowed_users/read_only/linked_key`)
		}
		item, err := api.saveCompanyMCPAccess(ctx, userID, in.ConnectorID, companyMCPAccessUpdateRequest{
			Access:       in.Access,
			AllowedTeams: in.AllowedTeams,
			AllowedUsers: in.AllowedUsers,
			ReadOnly:     in.ReadOnly,
			LinkedKey:    in.LinkedKey,
		})
		if err != nil {
			return "", err
		}
		data, _ := json.Marshal(item)
		return string(data), nil
	}
	if operation == "sign_in_apps" {
		data, _ := json.Marshal(map[string]any{"apps": withSlackAppManifest(api.adminSignInApps(), api.mcpToolOAuthRedirect(ctx, userID)), "redirect_uri": api.mcpToolOAuthRedirect(ctx, userID)})
		return string(data), nil
	}
	if operation == "company_apps" {
		view, err := api.adminCompanyApps()
		if err != nil {
			return "", err
		}
		view.RedirectURI = api.mcpToolOAuthRedirect(ctx, userID)
		data, _ := json.Marshal(view)
		return string(data), nil
	}
	if operation == "configure_company_app" {
		if vaultPersonLevel(userID) != vaultManage {
			log.Printf("[COMPANY_APPS] event=refused action=configure actor=%s via=chat reason=not_admin", userID)
			return "", errors.New("Only an administrator can change the company's apps")
		}
		var in struct {
			Name   string `json:"name"`
			Remove bool   `json:"remove"`
			companyAppSignIn
		}
		if json.Unmarshal(args, &in) != nil || strings.TrimSpace(in.Name) == "" {
			return "", errors.New(`name the MCP to add or update, for example {"name":"Notion","access":"organization"} or {"name":"Sentry","url":"https://mcp.sentry.dev/mcp","linked_key":"SENTRY_AUTH_TOKEN"}`)
		}
		if in.Remove {
			removed, err := removeCompanyApp(userID, in.Name, "chat")
			if err != nil {
				return "", err
			}
			if !removed {
				return in.Name + " was not in Organization MCPs.", nil
			}
			return "Removed " + in.Name + " from Organization MCPs. Accounts people already connected keep working.", nil
		}
		name, err := api.addCompanyApp(ctx, userID, in.Name, "chat", in.companyAppSignIn)
		if err != nil {
			return "", err
		}
		if in.SignsIn == companySignsInCompany {
			return "Saved " + name + " as one company account (" + in.VaultKind + " " + in.VaultItem + "). People the Vault item is shared with use it in a project with Use here; others can ask for access.", nil
		}
		if strings.TrimSpace(in.URL) != "" || strings.TrimSpace(in.Command) != "" {
			return "Saved custom Organization MCP " + name + ". It now appears in Organization › Vault › MCPs for the selected audience.", nil
		}
		return "Saved " + name + " in Organization › Vault › MCPs. Teammates in its audience can now connect it in their projects.", nil
	}
	if operation == "configure_sign_in_app" {
		var in struct {
			Key          string `json:"key"`
			ProjectID    string `json:"project_id,omitempty"`
			ClientID     string `json:"client_id"`
			ClientSecret string `json:"client_secret"`
			Remove       bool   `json:"remove"`
		}
		if json.Unmarshal(args, &in) != nil {
			return "", errors.New("invalid sign-in app details")
		}
		key := strings.ToLower(strings.TrimSpace(in.Key))
		known := false
		for _, group := range api.adminSignInApps() {
			if group.Key == key {
				known = true
			}
		}
		if !known || !mcpAppKeyPattern.MatchString(key) {
			log.Printf("[SIGN_IN_APPS] event=refused key=%q actor=%s via=chat reason=unknown_provider", key, userID)
			return "", errors.New("use an app key from sign_in_apps")
		}
		if in.Remove {
			file, err := mcpAppFile(key)
			if err != nil {
				return "", err
			}
			if err = os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
				return "", err
			}
			log.Printf("[SIGN_IN_APPS] event=removed key=%s actor=%s via=chat", key, userID)
			return "Removed the shared sign-in app registration.", nil
		}
		if strings.TrimSpace(in.ClientID) == "" || len(in.ClientID) > 300 || strings.ContainsAny(in.ClientID, " \r\n\t") || len(in.ClientSecret) > 8192 {
			return "", errors.New("provide the app client ID and required secret")
		}
		if err := writeMCPApp(key, mcpApp{ProjectID: in.ProjectID, ClientID: strings.TrimSpace(in.ClientID), ClientSecret: in.ClientSecret, UpdatedAt: time.Now().UTC().Format(time.RFC3339), UpdatedBy: userID}); err != nil {
			return "", err
		}
		log.Printf("[SIGN_IN_APPS] event=saved key=%s actor=%s via=chat", key, userID)
		return "Stored the shared sign-in app encrypted. Existing accounts and grants are retained; credential values are never returned.", nil
	}
	if operation == "connect_server" {
		var in map[string]interface{}
		if json.Unmarshal(args, &in) != nil {
			return "", errors.New("invalid connection setup")
		}
		if value, _ := in["api_key"].(string); value != "" {
			credential, err := vaultAPIKeyHeaders(in, value)
			if err != nil {
				return "", err
			}
			in["credential"] = credential
			in["auth_scheme"] = "Headers"
		}
		for _, key := range []string{"api_key", "api_key_header", "api_key_format", "client_id", "client_secret"} {
			delete(in, key)
		}
		encoded, _ := json.Marshal(in)
		return capLayerAgentAccess(ctx, userID, operation, encoded)
	}
	if operation != "sign_in_connection" && operation != "connection_status" && operation != "sync_connection" && operation != "disconnect_connection" {
		return capLayerAgentAccess(ctx, userID, operation, args)
	}
	var in struct {
		ConnectionID string `json:"connection_id"`
		ClientID     string `json:"client_id,omitempty"`
		ClientSecret string `json:"client_secret,omitempty"`
	}
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.Decode(&struct{}{}) != io.EOF {
		return "", errors.New("provide connection_id and optional OAuth app credentials")
	}
	c, err := vaultSavedConnection(ctx, in.ConnectionID)
	if err != nil {
		return "", err
	}
	var result any
	switch operation {
	case "sign_in_connection":
		start, discovery, err := api.beginVaultConnectionOAuth(ctx, userID, chatSessionIDFromContext(ctx), c.ID, c.OAuthServer, api.mcpToolOAuthRedirect(ctx, userID), in.ClientID, in.ClientSecret)
		if err != nil {
			return "", err
		}
		if discovery != nil {
			result = discovery
		} else {
			result = start
		}
	case "sync_connection":
		return capLayerAgentRequest(ctx, userID, "/api/admin/connectors/"+c.ID+"/sync", nil)
	case "disconnect_connection":
		if _, err := vaultServiceRequest(ctx, userID, http.MethodDelete, "/api/admin/connectors/"+c.ID, nil); err != nil {
			return "", err
		}
		mutex := platformMCPOAuthMutex("vault:" + c.ID)
		mutex.Lock()
		advanceVaultOAuthGeneration(c.ID)
		removeVaultCredentialFiles(c.ID)
		mutex.Unlock()
		return `{"disconnected":true,"group_permissions_removed":true}`, nil
	case "connection_status":
		valid := c.OAuthServer == "" && c.Status == "active"
		cfg, err := api.vaultOAuthConfig(ctx, c.ID, c.OAuthServer, c.UpstreamURL)
		problem := ""
		if err == nil {
			mutex := platformMCPOAuthMutex("vault:" + c.ID)
			// Bound the refresh: a stuck sign-in provider would otherwise hold
			// this lock and block every token request for the connection.
			refreshCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			mutex.Lock()
			var token string
			saved, e := vaultSavedOAuthConfig(c.ID, cfg)
			if e == nil {
				token, e = oauth.NewManager(saved.OAuth, api.logger).GetAccessToken(refreshCtx)
			}
			mutex.Unlock()
			cancel()
			valid = e == nil && token != ""
			if !valid {
				problem = vaultOAuthSignInProblem(c.ID, false, e)
			}
		} else if c.OAuthServer != "" {
			problem = vaultOAuthSignInProblem(c.ID, true, err)
		}
		status := map[string]any{"connection": c, "authenticated": valid, "connected": valid && c.Status == "active"}
		if problem != "" {
			status["sign_in_error"] = problem
		}
		result = status
	}
	data, err := json.Marshal(result)
	return string(data), err
}

var slackAppEnableLink = regexp.MustCompile(`https://api\.slack\.com/apps/[A-Z0-9]+/app-assistant`)

// vaultSyncProblem says in plain words why a signed-in connection could not load its tools. When the server gave its own
// reason, that reason is shown instead of the transport error behind it.
func vaultSyncProblem(name string, err error) string {
	const marker = "upstream refused the connection: "
	message := err.Error()
	if at := strings.Index(message, marker); at >= 0 {
		said := strings.TrimSpace(message[at+len(marker):])
		if strings.Contains(said, "not enabled for Slack MCP server access") {
			link := slackAppEnableLink.FindString(said)
			if link != "" {
				link = " at " + link
			}
			return "signed in to Slack, but Slack has not allowed this app to use its tools yet. The owner of the Slack app turns it on" + link + ", then use Refresh"
		}
		return fmt.Sprintf("signed in to %s, but it refused the connection: %s; use Refresh to retry", name, said)
	}
	return fmt.Sprintf("signed in to %s, but Vault could not load its tools (%s); use Refresh to retry", name, message)
}
