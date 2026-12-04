package server

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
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
	// Made marks a worktree a reply in this chat made (#5428); with no files
	// yet it is listed as "made here · no changes yet".
	Made bool `json:"made,omitempty"`
	// BaseState says whether the branch is behind its base or would clash with it (#5627).
	BaseState *chatCheckoutBase `json:"base_state,omitempty"`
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
	// Others names the chat that made each worktree this chat has not edited
	// in (#5378), so the Git panel and Changes say whose it is.
	Others []otherCheckout `json:"others"`
}

// otherCheckout is a worktree this chat has not edited in, with the chat whose
// reply made it: its agent's name, else the reply's message. Only chats the
// viewer may read are named; ThisChat marks one this chat made but has not
// edited in yet.
type otherCheckout struct {
	Root     string `json:"root"`
	Chat     string `json:"chat,omitempty"`
	ThisChat bool   `json:"this_chat,omitempty"`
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
				i = len(out.Checkouts)
				index[repo.Root] = i
				out.Checkouts = append(out.Checkouts, newChatCheckout(repo, workspace))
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
		out = append(out, chatCheckoutFile{Path: file.Path, Status: string(file.Status)})
	}
	return out
}

// serveChatCheckouts answers op=chat_checkouts: the checkouts this chat
// edited in, each with git's not-committed and not-pushed counts. It reads the
// replies' saved decisions (no whole-chat file comparison) and one git status.
// newChatCheckout is a checkout as Git sees it now, before this chat's files
// are added.
func newChatCheckout(repo workspaceGitRepo, workspace string) chatCheckout {
	branch := repo.Branch
	if branch == "" {
		branch = "No commits yet"
	}
	return chatCheckout{
		Root: repo.Root, Name: crewPanelName(repo.Root, workspace), Repository: repo.Repository, Branch: branch, Worktree: repo.Worktree,
		NotCommitted: len(repo.Files), Unpushed: repo.Unpushed, Sync: crewPanelSyncState(repo), GitHubRepo: repo.GitHubRepo, Files: []string{},
		Changed: checkoutChanged(repo.Files),
	}
}

// withMadeCheckouts adds the worktrees a reply in this chat made but has not
// edited in yet, so the chat lists them as its own (#5428).
func withMadeCheckouts(checkouts []chatCheckout, others []otherCheckout, repos []workspaceGitRepo, workspace string) ([]chatCheckout, int) {
	byRoot := map[string]workspaceGitRepo{}
	for _, repo := range repos {
		byRoot[repo.Root] = repo
	}
	listed := map[string]bool{}
	for _, checkout := range checkouts {
		listed[checkout.Root] = true
	}
	made := 0
	for _, other := range others {
		repo, ok := byRoot[other.Root]
		if !other.ThisChat || !ok || listed[other.Root] {
			continue
		}
		checkout := newChatCheckout(repo, workspace)
		checkout.Made = true
		checkouts = append(checkouts, checkout)
		listed[other.Root] = true
		made++
	}
	return checkouts, made
}

func (api *StreamingAPI) serveChatCheckouts(ctx context.Context, w http.ResponseWriter, r *http.Request, store filesnapshots.Store, history chatFileReview, root, sessionID, prefix string, allow func(string) bool) {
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
	result.Others = api.otherCheckouts(r, store, root, sessionID, status.Repos, result.Checkouts)
	var made int
	result.Checkouts, made = withMadeCheckouts(result.Checkouts, result.Others, status.Repos, workspace)
	withCheckoutBaseStates(ctx, r, workspace, sessionID, result.Checkouts, status.Repos)
	for i := range result.Outside.Paths {
		result.Outside.Paths[i] = prefix + result.Outside.Paths[i]
	}
	roots := make([]string, 0, len(result.Checkouts))
	for _, checkout := range result.Checkouts {
		roots = append(roots, fmt.Sprintf("%s:%d/%d", checkout.Name, checkout.FilesCount, checkout.NotCommitted))
	}
	// Logged when the answer changes, not on every read.
	logOnChange("chat_checkouts:"+sessionID, "[CHAT_CHECKOUTS] event=listed session=%s replies=%d decided=%d checkouts=%d made_here=%d outside=%d pending=%t git_repos=%d roots=%q",
		sessionID, len(ids), len(decisions), len(result.Checkouts), made, result.Outside.Count, result.Pending, len(status.Repos), strings.Join(roots, ","))
	if ms := time.Since(started).Milliseconds(); ms >= 1000 {
		logOnChange("chat_checkouts_slow:"+sessionID, "[CHAT_CHECKOUTS] event=slow session=%s replies=%d elapsed_ms=%d", sessionID, len(ids), ms)
	}
	externalJSON(w, result)
}

