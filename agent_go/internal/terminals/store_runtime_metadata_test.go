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
