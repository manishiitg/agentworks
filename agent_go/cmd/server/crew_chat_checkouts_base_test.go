package server

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func checkoutBaseTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runTestGit(t, dir, "init", "-q", "-b", "main")
	mustWriteFile(t, filepath.Join(dir, "a.txt"), "one\n")
	mustWriteFile(t, filepath.Join(dir, "b.txt"), "one\n")
	runTestGit(t, dir, "add", ".")
	runTestGit(t, dir, "commit", "-q", "-m", "start")
	return dir
}

func mustWriteFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func checkoutBaseRepoState(t *testing.T, dir, branch string) workspaceGitRepo {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	return workspaceGitRepo{Branch: branch, oid: strings.TrimSpace(string(out)), FetchedAt: 1700000000}
}

func commitFile(t *testing.T, dir, name, body, message string) {
	t.Helper()
	mustWriteFile(t, filepath.Join(dir, name), body)
	runTestGit(t, dir, "commit", "-q", "-am", message)
}

func TestCheckoutBaseStateBehindAndConflicts(t *testing.T) {
	ctx := context.Background()
	dir := checkoutBaseTestRepo(t)
	runTestGit(t, dir, "checkout", "-q", "-b", "feature")
	commitFile(t, dir, "a.txt", "feature\n", "feature edits a")
	runTestGit(t, dir, "checkout", "-q", "main")
	commitFile(t, dir, "b.txt", "main\n", "main edits b")
	runTestGit(t, dir, "checkout", "-q", "feature")

	state, reason := checkoutBaseState(ctx, dir, checkoutBaseRepoState(t, dir, "feature"))
	if state == nil || state.Base != "main" || state.Behind != 1 || state.Ahead != 1 || state.Conflict != "" || state.FetchedAt != 1700000000 {
		t.Fatalf("clean behind: state=%+v reason=%s", state, reason)
	}
	if reason == "merge_check_unavailable" {
		t.Skip("git on this host has no merge-tree --write-tree")
	}

	runTestGit(t, dir, "checkout", "-q", "main")
	commitFile(t, dir, "a.txt", "main\n", "main edits a")
	runTestGit(t, dir, "checkout", "-q", "feature")
	state, reason = checkoutBaseState(ctx, dir, checkoutBaseRepoState(t, dir, "feature"))
	if state == nil || state.Behind != 2 || state.Conflict != "would_conflict" || !reflect.DeepEqual(state.ConflictFiles, []string{"a.txt"}) {
		t.Fatalf("conflict: state=%+v reason=%s", state, reason)
	}
	if _, cachedReason := checkoutBaseState(ctx, dir, checkoutBaseRepoState(t, dir, "feature")); cachedReason != "merge_checked_cached" {
		t.Fatalf("second read reason = %s, want the cached merge check", cachedReason)
	}
}

func TestCheckoutBaseStateUpToDateOnBaseAndMidMerge(t *testing.T) {
	ctx := context.Background()
	dir := checkoutBaseTestRepo(t)
	if state, reason := checkoutBaseState(ctx, dir, checkoutBaseRepoState(t, dir, "main")); state != nil || reason != "on_base" {
		t.Fatalf("on base: state=%+v reason=%s", state, reason)
	}
	runTestGit(t, dir, "checkout", "-q", "-b", "feature")
	commitFile(t, dir, "a.txt", "feature\n", "feature edits a")
	if state, reason := checkoutBaseState(ctx, dir, checkoutBaseRepoState(t, dir, "feature")); state == nil || state.Behind != 0 || state.Conflict != "" || reason != "up_to_date" {
		t.Fatalf("up to date: state=%+v reason=%s", state, reason)
	}

	runTestGit(t, dir, "checkout", "-q", "main")
	commitFile(t, dir, "a.txt", "main\n", "main edits a")
	runTestGit(t, dir, "checkout", "-q", "feature")
	_ = exec.Command("git", "-C", dir, "-c", "user.name=T", "-c", "user.email=t@example.com", "merge", "-q", "main").Run() // stops on the conflict
	repo := checkoutBaseRepoState(t, dir, "feature")
	repo.Files = []workspaceGitFile{{Path: "a.txt", Status: "conflict"}}
	state, reason := checkoutBaseState(ctx, dir, repo)
	if state == nil || state.Conflict != "merge" || !reflect.DeepEqual(state.ConflictFiles, []string{"a.txt"}) || reason != "in_progress" {
		t.Fatalf("mid merge: state=%+v reason=%s", state, reason)
	}
}

func TestWithCheckoutBaseStatesParallelChecksMultipleCheckouts(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}

	var checkouts []chatCheckout
	var repos []workspaceGitRepo
	for _, name := range []string{"repo-a", "repo-b", "repo-c"} {
		dir := filepath.Join(realRoot, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		runTestGit(t, dir, "init", "-q", "-b", "main")
		mustWriteFile(t, filepath.Join(dir, "a.txt"), "base\n")
		runTestGit(t, dir, "add", ".")
		runTestGit(t, dir, "commit", "-q", "-m", "init")
		runTestGit(t, dir, "checkout", "-q", "-b", "feature-"+name)
		commitFile(t, dir, "a.txt", "feature-"+name+"\n", "feature edit")
		runTestGit(t, dir, "checkout", "-q", "main")
		mustWriteFile(t, filepath.Join(dir, "b.txt"), "main-"+name+"\n")
		runTestGit(t, dir, "add", "b.txt")
		runTestGit(t, dir, "commit", "-q", "-m", "main edit")
		runTestGit(t, dir, "checkout", "-q", "feature-"+name)

		repo := checkoutBaseRepoState(t, dir, "feature-"+name)
		repo.Root = name
		repos = append(repos, repo)
		checkouts = append(checkouts, chatCheckout{Root: name, Name: name, Branch: repo.Branch})
	}

	wallMS, sumMS := withCheckoutBaseStatesInRoot(ctx, realRoot, "sess-parallel-base", checkouts, repos, time.Now())
	if wallMS < 0 || sumMS < 0 {
		t.Fatalf("unexpected negative timings: wall=%d sum=%d", wallMS, sumMS)
	}
	for i, c := range checkouts {
		if c.BaseState == nil || c.BaseState.Base != "main" || c.BaseState.Ahead != 1 || c.BaseState.Behind != 1 {
			t.Fatalf("checkout[%d] (%s) BaseState = %+v, want main ahead=1 behind=1", i, c.Root, c.BaseState)
		}
	}
}
