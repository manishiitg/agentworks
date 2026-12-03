package server

import (
	"context"
	"encoding/json"
	"log"
	"path/filepath"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// A PR watch started from a PR line (not a file card) has no saved worktree, so the
// woken chat had no checkout to fix and push from. The server finds it instead: the
// one project checkout on the PR's branch whose origin is the PR's repository.
// "" with a reason when there is none, several, or the project root is that checkout
// (an empty worktree already means the project root).
func githubPRCheckoutFor(ctx context.Context, workspace, repository, branch string) (string, string) {
	if branch == "" || branch == "pending" {
		return "", "no_branch"
	}
	root := workspaceGitDocsRoot()
	if root == "" {
		return "", "no_workspace"
	}
	clean, ok := cleanWorkspaceReadPath(workspace, true)
	if !ok || workspaceLogicalPerUserRoots[strings.Split(clean, "/")[0]] {
		return "", "no_workspace"
	}
	base := filepath.Join(root, filepath.FromSlash(clean))
	if roots, bound, err := crewroot.Lookup(root, clean); err != nil {
		return "", "no_workspace"
	} else if bound {
		base = roots.Files
		if clean != roots.Virtual {
			physical, _, err := crewroot.Resolve(root, clean)
			if err != nil {
				return "", "no_workspace"
			}
			base = physical
		}
	}
	realBase, ok := workspaceGitConfined(base, base)
	if !ok {
		return "", "no_workspace"
	}
	gitCtx, cancel := context.WithTimeout(context.WithValue(ctx, workspaceGitRootKey{}, realBase), workspaceGitTimeout)
	defer cancel()
	repos, _ := workspaceGitStatusRepos(gitCtx, realBase)
	return githubPRPickCheckout(repos, repository, branch)
}

func githubPRPickCheckout(repos []workspaceGitRepo, repository, branch string) (string, string) {
	var found []workspaceGitRepo
	for _, repo := range repos {
		if !repo.Detached && repo.Branch == branch && strings.EqualFold(repo.GitHubRepo, repository) {
			found = append(found, repo)
		}
	}
	switch {
	case len(found) == 0:
		return "", "no_checkout_on_branch"
	case len(found) > 1:
		return "", "several_checkouts_on_branch"
	case found[0].Root == "":
		return "", "project_root"
	}
	return found[0].Root, "matched"
}

// githubWatchFillWorktree names the found checkout in events of a watch saved without
// one. Only polls that wake the chat pay for the lookup.
func githubWatchFillWorktree(raw []byte, p *conditiontrigger.GitHubPR, lookup func() (string, string)) []byte {
	var out conditiontrigger.Output
	if p.Worktree != "" || json.Unmarshal(raw, &out) != nil || len(out.Events) == 0 {
		return raw
	}
	dir, reason := lookup()
	log.Printf("[PR_WATCHER] event=worktree_lookup repository=%s pr=%d branch=%s found=%t worktree=%s reason=%s", p.Repository, p.Number, p.Branch, dir != "", dir, reason)
	if dir == "" {
		return raw
	}
	for i := range out.Events {
		if out.Events[i].Payload == nil {
			continue
		}
		if v, _ := out.Events[i].Payload["worktree"].(string); v == "" {
			out.Events[i].Payload["worktree"] = dir
		}
	}
	b, err := json.Marshal(out)
	if err != nil {
		return raw
	}
	return b
}
