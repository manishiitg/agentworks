package server

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	agentevents "github.com/manishiitg/mcpagent/events"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// PLAT-746-990: quotas must follow the generating account, not the next model
// selection; unbound/revoked or another user's account may never update it.
func TestAccountLimitEventsRequireBoundAdmittedAccount(t *testing.T) {
	env := newProviderAccountsEnv(t, "")
	own := env.addAccount(t, "alice", map[string]interface{}{"provider": "codex-cli", "credential": "test-account-key", "display_name": "Own"})
	other := env.addAccount(t, "bob", map[string]interface{}{"provider": "codex-cli", "credential": "test-other-key", "display_name": "Other"})
	env.api.eventStore = storeevents.NewEventStore(20)
	env.api.eventStore.SetSessionOwner("chat", "alice")
	t.Cleanup(env.api.eventStore.Stop)
	t.Cleanup(func() {
		subscriptionLimits.Lock()
		defer subscriptionLimits.Unlock()
		for _, id := range []string{own.ID, other.ID} {
			delete(subscriptionLimits.snapshots, accountLimitKey("codex-cli", id))
		}
	})
	for _, id := range []string{"", other.ID, own.ID} {
		status := &agentevents.StreamingStatusLineEvent{Provider: "codex-cli", ConnectionID: id, Metadata: map[string]interface{}{llmtypes.RateLimitWindowsMetaKey: []llmtypes.RateLimitWindow{{Name: "primary", UsedPercent: 37}}}}
		event := storeevents.Event{Type: "status_line", Timestamp: time.Now(), Data: &agentevents.AgentEvent{Data: status}}
		env.api.observeAccountLimits("chat", event)
	}
	got, found := subscriptionLimits.get("codex-cli", own.ID)
	if !found || got.Source != "event" || len(got.Windows) != 1 || got.Windows[0].UsedPercent != 37 {
		t.Fatalf("bound account update missing: %+v", got)
	}
	if _, found := subscriptionLimits.get("codex-cli", other.ID); found {
		t.Fatal("private account event admitted for wrong owner")
	}
	if _, found := subscriptionLimits.get("codex-cli", ""); found {
		t.Fatal("unbound event guessed an account")
	}
}

// Live Claude Code status_line events emit provider="claudecode" (without hyphen) and raw window names
// ("five_hour", "seven_day"). They must normalize to "claude-code", update headline windows in the shared
// subscriptionLimits cache, and preserve probe-supplied model-scoped windows such as "Weekly · Opus".
func TestAccountLimitEventsNormalizeClaudeProviderAndPreserveProbeExtras(t *testing.T) {
	env := newProviderAccountsEnv(t, "")
	own := env.addAccount(t, "alice", map[string]interface{}{"provider": "claude-code", "credential": "test-account-key", "display_name": "Own Claude"})
	env.api.eventStore = storeevents.NewEventStore(20)
	env.api.eventStore.SetSessionOwner("chat", "alice")
	t.Cleanup(env.api.eventStore.Stop)
	t.Cleanup(func() {
		subscriptionLimits.Lock()
		defer subscriptionLimits.Unlock()
		delete(subscriptionLimits.snapshots, accountLimitKey("claude-code", own.ID))
	})

	t0 := time.Now().Add(-time.Minute)
	subscriptionLimits.put("claude-code", own.ID, "probe", t0, []llmtypes.AccountUsageWindow{
		{Label: "5-hour limit", UsedPercent: 18},
		{Label: "Weekly limit", UsedPercent: 40},
		{Label: "Weekly · Opus", UsedPercent: 77},
	})

	status := &agentevents.StreamingStatusLineEvent{
		Provider:     "claudecode",
		ConnectionID: own.ID,
		Metadata: map[string]interface{}{
			llmtypes.RateLimitWindowsMetaKey: []llmtypes.RateLimitWindow{
				{Name: "five_hour", UsedPercent: 31},
				{Name: "seven_day", UsedPercent: 44},
			},
		},
	}
	env.api.observeAccountLimits("chat", storeevents.Event{
		Type:      "status_line",
		Timestamp: time.Now(),
		Data:      &agentevents.AgentEvent{Data: status},
	})

	got, found := subscriptionLimits.get("claude-code", own.ID)
	if !found || got.Source != "event" {
		t.Fatalf("expected claudecode status_line to update shared claude-code snapshot, got found=%t snap=%+v", found, got)
	}
	limits := selectChatUsageLimits("claude-code", "claude-opus-4-6", got.Windows)
	if len(limits) != 3 ||
		limits[0].Label != "5h" || limits[0].UsedPercent != 31 ||
		limits[1].Label != "7d" || limits[1].UsedPercent != 44 ||
		limits[2].Label != "7d · Opus" || limits[2].UsedPercent != 77 {
		t.Fatalf("projected limits after live event = %+v, want 5h=31 7d=44 7d·Opus=77", limits)
	}
}

