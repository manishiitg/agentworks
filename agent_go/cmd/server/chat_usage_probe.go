package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	providers "github.com/manishiitg/multi-llm-provider-go"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/agycli"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/llmguard"
)

// The chat's usage chip is the one place that shows plan limits. When the chat's own session has not reported
// them yet, the server asks the provider for the chat's current account (a quota request, no model turn).
// Only that provider and that account are asked; the answer is kept for a few minutes per account.

var readNativeAccountUsage = providers.ReadAccountUsage

const (
	chatUsageProbeTTL       = 5 * time.Minute
	chatUsageProbeFailedTTL = 2 * time.Minute
	chatUsageProbeTimeout   = 20 * time.Second
)

type chatUsageProbeResult struct {
	windows []llmtypes.AccountUsageWindow
	// note says why the account reports no plan use, when that is known (museAPIKeyPlanNote).
	note    string
	expires time.Time
}

const (
	// museAPIKeyPlanNote: `muse usage` reports no allowance for an account that runs on an API key, and the key
	// always wins over a Muse login, so its plan block says so instead of "not reported yet".
	museAPIKeyPlanNote   = "Muse shows no plan use for an account that uses an API key. Remove the key and sign this account in with Muse to see its 5-hour and weekly use."
	claudeAPIKeyPlanNote = "Claude shows no plan use for an account that uses an API key."
	codexAPIKeyPlanNote  = "Codex shows no plan use for an account that uses an API key."
	cursorAPIKeyPlanNote = "Cursor shows no plan use for an API-key or SDK account."
	agyAPIKeyPlanNote    = "Antigravity shows no plan use for an account that uses a Gemini API key."
)

// chatUsageProbeNote is the reason the provider gave no plan windows for this account environment, or "".
func chatUsageProbeNote(provider string, environment []string, failureReason ...string) string {
	switch provider {
	case "muse-cli":
		if envValue(environment, "META_API_KEY") != "" {
			return museAPIKeyPlanNote
		}
	case "claude-code":
		if envValue(environment, "ANTHROPIC_API_KEY") != "" && envValue(environment, "CLAUDE_CODE_OAUTH_TOKEN") == "" {
			return claudeAPIKeyPlanNote
		}
	case "codex-cli":
		if envValue(environment, "CODEX_API_KEY") != "" || envValue(environment, "OPENAI_API_KEY") != "" {
			return codexAPIKeyPlanNote
		}
	case "cursor-cli":
		if envValue(environment, "CURSOR_API_KEY") != "" || (envValue(environment, "AGENT_CLI_CREDENTIAL_STORE") == "memory" && envValue(environment, "CURSOR_AUTH_TOKEN") == "") {
			return cursorAPIKeyPlanNote
		}
	case "agy-cli":
		if agycli.UsesAPIKey(envValue(environment, "HOME"), envValue(environment, "GEMINI_API_KEY")) {
			return agyAPIKeyPlanNote
		}
	}
	reason := ""
	if len(failureReason) > 0 {
		reason = strings.TrimSpace(failureReason[0])
	}
	switch reason {
	case "":
		return ""
	case "timeout":
		return "Plan use check timed out. Try again shortly."
	case "not_signed_in", "sign_in_expired":
		return "Sign in to this account to see its plan use."
	case "unsupported":
		return "Update this CLI to see its plan use."
	case "cli_unavailable":
		return "This CLI is not installed on the server."
	default:
		return "Could not check plan use right now."
	}
}

func canonicalUsageProbeConnection(provider, connectionID string) string {
	provider = chatProbeProvider(provider)
	connectionID = strings.TrimSpace(connectionID)
	if suffix, ok := strings.CutPrefix(connectionID, llmguard.ServerDefaultConnectionPrefix); ok {
		connectionID = "global:" + suffix
	}
	if provider != "" && connectionID == "server-default:"+provider {
		connectionID = "global:" + provider
	}
	return connectionID
}

// probedChatLimitsNote is the note from this account's last plan probe ("" when none or not probed yet).
func probedChatLimitsNote(provider, connectionID string) string {
	provider = chatProbeProvider(provider)
	connectionID = canonicalUsageProbeConnection(provider, connectionID)
	key := provider + "|" + connectionID
	chatUsageProbes.mu.Lock()
	defer chatUsageProbes.mu.Unlock()
	return chatUsageProbes.results[key].note
}

