package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/safegit"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspaceref"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/singleflight"
)

// Read-only git view for the Files pane (VS Code style): which repos a
// workspace folder holds, their branch and changed files, a file's diff and
// its history. Nothing here writes; commits, pulls and pushes go through the
// agent.
//
// Access is the file-read check on workspace_path (owner, or anyone a Code is
// shared with). git runs on the server against the Code's own folder, so a
// repo is untrusted input: hooks, fsmonitor, external diff and textconv are
// off, global/system config is ignored, the index lock is not taken, and every
// path is confined to the workspace before and after symlink resolution.

const (
	workspaceGitTimeout      = 10 * time.Second
	workspaceGitMaxFiles     = 5000
	workspaceGitMaxDiffBytes = 1 << 20
	workspaceGitMaxCommits   = 30
	// A Crew folder can hold dozens of agent worktrees (one project had 45);
	// checking only the first 20 in name order hid every changed one after them.
	workspaceGitMaxRepos    = 100
	workspaceGitSearchDepth = 3
	workspaceGitMaxScan     = 400
)

var workspaceGitCommitRe = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
var workspaceGitHubPathRe = regexp.MustCompile(`^/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// Folders never searched for nested repos (dependency and build output).
var workspaceGitSkipDirs = map[string]bool{
	"node_modules": true, ".venv": true, "venv": true, "vendor": true, "dist": true,
	"build": true, ".next": true, "target": true, "__pycache__": true, ".cache": true,
}

type workspaceGitFile = apicontract.GitChangedFile

type workspaceGitRepo struct {
	// Root is the repo folder relative to the requested workspace_path ("" for
	// the workspace itself).
	Root     string `json:"root"`
	Branch   string `json:"branch"`
	Detached bool   `json:"detached,omitempty"`
	Upstream string `json:"upstream,omitempty"`
	Ahead    int    `json:"ahead"`
	Behind   int    `json:"behind"`
	// Unpushed counts the commits ahead of the upstream whose change is not
	// on it yet: a commit that landed through a rebase merge has a new ID
	// upstream and counts in Ahead, but not here.
	Unpushed  int                `json:"unpushed"`
	Files     []workspaceGitFile `json:"files"`
	Truncated bool               `json:"truncated,omitempty"`
	// Repository names the repository this checkout belongs to: its main
	// checkout's folder. Worktree marks a linked worktree of that repository.
	Repository string `json:"repository,omitempty"`
	Worktree   bool   `json:"worktree,omitempty"`
	// The last commit on HEAD (Unix seconds and its first line), and when the
	// repository last fetched from its remote (FETCH_HEAD's time; 0 when it
	// never fetched): "N behind" and "up to date" are only as new as that.
	CommitAt   int64  `json:"commit_at,omitempty"`
	Commit     string `json:"commit,omitempty"`
	FetchedAt  int64  `json:"fetched_at,omitempty"`
	GitHubRepo string `json:"github_repo,omitempty"`
	oid        string // HEAD commit, for the Unpushed cache.
	common     string // The repository's shared Git folder, for FetchedAt.
}

// workspaceGitStatusReply is op=status with the server's repo record; it mirrors apicontract.GitStatusResponse.
type workspaceGitStatusReply struct {
	Repos          []workspaceGitRepo `json:"repos"`
	MoreRepos      bool               `json:"more_repos"`
	GitUnavailable bool               `json:"git_unavailable,omitempty"`
}

type workspaceGitBranch = apicontract.GitBranch
type workspaceGitStash = apicontract.GitStash
type workspaceGitBlameLine = apicontract.GitBlameLine
type workspaceGitCommit = apicontract.GitCommit

// workspaceGitHubURL returns only the GitHub web identity; remote credentials,
// query strings and SSH connection details are never sent to the browser.
func workspaceGitHubURL(remote string) string {
	remote = strings.TrimSpace(remote)
	if strings.HasPrefix(remote, "git@github.com:") {
		remote = "ssh://git@github.com/" + strings.TrimPrefix(remote, "git@github.com:")
	}
	u, err := url.Parse(remote)
	if err != nil || u.Host != "github.com" || (u.Scheme != "https" && u.Scheme != "http" && u.Scheme != "ssh") {
		return ""
	}
	repo := strings.TrimSuffix(strings.TrimSuffix(u.Path, "/"), ".git")
	if !workspaceGitHubPathRe.MatchString(repo) {
		return ""
	}
	parts := strings.Split(strings.TrimPrefix(repo, "/"), "/")
	if parts[0] == "." || parts[0] == ".." || parts[1] == "." || parts[1] == ".." {
		return ""
	}
	return "https://github.com" + repo
}

// workspaceGitDocsRoot is the workspace docs directory on this host.
var workspaceGitDocsRoot = func() string { return strings.TrimSpace(os.Getenv("WORKSPACE_DOCS_PATH")) }

// workspaceGitCanonicalPath is the workspace path with per-user logical roots
// (Chats/...) resolved under the caller: "_users/<id>/Chats/...".
func workspaceGitCanonicalPath(r *http.Request, raw string) (string, bool) {
	clean, ok := cleanWorkspaceReadPath(raw, true)
	if !ok {
		return "", false
	}
	if workspaceLogicalPerUserRoots[strings.Split(clean, "/")[0]] {
		owner := sanitizeUserIDForPath(publicWorkspaceUserID(r))
		if owner == "" {
			return "", false
		}
		clean = workspaceref.PhysicalPath(owner, clean)
	}
	return clean, true
}

// workspaceGitPhysicalPath maps a workspace path the caller may read to its
// folder on disk.
func workspaceGitPhysicalPath(r *http.Request, raw string) (string, bool) {
	clean, ok := workspaceGitCanonicalPath(r, raw)
	if !ok {
		return "", false
	}
	root := workspaceGitDocsRoot()
	if root == "" {
		return "", false
	}
	if roots, bound, err := crewroot.Lookup(root, clean); bound || err != nil {
		if err != nil {
			return "", false
		}
		if clean == roots.Virtual {
			return roots.Files, true
		}
		physical, _, err := crewroot.Resolve(root, clean)
		return physical, err == nil
	}
	return filepath.Join(root, filepath.FromSlash(clean)), true
}

// workspaceGitConfined resolves symlinks and reports whether dir is inside
// base, so a symlink in a repo cannot point outside the workspace.
func workspaceGitConfined(base, dir string) (string, bool) {
	realBase, err := filepath.EvalSymlinks(base)
	if err != nil {
		return "", false
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", false
	}
	rel, err := filepath.Rel(realBase, realDir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return realDir, true
}

// workspaceGitPlatformIgnore lists folders the platform keeps inside a project for its own use (per-person tool homes, CLI state). They belong to the
// sandbox users, are often unreadable to the service, and must never reach a person's repository: without this the panel listed them as changes, warned
// about every folder it could not open, and "Commit all" would have added them.
// Ignore untracked dependency noise, without hiding deliberately tracked files.
const workspaceGitPlatformIgnore = "# Platform-private folders\n.sandbox-cache/\n# Installed dependencies and caches\nnode_modules/\nbower_components/\njspm_packages/\n.venv/\nvenv/\n__pycache__/\n"

var (
	workspaceGitExcludesOnce sync.Once
	workspaceGitExcludesPath string
)

// workspaceGitExcludesFile writes the platform ignore list once per process and returns its path ("" when it cannot be written; git then runs as before).
// Git reads only one core.excludesFile, so the list also carries the
// account's own global ignore file (core.excludesFile, else
// ~/.config/git/ignore): without it the Changes row counted files such as
// .DS_Store that the person's own git hides.
func workspaceGitExcludesFile() string {
	workspaceGitExcludesOnce.Do(func() {
		dir, err := os.MkdirTemp("", "agentworks-git-excludes-")
		if err != nil {
			return
		}
		file := filepath.Join(dir, "ignore")
		content := workspaceGitPlatformIgnore
		if own := workspaceGitGlobalExcludes(); own != "" {
			content += "# The account's own global ignore list\n" + own + "\n"
		}
		if os.WriteFile(file, []byte(content), 0o600) == nil {
			workspaceGitExcludesPath = file
		}
	})
	return workspaceGitExcludesPath
}

// workspaceGitGlobalExcludes returns the contents of the global ignore file
// Git itself would use for this account ("" when there is none).
func workspaceGitGlobalExcludes() string {
	path := ""
	if out, err := exec.Command("git", "config", "--global", "--path", "--get", "core.excludesFile").Output(); err == nil {
		path = strings.TrimSpace(string(out))
	}
	if path == "" {
		base := os.Getenv("XDG_CONFIG_HOME")
		if base == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return ""
			}
			base = filepath.Join(home, ".config")
		}
		path = filepath.Join(base, "git", "ignore")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(data)
}

// Set only after normal workspace admission and real-path confinement.
// Downstream Git helpers keep the same boundary for linked worktree metadata.
type workspaceGitRootKey struct{}

func workspaceGitCommand(ctx context.Context, dir string, args ...string) *exec.Cmd {
	var config []string
	if excludes := workspaceGitExcludesFile(); excludes != "" {
		config = append(config, "core.excludesFile="+excludes)
	}
	root := dir
	if bound, ok := ctx.Value(workspaceGitRootKey{}).(string); ok {
		root = bound
	}
	return safegit.CommandIn(ctx, root, dir, config, args...)
}

// Git metadata for a linked worktree is accepted only inside this workspace.
func workspaceGitIsRepo(root, dir string) bool {
	_, _, ok := safegit.CheckoutInside(root, dir)
	return ok
}

// Coding agents keep worktrees inside the repository in these hidden folders
// (Claude Code: .claude/worktrees). The search skips dot folders and does not
// enter a found repository, so each found repository's folders are listed
// directly.
var workspaceGitNestedWorktreeDirs = []string{".claude/worktrees", ".worktrees"}

// workspaceGitFindRepos lists repo folders under base: base itself when it is
// one, plus the repos and worktrees found up to workspaceGitSearchDepth folders
// down (dependency and dot folders skipped, a repo found below base is not
// searched further except for its agent worktree folders, bounded scan).
// more is true when the repository limit stopped the search.
func workspaceGitFindRepos(base string) (repos []string, more bool) {
	type level struct {
		dir   string
		depth int
	}
	// A project that is itself a repository can still hold worktrees or other
	// repositories in its subfolders; list it first and keep searching.
	if workspaceGitIsRepo(base, base) {
		repos = append(repos, base)
	}
	queue := []level{{base, 0}}
	visited := 0
	for len(queue) > 0 && len(repos) < workspaceGitMaxRepos && visited < workspaceGitMaxScan {
		current := queue[0]
		queue = queue[1:]
		entries, err := os.ReadDir(current.dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if !entry.IsDir() || strings.HasPrefix(name, ".") || workspaceGitSkipDirs[name] {
				continue
			}
			visited++
			dir := filepath.Join(current.dir, name)
			if workspaceGitIsRepo(base, dir) {
				repos = append(repos, dir)
				if len(repos) >= workspaceGitMaxRepos {
					break
				}
				continue
			}
			if current.depth+1 < workspaceGitSearchDepth {
				queue = append(queue, level{dir, current.depth + 1})
			}
		}
	}
	found := len(repos)
	for i := 0; i < found && len(repos) < workspaceGitMaxRepos; i++ {
		for _, rel := range workspaceGitNestedWorktreeDirs {
			entries, err := os.ReadDir(filepath.Join(repos[i], filepath.FromSlash(rel)))
			if err != nil {
				continue
			}
			for _, entry := range entries {
				dir := filepath.Join(repos[i], filepath.FromSlash(rel), entry.Name())
				if entry.IsDir() && len(repos) < workspaceGitMaxRepos && workspaceGitIsRepo(base, dir) {
					repos = append(repos, dir)
				}
			}
		}
	}
	sort.Strings(repos)
	return repos, len(repos) >= workspaceGitMaxRepos
}

// workspaceGitMainRepoRoots returns sorted slash-relative paths ("" for realBase
// itself) of main (non-worktree) Git repositories inside realBase using pure
// filesystem discovery — without running `git status` or `git rev-list`.
func workspaceGitMainRepoRoots(realBase string) []string {
	dirs, _ := workspaceGitFindRepos(realBase)
	roots := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		real, ok := workspaceGitConfined(realBase, dir)
		if !ok {
			continue
		}
		gitDir, common, ok := safegit.CheckoutInside(realBase, real)
		if !ok || filepath.Clean(gitDir) != filepath.Clean(common) {
			continue
		}
		rel, err := filepath.Rel(realBase, real)
		if err != nil {
			continue
		}
		if rel == "." {
			rel = ""
		}
		roots = append(roots, filepath.ToSlash(rel))
	}
	return roots
}

// parseWorkspaceGitStatus reads `git status --porcelain=v2 --branch -z`.
func parseWorkspaceGitStatus(out []byte) workspaceGitRepo {
	repo := workspaceGitRepo{Files: []workspaceGitFile{}}
	fields := bytes.Split(out, []byte{0})
	for i := 0; i < len(fields); i++ {
		line := string(fields[i])
		if line == "" {
			continue
		}
		switch {
		case strings.HasPrefix(line, "# branch.oid "):
			repo.oid = strings.TrimPrefix(line, "# branch.oid ")
		case strings.HasPrefix(line, "# branch.head "):
			repo.Branch = strings.TrimPrefix(line, "# branch.head ")
			if repo.Branch == "(detached)" {
				repo.Detached = true
			}
		case strings.HasPrefix(line, "# branch.upstream "):
			repo.Upstream = strings.TrimPrefix(line, "# branch.upstream ")
		case strings.HasPrefix(line, "# branch.ab "):
			for _, part := range strings.Fields(strings.TrimPrefix(line, "# branch.ab ")) {
				if n, err := strconv.Atoi(part[1:]); err == nil {
					if part[0] == '+' {
						repo.Ahead = n
					} else if part[0] == '-' {
						repo.Behind = n
					}
				}
			}
		case strings.HasPrefix(line, "1 "):
			// 1 XY sub mH mI mW hH hI path
			parts := strings.SplitN(line, " ", 9)
			if len(parts) == 9 {
				repo.Files = append(repo.Files, workspaceGitFileFor(parts[1], parts[8]))
			}
		case strings.HasPrefix(line, "2 "):
			// 2 XY sub mH mI mW hH hI Xscore path <NUL> origPath
			parts := strings.SplitN(line, " ", 10)
			if len(parts) == 10 {
				repo.Files = append(repo.Files, workspaceGitFileFor(parts[1], parts[9]))
			}
			i++ // the original path follows as its own field
		case strings.HasPrefix(line, "u "):
			parts := strings.SplitN(line, " ", 11)
			if len(parts) == 11 {
				repo.Files = append(repo.Files, workspaceGitFile{Path: parts[10], Status: "conflict", WorktreeStatus: "conflict"})
			}
		case strings.HasPrefix(line, "? "):
			repo.Files = append(repo.Files, workspaceGitFile{Path: strings.TrimPrefix(line, "? "), Status: "untracked", WorktreeStatus: "untracked"})
		}
		if len(repo.Files) >= workspaceGitMaxFiles {
			repo.Truncated = true
			break
		}
	}
	return repo
}

func workspaceGitCodeStatus(code byte) apicontract.GitFileStatus {
	switch code {
	case 'A':
		return "added"
	case 'D':
		return "deleted"
	case 'R', 'C':
		return "renamed"
	case 'U':
		return "conflict"
	default:
		return "modified"
	}
}

func workspaceGitFileFor(xy, p string) workspaceGitFile {
	file := workspaceGitFile{Path: p}
	x, y := byte('.'), byte('.')
	if len(xy) == 2 {
		x, y = xy[0], xy[1]
	}
	if x != '.' && x != '?' {
		file.IndexStatus = workspaceGitCodeStatus(x)
		file.Staged = true
	}
	if y != '.' {
		file.WorktreeStatus = workspaceGitCodeStatus(y)
	}
	file.Status = file.WorktreeStatus
	if file.Status == "" {
		file.Status = file.IndexStatus
	}
	return file
}

func workspaceGitStatus(ctx context.Context, repoDir string) (workspaceGitRepo, error) {
	out, err := workspaceGitCommand(ctx, repoDir, "status", "--porcelain=v2", "--branch", "-z", "--untracked-files=all").Output()
	if err != nil {
		return workspaceGitRepo{}, err
	}
	repo := parseWorkspaceGitStatus(out)
	repo.Unpushed = workspaceGitUnpushed(ctx, repoDir, repo)
	repo.CommitAt, repo.Commit = workspaceGitLastCommit(ctx, repoDir, repo.oid)
	return repo, nil
}

type workspaceGitHeadCommit struct {
	at      int64
	subject string
}

// workspaceGitCommitCache keeps each HEAD commit's time and first line: a
// commit never changes, so it is read once per checkout and HEAD.
var workspaceGitCommitCache sync.Map

func workspaceGitLastCommit(ctx context.Context, repoDir, oid string) (int64, string) {
	if oid == "" || oid == "(initial)" {
		return 0, ""
	}
	key := repoDir + "\x00" + oid
	if c, ok := workspaceGitCommitCache.Load(key); ok {
		return c.(workspaceGitHeadCommit).at, c.(workspaceGitHeadCommit).subject
	}
	out, err := workspaceGitCommand(ctx, repoDir, "log", "-1", "--format=%ct%x00%s", oid).Output()
	if err != nil {
		return 0, ""
	}
	at, subject, _ := strings.Cut(strings.TrimRight(string(out), "\n"), "\x00")
	n, err := strconv.ParseInt(at, 10, 64)
	if err != nil {
		return 0, ""
	}
	if len(subject) > 200 {
		subject = strings.ToValidUTF8(subject[:200], "")
	}
	workspaceGitCommitCache.Store(key, workspaceGitHeadCommit{at: n, subject: subject})
	return n, subject
}

// workspaceGitFetchedAt says when the repository whose shared Git folder is
// common last fetched (0: never, or unknown). Read on every status, also for
// a reused checkout: a fetch that brings nothing new changes no ref.
func workspaceGitFetchedAt(common string) int64 {
	if common == "" {
		return 0
	}
	info, err := os.Stat(filepath.Join(common, "FETCH_HEAD"))
	if err != nil {
		return 0
	}
	return info.ModTime().Unix()
}

// workspaceGitOriginGitHubRepo reads only the public "owner/repo" identity of
// remote "origin" from the repository's local Git config file, with no
// subprocess or network call. Credentials and non-GitHub remotes return "".
func workspaceGitOriginGitHubRepo(common string) string {
	if common == "" {
		return ""
	}
	f, err := os.Open(filepath.Join(common, "config"))
	if err != nil {
		return ""
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 256<<10))
	if err != nil {
		return ""
	}
	inOrigin := false
	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section := strings.TrimSpace(line[1 : len(line)-1])
			inOrigin = strings.EqualFold(section, `remote "origin"`)
			continue
		}
		if !inOrigin {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(key), "url") {
			continue
		}
		if gh := workspaceGitHubURL(strings.TrimSpace(value)); gh != "" {
			return strings.TrimPrefix(gh, "https://github.com/")
		}
		return ""
	}
	return ""
}

// workspaceGitUnpushedCache keeps each checkout's Unpushed count until its
// HEAD, upstream or ahead/behind counts move: comparing patches takes up to
// a second per stale worktree and the Changes row reads every checkout often.
var workspaceGitUnpushedCache sync.Map

func workspaceGitUnpushed(ctx context.Context, repoDir string, repo workspaceGitRepo) int {
	if repo.Ahead == 0 || repo.Upstream == "" || repo.oid == "" {
		return repo.Ahead
	}
	key := strings.Join([]string{repoDir, repo.oid, repo.Upstream, strconv.Itoa(repo.Ahead), strconv.Itoa(repo.Behind)}, "\x00")
	if n, ok := workspaceGitUnpushedCache.Load(key); ok {
		return n.(int)
	}
	out, err := workspaceGitCommand(ctx, repoDir, "rev-list", "--count", "--no-merges", "--cherry-pick", "--right-only", "@{upstream}...HEAD").Output()
	if err != nil {
		return repo.Ahead
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return repo.Ahead
	}
	workspaceGitUnpushedCache.Store(key, n)
	return n
}

// workspaceGitRelFile validates a repo-relative file argument.
func workspaceGitRelFile(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "-") || strings.ContainsAny(raw, "\\\x00") {
		return "", false
	}
	clean := path.Clean(raw)
	if clean != raw || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", false
	}
	return clean, true
}

func writeWorkspaceGitJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// workspaceGitResolveRepo resolves a repo folder (relative to base) to a
// confined real path; a non-zero status says why it cannot be used.
func workspaceGitResolveRepo(realBase, repoRel string) (dir string, status int, message string) {
	repoRel = strings.Trim(repoRel, "/")
	dir = realBase
	if repoRel != "" {
		clean, ok := workspaceGitRelFile(repoRel)
		if !ok {
			return "", http.StatusBadRequest, "invalid repo"
		}
		dir = filepath.Join(realBase, filepath.FromSlash(clean))
	}
	dir, ok := workspaceGitConfined(realBase, dir)
	if !ok {
		return "", http.StatusNotFound, "repo not found"
	}
	if !workspaceGitIsRepo(realBase, dir) {
		return "", http.StatusNotFound, "Git data is not available inside this project folder."
	}
	return dir, 0, ""
}

type workspaceGitStatusResult struct {
	Repos       []workspaceGitRepo
	Unavailable bool
	More        bool
}

func workspaceGitStatusForWorkspace(ctx context.Context, r *http.Request, workspace string) (workspaceGitStatusResult, int, error) {
	base, ok := workspaceGitPhysicalPath(r, workspace)
	if !ok {
		return workspaceGitStatusResult{}, http.StatusBadRequest, errors.New("invalid workspace_path")
	}
	realBase, ok := workspaceGitConfined(base, base)
	if !ok {
		return workspaceGitStatusResult{Repos: []workspaceGitRepo{}}, http.StatusOK, nil
	}
	if _, err := exec.LookPath("git"); err != nil {
		return workspaceGitStatusResult{Repos: []workspaceGitRepo{}, Unavailable: true}, http.StatusOK, nil
	}
	gitCtx, cancel := context.WithTimeout(context.WithValue(ctx, workspaceGitRootKey{}, realBase), workspaceGitTimeout)
	defer cancel()
	repos, more := workspaceGitStatusRepos(gitCtx, realBase)
	if gitCtx.Err() != nil {
		return workspaceGitStatusResult{}, http.StatusServiceUnavailable, errors.New("Could not load changes. Try again.")
	}
	return workspaceGitStatusResult{Repos: repos, More: more}, http.StatusOK, nil
}

// workspaceGitDiscoverCheckouts lists lightweight checkout stubs (Root + Worktree)
// under workspace without invoking git status subprocesses (#6836).
func workspaceGitDiscoverCheckouts(r *http.Request, workspace string) (realBase string, stubs []workspaceGitRepo, dirsByRoot map[string]string, unavailable bool, more bool, status int, err error) {
	base, ok := workspaceGitPhysicalPath(r, workspace)
	if !ok {
		return "", nil, nil, false, false, http.StatusBadRequest, errors.New("invalid workspace_path")
	}
	realBase, ok = workspaceGitConfined(base, base)
	if !ok {
		return "", []workspaceGitRepo{}, map[string]string{}, false, false, http.StatusOK, nil
	}
	if _, err := exec.LookPath("git"); err != nil {
		return realBase, []workspaceGitRepo{}, map[string]string{}, true, false, http.StatusOK, nil
	}
	watch := workspaceGitWatchFor(realBase)
	var dirs []string
	if watch != nil {
		dirs, more = watch.findRepos()
	} else {
		dirs, more = workspaceGitFindRepos(realBase)
	}
	stubs = make([]workspaceGitRepo, 0, len(dirs))
	dirsByRoot = make(map[string]string, len(dirs))
	for _, dir := range dirs {
		real, ok := workspaceGitConfined(realBase, dir)
		if !ok {
			continue
		}
		rel, _ := filepath.Rel(realBase, real)
		if rel == "." {
			rel = ""
		}
		root := filepath.ToSlash(rel)
		dirsByRoot[root] = real
		if watch != nil {
			if cached, ok := watch.cached(real); ok {
				stubs = append(stubs, workspaceGitRepo{
					Root:       root,
					Repository: cached.Repository,
					Worktree:   cached.Worktree,
				})
				continue
			}
		}
		stub := workspaceGitRepo{Root: root}
		if gitDir, common, ok := safegit.CheckoutInside(realBase, real); ok {
			stub.Worktree = filepath.Clean(gitDir) != filepath.Clean(common)
			stub.Repository = workspaceGitRepositoryName(common)
		}
		stubs = append(stubs, stub)
	}
	return realBase, stubs, dirsByRoot, false, more, http.StatusOK, nil
}

// workspaceGitStatusForRoots runs git status only for the checkout roots in
// wantRoots, reusing the [WORKSPACE_GIT] watcher's clean cache for untouched
// repos and filtering nested checkout folders against allStubs (#6836).
func workspaceGitStatusForRoots(ctx context.Context, realBase string, allStubs []workspaceGitRepo, dirsByRoot map[string]string, wantRoots map[string]bool) ([]workspaceGitRepo, int64, int64, error) {
	if len(wantRoots) == 0 || realBase == "" {
		return []workspaceGitRepo{}, 0, 0, nil
	}
	started := time.Now()
	gitCtx, cancel := context.WithTimeout(context.WithValue(ctx, workspaceGitRootKey{}, realBase), workspaceGitTimeout)
	defer cancel()
	watch := workspaceGitWatchFor(realBase)

	targetRoots := make([]string, 0, len(wantRoots))
	for root := range wantRoots {
		if _, ok := dirsByRoot[root]; ok {
			targetRoots = append(targetRoots, root)
		}
	}
	sort.Strings(targetRoots)
	if len(targetRoots) == 0 {
		return []workspaceGitRepo{}, 0, 0, nil
	}

	soft := gitCtx
	if deadline, ok := gitCtx.Deadline(); ok {
		var softCancel context.CancelFunc
		soft, softCancel = context.WithDeadline(gitCtx, deadline.Add(-time.Second))
		defer softCancel()
	}

	var readCount, reusedCount atomic.Int64
	type result struct {
		repo workspaceGitRepo
		ok   bool
	}
	results := make([]result, len(targetRoots))
	jobs := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, root := range targetRoots {
		real := dirsByRoot[root]
		select {
		case jobs <- struct{}{}:
		case <-soft.Done():
			continue
		}
		wg.Add(1)
		go func(i int, root, real string) {
			defer wg.Done()
			defer func() { <-jobs }()
			if watch != nil {
				if repo, ok := watch.cached(real); ok {
					reusedCount.Add(1)
					repo.FetchedAt = workspaceGitFetchedAt(repo.common)
					results[i] = result{repo: repo, ok: true}
					return
				}
			}
			var token uint64
			if watch != nil {
				token = watch.begin(real)
			}
			readCount.Add(1)
			repo, err := workspaceGitStatus(soft, real)
			if err != nil {
				return
			}
			repo.Root = root
			gitDir, common, ok := safegit.CheckoutInside(realBase, real)
			if ok {
				repo.Worktree = filepath.Clean(gitDir) != filepath.Clean(common)
				repo.Repository = workspaceGitRepositoryName(common)
				repo.common = common
				repo.FetchedAt = workspaceGitFetchedAt(common)
				repo.GitHubRepo = workspaceGitOriginGitHubRepo(common)
			}
			if watch != nil {
				watch.store(real, token, repo, gitDir, common)
			}
			results[i] = result{repo: repo, ok: true}
		}(i, root, real)
	}
	wg.Wait()
	if gitCtx.Err() != nil {
		return nil, readCount.Load(), reusedCount.Load(), errors.New("Could not load changes. Try again.")
	}

	repos := make([]workspaceGitRepo, 0, len(targetRoots))
	for _, r := range results {
		if r.ok {
			repos = append(repos, r.repo)
		}
	}
	for i := range repos {
		nested := map[string]bool{}
		for _, other := range allStubs {
			if other.Root == repos[i].Root {
				continue
			}
			if repos[i].Root == "" {
				nested[other.Root+"/"] = true
			} else if rel, ok := strings.CutPrefix(other.Root, repos[i].Root+"/"); ok {
				nested[rel+"/"] = true
			}
		}
		if len(nested) == 0 {
			continue
		}
		kept := repos[i].Files[:0]
		for _, file := range repos[i].Files {
			if !(file.Status == "untracked" && nested[file.Path]) {
				kept = append(kept, file)
			}
		}
		repos[i].Files = kept
	}
	sort.SliceStable(repos, func(i, j int) bool {
		if repos[i].Repository != repos[j].Repository {
			return repos[i].Repository < repos[j].Repository
		}
		if repos[i].Worktree != repos[j].Worktree {
			return !repos[i].Worktree
		}
		return repos[i].Root < repos[j].Root
	})
	skipped := max(0, len(allStubs)-len(targetRoots))
	if readCount.Load() > 0 || time.Since(started) >= 100*time.Millisecond {
		log.Printf("[WORKSPACE_GIT] status_scoped total=%d scoped=%d skipped=%d read=%d reused=%d ms=%d",
			len(allStubs), len(targetRoots), skipped, readCount.Load(), reusedCount.Load(), time.Since(started).Milliseconds())
	}
	return repos, readCount.Load(), reusedCount.Load(), nil
}

// handleWorkspaceGit serves GET /api/workspace-git?workspace_path=&op=
//
//	op=status              repos, branches and changed files (default)
//	op=find&q=&mode=path|name  project files from each repo's file list (workspace_git_find.go)
//	op=diff&repo=&file=    unified diff of one file against HEAD
//	op=log&repo=[&file=]   recent commits (of one file when given)
//	op=show&repo=&file=&commit=  one commit's diff for one file
//	op=branch_compare&repo=[&base=]  files the current branch adds on top of its base
//	op=branch_diff&repo=&file=&base_sha=&head_sha=  one file of that comparison
//
// It sits behind the file-read check on workspace_path.
func (api *StreamingAPI) handleWorkspaceGit(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	query := r.URL.Query()
	op := query.Get("op")
	if op == "" || op == "status" {
		// Plain Git state for everyone with file access; no per-chat hints.
		res, status, err := workspaceGitStatusForWorkspace(r.Context(), r, requestWorkflowWorkspacePath(r))
		if err != nil {
			writeWorkspaceGitJSON(w, status, map[string]string{"error": err.Error()})
			return
		}
		if res.Unavailable {
			writeWorkspaceGitJSON(w, http.StatusOK, workspaceGitStatusReply{Repos: res.Repos, GitUnavailable: true})
			return
		}
		writeWorkspaceGitJSON(w, http.StatusOK, workspaceGitStatusReply{Repos: res.Repos, MoreRepos: res.More})
		return
	}
	base, ok := workspaceGitPhysicalPath(r, requestWorkflowWorkspacePath(r))
	if !ok {
		writeWorkspaceGitJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid workspace_path"})
		return
	}
	realBase, ok := workspaceGitConfined(base, base)
	if !ok {
		if op == "developer_tools_status" {
			serveDeveloperToolsStatus(w, "", false)
			return
		}
		// Nothing on disk yet: not an error, just no repos.
		writeWorkspaceGitJSON(w, http.StatusOK, workspaceGitStatusReply{Repos: []workspaceGitRepo{}})
		return
	}
	if op == "developer_tools_status" {
		canonical, _ := workspaceGitCanonicalPath(r, requestWorkflowWorkspacePath(r))
		_, boundLocal, _ := localCrewRoots(canonical)
		serveDeveloperToolsStatus(w, realBase, boundLocal)
		return
	}
	if _, err := exec.LookPath("git"); err != nil {
		writeWorkspaceGitJSON(w, http.StatusOK, workspaceGitStatusReply{Repos: []workspaceGitRepo{}, GitUnavailable: true})
		return
	}
	ctx, cancel := context.WithTimeout(context.WithValue(r.Context(), workspaceGitRootKey{}, realBase), workspaceGitTimeout)
	defer cancel()

	if op == "find" {
		limit, _ := strconv.Atoi(query.Get("limit"))
		serveWorkspaceGitFind(w, ctx, realBase, query.Get("q"), query.Get("mode"), limit)
		return
	}
	if op == "version_history_status" {
		canonical, ok := workspaceGitCanonicalPath(r, requestWorkflowWorkspacePath(r))
		if !ok {
			writeWorkspaceGitJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid workspace_path"})
			return
		}
		serveVersionHistoryStatus(w, r, ctx, canonical, realBase)
		return
	}

	// diff and log name one repo (relative to workspace_path).
	repoDir, status, message := workspaceGitResolveRepo(realBase, query.Get("repo"))
	if status != 0 {
		writeWorkspaceGitJSON(w, status, map[string]string{"error": message})
		return
	}
	serveWorkspaceGitRead(w, r, context.WithValue(ctx, githubProjectRootKey{}, canonicalCrewWorkspaceRoot(requestWorkflowWorkspacePath(r))), repoDir, workspaceGitCrewOwner(r))
}

// workspaceGitCrewOwner is the owner of the Crew holding workspace_path ("" when
// the path is not a Crew). Pull request lookups use only that person's
// connected GitHub account, as the reply card does; never the server's own.
func workspaceGitCrewOwner(r *http.Request) string {
	clean, ok := workspaceGitCanonicalPath(r, requestWorkflowWorkspacePath(r))
	root := workspaceGitDocsRoot()
	if !ok || root == "" {
		return ""
	}
	if roots, bound, err := crewroot.Lookup(root, clean); bound && err == nil {
		return roots.Owner
	}
	return ""
}

// workspaceGitStatusRepos lists every repository under realBase with its
// branch and changed files (Root relative to realBase); more is true when the
// repository limit left some out.
type workspaceGitStatusReposResult struct {
	repos []workspaceGitRepo
	more  bool
}

var workspaceGitStatusGroup singleflight.Group

func workspaceGitStatusRepos(ctx context.Context, realBase string) (_ []workspaceGitRepo, more bool) {
	if realBase == "" {
		return workspaceGitStatusReposUncached(ctx, realBase)
	}
	ch := workspaceGitStatusGroup.DoChan(realBase, func() (any, error) {
		scanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), workspaceGitTimeout)
		defer cancel()
		repos, more := workspaceGitStatusReposUncached(scanCtx, realBase)
		return workspaceGitStatusReposResult{repos: repos, more: more}, nil
	})
	select {
	case <-ctx.Done():
		return nil, false
	case res := <-ch:
		out := res.Val.(workspaceGitStatusReposResult)
		// make+copy keeps an empty list empty: append onto nil turned it into
		// nil, which the status API sent as "repos": null.
		cp := make([]workspaceGitRepo, len(out.repos))
		copy(cp, out.repos)
		return cp, out.more
	}
}

func workspaceGitStatusReposUncached(ctx context.Context, realBase string) (_ []workspaceGitRepo, more bool) {
	ctx = context.WithValue(ctx, workspaceGitRootKey{}, realBase)
	started := time.Now()
	watch := workspaceGitWatchFor(realBase) // nil: no file watcher here, read every checkout
	var dirs []string
	if watch != nil {
		dirs, more = watch.findRepos()
	} else {
		dirs, more = workspaceGitFindRepos(realBase) // Existing depth, scan and repo caps.
	}
	var readCount, reusedCount atomic.Int64
	// Stop a second before the caller's deadline and return what finished,
	// marked as more, instead of nothing (the Changes row has 6 s for up to
	// workspaceGitMaxRepos checkouts).
	soft := ctx
	if deadline, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		soft, cancel = context.WithDeadline(ctx, deadline.Add(-time.Second))
		defer cancel()
	}
	type result struct {
		repo workspaceGitRepo
		ok   bool
		cut  bool
	}
	results := make([]result, len(dirs))
	jobs := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, dir := range dirs {
		select {
		case jobs <- struct{}{}:
		case <-soft.Done():
			results[i].cut = true
			continue
		}
		wg.Add(1)
		go func(i int, dir string) {
			defer wg.Done()
			defer func() { <-jobs }()
			real, ok := workspaceGitConfined(realBase, dir)
			if !ok {
				return
			}
			if watch != nil {
				if repo, ok := watch.cached(real); ok {
					reusedCount.Add(1)
					repo.FetchedAt = workspaceGitFetchedAt(repo.common)
					results[i] = result{repo: repo, ok: true}
					return
				}
			}
			var token uint64
			if watch != nil {
				token = watch.begin(real)
			}
			readCount.Add(1)
			repo, err := workspaceGitStatus(soft, real)
			if err != nil {
				results[i].cut = soft.Err() != nil
				return
			}
			rel, _ := filepath.Rel(realBase, real)
			if rel == "." {
				rel = ""
			}
			repo.Root = filepath.ToSlash(rel)
			// Checkouts sharing one Git common dir are one repository; the one
			// whose own Git dir is that common dir is its main checkout.
			gitDir, common, ok := safegit.CheckoutInside(realBase, real)
			if ok {
				repo.Worktree = filepath.Clean(gitDir) != filepath.Clean(common)
				repo.Repository = workspaceGitRepositoryName(common)
				repo.common = common
				repo.FetchedAt = workspaceGitFetchedAt(common)
				repo.GitHubRepo = workspaceGitOriginGitHubRepo(common)
			}
			if watch != nil {
				watch.store(real, token, repo, gitDir, common)
			}
			results[i] = result{repo: repo, ok: true}
		}(i, dir)
	}
	wg.Wait()
	for _, r := range results {
		more = more || r.cut
	}
	if watch != nil {
		log.Printf("[WORKSPACE_GIT] status checkouts=%d read=%d reused=%d ms=%d", len(dirs), readCount.Load(), reusedCount.Load(), time.Since(started).Milliseconds())
	}
	repos := []workspaceGitRepo{}
	for _, r := range results {
		if r.ok {
			repos = append(repos, r.repo)
		}
	}
	// A checkout inside another listed checkout has its own entry; Git also
	// reports its folder as one untracked entry of the outer checkout.
	for i := range repos {
		nested := map[string]bool{}
		for _, other := range repos {
			if other.Root == repos[i].Root {
				continue
			}
			if repos[i].Root == "" {
				nested[other.Root+"/"] = true
			} else if rel, ok := strings.CutPrefix(other.Root, repos[i].Root+"/"); ok {
				nested[rel+"/"] = true
			}
		}
		if len(nested) == 0 {
			continue
		}
		kept := repos[i].Files[:0]
		for _, file := range repos[i].Files {
			if !(file.Status == "untracked" && nested[file.Path]) {
				kept = append(kept, file)
			}
		}
		repos[i].Files = kept
	}
	// Each repository's main checkout first, then its worktrees.
	sort.SliceStable(repos, func(i, j int) bool {
		if repos[i].Repository != repos[j].Repository {
			return repos[i].Repository < repos[j].Repository
		}
		if repos[i].Worktree != repos[j].Worktree {
			return !repos[i].Worktree
		}
		return repos[i].Root < repos[j].Root
	})
	return repos, more
}

// workspaceGitRepositoryName is the folder of the repository's main checkout
// ("app" for app/.git), or the bare repository's name without ".git".
func workspaceGitRepositoryName(common string) string {
	common = filepath.Clean(common)
	if filepath.Base(common) == ".git" {
		return filepath.Base(filepath.Dir(common))
	}
	return strings.TrimSuffix(filepath.Base(common), ".git")
}

// Shared read implementation; callers must authorize and select the repository.
// githubOwner names whose GitHub connection may look up the branch's pull request.
func serveWorkspaceGitRead(w http.ResponseWriter, r *http.Request, ctx context.Context, repoDir, githubOwner string) {
	query := r.URL.Query()
	op := query.Get("op")
	file := ""
	if raw := query.Get("file"); raw != "" {
		clean, ok := workspaceGitRelFile(raw)
		if !ok {
			writeWorkspaceGitJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid file"})
			return
		}
		file = clean
	}

	switch op {
	case "diff":
		if file == "" {
			writeWorkspaceGitJSON(w, http.StatusBadRequest, map[string]string{"error": "file is required"})
			return
		}
		cmd := workspaceGitCommand(ctx, repoDir, "diff", "HEAD", "--no-ext-diff", "--no-textconv", "--no-color", "--", file)
		out, err := cmd.Output()
		if err != nil {
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				writeWorkspaceGitJSON(w, http.StatusInternalServerError, map[string]string{"error": "git failed"})
				return
			}
			// No HEAD yet (a fresh repo): fall back to the staged diff.
			out, _ = workspaceGitCommand(ctx, repoDir, "diff", "--cached", "--no-ext-diff", "--no-textconv", "--no-color", "--", file).Output()
		}
		if len(out) == 0 {
			out = workspaceGitUntrackedDiff(ctx, repoDir, file)
		}
		truncated := false
		if len(out) > workspaceGitMaxDiffBytes {
			out, truncated = out[:workspaceGitMaxDiffBytes], true
		}
		writeWorkspaceGitJSON(w, http.StatusOK, apicontract.GitDiffResponse{Diff: string(out), Truncated: truncated})
	case "branch_compare":
		serveWorkspaceGitBranchCompare(w, ctx, repoDir, query.Get("base"), githubOwner)
	case "branch_diff":
		serveWorkspaceGitBranchDiff(w, ctx, repoDir, file, query.Get("base_sha"), query.Get("head_sha"))
	case "show":
		// One commit's diff for one file (file history).
		commit := query.Get("commit")
		if file == "" || !workspaceGitCommitRe.MatchString(commit) {
			writeWorkspaceGitJSON(w, http.StatusBadRequest, map[string]string{"error": "commit and file are required"})
			return
		}
		out, err := workspaceGitCommand(ctx, repoDir, "show", "--no-ext-diff", "--no-textconv", "--no-color", "--format=", commit, "--", file).Output()
		if err != nil {
			writeWorkspaceGitJSON(w, http.StatusNotFound, map[string]string{"error": "commit not found"})
			return
		}
		truncated := false
		if len(out) > workspaceGitMaxDiffBytes {
			out, truncated = out[:workspaceGitMaxDiffBytes], true
		}
		writeWorkspaceGitJSON(w, http.StatusOK, apicontract.GitDiffResponse{Diff: string(out), Truncated: truncated})
	case "commit":
		serveWorkspaceGitCommit(w, ctx, repoDir, query.Get("commit"))
	case "branches":
		out, err := workspaceGitCommand(ctx, repoDir, "for-each-ref", "--count=400", "--format=%(refname)%1f%(HEAD)%1f%(upstream:short)", "refs/heads", "refs/remotes").Output()
		if err != nil {
			writeWorkspaceGitJSON(w, http.StatusInternalServerError, map[string]string{"error": "git failed"})
			return
		}
		writeWorkspaceGitJSON(w, http.StatusOK, apicontract.GitBranchesResponse{Branches: parseWorkspaceGitBranches(string(out))})
	case "stashes":
		out, _ := workspaceGitCommand(ctx, repoDir, "stash", "list", "--max-count=50", "--format=%gd%x1f%gs%x1f%cI").Output()
		stashes := []workspaceGitStash{}
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			parts := strings.Split(line, "\x1f")
			if len(parts) == 3 {
				stashes = append(stashes, workspaceGitStash{Ref: parts[0], Message: parts[1], Date: parts[2]})
			}
		}
		writeWorkspaceGitJSON(w, http.StatusOK, apicontract.GitStashesResponse{Stashes: stashes})
	case "blame":
		if file == "" {
			writeWorkspaceGitJSON(w, http.StatusBadRequest, map[string]string{"error": "file is required"})
			return
		}
		out, err := workspaceGitCommand(ctx, repoDir, "blame", "--line-porcelain", "--", file).Output()
		if err != nil {
			writeWorkspaceGitJSON(w, http.StatusNotFound, map[string]string{"error": "this file has no git history yet"})
			return
		}
		lines, truncated := parseWorkspaceGitBlame(out)
		writeWorkspaceGitJSON(w, http.StatusOK, apicontract.GitBlameResponse{Lines: lines, Truncated: truncated})
	case "log":
		args := []string{"log", "--no-color", "-n", strconv.Itoa(workspaceGitMaxCommits), "--date=iso-strict", "--format=%H%x1f%an%x1f%ad%x1f%s%x1f%D%x1e"}
		if file != "" {
			args = append(args, "--", file)
		}
		out, err := workspaceGitCommand(ctx, repoDir, args...).Output()
		commits := []workspaceGitCommit{}
		commitBaseURL := ""
		if err == nil && len(out) > 0 {
			if remote, remoteErr := workspaceGitCommand(ctx, repoDir, "remote", "get-url", "origin").Output(); remoteErr == nil {
				commitBaseURL = workspaceGitHubURL(string(remote))
			}
		}
		if err == nil {
			for _, record := range strings.Split(string(out), "\x1e") {
				parts := strings.Split(strings.TrimSpace(record), "\x1f")
				if len(parts) >= 4 {
					commit := workspaceGitCommit{Hash: parts[0], Author: parts[1], Date: parts[2], Subject: parts[3], Refs: []string{}}
					if commitBaseURL != "" && workspaceGitCommitRe.MatchString(commit.Hash) {
						commit.WebURL = commitBaseURL + "/commit/" + commit.Hash
					}
					if len(parts) >= 5 && strings.TrimSpace(parts[4]) != "" {
						for _, ref := range strings.Split(parts[4], ", ") {
							if ref = strings.TrimSpace(ref); ref != "" {
								commit.Refs = append(commit.Refs, ref)
							}
						}
					}
					commits = append(commits, commit)
				}
			}
		}
		writeWorkspaceGitJSON(w, http.StatusOK, apicontract.GitLogResponse{Commits: commits})
	default:
		writeWorkspaceGitJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown op"})
	}
}

// parseWorkspaceGitBranches reads for-each-ref output: local branches, then
// remote-tracking branches that have no local branch of the same name.
func parseWorkspaceGitBranches(out string) []workspaceGitBranch {
	local := []workspaceGitBranch{}
	remotes := []string{}
	haveLocal := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		parts := strings.Split(line, "\x1f")
		if len(parts) != 3 {
			continue
		}
		ref := parts[0]
		switch {
		case strings.HasPrefix(ref, "refs/heads/"):
			name := strings.TrimPrefix(ref, "refs/heads/")
			haveLocal[name] = true
			local = append(local, workspaceGitBranch{Name: name, Current: strings.TrimSpace(parts[1]) == "*", Upstream: parts[2]})
		case strings.HasPrefix(ref, "refs/remotes/") && !strings.HasSuffix(ref, "/HEAD"):
			remotes = append(remotes, strings.TrimPrefix(ref, "refs/remotes/"))
		}
	}
	for _, remote := range remotes {
		short := remote
		if i := strings.Index(remote, "/"); i >= 0 {
			short = remote[i+1:]
		}
		if !haveLocal[short] {
			local = append(local, workspaceGitBranch{Name: remote, Remote: true})
		}
	}
	return local
}

// parseWorkspaceGitBlame reads `git blame --line-porcelain`: per line a header
// "<hash> <orig> <final> [count]", author/author-time/summary, then the tab
// prefixed line itself.
func parseWorkspaceGitBlame(out []byte) ([]workspaceGitBlameLine, bool) {
	const maxLines = 20000
	lines := []workspaceGitBlameLine{}
	var current workspaceGitBlameLine
	for _, raw := range strings.Split(string(out), "\n") {
		if len(lines) >= maxLines {
			return lines, true
		}
		switch {
		case strings.HasPrefix(raw, "\t"):
			lines = append(lines, current)
			current = workspaceGitBlameLine{}
		case strings.HasPrefix(raw, "author "):
			current.Author = strings.TrimPrefix(raw, "author ")
		case strings.HasPrefix(raw, "author-time "):
			current.Time, _ = strconv.ParseInt(strings.TrimPrefix(raw, "author-time "), 10, 64)
		case strings.HasPrefix(raw, "summary "):
			current.Summary = strings.TrimPrefix(raw, "summary ")
		default:
			fields := strings.Fields(raw)
			if len(fields) >= 3 && len(fields[0]) >= 40 && workspaceGitCommitRe.MatchString(fields[0]) {
				current.Hash = fields[0]
				if n, err := strconv.Atoi(fields[2]); err == nil {
					current.Line = n
				}
				current.Uncommitted = strings.Trim(fields[0], "0") == ""
			}
		}
	}
	return lines, false
}
