package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/caplayerproduct"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	stdpath "path"
	"strings"
	"time"
)

// Vault management uses the same authenticated identity and role checks as
// the rest of the product. The gateway service credential stays on the server.
func (api *StreamingAPI) handleCapLayerAdmin(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	if claims == nil {
		writeUsersError(w, http.StatusUnauthorized, "sign in to the product")
		return
	}
	// Vault readers may read (GET) only allowlisted read-only admin views; only managers change anything.
	isManager := currentUserIsAdmin(r) && userAllowedProduct(claims, "mcp-gateway")
	level := vaultPersonLevel(claims.UserID)
	if !isManager && !(level == vaultRead && r.Method == http.MethodGet) {
		writeUsersError(w, http.StatusForbidden, "Vault management requires an administrator account")
		return
	}
	path, ok := normalizeCapLayerAdminPath(r.URL)
	if !ok {
		log.Printf("[CAPLAYER_ADMIN] actor=%s method=%s raw_path=%q blocked=invalid_path", logUsernameForUserID(claims.UserID), r.Method, r.URL.Path)
		http.NotFound(w, r)
		return
	}
	if isCapLayerHostOnlyPath(path) {
		log.Printf("[CAPLAYER_ADMIN] actor=%s method=%s path=%s blocked=host_only_path", logUsernameForUserID(claims.UserID), r.Method, path)
		http.NotFound(w, r)
		return
	}
	if !isManager && !vaultReaderAdminGETAllowed(path) {
		log.Printf("[CAPLAYER_ADMIN] actor=%s method=%s path=%s blocked=vault_reader_path_not_allowed", logUsernameForUserID(claims.UserID), r.Method, path)
		writeUsersError(w, http.StatusForbidden, "Vault management requires an administrator account")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && companyKeysOn() && isGroupSecretGrantAdminPath(path) {
		log.Printf("[CAPLAYER_ADMIN] actor=%s method=%s path=%s blocked=company_keys_active", logUsernameForUserID(claims.UserID), r.Method, path)
		writeUsersError(w, http.StatusBadRequest, errCompanyKeysGroups.Error())
		return
	}
	// User accounts and roles belong to the existing directory. Gateway user
	// records only bind these identities to tool access groups.
	if path == "/api/admin/users" {
		if r.Method != http.MethodGet {
			writeUsersError(w, http.StatusMethodNotAllowed, "manage accounts in Users & access")
			return
		}
		directoryUsers, err := vaultDirectoryUsers(claims)
		if err != nil {
			writeUsersError(w, http.StatusServiceUnavailable, "user directory unavailable")
			return
		}
		users := make([]map[string]string, 0, len(directoryUsers))
		for _, user := range directoryUsers {
			users = append(users, map[string]string{"ID": user.ID, "Email": user.Email, "WorkspaceID": ""})
		}
		writeUsersJSON(w, http.StatusOK, map[string]any{"users": users})
		return
	}
	target, secret, err := capLayerServiceConfig()
	if err != nil {
		writeUsersError(w, http.StatusServiceUnavailable, "Vault service is not configured")
		return
	}
	if r.Method == http.MethodPost && strings.HasPrefix(path, "/api/admin/groups/") && strings.HasSuffix(path, "/members") {
		data, err := io.ReadAll(io.LimitReader(r.Body, 65537))
		if err != nil || len(data) > 65536 {
			writeUsersError(w, http.StatusBadRequest, "invalid membership request")
			return
		}
		var in struct {
			UserID string `json:"user_id"`
		}
		if json.Unmarshal(data, &in) != nil || in.UserID == "" {
			writeUsersError(w, http.StatusBadRequest, "user_id is required")
			return
		}
		dir, err := readUserDirectoryFile()
		if err != nil {
			writeUsersError(w, http.StatusServiceUnavailable, "user directory unavailable")
			return
		}
		user := dir.byID(in.UserID)
		if user == nil && !IsMultiUserMode() && in.UserID == claims.UserID {
			user = &UserRecord{ID: claims.UserID, Email: claims.Email}
		}
		if user == nil || user.Disabled {
			writeUsersError(w, http.StatusBadRequest, "select an active product user")
			return
		}
		if err := vaultSyncDirectoryUser(r.Context(), user.ID, user.Email); errors.Is(err, errVaultServiceUnavailable) {
			writeUsersError(w, http.StatusBadGateway, "Vault service unavailable")
			return
		} else if err != nil {
			writeUsersError(w, http.StatusBadGateway, "could not bind the product identity")
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(data))
		r.ContentLength = int64(len(data))
	}
	deletingConnectionID := ""
	if r.Method == http.MethodDelete && strings.HasPrefix(path, "/api/admin/connectors/") {
		id := strings.TrimPrefix(path, "/api/admin/connectors/")
		if vaultConnectionID.MatchString(id) {
			deletingConnectionID = id
		}
	}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.URL.Path = strings.TrimRight(target.Path, "/") + path
			pr.Out.URL.RawPath = ""
			query := pr.Out.URL.Query()
			query.Del("token")
			query.Del("access_token")
			pr.Out.URL.RawQuery = query.Encode()
			// Never forward browser cookies, its JWT, or client-supplied identity headers.
			headers := make(http.Header)
			headers.Set("Accept", r.Header.Get("Accept"))
			headers.Set("Content-Type", r.Header.Get("Content-Type"))
			headers.Set("Authorization", "Bearer "+secret)
			headers.Set("X-CapLayer-Actor", claims.UserID)
			pr.Out.Header = headers
		},
		Transport: capLayerTransport,
		ModifyResponse: func(resp *http.Response) error {
			if r.Method != http.MethodGet && r.Method != http.MethodHead && resp.StatusCode >= 200 && resp.StatusCode < 300 {
				invalidateCrewTeamVaultDisplays()
			}
			if deletingConnectionID != "" && resp.StatusCode >= 200 && resp.StatusCode < 300 {
				mutex := platformMCPOAuthMutex("vault:" + deletingConnectionID)
				mutex.Lock()
				advanceVaultOAuthGeneration(deletingConnectionID)
				removeVaultCredentialFiles(deletingConnectionID)
				mutex.Unlock()
			}
			resp.Header.Del("Set-Cookie")
			// A service credential failure is a deployment error, not a failed
			// product login. Avoid sending the browser into an auth retry loop.
			if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
				resp.Body.Close()
				body := `{"error":"Vault service authentication is not configured correctly"}`
				resp.Body = io.NopCloser(strings.NewReader(body))
				resp.StatusCode = http.StatusBadGateway
				resp.ContentLength = int64(len(body))
				resp.Header.Del("Content-Length")
				resp.Header.Set("Content-Type", "application/json")
			}
			// Administrative service redirects must not send the browser elsewhere.
			if resp.StatusCode >= 300 && resp.StatusCode < 400 {
				return errors.New("unexpected gateway redirect")
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			writeUsersError(w, http.StatusBadGateway, "Vault service unavailable")
		},
	}
	proxy.ServeHTTP(w, r)
}

