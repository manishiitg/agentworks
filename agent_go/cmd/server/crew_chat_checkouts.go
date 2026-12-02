package server

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/filesnapshots"
)

// chatCheckoutFilesMax bounds the chat's file names listed per checkout.
const chatCheckoutFilesMax = 500

// chatCheckout is one repository or worktree this chat has edited in, with
// what Git says about it now (owner, 2 Dec: git-first Changes). The chat owns
// the checkout; Git decides what is not committed and what is not pushed.
type chatCheckout struct {
	Root       string `json:"root"`
	Name       string `json:"name"`
	Repository string `json:"repository,omitempty"`
	Branch     string `json:"branch"`
	Worktree   bool   `json:"worktree,omitempty"`
	// NotCommitted is git's own count of files not committed in the checkout,
	// the same number the Git panel shows for it.
	NotCommitted int    `json:"not_committed"`
	Unpushed     int    `json:"unpushed"`
	Sync         string `json:"sync"`
	GitHubRepo   string `json:"github_repo,omitempty"`
	// Files are this chat's files in the checkout, relative to Root.
	Files      []string `json:"files"`
	FilesCount int      `json:"files_count"`
	// Changed is what Git says is not committed in the checkout (relative to
	// Root, capped), so the reply card can open it in the chat.
	Changed []chatCheckoutFile `json:"changed"`
}

type chatCheckoutFile struct {
	Path   string `json:"path"`
	Status string `json:"status"`
}

type chatCheckoutsResult struct {
	Checkouts []chatCheckout `json:"checkouts"`
	// Outside lists this chat's files that are in no repository.
	Outside struct {
		Count int      `json:"count"`
		Paths []string `json:"paths"`
	} `json:"outside"`
	Replies int  `json:"replies"`
	Pending bool `json:"pending"`
	// GitUnavailable: no git on this machine, so every file is listed outside.
	GitUnavailable bool `json:"git_unavailable,omitempty"`
}

// chatCheckouts maps this chat's files (each reply's decided files, newest
// reply first) onto the checkouts Git finds, deepest checkout first. A
// checkout belongs to the chat when one of the chat's files is in it; the
// order is the order the chat last worked in them.
func chatCheckouts(decisions map[string]replyAttribution, replies []chatSnapshotReference, repos []workspaceGitRepo, workspace string) chatCheckoutsResult {
	ordered := append([]chatSnapshotReference(nil), replies...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].End > ordered[j].End })
	byDepth := append([]workspaceGitRepo(nil), repos...)
	sort.SliceStable(byDepth, func(i, j int) bool { return len(byDepth[i].Root) > len(byDepth[j].Root) })
	owner := func(path string) (workspaceGitRepo, string, bool) {
		for _, repo := range byDepth {
			if repo.Root == "" {
				return repo, path, true
			}
			if rest, ok := strings.CutPrefix(path, repo.Root+"/"); ok {
				return repo, rest, true
			}
		}
		return workspaceGitRepo{}, "", false
	}
	var out chatCheckoutsResult
	out.Replies = len(replies)
	index := map[string]int{}
	seen := map[string]bool{}
	for _, ref := range ordered {
		a, ok := decisions[ref.ID]
		if !ok {
			continue
		}
		out.Pending = out.Pending || a.Pending
		for _, path := range a.Mine {
			if seen[path] {
				continue
			}
			seen[path] = true
			repo, rel, found := owner(path)
			if !found {
				out.Outside.Count++
				if len(out.Outside.Paths) < 20 {
					out.Outside.Paths = append(out.Outside.Paths, path)
				}
				continue
			}
			i, known := index[repo.Root]
			if !known {
				branch := repo.Branch
				if branch == "" {
					branch = "No commits yet"
				}
				i = len(out.Checkouts)
				index[repo.Root] = i
				out.Checkouts = append(out.Checkouts, chatCheckout{
					Root: repo.Root, Name: crewPanelName(repo.Root, workspace), Repository: repo.Repository, Branch: branch, Worktree: repo.Worktree,
					NotCommitted: len(repo.Files), Unpushed: repo.Unpushed, Sync: crewPanelSyncState(repo), GitHubRepo: repo.GitHubRepo, Files: []string{},
					Changed: checkoutChanged(repo.Files),
				})
			}
			checkout := &out.Checkouts[i]
			checkout.FilesCount++
			if len(checkout.Files) < chatCheckoutFilesMax {
				checkout.Files = append(checkout.Files, rel)
			}
		}
	}
	if out.Checkouts == nil {
		out.Checkouts = []chatCheckout{}
	}
	if out.Outside.Paths == nil {
		out.Outside.Paths = []string{}
	}
	return out
}

