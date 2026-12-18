package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/mark3labs/mcp-go/mcp"
)

// Multi-Team Personal-Agent Catch Up over Private MCP (#8986).
// Pure-read cross-Team aggregation on the single unified /api/external/v1/mcp endpoint
// with zero server-side LLM calls, live admission per Team/project/chat, server-synced
// seen cutoffs (team_catch_up.go), and bounded server-issued seen_targets strictly scoped
// to the returned page.

const (
	personalMCPCatchUpFlag     = "personal_mcp_catchup"
	personalMCPCatchUpTool     = "catch_up"
	personalMCPMarkSeenTool    = "catch_up_mark_seen"
	personalMCPReadChatTool    = "read_chat"
	personalMCPCatchUpPageSize = 10
	personalMCPCatchUpMaxItems = 5
	personalMCPCatchUpMaxChats = 12
)

func personalMCPCatchUpOn() bool {
	return featureflags.On(personalMCPCatchUpFlag)
}

func isPersonalMCPTool(name string) bool {
	switch name {
	case personalMCPCatchUpTool, personalMCPMarkSeenTool, personalMCPReadChatTool,
		personalMCPWorkspaceMapTool, personalMCPSearchWorkTool, personalMCPReadArtifactTool, personalMCPAskAgentTool:
		return true
	default:
		return false
	}
}

func personalMCPBoolPtr(v bool) *bool { return &v }

func personalMCPToolAnnotations(readOnly, destructive, idempotent, openWorld bool) mcp.ToolAnnotation {
	return mcp.ToolAnnotation{
		ReadOnlyHint:    personalMCPBoolPtr(readOnly),
		DestructiveHint: personalMCPBoolPtr(destructive),
		IdempotentHint:  personalMCPBoolPtr(idempotent),
		OpenWorldHint:   personalMCPBoolPtr(openWorld),
	}
}

type personalMCPTopTool struct {
	Tool        externalTool
	Annotations mcp.ToolAnnotation
}

// personalMCPConnectionMode reports the connection's effective access mode for logging and
// session fingerprinting ("read_only" when strictly read-only, "read_act" otherwise).
func personalMCPConnectionMode(claims *UserClaims) string {
	if claims != nil && claims.AccessToken != nil {
		if claims.AccessToken.Allows(mcpReadOnlyScope) {
			return "read_only"
		}
		if !claims.AccessToken.Allows("crews:write") && !claims.AccessToken.Allows("runs:execute") && !claims.AccessToken.Allows("messages:send") && !claims.AccessToken.Allows("vault:manage") {
			return "read_only"
		}
	}
	return "read_act"
}

// personalMCPTopLevelTools returns the bounded set of first-class annotated tools exposed
// alongside get_api_spec/search_tools/call_tool on /api/external/v1/mcp when enabled.
func personalMCPTopLevelTools(claims *UserClaims, allowed []externalTool) []personalMCPTopTool {
	if !personalMCPCatchUpOn() {
		return nil
	}
	byName := make(map[string]externalTool, len(allowed))
	for _, tool := range allowed {
		byName[tool.Name] = tool
	}
	var out []personalMCPTopTool
	addReadOnly := func(name string) {
		if tool, ok := byName[name]; ok {
			out = append(out, personalMCPTopTool{
				Tool:        tool,
				Annotations: personalMCPToolAnnotations(true, false, true, false),
			})
		}
	}
	addReadOnly(personalMCPCatchUpTool)
	addReadOnly(personalMCPWorkspaceMapTool)
	addReadOnly(personalMCPSearchWorkTool)
	addReadOnly(personalMCPReadChatTool)
	addReadOnly(personalMCPReadArtifactTool)
	if personalMCPConnectionMode(claims) != "read_only" {
		if tool, ok := byName[personalMCPMarkSeenTool]; ok {
			out = append(out, personalMCPTopTool{
				Tool:        tool,
				Annotations: personalMCPToolAnnotations(false, false, true, false),
			})
		}
		if tool, ok := byName[personalMCPAskAgentTool]; ok {
			out = append(out, personalMCPTopTool{
				Tool:        tool,
				Annotations: personalMCPToolAnnotations(false, false, false, true),
			})
		}
	}
	return out
}