// otherCheckouts finds, for each worktree outside this chat's list, the saved
// reply that made it (CheckoutMakers.Maker: the reply that found it new, else
// the one reply running when its .git was written) and names that reply's chat
// when the viewer may read it. A worktree made outside any saved reply (by
// hand, by a tool outside AgentWorks), or while several replies ran, is left
// unnamed.
func (api *StreamingAPI) otherCheckouts(r *http.Request, store filesnapshots.Store, root, sessionID string, repos []workspaceGitRepo, mine []chatCheckout) []otherCheckout {
	out := []otherCheckout{}
	own := map[string]bool{}
	for _, checkout := range mine {
		own[checkout.Root] = true
	}
	worktrees := []workspaceGitRepo{}
	for _, repo := range repos {
		if repo.Worktree && !own[repo.Root] {
			worktrees = append(worktrees, repo)
		}
	}
	if len(worktrees) == 0 || api.eventStore == nil {
		return out
	}
	makers, err := store.CheckoutMakers()
	if err != nil {
		logOnChange("chat_checkouts_others:"+sessionID, "[CHAT_CHECKOUTS] event=others_refused session=%s reason=makers_unreadable error=%q", sessionID, err.Error())
		return out
	}
	// how counts each way a maker was found or not (new_repos, time,
	// ambiguous, unknown), for the log.
	maker, how := map[string]string{}, map[string]int{}
	ids := []string{}
	for _, repo := range worktrees {
		id, found := makers.Maker(repo.Root, store.CheckoutMadeAt(repo.Root))
		how[found]++
		if id != "" {
			maker[repo.Root] = id
			ids = append(ids, id)
		}
	}
	refs := map[string]storeevents.Event{}
	if len(ids) > 0 {
		if refs, err = api.eventStore.FileSnapshotReferences(r.Context(), root, ids); err != nil {
			logOnChange("chat_checkouts_others:"+sessionID, "[CHAT_CHECKOUTS] event=others_refused session=%s reason=references_unreadable error=%q", sessionID, err.Error())
			return out
		}
	}
	var names map[string]string
	noChat, unreadable := 0, 0
	for _, repo := range worktrees {
		id := maker[repo.Root]
		if id == "" {
			continue
		}
		event, ok := refs[id]
		if !ok {
			noChat++ // a saved turn with no chat reply (an undo, a scheduled run)
			continue
		}
		if event.SessionID == sessionID {
			out = append(out, otherCheckout{Root: repo.Root, ThisChat: true})
			continue
		}
		if names == nil && projectSourceRef(event).Agent == "" {
			names = projectHistoryAgentNames(r.Context(), GetUserIDFromContext(r.Context()))
		}
		source := api.readableProjectSource(r, root, event, names)
		if source == nil {
			unreadable++
			continue
		}
		out = append(out, otherCheckout{Root: repo.Root, Chat: firstNonEmptyString(source.AgentName, source.Label)})
	}
	logOnChange("chat_checkouts_others:"+sessionID, "[CHAT_CHECKOUTS] event=others session=%s worktrees=%d named=%d by_new_repos=%d by_made_repos=%d by_time=%d ambiguous=%d unknown=%d no_chat=%d unreadable=%d", sessionID, len(worktrees), len(out), how["new_repos"], how["made_repos"], how["time"], how["ambiguous"], how["unknown"], noChat, unreadable)
	return out
}
