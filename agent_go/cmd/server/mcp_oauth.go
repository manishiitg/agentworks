package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	"github.com/manishiitg/coding-agent-loop/mcpoauth"
)

// mcpOAuthCIMDResolver resolves HTTPS URL client_ids via SEP-991 Client ID
// Metadata Documents. Tests may swap this with a loopback-capable resolver.
var mcpOAuthCIMDResolver = mcpoauth.DefaultCIMDResolver

const mcpOAuthProtectedResourcePath = "/.well-known/oauth-protected-resource/api/external/v1/mcp"
const mcpOAuthMetadataPath = "/.well-known/oauth-authorization-server"
const mcpOAuthAuthorizePath = "/api/oauth/mcp/authorize"
const mcpOAuthTokenPath = "/api/oauth/mcp/token"
const mcpOAuthRegisterPath = "/api/oauth/mcp/register"
const mcpOAuthConsentPath = "/api/oauth/mcp/consent"
const mcpOAuthConnectionsPath = "/api/oauth/mcp/connections"

// crews:review is inert for anyone but an admin or Code reviewer, and
// users:manage for anyone but an admin: the tools re-check the account on
// every call, and consent never offers them to anyone else.
var mcpOAuthDefaultScopes = []string{"workflows:read", "files:read", "runs:execute", "crews:read", "crews:run", "crews:write", "crews:review", "vault:read", "vault:manage", "users:manage"}

// mcpReadOnlyScope marks an explicit opt-in Strict Read-only MCP connection (#8986).
// Existing OAuth defaults/grants remain Read & Act (mcpOAuthDefaultScopes is unchanged).
const mcpReadOnlyScope = "mcp:read_only"

func mcpOAuthReadOnlyScopes() []string {
	return []string{"workflows:read", "files:read", "crews:read", "dashboards:read", "knowledgebase:read", mcpReadOnlyScope}
}

func isMCPReadOnlyScopes(scopes []string) bool {
	return slices.Contains(scopes, mcpReadOnlyScope)
}

// Builder and Strict Read-only are supported only when explicitly requested, never by default.
var mcpOAuthScopes = append(slices.Clone(mcpOAuthDefaultScopes), "builder:chat", "knowledgebase:read", "knowledgebase:write", "dashboards:read", "messages:read", "messages:send", mcpReadOnlyScope)

// The resource identifier is fixed by server configuration, never Host or
// X-Forwarded-Host from an unauthenticated request.
func mcpOAuthURLs() (origin, resource string, ok bool) {
	origin = strings.TrimRight(strings.TrimSpace(os.Getenv("PUBLIC_URL")), "/")
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" ||
		(u.Scheme != "https" && (u.Scheme != "http" || !cliOAuthLoopback(u.Hostname()))) {
		return "", "", false
	}
	return origin, origin + externalMCPPath, true
}

func mcpOAuthChallenge(w http.ResponseWriter) {
	origin, _, ok := mcpOAuthURLs()
	if ok {
		w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+origin+mcpOAuthProtectedResourcePath+`", scope="`+strings.Join(mcpOAuthAdvertisedScopes(), " ")+`"`)
	}
	w.Header().Set("Cache-Control", "no-store")
}

func (api *StreamingAPI) handleMCPOAuthProtectedResource(w http.ResponseWriter, r *http.Request) {
	origin, resource, ok := mcpOAuthURLs()
	metadataPath := strings.TrimPrefix(r.URL.Path, "/.well-known/oauth-protected-resource")
	if _, bound := projectMCPAudienceForPath(metadataPath); bound {
		resource = origin + metadataPath
	}
	if !ok {
		http.Error(w, "MCP OAuth requires a public HTTPS URL or configured loopback URL", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"resource": resource, "authorization_servers": []string{origin},
		"scopes_supported": func() []string {
			if a, bound := projectMCPAudienceForResource(resource); bound {
				return a.scopes()
			}
			return mcpOAuthAdvertisedScopes()
		}(),
	})
}