// #3038: a Codex login whose refresh token was reused failed every turn while
// the account and its agent still looked fine. The rejected turn must mark the
// account it ran on, and a later completed turn on it clears the mark.
func TestAccountSignInFollowsRejectedTurns(t *testing.T) {
	env := newProviderAccountsEnv(t, "")
	own := env.addAccount(t, "alice", map[string]interface{}{"provider": "codex-cli", "credential": "test-account-key", "display_name": "Own"})
	env.api.eventStore = storeevents.NewEventStore(20)
	env.api.eventStore.SetSessionOwner("chat", "alice")
	t.Cleanup(env.api.eventStore.Stop)
	t.Cleanup(func() {
		accountSignIns.Lock()
		defer accountSignIns.Unlock()
		delete(accountSignIns.accounts, accountLimitKey("codex-cli", own.ID))
		delete(accountSignIns.lastByOwner, "alice")
	})
	env.api.lastQueryMu.Lock()
	if env.api.lastQueryRequests == nil {
		env.api.lastQueryRequests = map[string]QueryRequest{}
	}
	env.api.lastQueryRequests["chat"] = QueryRequest{Provider: "codex-cli", ConnectionID: own.ID}
	env.api.lastQueryMu.Unlock()
	completion := func(data *agentevents.UnifiedCompletionEvent, at time.Time) storeevents.Event {
		// Stored as a native chat turn's events are (#3038: these were dropped as child runs).
		return storeevents.Event{ID: at.String(), Type: "unified_completion", Timestamp: at, ParentExecutionID: "session:chat", ExecutionKind: "main_agent", Data: &agentevents.AgentEvent{Data: data}}
	}
	failedAt := time.Now()
	failed := agentevents.NewUnifiedCompletionEventWithError("coding_agent", "retained", "", "codex-cli turn failed: Your access token could not be refreshed because your refresh token was already used. Please log out and sign in again.", time.Second, 1)
	env.api.observeAccountHealth("chat", completion(failed, failedAt))
	if _, needed := accountSignIns.get("codex-cli", own.ID); !needed || !accountSignIns.ownerNeedsSignIn("alice") {
		t.Fatal("rejected login did not mark the account the turn ran on")
	}
	// #3126: a restart keeps the mark (read back from the saved file).
	accountSignIns.Lock()
	accountSignIns.accounts, accountSignIns.lastByOwner, accountSignIns.loadedFrom = map[string]accountSignIn{}, map[string]string{}, ""
	accountSignIns.Unlock()
	if _, needed := accountSignIns.get("codex-cli", own.ID); !needed || !accountSignIns.ownerNeedsSignIn("alice") {
		t.Fatal("the sign-in mark was lost on restart")
	}
	ok := agentevents.NewUnifiedCompletionEvent("coding_agent", "retained", "", "done", "completed", time.Second, 1)
	env.api.observeAccountHealth("chat", completion(ok, failedAt.Add(-time.Minute)))
	if _, needed := accountSignIns.get("codex-cli", own.ID); !needed {
		t.Fatal("an older success cleared a newer sign-in failure")
	}
	env.api.observeAccountHealth("chat", completion(ok, failedAt.Add(time.Minute)))
	if _, needed := accountSignIns.get("codex-cli", own.ID); needed || accountSignIns.ownerNeedsSignIn("alice") {
		t.Fatal("a completed turn did not clear the sign-in mark")
	}
}