func normalizeCapLayerAdminPath(u *url.URL) (string, bool) {
	if u == nil {
		return "", false
	}
	for _, raw := range []string{u.Path, u.RawPath} {
		lower := strings.ToLower(raw)
		if strings.Contains(lower, "..") || strings.Contains(lower, "\\") ||
			strings.Contains(lower, "%2e") || strings.Contains(lower, "%2f") || strings.Contains(lower, "%5c") {
			return "", false
		}
	}
	if !strings.HasPrefix(u.Path, "/api/caplayer/") {
		return "", false
	}
	trimmed := strings.TrimPrefix(u.Path, "/api/caplayer")
	cleaned := stdpath.Clean(trimmed)
	if !strings.HasPrefix(cleaned, "/api/admin/") || cleaned != strings.TrimRight(trimmed, "/") {
		return "", false
	}
	return cleaned, true
}

func isCapLayerHostOnlyPath(path string) bool {
	return path == "/api/admin/users/sync" ||
		path == "/api/admin/crew-vaults" || strings.HasPrefix(path, "/api/admin/crew-vaults/") ||
		path == "/api/admin/team-vaults" || strings.HasPrefix(path, "/api/admin/team-vaults/") ||
		strings.HasPrefix(path, "/api/admin/runtime/")
}

func isGroupSecretGrantAdminPath(path string) bool {
	parts := strings.Split(strings.TrimPrefix(path, "/api/admin/"), "/")
	if len(parts) == 3 && parts[0] == "groups" && parts[1] != "" && parts[2] == "secrets" {
		return true
	}
	if len(parts) == 3 && parts[0] == "secrets" && parts[1] != "" && parts[2] == "grants" {
		return true
	}
	return false
}