func (api *StreamingAPI) handleMCPOAuthMetadata(w http.ResponseWriter, r *http.Request) {
	origin, _, ok := mcpOAuthURLs()
	if !ok {
		http.Error(w, "MCP OAuth requires a public HTTPS URL or configured loopback URL", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"issuer": origin, "authorization_endpoint": origin + mcpOAuthAuthorizePath,
		"token_endpoint": origin + mcpOAuthTokenPath, "registration_endpoint": origin + mcpOAuthRegisterPath,
		"response_types_supported": []string{"code"}, "grant_types_supported": []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported": []string{"S256"}, "token_endpoint_auth_methods_supported": []string{"none"},
		"scopes_supported":                      mcpOAuthAdvertisedScopes(),
		"client_id_metadata_document_supported": true,
	})
}

func validMCPOAuthRedirect(raw string) bool {
	if raw == "" || len(raw) > 1024 {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.Opaque != "" {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	return u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1")
}

func (api *StreamingAPI) handleMCPOAuthRegister(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	var input struct {
		Name         string   `json:"client_name"`
		RedirectURIs []string `json:"redirect_uris"`
		GrantTypes   []string `json:"grant_types"`
		Response     []string `json:"response_types"`
		AuthMethod   string   `json:"token_endpoint_auth_method"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil || len(strings.TrimSpace(input.Name)) == 0 || len(input.Name) > 128 || len(input.RedirectURIs) == 0 || len(input.RedirectURIs) > 5 || input.AuthMethod != "" && input.AuthMethod != "none" {
		mcpOAuthError(w, http.StatusBadRequest, "invalid_client_metadata")
		return
	}
	for _, redirect := range input.RedirectURIs {
		if !validMCPOAuthRedirect(redirect) {
			mcpOAuthError(w, http.StatusBadRequest, "invalid_redirect_uri")
			return
		}
	}
	if len(input.GrantTypes) > 0 && (!slices.Contains(input.GrantTypes, "authorization_code") || len(input.GrantTypes) > 2 || len(input.GrantTypes) == 2 && !slices.Contains(input.GrantTypes, "refresh_token")) || len(input.Response) > 0 && (len(input.Response) != 1 || input.Response[0] != "code") {
		mcpOAuthError(w, http.StatusBadRequest, "invalid_client_metadata")
		return
	}
	store, err := openMCPOAuthStore()
	if err != nil {
		mcpOAuthError(w, http.StatusServiceUnavailable, "server_error")
		return
	}
	defer store.Close()
	client, err := store.RegisterClient(r.Context(), strings.TrimSpace(input.Name), input.RedirectURIs)
	if err != nil {
		mcpOAuthError(w, http.StatusServiceUnavailable, "server_error")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{"client_id": client.ID, "client_name": client.Name, "redirect_uris": client.RedirectURIs, "grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"}, "token_endpoint_auth_method": "none"})
}

// mcpOAuthPersonScopes is what a person's sign-in carries: everything the server supports that this account may use, whatever
// the app asked for (owner 2026-10-16: the same access as the website, no MCP-only roles). The account rules in
// mcpOAuthScopesFor drop what the person's account cannot have, and every tool still checks the person's role on the item.
// personSignInScopes is true for a stored scope list made only of scopes an AgentWorks sign-in may hold; a grant with any
// other scope (a device connection, the Vault MCP login) is a machine or separate grant and keeps what it has.
func personSignInScopes(stored []string) bool {
	if len(stored) == 0 {
		return false
	}
	for _, scope := range stored {
		if !slices.Contains(mcpOAuthScopes, scope) {
			return false
		}
	}
	return true
}

func mcpOAuthPersonScopes(user *UserClaims) []string {
	if agentBridgeOnlyDeployment() {
		return []string{"messages:read", "messages:send"}
	}
	return mcpOAuthScopesFor(user, slices.Clone(mcpOAuthScopes))
}

// mcpOAuthScopesFor is what this user may actually consent to: crews:review
// only for an admin or Code reviewer. Everyone else neither sees nor grants it
// (the tools re-check the account on every call regardless).
func mcpOAuthScopesFor(user *UserClaims, scopes []string) []string {
	if agentBridgeOnlyDeployment() {
		return slices.DeleteFunc(slices.Clone(scopes), func(scope string) bool { return scope != "messages:read" && scope != "messages:send" })
	}
	// An administrator who asks for nothing in particular (the default scopes) gets every supported scope: the CLI sign-in and a
	// client taking the advertised default would otherwise leave an admin without Brain, Builder or dashboards. What the
	// server or the account refuses is still removed below, and a client that names its scopes gets exactly those.
	if user != nil && claimsIsAdmin(user) && sameMCPOAuthScopeSet(scopes, mcpOAuthDefaultScopes) {
		scopes = mcpOAuthScopes
	}
	canReview := claimsCanReviewCode(user)
	return slices.DeleteFunc(accesstokens.CurrentScopes(scopes), func(scope string) bool {
		switch scope {
		case "knowledgebase:read", "knowledgebase:write", mcpReadOnlyScope:
			return true
		case "vault:manage":
			return user == nil || !vaultAdminActive(user.UserID)
		case "vault:read":
			return user == nil || vaultPersonLevel(user.UserID) == vaultNone
		case "crews:read", "crews:run", "crews:write":
			// Every Crew tool is refused to an account without the Crew product, so a token should not carry these.
			return user != nil && !userAllowedProduct(user, "work")
		case "crews:review":
			return !canReview
		case "users:manage":
			return !claimsIsAdmin(user)
		}
		return false
	})
}

// sameMCPOAuthScopeSet reports whether a and b hold the same scopes, in any order.
func sameMCPOAuthScopeSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	have := make(map[string]bool, len(a))
	for _, scope := range a {
		have[scope] = true
	}
	for _, scope := range b {
		if !have[scope] {
			return false
		}
	}
	return true
}

func validMCPOAuthScopes(raw string) ([]string, bool) {
	scopes := strings.Fields(raw)
	if len(scopes) == 0 {
		scopes = append([]string(nil), mcpOAuthDefaultScopes...)
	}
	supported := mcpOAuthScopes
	if len(scopes) > len(supported) {
		return nil, false
	}
	seen := map[string]bool{}
	for _, scope := range scopes {
		if !slices.Contains(supported, scope) || seen[scope] {
			return nil, false
		}
		seen[scope] = true
	}
	if seen["builder:chat"] && (!seen["workflows:read"] || !seen["files:read"] || !seen["runs:execute"]) {
		return nil, false
	}
	if seen["knowledgebase:write"] && !seen["knowledgebase:read"] {
		return nil, false
	}
	return scopes, true
}

func (api *StreamingAPI) handleMCPOAuthAuthorize(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	_, _, ok := mcpOAuthURLs()
	resource := r.URL.Query().Get("resource")
	if !ok {
		mcpOAuthError(w, http.StatusServiceUnavailable, "server_error")
		return
	}
	q := r.URL.Query()
	clientID, redirect := q.Get("client_id"), q.Get("redirect_uri")
	state, challenge := q.Get("state"), q.Get("code_challenge")
	if len(state) == 0 || len(state) > 512 || len(challenge) != 43 || q.Get("code_challenge_method") != "S256" || q.Get("response_type") != "code" || !validMCPResource(resource) {
		mcpOAuthError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	for _, c := range challenge {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			mcpOAuthError(w, http.StatusBadRequest, "invalid_request")
			return
		}
	}
	scopes, valid := validMCPOAuthScopes(q.Get("scope"))
	if !valid {
		mcpOAuthError(w, http.StatusBadRequest, "invalid_scope")
		return
	}
	store, err := openMCPOAuthStore()
	if err != nil {
		mcpOAuthError(w, http.StatusServiceUnavailable, "server_error")
		return
	}
	defer store.Close()
	var client mcpOAuthClient
	if mcpoauth.IsClientIDMetadataURL(clientID) {
		resolver := mcpOAuthCIMDResolver
		if resolver == nil {
			resolver = mcpoauth.DefaultCIMDResolver
		}
		resolved, resolveErr := resolver.Resolve(r.Context(), clientID)
		if resolveErr != nil || !mcpoauth.RedirectAllowed(resolved.RedirectURIs, redirect) {
			reason := "redirect_mismatch"
			if resolveErr != nil {
				reason = "cimd_resolve_failed"
			}
			log.Printf("[MCP_OAUTH] event=authorize_refused client=%s reason=%s redirect_host=%s", clientID, reason, mcpoauth.RedirectHost(redirect))
			mcpOAuthError(w, http.StatusBadRequest, "invalid_client")
			return
		}
		client = mcpOAuthClient{ID: resolved.ID, Name: resolved.Name, RedirectURIs: resolved.RedirectURIs}
		if err := store.UpsertClient(r.Context(), client); err != nil {
			mcpOAuthError(w, http.StatusServiceUnavailable, "server_error")
			return
		}
	} else {
		client, err = store.Client(r.Context(), clientID)
		if err != nil || !mcpoauth.RedirectAllowed(client.RedirectURIs, redirect) {
			// unknown_client: the client holds a client_id this server no longer has (store reset or another server);
			// invalid_client tells it to register again.
			reason := "redirect_mismatch"
			if err != nil {
				reason = "unknown_client"
			}
			log.Printf("[MCP_OAUTH] event=authorize_refused client=%s reason=%s redirect_host=%s", clientID, reason, mcpoauth.RedirectHost(redirect))
			mcpOAuthError(w, http.StatusBadRequest, "invalid_client")
			return
		}
	}
	id, err := store.SaveRequest(r.Context(), mcpOAuthRequest{ClientID: clientID, RedirectURI: redirect, Resource: resource, State: state, Scopes: scopes, Challenge: challenge, ExpiresAt: time.Now().Add(10 * time.Minute)})
	if err != nil {
		mcpOAuthError(w, http.StatusServiceUnavailable, "server_error")
		return
	}
	http.Redirect(w, r, "/oauth/consent?request="+url.QueryEscape(id), http.StatusSeeOther)
}

// builderConsentWorkflows applies the same live account and workflow ACL as
// workflow discovery. Selection is revalidated when consent is submitted.
func validateMCPOAuthBuilderSelection(ctx context.Context, claims *UserClaims, scopes, ids []string) error {
	if !slices.Contains(scopes, "builder:chat") {
		if len(ids) != 0 {
			return errors.New("workflow selection requires explicitly requested Builder permission")
		}
		return nil
	}
	// Builder follows the account: no workflow selection. What the connection may edit is decided live, per call, by
	// the account's role and its access to each workflow.
	if len(ids) != 0 {
		return errors.New("Builder follows your own permissions; a workflow selection is not used")
	}
	token := accesstokens.Token{Scopes: scopes, AllWorkflows: true}
	if !token.BuilderAccess() {
		return errors.New("Builder requires companion read/run permissions")
	}
	return nil
}

func (api *StreamingAPI) handleMCPOAuthConsent(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	claims := GetUserFromContext(r.Context())
	if claims == nil || claims.AccessToken != nil || claims.Scope != "" {
		mcpOAuthError(w, http.StatusForbidden, "access_denied")
		return
	}
	store, err := openMCPOAuthStore()
	if err != nil {
		mcpOAuthError(w, http.StatusServiceUnavailable, "server_error")
		return
	}
	defer store.Close()
	id := r.URL.Query().Get("request")
	if len(id) < 20 || len(id) > 100 {
		mcpOAuthError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	requestInfo, err := store.Request(r.Context(), id)
	if err != nil {
		mcpOAuthError(w, http.StatusNotFound, "invalid_request")
		return
	}
	var project *projectMCPConsent
	projectIdentity := ""
	consentScopes := mcpOAuthPersonScopes(claims)
	if audience, bound := projectMCPAudienceForResource(requestInfo.Resource); bound {
		target, err := api.projectMCPTarget(r.Context(), claims, audience)
		if err != nil {
			dashboardError(w, err)
			return
		}
		kind := target.Kind
		if kind == "crew" {
			kind = "work"
		}
		project = &projectMCPConsent{ID: target.ID, Title: target.Title, Kind: kind, Access: audience.Access}
		projectIdentity, err = projectMCPCreationIdentity(r.Context(), audience, target)
		if err != nil {
			dashboardError(w, err)
			return
		}
		consentScopes = audience.scopes()
	}
	if r.Method == http.MethodGet {
		request, err := store.Request(r.Context(), id)
		if err != nil {
			mcpOAuthError(w, http.StatusNotFound, "invalid_request")
			return
		}
		client, err := store.Client(r.Context(), request.ClientID)
		if err != nil {
			log.Printf("[MCP_OAUTH] event=consent_refused client=%s reason=unknown_client redirect_host=%s", request.ClientID, mcpoauth.RedirectHost(request.RedirectURI))
			mcpOAuthError(w, http.StatusNotFound, "invalid_client")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"client_name":          client.Name,
			"redirect_uri":         request.RedirectURI,
			"scopes":               consentScopes,
			"editable_workflows":   []map[string]string{},
			"project":              project,
			"personal_mcp_catchup": personalMCPCatchUpOn(),
			"default_mode":         "read_act",
		})
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32768)
	var input struct {
		Decision    string   `json:"decision"`
		WorkflowIDs []string `json:"workflow_ids"`
		Mode        string   `json:"mode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input.Decision != "approve" && input.Decision != "deny" {
		mcpOAuthError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	mode := strings.TrimSpace(strings.ToLower(input.Mode))
	if mode != "" && mode != "read_act" && mode != "read_only" {
		mcpOAuthError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	request, code, err := store.decideWithMode(r.Context(), id, claims, input.Decision == "approve", projectIdentity, mode == "read_only", input.WorkflowIDs)
	if err != nil {
		var refused *mcpOAuthRefusal
		if errors.As(err, &refused) {
			// The request is still open: say why it was refused instead of a bare "not found".
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_request", "error_description": refused.Error()})
			return
		}
		mcpOAuthError(w, http.StatusNotFound, "invalid_request")
		return
	}
	redirect, _ := url.Parse(request.RedirectURI)
	q := redirect.Query()
	if input.Decision == "approve" {
		q.Set("code", code)
	} else {
		q.Set("error", "access_denied")
	}
	q.Set("state", request.State)
	redirect.RawQuery = q.Encode()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"redirect_url": redirect.String()})
}

func mcpOAuthError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
}

func (api *StreamingAPI) handleMCPOAuthToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	if err := r.ParseForm(); err != nil {
		mcpOAuthError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	resource := r.PostForm.Get("resource")
	if !validMCPResource(resource) {
		mcpOAuthError(w, http.StatusBadRequest, "invalid_target")
		return
	}
	clientID := r.PostForm.Get("client_id")
	if mcpoauth.IsClientIDMetadataURL(clientID) && (r.PostForm.Get("client_secret") != "" || r.Header.Get("Authorization") != "") {
		mcpOAuthError(w, http.StatusUnauthorized, "invalid_client")
		return
	}
	store, err := openMCPOAuthStore()
	if err != nil {
		mcpOAuthError(w, http.StatusServiceUnavailable, "server_error")
		return
	}
	defer store.Close()
	if _, err = store.Client(r.Context(), clientID); err != nil {
		mcpOAuthError(w, http.StatusUnauthorized, "invalid_client")
		return
	}
	var grant mcpOAuthGrant
	var access, refresh string
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		grant, access, refresh, err = store.ExchangeCode(r.Context(), r.PostForm.Get("code"), clientID, r.PostForm.Get("redirect_uri"), resource, r.PostForm.Get("code_verifier"))
	case "refresh_token":
		grant, access, refresh, err = store.Refresh(r.Context(), r.PostForm.Get("refresh_token"), clientID, resource)
	default:
		mcpOAuthError(w, http.StatusBadRequest, "unsupported_grant_type")
		return
	}
	if err != nil {
		if grant.Resource != "" && grant.Resource != resource {
			projectMCPAudit(grant, "resource_mismatch", "token_exchange_audience")
		}
		mcpOAuthError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	if err := api.checkProjectMCPGrant(r.Context(), grant); err != nil {
		_ = store.revokeFamily(r.Context(), grant.FamilyID, grant.UserID, "project_access_changed")
		mcpOAuthError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	projectMCPAudit(grant, "grant_issued", r.PostForm.Get("grant_type"))
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"access_token": access, "token_type": "Bearer", "expires_in": 3600, "refresh_token": refresh, "scope": strings.Join(grant.Scopes, " ")})
}

