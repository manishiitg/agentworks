package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestClaudeProxyLoginConversion(t *testing.T) {
	credRaw := []byte(`{
		"claudeAiOauth": {
			"accessToken": "sk-ant-oat01-access-test",
			"refreshToken": "sk-ant-ort01-refresh-test",
			"expiresAt": 1796985600000,
			"rateLimitTier": "default_claude_max_5x"
		}
	}`)
	cfgRaw := []byte(`{
		"oauthAccount": {
			"emailAddress": "owner@company.example",
			"accountUuid": "acct-uuid-1",
			"organizationUuid": "org-uuid-1",
			"organizationName": "Example Org"
		}
	}`)

	stored, email, err := claudeProxyLogin(credRaw, cfgRaw)
	if err != nil {
		t.Fatalf("claudeProxyLogin: %v", err)
	}
	if email != "owner@company.example" {
		t.Fatalf("email = %q, want owner@company.example", email)
	}
	var doc map[string]any
	if err := json.Unmarshal(stored, &doc); err != nil {
		t.Fatalf("unmarshal stored: %v", err)
	}
	if doc["type"] != "claude" || doc["access_token"] != "sk-ant-oat01-access-test" || doc["refresh_token"] != "sk-ant-ort01-refresh-test" {
		t.Fatalf("unexpected token fields: %+v", doc)
	}
	if doc["account_uuid"] != "acct-uuid-1" || doc["organization_uuid"] != "org-uuid-1" || doc["rate_limit_tier"] != "default_claude_max_5x" {
		t.Fatalf("unexpected metadata fields: %+v", doc)
	}
	if doc["expired"] == "" || doc["last_refresh"] == "" {
		t.Fatalf("expected expired and last_refresh timestamps: %+v", doc)
	}

	// Missing refresh token must be refused so non-OAuth files are never adopted.
	if _, _, err := claudeProxyLogin([]byte(`{"claudeAiOauth":{"accessToken":"only-access"}}`), nil); err == nil {
		t.Fatal("expected error when refreshToken is missing")
	}
}

