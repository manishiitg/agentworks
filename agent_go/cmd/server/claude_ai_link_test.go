package server

import (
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

	// One rule with the chip and account views (claudeAILinkEligibility), then the chat's opt-in and state folder.
	cases := []struct {
		name       string
		flagOn     bool
		localHost  bool
		account    *storedProviderConnection
		optedIn    bool
		stateDir   bool
		wantOK     bool
		wantReason string
	}{
		{"off by default even on own Mac login", true, true, ownAcct, false, true, false, "default_off"},
		{"opted-in chat links on own Mac login", true, true, ownAcct, true, true, true, "opt_in"},
		{"proxy account never links even when opted in", true, true, proxyAcct, true, true, false, "proxy"},
		{"api key account never links even when opted in", true, true, apiKeyAcct, true, true, false, "api_key"},
		{"someone else's account never links even when opted in", true, true, otherAcct, true, true, false, "not_owner"},
		{"server host never links", true, false, ownAcct, true, true, false, "server_host"},
		{"flag off never links", false, true, ownAcct, true, true, false, "flag_off"},
		{"no folder for link state", true, true, ownAcct, true, false, false, "no_state_dir"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotOK, gotReason := claudeAILinkDecision(tc.flagOn, claudeAILinkAccountView("alice", tc.account, nil), claudeAILinkHost{localHost: tc.localHost}, tc.optedIn, tc.stateDir)
			if gotOK != tc.wantOK || gotReason != tc.wantReason {
				t.Fatalf("claudeAILinkDecision() = (%t, %q), want (%t, %q)", gotOK, gotReason, tc.wantOK, tc.wantReason)
			}
		})
	}

	// Verify per-chat opt-in persistence and claude.ai/code URL formatting.
	prefPath := filepath.Join(t.TempDir(), "claude-ai-link-prefs.json")
	if claudeAILinkOptedInAt(prefPath, "chat-1") {
		t.Fatal("expected chat-1 to default to opted out")
	}
	if err := setClaudeAILinkOptInAt(prefPath, "chat-1", "bob", true); err != nil {
		t.Fatalf("set opt-in true: %v", err)
	}
	if !claudeAILinkOptedInAt(prefPath, "chat-1") {
		t.Fatal("expected chat-1 to be opted in after save")
	}
	// On a server several people use, a message typed on claude.ai acts as the person who linked the chat.
	if got := claudeAILinkOwnerAt(prefPath, "chat-1"); got != "bob" {
		t.Fatalf("claudeAILinkOwnerAt = %q, want the person who turned it on", got)
	}
	if err := setClaudeAILinkOptInAt(prefPath, "chat-1", "bob", false); err != nil {
		t.Fatalf("set opt-in false: %v", err)
	}
	if claudeAILinkOptedInAt(prefPath, "chat-1") {
		t.Fatal("expected chat-1 to be opted out after toggle off")
	}
	if got := claudeCodeWebURL("cse_01ABC"); got != "https://claude.ai/code/session_01ABC" {
		t.Fatalf("claudeCodeWebURL = %q, want session_ URL", got)
	}
}
