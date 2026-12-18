package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/brainrepo"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspaceref"
	"github.com/manishiitg/mcpagent/executor"
)

// Personal GitHub Brain sources (#9031, One Brain panel):
// Each authenticated user may attach private personal GitHub Knowledge Base repositories
// strictly for their own use. Personal sources:
//   - live in a per-user state file (never project manifests, Team context, Org config, or MEMORY.md)
//   - never grant project/Team/Org membership or GitHub access
//   - never appear in shared chats, shared tools, Landlock/Seatbelt native mounts, system prompts,
//     Catch up, Team panel views, external MCP/CLI calls, workflows, bots, schedules, or delegation
//   - are surfaced ONLY to the authenticated viewer in GET/POST /api/brain-repos,
//     POST /api/brain-repos/search, and in agent chats proven strictly private (viewer-only).

const (
	brainSourcePersonal        = "personal"
	personalBrainReposDir      = "personal-brain-repos"
	maxPersonalBrainRepos      = 50
	personalBrainDescMaxRunes  = 200
)

type personalBrainRepo struct {
	Repo        string `json:"repo"`
	Description string `json:"description,omitempty"`
	AddedAt     string `json:"added_at,omitempty"`
}

type personalBrainReposState struct {
	Repos []personalBrainRepo `json:"repos"`
}

var personalBrainStoreLocks sync.Map // filepath -> *sync.Mutex

func personalBrainLockFor(path string) *sync.Mutex {
	if v, ok := personalBrainStoreLocks.Load(path); ok {
		return v.(*sync.Mutex)
	}
	mu := &sync.Mutex{}
	actual, _ := personalBrainStoreLocks.LoadOrStore(path, mu)
	return actual.(*sync.Mutex)
}

func personalBrainReposPath(userID string) (string, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return "", errors.New("authenticated user is required")
	}
	if userID == "default" && IsMultiUserMode() {
		return "", errors.New("authenticated user is required")
	}
	state, err := workflowCLIStateRoot()
	if err != nil || strings.TrimSpace(state) == "" {
		return "", errors.New("personal Brain storage is unavailable")
	}
	sum := sha256.Sum256([]byte(userID))
	return filepath.Join(state, personalBrainReposDir, hex.EncodeToString(sum[:16])+".json"), nil
}

func normalizePersonalBrainRepos(in []personalBrainRepo) []personalBrainRepo {
	if len(in) == 0 {
		return []personalBrainRepo{}
	}
	seen := make(map[string]bool, len(in))
	out := make([]personalBrainRepo, 0, len(in))
	for _, item := range in {
		slug, err := brainrepo.NormalizeRepoSlug(item.Repo)
		if err != nil {
			continue
		}
		key := strings.ToLower(slug)
		if seen[key] {
			continue
		}
		seen[key] = true
		desc := strings.TrimSpace(item.Description)
		if utf8.RuneCountInString(desc) > personalBrainDescMaxRunes {
			runes := []rune(desc)
			desc = strings.TrimSpace(string(runes[:personalBrainDescMaxRunes]))
		}
		out = append(out, personalBrainRepo{
			Repo:        slug,
			Description: desc,
			AddedAt:     strings.TrimSpace(item.AddedAt),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Repo) < strings.ToLower(out[j].Repo)
	})
	return out
}

func readPersonalBrainReposLocked(path string) ([]personalBrainRepo, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return []personalBrainRepo{}, nil
	}
	if err != nil {
		return nil, err
	}
	var st personalBrainReposState
	if err := json.Unmarshal(raw, &st); err != nil {
		return []personalBrainRepo{}, nil
	}
	return normalizePersonalBrainRepos(st.Repos), nil
}

// personalBrainRepos returns the authenticated viewer's own personal GitHub Brain repositories.
// Pure local read; never returns another user's repos and never blocks on HTTP.
func personalBrainRepos(userID string) []personalBrainRepo {
	path, err := personalBrainReposPath(userID)
	if err != nil {
		return nil
	}
	mu := personalBrainLockFor(path)
	mu.Lock()
	defer mu.Unlock()
	repos, err := readPersonalBrainReposLocked(path)
	if err != nil {
		return nil
	}
	return repos
}

