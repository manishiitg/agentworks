package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// Protects the #8241 access boundary: claude.ai link and session discovery need a
// claude.ai subscription login, never a company proxy, API key or model-proxy
// server login. On a Mac only the person's own login; on an online server (with
// claude_ai_link_server on) also the company login and logins shared with them.
func TestClaudeAILinkEligibilityAccessRules(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	yes := true
	no := false

	cases := []struct {
		name      string
		view      providerAccountView
		localHost bool
		multiUser bool
		serverOK  bool
		wantOK    bool
		wantWhy   string
	}{
		{
			name:      "local Mac default Claude subscription login is eligible",
			view:      providerAccountView{ProviderConnection: ProviderConnection{ID: "global:claude-code", Provider: "claude-code", Scope: "global", AuthMethod: "server"}, Kind: "installed", Relation: "server", Configured: &yes},
			localHost: true, multiUser: false,
			wantOK: true, wantWhy: "",
		},
		{
			name:      "local Mac personal isolated cli_login is eligible",
			view:      providerAccountView{ProviderConnection: ProviderConnection{ID: "acct-personal", Provider: "claude-code", Scope: "user", AuthMethod: "cli_login"}, Kind: "user", Relation: "own", Configured: &yes},
			localHost: true, multiUser: false,
			wantOK: true, wantWhy: "",
		},
		{
			name:      "multi-user shared company global:claude-code is refused as shared_org",
			view:      providerAccountView{ProviderConnection: ProviderConnection{ID: "global:claude-code", Provider: "claude-code", Scope: "global", AuthMethod: "server"}, Kind: "installed", Relation: "server", Configured: &yes},
			localHost: false, multiUser: true,
			wantOK: false, wantWhy: "shared_org",
		},
		{
			name:      "synced company proxy account is refused as proxy",
			view:      providerAccountView{ProviderConnection: ProviderConnection{ID: "acct-proxy", Provider: "claude-code", Scope: "user", AuthMethod: "api_key", ViaConnection: "conn-1"}, Kind: "user", Relation: "own", Configured: &yes},
			localHost: true, multiUser: false,
			wantOK: false, wantWhy: "proxy",
		},
		{
			name:      "API key account is refused as api_key",
			view:      providerAccountView{ProviderConnection: ProviderConnection{ID: "acct-key", Provider: "claude-code", Scope: "user", AuthMethod: "api_key"}, Kind: "user", Relation: "own", Configured: &yes},
			localHost: true, multiUser: false,
			wantOK: false, wantWhy: "api_key",
		},
		{
			name:      "personal server_login is refused as server_login",
			view:      providerAccountView{ProviderConnection: ProviderConnection{ID: "acct-srv", Provider: "claude-code", Scope: "user", AuthMethod: providerAuthServerLogin}, Kind: "user", Relation: "own", Configured: &yes},
			localHost: true, multiUser: false,
			wantOK: false, wantWhy: "server_login",
		},
		{
			name:      "teammate shared Claude account is refused as not_owner",
			view:      providerAccountView{ProviderConnection: ProviderConnection{ID: "acct-shared", Provider: "claude-code", Scope: "user", AuthMethod: "cli_login"}, Kind: "user", Relation: "shared_with_you", Configured: &yes},
			localHost: true, multiUser: false,
			wantOK: false, wantWhy: "not_owner",
		},
		{
			name:      "non-local server host refuses personal cli_login per D1",
			view:      providerAccountView{ProviderConnection: ProviderConnection{ID: "acct-personal", Provider: "claude-code", Scope: "user", AuthMethod: "cli_login"}, Kind: "user", Relation: "own", Configured: &yes},
			localHost: false, multiUser: false,
			wantOK: false, wantWhy: "server_host",
		},
		{
			name:      "online server company Claude login links when the server flag is on",
			view:      providerAccountView{ProviderConnection: ProviderConnection{ID: "global:claude-code", Provider: "claude-code", Scope: "global", AuthMethod: "server"}, Kind: "installed", Relation: "server", Configured: &yes},
			localHost: false, multiUser: true, serverOK: true,
			wantOK: true, wantWhy: "",
		},
		{
			name:      "online server personal cli_login links when the server flag is on",
			view:      providerAccountView{ProviderConnection: ProviderConnection{ID: "acct-personal", Provider: "claude-code", Scope: "user", AuthMethod: "cli_login"}, Kind: "user", Relation: "own", Configured: &yes},
			localHost: false, multiUser: true, serverOK: true,
			wantOK: true, wantWhy: "",
		},
		{
			name:      "online server login shared with the person links when the server flag is on",
			view:      providerAccountView{ProviderConnection: ProviderConnection{ID: "acct-shared", Provider: "claude-code", Scope: "user", AuthMethod: "cli_login"}, Kind: "user", Relation: "shared_with_you", Configured: &yes},
			localHost: false, multiUser: true, serverOK: true,
			wantOK: true, wantWhy: "",
		},
		{
			name:      "online server still refuses a company proxy",
			view:      providerAccountView{ProviderConnection: ProviderConnection{ID: "acct-proxy", Provider: "claude-code", Scope: "user", AuthMethod: "cli_login", ViaConnection: "conn-1"}, Kind: "user", Relation: "own", Configured: &yes},
			localHost: false, multiUser: true, serverOK: true,
			wantOK: false, wantWhy: "proxy",
		},
		{
			name:      "signed-out local Claude account is refused as not_signed_in",
			view:      providerAccountView{ProviderConnection: ProviderConnection{ID: "global:claude-code", Provider: "claude-code", Scope: "global", AuthMethod: "server"}, Kind: "installed", Relation: "server", Configured: &no},
			localHost: true, multiUser: false,
			wantOK: false, wantWhy: "not_signed_in",
		},
		{
			name:      "non-Claude provider is refused as not_claude",
			view:      providerAccountView{ProviderConnection: ProviderConnection{ID: "global:codex-cli", Provider: "codex-cli", Scope: "global", AuthMethod: "server"}, Kind: "installed", Relation: "server", Configured: &yes},
			localHost: true, multiUser: false,
			wantOK: false, wantWhy: "not_claude",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotOK, gotWhy := claudeAILinkEligibility(tc.view, claudeAILinkHost{localHost: tc.localHost, multiUser: tc.multiUser, serverOK: tc.serverOK})
			if gotOK != tc.wantOK || gotWhy != tc.wantWhy {
				t.Fatalf("claudeAILinkEligibility() = (%t, %q), want (%t, %q)", gotOK, gotWhy, tc.wantOK, tc.wantWhy)
			}
		})
	}
}

