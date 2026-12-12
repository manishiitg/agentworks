package server

import (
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
