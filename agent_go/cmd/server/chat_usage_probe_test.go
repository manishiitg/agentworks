package server

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/nativeusage"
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
	googleHome := t.TempDir()
	cliDir := filepath.Join(googleHome, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(cliDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cliDir, "antigravity-oauth-token"), []byte("oauth-token"), 0o600); err != nil {
		t.Fatal(err)
	}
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
		{"agy google oauth with ambient gemini key", "agy-cli", []string{"HOME=" + googleHome, "GEMINI_API_KEY=k"}, "", ""},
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

func TestNativeUsageEnvironmentAllowsAgyCredentials(t *testing.T) {
	got := nativeUsageEnvironment("agy-cli", []string{
		"HOME=/h",
		"PATH=/usr/bin",
		"GEMINI_API_KEY=example-key",
		"AGY_ACP_FORCE_FILE_STORAGE=1",
		"SSH_CONNECTION=127.0.0.1 1 127.0.0.1 22",
		"UNRELATED_SECRET=nope",
	})
	if envValue(got, "GEMINI_API_KEY") != "example-key" ||
		envValue(got, "AGY_ACP_FORCE_FILE_STORAGE") != "1" ||
		envValue(got, "SSH_CONNECTION") == "" {
		t.Fatalf("expected agy credentials/env preserved, got %v", got)
	}
	if envValue(got, "UNRELATED_SECRET") != "" {
		t.Fatalf("unexpected secret leaked into agy probe env: %v", got)
	}
}

