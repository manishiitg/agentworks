package server

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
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

type crewTeamWorkContext = apicontract.SidebarWorkContext

func workContextEmpty(wc *crewTeamWorkContext) bool {
	if wc == nil {
		return true
	}
	return wc.Branch == "" && wc.IssueRef == "" && wc.PRNumber <= 0
}

func workContextClone(wc *crewTeamWorkContext) *crewTeamWorkContext {
	if wc == nil {
		return nil
	}
	cp := *wc
	return &cp
}

func workContextExpired(wc *crewTeamWorkContext, now time.Time) bool {
	if wc == nil || workContextEmpty(wc) {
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

func workContextSanitize(wc *crewTeamWorkContext) *crewTeamWorkContext {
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
	if workContextEmpty(out) {
		return nil
	}
	return out
}

func isDefaultGitBranch(branch string) bool {
	b := strings.ToLower(strings.TrimSpace(branch))
	// Repos whose default is develop or trunk otherwise showed every agent on
	// it as a branch overlap.
	return b == "" || b == "main" || b == "master" || b == "develop" || b == "trunk" || b == "head" || strings.HasPrefix(b, "detached@")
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
		if clean := workContextSanitize(v); clean != nil && !workContextExpired(clean, now) {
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
	if wc == nil || workContextExpired(wc, now) {
		return nil
	}
	return workContextClone(wc)
}

func setSessionWorkContext(sessionID string, wc *crewTeamWorkContext) bool {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return false
	}
	clean := workContextSanitize(wc)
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
		snapshot[k] = workContextClone(v)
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
		if v == nil || workContextExpired(v, now) {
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
)

// detectTurnGitBranch inspects paths touched by THIS turn's tool calls (file
// edits, shell `-C <dir>`, `cd <dir>`, `git worktree add <dir>`), walks up to
// the nearest .git file/dir and reads HEAD directly (no subprocess, handles
// linked worktrees). Main/master branches are ignored so parallel worktree tabs
// never collide on the project root.
func detectTurnGitBranch(rawToolTexts []string, rootDir string) (repo, branch string) {
	checkouts := detectTurnGitCheckouts(rawToolTexts, rootDir)
	if len(checkouts) == 0 {
		return "", ""
	}
	return checkouts[0].repo, checkouts[0].branch
}

// readGitCheckoutBranchAndRepo walks up from dir (at most workContextMaxWalkDepth
// levels) to locate .git (directory or linked-worktree file) and reads HEAD +
// remote origin URL directly from disk.
func readGitCheckoutBranchAndRepo(dir string) (repo, branch string) {
	co, ok := inspectGitCheckout(dir)
	if !ok {
		return "", ""
	}
	return co.repo, co.branch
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

func turnCheckoutPR(linked []linkedPullRequest, checkouts []detectedGitCheckout) *linkedPullRequest {
	for _, co := range checkouts {
		for i := range linked {
			if strings.EqualFold(co.repo, linked[i].Repository) && co.branch != "" && co.branch == linked[i].Branch {
				return &linked[i]
			}
		}
	}
	// A single link still supplies reply metadata after a worktree is removed;
	// it cannot on its own produce a Same branch warning.
	if len(checkouts) == 0 && len(linked) == 1 {
		return &linked[0]
	}
	return nil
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

	// GitHub may link several PRs mentioned in tool output. Only a matching
	// checkout can disambiguate them; open status is not evidence of ownership.
	checkouts := detectTurnGitCheckouts(toolTexts, roots.Files)
	chosen := turnCheckoutPR(linked, checkouts)
	if chosen == nil && len(linked) > 0 {
		log.Printf("[WORK_CONTEXT] event=ignored session=%s reason=no_matching_checkout linked=%d checkouts=%d", snapshot.sessionID, len(linked), len(checkouts))
	}
	next := &crewTeamWorkContext{}
	if prev != nil {
		next = workContextClone(prev)
	}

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
	} else if len(checkouts) > 0 {
		// No PR in this turn: use the newest non-default worktree/feature branch touched by THIS chat.
		repo, branch := checkouts[0].repo, checkouts[0].branch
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

	// A turn that touched no checkout keeps the last branch only while that checkout is still on it: a removed
	// worktree or a switch back to main clears it, with its PR and issue (#5349: a card kept a removed worktree's
	// branch and issue for hours).
	outcome := "kept"
	if chosen == nil && len(checkouts) == 0 && next.Branch != "" {
		if dir := sessionCheckoutDir(snapshot.sessionID, next.Repo); dir != "" {
			if co, ok := inspectGitCheckout(dir); !ok || !strings.EqualFold(co.branch, next.Branch) {
				outcome = "cleared_branch_gone"
				next.Branch, next.IssueRef, next.IssueURL = "", "", ""
				next.PRNumber, next.PRTitle, next.PRState, next.PRURL, next.CIState = 0, "", "", "", ""
			}
		}
	}
	if chosen != nil {
		outcome = "pr"
	} else if len(checkouts) > 0 {
		outcome = "checkout"
	}
	logOnChange("work_context_turn:"+snapshot.sessionID, "[WORK_CONTEXT] event=turn session=%s outcome=%s checkouts=%d repo=%q branch=%q", snapshot.sessionID, outcome, len(checkouts), next.Repo, next.Branch)
	if outcome == "cleared_branch_gone" {
		if setSessionWorkContext(snapshot.sessionID, nil) {
			log.Printf("[WORK_CONTEXT] event=cleared session=%s reason=branch_gone", snapshot.sessionID)
		}
		return
	}

	// Update unified local checkout -> touched files cache (ephemeral in-memory only).
	settledRepo := ""
	if next.PRState == "merged" || next.PRState == "closed" {
		settledRepo = next.Repo
	}
	recordSessionTurnCheckouts(ctx, snapshot.sessionID, roots.Files, checkouts, settledRepo, now)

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

	if workContextEmpty(next) {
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
	return workContextSanitize(&crewTeamWorkContext{
		Repo:      strings.TrimSpace(repo),
		Branch:    branch,
		UpdatedAt: updatedAt,
	})
}

// --- Team projection & admission (never exposes Only-me to teammates) ---

// crewTeamTracker is the web address of the issue tracker this Team agreed on: "tracker" in release-process.json in
// its shared folder (the Ship it page's file). Empty when the Team agreed on none.
func crewTeamTracker(team crewTeam) string {
	if !team.On {
		return ""
	}
	root, err := crewTeamFilesRootFor(team)
	if err != nil {
		return ""
	}
	tracker := ""
	for _, folder := range append([]string{"."}, team.Folder.Folders...) {
		f, err := openCrewTeamFile(root, path.Join(folder, "release-process.json"))
		if err != nil {
			continue
		}
		var process struct {
			Tracker string `json:"tracker"`
		}
		err = json.NewDecoder(io.LimitReader(f, 256<<10)).Decode(&process)
		f.Close()
		if err == nil {
			tracker = sanitizeWorkContextURL(process.Tracker)
			break
		}
	}
	logOnChangeEvery("team_tracker:"+team.ProjectID, logOnChangeSteady, "[WORK_CONTEXT] event=team_tracker project=%s set=%t", team.ProjectID, tracker != "")
	return tracker
}

// issueInTracker: the issue's address is under the tracker's, for example https://linear.app/acme or
// https://github.com/acme/app/issues.
func issueInTracker(issue, tracker string) bool {
	i, err := url.Parse(issue)
	t, terr := url.Parse(tracker)
	if err != nil || terr != nil || t.Host == "" || !strings.EqualFold(i.Host, t.Host) {
		return false
	}
	base := strings.ToLower(strings.TrimRight(t.Path, "/")) + "/"
	return strings.HasPrefix(strings.ToLower(i.Path)+"/", base)
}

// crewTeamAgentWorkContexts resolves the viewer-admitted work context for each
// agent in a Team read. Unlike chat previews (which require Full chat / Chat
// together), work context is metadata-only (repo, branch, issue, PR, CI) and is
// shown for all In-team agents (including Agent only), plus the viewer's own
// agents. Only-me agents are never exposed to teammates, even from cached Mac
// tab snapshots.
func crewTeamAgentWorkContexts(ctx context.Context, team crewTeam, viewer string) func(string, crewTeamAgent) *crewTeamWorkContext {
	now := time.Now()
	trackers := crewTeamTrackers(team, now)
	githubToken := ""
	if rec, _ := projectGitHubConnection(ctx, team.OwnerID, team.ProjectID); rec != nil {
		githubToken = githubTokenValue(rec)
	}
	enriched := 0
	return func(person string, agent crewTeamAgent) *crewTeamWorkContext {
		own := person == viewer
		if !own {
			registered, ok := team.Agents[agent.ID]
			if !team.On || !ok || !team.withProjectRecord(registered).canRead(viewer) || registered.OwnerID != person || registered.ChatKey != agent.ChatKey || !team.member(person) {
				return nil
			}
		}
		wc := agent.WorkContext
		if wc == nil && agent.Place != "mac" && agent.sessionID != "" {
			wc = getSessionWorkContext(agent.sessionID, now)
		}
		clean := workContextSanitize(wc)
		if clean == nil || workContextExpired(clean, now) {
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
		if workContextExpired(clean, now) {
			return nil
		}
		noteCrewTeamIssueLink(team.ProjectID, person, clean.IssueURL, now)
		clean.TeamIssue = issueInTeamTrackers(clean.IssueURL, trackers)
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
			if agent.OwnerID == userID && agent.Tab == tab && agent.pairedWithWholeTeam() {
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
		if clean := workContextSanitize(wc); clean != nil && !workContextExpired(clean, now) {
			out[row.ConversationKey] = clean
		}
	}
	return out
}