func personalMCPFingerprint(base string, top []personalMCPTopTool, mode string) string {
	parts := make([]string, 0, len(top)+2)
	parts = append(parts, base, "mode="+mode)
	for _, t := range top {
		parts = append(parts, t.Tool.Name)
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	return "aw1-" + hex.EncodeToString(sum[:12])
}

func personalMCPCatchUpDefinition(add func(string, string, bool, bool, map[string]any, ...string)) {
	add(
		personalMCPCatchUpTool,
		"Catch up across all your Teams in one pure-read call with zero server LLM calls. Returns grouped active Teams (needs_you, blockers, waiting, decisions, 1-line readable non-private active_chats with chat_id), collapsed quiet_teams, your Catch up prompt (default once plus any non-default per-project overrides), captured_until, and server-issued seen_targets strictly for returned items. Never modifies seen markers or reads private chats. Requires crews:read.",
		false,
		false,
		map[string]any{
			"team":          externalString("Team name/ID, project name/ID, or \"all\" (default) for every Team you belong to."),
			"since":         map[string]any{"type": "string", "enum": []any{"unread", "today", "7d"}, "description": "Time window: unread (default; uses your server seen markers with a 7-day floor for first-time viewers), today (last 24h), or 7d (last 7 days)."},
			"include_quiet": map[string]any{"type": "boolean", "description": "Default false: quiet Teams collapse into quiet_teams. Pass true to list them explicitly."},
			"format":        map[string]any{"type": "string", "enum": []any{"markdown", "json"}, "description": "Default markdown (compact low-token briefing with IDs); pass json for structured output."},
			"offset":        map[string]any{"type": "integer", "minimum": 0, "description": "Optional active-Team page offset (next_offset from a previous reply)."},
		},
	)
}

type personalMCPCatchUpRequest struct {
	Team         string
	Since        string
	IncludeQuiet bool
	Format       string
	Offset       int
}

type personalMCPCatchUpChat struct {
	ChatID        string `json:"chat_id"`
	PersonID      string `json:"person_id"`
	Person        string `json:"person"`
	Agent         string `json:"agent"`
	Summary       string `json:"summary,omitempty"`
	LastMessageAt string `json:"last_message_at,omitempty"`
	LastMessageMS int64  `json:"last_message_ms,omitempty"`
}

type personalMCPCatchUpTeam struct {
	ProjectID      string                   `json:"project_id"`
	ProjectName    string                   `json:"project_name"`
	TeamName       string                   `json:"team_name,omitempty"`
	PromptOverride string                   `json:"prompt_override,omitempty"`
	PromptSource   string                   `json:"prompt_source,omitempty"`
	NeedsYou       []companyTeamCatchUpTask `json:"needs_you,omitempty"`
	Blockers       []companyTeamCatchUpTask `json:"blockers,omitempty"`
	Waiting        []companyTeamCatchUpTask `json:"waiting,omitempty"`
	Decisions      []string                 `json:"decisions,omitempty"`
	Findings       []string                 `json:"findings,omitempty"`
	ActiveChats    []personalMCPCatchUpChat `json:"active_chats,omitempty"`
	More           string                   `json:"more,omitempty"`
	Quiet          bool                     `json:"quiet,omitempty"`
}

type personalMCPCatchUpReply struct {
	Team            string                     `json:"team"`
	Since           string                     `json:"since"`
	CapturedUntil   string                     `json:"captured_until"`
	CapturedUntilMS int64                      `json:"captured_until_ms"`
	Mode            string                     `json:"mode"`
	DefaultPrompt   string                     `json:"default_prompt"`
	ActiveTeams     []personalMCPCatchUpTeam   `json:"active_teams"`
	QuietTeams      []string                   `json:"quiet_teams,omitempty"`
	TotalTeams      int                        `json:"total_teams"`
	ActiveCount     int                        `json:"active_count"`
	QuietCount      int                        `json:"quiet_count"`
	NextOffset      int                         `json:"next_offset,omitempty"`
	SeenToken       string                      `json:"seen_token,omitempty"`
	SeenTargets     map[string]map[string]int64 `json:"seen_targets,omitempty"`
	Markdown        string                      `json:"markdown,omitempty"`
	Hint            string                     `json:"hint"`
}

type personalMCPAdmittedProject struct {
	ProjectID   string
	ProjectName string
	TeamName    string
	HasTeam     bool
	Team        crewTeam
}

func personalMCPNormalizeSince(raw string) (since string, overviewPeriod string) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "today", "day", "24h":
		return "today", "day"
	case "7d", "week":
		return "7d", "week"
	default:
		return "unread", "week"
	}
}