func personalBrainRepoSlugs(items []personalBrainRepo) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, item.Repo)
	}
	return out
}

func addPersonalBrainRepo(userID, rawRepo, description string) ([]personalBrainRepo, string, error) {
	slug, err := brainrepo.NormalizeRepoSlug(rawRepo)
	if err != nil {
		return nil, "", err
	}
	path, err := personalBrainReposPath(userID)
	if err != nil {
		return nil, "", err
	}
	desc := strings.TrimSpace(description)
	if utf8.RuneCountInString(desc) > personalBrainDescMaxRunes {
		return nil, "", fmt.Errorf("keep personal Brain description under %d characters", personalBrainDescMaxRunes)
	}

	mu := personalBrainLockFor(path)
	mu.Lock()
	defer mu.Unlock()

	current, err := readPersonalBrainReposLocked(path)
	if err != nil {
		return nil, "", err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	updated := false
	for i := range current {
		if strings.EqualFold(current[i].Repo, slug) {
			current[i].Repo = slug
			if desc != "" {
				current[i].Description = desc
			}
			if current[i].AddedAt == "" {
				current[i].AddedAt = now
			}
			updated = true
			break
		}
	}
	if !updated {
		if len(current) >= maxPersonalBrainRepos {
			return nil, "", fmt.Errorf("you can attach at most %d personal Brain repositories", maxPersonalBrainRepos)
		}
		current = append(current, personalBrainRepo{
			Repo:        slug,
			Description: desc,
			AddedAt:     now,
		})
	}
	current = normalizePersonalBrainRepos(current)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, "", err
	}
	if err := fsutil.WriteJSONAtomic(path, personalBrainReposState{Repos: current}, 0o600); err != nil {
		return nil, "", err
	}
	log.Printf("[BRAIN_REPO] event=personal_updated action=add repo=%s person=%s count=%d", slug, logUsernameForUserID(userID), len(current))
	return current, slug, nil
}

func removePersonalBrainRepo(userID, rawRepo string) ([]personalBrainRepo, string, bool, error) {
	slug, err := brainrepo.NormalizeRepoSlug(rawRepo)
	if err != nil {
		return nil, "", false, err
	}
	path, err := personalBrainReposPath(userID)
	if err != nil {
		return nil, "", false, err
	}

	mu := personalBrainLockFor(path)
	mu.Lock()
	defer mu.Unlock()

	current, err := readPersonalBrainReposLocked(path)
	if err != nil {
		return nil, "", false, err
	}
	next := make([]personalBrainRepo, 0, len(current))
	removed := false
	for _, item := range current {
		if strings.EqualFold(item.Repo, slug) {
			removed = true
			continue
		}
		next = append(next, item)
	}
	next = normalizePersonalBrainRepos(next)
	if removed {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, "", false, err
		}
		if err := fsutil.WriteJSONAtomic(path, personalBrainReposState{Repos: next}, 0o600); err != nil {
			return nil, "", false, err
		}
		log.Printf("[BRAIN_REPO] event=personal_updated action=remove repo=%s person=%s count=%d", slug, logUsernameForUserID(userID), len(next))
	}
	return next, slug, removed, nil
}

