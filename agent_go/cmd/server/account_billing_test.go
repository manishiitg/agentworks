package server

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// #3433: a company Claude account on an Anthropic API key was shown and costed
// as a subscription. Only a setup-token (sk-ant-oat…) is a subscription.
func TestClaudeTokenBillingTellsAPIKeyFromSubscription(t *testing.T) {
	for token, want := range map[string]string{
		"sk-ant-oat01-example": billingSubscription,
		"sk-ant-api03-example": billingAPIKey,
		"sk-ant-usr-example":   billingAPIKey,
		"":                     "",
	} {
		if got := claudeTokenBilling(token); got != want {
			t.Errorf("claudeTokenBilling(%q) = %q, want %q", token, got, want)
		}
	}
}

func TestServerAccountBillingAgyCLI(t *testing.T) {
	emptyHome := t.TempDir()
	t.Setenv("HOME", emptyHome)
	t.Setenv("GEMINI_API_KEY", "")
	if got := serverAccountBilling("agy-cli", nil); got != billingSubscription {
		t.Fatalf("agy-cli without GEMINI_API_KEY = %q, want %q", got, billingSubscription)
	}
	t.Setenv("GEMINI_API_KEY", "test-key")
	if got := serverAccountBilling("agy-cli", nil); got != billingAPIKey {
		t.Fatalf("agy-cli with GEMINI_API_KEY and no Google login = %q, want %q", got, billingAPIKey)
	}

	// A Google-signed-in host with an ambient GEMINI_API_KEY stays subscription unless modelProvider="gemini".
	cliDir := filepath.Join(emptyHome, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(cliDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cliDir, "antigravity-oauth-token"), []byte("oauth-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := serverAccountBilling("agy-cli", nil); got != billingSubscription {
		t.Fatalf("agy-cli with Google OAuth + ambient GEMINI_API_KEY = %q, want %q", got, billingSubscription)
	}
	if err := os.WriteFile(filepath.Join(cliDir, "settings.json"), []byte(`{"modelProvider":"gemini"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := serverAccountBilling("agy-cli", nil); got != billingAPIKey {
		t.Fatalf("agy-cli with modelProvider=gemini + GEMINI_API_KEY = %q, want %q", got, billingAPIKey)
	}
	if got := serverAccountBilling("pi-cli", nil); got != billingAPIKey {
		t.Fatalf("pi-cli = %q, want %q", got, billingAPIKey)
	}
}

func TestAccountBillingSyncedPiGatewayAccount(t *testing.T) {
	_ = newProviderAccountsEnv(t, "")
	accountBillingCache.Lock()
	accountBillingCache.values = map[string]accountBillingHit{}
	accountBillingCache.Unlock()
	t.Cleanup(func() {
		accountBillingCache.Lock()
		accountBillingCache.values = map[string]accountBillingHit{}
		accountBillingCache.Unlock()
	})

	ctx := context.Background()
	records := []storedProviderConnection{
		{
			ProviderConnection: ProviderConnection{
				ID:            "acct-synced-pi",
				Provider:      "pi-cli",
				DisplayName:   "Org Pi Gateway",
				OwnerUserID:   "alice",
				Scope:         "user",
				AuthMethod:    "api_key",
				ViaConnection: "conn-org-1",
			},
			Credential: "sk-agentworks-pi-example",
		},
		{
			ProviderConnection: ProviderConnection{
				ID:            "acct-synced-codex",
				Provider:      "codex-cli",
				DisplayName:   "Org Codex",
				OwnerUserID:   "alice",
				Scope:         "user",
				AuthMethod:    "api_key",
				ViaConnection: "conn-org-1",
			},
			Credential: "sk-agentworks-example",
		},
	}
	if err := saveProviderConnections(ctx, records); err != nil {
		t.Fatalf("saveProviderConnections: %v", err)
	}

	if got := accountBilling(ctx, "pi-cli", "acct-synced-pi"); got != billingAPIKey {
		t.Fatalf("synced pi-cli accountBilling = %q, want %q", got, billingAPIKey)
	}
	// Non-Pi synced proxy placeholders hold local api_key placeholders even for org subscriptions.
	if got := accountBilling(ctx, "codex-cli", "acct-synced-codex"); got != "" {
		t.Fatalf("synced codex-cli accountBilling = %q, want empty", got)
	}
}
