package terminals

import (
	"testing"
	"time"
)

func TestListRuntimeMetadataMatchesMetadataFieldsUnderRLock(t *testing.T) {
	store := NewStore()
	now := time.Now().UTC()
	store.mu.Lock()
	store.byID["term-live"] = Snapshot{
		TerminalID:  "term-live",
		SessionID:   "sess-1",
		ExecutionID: "exec-1",
		State:       "running",
		Active:      true,
		TmuxSession: "mlp-claude-1",
		CreatedAt:   now.Add(-time.Minute),
		UpdatedAt:   now,
	}
	store.byID["term-dismissed"] = Snapshot{
		TerminalID:  "term-dismissed",
		SessionID:   "sess-1",
		ExecutionID: "exec-2",
		State:       "completed",
		Active:      false,
		CreatedAt:   now.Add(-2 * time.Minute),
		UpdatedAt:   now.Add(-time.Minute),
	}
	store.bySession["sess-1"] = map[string]struct{}{
		"term-live":      {},
		"term-dismissed": {},
	}
	store.dismissed["term-dismissed"] = struct{}{}
	store.mu.Unlock()

	got := store.ListRuntimeMetadata("sess-1")
	if len(got) != 1 {
		t.Fatalf("expected 1 non-dismissed terminal, got %+v", got)
	}
	if got[0].TerminalID != "term-live" || got[0].ExecutionID != "exec-1" || got[0].State != "running" || !got[0].Active || got[0].TmuxSession != "mlp-claude-1" {
		t.Fatalf("unexpected runtime metadata: %+v", got[0])
	}
}

func TestRetainedCodingTmuxSessionsMatchesSingleLookup(t *testing.T) {
	store := NewStore()
	now := time.Now().UTC()
	store.mu.Lock()
	store.byID["t-active"] = Snapshot{
		TerminalID:   "t-active",
		SessionID:    "sess-active",
		Active:       true,
		ProcessState: "live",
		TmuxSession:  "mlp-claude-1",
		Content:      "large scrollback buffer",
		UpdatedAt:    now,
	}
	store.byID["t-idle-live"] = Snapshot{
		TerminalID:   "t-idle-live",
		SessionID:    "sess-idle-live",
		Active:       false,
		ProcessState: "live",
		TmuxSession:  "mlp-codex-2",
		UpdatedAt:    now,
	}
	store.byID["t-exited"] = Snapshot{
		TerminalID:   "t-exited",
		SessionID:    "sess-exited",
		Active:       false,
		ProcessState: "exited",
		TmuxSession:  "mlp-codex-3",
		UpdatedAt:    now,
	}
	store.byID["t-no-tmux"] = Snapshot{
		TerminalID:   "t-no-tmux",
		SessionID:    "sess-no-tmux",
		Active:       true,
		ProcessState: "live",
		TmuxSession:  "",
		UpdatedAt:    now,
	}
	store.bySession["sess-active"] = map[string]struct{}{"t-active": {}}
	store.bySession["sess-idle-live"] = map[string]struct{}{"t-idle-live": {}}
	store.bySession["sess-exited"] = map[string]struct{}{"t-exited": {}}
	store.bySession["sess-no-tmux"] = map[string]struct{}{"t-no-tmux": {}}
	store.mu.Unlock()

	batch := store.RetainedCodingTmuxSessions()
	cases := map[string]bool{
		"sess-active":    true,
		"sess-idle-live": true,
		"sess-exited":    false,
		"sess-no-tmux":   false,
		"sess-missing":   false,
	}
	for sid, want := range cases {
		if got := store.SessionHasRetainedCodingTmux(sid); got != want {
			t.Fatalf("SessionHasRetainedCodingTmux(%q) = %v, want %v", sid, got, want)
		}
		if got := batch[sid]; got != want {
			t.Fatalf("RetainedCodingTmuxSessions()[%q] = %v, want %v", sid, got, want)
		}
	}
}
