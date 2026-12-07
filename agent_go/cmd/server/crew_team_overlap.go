package server

import (
	"bytes"
	"context"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/filesnapshots"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// Proactive file and branch overlap detection (#5088):
// Rides on the unified workspaceGitWatch (FSEvents) + #5071 session checkout
// layer. Each session tracks up to 4 active non-default-branch checkouts
// locally in memory (never written to team.json, *-mac-tabs.json, or
// work-context.json). Touched files come from git truth (committed branch diff
// vs default base + uncommitted git status), gated by workspaceGitWatch's
// change token so untouched checkouts run zero git commands. Server-side
// overlap detection is zero-LLM and deterministic.

const (
	overlapMaxCheckouts     = 4
	overlapMaxFilesPerAgent = 40
	overlapMaxFilesPerPeer  = 25
	overlapFileTTL          = 24 * time.Hour
	overlapWatchReuseTTL    = 3 * time.Minute
	overlapUnwatchedMinGap  = 15 * time.Second
	overlapGitCmdTimeout    = 500 * time.Millisecond
)

// crewTeamWorkFileSet is an ephemeral, in-memory snapshot of one active
// non-default checkout's changed files for an agent. Never persisted to disk.
type crewTeamWorkFileSet = apicontract.SidebarWorkFileSet

// crewTeamOverlap describes one detected file or branch overlap between an
// agent and another admitted active agent in the same repository.
type crewTeamOverlap = apicontract.TeamOverlap

type detectedGitCheckout struct {
	dir       string
	gitDir    string
	commonDir string
	repo      string
	branch    string
}

var (
	reGitSSHOrigin   = regexp.MustCompile(`(?i)^(?:ssh://)?(?:[^@\s]+@)?([a-z0-9.-]+)[:/]([a-z0-9_.-]+(?:/[a-z0-9_.-]+)+?)(?:\.git)?$`)
	reGitHTTPSOrigin = regexp.MustCompile(`(?i)^https?://(?:[^@\s]+@)?([a-z0-9.-]+(?::[0-9]+)?)/([a-z0-9_.-]+(?:/[a-z0-9_.-]+)+?)(?:\.git)?$`)
	reGitOriginLine  = regexp.MustCompile(`(?m)^\s*url\s*=\s*(.+?)\s*$`)
)

// normalizeGitRepoID converts any git origin URL (GitHub, GitLab, Bitbucket,
// self-hosted SSH/HTTPS) into a canonical lowercase repo key. GitHub URLs
// normalize to "owner/repo" to match #5071 work_context.Repo; other hosts
// keep "host/path". When no remote exists, falls back to "local/<dirname>"
// derived from the repository's shared common directory so linked worktrees
// match their parent checkout.
func normalizeGitRepoID(rawURL, commonDir, checkoutDir string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL != "" {
		if m := reGitHTTPSOrigin.FindStringSubmatch(rawURL); len(m) == 3 {
			host := strings.ToLower(m[1])
			path := strings.TrimSuffix(strings.Trim(strings.ToLower(m[2]), "/"), ".git")
			if host == "github.com" {
				return path
			}
			return host + "/" + path
		}
		if m := reGitSSHOrigin.FindStringSubmatch(rawURL); len(m) == 3 {
			host := strings.ToLower(m[1])
			path := strings.TrimSuffix(strings.Trim(strings.ToLower(m[2]), "/"), ".git")
			if host == "github.com" {
				return path
			}
			return host + "/" + path
		}
	}
	base := ""
	if commonDir != "" {
		clean := filepath.Clean(commonDir)
		if filepath.Base(clean) == ".git" {
			base = filepath.Base(filepath.Dir(clean))
		} else {
			base = strings.TrimSuffix(filepath.Base(clean), ".git")
		}
	}
	if base == "" && checkoutDir != "" {
		base = filepath.Base(filepath.Clean(checkoutDir))
	}
	base = strings.ToLower(sanitizeWorkContextString(base, 80))
	if base == "" || base == "." || base == "/" {
		return ""
	}
	return "local/" + base
}

// extractOriginURLFromGitConfig returns the [remote "origin"] url value from a
// git config file, or the first remote url if origin is absent.
func extractOriginURLFromGitConfig(cfg string) string {
	inOrigin := false
	firstURL := ""
	for _, line := range strings.Split(cfg, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			header := strings.ToLower(trimmed)
			inOrigin = header == `[remote "origin"]`
			continue
		}
		if m := reGitOriginLine.FindStringSubmatch(line); len(m) == 2 {
			val := strings.TrimSpace(m[1])
			if firstURL == "" {
				firstURL = val
			}
			if inOrigin {
				return val
			}
		}
	}
	return firstURL
}

