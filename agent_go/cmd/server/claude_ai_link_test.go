package server

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestClaudeAILinkDecisionScope(t *testing.T) {
	ownAcct := &storedProviderConnection{
		ProviderConnection: ProviderConnection{
			ID:          "acct-1",
			Provider:    "claude-code",
			Scope:       "user",
			OwnerUserID: "alice",
			AuthMethod:  "cli_login",
		},
	}
	otherAcct := &storedProviderConnection{
		ProviderConnection: ProviderConnection{
			ID:          "acct-2",
			Provider:    "claude-code",
			Scope:       "user",
			OwnerUserID: "bob",
			AuthMethod:  "cli_login",
		},
	}
	apiKeyAcct := &storedProviderConnection{
		ProviderConnection: ProviderConnection{
			ID:          "acct-key",
			Provider:    "claude-code",
			Scope:       "user",
			OwnerUserID: "alice",
			AuthMethod:  "api_key",
		},
	}
	proxyAcct := &storedProviderConnection{
		ProviderConnection: ProviderConnection{
			ID:            "acct-proxy",
			Provider:      "claude-code",
			Scope:         "user",
			OwnerUserID:   "alice",
			AuthMethod:    "cli_login",
			ViaConnection: "conn-proxy",
		},
	}

	cases := []struct {
		name          string
		flagOn        bool
		personalMac   bool
		personUser    string
		account       *storedProviderConnection
		personStarted bool
		chatOpened    bool
		wasUnattended bool
		stateExists   bool
		wantOK        bool
		wantReason    string
	}{
		{
			name:          "person-started chat links on own Mac login",
			flagOn:        true,
			personalMac:   true,
			personUser:    "alice",
			account:       ownAcct,
			personStarted: true,
			chatOpened:    true,
			wantOK:        true,
			wantReason:    "own_account",
		},
		{
			name:          "scheduled or automated start stays off until opened",
			flagOn:        true,
			personalMac:   true,
			personUser:    "alice",
			account:       ownAcct,
			personStarted: false,
			chatOpened:    false,
			wantOK:        false,
			wantReason:    "unattended",
		},
		{
			name:          "previously unattended chat links with reason=opened once opened",
			flagOn:        true,
			personalMac:   true,
			personUser:    "alice",
			account:       ownAcct,
			personStarted: false,
			chatOpened:    true,
			wasUnattended: true,
			wantOK:        true,
			wantReason:    "opened",
		},
		{
			name:          "scheduled chat opened before first turn links with reason=opened",
			flagOn:        true,
			personalMac:   true,
			personUser:    "alice",
			account:       ownAcct,
			personStarted: false,
			chatOpened:    true,
			wasUnattended: false,
			wantOK:        true,
			wantReason:    "opened",
		},
		{
			name:          "previously linked chat stays linked after restart",
			flagOn:        true,
			personalMac:   true,
			personUser:    "alice",
			account:       ownAcct,
			personStarted: false,
			chatOpened:    false,
			stateExists:   true,
			wantOK:        true,
			wantReason:    "own_account",
		},
		{
			name:          "proxy account never links",
			flagOn:        true,
			personalMac:   true,
			personUser:    "alice",
			account:       proxyAcct,
			personStarted: true,
			chatOpened:    true,
			wantOK:        false,
			wantReason:    "proxy",
		},
		{
			name:          "api key account never links",
			flagOn:        true,
			personalMac:   true,
			personUser:    "alice",
			account:       apiKeyAcct,
			personStarted: true,
			chatOpened:    true,
			wantOK:        false,
			wantReason:    "api_key",
		},
		{
			name:          "someone else's account never links",
			flagOn:        true,
			personalMac:   true,
			personUser:    "alice",
			account:       otherAcct,
			personStarted: true,
			chatOpened:    true,
			wantOK:        false,
			wantReason:    "shared_org",
		},
		{
			name:          "server host never links",
			flagOn:        true,
			personalMac:   false,
			personUser:    "alice",
			account:       ownAcct,
			personStarted: true,
			chatOpened:    true,
			wantOK:        false,
			wantReason:    "not_mac",
		},
		{
			name:          "flag off never links",
			flagOn:        false,
			personalMac:   true,
			personUser:    "alice",
			account:       ownAcct,
			personStarted: true,
			chatOpened:    true,
			wantOK:        false,
			wantReason:    "flag_off",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotOK, gotReason := claudeAILinkDecision(
				tc.flagOn,
				tc.personalMac,
				tc.personUser,
				tc.account,
				tc.personStarted,
				tc.chatOpened,
				tc.wasUnattended,
				tc.stateExists,
			)
			if gotOK != tc.wantOK || gotReason != tc.wantReason {
				t.Fatalf("claudeAILinkDecision() = (%t, %q), want (%t, %q)", gotOK, gotReason, tc.wantOK, tc.wantReason)
			}
		})
	}
}