func authenticateMCPOAuthToken(w http.ResponseWriter, r *http.Request, raw string) (*UserClaims, bool) {
	if !isMCPRequestPath(r.URL.Path) || r.Header.Get("Authorization") == "" {
		mcpOAuthError(w, http.StatusForbidden, "invalid_target")
		return nil, false
	}
	origin, _, ok := mcpOAuthURLs()
	resource := origin + r.URL.Path
	if !ok {
		mcpOAuthError(w, http.StatusServiceUnavailable, "server_error")
		return nil, false
	}
	store, err := openMCPOAuthStore()
	if err != nil {
		mcpOAuthError(w, http.StatusServiceUnavailable, "server_error")
		return nil, false
	}
	defer store.Close()
	grant, err := store.Authenticate(r.Context(), raw)
	if err != nil || grant.Resource != resource || len(grant.Scopes) == 0 {
		if err == nil && grant.Resource != resource {
			projectMCPAudit(grant, "resource_mismatch", "request_audience")
		}
		projectMCPChallenge(w, r)
		mcpOAuthError(w, http.StatusUnauthorized, "invalid_token")
		return nil, false
	}
	claims, err := accessTokenClaims(mcpOAuthTokenForGrant(grant))
	if err != nil {
		projectMCPChallenge(w, r)
		mcpOAuthError(w, http.StatusUnauthorized, "invalid_token")
		return nil, false
	}
	return claims, true
}

