package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentworksclient"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
)

const unifiedShareFlag = "unified_share"

func unifiedShareEnabled() bool { return featureflags.On(unifiedShareFlag) }

var (
	errOrgAskFeatureOff      = errors.New("organization Team and person sharing is not enabled on this server")
	errOrgAskInvalidAudience = errors.New("choose active organization Teams or people")
)

// Organization › Agents (#8828, #8903): verified Online 24/7 agents that either everyone in the
// organization (OrgShared) or chosen Organization Teams & People (OrgAskTeams / OrgAskPeople under
// unified_share) can ask (free-form, fixed Questions you can ask / Only these questions, or callable
// functions) without gaining project membership, Pair, original chat history, or project files.

type orgBotFunctionSummary struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	InputKeys   []string `json:"input_keys,omitempty"`
}

type orgSharedBotRow struct {
	ID            string                            `json:"id"`
	ProjectID     string                            `json:"project_id"`
	ProjectName   string                            `json:"project_name"`
	ChatKey       string                            `json:"chat_key"`
	Tab           string                            `json:"tab"`
	Address       string                            `json:"address"`
	Name          string                            `json:"name"`
	MakerID       string                            `json:"maker_id"`
	MakerName     string                            `json:"maker_name"`
	Mine          bool                              `json:"mine"`
	CanManage     bool                              `json:"can_manage"`
	Online        bool                              `json:"online"`
	Audience      string                            `json:"audience,omitempty"` // "organization" | "scoped"
	OrgAskTeams   []apicontract.TeamOrgAudienceTeam `json:"org_ask_teams,omitempty"`
	OrgAskPeople  []apicontract.TeamAudiencePerson  `json:"org_ask_people,omitempty"`
	Purpose       string                            `json:"purpose"`
	Examples      []string                          `json:"examples"`
	QuestionsOnly bool                              `json:"questions_only"`
	WhenOthersAsk string                            `json:"when_others_ask,omitempty"`
	Functions     []orgBotFunctionSummary           `json:"functions"`
	ConnectionID  string                            `json:"connection_id,omitempty"`
	ServerName    string                            `json:"server_name,omitempty"`
	// Online Agents v1 (#9057): the viewer maintains it (builds its project), and has pinned it.
	CanMaintain bool `json:"can_maintain,omitempty"`
	Pinned      bool `json:"pinned,omitempty"`
}

type orgSharedBotsResponse struct {
	Bots           []orgSharedBotRow `json:"bots"`
	CanShareOnline bool              `json:"can_share_online"`
	UnifiedShare   bool              `json:"unified_share,omitempty"`
	OnlineAgentsV1 bool              `json:"online_agents_v1,omitempty"` // #9057: Pin saves on the server; filters Can ask / I maintain
	ConnectionID   string            `json:"connection_id,omitempty"`
	ServerName     string            `json:"server_name,omitempty"`
}

type orgAgentTargetTeam struct {
	TeamID       string `json:"team_id"`
	Name         string `json:"name"`
	MembersCount int    `json:"members_count"`
}

type orgAgentTargetPerson struct {
	apicontract.UserAvatarFields
	UserID   string `json:"user_id"`
	Name     string `json:"name"`
	Username string `json:"username,omitempty"`
}

type orgAgentTargetsResponse struct {
	Teams        []orgAgentTargetTeam   `json:"teams"`
	People       []orgAgentTargetPerson `json:"people"`
	ConnectionID string                 `json:"connection_id,omitempty"`
	ServerName   string                 `json:"server_name,omitempty"`
}

func orgAskTeamsView(ids []string) []apicontract.TeamOrgAudienceTeam {
	if !unifiedShareEnabled() || len(ids) == 0 {
		return nil
	}
	teams, err := readCompanyTeams()
	if err != nil || len(teams) == 0 {
		return nil
	}
	byID := make(map[string]string, len(teams))
	for _, team := range teams {
		if id := strings.TrimSpace(team.ID); id != "" {
			byID[id] = firstNonEmptyTrimmed(strings.TrimSpace(team.Name), id)
		}
	}
	seen := map[string]bool{}
	out := make([]apicontract.TeamOrgAudienceTeam, 0, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" || seen[id] {
			continue
		}
		name, ok := byID[id]
		if !ok {
			continue
		}
		seen[id] = true
		out = append(out, apicontract.TeamOrgAudienceTeam{TeamID: id, Name: name})
	}
	sort.Slice(out, func(i, j int) bool {
		if !strings.EqualFold(out[i].Name, out[j].Name) {
			return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
		}
		return out[i].TeamID < out[j].TeamID
	})
	if len(out) == 0 {
		return nil
	}
	return out
}

func orgAskPeopleView(ids []string) []apicontract.TeamAudiencePerson {
	if !unifiedShareEnabled() || len(ids) == 0 {
		return nil
	}
	seen := map[string]bool{}
	out := make([]apicontract.TeamAudiencePerson, 0, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" || seen[id] || !crewTeamAccountActive(id) {
			continue
		}
		seen[id] = true
		out = append(out, apicontract.TeamAudiencePerson{UserID: id, Name: crewPersonShortName(id)})
	}
	sort.Slice(out, func(i, j int) bool {
		if !strings.EqualFold(out[i].Name, out[j].Name) {
			return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
		}
		return out[i].UserID < out[j].UserID
	})
	if len(out) == 0 {
		return nil
	}
	return out
}