// effectiveBrainReposWithPersonal resolves standard Organization/Team/Project Knowledge Bases
// plus the authenticated viewer's private personal GitHub Brain repositories.
// Overlapping slugs are deduplicated case-insensitively: any shared source remains primary
// (organization > team > project), personal-only uses source="personal", and sources[] preserves
// every attached layer. NEVER call this for shared chats, native mounts, system prompts,
// Catch up, Team panel views, external MCP/CLI tools, or delegation.
func effectiveBrainReposWithPersonal(ctx context.Context, person, workspace string) []effectiveBrainRepo {
	base := effectiveBrainRepos(ctx, person, workspace)
	personal := personalBrainRepos(person)
	if len(personal) == 0 {
		return base
	}

	byKey := make(map[string]*effectiveBrainRepo, len(base)+len(personal))
	order := make([]string, 0, len(base)+len(personal))
	for i := range base {
		entry := base[i]
		entry.Sources = append([]string(nil), entry.Sources...)
		entry.AllowedTeams = append([]string(nil), entry.AllowedTeams...)
		entry.AllowedTeamNames = append([]string(nil), entry.AllowedTeamNames...)
		key := strings.ToLower(entry.Repo)
		byKey[key] = &entry
		order = append(order, key)
	}
	for _, p := range personal {
		slug, err := brainrepo.NormalizeRepoSlug(p.Repo)
		if err != nil {
			continue
		}
		key := strings.ToLower(slug)
		if existing, ok := byKey[key]; ok {
			hasPersonal := false
			for _, s := range existing.Sources {
				if s == brainSourcePersonal {
					hasPersonal = true
					break
				}
			}
			if !hasPersonal {
				existing.Sources = append(existing.Sources, brainSourcePersonal)
			}
			if existing.Description == "" && p.Description != "" {
				existing.Description = p.Description
			}
			continue
		}
		byKey[key] = &effectiveBrainRepo{
			Repo:        slug,
			Description: strings.TrimSpace(p.Description),
			Source:      brainSourcePersonal,
			Sources:     []string{brainSourcePersonal},
		}
		order = append(order, key)
	}

	out := make([]effectiveBrainRepo, 0, len(order))
	for _, key := range order {
		out = append(out, *byKey[key])
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Repo) < strings.ToLower(out[j].Repo)
	})
	return out
}

// buildBrainRepoUIItem constructs a BrainRepoItem while scrubbing cached on-disk mirror
// contents (local path, README excerpt, HEAD SHA, sync/index counts) whenever the caller
// does not currently have live GitHub pull access.
func buildBrainRepoUIItem(st brainrepo.RepoStatus, eff effectiveBrainRepo, acc brainrepo.AccessResult) brainRepoUIItem {
	item := brainRepoUIItem{
		Repo:             st.Repo,
		Description:      eff.Description,
		GitHubURL:        "https://github.com/" + st.Repo,
		Source:           eff.Source,
		Sources:          eff.Sources,
		Audience:         eff.Audience,
		AllowedTeams:     eff.AllowedTeams,
		AllowedTeamNames: eff.AllowedTeamNames,
		Access:           acc,
	}
	if acc.Pull {
		item.LocalPath = st.LocalPath
		item.ReadmeSummary = st.ReadmeSummary
		item.HeadSHA = st.HeadSHA
		item.LastSyncedAt = st.LastSyncedAt
		item.Synced = st.Synced
		item.FTSDocCount = st.FTSDocCount
	}
	return item
}

// brainViewerPanelClaimsAllowed ensures /api/brain-repos and /api/brain-repos/search can only
// be called by a signed-in person's own browser/app session, never via an agent bridge token,
// PAT, MCP/CLI OAuth token, bot route, execution principal, or scoped preview token.
func brainViewerPanelClaimsAllowed(r *http.Request, claims *UserClaims) (bool, string) {
	if claims == nil || strings.TrimSpace(claims.UserID) == "" {
		return false, "unauthenticated"
	}
	if claims.AccessToken != nil {
		return false, "access_token_not_allowed"
	}
	if !websiteDeviceClaims(claims) || !plainSessionClaims(claims) {
		return false, "non_viewer_session_claims"
	}
	if r != nil {
		if ctxSess, _ := r.Context().Value(common.ChatSessionIDKey).(string); strings.TrimSpace(ctxSess) != "" {
			return false, "bridge_session_context"
		}
		if auth := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(auth, "Bearer ") {
			tok := strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
			if _, ok := common.VerifyBridgeToken(tok); ok {
				return false, "bridge_token_not_allowed"
			}
		}
	}
	return true, ""
}

