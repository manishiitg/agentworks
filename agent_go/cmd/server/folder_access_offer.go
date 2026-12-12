package server

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workflowtypes"
	unifiedevents "github.com/manishiitg/mcpagent/events"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// A coding-app chat on a person's own Mac runs under Seatbelt: the home folder
// is open, AgentWorks' own data is closed, and the person's folder grants
// reopen parts of it (cli_landlock.go). When a command in the chat fails with
// "Operation not permitted" on a closed git repository, the chat offers to
// allow it right there (#5608): the card adds the same per-person folder grant
// Settings → Folders does, and it applies from the next message, when the
// coding app relaunches with the new grant.

const folderAccessOfferType = "folder_access_offer"

// folderAccessLaunch is what a chat's current Seatbelt launch allows, kept to
// decide whether a refused path is one a grant would reopen.
type folderAccessLaunch struct {
	protected []string
	open      []string
	blocked   []string
}

var folderAccess = struct {
	sync.Mutex
	launches map[string]folderAccessLaunch
	pending  map[string]string
	offered  map[string]bool
}{launches: map[string]folderAccessLaunch{}, pending: map[string]string{}, offered: map[string]bool{}}

const folderAccessPendingMax = 4096

// noteFolderAccessLaunch records the Seatbelt policy a chat now runs under.
func noteFolderAccessLaunch(sessionID string, policy *llmtypes.CLISecurityPolicy) {
	if sessionID == "" || policy == nil {
		return
	}
	launch := folderAccessLaunch{protected: append([]string(nil), policy.ProtectedRoots...)}
	for _, list := range [][]string{policy.WorkspaceReadPaths, policy.WorkspaceWritePaths, policy.HostReadPaths, policy.HostWritePaths} {
		launch.open = append(launch.open, list...)
	}
	if policy.PrivateHome != "" {
		launch.open = append(launch.open, policy.PrivateHome)
	}
	launch.blocked = append(append([]string(nil), policy.BlockedPaths...), policy.BlockedWritePaths...)
	folderAccess.Lock()
	folderAccess.launches[sessionID] = launch
	folderAccess.Unlock()
}

// folderAccessPathPattern finds absolute and home-relative paths in a command
// or its output. Quotes, colons and commas end a path.
var folderAccessPathPattern = regexp.MustCompile(`(?:~|/)[^\s'"` + "`" + `:,;()<>|&]*`)

func folderAccessDenied(text string) bool {
	return strings.Contains(strings.ToLower(text), "operation not permitted")
}

// observeFolderAccessRefusal pairs a tool call's arguments with its result and,
// when a personal Linux Landlock sandbox refused a closed git repository, adds the card to the chat.
// Personal macOS no longer runs a Seatbelt sandbox (#7327, #7526).
func (api *StreamingAPI) observeFolderAccessRefusal(sessionID string, event storeevents.Event) {
	if event.Data == nil || !cliPersonalLinux() {
		return
	}
	call, ok := unifiedevents.ToolCallRecordFromEvent(event.Data.Data)
	if !ok || call.ToolCallID == "" {
		return
	}
	key := sessionID + "\x00" + call.ToolCallID
	if call.Status == "running" {
		folderAccess.Lock()
		if _, known := folderAccess.launches[sessionID]; known {
			if len(folderAccess.pending) >= folderAccessPendingMax {
				folderAccess.pending = map[string]string{}
			}
			folderAccess.pending[key] = call.Arguments
		}
		folderAccess.Unlock()
		return
	}
	folderAccess.Lock()
	args := folderAccess.pending[key]
	delete(folderAccess.pending, key)
	launch, known := folderAccess.launches[sessionID]
	folderAccess.Unlock()
	output := call.Result + "\n" + call.Error
	if !known || !folderAccessDenied(output) {
		return
	}
	home, _ := os.UserHomeDir()
	offer, reason := decideFolderAccessOffer(launch, folderAccessPaths(args+"\n"+output, home))
	if offer == nil {
		log.Printf("[FOLDER_GRANT] event=not_offered session=%s tool=%s call=%s reason=%s", sessionID, call.ToolName, call.ToolCallID, reason)
		return
	}
	dedupe := sessionID + "\x00" + offer.Kind + "\x00" + offer.Suggested
	folderAccess.Lock()
	seen := folderAccess.offered[dedupe]
	folderAccess.offered[dedupe] = true
	folderAccess.Unlock()
	if seen {
		log.Printf("[FOLDER_GRANT] event=not_offered session=%s tool=%s call=%s reason=already_offered kind=%s", sessionID, call.ToolName, call.ToolCallID, offer.Kind)
		return
	}
	if api.eventStore == nil {
		return
	}
	data := map[string]interface{}{
		"kind": offer.Kind, "blocked_path": offer.Blocked, "suggested_path": offer.Suggested,
		"repository_path": offer.Repository, "worktree": offer.Worktree, "reason": offer.Reason,
		"tool_call_id": call.ToolCallID, "tool_name": call.ToolName,
	}
	if offer.WorktreePath != "" {
		data["worktree_path"] = offer.WorktreePath
	}
	executionID := event.ExecutionID
	if executionID == "" {
		executionID = "main:" + sessionID
	}
	agentEvent := unifiedevents.NewAgentEvent(storeevents.NewGenericEventData(folderAccessOfferType, data))
	agentEvent.SessionID = sessionID
	api.eventStore.AddEvent(sessionID, storeevents.Event{
		ID: fmt.Sprintf("folder-access:%d", time.Now().UnixNano()), Type: folderAccessOfferType, Timestamp: time.Now(), SessionID: sessionID,
		ExecutionID: executionID, ExecutionKind: "main_agent", TerminalOwnerID: "main:" + sessionID, Data: agentEvent,
	})
	log.Printf("[FOLDER_GRANT] event=offered session=%s tool=%s call=%s kind=%s reason=%s worktree=%t suggested=%q blocked=%q", sessionID, call.ToolName, call.ToolCallID, offer.Kind, offer.Reason, offer.Worktree, offer.Suggested, offer.Blocked)
}