type validatedOrgAskPatch struct {
	hasAny       bool
	project      string
	stored       string
	targetOwner  string
	before       crewTeamRegisteredAgent
	hasOrgShared bool
	orgShared    bool
	hasTeams     bool
	teams        []string
	hasPeople    bool
	people       []string
}

func resolveOrgAskTargetAgent(ctx context.Context, project, person, key string) (crewTeam, string, string, error) {
	t, stored, err := crewTeamOwnAgent(ctx, project, person, key)
	targetOwner := person
	if err != nil && person == ownerOfCrewProjectID(project) {
		// The online project's main owner may also manage (e.g. turn off or update) another builder's registered org agent.
		if loaded, readErr := readCrewTeam(project); readErr == nil {
			for id, a := range loaded.Agents {
				if id != "" && (id == key || a.ChatKey == key || a.Tab == key) {
					t, stored, targetOwner, err = loaded, id, a.OwnerID, nil
					break
				}
			}
		}
	}
	return t, stored, targetOwner, err
}

func sanitizeOrgAskTeams(raw []string) ([]string, error) {
	if len(raw) > crewTeamAudienceMaxPeople {
		return nil, errOrgAskInvalidAudience
	}
	if len(raw) == 0 {
		return nil, nil
	}
	teams, err := readCompanyTeams()
	if err != nil {
		return nil, errOrgAskInvalidAudience
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		id := strings.TrimSpace(item)
		if id == "" {
			return nil, errOrgAskInvalidAudience
		}
		if seen[id] {
			continue
		}
		if _, ok := findCompanyTeam(teams, id); !ok {
			return nil, errOrgAskInvalidAudience
		}
		seen[id] = true
		out = append(out, id)
	}
	sort.Strings(out)
	return out, nil
}

func sanitizeOrgAskPeople(raw []string, targetOwner string) ([]string, error) {
	if len(raw) > crewTeamAudienceMaxPeople {
		return nil, errOrgAskInvalidAudience
	}
	if len(raw) == 0 {
		return nil, nil
	}
	dir, err := loadUserDirectory()
	if err != nil || dir == nil {
		return nil, errOrgAskInvalidAudience
	}
	active := make(map[string]bool, len(dir.Users))
	for _, u := range dir.Users {
		if !u.Disabled && strings.TrimSpace(u.ID) != "" {
			active[strings.TrimSpace(u.ID)] = true
		}
	}
	ownerClean := sanitizeUserIDForPath(targetOwner)
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		id := strings.TrimSpace(item)
		if id == "" || sanitizeUserIDForPath(id) == ownerClean {
			return nil, errOrgAskInvalidAudience
		}
		if seen[id] {
			continue
		}
		if !active[id] || !crewTeamAccountActive(id) {
			return nil, errOrgAskInvalidAudience
		}
		seen[id] = true
		out = append(out, id)
	}
	sort.Strings(out)
	return out, nil
}

// validateCrewTeamOrgAskPatch verifies the entire Org Ask patch (online ownership, feature flag,
// agent eligibility, and scoped Org Team/Person IDs) without mutating any state (#8903).
func validateCrewTeamOrgAskPatch(ctx context.Context, project, person, key string, orgShared *bool, orgAskTeams *[]string, orgAskPeople *[]string) (validatedOrgAskPatch, error) {
	if orgShared == nil && orgAskTeams == nil && orgAskPeople == nil {
		return validatedOrgAskPatch{}, nil
	}
	if orgAskTeams != nil || orgAskPeople != nil {
		if !unifiedShareEnabled() {
			featureFlagRefused(unifiedShareFlag, "org_ask_audience")
			return validatedOrgAskPatch{}, errOrgAskFeatureOff
		}
	}
	project, person, key = crewTeamProjectRecordTarget(ctx, project, person, key)
	if IsLocalMode() || !crewLivesOnServer(project) {
		log.Printf("[TEAM_SHARE] event=refused project=%s agent=%q actor=%s reason=not_online_agent", project, key, logUsernameForUserID(person))
		return validatedOrgAskPatch{}, errOrgShareOnlineOnly
	}
	if !crewTeamAccountActive(person) || !crewServerProjectBuilder(project, person) {
		log.Printf("[TEAM_SHARE] event=refused project=%s agent=%q actor=%s reason=not_builder", project, key, logUsernameForUserID(person))
		return validatedOrgAskPatch{}, errCrewTeamAgentNotYours
	}
	t, stored, targetOwner, err := resolveOrgAskTargetAgent(ctx, project, person, key)
	if err != nil {
		log.Printf("[TEAM_SHARE] event=refused project=%s agent=%q actor=%s reason=agent_not_found", project, key, logUsernameForUserID(person))
		return validatedOrgAskPatch{}, err
	}
	before := t.withProjectRecord(t.Agents[stored])
	if before.Kind == "terminal" || strings.EqualFold(strings.TrimSpace(before.Place), "mac") || hiddenFromTabStrip(before.ChatKey) || crewFunctionTabKey(before.ChatKey) {
		log.Printf("[TEAM_SHARE] event=refused project=%s agent=%s actor=%s reason=unsupported_agent", project, stored, logUsernameForUserID(person))
		return validatedOrgAskPatch{}, errOrgShareOnlineOnly
	}
	if !crewTeamAccountActive(targetOwner) || !crewServerProjectBuilder(project, targetOwner) {
		log.Printf("[TEAM_SHARE] event=refused project=%s agent=%s actor=%s reason=maker_not_builder", project, stored, logUsernameForUserID(person))
		return validatedOrgAskPatch{}, errCrewTeamAgentNotYours
	}
	out := validatedOrgAskPatch{
		hasAny:      true,
		project:     project,
		stored:      stored,
		targetOwner: targetOwner,
		before:      before,
	}
	if orgShared != nil {
		out.hasOrgShared = true
		out.orgShared = *orgShared
	}
	if orgAskTeams != nil {
		teams, err := sanitizeOrgAskTeams(*orgAskTeams)
		if err != nil {
			log.Printf("[TEAM_SHARE] event=refused project=%s agent=%s actor=%s reason=invalid_org_teams", project, stored, logUsernameForUserID(person))
			return validatedOrgAskPatch{}, err
		}
		out.hasTeams = true
		out.teams = teams
	}
	if orgAskPeople != nil {
		people, err := sanitizeOrgAskPeople(*orgAskPeople, targetOwner)
		if err != nil {
			log.Printf("[TEAM_SHARE] event=refused project=%s agent=%s actor=%s reason=invalid_org_people", project, stored, logUsernameForUserID(person))
			return validatedOrgAskPatch{}, err
		}
		out.hasPeople = true
		out.people = people
	}
	return out, nil
}

