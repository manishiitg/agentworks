package server

import "testing"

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
	t.Setenv("GEMINI_API_KEY", "")
	if got := serverAccountBilling("agy-cli", nil); got != billingSubscription {
		t.Fatalf("agy-cli without GEMINI_API_KEY = %q, want %q", got, billingSubscription)
	}
	t.Setenv("GEMINI_API_KEY", "test-key")
	if got := serverAccountBilling("agy-cli", nil); got != billingAPIKey {
		t.Fatalf("agy-cli with GEMINI_API_KEY = %q, want %q", got, billingAPIKey)
	}
	if got := serverAccountBilling("pi-cli", nil); got != billingAPIKey {
		t.Fatalf("pi-cli = %q, want %q", got, billingAPIKey)
	}
}