var chatUsageProbes = struct {
	mu      sync.Mutex
	results map[string]chatUsageProbeResult
	running map[string]bool
}{results: map[string]chatUsageProbeResult{}, running: map[string]bool{}}

// chatProbeProvider is the provider name the quota request knows for a chat's provider; "" when it has none.
func chatProbeProvider(provider string) string {
	for _, known := range []string{"claude-code", "codex-cli", "cursor-cli", "muse-cli", "agy-cli"} {
		if sameChatProvider(known, provider) {
			return known
		}
	}
	return ""
}

// probedChatLimits is the plan use of one account, asked of its provider when the chat itself reported none.
// owner is the chat's tab owner; the account must be one they may run on. "" connectionID means the chat's
// account is not known, so nothing is asked rather than guessing one.
func (api *StreamingAPI) probedChatLimits(owner, provider, connectionID string, requestedBy ...string) []chatUsageLimit {
	return api.probedChatLimitsForModel(owner, provider, "", connectionID, requestedBy...)
}

// currentAccountChatUsageLimits combines the shared live/probed account snapshot (subscriptionLimits)
// with any model-scoped or split windows retained from the last full probe, so every thread on the
// same CLI + account sees the freshest headline percentages immediately.
func currentAccountChatUsageLimits(provider, model, connectionID string, probeWindows []llmtypes.AccountUsageWindow) []chatUsageLimit {
	var limits []chatUsageLimit
	if snapshot, ok := subscriptionLimits.get(provider, connectionID); ok {
		limits = selectChatUsageLimits(provider, model, snapshot.Windows)
	}
	if len(probeWindows) > 0 {
		probeLimits := selectChatUsageLimits(provider, model, probeWindows)
		if len(limits) == 0 {
			limits = probeLimits
		} else {
			limits = mergeExtraChatUsageLimits(limits, probeLimits)
		}
	}
	return limits
}

// probedChatLimitsForModel selects the account's plan windows for a specific model (for example,
// Antigravity's Claude & GPT vs Gemini bucket, Claude's model-scoped weekly window, or Cursor's
// Monthly Auto/API split). Cached raw windows are reused across models on the same account.
func (api *StreamingAPI) probedChatLimitsForModel(owner, provider, model, connectionID string, requestedBy ...string) []chatUsageLimit {
	provider = chatProbeProvider(provider)
	connectionID = canonicalUsageProbeConnection(provider, connectionID)
	if provider == "" || connectionID == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), chatUsageProbeTimeout)
	environment, ok := api.chatUsageProbeAccount(ctx, owner, provider, connectionID)
	if !ok {
		cancel()
		return nil
	}
	key := provider + "|" + connectionID
	chatUsageProbes.mu.Lock()
	cached := chatUsageProbes.results[key]
	if time.Now().Before(cached.expires) || chatUsageProbes.running[key] {
		chatUsageProbes.mu.Unlock()
		cancel()
		return currentAccountChatUsageLimits(provider, model, connectionID, cached.windows)
	}
	chatUsageProbes.running[key] = true
	chatUsageProbes.mu.Unlock()

	by := owner
	if len(requestedBy) > 0 && requestedBy[0] != "" {
		by = requestedBy[0]
	}
	log.Printf("[ACCOUNT_LIMITS] action=probe account=%s provider=%s owner=%s by=%s", connectionID, provider, owner, by)

	// PLAT-746-876: a provider quota request took 5–6 seconds on chat-context GET.
	// Keep authorization above the cache read; only the probe moves off the request.
	go func() {
		defer cancel()
		defer recoverDetachedGoroutine("chat_usage_probe", key)
		refreshChatUsageProbe(ctx, key, owner, provider, connectionID, environment)
	}()
	return currentAccountChatUsageLimits(provider, model, connectionID, cached.windows)
}

