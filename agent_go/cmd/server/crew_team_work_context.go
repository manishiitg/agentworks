package server

import (
	"context"
	"encoding/json"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// Live agent work context (#5071): one compact current work item per active
// agent (repository, feature branch, tracker-agnostic issue link, active PR and
// CI state). Captured once at turn end from that turn's own tool calls, user
// message and linked PRs — zero LLM calls, zero per-poll git/GitHub storms, and
// no private chat text. Settled PRs clear after 24 h; idle branch/issue context
// clears after 7 days.

const (
	workContextSettledTTL   = 24 * time.Hour
	workContextIdleTTL      = 7 * 24 * time.Hour
	workContextMaxEntries   = 500
	workContextMaxGitWalks  = 12
	workContextMaxWalkDepth = 6
	workContextMaxEnrich    = 6
)

type crewTeamWorkContext struct {
	Repo      string `json:"repo,omitempty"`
	Branch    string `json:"branch,omitempty"`
	IssueRef  string `json:"issue_ref,omitempty"`
	IssueURL  string `json:"issue_url,omitempty"`
	PRNumber  int    `json:"pr_number,omitempty"`
	PRTitle   string `json:"pr_title,omitempty"`
	PRState   string `json:"pr_state,omitempty"` // open, draft, merged, closed
	PRURL     string `json:"pr_url,omitempty"`
	CIState   string `json:"ci_state,omitempty"` // pass, fail, pending
	UpdatedAt string `json:"updated_at,omitempty"`
}

func (wc *crewTeamWorkContext) empty() bool {
	if wc == nil {
		return true
	}
	return wc.Branch == "" && wc.IssueRef == "" && wc.PRNumber <= 0
}

func (wc *crewTeamWorkContext) clone() *crewTeamWorkContext {
	if wc == nil {
		return nil
	}
	cp := *wc
	return &cp
}

func (wc *crewTeamWorkContext) expired(now time.Time) bool {
	if wc == nil || wc.empty() {
		return true
	}
	if wc.UpdatedAt == "" {
		return false
	}
	at, err := time.Parse(time.RFC3339, wc.UpdatedAt)
	if err != nil {
		at, err = time.Parse(time.RFC3339Nano, wc.UpdatedAt)
		if err != nil {
			return false
		}
	}
	age := now.Sub(at)
	if wc.PRState == "merged" || wc.PRState == "closed" {
		return age > workContextSettledTTL
	}
	return age > workContextIdleTTL
}

func sanitizeWorkContextString(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	lastSpace := false
	for _, r := range s {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			r = ' '
		}
		if unicode.IsSpace(r) {
			if !lastSpace && b.Len() > 0 {
				b.WriteByte(' ')
				lastSpace = true
			}
			continue
		}
		b.WriteRune(r)
		lastSpace = false
	}
	out := strings.TrimSpace(b.String())
	runes := []rune(out)
	if len(runes) > maxRunes {
		return string(runes[:maxRunes-1]) + "…"
	}
	return out
}

func sanitizeWorkContextURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 512 {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return ""
	}
	return u.String()
}

func (wc *crewTeamWorkContext) sanitize() *crewTeamWorkContext {
	if wc == nil {
		return nil
	}
	out := &crewTeamWorkContext{
		Repo:      sanitizeWorkContextString(wc.Repo, 120),
		Branch:    sanitizeWorkContextString(wc.Branch, 120),
		IssueRef:  sanitizeWorkContextString(wc.IssueRef, 48),
		IssueURL:  sanitizeWorkContextURL(wc.IssueURL),
		PRNumber:  wc.PRNumber,
		PRTitle:   sanitizeWorkContextString(wc.PRTitle, 120),
		PRState:   strings.ToLower(strings.TrimSpace(wc.PRState)),
		PRURL:     sanitizeWorkContextURL(wc.PRURL),
		CIState:   strings.ToLower(strings.TrimSpace(wc.CIState)),
		UpdatedAt: strings.TrimSpace(wc.UpdatedAt),
	}
	if isDefaultGitBranch(out.Branch) {
		out.Branch = ""
	}
	if out.PRNumber <= 0 {
		out.PRNumber = 0
		out.PRTitle = ""
		out.PRState = ""
		out.PRURL = ""
		out.CIState = ""
	}
	switch out.PRState {
	case "", "open", "draft", "merged", "closed":
	default:
		out.PRState = ""
	}
	switch out.CIState {
	case "", "pass", "fail", "pending":
	default:
		out.CIState = ""
	}
	if out.empty() {
		return nil
	}
	return out
}

