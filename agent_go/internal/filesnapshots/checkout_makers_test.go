package filesnapshots

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// #5378: another chat's worktree is named by the reply that made it. Snapshot
// mode saves NewRepos (the oldest reply that found the folder new wins); Git
// mode saves only the checkouts present at each start, so the maker is the one
// reply running when the worktree's .git was written that did not have it at
// its start. Several such replies, or none, leave it unnamed.
func TestCheckoutMakersFindTheReplyThatMadeAWorktree(t *testing.T) {
	s := Store{Root: t.TempDir(), Private: t.TempDir()}
	if makers, err := s.CheckoutMakers(); err != nil {
		t.Fatal(err)
	} else if id, how := makers.Maker("app/.worktrees/fix", time.Now()); id != "" || how != "unknown" {
		t.Fatalf("empty store = %q %q", id, how)
	}
	if err := os.MkdirAll(filepath.Join(s.dir(), "turns"), 0700); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	end := func(d time.Duration) *time.Time { t := at.Add(d); return &t }
	save := func(r Record) {
		t.Helper()
		if err := s.save(r); err != nil {
			t.Fatal(err)
		}
	}
	id := func(n byte) string { return "000000000000000000000000000000" + string([]byte{'0', '0' + n}) }
	// Snapshot mode.
	save(Record{ID: id(1), StartedAt: at, Status: "complete", NewRepos: map[string]string{"app/.worktrees/fix": "t1"}})
	save(Record{ID: id(2), StartedAt: at.Add(time.Minute), Status: "complete", NewRepos: map[string]string{"app/.worktrees/fix": "t2"}})
	// Git mode: reply 3 ran 12:10-12:20 without docs; reply 4 started 12:25 with it.
	save(Record{ID: id(3), StartedAt: at.Add(10 * time.Minute), CompletedAt: end(20 * time.Minute), Status: "complete", BeforeRepos: []string{"app"}})
	save(Record{ID: id(4), StartedAt: at.Add(25 * time.Minute), CompletedAt: end(30 * time.Minute), Status: "complete", BeforeRepos: []string{"app", "app/.worktrees/docs"}})
	// Git mode saves the checkouts a reply made (#5428): that reply is the
	// maker even though another reply ran while the .git was written.
	save(Record{ID: id(8), StartedAt: at.Add(60 * time.Minute), CompletedAt: end(70 * time.Minute), Status: "complete", BeforeRepos: []string{"app"},
		MadeRepos: []MadeCheckout{{CheckoutLabel: CheckoutLabel{Root: "app/.worktrees/made", Name: "made"}, Worktree: true}}})
	save(Record{ID: id(9), StartedAt: at.Add(62 * time.Minute), CompletedAt: end(68 * time.Minute), Status: "complete", BeforeRepos: []string{"app"}})
	// Two replies overlap 12:40-12:45.
	save(Record{ID: id(5), StartedAt: at.Add(40 * time.Minute), CompletedAt: end(50 * time.Minute), Status: "complete", BeforeRepos: []string{"app"}})
	save(Record{ID: id(6), StartedAt: at.Add(35 * time.Minute), CompletedAt: end(45 * time.Minute), Status: "complete", BeforeRepos: []string{"app"}})
	makers, err := s.CheckoutMakers()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		root    string
		made    time.Time
		wantID  string
		wantHow string
	}{
		{"app/.worktrees/fix", time.Time{}, id(1), "new_repos"},
		{"app/.worktrees/docs", at.Add(15 * time.Minute), id(3), "time"},
		{"app/.worktrees/docs", at.Add(27 * time.Minute), "", "unknown"}, // reply 4 already had it
		{"app/.worktrees/race", at.Add(42 * time.Minute), "", "ambiguous"},
		{"app/.worktrees/made", at.Add(65 * time.Minute), id(8), "made_repos"},
		{"app/.worktrees/hand", at.Add(3 * time.Hour), "", "unknown"},
		{"app/.worktrees/none", time.Time{}, "", "unknown"},
	} {
		if gotID, gotHow := makers.Maker(c.root, c.made); gotID != c.wantID || gotHow != c.wantHow {
			t.Errorf("Maker(%s, %v) = %q %q, want %q %q", c.root, c.made, gotID, gotHow, c.wantID, c.wantHow)
		}
	}
	// A later save changes the turns folder, so the cache is read again.
	time.Sleep(10 * time.Millisecond)
	save(Record{ID: id(7), StartedAt: at.Add(2 * time.Hour), Status: "complete", NewRepos: map[string]string{"site/.claude/worktrees/x": "t4"}})
	if makers, err = s.CheckoutMakers(); err != nil {
		t.Fatal(err)
	}
	if gotID, _ := makers.Maker("site/.claude/worktrees/x", time.Time{}); gotID != id(7) {
		t.Fatalf("after save = %q", gotID)
	}
	// A linked worktree's .git is a file: its time is when the worktree was made.
	if err := os.MkdirAll(filepath.Join(s.Root, "app", ".worktrees", "fix"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.Root, "app", ".worktrees", "fix", ".git"), []byte("gitdir: x\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if s.CheckoutMadeAt("app/.worktrees/fix").IsZero() || !s.CheckoutMadeAt("app").IsZero() {
		t.Fatal("CheckoutMadeAt reads only a worktree's .git file")
	}
}

