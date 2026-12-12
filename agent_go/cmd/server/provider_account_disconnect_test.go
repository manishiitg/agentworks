package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/mcpagent/llm"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// Issue #5375: disconnecting a company account stops Mac app lending and clears
// any admin-saved provider key in one request; non-admins are refused with 403.
func TestProviderAccountSignOutCompanyDisconnect(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_API_KEY", "")
	env := newProviderAccountsEnv(t, "")

	if err := SaveProviderKeys(context.Background(), &StoredProviderKeys{CodexCLI: "sk-test-company-key"}); err != nil {
		t.Fatalf("save provider keys: %v", err)
	}
	lendPath := lendFile("codex-cli")
	if lendPath == "" {
		t.Fatal("lendFile returned empty path")
	}
	if err := os.MkdirAll(filepath.Dir(lendPath), 0o700); err != nil {
		t.Fatalf("mkdir lend dir: %v", err)
	}
	if err := os.WriteFile(lendPath, []byte("2026-12-02T00:00:00Z\n"), 0o600); err != nil {
		t.Fatalf("write lend file: %v", err)
	}

	body := map[string]any{"include_mac_app": true, "clear_saved_key": true}
	vars := map[string]string{"connectionID": "global:codex-cli"}

	// Non-admin must be refused and leave both the lend file and saved key intact.
	w := env.do(t, env.api.handleProviderAccountSignOut, http.MethodPost, "/api/provider-connections/global:codex-cli/sign-out", "alice", body, vars)
	if w.Code != http.StatusForbidden {
		t.Fatalf("non-admin disconnect: got %d, want 403 (%s)", w.Code, w.Body.String())
	}
	if !lendingOn("codex-cli") {
		t.Fatal("non-admin refusal removed lend file")
	}
	if keys, err := LoadProviderKeys(context.Background()); err != nil || keys == nil || keys.CodexCLI == "" {
		t.Fatalf("non-admin refusal cleared saved key: keys=%+v err=%v", keys, err)
	}

	// Admin disconnect clears lend file and saved key in one step.
	w = env.do(t, env.api.handleProviderAccountSignOut, http.MethodPost, "/api/provider-connections/global:codex-cli/sign-out", "admin", body, vars)
	if w.Code != http.StatusOK {
		t.Fatalf("admin disconnect: got %d, want 200 (%s)", w.Code, w.Body.String())
	}
	var resp struct {
		SignedOut     bool `json:"signed_out"`
		MacAppStopped bool `json:"mac_app_stopped"`
		KeyCleared    bool `json:"key_cleared"`
		EnvManaged    bool `json:"env_managed"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v (%s)", err, w.Body.String())
	}
	if !resp.SignedOut || !resp.MacAppStopped || !resp.KeyCleared || resp.EnvManaged {
		t.Fatalf("unexpected disconnect response: %+v", resp)
	}
	if lendingOn("codex-cli") {
		t.Fatal("lend file still exists after admin disconnect")
	}
	if keys, err := LoadProviderKeys(context.Background()); err != nil {
		t.Fatalf("load keys after disconnect: %v", err)
	} else if keys != nil && keys.CodexCLI != "" {
		t.Fatal("admin-saved CodexCLI key was not cleared")
	}
}

// Issue #5375: GET /api/provider-connections?refresh=true clears the per-user
// company sync throttle and negative cache so remote disconnects reflect at once.
func TestProviderConnectionsRefreshClearsSyncCache(t *testing.T) {
	env := newProviderAccountsEnv(t, "")
	companySync.Lock()
	companySync.at["alice"] = time.Now()
	companySync.Unlock()
	negKey := "alice\x00conn-1\x00codex-cli"
	companyNotOffered.Store(negKey, time.Now())
	t.Cleanup(func() { forgetCompanySync("alice") })

	w := env.do(t, env.api.handleProviderConnections, http.MethodGet, "/api/provider-connections?refresh=true", "alice", nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("refresh provider connections: got %d, want 200 (%s)", w.Code, w.Body.String())
	}
	if _, stillCached := companyNotOffered.Load(negKey); stillCached {
		t.Fatal("companyNotOffered entry was not cleared by refresh=true")
	}
	companySync.Lock()
	_, stillThrottled := companySync.at["alice"]
	companySync.Unlock()
	if stillThrottled {
		t.Fatal("companySync throttle was not cleared by refresh=true")
	}
}

// Issue #5440: promoting an admin's own server_login account moves the login
// file from their personal model proxy to the company proxy, enables Mac app
// lending, and deletes the personal record; non-admins are refused with 403.
func TestPromoteServerLoginToCompany(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	env := newProviderAccountsEnv(t, "")

	rec, err := ensureServerLoginAccount(context.Background(), "admin", "codex-cli")
	if err != nil {
		t.Fatalf("ensureServerLoginAccount: %v", err)
	}
	personalDir, err := modelProxyFor("admin").dir()
	if err != nil {
		t.Fatalf("personal proxy dir: %v", err)
	}
	loginJSON := `{"type":"codex","email":"owner@example.com","access_token":"tok","refresh_token":"ref"}`
	srcFile := filepath.Join(personalDir, "auth", "codex-owner@example.com.json")
	if err := os.WriteFile(srcFile, []byte(loginJSON), 0o600); err != nil {
		t.Fatalf("write personal login: %v", err)
	}

	vars := map[string]string{"connectionID": rec.ID}
	// Non-admin must be refused with 403.
	w := env.do(t, env.api.handlePromoteServerLoginToCompany, http.MethodPost, "/api/provider-connections/"+rec.ID+"/promote-to-company", "alice", nil, vars)
	if w.Code != http.StatusForbidden {
		t.Fatalf("non-admin promote: got %d, want 403 (%s)", w.Code, w.Body.String())
	}

	// Admin owner succeeds.
	w = env.do(t, env.api.handlePromoteServerLoginToCompany, http.MethodPost, "/api/provider-connections/"+rec.ID+"/promote-to-company", "admin", nil, vars)
	if w.Code != http.StatusOK {
		t.Fatalf("admin promote: got %d, want 200 (%s)", w.Code, w.Body.String())
	}
	var resp struct {
		Promoted         bool   `json:"promoted"`
		CompanyAccountID string `json:"company_account_id"`
		SignedInAs       string `json:"signed_in_as"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !resp.Promoted || resp.CompanyAccountID != "global:codex-cli" || resp.SignedInAs != "owner@example.com" {
		t.Fatalf("unexpected promote response: %+v", resp)
	}
	if !lendingOn("codex-cli") {
		t.Fatal("lend file was not created by promote")
	}
	if got := modelProxyFor("admin").signedInAs("codex-cli"); got != "" {
		t.Fatalf("personal proxy still has login after promote: %q", got)
	}
	if got := companyProxy.signedInAs("codex-cli"); got != "owner@example.com" {
		t.Fatalf("company proxy signedInAs = %q, want owner@example.com", got)
	}
	records, err := loadProviderConnections(context.Background())
	if err != nil {
		t.Fatalf("loadProviderConnections: %v", err)
	}
	for _, r := range records {
		if r.ID == rec.ID {
			t.Fatal("personal server_login record still exists after promote")
		}
	}
}

// Issue #5477: personal server_login accounts can be shared with chosen people,
// and the ai_accounts tool lets owners share their accounts and admins promote
// a personal server login to company and assign users.
func TestAIAccountsToolShareAndPromote(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	env := newProviderAccountsEnv(t, "")

	callTool := func(user string, args map[string]any) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/external/v1/call", nil)
		req = req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: user, Username: user}))
		w := httptest.NewRecorder()
		env.api.externalProviderAccountsCall(w, req, args)
		return w
	}

	// 1. Regular user Alice shares her personal server_login with Bob.
	aliceRec, err := ensureServerLoginAccount(context.Background(), "alice", "codex-cli")
	if err != nil {
		t.Fatalf("ensureServerLoginAccount alice: %v", err)
	}
	w := callTool("alice", map[string]any{
		"action":     "share",
		"account_id": aliceRec.ID,
		"access":     "people",
		"users":      []any{"bob"},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("alice share personal server_login: got %d, want 200 (%s)", w.Code, w.Body.String())
	}

	// Bob sees Alice's shared server_login as usable.
	w = callTool("bob", map[string]any{"action": "list"})
	if w.Code != http.StatusOK {
		t.Fatalf("bob list: got %d (%s)", w.Code, w.Body.String())
	}
	var listResp struct {
		Accounts []map[string]any `json:"accounts"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode bob list: %v", err)
	}
	foundShared := false
	for _, a := range listResp.Accounts {
		if a["id"] == aliceRec.ID && a["whose"] == "shared_with_you" && a["can_use"] == true {
			foundShared = true
		}
	}
	if !foundShared {
		t.Fatalf("bob did not see alice's shared server_login as usable: %+v", listResp.Accounts)
	}

	// Bob cannot change Alice's account sharing.
	w = callTool("bob", map[string]any{
		"action":     "share",
		"account_id": aliceRec.ID,
		"access":     "private",
	})
	if w.Code < 400 {
		t.Fatalf("bob share alice's account: got %d, want 4xx", w.Code)
	}

	// Credential replacement on server_login is still refused with 400.
	w = env.do(t, env.api.handleProviderConnection, http.MethodPatch, "/api/provider-connections/"+aliceRec.ID, "alice", map[string]any{"credential": "sk-bad"}, map[string]string{"connectionID": aliceRec.ID})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("server_login credential patch: got %d, want 400", w.Code)
	}

	// Non-admin cannot promote or share a company account.
	w = callTool("alice", map[string]any{"action": "promote_to_company", "account_id": aliceRec.ID})
	if w.Code != http.StatusForbidden {
		t.Fatalf("non-admin promote_to_company: got %d, want 403 (%s)", w.Code, w.Body.String())
	}
	w = callTool("alice", map[string]any{"action": "share", "account_id": "global:codex-cli", "access": "all"})
	if w.Code != http.StatusForbidden {
		t.Fatalf("non-admin share global:codex-cli: got %d, want 403 (%s)", w.Code, w.Body.String())
	}

	// 2. Admin promotes own server_login to company and assigns Bob.
	adminRec, err := ensureServerLoginAccount(context.Background(), "admin", "codex-cli")
	if err != nil {
		t.Fatalf("ensureServerLoginAccount admin: %v", err)
	}
	personalDir, err := modelProxyFor("admin").dir()
	if err != nil {
		t.Fatalf("personal proxy dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(personalDir, "auth", "codex-admin@example.com.json"), []byte(`{"type":"codex","email":"admin@example.com","access_token":"tok","refresh_token":"ref"}`), 0o600); err != nil {
		t.Fatalf("write admin login: %v", err)
	}
	w = callTool("admin", map[string]any{"action": "promote_to_company", "account_id": adminRec.ID})
	if w.Code != http.StatusOK {
		t.Fatalf("admin promote_to_company: got %d, want 200 (%s)", w.Code, w.Body.String())
	}
	w = callTool("admin", map[string]any{
		"action":     "share",
		"account_id": "global:codex-cli",
		"access":     "people",
		"users":      []any{"bob"},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("admin share global:codex-cli: got %d, want 200 (%s)", w.Code, w.Body.String())
	}
	w = callTool("admin", map[string]any{"action": "list"})
	if w.Code != http.StatusOK {
		t.Fatalf("admin list: got %d (%s)", w.Code, w.Body.String())
	}
	listResp.Accounts = nil
	if err := json.Unmarshal(w.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode admin list: %v", err)
	}
	foundCompany := false
	for _, a := range listResp.Accounts {
		if a["id"] == "global:codex-cli" && a["access"] == "people" {
			if users, ok := a["shared_with_users"].([]any); ok && len(users) == 1 && users[0] == "bob" {
				foundCompany = true
			}
		}
	}
	if !foundCompany {
		t.Fatalf("admin list missing global:codex-cli with access=people for bob: %+v", listResp.Accounts)
	}
}

// Issue #5487: ai_accounts exposes set_models, set_limits, and usage for
// company accounts (admin only) and set_models for personal accounts (owner).
func TestAIAccountsToolModelsAndLimits(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	previousAppend := codeAdminAuditAppend
	codeAdminAuditAppend = func(_ context.Context, _, _ string) error { return nil }
	t.Cleanup(func() { codeAdminAuditAppend = previousAppend })
	env := newProviderAccountsEnv(t, "")
	ids := providerModelIDs("codex-cli")
	if len(ids) == 0 {
		t.Fatal("codex-cli catalog is empty")
	}
	model := ids[0]

	callTool := func(user string, args map[string]any) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/external/v1/call", nil)
		req = req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: user, Username: user}))
		w := httptest.NewRecorder()
		env.api.externalProviderAccountsCall(w, req, args)
		return w
	}

	// Owner restricts models on their personal server_login; non-owner is refused.
	aliceRec, err := ensureServerLoginAccount(context.Background(), "alice", "codex-cli")
	if err != nil {
		t.Fatalf("ensureServerLoginAccount alice: %v", err)
	}
	if w := callTool("alice", map[string]any{"action": "set_models", "account_id": aliceRec.ID, "models": []any{model}}); w.Code != http.StatusOK {
		t.Fatalf("alice set_models own account: got %d, want 200 (%s)", w.Code, w.Body.String())
	}
	if w := callTool("bob", map[string]any{"action": "set_models", "account_id": aliceRec.ID, "models": []any{}}); w.Code < 400 {
		t.Fatalf("bob set_models alice's account: got %d, want 4xx", w.Code)
	}

	// Non-admin is refused 403 on company set_models, set_limits, and usage.
	if w := callTool("alice", map[string]any{"action": "set_models", "account_id": "global:codex-cli", "models": []any{model}}); w.Code != http.StatusForbidden {
		t.Fatalf("non-admin set_models global:codex-cli: got %d, want 403 (%s)", w.Code, w.Body.String())
	}
	if w := callTool("alice", map[string]any{"action": "set_limits", "account_id": "global:codex-cli", "daily": float64(50000)}); w.Code != http.StatusForbidden {
		t.Fatalf("non-admin set_limits global:codex-cli: got %d, want 403 (%s)", w.Code, w.Body.String())
	}
	if w := callTool("alice", map[string]any{"action": "usage", "account_id": "global:codex-cli"}); w.Code != http.StatusForbidden {
		t.Fatalf("non-admin usage: got %d, want 403 (%s)", w.Code, w.Body.String())
	}

	// Admin sets allowed models and token limits on global:codex-cli; list & usage reflect both.
	if w := callTool("admin", map[string]any{"action": "set_models", "account_id": "global:codex-cli", "models": []any{model}}); w.Code != http.StatusOK {
		t.Fatalf("admin set_models global:codex-cli: got %d, want 200 (%s)", w.Code, w.Body.String())
	}
	if w := callTool("admin", map[string]any{"action": "set_limits", "account_id": "global:codex-cli", "daily": float64(50000), "weekly": float64(200000)}); w.Code != http.StatusOK {
		t.Fatalf("admin set_limits global:codex-cli: got %d, want 200 (%s)", w.Code, w.Body.String())
	}
	w := callTool("admin", map[string]any{"action": "list"})
	if w.Code != http.StatusOK {
		t.Fatalf("admin list: got %d (%s)", w.Code, w.Body.String())
	}
	var listResp struct {
		Accounts []map[string]any `json:"accounts"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode admin list: %v", err)
	}
	found := false
	for _, a := range listResp.Accounts {
		if a["id"] != "global:codex-cli" {
			continue
		}
		models, _ := a["allowed_models"].([]any)
		limits, _ := a["token_limits"].(map[string]any)
		if len(models) == 1 && models[0] == model && limits != nil && limits["daily"] == float64(50000) && limits["weekly"] == float64(200000) {
			found = true
		}
	}
	if !found {
		t.Fatalf("admin list missing allowed_models/token_limits on global:codex-cli: %+v", listResp.Accounts)
	}
	if w := callTool("admin", map[string]any{"action": "usage", "account_id": "global:codex-cli"}); w.Code != http.StatusOK {
		t.Fatalf("admin usage: got %d, want 200 (%s)", w.Code, w.Body.String())
	}
}