// setCrewTeamAgentOrgAsk atomically updates any combination of OrgShared, OrgAskTeams, and
// OrgAskPeople on a verified online agent while preserving Shared, Pair, and untouched fields (#8828, #8903).
func setCrewTeamAgentOrgAsk(ctx context.Context, project, person, key string, orgShared *bool, orgAskTeams *[]string, orgAskPeople *[]string) error {
	if orgShared == nil && orgAskTeams == nil && orgAskPeople == nil {
		return nil
	}
	project, person, key = crewTeamProjectRecordTarget(ctx, project, person, key)
	if IsLocalMode() || !crewLivesOnServer(project) {
		log.Printf("[TEAM_SHARE] event=refused project=%s agent=%q actor=%s reason=not_online_agent", project, key, logUsernameForUserID(person))
		return errOrgShareOnlineOnly
	}
	dir, err := crewTeamDir(project)
	if err != nil {
		return err
	}
	if err = agentworksclient.EnsurePrivateDirectory(dir); err != nil {
		return err
	}
	unlock, err := wf.LockWorkspace(ctx, dir)
	if err != nil {
		return err
	}
	defer unlock()
	v, err := validateCrewTeamOrgAskPatch(ctx, project, person, key, orgShared, orgAskTeams, orgAskPeople)
	if err != nil {
		return err
	}
	changed := (v.hasOrgShared && v.before.OrgShared != v.orgShared) ||
		(v.hasTeams && !slices.Equal(v.before.OrgAskTeams, v.teams)) ||
		(v.hasPeople && !slices.Equal(v.before.OrgAskPeople, v.people))
	var afterOrgShared bool
	var afterTeams, afterPeople int
	if err = updateCrewTeamRegisteredAgent(v.project, v.targetOwner, v.stored, func(a *crewTeamRegisteredAgent) {
		if v.hasOrgShared {
			a.OrgShared = v.orgShared
		}
		if v.hasTeams {
			a.OrgAskTeams = slices.Clone(v.teams)
		}
		if v.hasPeople {
			a.OrgAskPeople = slices.Clone(v.people)
		}
		a.AccessEdited = true
		afterOrgShared = a.OrgShared
		afterTeams = len(a.OrgAskTeams)
		afterPeople = len(a.OrgAskPeople)
	}); err != nil {
		return err
	}
	if changed {
		defer noteCrewTeamAgentChanged(v.project, v.targetOwner, v.stored)
	}
	crewMacTeamTabsCache.Delete(v.project + "\x00" + v.targetOwner)
	audience := "off"
	if afterOrgShared {
		audience = "organization"
	} else if afterTeams > 0 || afterPeople > 0 {
		audience = "scoped"
	}
	log.Printf("[TEAM_SHARE] event=set_ask project=%s agent=%s actor=%s maker=%s audience=%s org_shared=%t org_teams=%d org_people=%d outcome=saved",
		v.project, v.stored, logUsernameForUserID(person), logUsernameForUserID(v.targetOwner), audience, afterOrgShared, afterTeams, afterPeople)
	log.Printf("[CREW_TEAM] event=org_share_saved project=%s agent=%s actor=%s maker=%s from=%t org_shared=%t org_teams=%d org_people=%d outcome=saved",
		v.project, v.stored, logUsernameForUserID(person), logUsernameForUserID(v.targetOwner), v.before.OrgShared, afterOrgShared, afterTeams, afterPeople)
	return nil
}

