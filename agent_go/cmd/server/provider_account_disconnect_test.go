package server

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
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