// #7930: completing guided re-authentication (exit_code=0), updating a server/personal
// API key, or deleting an account must clear a stuck Sign-in needed mark in
// account-sign-in.json without fabricating a last_worked_at timestamp, while a
// failed authenticate preserves the mark.
func TestAccountSignInClearedOnAuthenticateAndCredentialChanges(t *testing.T) {
	env := newProviderAccountsEnv(t, "")
	resetCache := func() {
		accountSignIns.Lock()
		accountSignIns.accounts = map[string]accountSignIn{}
		accountSignIns.lastByOwner = map[string]string{}
		accountSignIns.lastWorked = map[string]time.Time{}
		accountSignIns.lastWorkedSaved = map[string]time.Time{}
		accountSignIns.loadedFrom = ""
		accountSignIns.Unlock()
	}
	resetCache()
	t.Cleanup(resetCache)

	workedAt := time.Date(2026, 12, 11, 5, 43, 44, 0, time.UTC)
	failedAt := time.Date(2026, 12, 14, 5, 29, 23, 0, time.UTC)
	accountSignIns.record("cursor-cli", "global:cursor-cli", false, "", workedAt)
	accountSignIns.record("cursor-cli", "global:cursor-cli", true, "This account's API key was rejected.", failedAt)

	// Failed authenticate keeps the mark.
	failedSession := &providerSetupSession{
		id:          "provider-setup-fail",
		provider:    "cursor-cli",
		action:      "authenticate",
		bindingID:   "cursor-cli",
		status:      "running",
		subscribers: map[chan []byte]struct{}{},
	}
	failedSession.finish(errors.New("auth failed"))
	if _, needed := accountSignIns.get("cursor-cli", "global:cursor-cli"); !needed {
		t.Fatal("failed authenticate cleared sign-in needed")
	}

	// Completed authenticate (exit_code=0) clears the mark and persists across reload without advancing lastWorked.
	okSession := &providerSetupSession{
		id:          "provider-setup-ok",
		provider:    "cursor-cli",
		action:      "authenticate",
		bindingID:   "cursor-cli",
		status:      "running",
		subscribers: map[chan []byte]struct{}{},
	}
	okSession.finish(nil)
	accountSignIns.Lock()
	accountSignIns.loadedFrom = ""
	accountSignIns.Unlock()
	if _, needed := accountSignIns.get("cursor-cli", "global:cursor-cli"); needed {
		t.Fatal("completed authenticate did not clear sign-in needed")
	}
	if got := accountSignIns.lastWorkedAt("cursor-cli", "global:cursor-cli"); !got.Equal(workedAt) {
		t.Fatalf("authenticate altered lastWorked: got %v, want %v", got, workedAt)
	}

	// PUT /api/provider-keys clears sign-in needed for touched server provider without advancing lastWorked.
	accountSignIns.record("cursor-cli", "global:cursor-cli", true, "This account's API key was rejected.", failedAt)
	w := env.do(t, env.api.handleSaveProviderKeys, http.MethodPut, "/api/provider-keys", "admin", map[string]any{"cursor_cli": "fresh-test-key"}, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("save provider keys: %d %s", w.Code, w.Body.String())
	}
	if _, needed := accountSignIns.get("cursor-cli", "global:cursor-cli"); needed {
		t.Fatal("PUT /api/provider-keys did not clear sign-in needed")
	}
	if got := accountSignIns.lastWorkedAt("cursor-cli", "global:cursor-cli"); !got.Equal(workedAt) {
		t.Fatalf("PUT /api/provider-keys altered lastWorked: got %v, want %v", got, workedAt)
	}

	// PATCH credential and DELETE on a personal account clear sign-in needed without advancing lastWorked.
	own := env.addAccount(t, "alice", map[string]interface{}{"provider": "codex-cli", "credential": "test-account-key", "display_name": "Own"})
	accountSignIns.record("codex-cli", own.ID, true, "This account's API key was rejected.", failedAt)
	w = env.do(t, env.api.handleProviderConnection, http.MethodPatch, "/api/provider-connections/"+own.ID, "alice", map[string]any{"credential": "rotated-test-key"}, map[string]string{"connectionID": own.ID})
	if w.Code != http.StatusNoContent {
		t.Fatalf("patch credential: %d %s", w.Code, w.Body.String())
	}
	if _, needed := accountSignIns.get("codex-cli", own.ID); needed {
		t.Fatal("PATCH credential did not clear sign-in needed")
	}
	if got := accountSignIns.lastWorkedAt("codex-cli", own.ID); !got.IsZero() {
		t.Fatalf("PATCH credential fabricated lastWorked: %v", got)
	}

	accountSignIns.record("codex-cli", own.ID, true, "This account's API key was rejected.", failedAt)
	w = env.do(t, env.api.handleProviderConnection, http.MethodDelete, "/api/provider-connections/"+own.ID, "alice", nil, map[string]string{"connectionID": own.ID})
	if w.Code != http.StatusNoContent {
		t.Fatalf("delete account: %d %s", w.Code, w.Body.String())
	}
	if _, needed := accountSignIns.get("codex-cli", own.ID); needed {
		t.Fatal("DELETE account did not clear sign-in needed")
	}

	// Pi interactive TUI close (stop/cancel) clears Sign-in needed ONLY when auth.json was updated during the session.
	piAgentDir := filepath.Join(t.TempDir(), ".pi", "agent")
	if err := os.MkdirAll(piAgentDir, 0o700); err != nil {
		t.Fatal(err)
	}
	piAuthFile := filepath.Join(piAgentDir, "auth.json")
	if err := os.WriteFile(piAuthFile, []byte(`{"anthropic":{"type":"oauth"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	beforeStamp := readProviderSetupFileStamp(piAuthFile)

	accountSignIns.record("pi-cli", "global:pi-cli", false, "", workedAt)
	accountSignIns.record("pi-cli", "global:pi-cli", true, "This account's sign-in was rejected.", failedAt)

	// Closing Pi without updating auth.json keeps Sign-in needed.
	piCancelNoChange := &providerSetupSession{
		id:             "provider-setup-pi-cancel",
		provider:       "pi-cli",
		action:         "authenticate",
		bindingID:      "pi-cli",
		authFilePath:   piAuthFile,
		authFileBefore: beforeStamp,
		status:         "running",
		subscribers:    map[chan []byte]struct{}{},
	}
	piCancelNoChange.stop()
	if _, needed := accountSignIns.get("pi-cli", "global:pi-cli"); !needed {
		t.Fatal("closing Pi TUI without auth.json change should keep sign-in needed")
	}

	// Updating auth.json via /login inside Pi then closing the TUI clears Sign-in needed without altering lastWorked.
	if err := os.WriteFile(piAuthFile, []byte(`{"anthropic":{"type":"oauth","refresh":"updated"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	piCancelAfterLogin := &providerSetupSession{
		id:             "provider-setup-pi-updated",
		provider:       "pi-cli",
		action:         "authenticate",
		bindingID:      "pi-cli",
		authFilePath:   piAuthFile,
		authFileBefore: beforeStamp,
		status:         "running",
		subscribers:    map[chan []byte]struct{}{},
	}
	piCancelAfterLogin.stop()
	if _, needed := accountSignIns.get("pi-cli", "global:pi-cli"); needed {
		t.Fatal("closing Pi TUI after auth.json update did not clear sign-in needed")
	}
	if got := accountSignIns.lastWorkedAt("pi-cli", "global:pi-cli"); !got.Equal(workedAt) {
		t.Fatalf("Pi TUI close altered lastWorked: got %v, want %v", got, workedAt)
	}
}