// brainWorkspaceAccessibleForCaller fails closed when a multi-user caller names a workspace
// they are not admitted to read. Single-user local installations belong to the local owner.
func brainWorkspaceAccessibleForCaller(ctx context.Context, claims *UserClaims, workspace string) (bool, string) {
	if claims == nil || strings.TrimSpace(claims.UserID) == "" {
		return false, "unauthenticated"
	}
	person := strings.TrimSpace(claims.UserID)
	workspace = strings.TrimSpace(workspace)
	if workspace == "" {
		return true, ""
	}
	if IsLocalMode() && !IsMultiUserMode() {
		return true, ""
	}
	if isWorkflowWorkspaceRoot(workspace) {
		access, _ := workflowAccessForWorkspacePath(ctx, claims, workspace)
		if access == WorkflowAccessNone {
			return false, "workflow_not_admitted"
		}
		return true, ""
	}
	if isCrewProjectPath(workspace) {
		if crewProjectOwnedByCaller(person, workspace) || crewIsProjectUser(workspace, person) {
			return true, ""
		}
		if projectID := brainRepoProjectID(workspace); projectID != "" {
			if crewServerOnlineTeamMember(projectID, person) {
				return true, ""
			}
			if team, err := readCrewTeamReadOnly(projectID); err == nil {
				if team.OwnerID == person || team.member(person) || crewTeamReachOpen(team, person) {
					return true, ""
				}
			}
		}
		return false, "project_not_admitted"
	}
	if ref, ok := workspaceref.Parse(filepath.ToSlash(workspace)); ok && ref.HasOwner() && ref.OwnedBy(person) {
		return true, ""
	}
	return false, "workspace_not_admitted"
}

type privateBrainTurnMeta struct {
	UserID          string
	Workspace       string
	ConversationKey string
}

// privateBrainTurns tracks active chat sessions whose current turn was proven at turn start
// to be a direct interactive turn typed by the owner (never shared asks, bots, schedules,
// webhooks, delegations, subagents, or workflow runs). Live chat-audience checks still run
// on every tool invocation so pairing or co-owner changes take effect immediately.
var privateBrainTurns sync.Map // sessionID -> privateBrainTurnMeta

// isDirectPrivateBrainTurn reports whether this turn's provenance is strictly an interactive
// turn typed directly by userID in a non-workflow chat (never a teammate ask, bot, schedule,
// webhook, workflow, agent-to-agent message, child/subagent, or project-agent session).
func isDirectPrivateBrainTurn(ctx context.Context, req QueryRequest, sessionID, userID string, readOnly, askOnly bool) bool {
	sessionID = strings.TrimSpace(sessionID)
	userID = strings.TrimSpace(userID)
	if sessionID == "" || userID == "" {
		return false
	}
	if readOnly || askOnly || req.PinRunMode {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(req.AgentMode), "workflow") || isWorkflowWorkspaceRoot(req.SelectedFolder) {
		return false
	}
	if projectAgentSession(req.AgentProfileConversationKey, sessionID) {
		return false
	}
	if strings.TrimSpace(req.SharedAgentSender) != "" ||
		req.AgentMessageFromOtherPerson ||
		strings.TrimSpace(req.AgentMessageInbox) != "" ||
		strings.TrimSpace(req.AgentMessageID) != "" ||
		strings.TrimSpace(req.CrewGuestCaller) != "" ||
		req.TeammateBtw ||
		req.worker != nil {
		return false
	}
	if strings.TrimSpace(req.BotPlatform) != "" ||
		req.IsAutoNotification ||
		strings.TrimSpace(req.ParentSessionID) != "" ||
		strings.TrimSpace(req.SessionKind) != "" ||
		isScheduledCrewChatDelivery(ctx) ||
		isScheduledSessionIdentity(sessionID, req.TriggeredBy) ||
		ctx.Value(directWebhookExecutionKey{}) != nil {
		return false
	}
	if askedBy := strings.TrimSpace(req.AskedBy); askedBy != "" && askedBy != userID {
		return false
	}
	if strings.HasPrefix(sessionID, "bot-") ||
		strings.HasPrefix(sessionID, "schedule-") ||
		strings.HasPrefix(sessionID, "wfrun_") {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(req.TriggeredBy)) {
	case "", "manual", "interactive":
		return true
	default:
		return false
	}
}