func TestSelectChatUsageLimitsModelAwareAndSplitWindows(t *testing.T) {
	t5h := time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC)
	t7d := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)

	// Antigravity: pick the active model's family bucket, ordering 5h before 7d.
	agyWindows := []llmtypes.AccountUsageWindow{
		{Label: "Gemini · Weekly limit", UsedPercent: 14, ResetsAt: &t7d},
		{Label: "Gemini · 5-hour limit", UsedPercent: 34, ResetsAt: &t5h},
		{Label: "Gemini Carbon · Weekly limit", UsedPercent: 51, ResetsAt: &t7d},
		{Label: "Gemini Carbon · 5-hour limit", UsedPercent: 67, ResetsAt: &t5h},
		{Label: "Gemini Argon · Weekly limit", UsedPercent: 21, ResetsAt: &t7d},
		{Label: "Gemini Argon · 5-hour limit", UsedPercent: 43, ResetsAt: &t5h},
		{Label: "Claude & GPT · Weekly limit", UsedPercent: 82, ResetsAt: &t7d},
		{Label: "Claude & GPT · 5-hour limit", UsedPercent: 91, ResetsAt: &t5h},
	}
	agyClaude := selectChatUsageLimits("agy-cli", "claude-sonnet-4-6", agyWindows)
	if len(agyClaude) != 2 || agyClaude[0].Label != "5h" || agyClaude[0].UsedPercent != 91 || agyClaude[1].Label != "7d" || agyClaude[1].UsedPercent != 82 {
		t.Fatalf("agy claude model should pick Claude & GPT bucket (5h then 7d), got %+v", agyClaude)
	}
	agyGemini := selectChatUsageLimits("agy-cli", "gemini-3-pro", agyWindows)
	if len(agyGemini) != 2 || agyGemini[0].Label != "5h" || agyGemini[0].UsedPercent != 34 || agyGemini[1].Label != "7d" || agyGemini[1].UsedPercent != 14 {
		t.Fatalf("agy gemini model should pick Gemini bucket, got %+v", agyGemini)
	}
	// Bare gemini-pro-orchestrator (and effort variants) is Orchestrator (Carbon), not plain Gemini.
	for _, model := range []string{"gemini-pro-orchestrator", "gemini-pro-orchestrator-high"} {
		agyCarbon := selectChatUsageLimits("agy-cli", model, agyWindows)
		if len(agyCarbon) != 2 || agyCarbon[0].Label != "5h" || agyCarbon[0].UsedPercent != 67 || agyCarbon[1].Label != "7d" || agyCarbon[1].UsedPercent != 51 {
			t.Fatalf("agy %s should pick Gemini Carbon bucket (67/51), got %+v", model, agyCarbon)
		}
	}
	agyArgon := selectChatUsageLimits("agy-cli", "gemini-pro-orchestrator-argon", agyWindows)
	if len(agyArgon) != 2 || agyArgon[0].Label != "5h" || agyArgon[0].UsedPercent != 43 || agyArgon[1].Label != "7d" || agyArgon[1].UsedPercent != 21 {
		t.Fatalf("agy gemini-pro-orchestrator-argon should pick Gemini Argon bucket, got %+v", agyArgon)
	}
	agyNeon := selectChatUsageLimits("agy-cli", "gemini-pro-orchestrator-neon", agyWindows)
	if len(agyNeon) != 2 || agyNeon[0].Label != "5h" || agyNeon[0].UsedPercent != 34 || agyNeon[1].Label != "7d" || agyNeon[1].UsedPercent != 14 {
		t.Fatalf("agy gemini-pro-orchestrator-neon should pick Gemini bucket, got %+v", agyNeon)
	}
	// Falls back to plain Gemini when Carbon windows are absent.
	agyCarbonFallback := selectChatUsageLimits("agy-cli", "gemini-pro-orchestrator", agyWindows[:2])
	if len(agyCarbonFallback) != 2 || agyCarbonFallback[0].UsedPercent != 34 || agyCarbonFallback[1].UsedPercent != 14 {
		t.Fatalf("agy gemini-pro-orchestrator fallback should pick Gemini bucket, got %+v", agyCarbonFallback)
	}

	// Claude Code: include only the matching model-scoped weekly window when model is known.
	claudeWindows := []llmtypes.AccountUsageWindow{
		{Label: "5-hour limit", UsedPercent: 20, ResetsAt: &t5h},
		{Label: "Weekly limit", UsedPercent: 45, ResetsAt: &t7d},
		{Label: "Weekly Opus limit", UsedPercent: 88, ResetsAt: &t7d},
		{Label: "Weekly · Sonnet", UsedPercent: 30, ResetsAt: &t7d},
	}
	claudeOpus := selectChatUsageLimits("claude-code", "claude-opus-4-6", claudeWindows)
	if len(claudeOpus) != 3 || claudeOpus[2].Label != "7d · Opus" || claudeOpus[2].UsedPercent != 88 {
		t.Fatalf("claude opus should include 7d · Opus, got %+v", claudeOpus)
	}
	claudeSonnet := selectChatUsageLimits("claude-code", "claude-sonnet-4-6", claudeWindows)
	if len(claudeSonnet) != 3 || claudeSonnet[2].Label != "7d · Sonnet" || claudeSonnet[2].UsedPercent != 30 {
		t.Fatalf("claude sonnet should include 7d · Sonnet, got %+v", claudeSonnet)
	}
	claudeNoModel := selectChatUsageLimits("claude-code", "", claudeWindows)
	if len(claudeNoModel) != 2 {
		t.Fatalf("claude without model should keep only headline windows, got %+v", claudeNoModel)
	}

	// Cursor: keep Monthly total plus Auto and API splits; fallbackLimitAppliesToModel filters per model.
	cursorWindows := []llmtypes.AccountUsageWindow{
		{Label: "Monthly total", UsedPercent: 42, ResetsAt: &t7d},
		{Label: "Monthly Auto", UsedPercent: 100, ResetsAt: &t7d},
		{Label: "Monthly API", UsedPercent: 25, ResetsAt: &t7d},
	}
	cursorLimits := selectChatUsageLimits("cursor-cli", "claude-4-sonnet", cursorWindows)
	if len(cursorLimits) != 3 || cursorLimits[0].Label != "month" || cursorLimits[1].Label != "month · Auto" || cursorLimits[2].Label != "month · API" {
		t.Fatalf("cursor split windows = %+v", cursorLimits)
	}
	if fallbackLimitAppliesToModel("cursor-cli", "claude-4-sonnet", "month · Auto") {
		t.Fatal("Cursor Auto exhaustion should not block an API model fallback")
	}
	if !fallbackLimitAppliesToModel("cursor-cli", "auto", "month · Auto") {
		t.Fatal("Cursor Auto exhaustion must apply to auto model fallback")
	}
	if !fallbackLimitAppliesToModel("cursor-cli", "claude-4-sonnet", "month · API") {
		t.Fatal("Cursor API limit must apply to API model fallback")
	}

	// mergeExtraChatUsageLimits appends split/model-scoped windows without overwriting live headline windows.
	merged := mergeExtraChatUsageLimits(
		[]chatUsageLimit{{Label: "5h", UsedPercent: 22}, {Label: "7d", UsedPercent: 46}},
		claudeOpus,
	)
	if len(merged) != 3 || merged[0].UsedPercent != 22 || merged[2].Label != "7d · Opus" {
		t.Fatalf("merged limits = %+v", merged)
	}
}