func TestReadClaudeOAuthTokenFromFile(t *testing.T) {
	dir := t.TempDir()
	if _, err := readClaudeOAuthTokenFromFile(dir); err == nil {
		t.Fatal("expected error when .credentials.json is missing")
	}
	path := filepath.Join(dir, ".credentials.json")
	if err := os.WriteFile(path, []byte(`{"claudeAiOauth":{"accessToken":"  "}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readClaudeOAuthTokenFromFile(dir); err == nil {
		t.Fatal("expected error when accessToken is blank")
	}
	if err := os.WriteFile(path, []byte(`{"claudeAiOauth":{"accessToken":"oauth-fixture-token"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := readClaudeOAuthTokenFromFile(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "oauth-fixture-token" {
		t.Fatalf("got %q, want %q", got, "oauth-fixture-token")
	}
}

func TestValidateClaudeAILinkAPIPath(t *testing.T) {
	allowed := []string{
		"/v1/code/sessions",
		"/v1/code/sessions?limit=20",
		"/v1/code/sessions/cse_123/events?limit=50",
		"/v1/code/sessions/cse_123/events/stream",
	}
	for _, p := range allowed {
		if err := validateClaudeAILinkAPIPath(p); err != nil {
			t.Fatalf("validateClaudeAILinkAPIPath(%q) unexpected error: %v", p, err)
		}
	}
	blocked := []string{
		"/v1/messages",
		"https://example.com/v1/code/sessions",
		"/v1/code/sessions/../messages",
		"/v1/code/sessions//events",
		"/v1/code/sessions\r\nX-Inject: 1",
	}
	for _, p := range blocked {
		if err := validateClaudeAILinkAPIPath(p); err == nil {
			t.Fatalf("validateClaudeAILinkAPIPath(%q) expected refusal", p)
		}
	}
}

func TestDoClaudeAILinkRequestHeadersAndLocalFence(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".credentials.json"), []byte(`{"claudeAiOauth":{"accessToken":"fixture-oauth-secret"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", dir)

	var gotAuth, gotPlat, gotBeta, gotVer, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPlat = r.Header.Get("anthropic-client-platform")
		gotBeta = r.Header.Get("anthropic-beta")
		gotVer = r.Header.Get("anthropic-version")
		gotPath = r.URL.RequestURI()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	prevBase := claudeAILinkBaseURL
	prevClient := claudeAILinkHTTPClient
	claudeAILinkBaseURL = srv.URL
	claudeAILinkHTTPClient = srv.Client()
	t.Cleanup(func() {
		claudeAILinkBaseURL = prevBase
		claudeAILinkHTTPClient = prevClient
	})

	api := &StreamingAPI{}
	resp, err := api.doClaudeAILinkRequest(context.Background(), "default", "", http.MethodGet, "/v1/code/sessions?limit=5", nil)
	if err != nil {
		t.Fatalf("doClaudeAILinkRequest failed: %v", err)
	}
	_ = resp.Body.Close()

	if gotAuth != "Bearer fixture-oauth-secret" {
		t.Fatalf("Authorization = %q, want Bearer token", gotAuth)
	}
	if gotPlat != claudeAILinkPlatformHeader || gotBeta != claudeAILinkAnthropicBeta || gotVer != claudeAILinkAnthropicVersion {
		t.Fatalf("unexpected headers plat=%q beta=%q ver=%q", gotPlat, gotBeta, gotVer)
	}
	if gotPath != "/v1/code/sessions?limit=5" {
		t.Fatalf("path = %q", gotPath)
	}

	// Multi-user server must refuse even with credentials present on disk.
	t.Setenv("MULTI_USER_MODE", "true")
	if _, err := api.doClaudeAILinkRequest(context.Background(), "default", "", http.MethodGet, "/v1/code/sessions?limit=5", nil); err == nil {
		t.Fatal("expected refusal in multi-user mode")
	}
}