func TestCheckoutMakersIncrementalPerTurnFileIndex(t *testing.T) {
	s := Store{Root: t.TempDir(), Private: t.TempDir()}
	if err := os.MkdirAll(filepath.Join(s.dir(), "turns"), 0o700); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	id := func(n byte) string { return "0000000000000000000000000000001" + string([]byte{'0' + n}) }
	for i := byte(1); i <= 4; i++ {
		if err := s.save(Record{
			ID:        id(i),
			StartedAt: at.Add(time.Duration(i) * time.Minute),
			Status:    "complete",
			NewRepos:  map[string]string{"app/.worktrees/wt-" + string([]byte{'0' + i}): "t"},
		}); err != nil {
			t.Fatal(err)
		}
	}

	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	// Cold load reads all 4 turn files.
	makers, err := s.CheckoutMakers()
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := makers.Maker("app/.worktrees/wt-1", time.Time{}); got != id(1) {
		t.Fatalf("cold wt-1 = %q, want %q", got, id(1))
	}
	if !strings.Contains(logBuf.String(), "[FILE_SNAPSHOT] event=checkout_makers total=4 reused=0 read=4 removed=0") {
		t.Fatalf("expected cold checkout_makers log, got:\n%s", logBuf.String())
	}

	// Second call with no changes hits cache quietly (0 reads, no log).
	logBuf.Reset()
	if _, err := s.CheckoutMakers(); err != nil {
		t.Fatal(err)
	}
	if logBuf.Len() != 0 {
		t.Fatalf("expected quiet cache hit, got:\n%s", logBuf.String())
	}

	// Adding 1 new turn file reuses all 4 existing files and reads only 1.
	if err := s.save(Record{
		ID:        id(5),
		StartedAt: at.Add(5 * time.Minute),
		Status:    "complete",
		NewRepos:  map[string]string{"app/.worktrees/wt-5": "t5"},
	}); err != nil {
		t.Fatal(err)
	}
	logBuf.Reset()
	makers, err = s.CheckoutMakers()
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := makers.Maker("app/.worktrees/wt-5", time.Time{}); got != id(5) {
		t.Fatalf("incremental wt-5 = %q, want %q", got, id(5))
	}
	if !strings.Contains(logBuf.String(), "[FILE_SNAPSHOT] event=checkout_makers total=5 reused=4 read=1 removed=0") {
		t.Fatalf("expected incremental reuse log, got:\n%s", logBuf.String())
	}

	// Removing 1 pruned turn evicts only that file with 0 reads.
	if err := os.Remove(filepath.Join(s.dir(), "turns", id(5)+".json")); err != nil {
		t.Fatal(err)
	}
	logBuf.Reset()
	makers, err = s.CheckoutMakers()
	if err != nil {
		t.Fatal(err)
	}
	if got, how := makers.Maker("app/.worktrees/wt-5", time.Time{}); got != "" || how != "unknown" {
		t.Fatalf("after remove wt-5 = %q %q, want empty/unknown", got, how)
	}
	if !strings.Contains(logBuf.String(), "[FILE_SNAPSHOT] event=checkout_makers total=4 reused=4 read=0 removed=1") {
		t.Fatalf("expected removal reuse log, got:\n%s", logBuf.String())
	}
}
