package server

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// The chat's checkouts say whether their branch is behind its base or would
// clash with it (#5627, approved branch-status-badge-mockup): "4 behind main",
// "conflicts with main", or a merge/rebase left half done. Git answers from
// what was last fetched; nothing here downloads, so a read stays fast, and the
// fetch time goes with it so the screen can say how fresh it is.

// chatCheckoutBase is one checkout's state against its base branch.
type chatCheckoutBase = apicontract.CheckoutBaseState

const chatCheckoutBaseMax = 8
const chatCheckoutConflictFilesMax = 50

type chatCheckoutBaseKey struct{ dir, head, base string }

// merge-tree's answer only changes when either commit moves.
var chatCheckoutMergeCache sync.Map // chatCheckoutBaseKey -> []string (nil: merges cleanly)

// withCheckoutBaseStates fills BaseState in parallel for up to
// chatCheckoutBaseMax checkouts and returns (wallMS, serialSumMS).
func withCheckoutBaseStates(ctx context.Context, r *http.Request, workspace, sessionID string, checkouts []chatCheckout, repos []workspaceGitRepo) (int64, int64) {
	started := time.Now()
	base, ok := workspaceGitPhysicalPath(r, workspace)
	if !ok {
		return 0, 0
	}
	realBase, ok := workspaceGitConfined(base, base)
	if !ok {
		return 0, 0
	}
	return withCheckoutBaseStatesInRoot(ctx, realBase, sessionID, checkouts, repos, started)
}

func withCheckoutBaseStatesInRoot(ctx context.Context, realBase, sessionID string, checkouts []chatCheckout, repos []workspaceGitRepo, started time.Time) (int64, int64) {
	limit := min(len(checkouts), chatCheckoutBaseMax)
	if limit == 0 {
		return 0, 0
	}
	byRoot := make(map[string]workspaceGitRepo, len(repos))
	for _, repo := range repos {
		byRoot[repo.Root] = repo
	}
	gitCtx, cancel := context.WithTimeout(context.WithValue(ctx, workspaceGitRootKey{}, realBase), workspaceGitTimeout)
	defer cancel()

	type baseResult struct {
		checked bool
		state   *chatCheckoutBase
		reason  string
		ms      int64
	}
	results := make([]baseResult, limit)
	type job struct {
		idx  int
		dir  string
		repo workspaceGitRepo
	}
	jobs := make([]job, 0, limit)
	for i := 0; i < limit; i++ {
		repo, ok := byRoot[checkouts[i].Root]
		if !ok {
			continue
		}
		dir, ok := workspaceGitConfined(realBase, filepath.Join(realBase, filepath.FromSlash(checkouts[i].Root)))
		if !ok {
			continue
		}
		jobs = append(jobs, job{idx: i, dir: dir, repo: repo})
	}
	if len(jobs) == 1 {
		j := jobs[0]
		t0 := time.Now()
		state, reason := checkoutBaseState(gitCtx, j.dir, j.repo)
		results[j.idx] = baseResult{checked: true, state: state, reason: reason, ms: time.Since(t0).Milliseconds()}
	} else if len(jobs) > 1 {
		var wg sync.WaitGroup
		wg.Add(len(jobs))
		for _, j := range jobs {
			go func(j job) {
				defer wg.Done()
				if gitCtx.Err() != nil {
					return
				}
				t0 := time.Now()
				state, reason := checkoutBaseState(gitCtx, j.dir, j.repo)
				results[j.idx] = baseResult{checked: true, state: state, reason: reason, ms: time.Since(t0).Milliseconds()}
			}(j)
		}
		wg.Wait()
	}

	var sumMS int64
	for i := 0; i < limit; i++ {
		res := results[i]
		if !res.checked {
			continue
		}
		sumMS += res.ms
		checkouts[i].BaseState = res.state
		key := "chat_checkouts_base:" + sessionID + ":" + checkouts[i].Root
		if res.state == nil {
			logOnChange(key, "[CHAT_CHECKOUTS] event=base_state session=%s root=%q shown=none reason=%s", sessionID, checkouts[i].Root, res.reason)
			continue
		}
		logOnChange(key, "[CHAT_CHECKOUTS] event=base_state session=%s root=%q base=%s behind=%d ahead=%d conflict=%s conflict_files=%d fetched_at=%d reason=%s",
			sessionID, checkouts[i].Root, res.state.Base, res.state.Behind, res.state.Ahead, res.state.Conflict, len(res.state.ConflictFiles), res.state.FetchedAt, res.reason)
	}
	return time.Since(started).Milliseconds(), sumMS
}