func personalMCPParseFormat(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), "json") {
		return "json"
	}
	return "markdown"
}

func (api *StreamingAPI) externalPersonalMCPCatchUpCall(w http.ResponseWriter, r *http.Request, args map[string]any) {
	claims := GetUserFromContext(r.Context())
	includeQuiet, _ := args["include_quiet"].(bool)
	req := personalMCPCatchUpRequest{
		Team:         firstNonEmptyTrimmed(externalArg(args, "team"), externalArg(args, "team_id")),
		Since:        firstNonEmptyTrimmed(externalArg(args, "since"), externalArg(args, "period")),
		IncludeQuiet: includeQuiet,
		Format:       externalArg(args, "format"),
		Offset:       externalInt(args, "offset", 0),
	}
	reply, refusal := api.personalMCPCatchUp(r.Context(), claims, req)
	if refusal != nil {
		externalError(w, refusal.status, refusal.code, refusal.message)
		return
	}
	externalJSON(w, reply)
}

func (api *StreamingAPI) personalMCPCatchUp(ctx context.Context, claims *UserClaims, req personalMCPCatchUpRequest) (personalMCPCatchUpReply, *companyTeamsRefusal) {
	viewer := ""
	if claims != nil {
		viewer = strings.TrimSpace(claims.UserID)
	}
	since, overviewPeriod := personalMCPNormalizeSince(req.Since)
	format := personalMCPParseFormat(req.Format)
	mode := personalMCPConnectionMode(claims)
	teamFilter := strings.TrimSpace(req.Team)
	if strings.EqualFold(teamFilter, "all") {
		teamFilter = ""
	}
	offset := max(req.Offset, 0)

	logDecision := func(total, active, quiet int, outcome, reason string) {
		log.Printf("[EXTERNAL_MCP_CATCHUP] event=catch_up viewer=%s teams=%d active_teams=%d quiet_teams=%d period=%s mode=%s outcome=%s reason=%s",
			logUsernameForUserID(viewer), total, active, quiet, since, mode, outcome, reason)
	}
	refuse := func(status int, reason, message string) (personalMCPCatchUpReply, *companyTeamsRefusal) {
		logDecision(0, 0, 0, "refused", reason)
		return personalMCPCatchUpReply{}, &companyTeamsRefusal{status: status, code: reason, message: message}
	}

	if claims == nil || viewer == "" || !crewTeamClaims(claims, "", false) {
		return refuse(http.StatusForbidden, "token_scope", "Sign in to your own AgentWorks account with crews:read to catch up.")
	}
	if !crewTeamAccountActive(viewer) {
		return refuse(http.StatusForbidden, "account_inactive", "Your AgentWorks account is inactive. Ask an administrator to restore access.")
	}

	admitted, allowedTeamNames, refusal := personalMCPCollectAdmittedProjects(ctx, claims, viewer, teamFilter)
	if refusal != nil {
		logDecision(0, 0, 0, "refused", refusal.code)
		return personalMCPCatchUpReply{}, refusal
	}

	now := time.Now().UTC()
	capturedUntilMS := now.UnixMilli()
	capturedUntilStr := now.Format(time.RFC3339)

	var store *agentMessageStore
	if s, err := readAgentMessageSnapshot(ctx); err == nil {
		store = &s
	}

	activeAll := make([]personalMCPCatchUpTeam, 0, len(admitted))
	quietNames := make([]string, 0)
	allSeenTargets := make(map[string]map[string]int64, len(admitted))

	for _, proj := range admitted {
		row, projSeen := personalMCPCatchUpProject(ctx, proj, viewer, since, overviewPeriod, now, capturedUntilMS, store)
		if row.Quiet {
			label := firstNonEmptyTrimmed(row.ProjectName, row.ProjectID)
			if row.TeamName != "" && !strings.EqualFold(row.TeamName, label) {
				label = row.TeamName + " / " + label
			}
			quietNames = append(quietNames, label)
			if req.IncludeQuiet {
				activeAll = append(activeAll, row)
			}
			continue
		}
		activeAll = append(activeAll, row)
		if len(projSeen) > 0 {
			allSeenTargets[row.ProjectID] = projSeen
		}
	}

	// Sort active teams deterministically: NeedsYou > Blockers > newest chat > name.
	sort.SliceStable(activeAll, func(i, j int) bool {
		a, b := activeAll[i], activeAll[j]
		if a.Quiet != b.Quiet {
			return !a.Quiet
		}
		if (len(a.NeedsYou) > 0) != (len(b.NeedsYou) > 0) {
			return len(a.NeedsYou) > 0
		}
		if (len(a.Blockers) > 0) != (len(b.Blockers) > 0) {
			return len(a.Blockers) > 0
		}
		return strings.ToLower(a.ProjectName) < strings.ToLower(b.ProjectName)
	})
	sort.Strings(quietNames)

	if offset >= len(activeAll) {
		offset = 0
	}
	end := min(len(activeAll), offset+personalMCPCatchUpPageSize)
	page := activeAll[offset:end]
	nextOffset := 0
	if end < len(activeAll) {
		nextOffset = end
	}

	// Strictly bound seen_targets to projects actually returned on THIS page (never skipped pages).
	returnedSeen := make(map[string]map[string]int64, len(page))
	for _, row := range page {
		if m, ok := allSeenTargets[row.ProjectID]; ok && len(m) > 0 {
			returnedSeen[row.ProjectID] = m
		}
	}
	seenToken := ""
	if len(returnedSeen) > 0 {
		seenToken = personalMCPStoreSeenReceipt(viewer, capturedUntilMS, returnedSeen)
	}

	displayTeam := "all"
	if teamFilter != "" {
		displayTeam = teamFilter
	}
	hint := "Pure read (0 writes, 0 server LLM calls). Lead with what needs the user, then blockers, waiting items, decisions, and active readable chats. For deeper detail on one chat, read that single chat by chat_id (never bulk dump). Keep quiet Teams collapsed into one line."
	if len(admitted) == 0 {
		if len(allowedTeamNames) == 0 {
			hint = "You are not in any active Teams yet. Ask a teammate to add you to a Team or project."
		} else {
			hint = "None of your Teams have active projects yet. Your Teams: " + strings.Join(allowedTeamNames, ", ") + "."
		}
	}
	if nextOffset > 0 {
		hint += " More active Teams follow at offset=" + fmt.Sprint(nextOffset) + "; skipped pages are excluded from seen_targets."
	}

	reply := personalMCPCatchUpReply{
		Team:            displayTeam,
		Since:           since,
		CapturedUntil:   capturedUntilStr,
		CapturedUntilMS: capturedUntilMS,
		Mode:            mode,
		DefaultPrompt:   teamCatchUpDefaultPrompt,
		ActiveTeams:     page,
		QuietTeams:      quietNames,
		TotalTeams:      len(admitted),
		ActiveCount:     len(activeAll),
		QuietCount:      len(quietNames),
		NextOffset:      nextOffset,
		SeenToken:       seenToken,
		SeenTargets:     returnedSeen,
		Hint:            hint,
	}
	if format == "markdown" {
		reply.Markdown = renderPersonalMCPCatchUpMarkdown(reply)
	}
	logDecision(len(admitted), len(activeAll), len(quietNames), "ok", "none")
	return reply, nil
}

