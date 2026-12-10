package llmproviders

import (
	"os"
	"path/filepath"
	"testing"
)

// Isolated Pi CLI-login accounts (for example Google AI Ultra) authenticate via
// their own PI_CODING_AGENT_DIR/auth.json rather than PiProviderKeys; initializePiCLI
// must admit providers present in that auth.json while still refusing unrelated providers.
func TestInitializePiCLIAllowsIsolatedOAuthLogin(t *testing.T) {
	agentDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(agentDir, "auth.json"), []byte(`{"google-ai-ultra":{"type":"oauth","refresh":"r"}}`), 0600); err != nil {
		t.Fatalf("write auth.json: %v", err)
	}
	keys := &ProviderAPIKeys{
		RuntimeEnvironment: map[string]string{
			"HOME":                t.TempDir(),
			"PI_CODING_AGENT_DIR": agentDir,
		},
	}

	if _, err := initializePiCLI(Config{Provider: ProviderPiCLI, ModelID: "google-ai-ultra/gemini-4-neon", APIKeys: keys}); err != nil {
		t.Fatalf("expected google-ai-ultra model with auth.json entry to initialize, got error: %v", err)
	}
	if _, err := initializePiCLI(Config{Provider: ProviderPiCLI, ModelID: "google/gemini-4-neon", APIKeys: keys}); err == nil {
		t.Fatalf("expected google model without google key or auth.json entry to be refused")
	}
}
