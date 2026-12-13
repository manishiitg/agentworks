package server

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/filesnapshots"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// chatCheckoutFilesMax bounds the chat's file names listed per checkout.
const chatCheckoutFilesMax = 500

// chatCheckout is one repository or worktree this chat has edited in, with
// what Git says about it now (owner, 2 Dec: git-first Changes). The chat owns
// the checkout; Git decides what is not committed and what is not pushed.
type chatCheckout = apicontract.ChatCheckout
type chatCheckoutFile = apicontract.ChatCheckoutFile
type chatCheckoutsResult = apicontract.ChatCheckoutsResult

// otherCheckout is a worktree this chat has not edited in, with the chat whose
// reply made it: its agent's name, else the reply's message. Only chats the
// viewer may read are named; ThisChat marks one this chat made but has not
// edited in yet.
type otherCheckout = apicontract.OtherCheckout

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

// chatCheckoutsTouchedRoots collects the exact repo roots this chat edited or
// created (via ThisChat worktrees) so git status runs only for those repos (#6836).
func chatCheckoutsTouchedRoots(prelim []chatCheckout, others []otherCheckout) map[string]bool {
	want := make(map[string]bool, len(prelim))
	for _, checkout := range prelim {
		want[checkout.Root] = true
	}
	for _, other := range others {
		if other.ThisChat {
			want[other.Root] = true
		}
	}
	return want
}

