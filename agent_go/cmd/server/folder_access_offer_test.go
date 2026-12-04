package server

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestFolderAccessOfferDecision(t *testing.T) {
	base := t.TempDir()
	docs := filepath.Join(base, "docs")
	repo := filepath.Join(docs, "other-project", "billing")
	mustMkdir(t, filepath.Join(repo, ".git", "worktrees", "fix"))
	mustMkdir(t, filepath.Join(repo, "src"))
	worktree := filepath.Join(docs, "other-project", "billing-fix")
	mustMkdir(t, worktree)
	mustWrite(t, filepath.Join(worktree, ".git"), "gitdir: "+filepath.Join(repo, ".git", "worktrees", "fix")+"\n")
	openRepo := filepath.Join(base, "code", "api")
	mustMkdir(t, filepath.Join(openRepo, ".git", "worktrees", "wt"))
	closedWorktree := filepath.Join(docs, "scratch", "api-wt")
	mustMkdir(t, closedWorktree)
	mustWrite(t, filepath.Join(closedWorktree, ".git"), "gitdir: "+filepath.Join(openRepo, ".git", "worktrees", "wt")+"\n")
	plain := filepath.Join(docs, "notes")
	mustMkdir(t, plain)
	granted := filepath.Join(docs, "this-project")
	mustMkdir(t, filepath.Join(granted, ".git"))

	launch := folderAccessLaunch{protected: []string{docs}, open: []string{granted}}

	t.Run("closed repository is offered whole", func(t *testing.T) {
		offer, _ := decideFolderAccessOffer(launch, []string{filepath.Join(repo, "src", "main.go")})
		if offer == nil || offer.Kind != "offer" || offer.Suggested != repo || offer.Worktree {
			t.Fatalf("offer = %+v", offer)
		}
	})
	t.Run("worktree offers its main repository", func(t *testing.T) {
		offer, _ := decideFolderAccessOffer(launch, []string{filepath.Join(worktree, ".git")})
		if offer == nil || offer.Kind != "offer" || offer.Suggested != repo || !offer.Worktree || offer.WorktreePath != worktree {
			t.Fatalf("offer = %+v", offer)
		}
	})
	t.Run("worktree of an open repository offers only the worktree", func(t *testing.T) {
		offer, _ := decideFolderAccessOffer(launch, []string{closedWorktree})
		if offer == nil || offer.Kind != "offer" || offer.Suggested != closedWorktree || offer.Worktree {
			t.Fatalf("offer = %+v", offer)
		}
	})
	t.Run("refusal outside the closed roots is macOS's own", func(t *testing.T) {
		offer, reason := decideFolderAccessOffer(launch, []string{filepath.Join(base, "Desktop", "x")})
		if offer != nil || reason != "not_sandbox" {
			t.Fatalf("offer = %+v reason = %s", offer, reason)
		}
	})
	t.Run("already open path is not offered", func(t *testing.T) {
		offer, reason := decideFolderAccessOffer(launch, []string{filepath.Join(granted, "a.txt")})
		if offer != nil || reason != "already_open" {
			t.Fatalf("offer = %+v reason = %s", offer, reason)
		}
	})
	t.Run("folder that is not a repository can't be opened", func(t *testing.T) {
		offer, _ := decideFolderAccessOffer(launch, []string{filepath.Join(plain, "todo.md")})
		if offer == nil || offer.Kind != "protected" || offer.Reason != "not_a_repository" {
			t.Fatalf("offer = %+v", offer)
		}
	})
	t.Run("blocked and internal paths can't be opened", func(t *testing.T) {
		blocked := launch
		blocked.blocked = []string{repo}
		offer, _ := decideFolderAccessOffer(blocked, []string{filepath.Join(repo, "src")})
		if offer == nil || offer.Kind != "protected" || offer.Reason != "agentworks_data" {
			t.Fatalf("blocked offer = %+v", offer)
		}
		internal := filepath.Join(docs, "cli-runtimes", "x")
		offer, _ = decideFolderAccessOffer(launch, []string{internal})
		if offer == nil || offer.Kind != "protected" {
			t.Fatalf("internal offer = %+v", offer)
		}
	})
}

func TestFolderAccessPathsFromCommandAndOutput(t *testing.T) {
	got := folderAccessPaths("cd ~/code/x && git status\nfatal: cannot open '/data/repo/.git': Operation not permitted", "/home/me")
	want := []string{"/home/me/code/x", "/data/repo/.git"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("paths = %v, want %v", got, want)
	}
	if !folderAccessDenied("EPERM: operation not permitted, open '/a'") || folderAccessDenied("permission denied") {
		t.Fatal("denial match is wrong")
	}
}

func mustMkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}

func mustWrite(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}