func TestAnnotateChatUsagePaceAndCompactEarlyApplies(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	limits := []chatUsageLimit{
		// 5h window: 2h elapsed (40%), 80% used => 2.0x pace => fast (~2.0x)
		{Label: "5h", UsedPercent: 80, ResetsAt: now.Add(3 * time.Hour).Format(time.RFC3339)},
		// 7d window: 3.5d elapsed (50%), 44% used => 0.88x => no badge
		{Label: "7d", UsedPercent: 44, ResetsAt: now.Add(84 * time.Hour).Format(time.RFC3339)},
		// 7d · Opus: 2.1d elapsed (30%), 75% used => 2.5x => hot
		{Label: "7d · Opus", UsedPercent: 75, ResetsAt: now.Add(168*time.Hour - 21*24*time.Hour/10).Format(time.RFC3339)},
		// First 5% of window (10m into 5h): suppressed to avoid reset spikes
		{Label: "5h", UsedPercent: 20, ResetsAt: now.Add(5*time.Hour - 10*time.Minute).Format(time.RFC3339)},
		// Already 100% full: bar is full, no pace tag
		{Label: "month", UsedPercent: 100, ResetsAt: now.Add(15 * 24 * time.Hour).Format(time.RFC3339)},
	}
	got := annotateChatUsagePace(limits, now)
	if got[0].PaceLabel != "~2.0× pace" || got[0].PaceTone != "fast" {
		t.Fatalf("5h fast pace = %+v", got[0])
	}
	if got[1].PaceLabel != "" || got[1].PaceTone != "" {
		t.Fatalf("7d normal pace should stay quiet, got %+v", got[1])
	}
	if got[2].PaceLabel != "~2.5× pace" || got[2].PaceTone != "hot" {
		t.Fatalf("7d · Opus hot pace = %+v", got[2])
	}
	if got[3].PaceLabel != "" {
		t.Fatalf("early-window spike should stay quiet, got %+v", got[3])
	}
	if got[4].PaceLabel != "" {
		t.Fatalf("full 100%% window should not add pace tag, got %+v", got[4])
	}

	if compactEarlyApplies(272_000) || compactEarlyApplies(200_000) || compactEarlyApplies(128_000) || compactEarlyApplies(400_000) {
		t.Fatal("Compact at 400K must be hidden on <=400K context windows")
	}
	if !compactEarlyApplies(1_000_000) || !compactEarlyApplies(0) {
		t.Fatal("Compact at 400K must apply on >400K or unknown context windows")
	}
}

func TestChatContextAccountInfoLabelsAndAPIKeySpend(t *testing.T) {
	env := newProviderAccountsEnv(t, "")
	t.Setenv("SUPPORTED_LLM_PROVIDERS", "claude-code,codex-cli,cursor-cli,muse-cli,pi-cli,agy-cli")
	piAccount := env.addAccount(t, "alice", map[string]interface{}{
		"provider":            "pi-cli",
		"display_name":        "OpenRouter key",
		"auth_method":         "api_key",
		"underlying_provider": "openrouter",
		"credential":          "example-key",
	})
	agyAccount := env.addAccount(t, "alice", map[string]interface{}{
		"provider":     "agy-cli",
		"display_name": "Work Google",
		"auth_method":  "cli_login",
	})

	label, billing, _ := env.api.chatContextAccountInfo(context.Background(), "alice", chatUsageSubject{
		owner:      "alice",
		provider:   "pi-cli",
		model:      "custom/deepseek-r1",
		connection: piAccount.ID,
	})
	if label != "OpenRouter key" || billing != billingAPIKey {
		t.Fatalf("pi account info = (%q, %q), want (OpenRouter key, api_key)", label, billing)
	}

	agyLabel, agyBilling, agySpend := env.api.chatContextAccountInfo(context.Background(), "alice", chatUsageSubject{
		owner:      "alice",
		provider:   "agy-cli",
		model:      "claude-sonnet-4-6",
		connection: agyAccount.ID,
	})
	if agyLabel != "Work Google · Claude & GPT" || agyBilling != billingSubscription || agySpend != nil {
		t.Fatalf("agy account info = (%q, %q, %+v)", agyLabel, agyBilling, agySpend)
	}

	// Another user without admission must not see Alice's private account display name.
	deniedLabel, deniedBilling, _ := env.api.chatContextAccountInfo(context.Background(), "bob", chatUsageSubject{
		owner:      "bob",
		provider:   "pi-cli",
		connection: piAccount.ID,
	})
	if deniedLabel != "" || deniedBilling != "" {
		t.Fatalf("unauthorized user leaked account info: (%q, %q)", deniedLabel, deniedBilling)
	}
}