func TestClaudeAITerminalOfferInspectAndAnswer(t *testing.T) {
	dir := t.TempDir()
	settingsPath := filepath.Join(dir, ".claude", "settings.json")
	statePath := filepath.Join(dir, "config", "claude-ai-link-terminal-offer.json")

	// Missing settings file counts as unset.
	if state, detail := inspectClaudeTerminalRemoteControlSetting(settingsPath); state != "unset" || detail != "" {
		t.Fatalf("missing settings = (%q, %q), want (unset, \"\")", state, detail)
	}

	// Preserve existing keys when accepting "Turn on".
	if err := os.MkdirAll(filepath.Dir(settingsPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settingsPath, []byte(`{"theme":"dark","effortLevel":"high"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	published := 0
	resp, err := answerClaudeAITerminalOfferWithPaths("alice", "Turn on", settingsPath, statePath, func() { published++ })
	if err != nil {
		t.Fatalf("Turn on failed: %v", err)
	}
	if resp.Answer != "Turn on" || !resp.Delivered || published != 1 {
		t.Fatalf("unexpected response %+v published=%d", resp, published)
	}

	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("written settings invalid JSON: %v", err)
	}
	if parsed["theme"] != "dark" || parsed["effortLevel"] != "high" || parsed[claudeAITerminalSettingKey] != true {
		t.Fatalf("settings not preserved/updated: %+v", parsed)
	}
	if state, detail := inspectClaudeTerminalRemoteControlSetting(settingsPath); state != "already_set" || detail != "true" {
		t.Fatalf("after Turn on inspect = (%q, %q), want (already_set, true)", state, detail)
	}

	// Answering a second time for the same person is refused.
	if _, err := answerClaudeAITerminalOfferWithPaths("alice", "Turn on", settingsPath, statePath, nil); err == nil {
		t.Fatal("expected second answer to be refused")
	} else {
		var refusal crewWorkRefusal
		if !errors.As(err, &refusal) || refusal.code != "not_waiting" {
			t.Fatalf("expected not_waiting refusal, got %v", err)
		}
	}

	// "Not now" records dismissal without touching settings.json.
	dismissSettings := filepath.Join(dir, "dismiss", ".claude", "settings.json")
	resp, err = answerClaudeAITerminalOfferWithPaths("bob", "Not now", dismissSettings, statePath, nil)
	if err != nil {
		t.Fatalf("Not now failed: %v", err)
	}
	if resp.Answer != "Not now" || !resp.Delivered {
		t.Fatalf("unexpected Not now response: %+v", resp)
	}
	if _, err := os.Stat(dismissSettings); !os.IsNotExist(err) {
		t.Fatalf("Not now must not create settings.json, stat err=%v", err)
	}
	store := readClaudeAITerminalOfferStore(statePath)
	if store.Users["bob"].Status != "dismissed" || store.Users["bob"].Reason != "not_now" {
		t.Fatalf("unexpected bob record: %+v", store.Users["bob"])
	}

	// Explicit false in settings.json counts as already_set.
	falseSettings := filepath.Join(dir, "false", "settings.json")
	if err := os.MkdirAll(filepath.Dir(falseSettings), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(falseSettings, []byte(`{"remoteControlAtStartup": false}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if state, detail := inspectClaudeTerminalRemoteControlSetting(falseSettings); state != "already_set" || detail != "false" {
		t.Fatalf("false setting inspect = (%q, %q), want (already_set, false)", state, detail)
	}

	// Invalid JSON is skipped and never overwritten.
	badSettings := filepath.Join(dir, "bad", "settings.json")
	if err := os.MkdirAll(filepath.Dir(badSettings), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(badSettings, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if state, detail := inspectClaudeTerminalRemoteControlSetting(badSettings); state != "skipped" || detail != "unparseable_settings" {
		t.Fatalf("bad JSON inspect = (%q, %q), want (skipped, unparseable_settings)", state, detail)
	}
	if err := writeClaudeTerminalRemoteControlSetting(badSettings); err == nil {
		t.Fatal("expected writeClaudeTerminalRemoteControlSetting to refuse corrupt JSON")
	}
	if got, _ := os.ReadFile(badSettings); string(got) != "{broken" {
		t.Fatalf("corrupt settings file was modified: %q", string(got))
	}
}