func markPrivateBrainTurn(sessionID, userID, workspace, conversationKey string, allowed bool) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return
	}
	if allowed && strings.TrimSpace(userID) != "" && !isWorkflowWorkspaceRoot(workspace) {
		privateBrainTurns.Store(sessionID, privateBrainTurnMeta{
			UserID:          strings.TrimSpace(userID),
			Workspace:       canonicalCrewWorkspaceRoot(workspace),
			ConversationKey: strings.TrimSpace(conversationKey),
		})
		return
	}
	privateBrainTurns.Delete(sessionID)
}

func resolveToolSessionID(ctx context.Context, boundSessionID string) (string, bool) {
	bound := strings.TrimSpace(boundSessionID)
	ctxSess := strings.TrimSpace(executor.SessionIDFromContext(ctx))
	if ctxSess == "" {
		if v, ok := ctx.Value(common.ChatSessionIDKey).(string); ok {
			ctxSess = strings.TrimSpace(v)
		}
	}
	if bound != "" && ctxSess != "" && bound != ctxSess {
		return "", false
	}
	if ctxSess != "" {
		return ctxSess, true
	}
	return bound, bound != ""
}

// privatePersonalBrainAllowed proves live that the calling agent tool invocation is running
// in a strictly viewer-only private chat of caller. Fails closed on any ambiguity:
//   - turn must be marked direct private interactive for (sessionID, caller, workspace)
//   - chat must belong to caller and pass teamCatchUpChatViewerOnly (unpaired, not shared,
//     not readable by any co-owner peer via #8491 crewCoOwnerReadsChat)
func privatePersonalBrainAllowed(ctx context.Context, caller, boundSessionID, workspace string) (bool, string) {
	caller = strings.TrimSpace(caller)
	if caller == "" || (caller == "default" && IsMultiUserMode()) {
		return false, "unauthenticated"
	}
	if isWorkflowWorkspaceRoot(workspace) {
		return false, "workflow_session"
	}
	sessionID, ok := resolveToolSessionID(ctx, boundSessionID)
	if !ok || sessionID == "" {
		return false, "missing_session"
	}
	rawMeta, ok := privateBrainTurns.Load(sessionID)
	if !ok {
		return false, "not_private_turn"
	}
	meta, ok := rawMeta.(privateBrainTurnMeta)
	if !ok || meta.UserID != caller {
		return false, "session_owner_mismatch"
	}
	wantWS := canonicalCrewWorkspaceRoot(workspace)
	if meta.Workspace != "" && wantWS != "" && meta.Workspace != wantWS {
		return false, "workspace_mismatch"
	}
	if projectAgentSession(meta.ConversationKey, sessionID) {
		return false, "project_agent_session"
	}

	projectID := brainRepoProjectID(workspace)
	if projectID == "" {
		// Standalone local non-Crew folder on single-user Mac has no Team or co-owners.
		if IsLocalMode() && !IsMultiUserMode() {
			return true, ""
		}
		return false, "unverified_workspace"
	}

	team, teamErr := readCrewTeam(projectID)
	hasTeam := teamErr == nil
	coOwnerPeers := crewCoOwnerReadPeerIDs(projectID, caller)

	// Look up the caller's own conversation record for this exact sessionID.
	doc, docErr := readCrewConversationRegistryDocScoped(ctx, caller)
	var matchedRecord *ProductConversationRecord
	if docErr == nil {
		for _, rec := range doc.Entries {
			if rec.ProfileID != crewProfileID || strings.TrimSpace(rec.SessionID) != sessionID {
				continue
			}
			recProject := crewResourceProjectID(rec.ConversationKey)
			recWS := canonicalCrewWorkspaceRoot(rec.WorkspacePath)
			if recProject != projectID && (wantWS == "" || recWS != wantWS) {
				continue
			}
			recCopy := rec
			matchedRecord = &recCopy
			break
		}
	}

	chatKey := ""
	if matchedRecord != nil {
		chatKey = strings.TrimSpace(matchedRecord.ConversationKey)
	} else if meta.ConversationKey != "" {
		chatKey = meta.ConversationKey
	}

	var reg crewTeamRegisteredAgent
	registered := false
	if hasTeam {
		if chatKey != "" {
			reg, registered = team.registeredAgent(caller, chatKey)
		}
		if !registered {
			for _, candidate := range team.Agents {
				if candidate.OwnerID != caller {
					continue
				}
				if candidate.ID == sessionID || candidate.ChatKey == sessionID || (chatKey != "" && (candidate.ID == chatKey || candidate.ChatKey == chatKey)) {
					reg = candidate
					registered = true
					break
				}
			}
		}
	}

	// On server/multi-user installations, fail closed if we cannot verify a concrete
	// conversation record belonging to caller in this project.
	if (!IsLocalMode() || IsMultiUserMode()) && matchedRecord == nil {
		if len(coOwnerPeers) > 0 {
			return false, "co_owner_reads_chat"
		}
		return false, "unverified_chat"
	}
	// On single-user local installations with an active Team, fail closed if we cannot
	// locate the chat record or team registration to verify it is unpaired.
	if IsLocalMode() && !IsMultiUserMode() && matchedRecord == nil && !registered {
		if hasTeam && team.On {
			return false, "unverified_team_chat"
		}
		return true, ""
	}

	if chatKey == "" && matchedRecord == nil && !registered {
		return false, "unverified_chat"
	}
	if matchedRecord == nil && registered {
		// Use registered agent check directly.
		if viewerOnly, reason := teamCatchUpChatViewerOnly(projectID, caller, team, hasTeam, reg, true, nil, coOwnerPeers, time.Now().UTC()); !viewerOnly {
			return false, reason
		}
		return true, ""
	}
	if viewerOnly, reason := teamCatchUpChatViewerOnly(projectID, caller, team, hasTeam, reg, registered, matchedRecord, coOwnerPeers, time.Now().UTC()); !viewerOnly {
		return false, reason
	}
	return true, ""
}

