package claudecode

import (
	"strings"
	"testing"
)

func TestClaudeAILinkStandbyEnvStripsAmbientAuth(t *testing.T) {
	base := []string{
		"PATH=/usr/bin",
		"CLAUDE_CODE_OAUTH_TOKEN=server-setup-token",
		"ANTHROPIC_API_KEY=server-key",
		"ANTHROPIC_AUTH_TOKEN=server-auth",
		"ANTHROPIC_BASE_URL=https://proxy.example.com",
		"CLAUDE_CONFIG_DIR=/old/config",
	}

	if got := claudeAILinkStandbyEnv(base, ""); got != nil {
		t.Fatalf("expected nil env for default login, got %v", got)
	}

	got := claudeAILinkStandbyEnv(base, "/accounts/alice/.claude")
	seen := map[string]string{}
	for _, entry := range got {
		k, v, _ := strings.Cut(entry, "=")
		seen[k] = v
	}
	for _, blocked := range []string{"CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL"} {
		if _, present := seen[blocked]; present {
			t.Fatalf("ambient %s leaked into standby env for personal account", blocked)
		}
	}
	if seen["CLAUDE_CONFIG_DIR"] != "/accounts/alice/.claude" {
		t.Fatalf("CLAUDE_CONFIG_DIR = %q, want /accounts/alice/.claude", seen["CLAUDE_CONFIG_DIR"])
	}
	if seen["PATH"] != "/usr/bin" {
		t.Fatalf("PATH = %q, want /usr/bin", seen["PATH"])
	}
}