func isDefaultGitBranch(branch string) bool {
	b := strings.ToLower(strings.TrimSpace(branch))
	return b == "" || b == "main" || b == "master" || b == "head" || strings.HasPrefix(b, "detached@")
}

func workContextCIStateFromChecks(checks string) string {
	switch strings.ToLower(strings.TrimSpace(checks)) {
	case "passed", "pass", "success":
		return "pass"
	case "failed", "fail", "failure", "error":
		return "fail"
	case "pending", "running", "in_progress", "queued":
		return "pending"
	default:
		return ""
	}
}

// --- Session work-context store (in-memory + lightweight atomic JSON) ---

var sessionWorkContextStore = struct {
	mu      sync.RWMutex
	loaded  bool
	path    string
	entries map[string]*crewTeamWorkContext
}{
	entries: map[string]*crewTeamWorkContext{},
}

func sessionWorkContextFilePath() string {
	root, err := crewroot.StateRoot()
	if err != nil || root == "" {
		return ""
	}
	return filepath.Join(root, "work-context.json")
}

func loadSessionWorkContextStoreLocked() {
	path := sessionWorkContextFilePath()
	if sessionWorkContextStore.loaded && sessionWorkContextStore.path == path {
		return
	}
	sessionWorkContextStore.loaded = true
	sessionWorkContextStore.path = path
	sessionWorkContextStore.entries = map[string]*crewTeamWorkContext{}
	if path == "" {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	saved := map[string]*crewTeamWorkContext{}
	if json.Unmarshal(raw, &saved) != nil {
		return
	}
	now := time.Now()
	for k, v := range saved {
		if clean := v.sanitize(); clean != nil && !clean.expired(now) {
			sessionWorkContextStore.entries[k] = clean
		}
	}
}

func getSessionWorkContext(sessionID string, now time.Time) *crewTeamWorkContext {
	if strings.TrimSpace(sessionID) == "" {
		return nil
	}
	sessionWorkContextStore.mu.Lock()
	loadSessionWorkContextStoreLocked()
	wc := sessionWorkContextStore.entries[sessionID]
	sessionWorkContextStore.mu.Unlock()
	if wc == nil || wc.expired(now) {
		return nil
	}
	return wc.clone()
}

func setSessionWorkContext(sessionID string, wc *crewTeamWorkContext) bool {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return false
	}
	clean := wc.sanitize()
	sessionWorkContextStore.mu.Lock()
	loadSessionWorkContextStoreLocked()
	old := sessionWorkContextStore.entries[sessionID]
	changed := !workContextsEqual(old, clean)
	if !changed {
		sessionWorkContextStore.mu.Unlock()
		return false
	}
	if clean == nil {
		delete(sessionWorkContextStore.entries, sessionID)
	} else {
		sessionWorkContextStore.entries[sessionID] = clean
		pruneSessionWorkContextLocked(time.Now())
	}
	path := sessionWorkContextStore.path
	snapshot := make(map[string]*crewTeamWorkContext, len(sessionWorkContextStore.entries))
	for k, v := range sessionWorkContextStore.entries {
		snapshot[k] = v.clone()
	}
	sessionWorkContextStore.mu.Unlock()
	if path != "" {
		if err := fsutil.WriteJSONAtomic(path, snapshot, 0o600); err != nil {
			log.Printf("[WORK_CONTEXT] event=save_failed session=%s reason=%q", sessionID, err)
		}
	}
	return true
}

func pruneSessionWorkContextLocked(now time.Time) {
	for k, v := range sessionWorkContextStore.entries {
		if v == nil || v.expired(now) {
			delete(sessionWorkContextStore.entries, k)
		}
	}
	for len(sessionWorkContextStore.entries) > workContextMaxEntries {
		oldestKey := ""
		var oldestAt time.Time
		for k, v := range sessionWorkContextStore.entries {
			at, _ := time.Parse(time.RFC3339, v.UpdatedAt)
			if oldestKey == "" || at.Before(oldestAt) {
				oldestKey, oldestAt = k, at
			}
		}
		if oldestKey == "" {
			break
		}
		delete(sessionWorkContextStore.entries, oldestKey)
	}
}