func refreshChatUsageProbe(ctx context.Context, key, owner, provider, connectionID string, environment func() []string) {
	started := time.Now()
	defer func() {
		chatUsageProbes.mu.Lock()
		delete(chatUsageProbes.running, key)
		chatUsageProbes.mu.Unlock()
	}()
	env := environment()
	probeEnv := nativeUsageEnvironment(provider, env)
	usage, err := readNativeAccountUsage(ctx, provider, probeEnv)
	// Keep the complete selected-account snapshot for Limits. Failed probes never erase
	// known native windows, and a newer live event wins over this request's start.
	if err == nil {
		subscriptionLimits.put(provider, connectionID, "probe", started, usage.Windows)
	}
	windows := append([]llmtypes.AccountUsageWindow(nil), usage.Windows...)
	ttl, reason := chatUsageProbeTTL, ""
	if err != nil {
		ttl, reason = chatUsageProbeFailedTTL, "probe_failed"
		var failure llmtypes.AccountUsageFailure
		if errors.As(err, &failure) {
			reason = string(failure)
		}
	}
	chatUsageProbes.mu.Lock()
	if err != nil {
		windows = chatUsageProbes.results[key].windows
	}
	shown := selectChatUsageLimits(provider, "", windows)
	note := ""
	if len(shown) == 0 {
		noteEnv := env
		if provider == "cursor-cli" {
			// Cursor SDK mode adds AGENT_CLI_CREDENTIAL_STORE=memory in probeEnv.
			noteEnv = probeEnv
		}
		note = chatUsageProbeNote(provider, noteEnv, reason)
	}
	chatUsageProbes.results[key] = chatUsageProbeResult{windows: windows, note: note, expires: time.Now().Add(ttl)}
	delete(chatUsageProbes.running, key)
	chatUsageProbes.mu.Unlock()
	// Provider errors can carry account details; log only the outcome.
	log.Printf("[CHAT_USAGE] probe provider=%s account=%s owner=%s term=dumb success=%t windows=%d shown=%d reason=%s elapsed_ms=%d", provider, connectionID, owner, err == nil, len(usage.Windows), len(shown), reason, time.Since(started).Milliseconds())
}

// selectChatUsageLimits projects raw provider quota windows into the chat's plan limits for a specific
// provider and model:
//   - Antigravity: chooses the model's quota family (Claude & GPT vs Gemini / Argon / Carbon) instead of
//     always taking Gemini first.
//   - Claude Code: adds the model-scoped weekly window (for example "7d · Opus") when it matches model.
//   - Cursor: includes "month · Auto" and "month · API" alongside "month" for expanded plan detail.
func selectChatUsageLimits(provider, model string, windows []llmtypes.AccountUsageWindow) []chatUsageLimit {
	if len(windows) == 0 {
		return nil
	}
	key := chatProviderKey(provider)
	switch key {
	case "agy":
		return selectAgyChatUsageLimits(model, windows)
	case "claude":
		return selectClaudeChatUsageLimits(model, windows)
	case "cursor":
		return selectCursorChatUsageLimits(windows)
	}
	var limits []chatUsageLimit
	for _, w := range windows {
		limits = appendChatUsageLimit(limits, chatProbeWindowName(w.Label), w.UsedPercent, windowResetTime(w))
	}
	return limits
}

func windowResetTime(w llmtypes.AccountUsageWindow) time.Time {
	if w.ResetsAt != nil {
		return *w.ResetsAt
	}
	return time.Time{}
}

func agyModelFamily(model string) string {
	lower := strings.ToLower(strings.TrimSpace(model))
	if lower == "" {
		return ""
	}
	for _, marker := range []string{"claude", "opus", "sonnet", "haiku", "gpt", "openai", "o1", "o3", "o4"} {
		if strings.Contains(lower, marker) {
			return "Claude & GPT"
		}
	}
	if strings.Contains(lower, "argon") {
		return "Gemini Argon"
	}
	if strings.Contains(lower, "carbon") {
		return "Gemini Carbon"
	}
	base := lower
	for _, suffix := range []string{"-minimal", "-low", "-medium", "-high", "-xhigh", "-max"} {
		if trimmed, ok := strings.CutSuffix(base, suffix); ok {
			base = trimmed
			break
		}
	}
	// Bare `gemini-pro-orchestrator` is Orchestrator (Carbon) in agycli_models.go.
	if base == "gemini-pro-orchestrator" {
		return "Gemini Carbon"
	}
	return "Gemini"
}

func filterWindowsByFamily(windows []llmtypes.AccountUsageWindow, family string) []llmtypes.AccountUsageWindow {
	var matched []llmtypes.AccountUsageWindow
	for _, w := range windows {
		prefix, _, ok := strings.Cut(w.Label, " · ")
		if ok && strings.EqualFold(strings.TrimSpace(prefix), family) {
			matched = append(matched, w)
		}
	}
	return matched
}

