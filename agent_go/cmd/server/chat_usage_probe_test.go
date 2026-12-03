package server

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// The usage chip is the one place showing plan limits (owner, 2026-10-29). With nothing reported by the chat,
// the server asks the provider, but only for the chat's own provider and account: the request runs in that
// account's HOME, never for an account the chat's owner may not run on or for another provider, and is asked
// once per account within the cache time.
func TestChatUsageProbeAsksOnlyTheChatsAccount(t *testing.T) {
	env := newProviderAccountsEnv(t, "")
	account := env.addAccount(t, "alice", map[string]interface{}{"provider": "claude-code", "display_name": "Alice Claude", "auth_method": "cli_login"})
	wantHome, _ := providerConnectionHome(account.ID)
	reset := func() {
		chatUsageProbes.mu.Lock()
		chatUsageProbes.results, chatUsageProbes.running = map[string]chatUsageProbeResult{}, map[string]bool{}
		chatUsageProbes.mu.Unlock()
	}
	reset()
	original := readNativeAccountUsage
	t.Cleanup(func() { readNativeAccountUsage = original; reset() })
	var calls atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	readNativeAccountUsage = func(_ context.Context, provider string, environment []string) (llmtypes.AccountUsage, error) {
		calls.Add(1)
		close(started)
		<-release
		if provider != "claude-code" || envValue(environment, "HOME") != wantHome || envValue(environment, "AUTH_SECRET") != "" {
			t.Error("quota request ran outside the chat account's environment")
		}
		return llmtypes.AccountUsage{Windows: []llmtypes.AccountUsageWindow{{Label: "5-hour limit", UsedPercent: 42}, {Label: "Weekly · Opus", UsedPercent: 90}}}, nil
	}

	if limits := env.api.probedChatLimits("bob", "claude-code", account.ID); limits != nil || calls.Load() != 0 {
		t.Fatalf("asked about a private account for someone it is not shared with: %v", limits)
	}
	if limits := env.api.probedChatLimits("alice", "codex-cli", account.ID); limits != nil || calls.Load() != 0 {
		t.Fatalf("asked another provider about this account: %v", limits)
	}
	// A blocked provider must not block the GET, and another GET must reuse its in-flight probe.
	returned := make(chan []chatUsageLimit, 1)
	go func() { returned <- env.api.probedChatLimits("alice", "claude-code", account.ID) }()
	select {
	case limits := <-returned:
		if limits != nil {
			t.Fatalf("first read should have no cached usage: %v", limits)
		}
	case <-time.After(time.Second):
		t.Fatal("chat-context waited for the provider probe")
	}
	<-started
	if limits := env.api.probedChatLimits("alice", "claude-code", account.ID); limits != nil || calls.Load() != 1 {
		t.Fatalf("in-flight probe was not reused: %v", limits)
	}
	close(release)
	deadline := time.Now().Add(time.Second)
	for {
		chatUsageProbes.mu.Lock()
		running := chatUsageProbes.running["claude-code|"+account.ID]
		chatUsageProbes.mu.Unlock()
		if !running {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("probe did not finish")
		}
		time.Sleep(time.Millisecond)
	}
	limits := env.api.probedChatLimits("alice", "claude-code", account.ID)
	if calls.Load() != 1 || len(limits) != 1 || limits[0].Label != "5h" || limits[0].UsedPercent != 42 {
		t.Fatalf("next read did not receive refreshed usage: %v", limits)
	}
	if limits := env.api.probedChatLimits("bob", "claude-code", account.ID); limits != nil {
		t.Fatalf("cached usage bypassed account authorization: %v", limits)
	}
}

func TestChatUsageProbeNoteNamesMuseAPIKey(t *testing.T) {
	if got := chatUsageProbeNote("muse-cli", []string{"HOME=/h", "META_API_KEY=k"}); got != museAPIKeyPlanNote {
		t.Fatalf("muse key note = %q", got)
	}
	if got := chatUsageProbeNote("muse-cli", []string{"HOME=/h", "META_API_KEY="}); got != "" {
		t.Fatalf("muse login note = %q", got)
	}
	if got := chatUsageProbeNote("codex-cli", []string{"META_API_KEY=k"}); got != "" {
		t.Fatalf("other provider note = %q", got)
	}
}

