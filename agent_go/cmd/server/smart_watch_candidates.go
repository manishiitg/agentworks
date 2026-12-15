package server

import (
	"context"
	"errors"
	"log"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/cmd/server/services"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
)

const smartWatchMaxHints = 5

// smartWatchSources returns read-only destination discovery inputs for Smart Watchers (#8433):
// connected, authorized integration names for this project owner ("Slack", "GitHub", "Gmail"),
// paired with brief safe Team context hints (approved channel names / owner/repo refs) when
// available. It never reads external messages, login details or secret values, and fails closed
// to an empty slice when the caller is not the project/chat owner or has no watchable sources.
func (api *StreamingAPI) smartWatchSources(ctx context.Context, user, project, chatKey string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	user = strings.TrimSpace(user)
	project = strings.TrimSpace(project)
	chatKey = strings.TrimSpace(chatKey)
	if api == nil || user == "" || project == "" {
		return []string{}, nil
	}
	if !activeMCPPerson(user) {
		log.Printf("[SMART_WATCHER] event=sources_refused project=%s user=%s chat=%s reason=account_inactive", project, user, chatKey)
		return []string{}, nil
	}

	projectID, workspacePath, ok, reason, err := api.smartWatchOwnerProject(ctx, user, project, chatKey)
	if err != nil {
		return nil, err
	}
	if !ok {
		log.Printf("[SMART_WATCHER] event=sources_refused project=%s user=%s chat=%s reason=%s", firstNonEmptyTrimmed(projectID, project), user, chatKey, reason)
		return []string{}, nil
	}

	hasSlack := smartWatchHasSlack(ctx, user, workspacePath)
	hasGitHub := smartWatchHasGitHub(ctx, user, workspacePath)
	hasGmail := smartWatchHasGmail(user, workspacePath)

	if !hasSlack && !hasGitHub && !hasGmail {
		log.Printf("[SMART_WATCHER] event=sources project=%s user=%s slack=false github=false gmail=false slack_hints=0 repo_hints=0", projectID, user)
		return []string{}, nil
	}

	var slackHints, repoHints []string
	if hasSlack || hasGitHub {
		slackHints, repoHints = smartWatchTeamHints(user, projectID, hasSlack, hasGitHub)
	}

	out := make([]string, 0, 3)
	if hasSlack {
		if len(slackHints) > 0 {
			out = append(out, "Slack ("+strings.Join(slackHints, ", ")+")")
		} else {
			out = append(out, "Slack")
		}
	}
	if hasGitHub {
		if len(repoHints) > 0 {
			out = append(out, "GitHub ("+strings.Join(repoHints, ", ")+")")
		} else {
			out = append(out, "GitHub")
		}
	}
	if hasGmail {
		out = append(out, "Gmail")
	}

	log.Printf("[SMART_WATCHER] event=sources project=%s user=%s slack=%t github=%t gmail=%t slack_hints=%d repo_hints=%d",
		projectID, user, hasSlack, hasGitHub, hasGmail, len(slackHints), len(repoHints))
	return out, nil
}

// smartWatchOwnerProject resolves project strictly for its main owner and, when chatKey is given,
// verifies chatKey belongs to user in that exact project. Never creates or mutates project state.
func (api *StreamingAPI) smartWatchOwnerProject(ctx context.Context, user, project, chatKey string) (projectID, workspacePath string, ok bool, reason string, err error) {
	if isProjectWorkspacePath(project) {
		workspacePath = canonicalCrewWorkspaceRoot(project)
		if !crewProjectOwnedByCallerStrict(user, workspacePath) {
			return "", "", false, "not_owner", nil
		}
		if manifest, mErr := readCrewProjectManifests(ctx, crewProfileID, workspacePath); mErr == nil && strings.TrimSpace(manifest.ID) != "" {
			projectID = strings.TrimSpace(manifest.ID)
		} else {
			projectID = crewProjectIDOfRoot(workspacePath)
		}
	} else {
		profile := agentprofiles.Profile{ID: crewProfileID, Product: crewProfileID}
		if api.agentProfiles != nil {
			if resolved, rErr := api.agentProfiles.Resolve(crewProfileID, 0, user); rErr == nil {
				profile = resolved
			}
		} else if api.projectActions != nil && api.projectActions.registry != nil {
			if resolved, rErr := api.projectActions.registry.Resolve(crewProfileID, 0, user); rErr == nil {
				profile = resolved
			}
		}
		binding, bErr := readCrewProjectBinding(ctx, user, profile, project, "")
		if bErr != nil {
			if errors.Is(bErr, errCrewProjectUnavailable) || errors.Is(bErr, errProjectNotFound) {
				return "", "", false, "project_unavailable", nil
			}
			return "", "", false, "", bErr
		}
		if !binding.OwnedByCaller || binding.CoOwner || binding.OwnerID != sanitizeUserIDForPath(user) || !crewProjectOwnedByCallerStrict(user, binding.Binding.WorkspacePath) {
			return "", "", false, "not_owner", nil
		}
		workspacePath = canonicalCrewWorkspaceRoot(binding.Binding.WorkspacePath)
		projectID = firstNonEmptyTrimmed(crewResourceProjectID(binding.Binding.ConversationKey), project)
	}

	if projectID == "" || workspacePath == "" {
		return "", "", false, "project_unavailable", nil
	}

	if chatKey != "" {
		if chatProject := crewResourceProjectID(chatKey); chatProject != "" && chatProject != projectID {
			return projectID, "", false, "chat_project_mismatch", nil
		}
		doc, dErr := defaultProductConversationRegistryStore().directoryReadDocument(ctx, productConversationRegistryPath(user))
		if dErr != nil {
			return projectID, "", false, "", dErr
		}
		record, found := doc.Entries[productConversationRegistryEntryKey(crewProfileID, chatKey)]
		if !found || record.ConversationKey != chatKey {
			return projectID, "", false, "chat_not_owned", nil
		}
		if strings.TrimSpace(record.WorkspacePath) != "" && canonicalCrewWorkspaceRoot(record.WorkspacePath) != workspacePath {
			return projectID, "", false, "chat_workspace_mismatch", nil
		}
	}

	return projectID, workspacePath, true, "", nil
}