func selectAgyChatUsageLimits(model string, windows []llmtypes.AccountUsageWindow) []chatUsageLimit {
	chosen := windows
	if family := agyModelFamily(model); family != "" {
		matched := filterWindowsByFamily(windows, family)
		fallbackUsed := false
		if len(matched) > 0 {
			chosen = matched
		} else if strings.HasPrefix(family, "Gemini ") {
			if fallback := filterWindowsByFamily(windows, "Gemini"); len(fallback) > 0 {
				chosen = fallback
				fallbackUsed = true
			}
		}
		logOnChange(
			fmt.Sprintf("agy_family|%s|%s|%d|%t|%d", model, family, len(matched), fallbackUsed, len(windows)),
			"[CHAT_USAGE] event=agy_family_selected model=%s family=%q matched=%d fallback=%t total_windows=%d",
			model, family, len(matched), fallbackUsed, len(windows),
		)
	}
	var limits []chatUsageLimit
	// Emit 5h before 7d so the collapsed header and PlanBlock match Claude/Codex/Muse order.
	for _, want := range []string{"five_hour", "seven_day"} {
		for _, w := range chosen {
			if name := chatProbeWindowName(w.Label); name == want {
				limits = appendChatUsageLimit(limits, name, w.UsedPercent, windowResetTime(w))
			}
		}
	}
	return limits
}

func claudeModelScopedLabel(label string) (string, bool) {
	trimmed := strings.TrimSpace(label)
	if scope, ok := strings.CutPrefix(trimmed, "Weekly · "); ok && strings.TrimSpace(scope) != "" {
		return strings.TrimSpace(scope), true
	}
	if rest, ok := strings.CutPrefix(trimmed, "Weekly "); ok {
		if scope, ok := strings.CutSuffix(rest, " limit"); ok && strings.TrimSpace(scope) != "" {
			return strings.TrimSpace(scope), true
		}
	}
	return "", false
}

func claudeModelMatchesScope(model, scope string) bool {
	modelLower := strings.ToLower(strings.TrimSpace(model))
	scopeLower := strings.ToLower(strings.TrimSpace(scope))
	if modelLower == "" || scopeLower == "" {
		return false
	}
	if strings.Contains(modelLower, scopeLower) {
		return true
	}
	fields := strings.Fields(scopeLower)
	if len(fields) == 0 {
		return false
	}
	for _, token := range fields {
		if len(token) < 3 || !strings.Contains(modelLower, token) {
			return false
		}
	}
	return true
}

func selectClaudeChatUsageLimits(model string, windows []llmtypes.AccountUsageWindow) []chatUsageLimit {
	var limits []chatUsageLimit
	for _, w := range windows {
		if name := chatProbeWindowName(w.Label); name != "" {
			limits = appendChatUsageLimit(limits, name, w.UsedPercent, windowResetTime(w))
		}
	}
	if strings.TrimSpace(model) == "" {
		return limits
	}
	for _, w := range windows {
		scope, ok := claudeModelScopedLabel(w.Label)
		if !ok || !claudeModelMatchesScope(model, scope) {
			continue
		}
		limits = appendCustomChatUsageLimit(limits, "7d · "+scope, w.UsedPercent, windowResetTime(w))
	}
	return limits
}

func selectCursorChatUsageLimits(windows []llmtypes.AccountUsageWindow) []chatUsageLimit {
	var limits []chatUsageLimit
	for _, w := range windows {
		switch strings.TrimSpace(w.Label) {
		case "Monthly total":
			limits = appendChatUsageLimit(limits, "month", w.UsedPercent, windowResetTime(w))
		case "Monthly Auto":
			limits = appendCustomChatUsageLimit(limits, "month · Auto", w.UsedPercent, windowResetTime(w))
		case "Monthly API":
			limits = appendCustomChatUsageLimit(limits, "month · API", w.UsedPercent, windowResetTime(w))
		}
	}
	return limits
}

// mergeExtraChatUsageLimits appends model-scoped or split windows (labels carrying " · ")
// without overwriting live headline windows already reported by the active session.
func mergeExtraChatUsageLimits(live, extra []chatUsageLimit) []chatUsageLimit {
	for _, item := range extra {
		if !strings.Contains(item.Label, " · ") {
			continue
		}
		exists := false
		for _, cur := range live {
			if cur.Label == item.Label {
				exists = true
				break
			}
		}
		if !exists {
			live = append(live, item)
		}
	}
	return live
}