// vaultReaderAdminGETAllowed lists the exact read-only /api/admin/... paths a
// VaultReader may inspect through /api/caplayer.
func vaultReaderAdminGETAllowed(path string) bool {
	switch path {
	case "/api/admin/users",
		"/api/admin/setup/status",
		"/api/admin/groups",
		"/api/admin/connectors",
		"/api/admin/tools",
		"/api/admin/grants",
		"/api/admin/audit",
		"/api/admin/audit/settings",
		"/api/admin/usage",
		"/api/admin/catalog",
		"/api/admin/access/packages",
		"/api/admin/access/history",
		"/api/admin/secrets":
		return true
	}
	parts := strings.Split(strings.TrimPrefix(path, "/api/admin/"), "/")
	if len(parts) == 3 && parts[1] != "" {
		switch {
		case parts[0] == "groups" && (parts[2] == "members" || parts[2] == "servers" || parts[2] == "permissions" || parts[2] == "secrets" || parts[2] == "keys"):
			return true
		case parts[0] == "tools" && parts[2] == "versions":
			return true
		case parts[0] == "secrets" && parts[2] == "grants":
			return true
		}
	}
	return false
}

func gatewayServiceURL() (*url.URL, error) {
	target, err := url.Parse(strings.TrimSpace(os.Getenv("CAPLAYER_SERVICE_URL")))
	if err != nil || target.Host == "" || target.User != nil || target.RawQuery != "" || target.Fragment != "" {
		return nil, errors.New("invalid service URL")
	}
	ip := net.ParseIP(target.Hostname())
	loopback := target.Hostname() == "localhost" || (ip != nil && ip.IsLoopback())
	if target.Scheme != "https" && !(target.Scheme == "http" && loopback) {
		return nil, errors.New("service requires HTTPS or loopback")
	}
	return target, nil
}

func capLayerServiceConfig() (*url.URL, string, error) {
	if !productEnabled("mcp-gateway") {
		return nil, "", errors.New("Vault is unavailable in this installation")
	}
	return gatewayAdminServiceConfig()
}

// Internal directory synchronization belongs to the shared host, independently
// of whether the Vault product surface is enabled. Browser Vault routes retain
// their separate product/role gates through capLayerServiceConfig.
func gatewayAdminServiceConfig() (*url.URL, string, error) {
	target, err := gatewayServiceURL()
	if err != nil {
		return nil, "", err
	}
	secret := strings.TrimSpace(os.Getenv("CAPLAYER_SERVICE_TOKEN"))
	if file := strings.TrimSpace(os.Getenv("CAPLAYER_SERVICE_TOKEN_FILE")); file != "" {
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, "", err
		}
		secret = strings.TrimSpace(string(data))
	}
	if len(secret) < 32 {
		return nil, "", errors.New("missing service credential")
	}
	return target, secret, nil
}

