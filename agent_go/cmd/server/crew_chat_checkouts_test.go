package server

import (
	"reflect"
	"testing"
)

// A chat owns the checkouts its own files are in (git-first Changes, 2 Dec):
// a worktree nested in the project goes to the worktree, not the project's
// repository; another chat's files never add a checkout; files in no
// repository are listed apart; the checkout worked in last comes first.
func TestChatCheckoutsFromReplyFiles(t *testing.T) {
	repos := []workspaceGitRepo{
		{Root: "", Branch: "main", Files: make([]workspaceGitFile, 2)},
		{Root: "app", Branch: "main", Repository: "app", Files: []workspaceGitFile{{Path: "src/a.go", Status: "modified"}}},
		{Root: "app/.worktrees/fix", Branch: "fix", Repository: "app", Worktree: true, Unpushed: 2},
		{Root: "other", Branch: "main", Repository: "other", Files: make([]workspaceGitFile, 4)},
	}
	replies := []chatSnapshotReference{{ID: "first", End: 1}, {ID: "second", End: 2}}
	decisions := map[string]replyAttribution{
		"first":  {Mine: []string{"app/src/a.go", "notes/plan.md"}, Others: []string{"other/b.go"}},
		"second": {Mine: []string{"app/.worktrees/fix/c.go", "app/src/a.go"}, Pending: true},
	}
	// No repository at the project root: notes/plan.md is outside Git.
	got := chatCheckouts(decisions, replies, repos[1:], "Crew/example")
	if len(got.Checkouts) != 2 || got.Checkouts[0].Root != "app/.worktrees/fix" || got.Checkouts[1].Root != "app" {
		t.Fatalf("checkouts = %+v", got.Checkouts)
	}
	fix, app := got.Checkouts[0], got.Checkouts[1]
	if !reflect.DeepEqual(fix.Files, []string{"c.go"}) || !fix.Worktree || fix.Unpushed != 2 || fix.Sync != "2 not pushed" {
		t.Fatalf("worktree = %+v", fix)
	}
	if !reflect.DeepEqual(app.Files, []string{"src/a.go"}) || app.FilesCount != 1 || app.NotCommitted != 1 || !reflect.DeepEqual(app.Changed, []chatCheckoutFile{{Path: "src/a.go", Status: "modified"}}) {
		t.Fatalf("repository = %+v", app)
	}
	if got.Outside.Count != 1 || !reflect.DeepEqual(got.Outside.Paths, []string{"notes/plan.md"}) || !got.Pending || got.Replies != 2 {
		t.Fatalf("outside/pending = %+v", got)
	}
	// With a repository at the project root, the same file belongs to it.
	if got := chatCheckouts(decisions, replies, repos, "Crew/example"); got.Outside.Count != 0 || len(got.Checkouts) != 3 || got.Checkouts[2].Name != "example" {
		t.Fatalf("root repository = %+v", got)
	}
}

// A worktree's files are judged like its repository's: the .worktrees dot
// folder hid every worktree edit from the reply card (2 Dec), while dot
// folders and secret files inside it stay hidden.
func TestHiddenPathKeepsAgentWorktreeFiles(t *testing.T) {
	for path, hidden := range map[string]bool{
		"app/.worktrees/fix/README.md":     false,
		"app/.claude/worktrees/w/src/a.go": false,
		// The worktree folder itself: a reply that made one got no card (3 Dec).
		"app/.worktrees/fix":             false,
		"app/.claude/worktrees/w":        false,
		"app/.worktrees":                 true,
		"app/.claude/worktrees":          true,
		"app/.worktrees/fix/.env":        true,
		"app/.worktrees/fix/.git/config": true,
		"app/.claude/settings.json":      true,
		"app/.hidden/notes.md":           true,
	} {
		if got := sharedProjectHiddenPath(path); got != hidden {
			t.Errorf("sharedProjectHiddenPath(%q) = %t, want %t", path, got, hidden)
		}
	}
}