func checkoutChanged(files []workspaceGitFile) []chatCheckoutFile {
	out := make([]chatCheckoutFile, 0, min(len(files), chatCheckoutFilesMax))
	for _, file := range files {
		if len(out) == chatCheckoutFilesMax {
			break
		}
		out = append(out, chatCheckoutFile{Path: file.Path, Status: file.Status})
	}
	return out
}

// serveChatCheckouts answers op=chat_checkouts: the checkouts this chat
// edited in, each with git's not-committed and not-pushed counts. It reads the
// replies' saved decisions (no whole-chat file comparison) and one git status.
func (api *StreamingAPI) serveChatCheckouts(ctx context.Context, w http.ResponseWriter, r *http.Request, store filesnapshots.Store, history chatFileReview, sessionID, prefix string, allow func(string) bool) {
	started := time.Now()
	ids := make([]string, 0, len(history.Replies))
	for _, ref := range history.Replies {
		ids = append(ids, ref.ID)
	}
	decisions := history.replyFileDecisions(ctx, store, ids, allow)
	workspace := requestWorkflowWorkspacePath(r)
	status, _, err := workspaceGitStatusForWorkspace(ctx, r, workspace)
	if err != nil && r.Context().Err() != nil {
		// The screen moved on (a newer read replaced this one): not a Git failure.
		logOnChange("chat_checkouts:"+sessionID, "[CHAT_CHECKOUTS] event=canceled session=%s replies=%d elapsed_ms=%d", sessionID, len(ids), time.Since(started).Milliseconds())
		return
	}
	if err != nil {
		logOnChange("chat_checkouts:"+sessionID, "[CHAT_CHECKOUTS] event=refused session=%s reason=git_status error=%q", sessionID, err.Error())
		externalError(w, http.StatusServiceUnavailable, "git_unavailable", "Could not read Git for this project. Refresh and try again.")
		return
	}
	result := chatCheckouts(decisions, history.Replies, status.Repos, workspace)
	result.GitUnavailable = status.Unavailable
	for i := range result.Outside.Paths {
		result.Outside.Paths[i] = prefix + result.Outside.Paths[i]
	}
	roots := make([]string, 0, len(result.Checkouts))
	for _, checkout := range result.Checkouts {
		roots = append(roots, fmt.Sprintf("%s:%d/%d", checkout.Name, checkout.FilesCount, checkout.NotCommitted))
	}
	// Logged when the answer changes, not on every read.
	logOnChange("chat_checkouts:"+sessionID, "[CHAT_CHECKOUTS] event=listed session=%s replies=%d decided=%d checkouts=%d outside=%d pending=%t git_repos=%d roots=%q",
		sessionID, len(ids), len(decisions), len(result.Checkouts), result.Outside.Count, result.Pending, len(status.Repos), strings.Join(roots, ","))
	if ms := time.Since(started).Milliseconds(); ms >= 1000 {
		logOnChange("chat_checkouts_slow:"+sessionID, "[CHAT_CHECKOUTS] event=slow session=%s replies=%d elapsed_ms=%d", sessionID, len(ids), ms)
	}
	externalJSON(w, result)
}
