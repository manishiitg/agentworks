package server

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/chathistory"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// #4859: one-click switch on limit hit must exclude exhausted, paused, and
// sign-in-needed accounts, rank same-provider ready accounts first, refuse
// non-owners and tool calls, and switch + cancel auto-resume + return the
// continuation starter message in one server call.
func TestUsageLimitFallbackFilteringAndSwitchAndContinue(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	journal, err := storeevents.OpenSQLiteEventJournal(filepath.Join(t.TempDir(), "events.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	f.api.eventStore = storeevents.NewEventStore(100)
	f.api.eventStore.SetDurableJournal(journal)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("AUTH_SECRET", "usage-limit-fallback-test-secret")
	t.Setenv("SUPPORTED_LLM_PROVIDERS", "claude-code,codex-cli")
	t.Setenv("ALLOW_PERSONAL_PROVIDER_CONNECTIONS", "")
	t.Setenv("LLM_CONFIG_LOCKED", "")
	t.Setenv("AGENTWORKS_PROVIDER_POLICY", "")
	f.api.chatStore, err = chathistory.NewFilesystemStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	env := &providerAccountsEnv{api: f.api}
	current := env.addAccount(t, "owner", map[string]any{
		"provider": "claude-code", "display_name": "Claude Work", "auth_method": "oauth_token", "credential": "tok-work", "accent_color": "#7c3aed",
	})
	readySame := env.addAccount(t, "owner", map[string]any{
		"provider": "claude-code", "display_name": "Claude Personal", "auth_method": "oauth_token", "credential": "tok-personal", "accent_color": "#059669",
	})
	pausedSame := env.addAccount(t, "owner", map[string]any{
		"provider": "claude-code", "display_name": "Claude Paused", "auth_method": "oauth_token", "credential": "tok-paused",
	})
	if w := env.do(t, f.api.handleProviderConnection, http.MethodPatch, "/api/provider-connections/"+pausedSame.ID, "owner", map[string]any{"paused": true}, map[string]string{"connectionID": pausedSame.ID}); w.Code != http.StatusNoContent && w.Code != http.StatusOK {
		t.Fatalf("pause account failed: status=%d body=%s", w.Code, w.Body.String())
	}
	signInSame := env.addAccount(t, "owner", map[string]any{
		"provider": "claude-code", "display_name": "Claude Expired", "auth_method": "oauth_token", "credential": "tok-expired",
	})
	exhaustedSame := env.addAccount(t, "owner", map[string]any{
		"provider": "claude-code", "display_name": "Claude Full", "auth_method": "oauth_token", "credential": "tok-full",
	})
	readyOther := env.addAccount(t, "owner", map[string]any{
		"provider": "codex-cli", "display_name": "Codex Backup", "credential": "tok-codex", "accent_color": "#2563eb",
	})

	subscriptionLimits.put("claude-code", readySame.ID, "probe", time.Now(), []llmtypes.AccountUsageWindow{{Label: "5h", UsedPercent: 18}})
	subscriptionLimits.put("claude-code", exhaustedSame.ID, "probe", time.Now(), []llmtypes.AccountUsageWindow{{Label: "5h", UsedPercent: 100}})
	subscriptionLimits.put("codex-cli", readyOther.ID, "probe", time.Now(), []llmtypes.AccountUsageWindow{{Label: "5h", UsedPercent: 12}})
	failedAt := time.Now()
	accountSignIns.record("claude-code", signInSame.ID, true, "login expired", failedAt)
	t.Cleanup(func() {
		subscriptionLimits.Lock()
		delete(subscriptionLimits.snapshots, accountLimitKey("claude-code", readySame.ID))
		delete(subscriptionLimits.snapshots, accountLimitKey("claude-code", exhaustedSame.ID))
		delete(subscriptionLimits.snapshots, accountLimitKey("codex-cli", readyOther.ID))
		subscriptionLimits.Unlock()
		accountSignIns.record("claude-code", signInSame.ID, false, "", failedAt.Add(time.Second))
	})

	// Pre-populate probe cache so handleAccountLimits tests authorization/projection without spawning real CLIs.
	probeKeys := []string{
		"claude-code|" + current.ID,
		"claude-code|" + readySame.ID,
		"claude-code|" + pausedSame.ID,
		"claude-code|" + signInSame.ID,
		"claude-code|" + exhaustedSame.ID,
		"codex-cli|" + readyOther.ID,
	}
	for _, p := range serverAccountProviders() {
		probeKeys = append(probeKeys, p+"|global:"+p)
	}
	chatUsageProbes.mu.Lock()
	prevProbes := map[string]chatUsageProbeResult{}
	for _, k := range probeKeys {
		prevProbes[k] = chatUsageProbes.results[k]
		chatUsageProbes.results[k] = chatUsageProbeResult{expires: time.Now().Add(time.Hour)}
	}
	chatUsageProbes.mu.Unlock()
	t.Cleanup(func() {
		chatUsageProbes.mu.Lock()
		defer chatUsageProbes.mu.Unlock()
		for _, k := range probeKeys {
			if old := prevProbes[k]; old.expires.IsZero() {
				delete(chatUsageProbes.results, k)
			} else {
				chatUsageProbes.results[k] = old
			}
		}
	})

	ctx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "owner"})
	profile, err := f.api.agentProfiles.Resolve(crewProfileID, 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	binding, canBuild, err := resolveConversationBindingForUser(ctx, "owner", profile, "team:chat:fallback-test")
	if err != nil || !canBuild {
		t.Fatalf("binding: %t %v", canBuild, err)
	}
	store := defaultProductConversationRegistryStore()
	chat, err := store.resolveOrCreate(ctx, "owner", profile, binding, "")
	if err != nil {
		t.Fatal(err)
	}
	claudeOpt, ok := findProviderOptionByID(profile.Runtime.ProviderOptions, "claude-code")
	if !ok {
		t.Fatal("claude-code option missing from work profile")
	}
	f.api.eventStore.SetSessionOwner(chat.SessionID, "owner")
	if _, err := store.setAgentModel(ctx, "owner", profile.ID, chat.ConversationKey, claudeOpt.ID, claudeOpt.ModelID, "", current.ID, "owner"); err != nil {
		t.Fatal(err)
	}

	// Non-owner cannot switch.
	otherCtx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "other"})
	if canSwitch, fallbacks := f.api.usageLimitFallbackAccounts(otherCtx, "other", chat.SessionID); canSwitch || len(fallbacks) != 0 {
		t.Fatalf("non-owner got canSwitch=%t fallbacks=%+v", canSwitch, fallbacks)
	}

	// Owner sees ready same-provider first, then ready other-provider; paused/exhausted/sign-in-needed/current are excluded.
	canSwitch, fallbacks := f.api.usageLimitFallbackAccounts(ctx, "owner", chat.SessionID)
	if !canSwitch {
		t.Fatal("expected owner to be able to switch")
	}
	var ids []string
	for _, fb := range fallbacks {
		ids = append(ids, fb.ConnectionID)
		if fb.ConnectionID == current.ID || fb.ConnectionID == pausedSame.ID || fb.ConnectionID == signInSame.ID || fb.ConnectionID == exhaustedSame.ID {
			t.Fatalf("ineligible account leaked into fallbacks: %+v", fb)
		}
	}
	if len(fallbacks) < 2 || fallbacks[0].ConnectionID != readySame.ID || !fallbacks[0].SameProvider {
		t.Fatalf("expected same-provider ready account first, got %+v (ids=%v)", fallbacks, ids)
	}
	if fallbacks[0].AccentColor != "#059669" || fallbacks[0].QuotaSummary != "5h 18%" {
		t.Fatalf("expected accent color and quota summary on fallback, got %+v", fallbacks[0])
	}
	foundOther := false
	for _, fb := range fallbacks[1:] {
		if fb.ConnectionID == readyOther.ID && !fb.SameProvider {
			foundOther = true
		}
	}
	if !foundOther {
		t.Fatalf("expected ready other-provider account in fallbacks, got %+v", fallbacks)
	}

	// #6125: a model-at-capacity card offers another model on the SAME account
	// first (when the app has one), then same-app accounts, then another app;
	// at most three, and never the model that is at capacity.
	canSwitch, capacity := f.api.chatFallbackAccounts(ctx, "owner", chat.SessionID, capacityFallbackReason)
	if !canSwitch || len(capacity) == 0 || len(capacity) > capacityFallbackMax {
		t.Fatalf("capacity choices: canSwitch=%t %+v", canSwitch, capacity)
	}
	rest := capacity
	if other := pickOtherModelID(claudeOpt, nil, claudeOpt.ModelID); other != "" {
		first := capacity[0]
		if first.ConnectionID != current.ID || first.ModelID != other || first.ModelID == claudeOpt.ModelID || !first.SameProvider {
			t.Fatalf("expected another model on the same account first, got %+v", capacity)
		}
		rest = capacity[1:]
	}
	if len(rest) == 0 || rest[0].ConnectionID != readySame.ID {
		t.Fatalf("expected same-app account after the same-account model, got %+v", capacity)
	}
	for i, fb := range rest {
		if !fb.SameProvider && i+1 < len(rest) && rest[i+1].SameProvider {
			t.Fatalf("another app listed before a same-app choice: %+v", capacity)
		}
	}
	if _, plain := f.api.chatFallbackAccounts(ctx, "owner", chat.SessionID, ""); len(plain) != len(fallbacks) || plain[0].ConnectionID != readySame.ID {
		t.Fatalf("usage-limit choices changed without a capacity reason: %+v", plain)
	}

	// Tool calls cannot trigger switch_and_continue.
	if status, _ := f.api.applyChatContext(ctx, "owner", chatContextRequest{
		SessionID: chat.SessionID,
		Action:    "switch_and_continue",
		Switch:    &chatModelSwitchRequest{Engine: "claude-code", ConnectionID: readySame.ID},
		fromTool:  true,
	}, false); status != http.StatusBadRequest {
		t.Fatalf("tool call must be refused with 400, got %d", status)
	}

	// Arm a scheduled usage-limit recovery, then run switch_and_continue.
	resetAt := time.Now().Add(30 * time.Minute).UTC()
	rec := restartContinueRecord{
		SessionID: chat.SessionID,
		QueryID:   "q-1",
		SavedAt:   time.Now().Add(-time.Minute),
		UsageLimit: &usageLimitRecoveryRecord{
			EventID:  "ev-quota",
			FailedAt: time.Now().Add(-10 * time.Second),
			ResetAt:  resetAt,
		},
	}
	if err := f.api.writeRestartContinueRecords(ctx, "owner", restartContinueDocument{Chats: map[string]restartContinueRecord{chat.SessionID: rec}}); err != nil {
		t.Fatal(err)
	}
	if err := f.api.writeConversationTurnQueue(ctx, "owner", []queuedConversationTurn{usageLimitQueuedTurn("owner", rec)}); err != nil {
		t.Fatal(err)
	}

	status, out := f.api.applyChatContext(ctx, "owner", chatContextRequest{
		SessionID: chat.SessionID,
		Action:    "switch_and_continue",
		Switch: &chatModelSwitchRequest{
			Engine:       fallbacks[0].Engine,
			ModelID:      fallbacks[0].ModelID,
			ConnectionID: fallbacks[0].ConnectionID,
			Label:        fallbacks[0].DisplayName,
		},
	}, false)
	if status != http.StatusOK {
		t.Fatalf("switch_and_continue failed: status=%d out=%+v", status, out)
	}
	if out["starter_message"] != usageLimitContinueMessage {
		t.Fatalf("expected starter_message %q, got %+v", usageLimitContinueMessage, out["starter_message"])
	}
	updated, err := store.agentIdentity(ctx, "owner", profile.ID, chat.ConversationKey)
	if err != nil || updated.ConnectionID != readySame.ID {
		t.Fatalf("expected chat account updated to %s, got %+v err=%v", readySame.ID, updated, err)
	}
	gotEvents := f.api.eventStore.GetEvents(chat.SessionID, storeevents.GetEventsOptions{})
	sawModelChanged := false
	for _, ev := range gotEvents.Events {
		if ev.Type == "chat_model_changed" {
			sawModelChanged = true
			break
		}
	}
	if !sawModelChanged {
		t.Fatalf("expected chat_model_changed event emitted on switch_and_continue, got %+v", gotEvents.Events)
	}
	turns, err := f.api.readConversationTurnQueue(ctx, "owner")
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 0 {
		t.Fatalf("expected scheduled usage-limit recovery turn pruned, got %+v", turns)
	}

	// /api/provider-accounts/limits reports Paused status and accent_color for /limits.
	if got := accountStatus(accountLimitsView{Paused: true, SignIn: &accountSignIn{Needed: true}}); got != "Paused" {
		t.Fatalf("paused account status = %q, want Paused", got)
	}
	w := env.do(t, f.api.handleAccountLimits, http.MethodGet, "/api/provider-accounts/limits", "owner", nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("limits status = %d", w.Code)
	}
	var limitsResp struct {
		Accounts []accountLimitsView `json:"accounts"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &limitsResp); err != nil {
		t.Fatal(err)
	}
	seenPaused, seenColor := false, false
	for _, a := range limitsResp.Accounts {
		if a.AccountID == pausedSame.ID && a.Paused && a.Status == "Paused" {
			seenPaused = true
		}
		if a.AccountID == readySame.ID && a.AccentColor == "#059669" {
			seenColor = true
		}
	}
	if !seenPaused || !seenColor {
		t.Fatalf("expected paused=%t and accent_color=%t in /limits payload: %+v", seenPaused, seenColor, limitsResp.Accounts)
	}
}

// #6125: the other model on a capacity card is never the one at capacity, "auto",
// or a model the account is not allowed to use.
func TestPickOtherModelIDSkipsModelAtCapacity(t *testing.T) {
	opt := agentprofiles.ProviderOption{ID: "codex", Provider: "codex-cli", ModelID: "gpt-5.5", Models: []string{"gpt-5.5", "auto", "gpt-5.4", "gpt-5.3"}}
	if got := pickOtherModelID(opt, nil, "gpt-5.5"); got != "gpt-5.4" {
		t.Fatalf("got %q, want gpt-5.4", got)
	}
	if got := pickOtherModelID(opt, []string{"gpt-5.5", "gpt-5.3"}, "gpt-5.5"); got != "gpt-5.3" {
		t.Fatalf("allowed list: got %q, want gpt-5.3", got)
	}
	if got := pickOtherModelID(agentprofiles.ProviderOption{ID: "codex", Provider: "codex-cli", ModelID: "gpt-5.5"}, nil, "gpt-5.5"); got != "" {
		t.Fatalf("single-model app offered %q", got)
	}
}

func TestFallbackAccountDisplayNameIncludesCLIWhenNameOmitsIt(t *testing.T) {
	agyOpt := agentprofiles.ProviderOption{ID: "agy-cli", Provider: "agy-cli", Label: "Antigravity CLI"}
	claudeOpt := agentprofiles.ProviderOption{ID: "claude-code", Provider: "claude-code", Label: "Claude Code"}
	museOpt := agentprofiles.ProviderOption{ID: "muse-cli", Provider: "muse-cli", Label: "Muse"}
	piOpt := agentprofiles.ProviderOption{ID: "pi-cli", Provider: "pi-cli", Label: "Pi CLI"}

	cases := []struct {
		name string
		opt  agentprofiles.ProviderOption
		view providerAccountView
		want string
	}{
		{"personal agy", agyOpt, providerAccountView{ProviderConnection: ProviderConnection{Provider: "agy-cli", DisplayName: "personal"}, Relation: "own"}, "Antigravity CLI · personal"},
		{"personal pi", piOpt, providerAccountView{ProviderConnection: ProviderConnection{Provider: "pi-cli", DisplayName: "personal"}, Relation: "own"}, "Pi CLI · personal"},
		{"already names claude", claudeOpt, providerAccountView{ProviderConnection: ProviderConnection{Provider: "claude-code", DisplayName: "Claude Personal"}, Relation: "own"}, "Claude Personal"},
		{"already names muse", museOpt, providerAccountView{ProviderConnection: ProviderConnection{Provider: "muse-cli", DisplayName: "Excellencetechnologies · Muse (company)"}, Relation: "own"}, "Excellencetechnologies · Muse (company)"},
		{"already names agy token", agyOpt, providerAccountView{ProviderConnection: ProviderConnection{Provider: "agy-cli", DisplayName: "agy-work"}, Relation: "own"}, "agy-work"},
		{"server default", agyOpt, providerAccountView{ProviderConnection: ProviderConnection{Provider: "agy-cli", DisplayName: adminManagedProviderAccountName}, Relation: "server"}, "Antigravity CLI · This Mac"},
	}
	for _, tc := range cases {
		if got := fallbackAccountDisplayName(tc.opt, tc.view); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
