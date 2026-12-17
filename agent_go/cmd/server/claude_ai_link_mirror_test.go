package server

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestClaudeMirrorAccessFromPairReason(t *testing.T) {
	cases := []struct {
		name       string
		canType    bool
		reason     string
		wantPaired bool
		wantAccess string
	}{
		{"can_type grants write", true, "can_type", true, "write"},
		{"view_only grants read", false, "view_only", true, "read"},
		{"not_shared denies mirror", false, "not_shared", false, ""},
		{"not_registered denies mirror", false, "not_registered", false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			paired, access := claudeMirrorAccessFromPairReason(tc.canType, tc.reason)
			if paired != tc.wantPaired || access != tc.wantAccess {
				t.Fatalf("claudeMirrorAccessFromPairReason(%t, %q) = (%t, %q), want (%t, %q)", tc.canType, tc.reason, paired, access, tc.wantPaired, tc.wantAccess)
			}
		})
	}
}

func TestClaudeMirrorPrefStoreRoundTrip(t *testing.T) {
	prev := claudeAIMirrorPrefOverride
	claudeAIMirrorPrefOverride = filepath.Join(t.TempDir(), "claude-ai-mirror-prefs.json")
	t.Cleanup(func() { claudeAIMirrorPrefOverride = prev })

	if _, ok := getClaudeAIMirrorPref("chat-1", "bob"); ok {
		t.Fatal("expected mirror to default to off")
	}

	if err := setClaudeAIMirrorPref("chat-1", "bob", claudeAIMirrorPrefEntry{
		AccountID: "acct-bob",
		OwnerID:   "alice",
		ProjectID: "proj-1",
		AgentID:   "agent-1",
	}, true); err != nil {
		t.Fatalf("save bob pref: %v", err)
	}
	if err := setClaudeAIMirrorPref("chat-1", "carol", claudeAIMirrorPrefEntry{
		AccountID: "acct-carol",
		OwnerID:   "alice",
		ProjectID: "proj-1",
		AgentID:   "agent-1",
	}, true); err != nil {
		t.Fatalf("save carol pref: %v", err)
	}

	entry, ok := getClaudeAIMirrorPref("chat-1", "bob")
	if !ok || !entry.Enabled || entry.OwnerID != "alice" || entry.ProjectID != "proj-1" {
		t.Fatalf("unexpected bob pref: %+v ok=%t", entry, ok)
	}

	viewers := listClaudeAIMirrorPrefViewers("chat-1")
	slices.Sort(viewers)
	if !slices.Equal(viewers, []string{"bob", "carol"}) {
		t.Fatalf("viewers = %v, want [bob carol]", viewers)
	}

	if err := setClaudeAIMirrorPref("chat-1", "bob", claudeAIMirrorPrefEntry{}, false); err != nil {
		t.Fatalf("clear bob pref: %v", err)
	}
	if _, ok := getClaudeAIMirrorPref("chat-1", "bob"); ok {
		t.Fatal("expected bob pref to be removed")
	}
	if _, ok := getClaudeAIMirrorPref("chat-1", "carol"); !ok {
		t.Fatal("expected carol pref to stay intact")
	}

	stopClaudeMirrorsForChat("chat-1", "chat_deleted")
	if len(listClaudeAIMirrorPrefViewers("chat-1")) != 0 {
		t.Fatalf("expected all prefs cleared after chat deletion, got %v", listClaudeAIMirrorPrefViewers("chat-1"))
	}
}

func TestClaudeMirrorOriginAndAttribution(t *testing.T) {
	recordClaudeMirrorOrigin("chat-99", "sub-123", "bob")
	if got := consumeClaudeMirrorOrigin("chat-99", "sub-123"); got != "bob" {
		t.Fatalf("consumeClaudeMirrorOrigin = %q, want bob", got)
	}
	// Consumed once so later turns are not suppressed.
	if got := consumeClaudeMirrorOrigin("chat-99", "sub-123"); got != "" {
		t.Fatalf("second consumeClaudeMirrorOrigin = %q, want empty", got)
	}

	if got := formatClaudeMirrorAttributedUser("Bob", "please check the logs"); got != "Bob: please check the logs" {
		t.Fatalf("formatClaudeMirrorAttributedUser = %q", got)
	}
	if got := formatClaudeMirrorAttributedUser("", "hello"); got != "hello" {
		t.Fatalf("formatClaudeMirrorAttributedUser without sender = %q", got)
	}
}
