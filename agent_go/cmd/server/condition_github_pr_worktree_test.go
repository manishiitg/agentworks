package server

import (
	"encoding/json"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
)

func TestPRWatcherFindsCheckoutForPRBranch(t *testing.T) {
	repos := []workspaceGitRepo{
		{Root: "app", Branch: "main", GitHubRepo: "acme/app"},
		{Root: ".worktrees/fix-x", Branch: "fix-x", GitHubRepo: "acme/app"},
		{Root: "other/fix-x", Branch: "fix-x", GitHubRepo: "acme/other"},
		{Root: "detached", Branch: "fix-x", GitHubRepo: "acme/app", Detached: true},
	}
	if dir, reason := githubPRPickCheckout(repos, "Acme/App", "fix-x"); dir != ".worktrees/fix-x" || reason != "matched" {
		t.Fatalf("got %q %q", dir, reason)
	}
	if dir, reason := githubPRPickCheckout(repos, "acme/app", "gone"); dir != "" || reason != "no_checkout_on_branch" {
		t.Fatalf("got %q %q", dir, reason)
	}
	two := append(repos, workspaceGitRepo{Root: "copy", Branch: "fix-x", GitHubRepo: "acme/app"})
	if dir, reason := githubPRPickCheckout(two, "acme/app", "fix-x"); dir != "" || reason != "several_checkouts_on_branch" {
		t.Fatalf("got %q %q", dir, reason)
	}
	if dir, reason := githubPRPickCheckout([]workspaceGitRepo{{Root: "", Branch: "fix-x", GitHubRepo: "acme/app"}}, "acme/app", "fix-x"); dir != "" || reason != "project_root" {
		t.Fatalf("got %q %q", dir, reason)
	}
}

func TestPRWatcherFillsWorktreeOnlyWhenWakingWithoutOne(t *testing.T) {
	p := &conditiontrigger.GitHubPR{Repository: "acme/app", Number: 7, Branch: "fix-x"}
	calls := 0
	lookup := func() (string, string) { calls++; return ".worktrees/fix-x", "matched" }
	quiet, _ := json.Marshal(conditiontrigger.Output{Events: []conditiontrigger.Event{}})
	if got := githubWatchFillWorktree(quiet, p, lookup); string(got) != string(quiet) || calls != 0 {
		t.Fatalf("a quiet poll must not look up checkouts: calls=%d", calls)
	}
	raw, _ := json.Marshal(conditiontrigger.Output{Events: []conditiontrigger.Event{{ID: "a", Payload: map[string]interface{}{"kind": "review_comment", "worktree": ""}}}})
	var out conditiontrigger.Output
	if err := json.Unmarshal(githubWatchFillWorktree(raw, p, lookup), &out); err != nil {
		t.Fatal(err)
	}
	if out.Events[0].Payload["worktree"] != ".worktrees/fix-x" || calls != 1 {
		t.Fatalf("worktree not filled: %#v calls=%d", out.Events[0].Payload, calls)
	}
	saved := &conditiontrigger.GitHubPR{Repository: "acme/app", Number: 7, Branch: "fix-x", Worktree: "mine"}
	if got := githubWatchFillWorktree(raw, saved, lookup); string(got) != string(raw) || calls != 1 {
		t.Fatal("a saved worktree must be kept")
	}
}