var capLayerTransport = &http.Transport{
	Proxy:                 http.ProxyFromEnvironment,
	DialContext:           (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
	ForceAttemptHTTP2:     true,
	MaxIdleConns:          64,
	MaxIdleConnsPerHost:   64,
	IdleConnTimeout:       90 * time.Second,
	TLSHandshakeTimeout:   5 * time.Second,
	ExpectContinueTimeout: 1 * time.Second,
	ResponseHeaderTimeout: 90 * time.Second,
}

// capLayerAgentAccess does not trust the model, a browser role, or a stale
// session. Administrator access is checked on every individual tool call.
func capLayerAgentAccess(ctx context.Context, userID, operation string, arguments json.RawMessage) (string, error) {
	claims := &UserClaims{UserID: userID}
	if level := vaultPersonLevel(userID); level == vaultNone || (level == vaultRead && !vaultReadOperations["manage_vault_access"][operation]) {
		return "", errors.New("Vault management requires an administrator account")
	}
	switch operation {
	case "list_users":
		var empty struct{}
		decoder := json.NewDecoder(bytes.NewReader(arguments))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&empty) != nil || decoder.Decode(&struct{}{}) != io.EOF || len(bytes.TrimSpace(arguments)) == 0 || bytes.TrimSpace(arguments)[0] != '{' {
			return "", errors.New("list_users requires an empty arguments object")
		}
		users, err := vaultDirectoryUsers(claims)
		if err != nil {
			return "", errors.New("user directory unavailable")
		}
		data, err := json.Marshal(map[string]any{"users": users})
		return string(data), err
	case "inspect_environment", "inspect_group", "inspect_user", "remove_group_mcp", "inspect_tool", "save_permissions", "connect_server":
	default:
		return "", errors.New("unsupported Vault operation")
	}
	payload, err := json.Marshal(map[string]any{"operation": operation, "arguments": arguments})
	if err != nil {
		return "", err
	}
	result, err := capLayerAgentRequest(ctx, userID, "/api/admin/setup/tool", payload)
	if err != nil || (operation != "inspect_environment" && operation != "inspect_group") {
		return result, err
	}
	users, err := vaultDirectoryUsers(claims)
	if err != nil {
		return "", errors.New("user directory unavailable")
	}
	var environment map[string]any
	if err := json.Unmarshal([]byte(result), &environment); err != nil || environment == nil {
		return "", errors.New("invalid Vault environment response")
	}
	if operation == "inspect_environment" {
		environment["users"] = users
	} else {
		var membership struct {
			Members []string `json:"members"`
		}
		if err := json.Unmarshal([]byte(result), &membership); err != nil {
			return "", errors.New("invalid Vault group membership response")
		}
		memberIDs := map[string]bool{}
		for _, id := range membership.Members {
			memberIDs[id] = true
		}
		active := []vaultDirectoryUser{}
		activeIDs := []string{}
		for _, user := range users {
			if memberIDs[user.ID] {
				active = append(active, user)
				activeIDs = append(activeIDs, user.ID)
			}
		}
		environment["stored_member_count"] = len(membership.Members)
		environment["members"] = activeIDs
		environment["active_members"] = active
		environment["active_member_count"] = len(active)
	}
	data, err := json.Marshal(environment)
	return string(data), err
}

func capLayerAgentRequest(ctx context.Context, userID, path string, payload json.RawMessage) (string, error) {
	if level := vaultPersonLevel(userID); level == vaultNone || (level == vaultRead && !vaultReadAgentRequest(path, payload)) {
		return "", errors.New("Vault management requires an administrator account")
	}
	// A change made by an agent tool refreshes Team cards the way a change from the Vault screen does.
	status, body, err := vaultServiceCall{Method: http.MethodPost, Path: path, Body: payload, Actor: userID, Timeout: 90 * time.Second, Limit: 2 * 1024 * 1024, ProductGate: true, Changes: !vaultReadAgentRequest(path, payload)}.do(ctx)
	switch {
	case errors.Is(err, errVaultServiceNotConfigured), errors.Is(err, errVaultServiceUnavailable):
		return "", err
	case err != nil:
		return "", errVaultResponseTooLarge
	}
	if status < 200 || status >= 300 {
		if status == 401 || status == 403 {
			return "", errors.New("Vault service authentication failed")
		}
		return "", fmt.Errorf("Vault operation failed (%d): %s", status, body)
	}
	return string(body), nil
}

func canUseCapLayerProfile(ctx context.Context, profileID string) bool {
	if profileID != caplayerproduct.ProfileID {
		return true
	}
	// Readers get the Vault chat too; its tools refuse them every change.
	claims := GetUserFromContext(ctx)
	return claims != nil && vaultPersonLevel(claims.UserID) != vaultNone
}
