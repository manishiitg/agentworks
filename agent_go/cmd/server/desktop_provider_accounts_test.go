package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Only the caller's own accounts (and, for the installation's owner, this Mac's own login) may be added to a
// server; a browser login is never sent as a credential.
func TestLocalAccountForServerOnlyOwnAccounts(t *testing.T) {
	records := []storedProviderConnection{
		{ProviderConnection: ProviderConnection{ID: "mine-key", Provider: "codex-cli", DisplayName: "Work key", OwnerUserID: "me", AuthMethod: "api_key"}, Credential: "key-value"},
		{ProviderConnection: ProviderConnection{ID: "mine-login", Provider: "codex-cli", DisplayName: "My login", OwnerUserID: "me", AuthMethod: "cli_login"}, Credential: "stale"},
		{ProviderConnection: ProviderConnection{ID: "theirs", Provider: "codex-cli", DisplayName: "Their key", OwnerUserID: "someone", AuthMethod: "api_key"}, Credential: "their-value"},
	}
	t.Setenv("CODEX_API_KEY", "")
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("SUPPORTED_LLM_PROVIDERS", "")
	for _, tc := range []struct {
		name, id    string
		admin       bool
		auth, value string
		refused     bool
	}{
		{"own key is copied", "mine-key", false, "api_key", "key-value", false},
		{"own browser login is signed in there", "mine-login", false, "cli_login", "", false},
		{"someone else's account", "theirs", true, "", "", true},
		{"this Mac's login, not its owner", "global:codex-cli", false, "", "", true},
		{"this Mac's login, its owner", "global:codex-cli", true, "cli_login", "", false},
		{"this Mac's Antigravity browser login, its owner", "global:agy-cli", true, "cli_login", "", false},
		{"this Mac's Pi browser login, its owner", "global:pi-cli", true, "cli_login", "", false},
	} {
		account, err := localAccountForServer(records, nil, "me", tc.id, tc.admin)
		if (err != nil) != tc.refused {
			t.Fatalf("%s: err=%v, refused want %v", tc.name, err, tc.refused)
		}
		if !tc.refused && (account.AuthMethod != tc.auth || account.Credential != tc.value) {
			t.Fatalf("%s: got %s with credential %q", tc.name, account.AuthMethod, account.Credential)
		}
	}
}

func TestApplyAddOnServerAuthMethod(t *testing.T) {
	keyAccount := desktopAccountToCopy{Provider: "agy-cli", Name: "Antigravity (from my Mac)", AuthMethod: "api_key", Credential: "secret-key"}
	got, err := applyAddOnServerAuthMethod(keyAccount, "cli_login")
	if err != nil {
		t.Fatalf("cli_login override failed: %v", err)
	}
	if got.AuthMethod != "cli_login" || got.Credential != "" {
		t.Fatalf("cli_login override must strip credential, got auth=%q cred=%q", got.AuthMethod, got.Credential)
	}
	if gotPi, err := applyAddOnServerAuthMethod(desktopAccountToCopy{Provider: "pi-cli", AuthMethod: "api_key", Credential: "k"}, "cli_login"); err != nil || gotPi.AuthMethod != "cli_login" || gotPi.Credential != "" {
		t.Fatalf("expected pi-cli cli_login override to succeed and strip credential, got %+v err=%v", gotPi, err)
	}
	if _, err := applyAddOnServerAuthMethod(desktopAccountToCopy{Provider: "unknown-cli", AuthMethod: "api_key", Credential: "k"}, "cli_login"); err == nil {
		t.Fatalf("expected unsupported provider cli_login override to be refused")
	}
	if _, err := applyAddOnServerAuthMethod(keyAccount, "api_key"); err == nil {
		t.Fatalf("expected unsupported auth_method to be refused")
	}
}

func TestPiCLIPrivateLoginIsolationAndStatus(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	record := storedProviderConnection{
		ProviderConnection: ProviderConnection{
			ID:                 "pi-ultra-test",
			Provider:           "pi-cli",
			DisplayName:        "Google AI Ultra (Pi)",
			AuthMethod:         "cli_login",
			UnderlyingProvider: "google-ai-ultra",
		},
	}
	keys, err := providerConnectionRuntimeKeys(record)
	if err != nil {
		t.Fatalf("providerConnectionRuntimeKeys for pi-cli cli_login: %v", err)
	}
	agentDir := keys.RuntimeEnvironment["PI_CODING_AGENT_DIR"]
	if agentDir == "" || !strings.HasSuffix(agentDir, filepath.Join("pi-ultra-test", "home", ".pi", "agent")) {
		t.Fatalf("expected isolated PI_CODING_AGENT_DIR, got %q", agentDir)
	}
	target := providerAccountTarget{
		Provider: "pi-cli",
		Record:   &record,
		Env:      []string{"HOME=" + keys.RuntimeEnvironment["HOME"], "PI_CODING_AGENT_DIR=" + agentDir},
	}
	if got := checkProviderAccountStatus(context.Background(), target, false); got.State != "signed_out" {
		t.Fatalf("expected signed_out before auth.json exists, got %+v", got)
	}
	if err := os.WriteFile(filepath.Join(agentDir, "auth.json"), []byte(`{"google-ai-ultra":{"type":"oauth","refresh":"r"}}`), 0600); err != nil {
		t.Fatalf("write auth.json: %v", err)
	}
	got := checkProviderAccountStatus(context.Background(), target, false)
	if got.State != "signed_in" || got.Identity != "Google AI Ultra" {
		t.Fatalf("expected signed_in Google AI Ultra after auth.json written, got %+v", got)
	}
}