func orgBotSlug(name string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// crewServerOrgAskAdmits says whether viewer (an active organization member) may ask maker's
// verified online agent via Organization › Bots (#8828). Never grants Pair, chat read, typing,
// or project membership/files.
func crewServerOrgAskAdmits(project, maker, chatKey, viewer string) bool {
	project = strings.TrimSpace(project)
	maker = strings.TrimSpace(maker)
	chatKey = strings.TrimSpace(chatKey)
	viewer = strings.TrimSpace(viewer)
	if IsLocalMode() || project == "" || maker == "" || chatKey == "" || viewer == "" {
		return false
	}
	if sanitizeUserIDForPath(viewer) == sanitizeUserIDForPath(maker) {
		return false
	}
	if !crewLivesOnServer(project) {
		return false
	}
	owner := ownerOfCrewProjectID(project)
	if owner == "" || !crewTeamAccountActive(owner) || !crewTeamAccountActive(viewer) || !crewTeamAccountActive(maker) {
		return false
	}
	if !crewServerProjectBuilder(project, maker) {
		return false
	}
	a, ok := crewServerProjectAgent(project, maker, chatKey)
	if !ok || a.ID == "" || !a.canBeAskedByOrg(viewer) {
		return false
	}
	if a.Kind == "terminal" || strings.EqualFold(strings.TrimSpace(a.Place), "mac") || hiddenFromTabStrip(a.ChatKey) || crewFunctionTabKey(a.ChatKey) {
		log.Printf("[ORG_BOT] event=admit project=%s agent=%s maker=%s viewer=%s outcome=refused reason=unsupported_agent", project, a.ID, logUsernameForUserID(maker), logUsernameForUserID(viewer))
		return false
	}
	rec, found, err := defaultProductConversationRegistryStore().lookupEntry(context.Background(), maker, crewProfileID, chatKey)
	if err != nil || !found || strings.TrimSpace(rec.SessionID) == "" {
		log.Printf("[ORG_BOT] event=admit project=%s agent=%s maker=%s viewer=%s outcome=refused reason=no_session", project, a.ID, logUsernameForUserID(maker), logUsernameForUserID(viewer))
		return false
	}
	return true
}

func orgBotFunctionsForAgent(ctx context.Context, project, owner, root string, reg crewTeamRegisteredAgent, isDefault bool) []orgBotFunctionSummary {
	if root == "" {
		return []orgBotFunctionSummary{}
	}
	target := triggerTarget{Kind: triggerCallerCrew, Path: root, CrewID: project, CrewProfile: crewProfileID, CrewOwner: owner}
	fns, err := readCrewFunctions(ctx, target)
	if err != nil || len(fns) == 0 {
		return []orgBotFunctionSummary{}
	}
	agentSlug := orgBotSlug(reg.Name)
	out := []orgBotFunctionSummary{}
	for _, fn := range offeredCrewFunctions(ctx, target, fns) {
		if isBuiltinConversationalFunction(target, fn) {
			continue
		}
		if strings.TrimSpace(fn.Agent) != "" {
			if orgBotSlug(fn.Agent) != agentSlug {
				continue
			}
		} else if !isDefault {
			continue
		}
		var keys []string
		if props, ok := fn.InputSchema["properties"].(map[string]interface{}); ok {
			for k := range props {
				keys = append(keys, k)
			}
			sort.Strings(keys)
		}
		out = append(out, orgBotFunctionSummary{
			Name:        fn.Name,
			Description: strings.TrimSpace(fn.Description),
			InputKeys:   keys,
		})
	}
	return out
}

// listOrgSharedBots lists every verified online agent admitted to viewer via Organization Ask
// audiences (#8828 OrgShared + #8903 OrgAskTeams / OrgAskPeople under unified_share).
// Never leaks chat transcripts, private agents, Mac-local agents, project files, or scoped
// team/person lists to non-managers.
func listOrgSharedBots(ctx context.Context, viewer string) []orgSharedBotRow {
	if IsLocalMode() || strings.TrimSpace(viewer) == "" || !crewTeamAccountActive(viewer) {
		return []orgSharedBotRow{}
	}
	reg := defaultProjectOwners()
	if reg == nil {
		return []orgSharedBotRow{}
	}
	records, err := reg.All()
	if err != nil {
		return []orgSharedBotRow{}
	}
	var viewerTeams map[string]bool
	if unifiedShareEnabled() {
		viewerTeams = personCompanyTeamIDs(viewer)
	}
	out := []orgSharedBotRow{}
	seen := map[string]bool{}
	v1 := featureflags.On("online_agents_v1")
	pinned := map[agentPin]bool{}
	if v1 {
		for _, p := range readAgentPins(viewer) {
			pinned[p] = true
		}
	}
	for _, rec := range records {
		if rec.Product != crewProfileID || rec.ProjectID == "" || !crewRecordLivesOnServer(rec) {
			continue
		}
		if rec.OwnerID == "" || !crewTeamAccountActive(rec.OwnerID) {
			continue
		}
		t, ok := readCrewServerTeamCached(rec.ProjectID)
		if !ok || len(t.Agents) == 0 {
			continue
		}
		root := crewRecordRoot(rec)
		projectName := firstNonEmptyTrimmed(strings.TrimSpace(t.Name), rec.Folder, rec.ProjectID)
		defaultKey := crewOwnerDefaultAgentKeyCtx(ctx, rec.ProjectID)
		maintains := v1 && crewServerProjectBuilder(rec.ProjectID, viewer)
		for _, a := range t.Agents {
			if a.ID == "" || (!a.hasOrgAsk() && !maintains) || a.ChatKey == "" || a.Kind == "terminal" || strings.EqualFold(strings.TrimSpace(a.Place), "mac") || hiddenFromTabStrip(a.ChatKey) || crewFunctionTabKey(a.ChatKey) {
				continue
			}
			maker := strings.TrimSpace(a.OwnerID)
			if maker == "" || !crewTeamAccountActive(maker) || !crewServerProjectBuilder(rec.ProjectID, maker) {
				continue
			}
			mine := sanitizeUserIDForPath(viewer) == sanitizeUserIDForPath(maker)
			canManage := mine || sanitizeUserIDForPath(viewer) == sanitizeUserIDForPath(rec.OwnerID)
			if !canManage && !maintains && !a.canBeAskedByOrgWithTeams(viewer, viewerTeams) {
				continue
			}
			conv, found, err := defaultProductConversationRegistryStore().lookupEntry(ctx, maker, crewProfileID, a.ChatKey)
			if err != nil || !found || strings.TrimSpace(conv.SessionID) == "" {
				continue
			}
			addr := bridgeChatAddress(maker, crewProfileID, rec.ProjectID, a.ChatKey)
			if seen[addr] {
				continue
			}
			seen[addr] = true
			isDefault := maker == rec.OwnerID && (a.ChatKey == defaultKey || a.Tab == macDefaultTab || a.ChatKey == rec.ProjectID)
			examples := []string{}
			for _, ex := range a.Examples {
				if trimmed := strings.TrimSpace(ex); trimmed != "" {
					examples = append(examples, trimmed)
				}
			}
			audience := "scoped"
			if a.OrgShared {
				audience = "organization"
			}
			row := orgSharedBotRow{
				ID:            a.ID,
				ProjectID:     rec.ProjectID,
				ProjectName:   projectName,
				ChatKey:       a.ChatKey,
				Tab:           a.Tab,
				Address:       addr,
				Name:          firstNonEmptyTrimmed(strings.TrimSpace(a.Name), "Agent"),
				MakerID:       maker,
				MakerName:     crewPersonShortName(maker),
				Mine:          mine,
				CanManage:     canManage,
				Online:        true,
				Audience:      audience,
				Purpose:       strings.TrimSpace(a.Purpose),
				Examples:      examples,
				QuestionsOnly: a.Rule.QuestionsOnly,
				WhenOthersAsk: strings.TrimSpace(a.Rule.WhenOthersAsk),
				Functions:     orgBotFunctionsForAgent(ctx, rec.ProjectID, rec.OwnerID, root, a, isDefault),
				CanMaintain:   canManage || maintains,
				Pinned:        pinned[agentPin{ProjectID: rec.ProjectID, ChatKey: a.ChatKey}],
			}
			// Never leak scoped org allowlists to non-managers (#8903).
			if canManage {
				row.OrgAskTeams = orgAskTeamsView(a.OrgAskTeams)
				row.OrgAskPeople = orgAskPeopleView(a.OrgAskPeople)
			}
			out = append(out, row)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Mine != out[j].Mine {
			return out[i].Mine
		}
		if !strings.EqualFold(out[i].Name, out[j].Name) {
			return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
		}
		return out[i].ProjectID < out[j].ProjectID
	})
	return out
}

func (api *StreamingAPI) handleListOrgAgents(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	if claims == nil || strings.TrimSpace(claims.UserID) == "" {
		externalError(w, http.StatusUnauthorized, "unauthorized", "Sign in to view organization bots.")
		return
	}
	if IsLocalMode() {
		api.handleListOrgAgentsRemote(w, r, claims.UserID)
		return
	}
	if !crewTeamAccountActive(claims.UserID) {
		externalError(w, http.StatusForbidden, "inactive_account", "Your account is not active in this organization.")
		return
	}
	bots := listOrgSharedBots(r.Context(), claims.UserID)
	if q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("query"))); q != "" {
		filtered := make([]orgSharedBotRow, 0, len(bots))
		for _, b := range bots {
			hay := strings.ToLower(b.Name + " " + b.MakerName + " " + b.ProjectName + " " + b.Purpose + " " + strings.Join(b.Examples, " "))
			for _, fn := range b.Functions {
				hay += " " + strings.ToLower(fn.Name+" "+fn.Description)
			}
			if strings.Contains(hay, q) {
				filtered = append(filtered, b)
			}
		}
		bots = filtered
	}
	w.Header().Set("Cache-Control", "no-store")
	externalJSON(w, orgSharedBotsResponse{Bots: bots, CanShareOnline: true, UnifiedShare: unifiedShareEnabled(), OnlineAgentsV1: featureflags.On("online_agents_v1")})
}