func TestHandleModelProxyMacAppAdoptsServerClaudeAndCodexLoginOneClick(t *testing.T) {
	env := newProviderAccountsEnv(t, "")
	home := t.TempDir()
	fakeBin := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	t.Setenv("CODEX_API_KEY", "")
	t.Setenv("PATH", fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))

	// Fake cli-proxy-api binary so modelProxyBinary() returns non-empty without launching a real proxy.
	fakeProxy := filepath.Join(fakeBin, "cli-proxy-api")
	if err := os.WriteFile(fakeProxy, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write fake cli-proxy-api: %v", err)
	}

	companyProxy.signOut("claude-code")
	companyProxy.signOut("codex-cli")
	t.Cleanup(func() {
		_ = os.Remove(lendFile("claude-code"))
		_ = os.Remove(lendFile("codex-cli"))
		companyProxy.signOut("claude-code")
		companyProxy.signOut("codex-cli")
	})

	// 1. Seed server Claude CLI browser login (~/.claude/.credentials.json + ~/.claude.json).
	claudeCredPath := filepath.Join(home, ".claude", ".credentials.json")
	if err := os.MkdirAll(filepath.Dir(claudeCredPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(claudeCredPath, []byte(`{"claudeAiOauth":{"accessToken":"sk-ant-oat01-srv","refreshToken":"sk-ant-ort01-srv","expiresAt":1796985600000}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"oauthAccount":{"emailAddress":"owner@company.example","organizationUuid":"org-1"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// Admin clicks "Enable for desktop app" -> 1-click adoption, NO interactive signing_in / callback URL!
	w := env.do(t, env.api.handleModelProxyMacApp, http.MethodPost, "/api/model-proxy/claude-code/mac-app", "admin", map[string]any{"action": "sign_in"}, map[string]string{"provider": "claude-code"})
	if w.Code != http.StatusOK {
		t.Fatalf("enable claude mac-app status=%d body=%s", w.Code, w.Body.String())
	}
	var resp modelProxyProgramStatus
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !resp.Available || resp.SignedInAs != "owner@company.example" || resp.SigningIn != nil {
		t.Fatalf("expected 1-click enabled with no signing_in/callback, got %+v", resp)
	}
	if !lendingOn("claude-code") {
		t.Fatal("lend-claude-code was not enabled")
	}
	if _, err := os.Stat(claudeCredPath); !os.IsNotExist(err) {
		t.Fatalf("original server .credentials.json should be removed after adoption to prevent dual refresh, stat err=%v", err)
	}
	if configured, _ := providerAuthConfigured("claude-code", nil); !configured {
		t.Fatal("providerAuthConfigured(claude-code) must remain true via companyProxy after adoption")
	}

	// 2. Turning off desktop sharing stops lending without deleting the server's adopted companyProxy login.
	w = env.do(t, env.api.handleModelProxyMacApp, http.MethodPost, "/api/model-proxy/claude-code/mac-app", "admin", map[string]any{"action": "sign_out"}, map[string]string{"provider": "claude-code"})
	if w.Code != http.StatusOK {
		t.Fatalf("disable claude mac-app status=%d body=%s", w.Code, w.Body.String())
	}
	if lendingOn("claude-code") {
		t.Fatal("lend-claude-code should be off after sign_out")
	}
	if got := modelProxySignedInAs("claude-code"); got != "owner@company.example" {
		t.Fatalf("turning off desktop sharing wiped companyProxy login: got %q", got)
	}

	// 3. Re-enabling desktop sharing is instant 1-click from the preserved companyProxy login.
	w = env.do(t, env.api.handleModelProxyMacApp, http.MethodPost, "/api/model-proxy/claude-code/mac-app", "admin", map[string]any{"action": "sign_in"}, map[string]string{"provider": "claude-code"})
	if w.Code != http.StatusOK {
		t.Fatalf("re-enable claude mac-app status=%d body=%s", w.Code, w.Body.String())
	}
	resp = modelProxyProgramStatus{}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if resp.SignedInAs != "owner@company.example" || resp.SigningIn != nil || !lendingOn("claude-code") {
		t.Fatalf("re-enable did not return instant 1-click state: %+v", resp)
	}

	// 4. Codex CLI browser login (~/.codex/auth.json) also adopts in 1 click with no device code.
	idClaims := base64.RawURLEncoding.EncodeToString([]byte(`{"email":"codex@company.example"}`))
	idToken := "e30." + idClaims + ".sig"
	codexAuthPath := filepath.Join(home, ".codex", "auth.json")
	if err := os.MkdirAll(filepath.Dir(codexAuthPath), 0o700); err != nil {
		t.Fatal(err)
	}
	codexBody, _ := json.Marshal(map[string]any{
		"tokens": map[string]any{
			"id_token":      idToken,
			"access_token":  "e30.e30.sig",
			"refresh_token": "rt-codex-srv",
			"account_id":    "acct-codex",
		},
	})
	if err := os.WriteFile(codexAuthPath, codexBody, 0o600); err != nil {
		t.Fatal(err)
	}
	w = env.do(t, env.api.handleModelProxyMacApp, http.MethodPost, "/api/model-proxy/codex-cli/mac-app", "admin", map[string]any{"action": "sign_in"}, map[string]string{"provider": "codex-cli"})
	if w.Code != http.StatusOK {
		t.Fatalf("enable codex mac-app status=%d body=%s", w.Code, w.Body.String())
	}
	resp = modelProxyProgramStatus{}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if resp.SignedInAs != "codex@company.example" || resp.SigningIn != nil || !lendingOn("codex-cli") {
		t.Fatalf("expected 1-click codex adoption, got %+v", resp)
	}
	if _, err := os.Stat(codexAuthPath); !os.IsNotExist(err) {
		t.Fatalf("original ~/.codex/auth.json should be removed after adoption, stat err=%v", err)
	}
	_ = bytes.Buffer{}
}