func TestChatUsageProbeForcesDumbTerm(t *testing.T) {
	base := []string{"HOME=/h", "PATH=/usr/bin", "TERM=xterm-256color", "COLORTERM=truecolor"}
	for _, provider := range []string{"claude-code", "codex-cli", "cursor-cli", "muse-cli", "agy-cli"} {
		got := nativeUsageEnvironment(provider, base)
		if envValue(got, "TERM") != "dumb" {
			t.Fatalf("%s: expected TERM=dumb, got %v", provider, got)
		}
		if envValue(got, "COLORTERM") != "" {
			t.Fatalf("%s: expected COLORTERM stripped, got %v", provider, got)
		}
		for _, entry := range got {
			if entry == "TERM=xterm-256color" {
				t.Fatalf("%s: inherited TERM leaked: %v", provider, got)
			}
		}
	}
}

func TestNonInteractiveCLIEnvForcesDumbTerm(t *testing.T) {
	got := nonInteractiveCLIEnv([]string{"HOME=/h", "TERM=xterm-256color", "COLORTERM=truecolor", "PATH=/usr/bin"})
	if envValue(got, "TERM") != "dumb" || envValue(got, "COLORTERM") != "" || envValue(got, "HOME") != "/h" || envValue(got, "PATH") != "/usr/bin" {
		t.Fatalf("unexpected nonInteractiveCLIEnv: %v", got)
	}
}

func TestChatUsageProbeNoteCoversAllProvidersAndFailures(t *testing.T) {
	cases := []struct {
		name     string
		provider string
		env      []string
		reason   string
		want     string
	}{
		{"claude api key", "claude-code", []string{"ANTHROPIC_API_KEY=k"}, "", claudeAPIKeyPlanNote},
		{"claude oauth overrides api key", "claude-code", []string{"ANTHROPIC_API_KEY=k", "CLAUDE_CODE_OAUTH_TOKEN=t"}, "", ""},
		{"codex openai key", "codex-cli", []string{"OPENAI_API_KEY=k"}, "", codexAPIKeyPlanNote},
		{"codex key", "codex-cli", []string{"CODEX_API_KEY=k"}, "", codexAPIKeyPlanNote},
		{"cursor api key", "cursor-cli", []string{"CURSOR_API_KEY=k"}, "", cursorAPIKeyPlanNote},
		{"cursor sdk memory store", "cursor-cli", []string{"AGENT_CLI_CREDENTIAL_STORE=memory", "CURSOR_AUTH_TOKEN="}, "", cursorAPIKeyPlanNote},
		{"cursor sdk with explicit auth token", "cursor-cli", []string{"AGENT_CLI_CREDENTIAL_STORE=memory", "CURSOR_AUTH_TOKEN=tok"}, "", ""},
		{"agy gemini key", "agy-cli", []string{"GEMINI_API_KEY=k"}, "", agyAPIKeyPlanNote},
		{"timeout failure", "agy-cli", []string{"HOME=/h"}, "timeout", "Plan use check timed out. Try again shortly."},
		{"not signed in", "agy-cli", []string{"HOME=/h"}, "not_signed_in", "Sign in to this account to see its plan use."},
		{"sign in expired", "agy-cli", []string{"HOME=/h"}, "sign_in_expired", "Sign in to this account to see its plan use."},
		{"unsupported cli", "agy-cli", []string{"HOME=/h"}, "unsupported", "Update this CLI to see its plan use."},
		{"cli unavailable", "claude-code", []string{"HOME=/h"}, "cli_unavailable", "This CLI is not installed on the server."},
		{"generic probe failure", "codex-cli", []string{"HOME=/h"}, "quota_read_failed", "Could not check plan use right now."},
	}
	for _, tc := range cases {
		if got := chatUsageProbeNote(tc.provider, tc.env, tc.reason); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