// chatProbeWindowName maps the quota request's window labels to the headline names the chip knows.
// Model-scoped windows ("Weekly · Opus", "Weekly Opus limit") are handled by selectClaudeChatUsageLimits.
func chatProbeWindowName(label string) string {
	if at := strings.LastIndex(label, " · "); at >= 0 && !strings.HasPrefix(label, "Weekly · ") {
		label = label[at+len(" · "):]
	}
	switch label {
	case "5-hour limit", "5h", "five_hour", "window_300m":
		return "five_hour"
	case "Weekly limit", "7d", "seven_day", "window_10080m":
		return "seven_day"
	case "Monthly total", "month":
		return "month"
	}
	return ""
}

// chatUsageProbeAccount checks the chat's owner may run on the account and returns how to build its environment:
// the account's own HOME and credentials, or the server account's.
func (api *StreamingAPI) chatUsageProbeAccount(ctx context.Context, owner, provider, connectionID string) (func() []string, bool) {
	if connectionID == "global:"+provider || connectionID == llmguard.ServerDefaultConnectionPrefix+provider {
		if !api.serverAccountAvailableToCaller(ctx, owner, provider) {
			return nil, false
		}
		return func() []string {
			keys := MergedProviderAPIKeys(ctx)
			if provider == "claude-code" {
				return serverClaudeSetupEnvironment(keys)
			}
			return providerConnectionSetupEnvironment(providerConnectionEnvLabel(provider, connectionID), keys, true)
		}, true
	}
	if strings.HasPrefix(connectionID, "global:") || strings.HasPrefix(connectionID, llmguard.ServerDefaultConnectionPrefix) {
		return nil, false // another provider's server account
	}
	providerConnectionsMu.Lock()
	records, err := loadProviderConnections(ctx)
	providerConnectionsMu.Unlock()
	if err != nil {
		return nil, false
	}
	for _, record := range records {
		if record.ID != connectionID {
			continue
		}
		if !sameChatProvider(record.Provider, provider) || !providerEnabled(record.Provider) || personalProviderConnectionsLocked(record.Provider) {
			return nil, false
		}
		if record.OwnerUserID != owner {
			if _, err := api.admitProviderAccount(ctx, providerAccountScope{Principal: owner}, record.Provider, record.ID); err != nil {
				return nil, false
			}
		}
		recordCopy := record
		return func() []string {
			keys, err := providerConnectionRuntimeKeys(recordCopy)
			if err != nil {
				return nil
			}
			return providerConnectionSetupEnvironment(providerConnectionEnvLabel(provider, connectionID), keys)
		}, true
	}
	return nil, false
}

// nativeUsageEnvironment keeps the child-process allowlist and this provider's selected account paths and
// credentials. The quota request needs no unrelated server secrets or keys.
func nativeUsageEnvironment(provider string, environment []string) []string {
	// SDK browser login is a user API key. The CLI dashboard token may belong
	// to a different account even under the same HOME; never report its quota.
	if provider == "cursor-cli" && providers.CursorSDKEnabled() {
		environment = append(append([]string{}, environment...), "AGENT_CLI_CREDENTIAL_STORE=memory", "CURSOR_AUTH_TOKEN=")
	}
	allowed := map[string]bool{}
	for _, key := range minimalChildEnvBase {
		if key == "TERM" {
			continue
		}
		allowed[key] = true
	}
	for _, key := range []string{"USERPROFILE", "APPDATA", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME"} {
		allowed[key] = true
	}
	credentials := map[string][]string{
		"claude-code": {"CLAUDE_CONFIG_DIR", "CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL"},
		"codex-cli":   {"CODEX_HOME", "CODEX_API_KEY", "OPENAI_API_KEY", "OPENAI_BASE_URL"},
		"cursor-cli":  {"CURSOR_API_KEY", "CURSOR_AUTH_TOKEN", "AGENT_CLI_CREDENTIAL_STORE"},
		"muse-cli":    {"META_API_KEY"},
		"agy-cli":     {"GEMINI_API_KEY", "AGY_ACP_FORCE_FILE_STORAGE", "SSH_CONNECTION"},
	}
	for _, key := range credentials[provider] {
		allowed[key] = true
	}
	result := []string{}
	for _, entry := range environment {
		key, _, ok := strings.Cut(entry, "=")
		if ok && allowed[key] {
			result = append(result, entry)
		}
	}
	// Non-interactive CLI probes must never inherit a color TERM/COLORTERM:
	// CLIs such as agy 1.5.22 hang probing terminal capabilities without a TTY.
	return append(result, "TERM=dumb")
}
