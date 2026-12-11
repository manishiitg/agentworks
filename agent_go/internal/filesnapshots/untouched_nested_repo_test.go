package filesnapshots

import (
	"path/filepath"
	"sync"
	"testing"
)

type touchTrackingRepoWatch struct {
	mu      sync.Mutex
	tokens  map[string]uint64
	touched map[string]bool
}

func (w *touchTrackingRepoWatch) Token(dir string) (uint64, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.tokens[dir], true
}

func (w *touchTrackingRepoWatch) Located(string, string, string) {}
func (w *touchTrackingRepoWatch) Settle()                        {}

func (w *touchTrackingRepoWatch) Touched(dir string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.touched[dir]
}

func (w *touchTrackingRepoWatch) touch(dir string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.tokens[dir]++
	w.touched[dir] = true
}

func (w *touchTrackingRepoWatch) overflow(dir string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.tokens[dir]++
}

// #7056: deep nested repos (depth >= 2 outside .worktrees/) that have never
// received a real fs event are skipped during capture (even across watcher
// overflow token bumps), and activate immediately on the first real edit
// without being misclassified as MadeRepos or IncompleteRoots.
func TestGitTurnSkipsUntouchedNestedRepoAndActivatesOnTouch(t *testing.T) {
	f := newCrew(t)
	f.repo("app", map[string]string{"main.go": "package main\n"})
	f.repo("code/reference/refrepo", map[string]string{"readme.md": "hello\n"})

	appDir := filepath.Join(f.s.Root, "app")
	nestedDir := filepath.Join(f.s.Root, "code", "reference", "refrepo")

	watch := &touchTrackingRepoWatch{
		tokens:  map[string]uint64{},
		touched: map[string]bool{},
	}
	f.s.Watch = watch

	// 1. Untouched nested repo is skipped in both before and after (even across overflow).
	before1, err := f.s.BeginGitTurn(t.Context(), "turn-skip")
	if err != nil {
		t.Fatalf("BeginGitTurn(1): %v", err)
	}
	if before1.BeforeCapture.ReposUntouchedSkipped != 1 {
		t.Fatalf("BeforeCapture.ReposUntouchedSkipped = %d, want 1", before1.BeforeCapture.ReposUntouchedSkipped)
	}
	if _, ok := before1.GitTurn["code/reference/refrepo"]; ok {
		t.Fatal("untouched nested repo should not be probed in BeginGitTurn")
	}
	if _, ok := before1.GitTurn["app"]; !ok {
		t.Fatal("top-level repo app must still be tracked")
	}

	// Simulate overflow bumping token without touching nestedDir, plus edit in app.
	watch.overflow(nestedDir)
	f.put("app/main.go", "package main\n// edited\n")
	watch.touch(appDir)

	after1, err := f.s.FinishGitTurn(t.Context(), "turn-skip")
	if err != nil {
		t.Fatalf("FinishGitTurn(1): %v", err)
	}
	if after1.AfterCapture.ReposUntouchedSkipped != 1 {
		t.Fatalf("AfterCapture.ReposUntouchedSkipped = %d, want 1", after1.AfterCapture.ReposUntouchedSkipped)
	}
	if len(after1.MadeRepos) != 0 {
		t.Fatalf("expected 0 MadeRepos, got %+v", after1.MadeRepos)
	}
	cmp1, err := f.s.CompareSaved(t.Context(), []string{after1.ID}, "", "", func(string) bool { return true })
	if err != nil || len(cmp1.Changes) != 1 || cmp1.Changes[0].Path != "app/main.go" {
		t.Fatalf("turn 1 comparison = %+v, err=%v", cmp1.Changes, err)
	}

	// 2. Now a turn actually edits code/reference/refrepo: it activates cleanly,
	// captures the edit, and is neither MadeRepos nor IncompleteRoots.
	before2, err := f.s.BeginGitTurn(t.Context(), "turn-touch-nested")
	if err != nil {
		t.Fatalf("BeginGitTurn(2): %v", err)
	}
	if before2.BeforeCapture.ReposUntouchedSkipped != 1 {
		t.Fatalf("BeforeCapture(2).ReposUntouchedSkipped = %d, want 1", before2.BeforeCapture.ReposUntouchedSkipped)
	}

	f.put("code/reference/refrepo/readme.md", "edited inside nested repo\n")
	watch.touch(nestedDir)

	after2, err := f.s.FinishGitTurn(t.Context(), "turn-touch-nested")
	if err != nil {
		t.Fatalf("FinishGitTurn(2): %v", err)
	}
	if after2.AfterCapture.ReposUntouchedSkipped != 0 {
		t.Fatalf("AfterCapture(2).ReposUntouchedSkipped = %d, want 0 after touch", after2.AfterCapture.ReposUntouchedSkipped)
	}
	if len(after2.MadeRepos) != 0 {
		t.Fatalf("touched existing nested repo must not be marked MadeRepos: %+v", after2.MadeRepos)
	}
	if after2.Review != nil && len(after2.Review.IncompleteRoots) != 0 {
		t.Fatalf("touched nested repo must not be marked IncompleteRoots: %+v", after2.Review.IncompleteRoots)
	}
	cmp2, err := f.s.CompareSaved(t.Context(), []string{after2.ID}, "", "", func(string) bool { return true })
	if err != nil || len(cmp2.Changes) != 1 || cmp2.Changes[0].Path != "code/reference/refrepo/readme.md" {
		t.Fatalf("turn 2 comparison = %+v, err=%v", cmp2.Changes, err)
	}
}

func TestIsNestedSubRepo(t *testing.T) {
	if isNestedSubRepo("") || isNestedSubRepo("mcp-agent-builder-go") {
		t.Fatal("root and top-level repos must not be treated as nested sub-repos")
	}
	if isNestedSubRepo("app/.worktrees/fix") || isNestedSubRepo("app/.claude/worktrees/wt1") {
		t.Fatal("agent worktree folders must never be skipped as nested sub-repos")
	}
	if !isNestedSubRepo("code/reference/t3code") || !isNestedSubRepo("vendor/subrepo") {
		t.Fatal("depth >= 2 sub-repos outside worktrees should be treated as nested")
	}
}
