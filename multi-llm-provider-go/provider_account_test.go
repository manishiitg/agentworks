package llmproviders

import (
	"context"
	"errors"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"slices"
	"testing"
)

type accountCaptureModel struct{ opts *llmtypes.CallOptions }

func (m *accountCaptureModel) GetModelID() string { return "capture" }
func (m *accountCaptureModel) GetModelMetadata(string) (*llmtypes.ModelMetadata, error) {
	return nil, nil
}
func (m *accountCaptureModel) GenerateContent(ctx context.Context, messages []llmtypes.MessageContent, options ...llmtypes.CallOption) (*llmtypes.ContentResponse, error) {
	m.opts = &llmtypes.CallOptions{}
	for _, option := range options {
		option(m.opts)
	}
	return &llmtypes.ContentResponse{}, nil
}

func TestProviderAccountBindingOverridesCallerAndCloneKeepsResolver(t *testing.T) {
	captured := &accountCaptureModel{}
	model := &accountBoundModel{Model: captured, environment: map[string]string{"HOME": "/B"}, credentials: map[string]string{"META_API_KEY": "key-B"}}
	_, err := model.GenerateContent(context.Background(), nil, llmtypes.WithProviderAccountEnvironment(map[string]string{"HOME": "/A"}), llmtypes.WithProviderAccountCredentials(map[string]string{"META_API_KEY": "key-A"}))
	if err != nil {
		t.Fatal(err)
	}
	env := llmtypes.MergeCodingAgentSecretEnvironment(nil, captured.opts)
	if !slices.Contains(env, "HOME=/B") || !slices.Contains(env, "META_API_KEY=key-B") {
		t.Fatal("caller replaced trusted account binding")
	}
	denied := errors.New("unauthorized connection")
	keys := &ProviderAPIKeys{ResolveConnection: func(context.Context, Provider, string) (*ProviderAPIKeys, error) { return nil, denied }, RuntimeEnvironment: map[string]string{"HOME": "/B"}}
	copy := keys.Clone()
	copy.RuntimeEnvironment["HOME"] = "/changed"
	if keys.RuntimeEnvironment["HOME"] != "/B" {
		t.Fatal("Clone shares mutable runtime paths")
	}
	_, err = InitializeLLM(Config{Provider: ProviderCodexCLI, ConnectionID: "private-B", APIKeys: copy})
	if !errors.Is(err, denied) {
		t.Fatal("connection failure fell back to another credential")
	}
	_, err = InitializeLLM(Config{Provider: ProviderCodexCLI, ConnectionID: "private-B"})
	if err == nil {
		t.Fatal("missing authorization resolver was accepted")
	}
}

func TestPersonalHostPreservesRealHomeWhileKeepingProviderConfigDirs(t *testing.T) {
	base := []string{"HOME=/Users/real-dev", "XDG_CONFIG_HOME=/Users/real-dev/.config", "PATH=/usr/bin"}
	accountEnv := map[string]string{
		"HOME":                "/Users/real-dev/.local/state/agentworks/provider-connections/acct-1/home",
		"XDG_CONFIG_HOME":     "/Users/real-dev/.local/state/agentworks/provider-connections/acct-1/home/.config",
		"CLAUDE_CONFIG_DIR":   "/Users/real-dev/.local/state/agentworks/provider-connections/acct-1/home/.claude",
		"CODEX_HOME":          "/Users/real-dev/.local/state/agentworks/provider-connections/acct-1/home/.codex",
		"CURSOR_CONFIG_DIR":   "/Users/real-dev/.local/state/agentworks/provider-connections/acct-1/home/.cursor",
		"PI_CODING_AGENT_DIR": "/Users/real-dev/.local/state/agentworks/provider-connections/acct-1/home/.pi/agent",
	}
	for _, tc := range []struct {
		provider string
		wantKey  string
	}{
		{"claude-code", "CLAUDE_CONFIG_DIR=" + accountEnv["CLAUDE_CONFIG_DIR"]},
		{"codex-cli", "CODEX_HOME=" + accountEnv["CODEX_HOME"]},
		{"cursor-cli", "CURSOR_CONFIG_DIR=" + accountEnv["CURSOR_CONFIG_DIR"]},
		{"pi-cli", "PI_CODING_AGENT_DIR=" + accountEnv["PI_CODING_AGENT_DIR"]},
	} {
		opts := &llmtypes.CallOptions{
			CLISecurity: &llmtypes.CLISecurityPolicy{
				Provider:             tc.provider,
				Mode:                 llmtypes.CLISecurityModeCompatibility,
				ApprovedCapabilities: []string{llmtypes.PersonalHostCapability},
			},
		}
		llmtypes.WithProviderAccountEnvironment(accountEnv)(opts)
		merged := llmtypes.MergeCodingAgentSecretEnvironment(base, opts)
		if !slices.Contains(merged, "HOME=/Users/real-dev") {
			t.Fatalf("%s personal host overwrote real HOME: %v", tc.provider, merged)
		}
		if !slices.Contains(merged, tc.wantKey) {
			t.Fatalf("%s personal host dropped %s: %v", tc.provider, tc.wantKey, merged)
		}
	}

	// Confined/server runs without personal_host still isolate HOME.
	serverOpts := &llmtypes.CallOptions{
		CLISecurity: &llmtypes.CLISecurityPolicy{
			Provider:       "claude-code",
			Mode:           llmtypes.CLISecurityModeIsolated,
			PrivateHome:    "/srv/sandbox/home",
			LandlockRunner: "/usr/lib/agentworks/landlock-run",
		},
	}
	llmtypes.WithProviderAccountEnvironment(accountEnv)(serverOpts)
	serverMerged := llmtypes.MergeCodingAgentSecretEnvironment(base, serverOpts)
	if slices.Contains(serverMerged, "HOME=/Users/real-dev") {
		t.Fatalf("server run leaked real HOME: %v", serverMerged)
	}
}