// handleOrgAgentTargets returns active organization Teams and People for the Ask audience picker (#8903).
func (api *StreamingAPI) handleOrgAgentTargets(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	if claims == nil || strings.TrimSpace(claims.UserID) == "" {
		externalError(w, http.StatusUnauthorized, "unauthorized", "Sign in to load organization audiences.")
		return
	}
	if IsLocalMode() {
		api.handleOrgAgentTargetsRemote(w, r, claims.UserID)
		return
	}
	if !unifiedShareEnabled() {
		featureFlagRefused(unifiedShareFlag, "org_agent_targets")
		externalError(w, http.StatusForbidden, "feature_off", errOrgAskFeatureOff.Error())
		return
	}
	if !crewTeamAccountActive(claims.UserID) {
		externalError(w, http.StatusForbidden, "inactive_account", "Your account is not active in this organization.")
		return
	}
	out := orgAgentTargetsResponse{
		Teams:  []orgAgentTargetTeam{},
		People: []orgAgentTargetPerson{},
	}
	if teams, err := readCompanyTeams(); err == nil {
		for _, team := range teams {
			id := strings.TrimSpace(team.ID)
			if id == "" {
				continue
			}
			out.Teams = append(out.Teams, orgAgentTargetTeam{
				TeamID:       id,
				Name:         firstNonEmptyTrimmed(strings.TrimSpace(team.Name), id),
				MembersCount: companyTeamActivePeople(team),
			})
		}
		sort.Slice(out.Teams, func(i, j int) bool {
			if !strings.EqualFold(out.Teams[i].Name, out.Teams[j].Name) {
				return strings.ToLower(out.Teams[i].Name) < strings.ToLower(out.Teams[j].Name)
			}
			return out.Teams[i].TeamID < out.Teams[j].TeamID
		})
	}
	callerClean := sanitizeUserIDForPath(claims.UserID)
	if dir, err := loadUserDirectory(); err == nil && dir != nil {
		for _, u := range dir.Users {
			id := strings.TrimSpace(u.ID)
			if id == "" || u.Disabled || sanitizeUserIDForPath(id) == callerClean || !crewTeamAccountActive(id) {
				continue
			}
			out.People = append(out.People, orgAgentTargetPerson{
				UserAvatarFields: avatarFieldsFor(id, ""),
				UserID:           id,
				Name:             crewPersonShortName(id),
				Username:         strings.TrimSpace(u.Username),
			})
		}
		sort.Slice(out.People, func(i, j int) bool {
			if !strings.EqualFold(out.People[i].Name, out.People[j].Name) {
				return strings.ToLower(out.People[i].Name) < strings.ToLower(out.People[j].Name)
			}
			return out.People[i].UserID < out.People[j].UserID
		})
	}
	w.Header().Set("Cache-Control", "no-store")
	externalJSON(w, out)
}

