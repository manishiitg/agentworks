package server

import (
	"os"
	"path/filepath"
	"testing"
)

// Protects the #8241 access boundary: claude.ai link and session discovery are
// allowed only on a person's own Mac claude.ai subscription login — never on
// shared company accounts, company proxies, API keys, server logins, or
// another person's shared account.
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
			gotOK, gotWhy := claudeAILinkEligibility(tc.view, tc.localHost, tc.multiUser)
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