func mcpOAuthFamilyActive(ctx context.Context, family string) (mcpOAuthGrant, error) {
	store, err := openMCPOAuthStore()
	if err != nil {
		return mcpOAuthGrant{}, err
	}
	defer store.Close()
	return store.ActiveFamily(ctx, family)
}

func (api *StreamingAPI) handleMCPOAuthConnections(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	claims := GetUserFromContext(r.Context())
	if claims == nil || claims.AccessToken != nil || claims.Scope != "" {
		mcpOAuthError(w, http.StatusForbidden, "access_denied")
		return
	}
	store, err := openMCPOAuthStore()
	if err != nil {
		mcpOAuthError(w, http.StatusServiceUnavailable, "server_error")
		return
	}
	defer store.Close()
	if r.Method == http.MethodDelete {
		id := strings.TrimPrefix(r.URL.Path, mcpOAuthConnectionsPath+"/")
		if id == "" || strings.Contains(id, "/") {
			mcpOAuthError(w, http.StatusBadRequest, "invalid_request")
			return
		}
		if err := store.RevokeFamily(r.Context(), id, claims.UserID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				mcpOAuthError(w, http.StatusNotFound, "not_found")
				return
			}
			mcpOAuthError(w, http.StatusServiceUnavailable, "server_error")
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method == http.MethodPatch {
		id := strings.TrimPrefix(r.URL.Path, mcpOAuthConnectionsPath+"/")
		if id == "" || strings.Contains(id, "/") {
			mcpOAuthError(w, http.StatusBadRequest, "invalid_request")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		var input struct {
			Mode string `json:"mode"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			mcpOAuthError(w, http.StatusBadRequest, "invalid_request")
			return
		}
		mode := strings.TrimSpace(strings.ToLower(input.Mode))
		if mode != "read_only" && mode != "read_act" {
			mcpOAuthError(w, http.StatusBadRequest, "invalid_request")
			return
		}
		updatedMode, updatedScopes, err := store.SetFamilyMode(r.Context(), id, claims.UserID, mode == "read_only", claims)
		if err != nil {
			if errors.Is(err, errMCPOAuthModeImmutable) {
				mcpOAuthError(w, http.StatusBadRequest, "mode_not_supported")
				return
			}
			if errors.Is(err, sql.ErrNoRows) {
				mcpOAuthError(w, http.StatusNotFound, "not_found")
				return
			}
			mcpOAuthError(w, http.StatusServiceUnavailable, "server_error")
			return
		}
		log.Printf("[EXTERNAL_MCP_CATCHUP] event=connection_mode_updated viewer=%s family=%s mode=%s", logUsernameForUserID(claims.UserID), id, updatedMode)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "mode": updatedMode, "scopes": updatedScopes})
		return
	}
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	connections, err := store.Connections(r.Context(), claims.UserID)
	if err != nil {
		mcpOAuthError(w, http.StatusServiceUnavailable, "server_error")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"connections":          connections,
		"personal_mcp_catchup": personalMCPCatchUpOn(),
		"default_mode":         "read_act",
	})
}

// Keep the generic read-and-run scope check identical for PAT and OAuth grants.
func mcpOAuthTokenForGrant(grant mcpOAuthGrant) accesstokens.Token {
	name := "MCP OAuth"
	if grant.ClientID == cliOAuthClientID {
		name = "AgentWorks CLI"
	}
	if audience, bound := projectMCPAudienceForResource(grant.Resource); bound {
		return audience.token(accesstokens.Token{ProjectIdentity: grant.ProjectIdentity, OAuthClientID: grant.ClientID, ID: "oauth-" + grant.FamilyID, Name: "Project MCP", UserID: grant.UserID, Username: grant.Username, Email: grant.Email, Provider: grant.Provider, Scopes: grant.Scopes, ExpiresAt: grant.Expires})
	}
	// A grant with no workflow IDs reaches every workflow the account may use (Builder included, bounded by the
	// account's live role); an older Builder grant keeps the IDs it was given.
	// A person's own sign-in is worked out from the person's CURRENT account on every call, not from what was stored when
	// they signed in, so a connection made earlier gets full access without reconnecting and loses it the moment a role is
	// removed. Bound-agent connections (messaging only) and grants that name workflows keep the scopes they were given.
	scopes := grant.Scopes
	if grant.BoundAgentID == "" && len(grant.WorkflowIDs) == 0 {
		if isMCPReadOnlyScopes(grant.Scopes) {
			scopes = mcpOAuthReadOnlyScopes()
		} else if personSignInScopes(grant.Scopes) {
			scopes = mcpOAuthPersonScopes(&UserClaims{UserID: grant.UserID, Username: grant.Username, Email: grant.Email, Provider: grant.Provider})
		}
	}
	allCrews := slices.Contains(scopes, "dashboards:read") || slices.Contains(scopes, "crews:read") || slices.Contains(scopes, "crews:run") || slices.Contains(scopes, "crews:write")
	return accesstokens.Token{OAuthClientID: grant.ClientID, ID: "oauth-" + grant.FamilyID, Name: name, UserID: grant.UserID, Username: grant.Username, Email: grant.Email, Provider: grant.Provider, Scopes: scopes, WorkflowIDs: slices.Clone(grant.WorkflowIDs), AllWorkflows: len(grant.WorkflowIDs) == 0 && grant.BoundAgentID == "", AllCrews: allCrews, ExpiresAt: grant.Expires, BoundAgentName: grant.BoundAgentName, BoundAgentID: grant.BoundAgentID}
}