func workContextsEqual(a, b *crewTeamWorkContext) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return a.Repo == b.Repo &&
		a.Branch == b.Branch &&
		a.IssueRef == b.IssueRef &&
		a.IssueURL == b.IssueURL &&
		a.PRNumber == b.PRNumber &&
		a.PRTitle == b.PRTitle &&
		a.PRState == b.PRState &&
		a.PRURL == b.PRURL &&
		a.CIState == b.CIState
}

// --- Tracker-agnostic issue link extraction (GitHub, Linear, Jira, GitLab, Notion) ---

var (
	reGitHubIssueURL = regexp.MustCompile(`(?i)https?://github\.com/([A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9_.-]+)/issues/([0-9]+)`)
	reLinearIssueURL = regexp.MustCompile(`(?i)https?://linear\.app/[A-Za-z0-9_.-]+/issue/([A-Za-z][A-Za-z0-9]{1,9}-[0-9]+)(?:/[A-Za-z0-9_.-]+)?`)
	reJiraIssueURL   = regexp.MustCompile(`(?i)https?://[A-Za-z0-9.-]+\.atlassian\.net/browse/([A-Za-z][A-Za-z0-9]{1,9}-[0-9]+)`)
	reGitLabIssueURL = regexp.MustCompile(`(?i)https?://gitlab\.com/[A-Za-z0-9_.-]+(?:/[A-Za-z0-9_.-]+)+/-/issues/([0-9]+)`)
	reNotionPageURL  = regexp.MustCompile(`(?i)https?://(?:www\.)?notion\.so/(?:[A-Za-z0-9_.-]+/)?([A-Za-z0-9-]+-)?([0-9a-f]{32})(?:[?#][^\s"'\])>}]*)?`)
	rePRFixesIssue   = regexp.MustCompile(`(?i)\b(?:fixes|closes|resolves|part\s+of)\s+#([0-9]+)\b`)
)

func trimURLPunctuation(raw string) string {
	return strings.TrimRight(raw, ".,;:!?)\"'`]>}")
}

// extractIssueLink scans raw text (preserving original case for Notion slugs
// and Linear/Jira keys) and returns the newest tracker link found.
func extractIssueLink(texts []string, fallbackGitHubRepo string) (ref, link string) {
	// Scan in reverse so the latest link mentioned in the turn wins.
	for i := len(texts) - 1; i >= 0; i-- {
		text := texts[i]
		if text == "" {
			continue
		}
		if matches := reGitHubIssueURL.FindAllStringSubmatch(text, -1); len(matches) > 0 {
			m := matches[len(matches)-1]
			return "#" + m[2], sanitizeWorkContextURL(trimURLPunctuation(m[0]))
		}
		if matches := reLinearIssueURL.FindAllStringSubmatch(text, -1); len(matches) > 0 {
			m := matches[len(matches)-1]
			return strings.ToUpper(m[1]), sanitizeWorkContextURL(trimURLPunctuation(m[0]))
		}
		if matches := reJiraIssueURL.FindAllStringSubmatch(text, -1); len(matches) > 0 {
			m := matches[len(matches)-1]
			return strings.ToUpper(m[1]), sanitizeWorkContextURL(trimURLPunctuation(m[0]))
		}
		if matches := reGitLabIssueURL.FindAllStringSubmatch(text, -1); len(matches) > 0 {
			m := matches[len(matches)-1]
			return "#" + m[1], sanitizeWorkContextURL(trimURLPunctuation(m[0]))
		}
		if matches := reNotionPageURL.FindAllStringSubmatch(text, -1); len(matches) > 0 {
			m := matches[len(matches)-1]
			slug := strings.TrimRight(m[1], "-")
			label := humanizeNotionSlug(slug)
			if label == "" {
				label = "Notion"
			}
			return label, sanitizeWorkContextURL(trimURLPunctuation(m[0]))
		}
		if fallbackGitHubRepo != "" {
			if matches := rePRFixesIssue.FindAllStringSubmatch(text, -1); len(matches) > 0 {
				m := matches[len(matches)-1]
				return "#" + m[1], "https://github.com/" + fallbackGitHubRepo + "/issues/" + m[1]
			}
		}
	}
	return "", ""
}

func humanizeNotionSlug(slug string) string {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return ""
	}
	parts := strings.FieldsFunc(slug, func(r rune) bool { return r == '-' || r == '_' })
	if len(parts) == 0 {
		return ""
	}
	return sanitizeWorkContextString(strings.Join(parts, " "), 32)
}

// --- Per-chat worktree / branch detection from this turn's own tool paths ---