// personalMCPCollectAdmittedProjects gathers every Team/project the viewer currently has live access to,
// merging Company Team linked projects and direct project Teams without duplicates.
func personalMCPCollectAdmittedProjects(ctx context.Context, claims *UserClaims, viewer, teamFilter string) ([]personalMCPAdmittedProject, []string, *companyTeamsRefusal) {
	ctx = crewroot.EnsureReadResolver(ctx, fsutil.WorkspaceDocsRoot())

	// 1. Collect Company Teams the caller belongs to (when enabled).
	companyTeamNames := []string{}
	byProject := map[string]*personalMCPAdmittedProject{}
	companyMatched := false

	if companyTeamsOn() && companyTeamsCanUse(claims) {
		allCompany, err := readCompanyTeams()
		if err == nil {
			mine := make([]companyTeam, 0, len(allCompany))
			for _, ct := range allCompany {
				if slices.Contains(ct.Members, viewer) {
					mine = append(mine, ct)
					companyTeamNames = append(companyTeamNames, ct.Name)
				}
			}
			slices.SortFunc(companyTeamNames, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })

			selectedTeams := mine
			if teamFilter != "" {
				at := slices.IndexFunc(allCompany, func(ct companyTeam) bool {
					return ct.ID == teamFilter || strings.EqualFold(ct.Name, teamFilter)
				})
				if at >= 0 {
					picked := allCompany[at]
					if !slices.Contains(picked.Members, viewer) {
						yours := "You aren't in any Teams yet."
						if len(companyTeamNames) > 0 {
							yours = "Your Teams: " + strings.Join(companyTeamNames, ", ") + "."
						}
						return nil, companyTeamNames, &companyTeamsRefusal{
							status:  http.StatusForbidden,
							code:    "not_in_team",
							message: "You aren't in the " + picked.Name + " Team, so there is no catch up on it for you. " + yours,
						}
					}
					selectedTeams = []companyTeam{picked}
					companyMatched = true
				} else {
					selectedTeams = nil
				}
			}

			if len(selectedTeams) > 0 {
				linkedByTeam := companyTeamsProjects(viewer)
				for _, ct := range selectedTeams {
					for _, p := range linkedByTeam[ct.ID] {
						if !p.CanOpen {
							continue
						}
						if existing, ok := byProject[p.ID]; ok {
							if existing.TeamName == "" {
								existing.TeamName = ct.Name
							}
							continue
						}
						byProject[p.ID] = &personalMCPAdmittedProject{
							ProjectID:   p.ID,
							ProjectName: firstNonEmptyTrimmed(p.Name, p.ID),
							TeamName:    ct.Name,
						}
					}
				}
			}
		}
	}

	// 2. Scan team-folders live with header-first admission (reusing crewTeamReachOpen).
	projectTeamNames := []string{}
	if root, err := crewroot.StateRoot(); err == nil {
		if entries, err := os.ReadDir(filepath.Join(root, "team-folders")); err == nil {
			for _, entry := range entries {
				if !entry.IsDir() {
					continue
				}
				hdr, raw, path, err := readCrewTeamHeaderRaw(entry.Name())
				if err != nil {
					continue
				}
				if !crewTeamReachOpen(hdr, viewer) {
					continue
				}
				team, err := decodeCrewTeamFull(entry.Name(), path, raw)
				if err != nil {
					continue
				}
				name := firstNonEmptyTrimmed(team.Name, team.ProjectID)
				projectTeamNames = append(projectTeamNames, name)
				if existing, ok := byProject[team.ProjectID]; ok {
					existing.HasTeam = true
					existing.Team = team
					if existing.ProjectName == "" || existing.ProjectName == team.ProjectID {
						existing.ProjectName = name
					}
					continue
				}
				// If a specific company Team was matched above, don't pull unrelated project Teams.
				if companyMatched {
					continue
				}
				if teamFilter != "" && !strings.EqualFold(team.ProjectID, teamFilter) && !strings.EqualFold(name, teamFilter) {
					continue
				}
				byProject[team.ProjectID] = &personalMCPAdmittedProject{
					ProjectID:   team.ProjectID,
					ProjectName: name,
					HasTeam:     true,
					Team:        team,
				}
			}
		}
	}

	// Deduplicate allowed Team names for self-correcting errors (caller's admitted Teams only).
	seenNames := map[string]bool{}
	allowedNames := make([]string, 0, len(companyTeamNames)+len(projectTeamNames))
	for _, n := range append(companyTeamNames, projectTeamNames...) {
		key := strings.ToLower(strings.TrimSpace(n))
		if key == "" || seenNames[key] {
			continue
		}
		seenNames[key] = true
		allowedNames = append(allowedNames, n)
	}
	slices.SortFunc(allowedNames, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })

	if teamFilter != "" && !companyMatched && len(byProject) == 0 {
		yours := "You aren't in any active Teams yet."
		if len(allowedNames) > 0 {
			yours = "Your Teams are: " + strings.Join(allowedNames, ", ") + "."
		}
		return nil, allowedNames, &companyTeamsRefusal{
			status:  http.StatusNotFound,
			code:    "team_not_found",
			message: fmt.Sprintf("Team %q not found. %s", teamFilter, yours),
		}
	}

	out := make([]personalMCPAdmittedProject, 0, len(byProject))
	for _, item := range byProject {
		if !item.HasTeam {
			if t, err := readCrewTeamCtx(ctx, item.ProjectID); err == nil && crewTeamReachOpen(t, viewer) {
				item.Team = t
				item.HasTeam = true
			}
		}
		// Final live admission guard: must be admitted either via crewTeamReachOpen or crewServerOnlineTeamMember.
		if !item.HasTeam && !crewServerOnlineTeamMember(item.ProjectID, viewer) {
			continue
		}
		out = append(out, *item)
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].ProjectName) < strings.ToLower(out[j].ProjectName)
	})
	return out, allowedNames, nil
}