func logPersonalBrainExclusion(sessionID, person, reason string) {
	logOnChange(
		"personal_brain_excl|"+sessionID+"|"+person+"|"+reason,
		"[BRAIN_REPO] event=private_context_excluded session=%s person=%s reason=%s",
		sessionID, logUsernameForUserID(person), reason,
	)
}

func containsEffectiveBrainRepo(effective []effectiveBrainRepo, slug string) (effectiveBrainRepo, bool) {
	for _, item := range effective {
		if strings.EqualFold(item.Repo, slug) {
			return item, true
		}
	}
	return effectiveBrainRepo{}, false
}

// brainSyncFailureReason maps a mirror sync error to a bounded, privacy-safe log code
// so personal Brain logs never include raw git output, URLs, paths, or private repo details.
func brainSyncFailureReason(err error) string {
	if err == nil {
		return "none"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "sync_timeout"
	}
	if errors.Is(err, context.Canceled) {
		return "sync_canceled"
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "clone"):
		return "clone_failed"
	case strings.Contains(msg, "fetch"), strings.Contains(msg, "pull"):
		return "fetch_failed"
	case strings.Contains(msg, "reset"):
		return "reset_failed"
	case strings.Contains(msg, "index"), strings.Contains(msg, "sqlite"):
		return "index_failed"
	case strings.Contains(msg, "invalid"):
		return "invalid_repo"
	default:
		return "sync_failed"
	}
}