// folderAccessPaths lists the distinct absolute paths named in text, with ~ expanded.
func folderAccessPaths(text, home string) []string {
	seen := map[string]bool{}
	var out []string
	for _, match := range folderAccessPathPattern.FindAllString(text, -1) {
		match = strings.TrimRight(match, ".")
		if strings.HasPrefix(match, "~") {
			if home == "" || (match != "~" && !strings.HasPrefix(match, "~/")) {
				continue
			}
			match = filepath.Join(home, strings.TrimPrefix(match, "~"))
		}
		clean := filepath.Clean(match)
		if clean == "/" || seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
	}
	return out
}

type folderAccessOffer struct {
	Kind         string // "offer": a grant would reopen it; "protected": it can't be opened
	Blocked      string
	Suggested    string
	Repository   string
	WorktreePath string
	Worktree     bool
	Reason       string
}

// decideFolderAccessOffer is the server's decision for one refused tool call:
// the first named path the launch keeps closed decides. A path outside the
// closed roots was refused by macOS itself (privacy settings or file
// permissions), which no grant changes, so nothing is offered.
func decideFolderAccessOffer(launch folderAccessLaunch, paths []string) (*folderAccessOffer, string) {
	reason := "no_closed_path"
	for _, path := range paths {
		root := folderAccessUnder(path, launch.protected)
		if root == "" {
			reason = "not_sandbox"
			continue
		}
		if folderAccessUnder(path, launch.open) != "" && folderAccessUnder(path, launch.blocked) == "" {
			reason = "already_open"
			continue
		}
		if folderAccessUnder(path, launch.blocked) != "" || workflowtypes.InternalAttachmentPath(path) {
			return &folderAccessOffer{Kind: "protected", Blocked: path, Suggested: root, Reason: "agentworks_data"}, ""
		}
		checkout, repository, worktree := folderAccessRepository(path, root)
		if checkout == "" {
			return &folderAccessOffer{Kind: "protected", Blocked: path, Suggested: root, Reason: "not_a_repository"}, ""
		}
		if worktree && folderAccessUnder(repository, launch.protected) == "" {
			// The worktree's main repository is already open: only the worktree is closed.
			worktree, repository = false, checkout
		}
		if checkout == root || repository == root || workflowtypes.InternalAttachmentPath(repository) {
			return &folderAccessOffer{Kind: "protected", Blocked: path, Suggested: root, Reason: "agentworks_data"}, ""
		}
		offer := &folderAccessOffer{Kind: "offer", Blocked: path, Suggested: repository, Repository: repository, Worktree: worktree, Reason: "closed_repository"}
		if worktree {
			offer.WorktreePath = checkout
		}
		return offer, ""
	}
	return nil, reason
}

// folderAccessUnder returns the entry of roots that holds path, or "".
func folderAccessUnder(path string, roots []string) string {
	for _, root := range roots {
		root = filepath.Clean(strings.TrimSpace(root))
		if root == "" || root == "." || !filepath.IsAbs(root) {
			continue
		}
		if path == root || strings.HasPrefix(path, root+string(filepath.Separator)) {
			return root
		}
		if resolved, err := filepath.EvalSymlinks(root); err == nil && resolved != root && (path == resolved || strings.HasPrefix(path, resolved+string(filepath.Separator))) {
			return root
		}
	}
	return ""
}

// folderAccessRepository finds the git checkout holding path, searching no
// higher than stop. For a linked worktree it also names the main repository,
// whose .git a commit in the worktree writes to.
func folderAccessRepository(path, stop string) (checkout, repository string, worktree bool) {
	dir := path
	for {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir || len(parent) < len(stop) {
			return "", "", false
		}
		dir = parent
	}
	for {
		gitPath := filepath.Join(dir, ".git")
		if info, err := os.Lstat(gitPath); err == nil {
			if info.IsDir() {
				return dir, dir, false
			}
			if main := folderAccessWorktreeMain(gitPath); main != "" {
				return dir, main, true
			}
			return dir, dir, false
		}
		if dir == stop {
			return "", "", false
		}
		parent := filepath.Dir(dir)
		if parent == dir || len(parent) < len(stop) {
			return "", "", false
		}
		dir = parent
	}
}

// folderAccessWorktreeMain reads a worktree's ".git" file ("gitdir: <main>/.git/worktrees/<name>").
func folderAccessWorktreeMain(gitFile string) string {
	raw, err := os.ReadFile(gitFile)
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(string(raw))
	if !strings.HasPrefix(line, "gitdir:") {
		return ""
	}
	gitdir := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(filepath.Dir(gitFile), gitdir)
	}
	gitdir = filepath.Clean(gitdir)
	marker := string(filepath.Separator) + ".git" + string(filepath.Separator) + "worktrees" + string(filepath.Separator)
	if i := strings.LastIndex(gitdir, marker); i > 0 {
		return gitdir[:i]
	}
	return ""
}
