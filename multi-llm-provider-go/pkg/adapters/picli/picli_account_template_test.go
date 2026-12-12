package picli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

func TestAccountTemplateDirOverridesProcessEnv(t *testing.T) {
	t.Setenv(EnvPiAgentTemplateDir, "")
	acctDir := t.TempDir()
	modelsJSON := `{"providers":{"acme":{"baseUrl":"http://127.0.0.1:18080/api/desktop-model-proxy/acc1/v1","api":"openai-completions","apiKey":"$ACME_API_KEY","models":[{"id":"gpt-6-luna"}]}}}`
	settingsJSON := `{"modelThinkingLevels":{"acme/gpt-6-luna":"off"}}`
	if err := os.WriteFile(filepath.Join(acctDir, "models.json"), []byte(modelsJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(acctDir, "settings.json"), []byte(settingsJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	opts := &llmtypes.CallOptions{
		ReasoningEffort: "high",
	}
	llmtypes.WithProviderAccountEnvironment(map[string]string{
		EnvPiAgentTemplateDir: acctDir,
	})(opts)

	agentDir, _, cleanup, err := preparePiNativeMCPConfig(t.TempDir(), "sess-pi-acct-tmpl", opts, nil)
	if err != nil {
		t.Fatalf("preparePiNativeMCPConfig: %v", err)
	}
	if cleanup != nil {
		defer cleanup()
	}
	stagedModels, err := os.ReadFile(filepath.Join(agentDir, "models.json"))
	if err != nil {
		t.Fatalf("read staged models.json: %v", err)
	}
	if !strings.Contains(string(stagedModels), "gpt-6-luna") {
		t.Fatalf("staged models.json missing acme/gpt-6-luna: %s", string(stagedModels))
	}
	if got := piEffectiveThinkingLevel("acme", "gpt-6-luna", opts); got != "off" {
		t.Fatalf("piEffectiveThinkingLevel = %q, want off from account settings.json", got)
	}
}
