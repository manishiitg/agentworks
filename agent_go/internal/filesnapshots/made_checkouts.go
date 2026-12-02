package filesnapshots

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

// MadeCheckout is a checkout that appeared during a reply: a linked worktree
// (Worktree) or a clone. Base names the local branch it started from when one
// pointed at its first commit ("from main"), else empty. Repository is the
// folder name of the repository's main checkout ("review-loop-check").
type MadeCheckout struct {
	CheckoutLabel
	Repository string `json:"repository,omitempty"`
	Worktree   bool   `json:"worktree,omitempty"`
	Base       string `json:"base,omitempty"`
}

// madeCheckout describes a checkout found new at the end of a reply. Only the
// label comes from the turn's own Git read; the base is one cheap ref lookup.
func (s Store) madeCheckout(ctx context.Context, repo gitTurnRepo) MadeCheckout {
	out := MadeCheckout{CheckoutLabel: repo.Label}
	dir := filepath.Join(s.Root, filepath.FromSlash(repo.Label.Root))
	if info, err := os.Lstat(filepath.Join(dir, ".git")); err == nil && info.Mode().IsRegular() {
		out.Worktree = true
	}
	if repo.gitDir != "" {
		out.Repository = repositoryName(commonGitDir(repo.gitDir))
	}
	if !out.Worktree || repo.Head == "" {
		return out
	}
	raw, err := gitIn(ctx, s.Root, dir, "for-each-ref", "--points-at", repo.Head, "--format=%(refname:short)", "refs/heads").Output()
	if err != nil {
		return out
	}
	for _, name := range strings.Fields(string(raw)) {
		if name == repo.Label.Branch {
			continue
		}
		if out.Base == "" || name == "main" || name == "master" {
			out.Base = name
		}
		if name == "main" {
			break
		}
	}
	return out
}