func personalMCPCatchUpProject(
	ctx context.Context,
	proj personalMCPAdmittedProject,
	viewer, since, overviewPeriod string,
	now time.Time,
	capturedUntilMS int64,
	store *agentMessageStore,
) (personalMCPCatchUpTeam, map[string]int64) {
	row := personalMCPCatchUpTeam{
		ProjectID:   proj.ProjectID,
		ProjectName: proj.ProjectName,
		TeamName:    proj.TeamName,
	}
	if !proj.HasTeam {
		row.Quiet = true
		return row, nil
	}

	// Read team_catch_up.go config & viewer seen state purely (zero writes; skip viewer-only helper check).
	seenMap := map[string]int64{}
	if dir, err := crewTeamDir(proj.ProjectID); err == nil {
		lock := crewTeamRecordMutex(dir)
		lock.Lock()
		cfg, _ := readTeamCatchUpTeamConfig(dir)
		userState, _ := readTeamCatchUpUserState(dir, viewer)
		lock.Unlock()
		if userState.Prompt != "" {
			row.PromptOverride = userState.Prompt
			row.PromptSource = "personal"
		} else if cfg.TeamPrompt != "" {
			row.PromptOverride = cfg.TeamPrompt
			row.PromptSource = "team"
		}
		seenMap = userState.Seen
	}

	t := proj.Team
	peopleAgents := teamAgentsByPerson(ctx, t, viewer)
	live := crewTeamLiveFor(ctx, t, peopleAgents, viewer)
	overview := crewTeamOverviewOf(ctx, t, live, viewer, overviewPeriod, true)

	// Index registered agents by ID for live crewTeamViewerCanReadChat checks.
	regByID := make(map[string]crewTeamRegisteredAgent, len(t.Agents))
	for _, a := range t.Agents {
		regByID[a.ID] = a
	}

	more := 0
	clip := func(n int) int {
		if n > personalMCPCatchUpMaxItems {
			more += n - personalMCPCatchUpMaxItems
			return personalMCPCatchUpMaxItems
		}
		return n
	}

	for _, need := range live.Needs[:clip(len(live.Needs))] {
		row.NeedsYou = append(row.NeedsYou, companyTeamCatchUpTask{
			What:    firstLineClip(need.Line, 140),
			AskedBy: companyTeamCatchUpAsker(need.Person, need.Agent),
			State:   "waiting for your answer",
		})
	}
	if store != nil {
		stuck, waiting := []companyTeamCatchUpTask{}, []companyTeamCatchUpTask{}
		for _, task := range crewTeamTasks(ctx, t, viewer, *store) {
			if task.ForMe {
				continue
			}
			item := companyTeamCatchUpTask{
				What:    firstLineClip(task.Title, 140),
				On:      companyTeamCatchUpOn(task),
				AskedBy: task.AskedBy,
				State:   companyTeamCatchUpState(task.State),
			}
			switch task.State {
			case "blocked", "stalled":
				stuck = append(stuck, item)
			case "open", "in_progress", "needs_you", agentTaskAwaitingParent:
				waiting = append(waiting, item)
			}
		}
		row.Blockers = stuck[:clip(len(stuck))]
		row.Waiting = waiting[:clip(len(waiting))]
	}

	decisions := slices.Clone(overview.Decisions)
	slices.SortFunc(decisions, func(a, b crewTeamOverviewItem) int { return b.At.Compare(a.At) })
	for _, d := range decisions[:clip(len(decisions))] {
		row.Decisions = append(row.Decisions, d.Person+" decided “"+d.Line+"”")
	}

	// Time cutoff: "today" = 24h, "7d" = 7d, "unread" = per-person seen with 7d floor when empty.
	sevenDayFloorMS := now.Add(-7 * 24 * time.Hour).UnixMilli()
	windowCutoffMS := sevenDayFloorMS
	if since == "today" {
		windowCutoffMS = now.Add(-24 * time.Hour).UnixMilli()
	}

	posts := crewTeamActivityPostsForCtx(ctx, t, viewer)
	findings := make([]crewTeamActivityPost, 0, len(posts.Findings))
	for _, f := range posts.Findings {
		if f.Private || strings.TrimSpace(f.Line) == "" || f.At.UTC().UnixMilli() <= windowCutoffMS || f.At.UTC().UnixMilli() > capturedUntilMS {
			continue
		}
		findings = append(findings, f)
	}
	slices.SortFunc(findings, func(a, b crewTeamActivityPost) int { return b.At.Compare(a.At) })
	for _, f := range findings[:clip(len(findings))] {
		prefix := firstNonEmptyTrimmed(f.Schedule, f.Person)
		if prefix != "" {
			row.Findings = append(row.Findings, prefix+": "+firstLineClip(f.Line, 140))
		} else {
			row.Findings = append(row.Findings, firstLineClip(f.Line, 140))
		}
	}

	seenTargets := map[string]int64{}
	activeChats := make([]personalMCPCatchUpChat, 0)
	allLiveAgents := append(slices.Clone(live.Agents), live.Idle...)
	for _, ag := range allLiveAgents {
		if ag.You || ag.Private {
			continue
		}
		reg, ok := regByID[ag.ID]
		if !ok || !crewTeamViewerCanReadChat(t, reg, viewer) {
			continue
		}
		lastMS := personalMCPParseTimestampMS(ag.LastMessageAt)
		if lastMS <= 0 || lastMS > capturedUntilMS {
			continue
		}
		cutoffMS := windowCutoffMS
		if since == "unread" {
			if prior := seenMap[ag.OwnerID]; prior > 0 {
				cutoffMS = prior
			} else {
				cutoffMS = sevenDayFloorMS
			}
		}
		if lastMS <= cutoffMS {
			continue
		}
		summary := firstLineClip(firstNonEmptyTrimmed(ag.LastMessage, ag.Title, ag.Doing, ag.Waiting), 140)
		activeChats = append(activeChats, personalMCPCatchUpChat{
			ChatID:        proj.ProjectID + ":" + ag.ID,
			PersonID:      ag.OwnerID,
			Person:        firstNonEmptyTrimmed(ag.Person, shareOwnerLabel(ag.OwnerID)),
			Agent:         firstNonEmptyTrimmed(ag.Name, ag.ID),
			Summary:       summary,
			LastMessageAt: ag.LastMessageAt,
			LastMessageMS: lastMS,
		})
		if lastMS > seenTargets[ag.OwnerID] {
			seenTargets[ag.OwnerID] = lastMS
		}
	}

	sort.Slice(activeChats, func(i, j int) bool {
		if activeChats[i].LastMessageMS != activeChats[j].LastMessageMS {
			return activeChats[i].LastMessageMS > activeChats[j].LastMessageMS
		}
		return activeChats[i].ChatID < activeChats[j].ChatID
	})
	if len(activeChats) > personalMCPCatchUpMaxChats {
		more += len(activeChats) - personalMCPCatchUpMaxChats
		activeChats = activeChats[:personalMCPCatchUpMaxChats]
		// Recompute seenTargets strictly from the chats actually returned.
		bounded := map[string]int64{}
		for _, c := range activeChats {
			if c.LastMessageMS > bounded[c.PersonID] {
				bounded[c.PersonID] = c.LastMessageMS
			}
		}
		seenTargets = bounded
	}
	row.ActiveChats = activeChats

	if more > 0 {
		row.More = fmt.Sprintf("%d more %s in this project's Team panel.", more, plural(more, "item", "items"))
	}
	row.Quiet = len(row.NeedsYou)+len(row.Blockers)+len(row.Waiting)+len(row.Decisions)+len(row.Findings)+len(row.ActiveChats) == 0
	return row, seenTargets
}