// inspectGitCheckout walks up from dir (up to workContextMaxWalkDepth levels)
// to locate .git (directory or linked-worktree file) and reads its HEAD,
// commonDir, and canonical repository ID directly from disk (no subprocess).
func inspectGitCheckout(dir string) (detectedGitCheckout, bool) {
	cur := filepath.Clean(dir)
	for depth := 0; depth <= workContextMaxWalkDepth; depth++ {
		gitPath := filepath.Join(cur, ".git")
		info, err := os.Stat(gitPath)
		if err == nil {
			gitDir := gitPath
			commonDir := gitPath
			if !info.IsDir() {
				raw, err := os.ReadFile(gitPath)
				if err != nil {
					return detectedGitCheckout{}, false
				}
				line := strings.TrimSpace(string(raw))
				if !strings.HasPrefix(line, "gitdir:") {
					return detectedGitCheckout{}, false
				}
				target := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
				if !filepath.IsAbs(target) {
					target = filepath.Clean(filepath.Join(cur, target))
				}
				gitDir = target
				if cd, err := os.ReadFile(filepath.Join(gitDir, "commondir")); err == nil {
					rel := strings.TrimSpace(string(cd))
					if rel != "" {
						if filepath.IsAbs(rel) {
							commonDir = filepath.Clean(rel)
						} else {
							commonDir = filepath.Clean(filepath.Join(gitDir, rel))
						}
					}
				}
			}
			headRaw, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
			if err != nil {
				return detectedGitCheckout{}, false
			}
			branch := ""
			head := strings.TrimSpace(string(headRaw))
			if strings.HasPrefix(head, "ref: refs/heads/") {
				branch = strings.TrimSpace(strings.TrimPrefix(head, "ref: refs/heads/"))
			}
			originURL := ""
			if cfgRaw, err := os.ReadFile(filepath.Join(commonDir, "config")); err == nil {
				originURL = extractOriginURLFromGitConfig(string(cfgRaw))
			}
			repo := normalizeGitRepoID(originURL, commonDir, cur)
			return detectedGitCheckout{
				dir:       cur,
				gitDir:    gitDir,
				commonDir: commonDir,
				repo:      repo,
				branch:    branch,
			}, true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return detectedGitCheckout{}, false
}

// detectTurnGitCheckouts finds up to overlapMaxCheckouts distinct non-default-
// branch git checkouts (including linked worktrees and multiple sub-repos)
// touched by THIS turn's tool calls, newest-touched first.
func detectTurnGitCheckouts(rawToolTexts []string, rootDir string) []detectedGitCheckout {
	seenDirs := map[string]bool{}
	candidates := []string{}
	cleanRoot := ""
	if rootDir != "" {
		cleanRoot = filepath.Clean(rootDir)
	}
	addCandidate := func(p string) {
		p = strings.TrimRight(strings.TrimSpace(p), ".,;:!?)\"'`]>}")
		if p == "" || !filepath.IsAbs(p) {
			return
		}
		p = filepath.Clean(p)
		inRoot := cleanRoot != "" && (p == cleanRoot || strings.HasPrefix(p, cleanRoot+string(os.PathSeparator)))
		if !inRoot && workContextToolingPath(p) {
			return
		}
		dir := p
		if info, err := os.Stat(p); err == nil {
			if !info.IsDir() {
				dir = filepath.Dir(p)
			}
		} else {
			dir = filepath.Dir(p)
		}
		if seenDirs[dir] {
			return
		}
		seenDirs[dir] = true
		candidates = append(candidates, dir)
	}
	for i := len(rawToolTexts) - 1; i >= 0 && len(candidates) < workContextMaxGitWalks; i-- {
		for _, m := range reAbsUnixPath.FindAllString(rawToolTexts[i], -1) {
			addCandidate(m)
			if len(candidates) >= workContextMaxGitWalks {
				break
			}
		}
	}
	if rootDir != "" && len(candidates) < workContextMaxGitWalks {
		addCandidate(rootDir)
	}
	seenRepos := map[string]bool{}
	out := make([]detectedGitCheckout, 0, overlapMaxCheckouts)
	defaultCandidates := make([]detectedGitCheckout, 0, 4)
	for _, dir := range candidates {
		co, ok := inspectGitCheckout(dir)
		if !ok || co.repo == "" {
			continue
		}
		if isDefaultGitBranch(co.branch) {
			defaultCandidates = append(defaultCandidates, co)
			continue
		}
		if seenRepos[co.repo] {
			continue
		}
		seenRepos[co.repo] = true
		out = append(out, co)
		if len(out) >= overlapMaxCheckouts {
			break
		}
	}
	// Secondary pass (#5714): include a default-branch checkout only when no
	// feature branch for the same repo was touched AND it has uncommitted dirty
	// code files (clean main checkouts stay ignored).
	if len(out) < overlapMaxCheckouts && len(defaultCandidates) > 0 {
		ctx := context.Background()
		for _, co := range defaultCandidates {
			if seenRepos[co.repo] {
				continue
			}
			if len(readCheckoutDirtyFiles(ctx, co.dir, true)) == 0 {
				continue
			}
			seenRepos[co.repo] = true
			out = append(out, co)
			if len(out) >= overlapMaxCheckouts {
				break
			}
		}
	}
	return out
}

// workContextToolingPath: system, package-manager and cache folders are never the work. A Homebrew install is itself a
// git checkout on a non-default branch ("stable"), so running brew showed homebrew/brew as an agent's repo (#5349).
func workContextToolingPath(p string) bool {
	for _, prefix := range []string{"/var/", "/tmp/", "/usr/", "/etc/", "/dev/", "/proc/", "/sys/", "/System/", "/Library/", "/opt/", "/private/", "/Applications/", "/nix/", "/snap/", "/bin/", "/sbin/"} {
		if strings.HasPrefix(p, prefix) {
			return true
		}
	}
	for _, part := range []string{"/node_modules/", "/pkg/mod/", "/.cargo/", "/.rustup/", "/Library/Caches/", "/Homebrew/", "/.npm/", "/.cache/"} {
		if strings.Contains(p, part) {
			return true
		}
	}
	return false
}

// sessionCheckoutDir is where this session last worked on repo, from the in-memory checkout store ("" when unknown,
// for example after a restart).
func sessionCheckoutDir(sessionID, repo string) string {
	sessionWorkFilesStore.mu.Lock()
	defer sessionWorkFilesStore.mu.Unlock()
	byRepo := sessionWorkFilesStore.sessions[sessionID]
	if st := byRepo[repo]; st != nil {
		return st.dir
	}
	if st := byRepo[strings.ToLower(repo)]; st != nil {
		return st.dir
	}
	return ""
}

// --- Ephemeral local checkout -> touched files store (never persisted) ---

type sessionCheckoutState struct {
	dir        string
	gitDir     string
	commonDir  string
	rootHint   string
	repo       string
	branch     string
	watchToken uint64
	watched    bool
	files      []string
	readAt     time.Time
	touchedAt  time.Time
}

var sessionWorkFilesStore = struct {
	mu       sync.Mutex
	sessions map[string]map[string]*sessionCheckoutState // sessionID -> repo -> state
}{
	sessions: map[string]map[string]*sessionCheckoutState{},
}

func isOverlapIgnoredPath(p string) bool {
	p = filepath.ToSlash(strings.TrimPrefix(strings.TrimSpace(p), "./"))
	if p == "" || strings.HasPrefix(p, "../") || strings.Contains(p, "\x00") {
		return true
	}
	lower := strings.ToLower(p)
	base := filepath.Base(lower)
	switch base {
	case "go.sum", "package-lock.json", "pnpm-lock.yaml", "yarn.lock", "bun.lock", "bun.lockb",
		"cargo.lock", "poetry.lock", "gemfile.lock", "composer.lock", "podfile.lock", ".ds_store",
		"version.ts", "version.js", "version.go", "version.json", "changelog.md", "changelog.txt":
		return true
	}
	if strings.HasSuffix(base, ".min.js") || strings.HasSuffix(base, ".min.css") || strings.HasSuffix(base, ".map") ||
		strings.HasSuffix(base, ".generated.ts") || strings.HasSuffix(base, ".generated.js") ||
		strings.HasSuffix(base, ".pb.go") || strings.HasSuffix(base, "_gen.go") {
		return true
	}
	for _, seg := range strings.Split(lower, "/") {
		switch seg {
		case ".git", ".agentworks", "node_modules", "dist", "build", ".next", "vendor", "__pycache__", ".venv", "venv":
			return true
		}
	}
	return false
}

func sanitizeWorkFileSets(sets []crewTeamWorkFileSet, now time.Time) []crewTeamWorkFileSet {
	if len(sets) == 0 {
		return nil
	}
	out := make([]crewTeamWorkFileSet, 0, min(len(sets), overlapMaxCheckouts))
	seenRepos := map[string]bool{}
	totalFiles := 0
	for _, s := range sets {
		repo := strings.ToLower(sanitizeWorkContextString(s.Repo, 120))
		branch := sanitizeWorkContextString(s.Branch, 120)
		if repo == "" || seenRepos[repo] {
			continue
		}
		if s.UpdatedAt != "" {
			if at, err := time.Parse(time.RFC3339, s.UpdatedAt); err == nil && now.Sub(at) > overlapFileTTL {
				continue
			}
		}
		cleanFiles := make([]string, 0, min(len(s.Files), overlapMaxFilesPerAgent))
		seenFiles := map[string]bool{}
		for _, f := range s.Files {
			if totalFiles >= overlapMaxFilesPerAgent {
				break
			}
			f = filepath.ToSlash(strings.TrimPrefix(strings.TrimSpace(f), "./"))
			if len(f) == 0 || len(f) > 260 || isOverlapIgnoredPath(f) || seenFiles[f] {
				continue
			}
			seenFiles[f] = true
			cleanFiles = append(cleanFiles, f)
			totalFiles++
		}
		// Default branches (main/master) only participate when they have uncommitted dirty files.
		if isDefaultGitBranch(branch) && len(cleanFiles) == 0 {
			continue
		}
		seenRepos[repo] = true
		sort.Strings(cleanFiles)
		out = append(out, crewTeamWorkFileSet{
			Repo:      repo,
			Branch:    branch,
			Files:     cleanFiles,
			UpdatedAt: strings.TrimSpace(s.UpdatedAt),
		})
		if len(out) >= overlapMaxCheckouts {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// resolveDefaultBaseRef returns the best local default-branch ref to diff
// against without spawning extra git processes (reads refs + packed-refs).
func resolveDefaultBaseRef(commonDir, currentBranch string) string {
	refExists := func(ref string) bool {
		if _, err := os.Stat(filepath.Join(commonDir, filepath.FromSlash(ref))); err == nil {
			return true
		}
		if packed, err := os.ReadFile(filepath.Join(commonDir, "packed-refs")); err == nil {
			needle := " " + ref
			for _, line := range strings.Split(string(packed), "\n") {
				if strings.HasSuffix(strings.TrimSpace(line), needle) {
					return true
				}
			}
		}
		return false
	}
	if raw, err := os.ReadFile(filepath.Join(commonDir, "refs", "remotes", "origin", "HEAD")); err == nil {
		line := strings.TrimSpace(string(raw))
		if strings.HasPrefix(line, "ref: ") {
			target := strings.TrimSpace(strings.TrimPrefix(line, "ref: "))
			if refExists(target) && target != "refs/heads/"+currentBranch {
				return target
			}
		}
	}
	for _, ref := range []string{
		"refs/remotes/origin/main",
		"refs/remotes/origin/master",
		"refs/heads/main",
		"refs/heads/master",
	} {
		if ref == "refs/heads/"+currentBranch {
			continue
		}
		if refExists(ref) {
			return ref
		}
	}
	return ""
}

func runGitLines(ctx context.Context, dir string, args ...string) []string {
	cmdCtx, cancel := context.WithTimeout(ctx, overlapGitCmdTimeout)
	defer cancel()
	full := append([]string{"-C", dir, "-c", "core.quotepath=false"}, args...)
	cmd := exec.CommandContext(cmdCtx, "git", full...)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return nil
	}
	raw := strings.TrimRight(stdout.String(), "\r\n")
	if raw == "" {
		return nil
	}
	return strings.Split(raw, "\n")
}

func readCheckoutDirtyFiles(ctx context.Context, dir string, trackedOnly bool) []string {
	untrackedFlag := "-uall"
	if trackedOnly {
		untrackedFlag = "-uno"
	}
	seen := map[string]bool{}
	for _, line := range runGitLines(ctx, dir, "status", "--porcelain", untrackedFlag) {
		if len(line) < 4 {
			continue
		}
		if trackedOnly && strings.HasPrefix(line, "??") {
			continue
		}
		rest := strings.TrimSpace(line[3:])
		if idx := strings.LastIndex(rest, " -> "); idx >= 0 {
			rest = rest[idx+4:]
		}
		p := filepath.ToSlash(strings.TrimPrefix(strings.Trim(strings.TrimSpace(rest), `"`), "./"))
		if p == "" || isOverlapIgnoredPath(p) {
			continue
		}
		seen[p] = true
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]string, 0, len(seen))
	for f := range seen {
		out = append(out, f)
	}
	sort.Strings(out)
	return out
}

// readCheckoutTouchedFiles reads the exact set of active changed files in dir:
// union of committed branch diff against the default base and uncommitted/
// untracked files from git status --porcelain. On default branches (main/master),
// only tracked modified/staged files are returned so committed history and
// permanent untracked scratch files never collide.
func readCheckoutTouchedFiles(ctx context.Context, dir, commonDir, branch string) []string {
	seen := map[string]bool{}
	add := func(p string) {
		p = filepath.ToSlash(strings.TrimPrefix(strings.Trim(strings.TrimSpace(p), `"`), "./"))
		if p == "" || isOverlapIgnoredPath(p) {
			return
		}
		seen[p] = true
	}

	onDefault := isDefaultGitBranch(branch)
	if !onDefault {
		if baseRef := resolveDefaultBaseRef(commonDir, branch); baseRef != "" {
			for _, line := range runGitLines(ctx, dir, "diff", "--name-only", baseRef+"...HEAD") {
				add(line)
			}
		}
	}
	for _, f := range readCheckoutDirtyFiles(ctx, dir, onDefault) {
		seen[f] = true
	}

	if len(seen) == 0 {
		return nil
	}
	out := make([]string, 0, len(seen))
	for f := range seen {
		out = append(out, f)
	}
	sort.Strings(out)
	if len(out) > overlapMaxFilesPerAgent {
		// Overlaps past the cut are not compared: say so in the log.
		log.Printf("[TEAM_OVERLAP] event=files_truncated branch=%s files=%d kept=%d", branch, len(out), overlapMaxFilesPerAgent)
		out = out[:overlapMaxFilesPerAgent]
	}
	return out
}

// recordSessionTurnCheckouts binds the non-default checkouts touched by a turn
// to sessionID and refreshes their touched files using the shared
// workspaceGitWatch token when available.
func recordSessionTurnCheckouts(ctx context.Context, sessionID, rootHint string, checkouts []detectedGitCheckout, settledRepo string, now time.Time) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return
	}
	sessionWorkFilesStore.mu.Lock()
	byRepo := sessionWorkFilesStore.sessions[sessionID]
	if settledRepo != "" && byRepo != nil {
		delete(byRepo, strings.ToLower(settledRepo))
	}
	if len(checkouts) > 0 {
		if byRepo == nil {
			byRepo = map[string]*sessionCheckoutState{}
			sessionWorkFilesStore.sessions[sessionID] = byRepo
		}
		for _, co := range checkouts {
			st := byRepo[co.repo]
			if st == nil || st.dir != co.dir || st.branch != co.branch {
				st = &sessionCheckoutState{
					dir:       co.dir,
					gitDir:    co.gitDir,
					commonDir: co.commonDir,
					rootHint:  rootHint,
					repo:      co.repo,
					branch:    co.branch,
					touchedAt: now,
				}
				byRepo[co.repo] = st
			} else {
				st.touchedAt = now
				if st.rootHint == "" {
					st.rootHint = rootHint
				}
			}
		}
		// Keep only the newest overlapMaxCheckouts per session.
		for len(byRepo) > overlapMaxCheckouts {
			oldestRepo := ""
			var oldestAt time.Time
			for r, st := range byRepo {
				if oldestRepo == "" || st.touchedAt.Before(oldestAt) {
					oldestRepo, oldestAt = r, st.touchedAt
				}
			}
			if oldestRepo == "" {
				break
			}
			delete(byRepo, oldestRepo)
		}
	}
	if len(byRepo) == 0 {
		delete(sessionWorkFilesStore.sessions, sessionID)
		sessionWorkFilesStore.mu.Unlock()
		return
	}
	// Snapshot pointers to refresh outside any long work; keep it simple and lock-scoped per refresh.
	toCheck := make([]*sessionCheckoutState, 0, len(byRepo))
	for _, st := range byRepo {
		toCheck = append(toCheck, st)
	}
	sessionWorkFilesStore.mu.Unlock()

	refreshSessionCheckouts(ctx, sessionID, toCheck, now, true)
}

func refreshSessionCheckouts(ctx context.Context, sessionID string, states []*sessionCheckoutState, now time.Time, force bool) {
	var watch filesnapshots.RepoWatch
	watchRoot := ""
	for _, st := range states {
		if st.rootHint != "" && st.rootHint != watchRoot {
			watch = newCrewSnapshotWatch(st.rootHint)
			watchRoot = st.rootHint
		}
		if _, err := os.Stat(st.dir); err != nil {
			removeSessionCheckout(sessionID, st.repo)
			continue
		}
		var token uint64
		watched := false
		if watch != nil {
			watch.Located(st.dir, st.gitDir, st.commonDir)
			token, watched = watch.Token(st.dir)
		}
		sessionWorkFilesStore.mu.Lock()
		sameToken := watched && st.watched && st.watchToken == token && !st.readAt.IsZero() && now.Sub(st.readAt) < overlapWatchReuseTTL
		recentUnwatched := !watched && !force && !st.readAt.IsZero() && now.Sub(st.readAt) < overlapUnwatchedMinGap
		dir, commonDir := st.dir, st.commonDir
		sessionWorkFilesStore.mu.Unlock()
		if !force && (sameToken || recentUnwatched) {
			continue
		}
		co, ok := inspectGitCheckout(dir)
		if !ok {
			removeSessionCheckout(sessionID, st.repo)
			continue
		}
		files := readCheckoutTouchedFiles(ctx, dir, commonDir, co.branch)
		if isDefaultGitBranch(co.branch) && len(files) == 0 {
			removeSessionCheckout(sessionID, st.repo)
			continue
		}
		sessionWorkFilesStore.mu.Lock()
		if m := sessionWorkFilesStore.sessions[sessionID]; m != nil && m[st.repo] == st {
			st.branch = co.branch
			st.files = files
			st.watchToken = token
			st.watched = watched
			st.readAt = now
			if len(files) > 0 {
				st.touchedAt = now
			}
		}
		sessionWorkFilesStore.mu.Unlock()
	}
}

func removeSessionCheckout(sessionID, repo string) {
	sessionWorkFilesStore.mu.Lock()
	defer sessionWorkFilesStore.mu.Unlock()
	if m := sessionWorkFilesStore.sessions[sessionID]; m != nil {
		delete(m, repo)
		if len(m) == 0 {
			delete(sessionWorkFilesStore.sessions, sessionID)
		}
	}
}

// getSessionWorkFiles returns the live, ephemeral touched-file sets for
// sessionID, reusing cached reads whenever workspaceGitWatch says nothing moved.
func getSessionWorkFiles(ctx context.Context, sessionID string, now time.Time) []crewTeamWorkFileSet {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil
	}
	sessionWorkFilesStore.mu.Lock()
	byRepo := sessionWorkFilesStore.sessions[sessionID]
	if len(byRepo) == 0 {
		sessionWorkFilesStore.mu.Unlock()
		return nil
	}
	states := make([]*sessionCheckoutState, 0, len(byRepo))
	for repo, st := range byRepo {
		if now.Sub(st.touchedAt) > overlapFileTTL {
			delete(byRepo, repo)
			continue
		}
		states = append(states, st)
	}
	if len(byRepo) == 0 {
		delete(sessionWorkFilesStore.sessions, sessionID)
		sessionWorkFilesStore.mu.Unlock()
		return nil
	}
	sessionWorkFilesStore.mu.Unlock()

	refreshSessionCheckouts(ctx, sessionID, states, now, false)

	sessionWorkFilesStore.mu.Lock()
	defer sessionWorkFilesStore.mu.Unlock()
	byRepo = sessionWorkFilesStore.sessions[sessionID]
	if len(byRepo) == 0 {
		return nil
	}
	out := make([]crewTeamWorkFileSet, 0, len(byRepo))
	for _, st := range byRepo {
		if (isDefaultGitBranch(st.branch) && len(st.files) == 0) || now.Sub(st.touchedAt) > overlapFileTTL {
			continue
		}
		out = append(out, crewTeamWorkFileSet{
			Repo:      st.repo,
			Branch:    st.branch,
			Files:     slices.Clone(st.files),
			UpdatedAt: st.touchedAt.UTC().Format(time.RFC3339),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Repo < out[j].Repo })
	return sanitizeWorkFileSets(out, now)
}

// desktopCrewTeamWorkFilesForTeam resolves ephemeral work_files for Mac tabs
// admitted into the Team (all In-team agents; never Only me).
func desktopCrewTeamWorkFilesForTeam(ctx context.Context, team crewTeam, userID, localProject string, rows []AgentProfileSideChat) map[string][]crewTeamWorkFileSet {
	out := map[string][]crewTeamWorkFileSet{}
	if !team.On || !team.member(userID) {
		return out
	}
	now := time.Now()
	for _, row := range rows {
		if row.SessionID == "" {
			continue
		}
		tab := strings.TrimPrefix(row.ConversationKey, localProject+codeChatSideMarker)
		if row.IsDefaultAgent {
			tab = macDefaultTab
		}
		inTeam := false
		for _, agent := range team.Agents {
			if agent.OwnerID == userID && agent.Tab == tab && agent.InTeam {
				inTeam = true
				break
			}
		}
		if !inTeam {
			continue
		}
		if sets := getSessionWorkFiles(ctx, row.SessionID, now); len(sets) > 0 {
			out[row.ConversationKey] = sets
		}
	}
	return out
}

// --- Zero-LLM deterministic server-side overlap detector ---

type overlapAgentInput struct {
	id        string
	name      string
	ownerID   string
	ownerName string
	mine      bool
	tab       string
	chatKey   string
	watchKey  string
	address   string
	share     string
	online    bool
	wc        *crewTeamWorkContext
	fileSets  []crewTeamWorkFileSet
}

var overlapLastLogSig sync.Map // project\x00viewer -> signature string

// crewTeamComputeOverlaps detects file and branch overlaps across all admitted
// active agents in a Team view. Only-me teammate agents never enter; settled
// (merged/closed) PRs and default branches are ignored.
func crewTeamComputeOverlaps(ctx context.Context, team crewTeam, people []crewTeamAgentsPerson, viewer string, resolveWC func(string, crewTeamAgent) *crewTeamWorkContext) map[string][]crewTeamOverlap {
	if !team.On || !team.member(viewer) {
		return nil
	}
	now := time.Now()
	inputs := make([]overlapAgentInput, 0, 16)

	for _, person := range people {
		own := person.UserID == viewer || crewTeamProjectOwnedBy(team, person.UserID, viewer) // own online agents too (#6102)
		onMac := crewTeamAgentOnMac(team, person.UserID)
		for _, agent := range person.Agents {
			if !own {
				registered, ok := team.Agents[agent.ID]
				if !ok || !registered.InTeam || registered.OwnerID != person.UserID || registered.ChatKey != agent.ChatKey {
					continue
				}
			}
			wc := resolveWC(person.UserID, agent)
			if wc != nil && (wc.PRState == "merged" || wc.PRState == "closed") {
				continue
			}
			var sets []crewTeamWorkFileSet
			if agent.Place == "mac" {
				sets = sanitizeWorkFileSets(agent.workFiles, now)
			} else if agent.sessionID != "" {
				sets = getSessionWorkFiles(ctx, agent.sessionID, now)
			}
			// Always fold in primary work_context (repo + non-default branch) so
			// branch overlap works for attached CLIs and agents without local git files too.
			if wc != nil && wc.Repo != "" && !isDefaultGitBranch(wc.Branch) {
				normRepo := strings.ToLower(strings.TrimSpace(wc.Repo))
				hasRepo := false
				for _, s := range sets {
					if s.Repo == normRepo {
						hasRepo = true
						break
					}
				}
				if !hasRepo {
					sets = append(sets, crewTeamWorkFileSet{
						Repo:      normRepo,
						Branch:    wc.Branch,
						UpdatedAt: wc.UpdatedAt,
					})
				}
			}
			if len(sets) == 0 {
				continue
			}
			id := agent.ID
			if id == "" {
				id = agent.ChatKey
			}
			watchKey := agent.ChatKey
			if !own && person.Owner && onMac && agent.Tab == macDefaultTab {
				watchKey = crewMacTabRow(team.ProjectID, crewMacTeamTab{Person: person.UserID, Tab: macDefaultTab}).ConversationKey
			}
			share := ""
			if !own {
				share = team.agentChatShareFor(ctx, viewer, person.UserID, agent.ChatKey)
			}
			online := agent.Place != "mac" || person.MacOn
			if agent.Place == "mac" && agent.StatusLabel != "" && strings.EqualFold(agent.StatusLabel, "Offline") {
				online = false
			}
			inputs = append(inputs, overlapAgentInput{
				id:        id,
				name:      agent.Name,
				ownerID:   person.UserID,
				ownerName: person.Name,
				mine:      own,
				tab:       agent.Tab,
				chatKey:   agent.ChatKey,
				watchKey:  watchKey,
				address:   agent.Address,
				share:     share,
				online:    online,
				wc:        wc,
				fileSets:  sets,
			})
		}
	}

	if len(inputs) < 2 {
		logOverlapChange(team.ProjectID, viewer, nil)
		return nil
	}

	result := map[string][]crewTeamOverlap{}
	for i := 0; i < len(inputs); i++ {
		a := inputs[i]
		for j := i + 1; j < len(inputs); j++ {
			b := inputs[j]
			if a.id == b.id || (a.chatKey != "" && a.chatKey == b.chatKey) {
				continue
			}
			for _, sa := range a.fileSets {
				for _, sb := range b.fileSets {
					if sa.Repo == "" || sa.Repo != sb.Repo {
						continue
					}
					// Two tabs of the same person on the default branch inspect the same
					// checkout on disk (#5729): never report them as colliding with each other.
					if a.ownerID == b.ownerID && isDefaultGitBranch(sa.Branch) && isDefaultGitBranch(sb.Branch) {
						continue
					}
					sameBranch := !isDefaultGitBranch(sa.Branch) && strings.EqualFold(sa.Branch, sb.Branch)
					sharedFiles := intersectSortedStrings(sa.Files, sb.Files, overlapMaxFilesPerPeer)
					if !sameBranch && len(sharedFiles) == 0 {
						continue
					}
					kind := "file"
					if sameBranch {
						kind = "branch"
					}
					result[a.id] = append(result[a.id], crewTeamOverlap{
						Kind:         kind,
						Repo:         sa.Repo,
						PeerID:       b.id,
						PeerName:     b.name,
						PeerOwnerID:  b.ownerID,
						PeerOwner:    b.ownerName,
						PeerMine:     b.mine,
						PeerTab:      b.tab,
						PeerChatKey:  b.chatKey,
						PeerWatchKey: b.watchKey,
						PeerAddress:  b.address,
						PeerShare:    b.share,
						PeerOnline:   b.online,
						PeerBranch:   sb.Branch,
						Files:        slices.Clone(sharedFiles),
					})
					result[b.id] = append(result[b.id], crewTeamOverlap{
						Kind:         kind,
						Repo:         sb.Repo,
						PeerID:       a.id,
						PeerName:     a.name,
						PeerOwnerID:  a.ownerID,
						PeerOwner:    a.ownerName,
						PeerMine:     a.mine,
						PeerTab:      a.tab,
						PeerChatKey:  a.chatKey,
						PeerWatchKey: a.watchKey,
						PeerAddress:  a.address,
						PeerShare:    a.share,
						PeerOnline:   a.online,
						PeerBranch:   sa.Branch,
						Files:        slices.Clone(sharedFiles),
					})
				}
			}
		}
	}

	for id := range result {
		sort.Slice(result[id], func(i, j int) bool {
			li, lj := result[id][i], result[id][j]
			if li.Kind != lj.Kind {
				return li.Kind == "branch"
			}
			if len(li.Files) != len(lj.Files) {
				return len(li.Files) > len(lj.Files)
			}
			if li.PeerMine != lj.PeerMine {
				return !li.PeerMine // teammate collisions first
			}
			if li.PeerOwner != lj.PeerOwner {
				return li.PeerOwner < lj.PeerOwner
			}
			return li.PeerName < lj.PeerName
		})
	}
	logOverlapChange(team.ProjectID, viewer, result)
	return result
}

func intersectSortedStrings(a, b []string, limit int) []string {
	if len(a) == 0 || len(b) == 0 {
		return nil
	}
	var out []string
	i, j := 0, 0
	for i < len(a) && j < len(b) && len(out) < limit {
		if a[i] == b[j] {
			out = append(out, a[i])
			i++
			j++
		} else if a[i] < b[j] {
			i++
		} else {
			j++
		}
	}
	return out
}

func logOverlapChange(project, viewer string, overlaps map[string][]crewTeamOverlap) {
	keys := make([]string, 0, len(overlaps))
	total := 0
	for id, list := range overlaps {
		keys = append(keys, id)
		total += len(list)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, id := range keys {
		b.WriteString(id)
		b.WriteByte('=')
		for _, o := range overlaps[id] {
			b.WriteString(o.Kind)
			b.WriteByte(':')
			b.WriteString(o.PeerID)
			b.WriteByte(':')
			b.WriteString(o.Repo)
			b.WriteByte(':')
			b.WriteString(strconv.Itoa(len(o.Files)))
			b.WriteByte(',')
		}
	}
	sig := b.String()
	cacheKey := project + "\x00" + viewer
	prev, hadPrev := overlapLastLogSig.Load(cacheKey)
	if hadPrev && prev.(string) == sig {
		return
	}
	overlapLastLogSig.Store(cacheKey, sig)
	if len(overlaps) == 0 {
		if hadPrev && prev.(string) != "" {
			log.Printf("[WORK_OVERLAP] project=%s viewer=%s event=cleared", project, viewer)
		}
		return
	}
	log.Printf("[WORK_OVERLAP] project=%s viewer=%s event=detected agents=%d entries=%d", project, viewer, len(overlaps), total)
}
