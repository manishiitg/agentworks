package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/safegit"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspaceref"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Local git actions for the Files pane: stage, unstage, discard and commit.
// GitHub push/PR delivery uses the explicitly selected project Vault account;
// pull and conflict judgement remain agent requests.
//
// Writing is narrower than reading: the caller must own the tree, or hold the
// editor role or better on the Code (never an admin by role alone). Every
// action runs with the read-only view's hardening plus these: a repo whose
// config defines filters or includes is refused (a clean/smudge filter runs a
// command on add/restore), commits are unsigned and hook-free, and the author
// is the signed-in person.

const (
	workspaceGitWriteTimeout = 30 * time.Second
	workspaceGitMaxActFiles  = 500
	workspaceGitMaxMessage   = 5000
	workspaceGitMaxConfig    = 64 << 10
)

// One action at a time per repo, so the pane's own clicks never race on the
// index lock.
var workspaceGitRepoLocks sync.Map

func workspaceGitLock(dir string) func() {
	value, _ := workspaceGitRepoLocks.LoadOrStore(dir, &sync.Mutex{})
	mu := value.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// workspaceGitWriteAllowed reports whether the caller may change the repo
// tree at canonical ("_users/<owner>/...").
var workspaceGitWriteAllowed = func(ctx context.Context, r *http.Request, claims *UserClaims, canonical string) bool {
	if claims == nil && !IsMultiUserMode() {
		claims = currentProjectCallerClaims(ctx, publicWorkspaceUserID(r))
	}
	if crew, ok := resolveCrewPath(ctx, publicWorkspaceUserID(r), canonical); ok {
		return crewAccessFor(claims, crew) == crewAccessOwner && projectStorageOwner(crew.Root) != ""
	}
	ref := workspaceref.MustParse(canonical)
	if !ref.HasOwner() {
		return false
	}
	caller := sanitizeUserIDForPath(publicWorkspaceUserID(r))
	if caller != "" && ref.Owner() == caller {
		return true
	}
	return false
}

// workspaceGitWriteSafe refuses repos whose own config could run a command
// during add, restore or commit.
func workspaceGitWriteSafe(root, repoDir string) error {
	gitDir, common, ok := safegit.CheckoutInside(root, repoDir)
	if !ok {
		return errors.New("Git data is not available inside this project folder.")
	}
	if _, err := os.Lstat(filepath.Join(gitDir, "config.worktree")); err == nil {
		return errors.New("this repo uses per-worktree config; ask the agent to make this change")
	}
	file, err := os.Open(filepath.Join(common, "config"))
	if err != nil {
		return nil
	}
	defer file.Close()
	raw := make([]byte, workspaceGitMaxConfig)
	n, _ := file.Read(raw)
	config := strings.ToLower(string(raw[:n]))
	for _, marker := range []string{"[filter", "[include", "[includeif"} {
		if strings.Contains(config, marker) {
			return errors.New("this repo's config defines filters or includes; ask the agent to make this change")
		}
	}
	return nil
}

func workspaceGitRunWrite(ctx context.Context, dir string, extraEnv []string, args ...string) (string, error) {
	cmd := workspaceGitCommand(ctx, dir, args...)
	cmd.Env = append(cmd.Env, extraEnv...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	text := out.String()
	if len(text) > 4096 {
		text = text[:4096]
	}
	return strings.TrimSpace(text), err
}

// workspaceGitActionPaths validates the file arguments. A folder entry (as
// status lists an untracked folder) may end in "/".
func workspaceGitActionPaths(raw []string) ([]string, bool) {
	if len(raw) == 0 || len(raw) > workspaceGitMaxActFiles {
		return nil, false
	}
	files := make([]string, 0, len(raw))
	for _, item := range raw {
		item = strings.TrimSuffix(strings.TrimSpace(item), "/")
		clean, ok := workspaceGitRelFile(item)
		if !ok || clean == ".git" || strings.HasPrefix(clean, ".git/") {
			return nil, false
		}
		files = append(files, clean)
	}
	return files, true
}

type workspaceGitActionRequest struct {
	SessionID     string   `json:"session_id,omitempty"`
	Title         string   `json:"title,omitempty"`
	Body          string   `json:"body,omitempty"`
	Base          string   `json:"base,omitempty"`
	ExpectedHead  string   `json:"expected_head,omitempty"`
	WorkspacePath string   `json:"workspace_path"`
	Repo          string   `json:"repo"`
	Op            string   `json:"op"`
	Files         []string `json:"files"`
	All           bool     `json:"all"`
	Message       string   `json:"message"`
	// Branch operations. Remote names a remote-tracking branch to track.
	Branch string `json:"branch"`
	Remote bool   `json:"remote"`
	// Ref names a stash entry ("stash@{0}"); Choice resolves a conflict.
	Ref    string `json:"ref"`
	Choice string `json:"choice"`
	// Repo setup commands on a copy (op=worktree_*): Name is an action's name; ApproveHash approves the shown text.
	Name        string `json:"name,omitempty"`
	ApproveHash string `json:"approve_hash,omitempty"`
	JobID       string `json:"job_id,omitempty"`
	Lines       int    `json:"lines,omitempty"`
	// Version history settings and sync (op=version_history_*).
	AutoSave     *bool  `json:"auto_save,omitempty"`
	Mode         string `json:"mode,omitempty"`
	BackupPaused *bool  `json:"backup_paused,omitempty"`
	Sync         bool   `json:"sync,omitempty"`
}

var (
	workspaceGitBranchRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,99}$`)
	workspaceGitStashRe  = regexp.MustCompile(`^stash@\{[0-9]{1,3}\}$`)
)

// workspaceGitBranchName validates a branch name as git itself would take it,
// and refuses anything that could read as an option.
func workspaceGitBranchName(ctx context.Context, dir, name string) bool {
	if !workspaceGitBranchRe.MatchString(name) || strings.Contains(name, "..") || strings.HasSuffix(name, "/") || strings.HasSuffix(name, ".lock") {
		return false
	}
	_, err := workspaceGitRunWrite(ctx, dir, nil, "check-ref-format", "--branch", name)
	return err == nil
}

// workspaceGitResolveBoth keeps both sides of every conflict block, dropping
// the markers (and any diff3 base section).
func workspaceGitResolveBoth(content string) string {
	var out []string
	inBase := false
	for _, line := range strings.SplitAfter(content, "\n") {
		switch {
		case strings.HasPrefix(line, "<<<<<<< "), strings.HasPrefix(line, ">>>>>>> "), strings.HasPrefix(line, "=======") && strings.TrimRight(line, "\r\n") == "=======":
			inBase = false
		case strings.HasPrefix(line, "||||||| "):
			inBase = true
		default:
			if !inBase {
				out = append(out, line)
			}
		}
	}
	return strings.Join(out, "")
}

// gitIdentity is the commit author: the signed-in person.
func gitIdentity(claims *UserClaims) (name, email string) {
	name, email = "AgentWorks user", "user@agentworks.local"
	if claims == nil {
		return
	}
	if v := strings.TrimSpace(claims.Username); v != "" {
		name = v
	}
	if v := strings.TrimSpace(claims.Email); v != "" {
		email = v
	} else if id := sanitizeUserIDForPath(claims.UserID); id != "" {
		email = id + "@users.agentworks.local"
	}
	return
}

// handleWorkspaceGitAction serves POST /api/workspace-git.
func (api *StreamingAPI) handleWorkspaceGitAction(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var req workspaceGitActionRequest
	logged := &gitActionResponse{ResponseWriter: w, status: 200}
	w = logged
	requestID := newSteerMessageID()
	defer func() {
		// Every person-initiated git write is a decision worth a line (branch
		// switches, discards, stashes and conflict picks were blind before).
		// Worktree and Backup & history ops log their own event lines.
		if req.Op == "" || strings.HasPrefix(req.Op, "worktree_") || strings.HasPrefix(req.Op, "version_history_") {
			return
		}
		sum := sha256.Sum256([]byte(req.WorkspacePath + "\x00" + req.Repo))
		log.Printf("[GIT_ACTION] event=git_write op=%s repo=%s user=%s request=%s files=%d ok=%t reason=http_%d", req.Op, hex.EncodeToString(sum[:6]), GetUserIDFromContext(r.Context()), requestID, len(req.Files), logged.status < 400, logged.status)
	}()
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&req) != nil {
		writeWorkspaceGitJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request"})
		return
	}
	canonical, ok := workspaceGitCanonicalPath(r, req.WorkspacePath)
	if !ok {
		writeWorkspaceGitJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid workspace_path"})
		return
	}
	claims := GetUserFromContext(r.Context())
	if !workspaceGitWriteAllowed(r.Context(), r, claims, canonical) {
		writeWorkspaceGitJSON(w, http.StatusForbidden, map[string]string{"error": "you do not have permission to change files here"})
		return
	}
	if req.Op == "commit" || req.Op == "push" || req.Op == "open_pr" || req.Op == "prepare_pr" || req.Op == "draft_pr" || req.Op == "draft_commit" || req.Op == "delivery_capabilities" || req.Op == "version_history_backup_enable" || req.Op == "version_history_backup_sync" {
		if !workspaceGitDeliveryTokenAllowed(r, canonical) {
			writeWorkspaceGitJSON(w, 403, map[string]string{"error": "This connection cannot draft or publish a whole repository."})
			return
		}
	}
	root := workspaceGitDocsRoot()
	if root == "" {
		writeWorkspaceGitJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "workspace is not available"})
		return
	}
	base, resolved := workspaceGitPhysicalPath(r, canonical)
	if !resolved {
		writeWorkspaceGitJSON(w, 404, map[string]string{"error": "workspace not found"})
		return
	}
	realBase, ok := workspaceGitConfined(base, base)
	if !ok {
		writeWorkspaceGitJSON(w, http.StatusNotFound, map[string]string{"error": "workspace not found"})
		return
	}
	switch req.Op {
	case "worktree_repos", "worktree_approve", "worktree_revoke":
		serveWorktreeRepoAction(w, r, claims, canonical, realBase, req)
		return
	case "worktree_jobs":
		serveWorktreeJobsAction(w, r, claims, canonical, realBase)
		return
	case "version_history_init", "version_history_save", "version_history_restore", "version_history_undo_file", "version_history_settings", "version_history_backup_enable", "version_history_backup_sync":
		serveVersionHistoryAction(w, r, canonical, realBase, req, claims)
		return
	}
	repoDir, status, message := workspaceGitResolveRepo(realBase, req.Repo)
	if status != 0 {
		writeWorkspaceGitJSON(w, status, map[string]string{"error": message})
		return
	}
	if err := workspaceGitWriteSafe(realBase, repoDir); err != nil {
		writeWorkspaceGitJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	if strings.HasPrefix(req.Op, "worktree_") {
		switch req.Op {
		case "worktree_status", "worktree_setup", "worktree_run", "worktree_stop", "worktree_finish", "worktree_logs":
			if req.Op != "worktree_logs" && req.Op != "worktree_status" {
				defer workspaceGitStatusChanged(repoDir)
			}
			serveWorktreeScriptsAction(w, r, claims, canonical, realBase, repoDir, req)
		default:
			writeWorkspaceGitJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown worktree action"})
		}
		return
	}
	defer workspaceGitStatusChanged(repoDir) // the next Changes refresh reads it again, without waiting for the watcher

	r = r.WithContext(context.WithValue(r.Context(), workspaceGitRootKey{}, realBase))
	switch req.Op {
	case "delivery_capabilities", "draft_commit", "prepare_pr", "draft_pr", "push", "open_pr":
		api.workspaceGitDelivery(w, r, canonical, repoDir, req)
		return
	}
	serveWorkspaceGitAction(w, r.WithContext(context.WithValue(r.Context(), workspaceGitRootKey{}, realBase)), canonical, repoDir, req, claims)
}

// Shared action implementation; callers must authorize and select the repository.
func serveWorkspaceGitAction(w http.ResponseWriter, r *http.Request, canonical, repoDir string, req workspaceGitActionRequest, claims *UserClaims) {
	if err := crewroot.CheckSyncWrite(workspaceGitDocsRoot(), repoDir); err != nil {
		writeWorkspaceGitJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	unlock := workspaceGitLock(repoDir)
	defer unlock()
	ctx, cancel := context.WithTimeout(r.Context(), workspaceGitWriteTimeout)
	defer cancel()

	fail := func(code int, text string) {
		writeWorkspaceGitJSON(w, code, map[string]string{"error": text})
	}
	gitFail := func(out string, err error) {
		if out == "" {
			out = "git failed"
		}
		if strings.Contains(out, "index.lock") {
			out = "another git operation is running in this repo; try again in a moment"
		}
		if errors.Is(err, context.DeadlineExceeded) {
			out = "git took too long"
		}
		fail(http.StatusConflict, out)
	}

	switch req.Op {
	case "stage":
		if req.All {
			if out, err := workspaceGitRunWrite(ctx, repoDir, nil, "add", "-A"); err != nil {
				gitFail(out, err)
				return
			}
			break
		}
		files, ok := workspaceGitActionPaths(req.Files)
		if !ok {
			fail(http.StatusBadRequest, "invalid files")
			return
		}
		if out, err := workspaceGitRunWrite(ctx, repoDir, nil, append([]string{"add", "-A", "--"}, files...)...); err != nil {
			gitFail(out, err)
			return
		}
	case "unstage":
		_, headErr := workspaceGitRunWrite(ctx, repoDir, nil, "rev-parse", "--verify", "-q", "HEAD")
		var args []string
		if req.All {
			args = []string{"reset", "-q"}
			if headErr != nil {
				args = []string{"rm", "--cached", "-r", "-q", "--ignore-unmatch", "--", "."}
			}
		} else {
			files, ok := workspaceGitActionPaths(req.Files)
			if !ok {
				fail(http.StatusBadRequest, "invalid files")
				return
			}
			if headErr == nil {
				args = append([]string{"restore", "--staged", "--"}, files...)
			} else {
				args = append([]string{"rm", "--cached", "-r", "-q", "--ignore-unmatch", "--"}, files...)
			}
		}
		if out, err := workspaceGitRunWrite(ctx, repoDir, nil, args...); err != nil {
			gitFail(out, err)
			return
		}
	case "discard":
		files, ok := workspaceGitActionPaths(req.Files)
		if !ok {
			fail(http.StatusBadRequest, "invalid files")
			return
		}
		current, err := workspaceGitStatus(ctx, repoDir)
		if err != nil {
			fail(http.StatusInternalServerError, "git failed")
			return
		}
		byPath := map[string]workspaceGitFile{}
		for _, file := range current.Files {
			byPath[strings.TrimSuffix(file.Path, "/")] = file
		}
		for _, file := range files {
			entry, found := byPath[file]
			switch {
			case !found:
				continue // already clean
			case entry.WorktreeStatus == "conflict":
				fail(http.StatusConflict, "resolve the merge conflict in "+file+" first")
				return
			case entry.WorktreeStatus == "untracked":
				if out, err := workspaceGitRunWrite(ctx, repoDir, nil, "clean", "-f", "-d", "-q", "--", file); err != nil {
					gitFail(out, err)
					return
				}
			case entry.WorktreeStatus == "":
				fail(http.StatusConflict, file+" has only staged changes; unstage it first")
				return
			default:
				if out, err := workspaceGitRunWrite(ctx, repoDir, nil, "restore", "--", file); err != nil {
					gitFail(out, err)
					return
				}
			}
		}
	case "commit":
		text := strings.TrimSpace(req.Message)
		if text == "" || len(text) > workspaceGitMaxMessage {
			fail(http.StatusBadRequest, "write a commit message (up to 5000 characters)")
			return
		}
		// Files given: commit only those (a chat's own files, #5364), leaving
		// everything else, staged or not, as it is. Files already committed are dropped.
		var only []string
		if len(req.Files) > 0 && !req.All {
			files, ok := workspaceGitActionPaths(req.Files)
			if !ok {
				fail(http.StatusBadRequest, "invalid files")
				return
			}
			only = workspaceGitPendingFiles(ctx, repoDir, files)
			log.Printf("[GIT_ACTION] event=commit_only user=%s asked=%d pending=%d", GetUserIDFromContext(r.Context()), len(files), len(only))
			if len(only) == 0 {
				fail(http.StatusBadRequest, "nothing to commit: these files match the latest commit")
				return
			}
			if out, err := workspaceGitRunWrite(ctx, repoDir, nil, append([]string{"add", "-A", "--"}, only...)...); err != nil {
				gitFail(out, err)
				return
			}
		}
		if req.All {
			if out, err := workspaceGitRunWrite(ctx, repoDir, nil, "add", "-A"); err != nil {
				gitFail(out, err)
				return
			}
		}
		// Exit 1 means something is staged.
		check := []string{"diff", "--cached", "--quiet"}
		if len(only) > 0 {
			check = append(append(check, "--"), only...)
		}
		if _, err := workspaceGitRunWrite(ctx, repoDir, nil, check...); err == nil {
			fail(http.StatusBadRequest, "nothing is staged to commit")
			return
		}
		name, email := gitIdentity(claims)
		env := []string{"GIT_AUTHOR_NAME=" + name, "GIT_AUTHOR_EMAIL=" + email, "GIT_COMMITTER_NAME=" + name, "GIT_COMMITTER_EMAIL=" + email}
		args := []string{"commit", "-q", "--no-gpg-sign", "-m", text}
		if len(only) > 0 {
			args = append(append(args, "--only", "--"), only...)
		}
		if out, err := workspaceGitRunWrite(ctx, repoDir, env, args...); err != nil {
			gitFail(out, err)
			return
		}
	case "checkout", "create_branch", "delete_branch":
		if !workspaceGitBranchName(ctx, repoDir, req.Branch) {
			fail(http.StatusBadRequest, "invalid branch name")
			return
		}
		var args []string
		switch req.Op {
		case "checkout":
			args = []string{"switch", req.Branch}
			if req.Remote {
				args = []string{"switch", "--track", req.Branch}
			}
		case "create_branch":
			args = []string{"switch", "-c", req.Branch}
		default:
			current, _ := workspaceGitStatus(ctx, repoDir)
			if current.Branch == req.Branch {
				fail(http.StatusConflict, "cannot delete the branch you are on")
				return
			}
			args = []string{"branch", "-d", req.Branch}
		}
		if out, err := workspaceGitRunWrite(ctx, repoDir, nil, args...); err != nil {
			gitFail(out, err)
			return
		}
	case "stash", "stash_apply", "stash_pop", "stash_drop":
		name, email := gitIdentity(claims)
		env := []string{"GIT_AUTHOR_NAME=" + name, "GIT_AUTHOR_EMAIL=" + email, "GIT_COMMITTER_NAME=" + name, "GIT_COMMITTER_EMAIL=" + email}
		var args []string
		if req.Op == "stash" {
			args = []string{"stash", "push", "--include-untracked"}
			if text := strings.TrimSpace(req.Message); text != "" {
				if len(text) > 200 {
					fail(http.StatusBadRequest, "keep the stash message under 200 characters")
					return
				}
				args = append(args, "-m", text)
			}
		} else {
			if !workspaceGitStashRe.MatchString(req.Ref) {
				fail(http.StatusBadRequest, "invalid stash")
				return
			}
			args = []string{"stash", strings.TrimPrefix(req.Op, "stash_"), req.Ref}
		}
		if out, err := workspaceGitRunWrite(ctx, repoDir, env, args...); err != nil {
			gitFail(out, err)
			return
		}
	case "resolve":
		files, ok := workspaceGitActionPaths(req.Files)
		if !ok || len(files) != 1 {
			fail(http.StatusBadRequest, "name one file to resolve")
			return
		}
		file := files[0]
		current, err := workspaceGitStatus(ctx, repoDir)
		if err != nil {
			fail(http.StatusInternalServerError, "git failed")
			return
		}
		conflicted := false
		for _, entry := range current.Files {
			if entry.Path == file && entry.WorktreeStatus == "conflict" {
				conflicted = true
			}
		}
		if !conflicted {
			fail(http.StatusConflict, file+" has no merge conflict")
			return
		}
		switch req.Choice {
		case "ours", "theirs":
			if out, err := workspaceGitRunWrite(ctx, repoDir, nil, "checkout", "--"+req.Choice, "--", file); err != nil {
				gitFail(out, err)
				return
			}
		case "both":
			target := filepath.Join(repoDir, filepath.FromSlash(file))
			// A symlinked folder on the way could point outside the repo.
			if _, inside := workspaceGitConfined(repoDir, filepath.Dir(target)); !inside {
				fail(http.StatusConflict, "this file cannot be resolved here; ask the agent")
				return
			}
			info, err := os.Lstat(target)
			if err != nil || !info.Mode().IsRegular() || info.Size() > 2<<20 {
				fail(http.StatusConflict, "this file cannot be resolved here; ask the agent")
				return
			}
			raw, err := os.ReadFile(target)
			if err != nil {
				fail(http.StatusConflict, "could not read "+file)
				return
			}
			if err := os.WriteFile(target, []byte(workspaceGitResolveBoth(string(raw))), info.Mode().Perm()); err != nil {
				fail(http.StatusConflict, "could not write "+file)
				return
			}
		default:
			fail(http.StatusBadRequest, "choice must be ours, theirs or both")
			return
		}
		if out, err := workspaceGitRunWrite(ctx, repoDir, nil, "add", "--", file); err != nil {
			gitFail(out, err)
			return
		}
	default:
		fail(http.StatusBadRequest, "unknown op")
		return
	}

	// Git index/tree writes do not pass through the file-mutation hooks.
	markCrewPanelChangesDirty(canonical)
	publishCrewPanelPathChanged(canonical)
	repo, err := workspaceGitStatus(ctx, repoDir)
	if err != nil {
		writeWorkspaceGitJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	repo.Root = req.Repo
	writeWorkspaceGitJSON(w, http.StatusOK, map[string]any{"ok": true, "repo": repo})
}

// Ordinary JSON responses only; no stream or upgraded connection is wrapped.
type gitActionResponse struct {
	http.ResponseWriter
	status int
}

func (w *gitActionResponse) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}
func (w *gitActionResponse) Write(body []byte) (int, error) { return w.ResponseWriter.Write(body) }

// workspaceGitPendingFiles keeps the given files that Git still lists as
// changed (an untracked folder entry covers the files inside it), so a
// commit limited to them never names a path Git no longer knows.
func workspaceGitPendingFiles(ctx context.Context, repoDir string, files []string) []string {
	current, err := workspaceGitStatus(ctx, repoDir)
	if err != nil {
		return nil
	}
	changed, folders := map[string]bool{}, []string{}
	for _, file := range current.Files {
		if strings.HasSuffix(file.Path, "/") {
			folders = append(folders, file.Path)
			continue
		}
		changed[file.Path] = true
	}
	out := []string{}
	seen := map[string]bool{}
	for _, file := range files {
		pending := changed[file]
		for _, folder := range folders {
			pending = pending || strings.HasPrefix(file+"/", folder)
		}
		if pending && !seen[file] {
			seen[file] = true
			out = append(out, file)
		}
	}
	return out
}