func personalMCPParseTimestampMS(raw string) int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if ts, err := time.Parse(layout, raw); err == nil {
			return ts.UTC().UnixMilli()
		}
	}
	return 0
}

func renderPersonalMCPCatchUpMarkdown(reply personalMCPCatchUpReply) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Catch Up (%s · %s)\n", reply.Team, reply.Since)
	fmt.Fprintf(&b, "captured_until: %s | mode: %s | active_teams: %d | quiet_teams: %d\n", reply.CapturedUntil, reply.Mode, reply.ActiveCount, reply.QuietCount)
	if len(reply.ActiveTeams) == 0 {
		b.WriteString("\nAll caught up — no unread or active items in this window.\n")
	}
	for _, team := range reply.ActiveTeams {
		title := team.ProjectName
		if team.TeamName != "" && !strings.EqualFold(team.TeamName, team.ProjectName) {
			title = team.TeamName + " / " + team.ProjectName
		}
		fmt.Fprintf(&b, "\n## %s (`%s`)\n", title, team.ProjectID)
		if team.PromptOverride != "" {
			fmt.Fprintf(&b, "_Focus (%s prompt): %s_\n", team.PromptSource, team.PromptOverride)
		}
		if len(team.NeedsYou) > 0 {
			b.WriteString("- **Needs you:**\n")
			for _, n := range team.NeedsYou {
				fmt.Fprintf(&b, "  - %s (%s)\n", n.What, n.AskedBy)
			}
		}
		if len(team.Blockers) > 0 {
			b.WriteString("- **Blockers:**\n")
			for _, bl := range team.Blockers {
				fmt.Fprintf(&b, "  - %s (on %s)\n", bl.What, bl.On)
			}
		}
		if len(team.Waiting) > 0 {
			b.WriteString("- **Waiting:**\n")
			for _, w := range team.Waiting {
				fmt.Fprintf(&b, "  - %s (%s · %s)\n", w.What, w.On, w.State)
			}
		}
		if len(team.Decisions) > 0 {
			b.WriteString("- **Decisions:**\n")
			for _, d := range team.Decisions {
				fmt.Fprintf(&b, "  - %s\n", d)
			}
		}
		if len(team.Findings) > 0 {
			b.WriteString("- **Findings:**\n")
			for _, fn := range team.Findings {
				fmt.Fprintf(&b, "  - %s\n", fn)
			}
		}
		if len(team.ActiveChats) > 0 {
			b.WriteString("- **Readable active chats:**\n")
			for _, c := range team.ActiveChats {
				fmt.Fprintf(&b, "  - %s · %s (`%s`): %s\n", c.Person, c.Agent, c.ChatID, c.Summary)
			}
		}
		if team.More != "" {
			fmt.Fprintf(&b, "- _%s_\n", team.More)
		}
	}
	if len(reply.QuietTeams) > 0 {
		fmt.Fprintf(&b, "\nQuiet Teams (%d): %s\n", len(reply.QuietTeams), strings.Join(reply.QuietTeams, ", "))
	}
	if reply.NextOffset > 0 {
		fmt.Fprintf(&b, "\nMore active Teams available at offset=%d (skipped pages are not included in seen_targets).\n", reply.NextOffset)
	}
	return strings.TrimSpace(b.String())
}