func (api *StreamingAPI) serveChatCheckouts(ctx context.Context, w http.ResponseWriter, r *http.Request, store filesnapshots.Store, history chatFileReview, root, sessionID, prefix string, allow func(string) bool) {
	started := time.Now()
	ids := make([]string, 0, len(history.Replies))
	for _, ref := range history.Replies {
		ids = append(ids, ref.ID)
	}
	workspace := requestWorkflowWorkspacePath(r)
	var (
		decisions   map[string]replyAttribution
		decisionsMS int64
		realBase    string
		stubs       []workspaceGitRepo
		dirsByRoot  map[string]string
		unavailable bool
		discoverErr error
	)
	var initWG sync.WaitGroup
	initWG.Add(2)
	go func() {
		defer initWG.Done()
		t0 := time.Now()
		decisions = history.replyFileDecisions(ctx, store, ids, allow)
		decisionsMS = time.Since(t0).Milliseconds()
	}()
	go func() {
		defer initWG.Done()
		realBase, stubs, dirsByRoot, unavailable, _, _, discoverErr = workspaceGitDiscoverCheckouts(r, workspace)
	}()
	initWG.Wait()
	if discoverErr != nil {
		logOnChange("chat_checkouts:"+sessionID, "[CHAT_CHECKOUTS] event=refused session=%s reason=git_status error=%q", sessionID, discoverErr.Error())
		externalError(w, http.StatusServiceUnavailable, "git_unavailable", "Could not read Git for this project. Refresh and try again.")
		return
	}

	// Match reply decisions against lightweight repo stubs before invoking git status.
	prelim := chatCheckouts(decisions, history.Replies, stubs, workspace)
	othersStart := time.Now()
	others := api.otherCheckouts(r, store, root, sessionID, stubs, prelim.Checkouts)
	othersMS := time.Since(othersStart).Milliseconds()
	wantRoots := chatCheckoutsTouchedRoots(prelim.Checkouts, others)

	var (
		result    chatCheckoutsResult
		made      int
		gitMS     int64
		gitRead   int64
		gitReused int64
		baseMS    int64
		baseSumMS int64
	)
	gitSkipped := max(0, len(stubs)-len(wantRoots))
	if len(wantRoots) == 0 || unavailable {
		// #6836: this chat touched or made zero git checkouts — skip git status completely.
		result = prelim
		result.GitUnavailable = unavailable
		result.Others = others
	} else {
		tGit := time.Now()
		scopedRepos, readCnt, reusedCnt, gitErr := workspaceGitStatusForRoots(ctx, realBase, stubs, dirsByRoot, wantRoots)
		gitMS = time.Since(tGit).Milliseconds()
		gitRead = readCnt
		gitReused = reusedCnt
		if gitErr != nil && r.Context().Err() != nil {
			// The screen moved on (a newer read replaced this one): not a Git failure.
			logOnChange("chat_checkouts:"+sessionID, "[CHAT_CHECKOUTS] event=canceled session=%s replies=%d elapsed_ms=%d", sessionID, len(ids), time.Since(started).Milliseconds())
			return
		}
		if gitErr != nil {
			logOnChange("chat_checkouts:"+sessionID, "[CHAT_CHECKOUTS] event=refused session=%s reason=git_status error=%q", sessionID, gitErr.Error())
			externalError(w, http.StatusServiceUnavailable, "git_unavailable", "Could not read Git for this project. Refresh and try again.")
			return
		}
		result = chatCheckouts(decisions, history.Replies, scopedRepos, workspace)
		result.GitUnavailable = unavailable
		result.Others = others
		result.Checkouts, made = withMadeCheckouts(result.Checkouts, result.Others, scopedRepos, workspace)
		baseMS, baseSumMS = withCheckoutBaseStates(ctx, r, workspace, sessionID, result.Checkouts, scopedRepos)
	}
	for i := range result.Outside.Paths {
		result.Outside.Paths[i] = prefix + result.Outside.Paths[i]
	}
	roots := make([]string, 0, len(result.Checkouts))
	for _, checkout := range result.Checkouts {
		roots = append(roots, fmt.Sprintf("%s:%d/%d", checkout.Name, checkout.FilesCount, checkout.NotCommitted))
	}
	// Logged when the answer changes, not on every read.
	logOnChange("chat_checkouts:"+sessionID, "[CHAT_CHECKOUTS] event=listed session=%s replies=%d decided=%d checkouts=%d made_here=%d outside=%d pending=%t git_repos=%d git_scoped=%d git_skipped=%d git_read=%d git_reused=%d roots=%q",
		sessionID, len(ids), len(decisions), len(result.Checkouts), made, result.Outside.Count, result.Pending, len(stubs), len(wantRoots), gitSkipped, gitRead, gitReused, strings.Join(roots, ","))
	if ms := time.Since(started).Milliseconds(); ms >= 200 {
		logOnChange("chat_checkouts_slow:"+sessionID, "[CHAT_CHECKOUTS] event=slow session=%s replies=%d checkouts=%d elapsed_ms=%d git_ms=%d git_scoped=%d git_skipped=%d git_read=%d git_reused=%d decisions_ms=%d others_ms=%d base_ms=%d base_sum_ms=%d",
			sessionID, len(ids), len(result.Checkouts), ms, gitMS, len(wantRoots), gitSkipped, gitRead, gitReused, decisionsMS, othersMS, baseMS, baseSumMS)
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
	authOK := map[string]bool{}
	noChat, unreadable, userMsgQueries := 0, 0, 0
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
		ref := projectSourceRef(event)
		if ref.Workspace != root || ref.End <= ref.Start {
			unreadable++
			continue
		}
		allowed, checked := authOK[event.SessionID]
		if !checked {
			status, _ := api.authorizeDurableChatRead(r, event.SessionID, root)
			allowed = status == 0
			authOK[event.SessionID] = allowed
		}
		if !allowed {
			unreadable++
			continue
		}
		if names == nil && ref.Agent == "" {
			names = projectHistoryAgentNames(r.Context(), GetUserIDFromContext(r.Context()))
		}
		chat := firstNonEmptyString(ref.Agent, names[event.SessionID])
		if chat == "" {
			label := ref.Label
			if label == "" {
				userMsgQueries++
				if message, err := api.eventStore.ChatUserMessageBetween(r.Context(), event.SessionID, ref.Start, ref.End); err == nil {
					label = savedChatUserText(message.Text)
				}
			}
			text := []rune(strings.Join(strings.Fields(label), " "))
			if len(text) > 80 {
				text = append(text[:79], '…')
			}
			chat = string(text)
		}
		if chat == "" {
			unreadable++
			continue
		}
		out = append(out, otherCheckout{Root: repo.Root, Chat: chat})
	}
	logOnChange("chat_checkouts_others:"+sessionID, "[CHAT_CHECKOUTS] event=others session=%s worktrees=%d named=%d by_new_repos=%d by_made_repos=%d by_time=%d ambiguous=%d unknown=%d no_chat=%d unreadable=%d user_msg_queries=%d", sessionID, len(worktrees), len(out), how["new_repos"], how["made_repos"], how["time"], how["ambiguous"], how["unknown"], noChat, unreadable, userMsgQueries)
	return out
}