var (
	reAbsUnixPath = regexp.MustCompile(`(/[A-Za-z0-9._-]+(?:/[A-Za-z0-9._-]+)+)`)
	reGitOrigin   = regexp.MustCompile(`(?i)github\.com[/:]([A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9_.-]+?)(?:\.git)?(?:\s|$)`)
)

// detectTurnGitBranch inspects paths touched by THIS turn's tool calls (file
// edits, shell `-C <dir>`, `cd <dir>`, `git worktree add <dir>`), walks up to
// the nearest .git file/dir and reads HEAD directly (no subprocess, handles
// linked worktrees). Main/master branches are ignored so parallel worktree tabs
// never collide on the project root.
func detectTurnGitBranch(rawToolTexts []string, rootDir string) (repo, branch string) {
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
		// Skip system/temp/cache paths outside the project root so we only inspect real code checkouts.
		if !inRoot && (strings.HasPrefix(p, "/var/") || strings.HasPrefix(p, "/tmp/") || strings.HasPrefix(p, "/usr/") || strings.HasPrefix(p, "/etc/") || strings.HasPrefix(p, "/dev/") || strings.HasPrefix(p, "/proc/") || strings.HasPrefix(p, "/sys/") || strings.HasPrefix(p, "/System/") || strings.HasPrefix(p, "/Library/")) {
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
	// Walk tool texts newest-first so the last worktree the agent worked in wins.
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
	for _, dir := range candidates {
		r, b := readGitCheckoutBranchAndRepo(dir)
		if !isDefaultGitBranch(b) {
			return r, b
		}
	}
	return "", ""
}

// readGitCheckoutBranchAndRepo walks up from dir (at most workContextMaxWalkDepth
// levels) to locate .git (directory or linked-worktree file) and reads HEAD +
// remote origin URL directly from disk.
func readGitCheckoutBranchAndRepo(dir string) (repo, branch string) {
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
					return "", ""
				}
				line := strings.TrimSpace(string(raw))
				if !strings.HasPrefix(line, "gitdir:") {
					return "", ""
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
				return "", ""
			}
			head := strings.TrimSpace(string(headRaw))
			if strings.HasPrefix(head, "ref: refs/heads/") {
				branch = strings.TrimSpace(strings.TrimPrefix(head, "ref: refs/heads/"))
			}
			if cfgRaw, err := os.ReadFile(filepath.Join(commonDir, "config")); err == nil {
				if m := reGitOrigin.FindStringSubmatch(string(cfgRaw)); len(m) == 2 {
					repo = strings.TrimSuffix(m[1], ".git")
				}
			}
			return repo, branch
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return "", ""
}

// replyTurnRawTexts returns the turn's user message and tool call payloads with
// original casing preserved (needed for Notion page slugs, Linear/Jira keys and
// case-sensitive worktree paths).
func (api *StreamingAPI) replyTurnRawTexts(sessionID string, start, end int64) (userTexts []string, toolTexts []string) {
	if api == nil || api.eventStore == nil {
		return nil, nil
	}
	for _, event := range api.eventStore.LastEventsRaw(sessionID, replyPRTurnEvents) {
		if event.Data == nil {
			continue
		}
		// Include the user message that kicked off this turn (may sit at or just before start).
		if event.Type == "user_message" && event.Sequence >= start-5 && event.Sequence <= end {
			if raw, err := json.Marshal(event.Data); err == nil {
				userTexts = append(userTexts, strings.ReplaceAll(string(raw), `\n`, "\n"))
			}
			continue
		}
		if event.Sequence <= start || event.Sequence > end {
			continue
		}
		if event.Type != "tool_call_start" && event.Type != "tool_call_end" {
			continue
		}
		if raw, err := json.Marshal(event.Data); err == nil {
			toolTexts = append(toolTexts, strings.ReplaceAll(string(raw), `\n`, "\n"))
		}
	}
	return userTexts, toolTexts
}