// smartWatchHasSlack checks whether user has an active personal Vault Slack workspace enabled for
// this project. It never inspects Slack bots, another person's Slack, or token values.
func smartWatchHasSlack(ctx context.Context, user, workspacePath string) bool {
	if !vaultConfigured() {
		return false
	}
	vaultCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	servers, chosenOnly, selErr := projectAppSelection(vaultCtx, workspacePath)
	if selErr != nil {
		return false
	}
	conns, err := ownVaultSlacks(vaultCtx, user)
	if err != nil {
		return false
	}
	activeID, _, _, isOff := resolvePersonalSlackForProject(vaultCtx, user, workspacePath, servers, chosenOnly, conns)
	if isOff || activeID == "" {
		return false
	}
	for _, c := range conns {
		if c.ID == activeID && c.Status == "active" {
			return true
		}
	}
	return false
}

// smartWatchHasGitHub checks whether this owner's project has a connected, authorized GitHub
// account. It never returns the login handle or credential value.
func smartWatchHasGitHub(ctx context.Context, user, workspacePath string) bool {
	rec, err := projectGitHubConnection(ctx, user, workspacePath)
	return err == nil && rec != nil && strings.TrimSpace(rec.Login) != ""
}

// smartWatchHasGmail checks whether user has a connected personal Gmail account with read access
// enabled for this project. It ignores company defaults, other users' accounts, and project-off.
func smartWatchHasGmail(user, workspacePath string) bool {
	svc := services.GetGmailService()
	if svc == nil {
		return false
	}
	scope := gmailToolScope(workspacePath)
	scope.UserID = user
	if conn, err := svc.ConnectionForScope("", scope); err == nil {
		return smartWatchGmailReadable(user, conn)
	}
	if _, source, _ := svc.ResolvePersonalProjectAccount(user, canonicalCrewWorkspaceRoot(workspacePath)); source == "off" {
		return false
	}
	for _, conn := range svc.ConnectionsUsableFrom(scope) {
		if smartWatchGmailReadable(user, conn) {
			return true
		}
	}
	return false
}

func smartWatchGmailReadable(user string, conn services.GmailConnection) bool {
	return conn.Personal &&
		conn.OwnerID == user &&
		conn.Enabled &&
		conn.Status == services.GmailConnectionConnected &&
		conn.AllowReadAccess &&
		services.GoogleScopesGrant(conn.Scopes, services.GmailReadonlyScope)
}