// Issue #5521: when companyProxy holds a company login (e.g. promoted from a personal
// server login), Mac lending prefers companyProxy over a stale env key, status and
// providerAuthConfigured report signed_in with the proxy identity, and online server
// turns on global:<provider> route through the loopback company-server-proxy relay.
func TestCompanyProxyGlobalAccountRoutingAndStatus(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_API_KEY", "sk-stale-invalidated-key")
	env := newProviderAccountsEnv(t, "")
	companyProxy.signOut("codex-cli")
	t.Cleanup(func() { companyProxy.signOut("codex-cli") })

	companyDir, err := companyProxy.dir()
	if err != nil {
		t.Fatalf("companyProxy.dir: %v", err)
	}
	loginJSON := []byte(`{"type":"codex","email":"company@example.com","access_token":"tok","refresh_token":"ref"}`)
	if err := os.WriteFile(filepath.Join(companyDir, "auth", "codex-company@example.com.json"), loginJSON, 0o600); err != nil {
		t.Fatalf("write company proxy login: %v", err)
	}

	// 1. companyLendsDirectly must prefer companyProxy over stale CODEX_API_KEY.
	if got := companyLendsDirectly(context.Background(), "codex-cli"); got != "" {
		t.Fatalf("companyLendsDirectly with proxy login: got %q, want empty (use companyProxy)", got)
	}

	// 2. providerAuthConfigured and checkProviderAccountStatus report signed_in with proxy email.
	if configured, src := providerAuthConfigured("codex-cli", nil); !configured || src != "Company model proxy login" {
		t.Fatalf("providerAuthConfigured: got (%v, %q), want (true, Company model proxy login)", configured, src)
	}
	st := checkProviderAccountStatus(context.Background(), providerAccountTarget{ID: "global:codex-cli", Provider: "codex-cli", Server: true}, false)
	if st.State != "signed_in" || st.Identity != "company@example.com" {
		t.Fatalf("checkProviderAccountStatus: got %+v, want signed_in company@example.com", st)
	}

	// 3. withConnectionResolver routes global:codex-cli turns through company-server-proxy and clears stale CodexCLI.
	stale := "sk-stale-invalidated-key"
	resolvedKeys := env.api.withConnectionResolver(&llm.ProviderAPIKeys{CodexCLI: &stale}, providerAccountScope{Principal: "admin"})
	turnKeys, err := resolvedKeys.ResolveConnection(context.Background(), llm.ProviderCodexCLI, "global:codex-cli")
	if err != nil {
		t.Fatalf("ResolveConnection global:codex-cli: %v", err)
	}
	if turnKeys.CodexCLI != nil {
		t.Fatalf("expected stale CodexCLI to be cleared, got %q", *turnKeys.CodexCLI)
	}
	baseURL := turnKeys.RuntimeEnvironment[llmtypes.CodexBaseURLKey]
	if !strings.HasSuffix(baseURL, "/api/company-server-proxy/codex-cli/v1") {
		t.Fatalf("CodexBaseURLKey: got %q, want suffix /api/company-server-proxy/codex-cli/v1", baseURL)
	}
	authBytes, err := os.ReadFile(filepath.Join(turnKeys.RuntimeEnvironment["CODEX_HOME"], "auth.json"))
	if err != nil {
		t.Fatalf("read proxy auth.json: %v", err)
	}
	if !strings.Contains(string(authBytes), companyServerProxyPlaceholder()) {
		t.Fatalf("auth.json missing server proxy placeholder")
	}

	// 4. AuthMiddleware exempts /api/company-server-proxy/ (handler enforces loopback + placeholder key).
	if !shouldSkipAuth("/api/company-server-proxy/codex-cli/v1/responses") {
		t.Fatal("expected /api/company-server-proxy/ to bypass JWT auth middleware")
	}

	req := httptest.NewRequest(http.MethodGet, "/api/company-server-proxy/codex-cli/v1/models", nil)
	req.RemoteAddr = "203.0.113.10:12345"
	req = mux.SetURLVars(req, map[string]string{"provider": "codex-cli", "path": "models"})
	w := httptest.NewRecorder()
	env.api.handleCompanyServerModelProxy(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("non-loopback request: got %d, want 403", w.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/company-server-proxy/codex-cli/v1/models", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set("Authorization", "Bearer wrong-key")
	req = mux.SetURLVars(req, map[string]string{"provider": "codex-cli", "path": "models"})
	w = httptest.NewRecorder()
	env.api.handleCompanyServerModelProxy(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("wrong placeholder key: got %d, want 401", w.Code)
	}
}

// Issue #5532: admins can cap max_effort on a company account (global:<provider>);
// non-admins are refused, list reports it, and effort clamping rewrites higher or
// unset effort levels on both online turns and proxied requests.
func TestCompanyAccountMaxEffort(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	env := newProviderAccountsEnv(t, "")
	callTool := func(user string, args map[string]any) *httptest.ResponseRecorder {
		return env.do(t, func(w http.ResponseWriter, r *http.Request) {
			env.api.externalProviderAccountsCall(w, r, args)
		}, http.MethodPost, "/api/external/v1/call", user, args, nil)
	}

	if w := callTool("alice", map[string]any{"action": "set_limits", "account_id": "global:codex-cli", "max_effort": "medium"}); w.Code != http.StatusForbidden {
		t.Fatalf("non-admin set_limits max_effort: got %d, want 403 (%s)", w.Code, w.Body.String())
	}
	if w := callTool("admin", map[string]any{"action": "set_limits", "account_id": "global:codex-cli", "max_effort": "turbo"}); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid max_effort: got %d, want 400 (%s)", w.Code, w.Body.String())
	}
	if w := callTool("admin", map[string]any{"action": "set_limits", "account_id": "global:codex-cli", "max_effort": "medium"}); w.Code != http.StatusOK {
		t.Fatalf("admin set_limits max_effort: got %d, want 200 (%s)", w.Code, w.Body.String())
	}

	w := callTool("admin", map[string]any{"action": "list"})
	if w.Code != http.StatusOK {
		t.Fatalf("admin list: got %d (%s)", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"max_effort":"medium"`) {
		t.Fatalf("admin list missing max_effort=medium: %s", w.Body.String())
	}
	if got := accountMaxEffort(context.Background(), "codex-cli", "global:codex-cli"); got != "medium" {
		t.Fatalf("accountMaxEffort: got %q, want medium", got)
	}

	if got, changed := clampReasoningEffort("high", "medium"); !changed || got != "medium" {
		t.Fatalf("clamp high->medium: got (%q, %v)", got, changed)
	}
	if got, changed := clampReasoningEffort("", "medium"); !changed || got != "medium" {
		t.Fatalf("clamp empty->medium: got (%q, %v)", got, changed)
	}
	if got, changed := clampReasoningEffort("low", "medium"); changed || got != "low" {
		t.Fatalf("clamp low->low: got (%q, %v)", got, changed)
	}
	if got, changed := clampReasoningEffort("persistent", "ultra"); !changed || got != "ultra" {
		t.Fatalf("clamp persistent->ultra: got (%q, %v)", got, changed)
	}
	if got, changed := clampReasoningEffort("ultra", "max"); !changed || got != "max" {
		t.Fatalf("clamp ultra->max: got (%q, %v)", got, changed)
	}
	if got, changed := clampReasoningEffort("ultra", "persistent"); changed || got != "ultra" {
		t.Fatalf("clamp ultra->persistent: got (%q, %v)", got, changed)
	}

	rewritten, orig, changed := withProxyMaxEffort([]byte(`{"model":"gpt-6.3-astra","reasoning":{"effort":"persistent"}}`), "codex-cli", "medium")
	if !changed || orig != "persistent" || !strings.Contains(string(rewritten), `"effort":"medium"`) {
		t.Fatalf("withProxyMaxEffort persistent: got (%s, %q, %v)", rewritten, orig, changed)
	}
	_, _, changed = withProxyMaxEffort([]byte(`{"model":"gpt-6.3-astra","reasoning":{"effort":"low"}}`), "codex-cli", "medium")
	if changed {
		t.Fatal("withProxyMaxEffort low should not change")
	}

	filtered := filterReasoningEfforts([]string{"low", "medium", "high", "xhigh", "max", "ultra", "persistent"}, "max")
	if len(filtered) != 5 || filtered[4] != "max" {
		t.Fatalf("filterReasoningEfforts(max): got %v, want [low medium high xhigh max]", filtered)
	}
}

// Issue #5741: GET /v1/responses (Codex WebSocket upgrade) must return 426 Upgrade Required
// so Codex falls back to HTTP POST instead of aborting on upstream 400 Bad Request.
func TestCodexProxyWebSocketUpgradeReturns426(t *testing.T) {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/model-proxy/codex-cli/v1/responses", nil)
	req.Header.Set("Upgrade", "websocket")
	if !rejectProxyWebSocketUpgrade(w, req, "responses") {
		t.Fatal("expected GET /v1/responses to be rejected with 426")
	}
	if w.Code != http.StatusUpgradeRequired {
		t.Fatalf("status=%d, want 426", w.Code)
	}

	postReq := httptest.NewRequest(http.MethodPost, "/api/model-proxy/codex-cli/v1/responses", nil)
	if rejectProxyWebSocketUpgrade(httptest.NewRecorder(), postReq, "responses") {
		t.Fatal("POST /v1/responses must not be rejected")
	}
	modelsReq := httptest.NewRequest(http.MethodGet, "/api/model-proxy/codex-cli/v1/models", nil)
	if rejectProxyWebSocketUpgrade(httptest.NewRecorder(), modelsReq, "models") {
		t.Fatal("GET /v1/models must not be rejected")
	}
}