func TestChatUsagePrefersSharedAccountLimitsAcrossThreads(t *testing.T) {
	env := newProviderAccountsEnv(t, "")
	t.Setenv("SUPPORTED_LLM_PROVIDERS", "claude-code,codex-cli")
	account := env.addAccount(t, "alice", map[string]interface{}{"provider": "claude-code", "display_name": "Alice Claude", "auth_method": "cli_login"})

	reset := func() {
		chatUsageProbes.mu.Lock()
		chatUsageProbes.results, chatUsageProbes.running = map[string]chatUsageProbeResult{}, map[string]bool{}
		chatUsageProbes.mu.Unlock()
		subscriptionLimits.Lock()
		delete(subscriptionLimits.snapshots, accountLimitKey("claude-code", account.ID))
		subscriptionLimits.Unlock()
	}
	reset()
	t.Cleanup(reset)

	// Mark probe cache fresh so chatUsage reads without spawning an async probe goroutine.
	chatUsageProbes.mu.Lock()
	chatUsageProbes.results["claude-code|"+account.ID] = chatUsageProbeResult{
		windows: []llmtypes.AccountUsageWindow{
			{Label: "5-hour limit", UsedPercent: 20},
			{Label: "Weekly limit", UsedPercent: 40},
			{Label: "Weekly · Opus", UsedPercent: 80},
		},
		expires: time.Now().Add(time.Minute),
	}
	chatUsageProbes.mu.Unlock()

	// Thread B pushed a newer live event into the shared account cache.
	subscriptionLimits.put("claude-code", account.ID, "event", time.Now(), []llmtypes.AccountUsageWindow{
		{Label: "5-hour limit", UsedPercent: 48},
		{Label: "Weekly limit", UsedPercent: 62},
	})

	// Thread A still holds older per-session limits in nativeCosts.
	env.api.nativeCostsMu.Lock()
	if env.api.nativeCosts == nil {
		env.api.nativeCosts = map[string]*nativeCostAccountant{}
	}
	env.api.nativeCosts["thread-a"] = &nativeCostAccountant{
		state: nativeCostState{Provider: "claude-code"},
		usage: nativeusage.PrivateUsage{
			ContextUsed:   64_000,
			ContextWindow: 1_000_000,
			Limits: []nativeusage.Limit{
				{Name: "five_hour", UsedPercent: 12},
				{Name: "seven_day", UsedPercent: 30},
			},
		},
	}
	env.api.nativeCostsMu.Unlock()

	subject := chatUsageSubject{
		owner:      "alice",
		provider:   "claude-code",
		model:      "claude-opus-4-6",
		connection: account.ID,
	}
	usedA, windowA, limitsA := env.api.chatUsage("thread-a", subject, true)
	_, _, limitsB := env.api.chatUsage("thread-b", subject, true)

	if usedA != 64_000 || windowA != 1_000_000 {
		t.Fatalf("thread-a context = (%d, %d), want (64000, 1000000)", usedA, windowA)
	}
	for name, limits := range map[string][]chatUsageLimit{"thread-a": limitsA, "thread-b": limitsB} {
		if len(limits) != 3 ||
			limits[0].Label != "5h" || limits[0].UsedPercent != 48 ||
			limits[1].Label != "7d" || limits[1].UsedPercent != 62 ||
			limits[2].Label != "7d · Opus" || limits[2].UsedPercent != 80 {
			t.Fatalf("%s limits = %+v, want synced 5h=48 7d=62 7d·Opus=80", name, limits)
		}
	}

	// chatProbeWindowName also handles raw event window keys directly.
	if chatProbeWindowName("five_hour") != "five_hour" ||
		chatProbeWindowName("window_300m") != "five_hour" ||
		chatProbeWindowName("seven_day") != "seven_day" ||
		chatProbeWindowName("window_10080m") != "seven_day" ||
		chatProbeWindowName("month") != "month" {
		t.Fatal("chatProbeWindowName failed to recognize raw event window names")
	}
}