// captureTurnWorkContext updates this session's single current work context at
// turn end from linked PRs, per-chat worktree HEAD, and tracker URLs.
func (api *StreamingAPI) captureTurnWorkContext(ctx context.Context, snapshot *crewTurnSnapshot, roots crewroot.Roots, end int64, linked []linkedPullRequest, prBodies map[string]string, githubToken string) {
	if snapshot == nil || snapshot.sessionID == "" {
		return
	}
	now := time.Now().UTC()
	prev := getSessionWorkContext(snapshot.sessionID, now)
	userTexts, toolTexts := api.replyTurnRawTexts(snapshot.sessionID, snapshot.startSequence, end)

	// 1. Choose the single active PR from this turn (prefer newest open PR, else newest linked PR).
	var chosen *linkedPullRequest
	for i := range linked {
		if linked[i].State == "open" {
			chosen = &linked[i]
			break
		}
	}
	if chosen == nil && len(linked) > 0 {
		chosen = &linked[0]
	}

	next := &crewTeamWorkContext{}
	if prev != nil {
		next = prev.clone()
	}

	// 2. Apply PR signal (authoritative when a PR was created/updated in this turn).
	branchChanged := false
	if chosen != nil {
		if next.Branch != "" && chosen.Branch != "" && !strings.EqualFold(next.Branch, chosen.Branch) {
			branchChanged = true
		}
		next.Repo = chosen.Repository
		if !isDefaultGitBranch(chosen.Branch) {
			next.Branch = chosen.Branch
		}
		next.PRNumber = chosen.Number
		next.PRTitle = chosen.Title
		next.PRState = chosen.State
		next.PRURL = chosen.URL
		next.CIState = ""
		if githubToken != "" && chosen.Repository != "" && chosen.Branch != "" {
			if status := cachedGitHubPullRequestStatusWithBudget(ctx, githubToken, chosen.Repository, chosen.Branch, 2*time.Second); status != nil {
				if status.State == "draft" || status.State == "open" || status.State == "merged" || status.State == "closed" {
					next.PRState = status.State
				}
				next.CIState = workContextCIStateFromChecks(status.Checks)
			}
		}
	} else {
		// 3. No PR in this turn: detect worktree / feature branch touched by THIS chat's tool calls.
		repo, branch := detectTurnGitBranch(toolTexts, roots.Files)
		if branch != "" {
			if next.Branch != "" && !strings.EqualFold(next.Branch, branch) {
				branchChanged = true
				// Switched to a new branch: clear the previous branch's PR.
				next.PRNumber = 0
				next.PRTitle = ""
				next.PRState = ""
				next.PRURL = ""
				next.CIState = ""
			}
			next.Branch = branch
			if repo != "" {
				next.Repo = repo
			}
			// If we have a GitHub repo + branch and token, check cache / quick lookup for an existing PR on this branch.
			if githubToken != "" && next.Repo != "" {
				if status := cachedGitHubPullRequestStatusWithBudget(ctx, githubToken, next.Repo, next.Branch, 500*time.Millisecond); status != nil && status.Number > 0 {
					next.PRNumber = status.Number
					next.PRState = status.State
					next.PRURL = status.URL
					next.CIState = workContextCIStateFromChecks(status.Checks)
				}
			}
		}
	}

	// 4. Tracker-agnostic issue link (user message + tool calls + PR title/body).
	linkSources := make([]string, 0, len(userTexts)+len(toolTexts)+2)
	linkSources = append(linkSources, userTexts...)
	linkSources = append(linkSources, toolTexts...)
	if chosen != nil {
		if chosen.Title != "" {
			linkSources = append(linkSources, chosen.Title)
		}
		key := strings.ToLower(chosen.Repository) + "#" + strconv.Itoa(chosen.Number)
		if body := prBodies[key]; body != "" {
			linkSources = append(linkSources, body)
		}
	}
	if ref, u := extractIssueLink(linkSources, next.Repo); ref != "" {
		next.IssueRef = ref
		next.IssueURL = u
	} else if branchChanged {
		next.IssueRef = ""
		next.IssueURL = ""
	}

	if next.empty() {
		return
	}
	next.UpdatedAt = now.Format(time.RFC3339)
	if setSessionWorkContext(snapshot.sessionID, next) {
		log.Printf("[WORK_CONTEXT] event=updated session=%s repo=%q branch=%q issue=%q pr=%d pr_state=%q ci=%q",
			snapshot.sessionID, next.Repo, next.Branch, next.IssueRef, next.PRNumber, next.PRState, next.CIState)
	}
}

// terminalWorkContext derives work context for an attached CLI agent from its
// live Attachment (repository + branch).
func terminalWorkContext(repo, branch string, activityAt time.Time) *crewTeamWorkContext {
	branch = strings.TrimSpace(branch)
	if isDefaultGitBranch(branch) {
		return nil
	}
	updatedAt := ""
	if !activityAt.IsZero() {
		updatedAt = activityAt.UTC().Format(time.RFC3339)
	}
	return (&crewTeamWorkContext{
		Repo:      strings.TrimSpace(repo),
		Branch:    branch,
		UpdatedAt: updatedAt,
	}).sanitize()
}