// smartWatchTeamHints collects brief, approved Slack channel names and GitHub owner/repo refs
// from existing Team context records the owner is already admitted to read.
func smartWatchTeamHints(user, projectID string, wantSlack, wantGitHub bool) (slackHints, repoHints []string) {
	teams := smartWatchAdmittedTeams(user, projectID)
	if len(teams) == 0 {
		return nil, nil
	}

	slackSeen := map[string]bool{}
	repoSeen := map[string]bool{}
	now := time.Now()

	for _, t := range teams {
		if wantGitHub && t.On {
			var trackerURLs []string
			for _, tracker := range crewTeamTrackers(t, now) {
				trackerURLs = append(trackerURLs, tracker.URL)
			}
			for _, src := range teamGitHubSources(t.Repos, trackerURLs) {
				repo := strings.ToLower(strings.TrimSpace(src.Title))
				if validGitHubRepo(repo) && !repoSeen[repo] {
					repoSeen[repo] = true
					repoHints = append(repoHints, repo)
				}
			}
		}

		dir, err := crewTeamDir(t.ProjectID)
		if err != nil {
			continue
		}
		book, err := readTeamSources(dir)
		if err != nil {
			continue
		}
		for _, src := range book.Sources {
			if wantSlack && src.Kind == "Slack" {
				if ch := safeSmartWatchSlackHint(src.Title, src.URL); ch != "" && !slackSeen[ch] {
					slackSeen[ch] = true
					slackHints = append(slackHints, ch)
				}
			}
			if wantGitHub && src.Kind == "GitHub" {
				if repo := safeSmartWatchGitHubRepo(src.URL); repo != "" && !repoSeen[repo] {
					repoSeen[repo] = true
					repoHints = append(repoHints, repo)
				}
			}
		}
	}

	sort.Strings(slackHints)
	sort.Strings(repoHints)
	if len(slackHints) > smartWatchMaxHints {
		slackHints = slackHints[:smartWatchMaxHints]
	}
	if len(repoHints) > smartWatchMaxHints {
		repoHints = repoHints[:smartWatchMaxHints]
	}
	return slackHints, repoHints
}

func smartWatchAdmittedTeams(user, projectID string) []crewTeam {
	claims := &UserClaims{UserID: user}
	seen := map[string]bool{}
	var teams []crewTeam
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			return
		}
		t, err := crewChecklistTeam(claims, id, false)
		if err != nil {
			return
		}
		seen[id] = true
		teams = append(teams, t)
	}
	add(projectID)
	for _, linked := range crewTeamsJoinedByRecord(projectID) {
		add(linked.ProjectID)
	}
	sort.Slice(teams, func(i, j int) bool { return teams[i].ProjectID < teams[j].ProjectID })
	return teams
}

// safeSmartWatchSlackHint extracts a normalized #channel name from a saved Team context Slack
// source. It rejects DMs, non-Slack URLs, titles containing emails/URLs/tokens, and freeform prose.
func safeSmartWatchSlackHint(title, rawURL string) string {
	if !isSafeSmartWatchSlackChannelURL(rawURL) {
		return ""
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return ""
	}
	lower := strings.ToLower(title)
	for _, forbidden := range []string{"\n", "\r", "\t", "://", "@", "xox", "ghp_", "gho_", "sk-", "bearer ", "token"} {
		if strings.Contains(lower, forbidden) {
			return ""
		}
	}
	if strings.HasPrefix(lower, "dm ") || strings.HasPrefix(lower, "dm:") || strings.HasPrefix(lower, "direct message") {
		return ""
	}
	// Prefer an explicit #channel token inside a longer label (e.g. "#releases — Release alerts").
	for _, field := range strings.Fields(title) {
		trimmed := strings.TrimLeft(field, "([\"'")
		if strings.HasPrefix(trimmed, "#") {
			candidate := strings.TrimRight(strings.TrimPrefix(trimmed, "#"), ",.;:)!?\"'")
			if isSafeSmartWatchChannelSlug(candidate) {
				return "#" + strings.ToLower(candidate)
			}
		}
	}
	// Otherwise accept a single bare channel slug (e.g. "deploy-alerts").
	candidate := strings.TrimPrefix(title, "#")
	if isSafeSmartWatchChannelSlug(candidate) {
		return "#" + strings.ToLower(candidate)
	}
	return ""
}

func isSafeSmartWatchSlackChannelURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if !strings.HasSuffix(host, ".slack.com") {
		return false
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	channelID := ""
	switch {
	case len(parts) >= 2 && parts[0] == "archives":
		channelID = parts[1]
	case len(parts) >= 3 && parts[0] == "client":
		channelID = parts[2]
	default:
		return false
	}
	// Only public (C) or private (G) channels; reject 1:1 DMs (D) and user IDs (U).
	if len(channelID) < 5 || len(channelID) > 32 || (channelID[0] != 'C' && channelID[0] != 'G') {
		return false
	}
	for i := 1; i < len(channelID); i++ {
		c := channelID[i]
		if !((c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

func isSafeSmartWatchChannelSlug(s string) bool {
	if len(s) == 0 || len(s) > 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.'
		if !ok {
			return false
		}
		if i == 0 && (c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

// safeSmartWatchGitHubRepo extracts a validated lowercase owner/repo from a direct HTTPS GitHub URL.
func safeSmartWatchGitHubRepo(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || !strings.EqualFold(u.Hostname(), "github.com") {
		return ""
	}
	parts := strings.Split(strings.Trim(u.EscapedPath(), "/"), "/")
	if len(parts) < 2 {
		return ""
	}
	repo := strings.ToLower(parts[0] + "/" + parts[1])
	if !validGitHubRepo(repo) || strings.HasPrefix(repo, "local/") {
		return ""
	}
	return repo
}