func (api *StreamingAPI) handleTurnOffOrgAgent(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	if claims == nil || strings.TrimSpace(claims.UserID) == "" {
		externalError(w, http.StatusUnauthorized, "unauthorized", "Sign in to change organization sharing.")
		return
	}
	vars := mux.Vars(r)
	project := strings.TrimSpace(vars["project"])
	agentKey := strings.TrimSpace(vars["agent"])
	if project == "" || agentKey == "" {
		externalError(w, http.StatusBadRequest, "invalid_request", "Project and agent are required.")
		return
	}
	if IsLocalMode() {
		api.proxyOrgAgentPostRemote(w, r, claims.UserID, "/api/org-agents/"+url.PathEscape(project)+"/"+url.PathEscape(agentKey)+"/turn-off", nil)
		return
	}
	off := false
	var clearTeams, clearPeople *[]string
	if unifiedShareEnabled() {
		emptyTeams := []string{}
		emptyPeople := []string{}
		clearTeams, clearPeople = &emptyTeams, &emptyPeople
	}
	if err := setCrewTeamAgentOrgAsk(r.Context(), project, claims.UserID, agentKey, &off, clearTeams, clearPeople); err != nil {
		status := http.StatusForbidden
		if errors.Is(err, errOrgShareOnlineOnly) {
			status = http.StatusBadRequest
		}
		externalError(w, status, "org_share_refused", err.Error())
		return
	}
	externalJSON(w, map[string]any{"ok": true, "org_shared": false, "org_ask_teams": []apicontract.TeamOrgAudienceTeam{}, "org_ask_people": []apicontract.TeamAudiencePerson{}})
}

