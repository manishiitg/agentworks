package filesnapshots

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// #5378: another chat's worktree is named by the reply that made it, the
// oldest reply that found the folder new; a newly saved record is seen at once.
func TestCheckoutMakersOldestReplyThatFoundTheFolderNew(t *testing.T) {
	s := Store{Root: t.TempDir(), Private: t.TempDir()}
	if makers, err := s.CheckoutMakers(); err != nil || len(makers) != 0 {
		t.Fatalf("empty store = %v, %v", makers, err)
	}
	if err := os.MkdirAll(filepath.Join(s.dir(), "turns"), 0700); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-time.Hour)
	older, newer := "00000000000000000000000000000001", "00000000000000000000000000000002"
	if err := s.save(Record{ID: older, StartedAt: at, Status: "complete", NewRepos: map[string]string{"app/.worktrees/fix": "t1"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.save(Record{ID: newer, StartedAt: at.Add(time.Minute), Status: "complete", NewRepos: map[string]string{"app/.worktrees/fix": "t2", "app/.worktrees/docs": "t3"}}); err != nil {
		t.Fatal(err)
	}
	makers, err := s.CheckoutMakers()
	if err != nil || makers["app/.worktrees/fix"] != older || makers["app/.worktrees/docs"] != newer || len(makers) != 2 {
		t.Fatalf("makers = %v, %v", makers, err)
	}
	// A later save changes the turns folder, so the cache is read again.
	time.Sleep(10 * time.Millisecond)
	third := "00000000000000000000000000000003"
	if err := s.save(Record{ID: third, StartedAt: at.Add(2 * time.Minute), Status: "complete", NewRepos: map[string]string{"site/.claude/worktrees/x": "t4"}}); err != nil {
		t.Fatal(err)
	}
	if makers, err = s.CheckoutMakers(); err != nil || makers["site/.claude/worktrees/x"] != third || len(makers) != 3 {
		t.Fatalf("after save = %v, %v", makers, err)
	}
}