// --- Team projection & admission (never exposes Only-me to teammates) ---

// crewTeamAgentWorkContexts resolves the viewer-admitted work context for each
// agent in a Team read. Unlike chat previews (which require Full chat / Chat
// together), work context is metadata-only (repo, branch, issue, PR, CI) and is
// shown for all In-team agents (including Agent only), plus the viewer's own
// agents. Only-me agents are never exposed to teammates, even from cached Mac
// tab snapshots.
func crewTeamAgentWorkContexts(ctx context.Context, team crewTeam, viewer string) func(string, crewTeamAgent) *crewTeamWorkContext {
	now := time.Now()
	githubToken := ""
	if rec, _ := projectGitHubConnection(ctx, team.OwnerID, team.ProjectID); rec != nil {
		githubToken = githubTokenValue(rec)
	}
	enriched := 0
	return func(person string, agent crewTeamAgent) *crewTeamWorkContext {
		own := person == viewer
		if !own {
			registered, ok := team.Agents[agent.ID]
			if !team.On || !ok || !registered.InTeam || registered.OwnerID != person || registered.ChatKey != agent.ChatKey || !team.member(person) {
				return nil
			}
		}
		wc := agent.WorkContext
		if wc == nil && agent.Place != "mac" && agent.sessionID != "" {
			wc = getSessionWorkContext(agent.sessionID, now)
		}
		clean := wc.sanitize()
		if clean == nil || clean.expired(now) {
			return nil
		}
		// Non-blocking PR/CI refresh from the shared replyPRCache (never stalls a Team poll).
		if githubToken != "" && clean.Repo != "" && clean.Branch != "" && enriched < workContextMaxEnrich {
			enriched++
			if pr := cachedGitHubPullRequestStatusWithBudget(ctx, githubToken, clean.Repo, clean.Branch, 5*time.Millisecond); pr != nil && pr.Number > 0 {
				if clean.PRNumber == 0 || clean.PRNumber == pr.Number {
					clean.PRNumber = pr.Number
					if pr.URL != "" {
						clean.PRURL = sanitizeWorkContextURL(pr.URL)
					}
					if pr.State != "" {
						clean.PRState = pr.State
					}
					if ci := workContextCIStateFromChecks(pr.Checks); ci != "" {
						clean.CIState = ci
					}
				}
			}
		}
		if clean.expired(now) {
			return nil
		}
		return clean
	}
}

// desktopCrewTeamWorkContexts returns the Mac's per-tab work context for tabs
// admitted into the Team (all In-team agents, including Agent only; never Only
// me). Uses the team record already fetched for desktopCrewTeamMessagePreviews.
func desktopCrewTeamWorkContextsForTeam(ctx context.Context, owner, localProject string, team crewTeam, userID string, rows []AgentProfileSideChat) map[string]*crewTeamWorkContext {
	out := map[string]*crewTeamWorkContext{}
	if !team.On || !team.member(userID) {
		return out
	}
	now := time.Now()
	githubToken := ""
	if rec, _ := projectGitHubConnection(ctx, owner, localProject); rec != nil {
		githubToken = githubTokenValue(rec)
	}
	enriched := 0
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
		wc := getSessionWorkContext(row.SessionID, now)
		if wc == nil {
			continue
		}
		if githubToken != "" && wc.Repo != "" && wc.Branch != "" && enriched < workContextMaxEnrich {
			enriched++
			if pr := cachedGitHubPullRequestStatusWithBudget(ctx, githubToken, wc.Repo, wc.Branch, 5*time.Millisecond); pr != nil && pr.Number > 0 {
				if wc.PRNumber == 0 || wc.PRNumber == pr.Number {
					wc.PRNumber = pr.Number
					if pr.URL != "" {
						wc.PRURL = sanitizeWorkContextURL(pr.URL)
					}
					if pr.State != "" {
						wc.PRState = pr.State
					}
					if ci := workContextCIStateFromChecks(pr.Checks); ci != "" {
						wc.CIState = ci
					}
				}
			}
		}
		if clean := wc.sanitize(); clean != nil && !clean.expired(now) {
			out[row.ConversationKey] = clean
		}
	}
	return out
}