// checkoutBaseState decides one checkout's badge, with the reason for the log.
func checkoutBaseState(ctx context.Context, dir string, repo workspaceGitRepo) (*chatCheckoutBase, string) {
	if inProgress := checkoutOperationInProgress(ctx, dir); inProgress != "" {
		state := &chatCheckoutBase{Conflict: inProgress, ConflictFiles: unmergedFiles(repo.Files), FetchedAt: repo.FetchedAt}
		state.Base, _ = workspaceGitDefaultBase(ctx, dir, repo.Branch, nil)
		return state, "in_progress"
	}
	if repo.Detached || repo.Branch == "" || repo.oid == "" {
		return nil, "no_branch"
	}
	baseRef, baseSHA := workspaceGitDefaultBase(ctx, dir, repo.Branch, nil)
	if baseRef == "" {
		if repo.Branch == "main" || repo.Branch == "master" {
			// No remote: the default-base search skips the branch itself, so main finds nothing.
			return nil, "on_base"
		}
		return nil, "no_base"
	}
	if strings.TrimPrefix(baseRef, "origin/") == repo.Branch {
		// The checkout is on the base branch itself; its own push state already says how it stands.
		return nil, "on_base"
	}
	counts, ok := workspaceGitOutput(ctx, dir, "rev-list", "--left-right", "--count", repo.oid+"..."+baseSHA)
	if !ok {
		return nil, "count_failed"
	}
	fields := strings.Fields(counts)
	if len(fields) != 2 {
		return nil, "count_failed"
	}
	ahead, _ := strconv.Atoi(fields[0])
	behind, _ := strconv.Atoi(fields[1])
	state := &chatCheckoutBase{Base: baseRef, Ahead: ahead, Behind: behind, FetchedAt: repo.FetchedAt}
	if behind == 0 {
		return state, "up_to_date"
	}
	if ahead == 0 {
		// Nothing of its own on top: bringing the base in is a fast-forward and cannot clash.
		return state, "behind_fast_forward"
	}
	files, reason := checkoutMergeConflicts(ctx, dir, repo.oid, baseSHA)
	if len(files) > 0 {
		state.Conflict = "would_conflict"
		state.ConflictFiles = files
	}
	return state, reason
}

// checkoutMergeConflicts asks git, without touching the checkout, which files
// merging base into head would clash on (git 2.38+ merge-tree --write-tree).
func checkoutMergeConflicts(ctx context.Context, dir, head, base string) ([]string, string) {
	key := chatCheckoutBaseKey{dir, head, base}
	if cached, ok := chatCheckoutMergeCache.Load(key); ok {
		files, _ := cached.([]string)
		return files, "merge_checked_cached"
	}
	out, err := workspaceGitCommand(ctx, dir, "merge-tree", "--write-tree", "--name-only", "--no-messages", head, base).Output()
	var exit *exec.ExitError
	switch {
	case err == nil:
		chatCheckoutMergeCache.Store(key, []string(nil))
		return nil, "merge_checked"
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		files := []string{}
		for _, line := range lines[1:] { // the first line is the merged tree
			if line = strings.TrimSpace(line); line != "" && len(files) < chatCheckoutConflictFilesMax {
				files = append(files, line)
			}
		}
		chatCheckoutMergeCache.Store(key, files)
		return files, "merge_checked"
	case ctx.Err() != nil:
		return nil, "merge_timeout"
	default:
		// Older git has no merge-tree --write-tree: show "behind" without the conflict check.
		return nil, "merge_check_unavailable"
	}
}

// checkoutOperationInProgress names a merge, rebase or cherry-pick left half done in the checkout.
func checkoutOperationInProgress(ctx context.Context, dir string) string {
	gitDir, ok := workspaceGitOutput(ctx, dir, "rev-parse", "--absolute-git-dir")
	if !ok || gitDir == "" {
		return ""
	}
	exists := func(name string) bool { _, err := os.Stat(filepath.Join(gitDir, name)); return err == nil }
	switch {
	case exists("rebase-merge") || exists("rebase-apply"):
		return "rebase"
	case exists("MERGE_HEAD"):
		return "merge"
	case exists("CHERRY_PICK_HEAD"):
		return "cherry_pick"
	}
	return ""
}

func unmergedFiles(files []workspaceGitFile) []string {
	out := []string{}
	for _, file := range files {
		if file.Status == "conflict" && len(out) < chatCheckoutConflictFilesMax {
			out = append(out, file.Path)
		}
	}
	return out
}