// handleCallOrgAgentFunction lets any active org member invoke a declared non-implicit function
// offered by a verified OrgShared online bot under the same Ask-only boundary (#8828).
func (api *StreamingAPI) handleCallOrgAgentFunction(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	if claims == nil || strings.TrimSpace(claims.UserID) == "" {
		externalError(w, http.StatusUnauthorized, "unauthorized", "Sign in to call this bot's function.")
		return
	}
	vars := mux.Vars(r)
	project := strings.TrimSpace(vars["project"])
	agentKey := strings.TrimSpace(vars["agent"])
	if project == "" || agentKey == "" {
		externalError(w, http.StatusBadRequest, "invalid_request", "Project and agent are required.")
		return
	}
	var in struct {
		Function     string                 `json:"function"`
		Input        map[string]interface{} `json:"input,omitempty"`
		SubmissionID string                 `json:"submission_id,omitempty"`
		WaitSeconds  *int                   `json:"wait_seconds,omitempty"`
		ConnectionID string                 `json:"connection_id,omitempty"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil || strings.TrimSpace(in.Function) == "" {
		externalError(w, http.StatusBadRequest, "invalid_request", "Provide a function name to call.")
		return
	}
	if IsLocalMode() {
		api.proxyOrgAgentPostRemote(w, r, claims.UserID, "/api/org-agents/"+url.PathEscape(project)+"/"+url.PathEscape(agentKey)+"/call", in)
		return
	}
	if !crewLivesOnServer(project) || !crewTeamAccountActive(claims.UserID) {
		externalError(w, http.StatusForbidden, "org_bot_unavailable", "This bot is not available.")
		return
	}
	t, ok := readCrewServerTeamCached(project)
	if !ok {
		externalError(w, http.StatusNotFound, "org_bot_not_found", "This bot is not available.")
		return
	}
	var reg crewTeamRegisteredAgent
	for id, a := range t.Agents {
		if id != "" && (id == agentKey || a.ChatKey == agentKey || a.Tab == agentKey) {
			reg = a
			break
		}
	}
	if reg.ID == "" || !reg.hasOrgAsk() {
		log.Printf("[ORG_BOT] event=function_call project=%s agent=%q caller=%s function=%q outcome=refused reason=not_org_shared", project, agentKey, logUsernameForUserID(claims.UserID), in.Function)
		externalError(w, http.StatusForbidden, "not_org_shared", "This agent is not shared with the organization.")
		return
	}
	isSelf := sanitizeUserIDForPath(claims.UserID) == sanitizeUserIDForPath(reg.OwnerID)
	if !isSelf && !crewServerOrgAskAdmits(project, reg.OwnerID, reg.ChatKey, claims.UserID) {
		log.Printf("[ORG_BOT] event=function_call project=%s agent=%s caller=%s function=%q outcome=refused reason=not_admitted", project, reg.ID, logUsernameForUserID(claims.UserID), in.Function)
		externalError(w, http.StatusForbidden, "org_bot_refused", "You cannot call functions on this bot right now.")
		return
	}
	rec, found := crewOwnerRecord(project)
	if !found || rec.OwnerID == "" {
		externalError(w, http.StatusNotFound, "org_bot_not_found", "This bot's project is unavailable.")
		return
	}
	root := crewRecordRoot(rec)
	defaultKey := crewOwnerDefaultAgentKeyCtx(r.Context(), project)
	isDefault := reg.OwnerID == rec.OwnerID && (reg.ChatKey == defaultKey || reg.Tab == macDefaultTab || reg.ChatKey == project)
	offered := orgBotFunctionsForAgent(r.Context(), project, rec.OwnerID, root, reg, isDefault)
	allowedFn := false
	for _, fn := range offered {
		if fn.Name == strings.TrimSpace(in.Function) {
			allowedFn = true
			break
		}
	}
	if !allowedFn {
		log.Printf("[ORG_BOT] event=function_call project=%s agent=%s caller=%s function=%q outcome=refused reason=function_not_offered", project, reg.ID, logUsernameForUserID(claims.UserID), in.Function)
		logOnlineAgent("function_denied", "agent", reg.ID, "caller", teamLogID(claims.UserID), "function", in.Function, "reason", "not_allowed")
		externalError(w, http.StatusNotFound, "function_not_found", fmt.Sprintf("%s does not offer function %q.", firstNonEmptyTrimmed(reg.Name, "This bot"), in.Function))
		return
	}
	target := triggerTarget{Kind: triggerCallerCrew, Path: root, Label: firstNonEmptyTrimmed(strings.TrimSpace(t.Name), rec.Folder, project), CrewID: project, CrewProfile: crewProfileID, CrewOwner: rec.OwnerID}
	fns, err := readCrewFunctions(r.Context(), target)
	if err != nil {
		externalError(w, http.StatusBadGateway, "workspace_unavailable", "Cannot read this bot's functions.")
		return
	}
	fn, ok := findCrewFunction(offeredCrewFunctions(r.Context(), target, fns), in.Function)
	if !ok {
		externalError(w, http.StatusNotFound, "function_not_found", fmt.Sprintf("%s does not offer function %q.", firstNonEmptyTrimmed(reg.Name, "This bot"), in.Function))
		return
	}
	// Always execute in Run mode for org callers so project setup/files are never modified.
	callCtx := withCrewRunMode(context.WithoutCancel(r.Context()))
	call, err := api.startCrewFunctionCall(callCtx, claims.UserID, externalCrewCaller(claims), target, fn, in.Input, externalCrewCallTimeout, in.SubmissionID)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "busy") {
			status = http.StatusConflict
		}
		externalError(w, status, "call_refused", err.Error())
		return
	}
	waitArgs := map[string]interface{}{}
	if in.WaitSeconds != nil {
		waitArgs["wait_seconds"] = float64(*in.WaitSeconds)
	}
	out := externalCrewCallResponse(r.Context(), call, externalCrewWait(waitArgs))
	externalJSON(w, out)
}

func orgAgentsRemoteServerFor(person, connID string) (desktopConnection, bool, string) {
	connID = strings.TrimSpace(connID)
	if connID != "" {
		if conns, err := teamServerConnections(person); err == nil {
			for _, c := range conns {
				if c.ID == connID {
					return c, true, "explicit_connection"
				}
			}
		}
		return desktopConnection{}, false, "connection_not_found"
	}
	return companySkillsRemoteServerFor(person, "")
}

func (api *StreamingAPI) handleOrgAgentTargetsRemote(w http.ResponseWriter, r *http.Request, person string) {
	conn, ok, _ := orgAgentsRemoteServerFor(person, r.URL.Query().Get("connection_id"))
	if !ok {
		externalError(w, http.StatusServiceUnavailable, "org_server_unavailable", "Sign in to your organization server to load organization audiences.")
		return
	}
	reqCtx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, strings.TrimRight(conn.Server, "/")+"/api/org-agents/targets", nil)
	if err != nil {
		externalError(w, http.StatusBadGateway, "proxy_failed", "Could not contact the organization server.")
		return
	}
	resp, err := desktopServerDo(crewTeamHTTPClient(reqCtx), person, conn, req)
	if err != nil {
		externalError(w, http.StatusBadGateway, "proxy_failed", "Could not reach the organization server.")
		return
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		externalError(w, http.StatusBadGateway, "proxy_failed", "Could not read organization audiences.")
		return
	}
	if resp.StatusCode != http.StatusOK {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(body)
		return
	}
	var parsed orgAgentTargetsResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		externalError(w, http.StatusBadGateway, "proxy_failed", "Organization server returned an invalid audience response.")
		return
	}
	parsed.ConnectionID = conn.ID
	parsed.ServerName = conn.Name
	w.Header().Set("Cache-Control", "no-store")
	externalJSON(w, parsed)
}

func (api *StreamingAPI) handleListOrgAgentsRemote(w http.ResponseWriter, r *http.Request, person string) {
	conn, ok, reason := orgAgentsRemoteServerFor(person, r.URL.Query().Get("connection_id"))
	if !ok {
		w.Header().Set("Cache-Control", "no-store")
		if reason == "no_server" || reason == "no_owner" {
			externalJSON(w, orgSharedBotsResponse{Bots: []orgSharedBotRow{}, CanShareOnline: false, UnifiedShare: unifiedShareEnabled()})
			return
		}
		externalError(w, http.StatusServiceUnavailable, "org_server_unavailable", "Sign in to your organization server to view organization agents.")
		return
	}
	route := "/api/org-agents"
	if q := strings.TrimSpace(r.URL.Query().Get("query")); q != "" {
		route += "?query=" + url.QueryEscape(q)
	}
	reqCtx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, strings.TrimRight(conn.Server, "/")+route, nil)
	if err != nil {
		externalError(w, http.StatusBadGateway, "proxy_failed", "Could not contact the organization server.")
		return
	}
	resp, err := desktopServerDo(crewTeamHTTPClient(reqCtx), person, conn, req)
	if err != nil {
		externalError(w, http.StatusBadGateway, "proxy_failed", "Could not reach the organization server.")
		return
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		externalError(w, http.StatusBadGateway, "proxy_failed", "Could not read organization bots.")
		return
	}
	if resp.StatusCode != http.StatusOK {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(body)
		return
	}
	var parsed orgSharedBotsResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		externalError(w, http.StatusBadGateway, "proxy_failed", "Organization server returned an invalid bots response.")
		return
	}
	parsed.ConnectionID = conn.ID
	parsed.ServerName = conn.Name
	for i := range parsed.Bots {
		parsed.Bots[i].ConnectionID = conn.ID
		parsed.Bots[i].ServerName = conn.Name
	}
	w.Header().Set("Cache-Control", "no-store")
	externalJSON(w, parsed)
}

func (api *StreamingAPI) proxyOrgAgentPostRemote(w http.ResponseWriter, r *http.Request, person, route string, payload any) {
	conn, ok, _ := orgAgentsRemoteServerFor(person, r.URL.Query().Get("connection_id"))
	if !ok {
		externalError(w, http.StatusServiceUnavailable, "org_server_unavailable", "Sign in to your organization server first.")
		return
	}
	var bodyReader io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			externalError(w, http.StatusBadRequest, "invalid_request", "Could not encode request.")
			return
		}
		bodyReader = bytes.NewReader(raw)
	}
	reqCtx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, strings.TrimRight(conn.Server, "/")+route, bodyReader)
	if err != nil {
		externalError(w, http.StatusBadGateway, "proxy_failed", "Could not contact the organization server.")
		return
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := desktopServerDo(crewTeamHTTPClient(reqCtx), person, conn, req)
	if err != nil {
		externalError(w, http.StatusBadGateway, "proxy_failed", "Could not reach the organization server.")
		return
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		externalError(w, http.StatusBadGateway, "proxy_failed", "Could not read response from organization server.")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(body)
}
