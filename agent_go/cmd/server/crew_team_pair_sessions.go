package server

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// Pair (#5108, owner 30 Nov; #7998, owner 14 Dec): a live session that the chat's owner starts with chosen
// teammate(s) or Everyone on the Team. It stays open until someone stops it; there is no idle time limit. A Team agent
// needs no Pair: every teammate can type into it (teamWrites). Pair is how a person is let into a Private chat, and
// stopping it reverts access to the chat's Team / Private setting.
const (
	crewTeamPairRequestTTL     = 30 * time.Minute
	crewTeamPairRequestMaxNote = 240
	crewTeamPairTouchDebounce  = time.Minute
)

var (
	errCrewPairForbidden    = errors.New("only the chat's owner can start or stop Pair")
	errCrewPairTeamOff      = errors.New("turn on Team for this project first to Pair with teammates")
	errCrewPairTerminal     = errors.New("Pair is not available for terminal agents")
	errCrewPairEmptyPeople  = errors.New("choose at least one teammate or pick Everyone on Team")
	errCrewPairInvalidScope = errors.New("scope must be chosen or whole_team")
	errCrewPairNotVisible   = errors.New("this agent is not shared with you")
)

type crewTeamPairSession struct {
	AgentID        string    `json:"agent_id"`
	OwnerID        string    `json:"owner_id"`
	Scope          string    `json:"scope"`               // "chosen" or "whole_team"
	People         []string  `json:"people,omitempty"`    // Team member user IDs when Scope == "chosen"
	JoinedBy       []string  `json:"joined_by,omitempty"` // Teammate user IDs who accepted/joined this Pair session
	StartedAt      time.Time `json:"started_at"`
	LastActivityAt time.Time `json:"last_activity_at"`
}

type crewTeamPairRequest struct {
	ID          string    `json:"id"`
	AgentID     string    `json:"agent_id"`
	OwnerID     string    `json:"owner_id"`
	RequesterID string    `json:"requester_id"`
	Note        string    `json:"note,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	Status      string    `json:"status"` // "pending" or "declined"
}

// crewTeamTabPair is the active Pair state shown to the chat's owner and paired teammates.
type crewTeamTabPair = apicontract.TeamPairState

// crewTeamPairRequestView is a pending or declined Pair request projected for owner or requester.
type crewTeamPairRequestView = apicontract.TeamPairRequest

func (p crewTeamPairSession) lastActivity() time.Time {
	if !p.LastActivityAt.IsZero() {
		return p.LastActivityAt
	}
	return p.StartedAt
}

func (p crewTeamPairSession) active(now time.Time) bool {
	if strings.TrimSpace(p.AgentID) == "" || strings.TrimSpace(p.OwnerID) == "" {
		return false
	}
	if p.Scope != crewTeamAudienceWholeTeam && len(p.People) == 0 {
		return false
	}
	return !p.lastActivity().IsZero()
}

func (p crewTeamPairSession) allows(t crewTeam, viewer string, now time.Time) bool {
	viewer = strings.TrimSpace(viewer)
	if !p.active(now) || viewer == "" || viewer == p.OwnerID {
		return false
	}
	if !crewPairViewerInScope(t, viewer) {
		return false
	}
	if p.Scope == crewTeamAudienceWholeTeam {
		return true
	}
	return slices.Contains(p.People, viewer)
}

func crewPairViewerInScope(t crewTeam, viewer string) bool {
	if t.On && t.member(viewer) {
		return true
	}
	if crewLivesOnServer(t.ProjectID) && (crewServerProjectBuilder(t.ProjectID, viewer) || crewServerProjectAudienceAllows(t.ProjectID, viewer)) {
		return true
	}
	return false
}

func (t crewTeam) activePairForAgent(agentID string, now time.Time) (crewTeamPairSession, bool) {
	if len(t.Pairs) == 0 || strings.TrimSpace(agentID) == "" {
		return crewTeamPairSession{}, false
	}
	p, ok := t.Pairs[agentID]
	if !ok || !p.active(now) {
		return crewTeamPairSession{}, false
	}
	return p, true
}

// teamWrites is the Team rule for typing (#7998, owner 14 Dec): an agent shared with the Team lets every teammate
// type into its chat, with no Pair. Its owner (or, for an online project's agent, its maker) uses their own box.
// With agent sharing on (#8179, owner 14 Dec) nobody types without an approved Pair, Team or Shared alike.
func (t crewTeam) teamWrites(a crewTeamRegisteredAgent, viewer string) bool {
	viewer = strings.TrimSpace(viewer)
	if agentSharingOn() || !a.InTeam || a.Kind == "terminal" || viewer == "" || viewer == a.OwnerID || viewer == crewTeamProjectMaker(a.OwnerID) {
		return false
	}
	return crewPairViewerInScope(t, viewer)
}

// canWrite: viewer may type into agentID's chat, because the agent is Team or because they have a Pair on it.
func (t crewTeam) canWrite(agentID, viewer string, now time.Time) bool {
	if a, ok := t.Agents[agentID]; ok && t.teamWrites(a, viewer) {
		return true
	}
	return t.pairAllows(agentID, viewer, now)
}

// pairAllows is a Pair session alone (a Private chat's invited people); canWrite adds the Team rule.
func (t crewTeam) pairAllows(agentID, viewer string, now time.Time) bool {
	p, ok := t.activePairForAgent(agentID, now)
	if !ok {
		if pt, pid, linked := t.linkedProjectPair(agentID, now); linked {
			return pt.pairAllows(pid, viewer, now)
		}
		return false
	}
	return p.allows(t, viewer, now)
}

// linkedProjectPair: an online project's chat in a Team that includes the project keeps its Pair on the project's own
// record, where its owner started it. It returns that record and the chat's ID there, so every Team that includes the
// project shows the same Pair (Pairing, Join, sending) to the people picked for it (owner, 7 Dec).
func (t crewTeam) linkedProjectPair(agentID string, now time.Time) (crewTeam, string, bool) {
	reg, ok := t.Agents[agentID]
	if !ok || reg.ChatKey == "" {
		return crewTeam{}, "", false
	}
	project, isProject := crewTeamMemberProjectID(reg.OwnerID)
	maker := crewTeamProjectMaker(reg.OwnerID)
	if !isProject || maker == "" || project == t.ProjectID || !t.hasProject(project) {
		return crewTeam{}, "", false
	}
	pt, ok := readCrewServerTeamCached(project)
	if !ok || len(pt.Pairs) == 0 {
		return crewTeam{}, "", false
	}
	preg, ok := pt.registeredAgent(maker, reg.ChatKey)
	if !ok || preg.ID == "" {
		return crewTeam{}, "", false
	}
	if _, active := pt.activePairForAgent(preg.ID, now); !active {
		return crewTeam{}, "", false
	}
	return pt, preg.ID, true
}

func (t crewTeam) pairAllowsByOwnerTab(person, tab, viewer string, now time.Time) bool {
	if strings.TrimSpace(viewer) == "" || viewer == person {
		return false
	}
	reg, ok := t.registeredAgent(person, tab)
	if !ok || reg.ID == "" {
		return false
	}
	return t.chatInvite(reg.ID, viewer, now)
}

func (t crewTeam) hasActivePairForOwnerTab(person, tab string, now time.Time) bool {
	reg, ok := t.registeredAgent(person, tab)
	if !ok || reg.ID == "" {
		return false
	}
	_, active := t.activePairForAgent(reg.ID, now)
	return active || reg.ChatTeam || len(reg.ChatPeople) > 0
}

func (t crewTeam) pairAllowsByOwnerKey(ctx context.Context, person, key, viewer string, now time.Time) bool {
	key = strings.TrimSpace(key)
	if strings.TrimSpace(viewer) == "" || viewer == person {
		return false
	}
	if len(t.Agents) > 0 {
		id := key
		if reg, ok := t.registeredAgent(person, crewTeamRuleKey(ctx, t, person, key)); ok && reg.ID != "" {
			id = reg.ID
		}
		if t.chatInvite(id, viewer, now) {
			return true
		}
	}
	return crewJoinedTeamPairAllows(t.ProjectID, person, key, viewer, now)
}

// crewJoinedTeamPairAllows: a Pair on an online project's chat started from a Team that uses the project (its owner's
// Mac app, or a teammate's request there) is saved on that Team's record (#6799).
func crewJoinedTeamPairAllows(project, maker, chatKey, viewer string, now time.Time) bool {
	for _, t := range crewTeamsJoinedBy(project) {
		if len(t.Agents) == 0 {
			continue
		}
		if reg, ok := t.registeredAgent(crewTeamProjectMakerID(project, maker), chatKey); ok && reg.ID != "" && t.chatInvite(reg.ID, viewer, now) {
			return true
		}
	}
	return false
}

// crewTeamPairAllowsFor checks whether viewer has an active Pair session on owner's chatKey in project.
func crewTeamPairAllowsFor(ctx context.Context, project, owner, chatKey, viewer string) bool {
	if IsLocalMode() || strings.TrimSpace(project) == "" || strings.TrimSpace(viewer) == "" || viewer == owner {
		return false
	}
	t, err := readCrewTeam(project)
	if err != nil {
		return false
	}
	return t.pairAllowsByOwnerKey(ctx, owner, chatKey, viewer, time.Now().UTC())
}

func (t crewTeam) pairViewFor(agentID string, now time.Time) *crewTeamTabPair {
	return t.pairViewForViewer(agentID, "", now)
}

func (t crewTeam) pairViewForViewer(agentID, viewer string, now time.Time) *crewTeamTabPair {
	p, ok := t.activePairForAgent(agentID, now)
	if !ok {
		if pt, pid, linked := t.linkedProjectPair(agentID, now); linked {
			return pt.pairViewForViewer(pid, viewer, now)
		}
		return nil
	}
	scope := p.Scope
	if scope != crewTeamAudienceWholeTeam {
		scope = crewTeamAudienceChosen
	}
	labels := crewTeamPersonLabels(t)
	people := []crewTeamAudiencePerson{}
	if scope == crewTeamAudienceChosen {
		for _, id := range p.People {
			if crewPairViewerInScope(t, id) {
				people = append(people, crewTeamAudiencePerson{
					UserID: id,
					Name:   firstNonEmptyTrimmed(labels[id], crewPersonShortName(id)),
				})
			}
		}
		if len(people) == 0 {
			return nil
		}
	}
	viewer = strings.TrimSpace(viewer)
	return &crewTeamTabPair{
		Active:         true,
		Scope:          apicontract.TeamPairScope(scope),
		People:         people,
		Joined:         viewer != "" && viewer != p.OwnerID && slices.Contains(p.JoinedBy, viewer),
		StartedAt:      p.StartedAt.UTC().Format(time.RFC3339),
		LastActivityAt: p.lastActivity().UTC().Format(time.RFC3339),
	}
}

func (t crewTeam) pairDisplayNames(agentID string, now time.Time) (string, []string) {
	v := t.pairViewFor(agentID, now)
	if v == nil || !v.Active {
		return "", nil
	}
	if v.Scope == crewTeamAudienceWholeTeam {
		return crewTeamAudienceWholeTeam, nil
	}
	names := make([]string, 0, len(v.People))
	for _, p := range v.People {
		if p.Name != "" {
			names = append(names, p.Name)
		}
	}
	return crewTeamAudienceChosen, names
}

func (t crewTeam) pendingPairRequestsForOwner(ownerID string, now time.Time) []crewTeamPairRequestView {
	if len(t.PairRequests) == 0 || strings.TrimSpace(ownerID) == "" {
		return nil
	}
	labels := crewTeamPersonLabels(t)
	out := []crewTeamPairRequestView{}
	for _, req := range t.PairRequests {
		if req.Status != "pending" || req.OwnerID != ownerID {
			continue
		}
		if now.Sub(req.CreatedAt) > crewTeamPairRequestTTL {
			continue
		}
		if !crewPairViewerInScope(t, req.RequesterID) {
			continue
		}
		name := ""
		if a, ok := t.Agents[req.AgentID]; ok {
			name = a.Name
		}
		out = append(out, crewTeamPairRequestView{
			ID:            req.ID,
			AgentID:       req.AgentID,
			AgentName:     name,
			OwnerID:       req.OwnerID,
			RequesterID:   req.RequesterID,
			RequesterName: firstNonEmptyTrimmed(labels[req.RequesterID], crewPersonShortName(req.RequesterID)),
			Note:          req.Note,
			Status:        apicontract.TeamPairRequestStatus(req.Status),
			CreatedAt:     req.CreatedAt.UTC().Format(time.RFC3339),
		})
	}
	return out
}

// crewJoinedPairRequestsForMaker are pending Pair requests on the Teams an online project joined, for agents this
// person made there. The maker need not be in that Team (owner, 2 Dec), so none of the Team's own views reach them;
// the project's Team tab shows them under the project's own agent IDs, which its chat headers match on.
func crewJoinedPairRequestsForMaker(project, viewer string, own crewTeam, now time.Time) []crewTeamPairRequestView {
	if project == "" || viewer == "" || !crewLivesOnServer(project) || !crewServerProjectBuilder(project, viewer) {
		return nil
	}
	maker := crewTeamProjectMakerID(project, viewer)
	var out []crewTeamPairRequestView
	for _, team := range crewTeamsJoinedBy(project) {
		for _, req := range team.pendingPairRequestsForOwner(viewer, now) {
			a, ok := team.Agents[req.AgentID]
			if !ok || a.OwnerID != maker {
				continue
			}
			if reg, ok := own.registeredAgent(viewer, a.ChatKey); ok && reg.ID != "" {
				req.AgentID = reg.ID
			}
			out = append(out, req)
		}
	}
	logOnChange("pair_joined|"+project+"|"+viewer, "[CREW_PAIR] event=joined_requests_shown project=%s owner=%s count=%d", project, logUsernameForUserID(viewer), len(out))
	return out
}

// crewJoinedTeamWithPairRequest is the Team (joined by this online project) that holds the maker's pending request.
func crewJoinedTeamWithPairRequest(project, caller, requestID string) (string, bool) {
	if project == "" || caller == "" || requestID == "" || !crewLivesOnServer(project) || !crewServerProjectBuilder(project, caller) {
		return "", false
	}
	maker := crewTeamProjectMakerID(project, caller)
	for _, team := range crewTeamsJoinedBy(project) {
		for _, req := range team.PairRequests {
			if req.ID == requestID && req.OwnerID == caller && team.Agents[req.AgentID].OwnerID == maker {
				return team.ProjectID, true
			}
		}
	}
	return "", false
}

func (t crewTeam) pairRequestForTeammate(agentID, viewer string, now time.Time) *crewTeamPairRequestView {
	if len(t.PairRequests) == 0 || strings.TrimSpace(agentID) == "" || strings.TrimSpace(viewer) == "" {
		return nil
	}
	for _, req := range t.PairRequests {
		if req.AgentID != agentID || req.RequesterID != viewer {
			continue
		}
		if now.Sub(req.CreatedAt) > crewTeamPairRequestTTL {
			continue
		}
		return &crewTeamPairRequestView{
			ID:          req.ID,
			AgentID:     req.AgentID,
			OwnerID:     req.OwnerID,
			RequesterID: req.RequesterID,
			Note:        req.Note,
			Status:      apicontract.TeamPairRequestStatus(req.Status),
			CreatedAt:   req.CreatedAt.UTC().Format(time.RFC3339),
		}
	}
	return nil
}

func (t *crewTeam) pruneExpiredPairs(now time.Time) bool {
	changed := false
	for id, p := range t.Pairs {
		if !p.active(now) {
			delete(t.Pairs, id)
			changed = true
		}
	}
	if len(t.PairRequests) > 0 {
		kept := t.PairRequests[:0]
		for _, req := range t.PairRequests {
			if now.Sub(req.CreatedAt) <= crewTeamPairRequestTTL {
				kept = append(kept, req)
			} else {
				changed = true
			}
		}
		t.PairRequests = kept
	}
	return changed
}

func sanitizePairPeople(t crewTeam, owner string, people []string) ([]string, error) {
	out := []string{}
	for _, id := range people {
		id = strings.TrimSpace(id)
		if id == "" || id == owner || id == crewTeamRowRunsAs(owner) || slices.Contains(out, id) {
			continue
		}
		if !crewPairViewerInScope(t, id) {
			return nil, errCrewTeamAudiencePerson
		}
		out = append(out, id)
	}
	if len(out) > crewTeamAudienceMaxPeople {
		return nil, errCrewTeamAudiencePerson
	}
	return out, nil
}

var crewPairTouchLast sync.Map // key: project+"\x00"+agentID -> time.Time

// touchCrewTeamPairActivity refreshes LastActivityAt on an active Pair session (debounced
// to once per minute) so the 2-hour idle auto-stop timer resets on every message, and
// ensures a paired teammate who sends a message is recorded in JoinedBy.
func touchCrewTeamPairActivity(ctx context.Context, project, agentID, actorUserID string) {
	if IsLocalMode() || strings.TrimSpace(project) == "" || strings.TrimSpace(agentID) == "" {
		return
	}
	now := time.Now().UTC()
	actorUserID = strings.TrimSpace(actorUserID)
	cacheKey := project + "\x00" + agentID
	recentlyTouched := false
	if prev, ok := crewPairTouchLast.Load(cacheKey); ok {
		if last, ok := prev.(time.Time); ok && now.Sub(last) < crewTeamPairTouchDebounce {
			recentlyTouched = true
		}
	}
	if recentlyTouched && actorUserID == "" {
		return
	}
	if t, err := readCrewTeam(project); err == nil {
		if _, own := t.activePairForAgent(agentID, now); !own {
			if pt, pid, linked := t.linkedProjectPair(agentID, now); linked {
				touchCrewTeamPairActivity(ctx, pt.ProjectID, pid, actorUserID)
				return
			}
		}
	}
	_, err := updateCrewTeam(project, func(t *crewTeam) (bool, error) {
		p, ok := t.activePairForAgent(agentID, now)
		if !ok {
			return false, nil
		}
		needsJoin := actorUserID != "" && actorUserID != p.OwnerID && !slices.Contains(p.JoinedBy, actorUserID)
		if recentlyTouched && !needsJoin {
			return false, nil
		}
		p.LastActivityAt = now
		if needsJoin {
			p.JoinedBy = append(p.JoinedBy, actorUserID)
		}
		if t.Pairs == nil {
			t.Pairs = map[string]crewTeamPairSession{}
		}
		t.Pairs[agentID] = p
		return true, nil
	})
	if err == nil {
		crewPairTouchLast.Store(cacheKey, now)
	}
}

func filterJoinedBy(joined []string, scope string, people []string) []string {
	if len(joined) == 0 {
		return nil
	}
	out := make([]string, 0, len(joined))
	for _, id := range joined {
		id = strings.TrimSpace(id)
		if id == "" || slices.Contains(out, id) {
			continue
		}
		if scope == crewTeamAudienceWholeTeam || slices.Contains(people, id) {
			out = append(out, id)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// joinCrewTeamPairSession records that an admitted paired teammate has accepted/joined this
// Pair session, so the app does not re-notify or show an unaccepted Join invite across reloads.
func joinCrewTeamPairSession(ctx context.Context, project, viewer, agentKey string) (crewTeam, string, *crewTeamTabPair, error) {
	viewer = strings.TrimSpace(viewer)
	agentKey = strings.TrimSpace(agentKey)
	if viewer == "" || agentKey == "" {
		return crewTeam{}, "", nil, errCrewPairNotVisible
	}
	now := time.Now().UTC()
	if t, err := readCrewTeam(project); err == nil {
		id := agentKey
		for key, a := range t.Agents {
			if key == agentKey || a.ID == agentKey || a.ChatKey == agentKey {
				id = key
				break
			}
		}
		if _, own := t.activePairForAgent(id, now); !own {
			if pt, pid, linked := t.linkedProjectPair(id, now); linked {
				log.Printf("[CREW_PAIR] project=%s event=pair_join_linked agent=%s pair_project=%s pair_agent=%s user=%s", project, id, pt.ProjectID, pid, logUsernameForUserID(viewer))
				_, _, view, err := joinCrewTeamPairSession(ctx, pt.ProjectID, viewer, pid)
				if err != nil {
					return crewTeam{}, "", nil, err
				}
				// The caller's Team record is unchanged; its rows read the project's Pair (linkedProjectPair).
				return t, id, view, nil
			}
		}
	}
	var resolvedID string
	var view *crewTeamTabPair
	saved, err := updateCrewTeam(project, func(t *crewTeam) (bool, error) {
		t.pruneExpiredPairs(now)
		agentID := agentKey
		if _, ok := t.Pairs[agentID]; !ok {
			for id, a := range t.Agents {
				if a.ID == agentKey || a.ChatKey == agentKey {
					agentID = id
					break
				}
			}
		}
		p, ok := t.activePairForAgent(agentID, now)
		if !ok || !p.allows(*t, viewer, now) {
			// A Team agent has nothing to join: every teammate types into it already (#7998).
			if a, registered := t.Agents[agentID]; registered && t.teamWrites(a, viewer) {
				resolvedID = agentID
				return false, nil
			}
			return false, errCrewPairNotVisible
		}
		resolvedID = agentID
		if slices.Contains(p.JoinedBy, viewer) {
			view = t.pairViewForViewer(agentID, viewer, now)
			return false, nil
		}
		p.JoinedBy = append(p.JoinedBy, viewer)
		t.Pairs[agentID] = p
		view = t.pairViewForViewer(agentID, viewer, now)
		log.Printf("[CREW_PAIR] project=%s event=pair_join agent=%s user=%s", project, agentID, logUsernameForUserID(viewer))
		return true, nil
	})
	if err != nil {
		return crewTeam{}, "", nil, err
	}
	return saved, resolvedID, view, nil
}

// setCrewTeamPairSession starts, updates, or stops a standalone Pair session on one of the
// caller's own agents. Never modifies Share (InTeam / Rule).
func setCrewTeamPairSession(ctx context.Context, project, owner, agentKey, action, scope string, people []string) (crewTeam, string, *crewTeamTabPair, error) {
	action = strings.TrimSpace(strings.ToLower(action))
	if action == "" {
		action = "start"
	}
	if action != "view" && action != "participate" && action != "revoke" && action != "stop_chat" && action != "start" && action != "stop" && action != "add" && action != "remove" {
		return crewTeam{}, "", nil, errors.New("action must be start, stop, add, remove, or join")
	}

	actor := owner
	if existing, err := readCrewTeam(project); err == nil {
		actor = crewTeamRuleActor(existing, owner, agentKey)
	}
	_, agentID, err := crewTeamOwnAgent(ctx, project, actor, agentKey)
	if err != nil {
		return crewTeam{}, "", nil, errCrewPairForbidden
	}

	now := time.Now().UTC()
	var view *crewTeamTabPair
	saved, err := updateCrewTeam(project, func(t *crewTeam) (bool, error) {
		if !t.On && !(crewLivesOnServer(project) && crewServerProjectBuilder(project, owner)) {
			return false, errCrewPairTeamOff
		}
		if a, ok := t.Agents[agentID]; ok && a.Kind == "terminal" {
			return false, errCrewPairTerminal
		}
		t.pruneExpiredPairs(now)
		if t.Pairs == nil {
			t.Pairs = map[string]crewTeamPairSession{}
		}

		switch action {
		case "view", "participate", "revoke", "stop_chat":
			if err := t.editChatAccess(agentID, owner, action, scope, people, now); err != nil {
				return false, err
			}
		case "stop":
			delete(t.Pairs, agentID)
			log.Printf("[CREW_PAIR] project=%s event=pair_stop agent=%s owner=%s", project, agentID, logUsernameForUserID(owner))

		case "start":
			s := strings.TrimSpace(scope)
			if s == "" {
				if len(people) > 0 {
					s = crewTeamAudienceChosen
				} else {
					s = crewTeamAudienceWholeTeam
				}
			}
			if s != crewTeamAudienceChosen && s != crewTeamAudienceWholeTeam {
				return false, errCrewPairInvalidScope
			}
			var list []string
			if s == crewTeamAudienceChosen {
				list, err = sanitizePairPeople(*t, owner, people)
				if err != nil {
					return false, err
				}
				if len(list) == 0 {
					return false, errCrewPairEmptyPeople
				}
			}
			prev, had := t.activePairForAgent(agentID, now)
			startedAt := now
			var joinedBy []string
			if had {
				startedAt = prev.StartedAt
				joinedBy = filterJoinedBy(prev.JoinedBy, s, list)
			}
			t.Pairs[agentID] = crewTeamPairSession{
				AgentID:        agentID,
				OwnerID:        owner,
				Scope:          s,
				People:         list,
				JoinedBy:       joinedBy,
				StartedAt:      startedAt,
				LastActivityAt: now,
			}
			// Starting Pair with matching requester(s) fulfills their pending Pair requests.
			kept := t.PairRequests[:0]
			for _, req := range t.PairRequests {
				if req.AgentID == agentID && (s == crewTeamAudienceWholeTeam || slices.Contains(list, req.RequesterID)) {
					continue
				}
				kept = append(kept, req)
			}
			t.PairRequests = kept
			log.Printf("[CREW_PAIR] project=%s event=pair_start agent=%s owner=%s scope=%s people=%d", project, agentID, logUsernameForUserID(owner), s, len(list))

		case "add":
			addList, err := sanitizePairPeople(*t, owner, people)
			if err != nil {
				return false, err
			}
			if len(addList) == 0 {
				return false, errCrewPairEmptyPeople
			}
			prev, had := t.activePairForAgent(agentID, now)
			merged := []string{}
			startedAt := now
			var joinedBy []string
			if had {
				startedAt = prev.StartedAt
				joinedBy = prev.JoinedBy
				merged = append(merged, prev.People...)
			}
			for _, id := range addList {
				if !slices.Contains(merged, id) {
					merged = append(merged, id)
				}
			}
			t.Pairs[agentID] = crewTeamPairSession{
				AgentID:        agentID,
				OwnerID:        owner,
				Scope:          crewTeamAudienceChosen,
				People:         merged,
				JoinedBy:       filterJoinedBy(joinedBy, crewTeamAudienceChosen, merged),
				StartedAt:      startedAt,
				LastActivityAt: now,
			}
			kept := t.PairRequests[:0]
			for _, req := range t.PairRequests {
				if req.AgentID == agentID && slices.Contains(merged, req.RequesterID) {
					continue
				}
				kept = append(kept, req)
			}
			t.PairRequests = kept
			log.Printf("[CREW_PAIR] project=%s event=pair_add agent=%s owner=%s people=%d", project, agentID, logUsernameForUserID(owner), len(merged))

		case "remove":
			prev, had := t.activePairForAgent(agentID, now)
			if !had {
				return false, nil
			}
			removeSet := map[string]bool{}
			for _, id := range people {
				removeSet[strings.TrimSpace(id)] = true
			}
			next := []string{}
			for _, id := range prev.People {
				if !removeSet[id] {
					next = append(next, id)
				}
			}
			if len(next) == 0 {
				delete(t.Pairs, agentID)
			} else {
				prev.Scope = crewTeamAudienceChosen
				prev.People = next
				prev.JoinedBy = filterJoinedBy(prev.JoinedBy, crewTeamAudienceChosen, next)
				prev.LastActivityAt = now
				t.Pairs[agentID] = prev
			}
			log.Printf("[CREW_PAIR] project=%s event=pair_remove agent=%s owner=%s remaining=%d", project, agentID, logUsernameForUserID(owner), len(next))
		}
		view = t.pairViewFor(agentID, now)
		return true, nil
	})
	if err != nil {
		return crewTeam{}, "", nil, err
	}
	return saved, agentID, view, nil
}

type crewPairRequestInput struct {
	AgentID     string `json:"agent_id"`
	Action      string `json:"action"` // request | cancel | approve | approve_everyone | decline
	RequestID   string `json:"request_id,omitempty"`
	RequesterID string `json:"requester_id,omitempty"`
	Note        string `json:"note,omitempty"`
}

func mutateCrewTeamPairRequest(ctx context.Context, project, caller string, in crewPairRequestInput) (crewTeam, *crewTeamTabPair, *crewTeamPairRequestView, error) {
	action := strings.TrimSpace(strings.ToLower(in.Action))
	if action == "" {
		action = "request"
	}

	// For a server project whose co-owner's agent isn't in team.json yet, register it first when requesting Pair.
	if action == "request" && !IsLocalMode() && crewLivesOnServer(project) && crewServerProjectBuilder(project, caller) {
		if _, sa, agentOwner, found := crewServerPairAgent(ctx, project, caller, strings.TrimSpace(in.AgentID)); found && agentOwner != "" && agentOwner != caller {
			if _, ensuredID, err := crewServerEnsureOwnAgent(ctx, project, agentOwner, sa.ChatKey); err == nil && ensuredID != "" {
				in.AgentID = ensuredID
			}
		}
	}

	// A maker answers a request saved on a Team their online project joined, which they need not be in (owner, 2 Dec):
	// it is answered on that Team, and only by the request's owner (checked below).
	joinedMaker := false
	if action == "approve" || action == "approve_everyone" || action == "decline" {
		if team, ok := crewJoinedTeamWithPairRequest(project, caller, strings.TrimSpace(in.RequestID)); ok {
			log.Printf("[CREW_PAIR] event=joined_request_answer project=%s team=%s request=%s action=%s owner=%s", project, team, in.RequestID, action, logUsernameForUserID(caller))
			project, joinedMaker = team, true
		}
	}

	now := time.Now().UTC()
	var outPair *crewTeamTabPair
	var outReq *crewTeamPairRequestView
	var notifyOwner, notifyProject, notifyChat, notifyAgent string

	saved, err := updateCrewTeam(project, func(t *crewTeam) (bool, error) {
		if !joinedMaker && !crewPairViewerInScope(*t, caller) {
			return false, errCrewPairNotVisible
		}
		t.pruneExpiredPairs(now)

		switch action {
		case "request":
			agentID := strings.TrimSpace(in.AgentID)
			a, ok := t.Agents[agentID]
			a = t.withProjectRecord(a) // an online project's chat is shared as its own record says (#6102)
			if !ok || a.ID == "" || (!a.InTeam && !t.chatInvite(agentID, caller, now)) {
				return false, errCrewPairNotVisible
			}
			if a.Kind == "terminal" {
				return false, errCrewPairTerminal
			}
			owner := a.OwnerID
			if maker := crewTeamProjectMaker(owner); maker != "" {
				owner = maker
			}
			if owner == caller {
				return false, errors.New("use Pair directly on your own chat")
			}
			note := strings.TrimSpace(in.Note)
			if runes := []rune(note); len(runes) > crewTeamPairRequestMaxNote {
				note = string(runes[:crewTeamPairRequestMaxNote])
			}
			req := crewTeamPairRequest{
				ID:          "pair-req-" + uuid.NewString()[:8],
				AgentID:     agentID,
				OwnerID:     owner,
				RequesterID: caller,
				Note:        note,
				CreatedAt:   now,
				Status:      "pending",
			}
			replaced := false
			for i := range t.PairRequests {
				if t.PairRequests[i].AgentID == agentID && t.PairRequests[i].RequesterID == caller {
					req.ID = t.PairRequests[i].ID
					t.PairRequests[i] = req
					replaced = true
					break
				}
			}
			if !replaced {
				t.PairRequests = append(t.PairRequests, req)
			}
			outReq = t.pairRequestForTeammate(agentID, caller, now)
			ownerInTeam := t.On && t.member(owner)
			log.Printf("[CREW_PAIR] project=%s event=pair_request agent=%s requester=%s owner=%s owner_in_team=%t", project, agentID, logUsernameForUserID(caller), logUsernameForUserID(owner), ownerInTeam)
			// The maker of an online project's agent may not be in this Team, so no Team view reaches them: tell them,
			// and their project's Team tab shows the request (crewJoinedPairRequestsForMaker).
			if online, ok := crewTeamMemberProjectID(a.OwnerID); ok && !ownerInTeam {
				notifyOwner, notifyProject, notifyChat, notifyAgent = owner, online, a.ChatKey, a.Name
			}
			return true, nil

		case "cancel":
			agentID := strings.TrimSpace(in.AgentID)
			kept := t.PairRequests[:0]
			changed := false
			for _, req := range t.PairRequests {
				if req.RequesterID == caller && (req.AgentID == agentID || (in.RequestID != "" && req.ID == in.RequestID)) {
					changed = true
					continue
				}
				kept = append(kept, req)
			}
			t.PairRequests = kept
			if changed {
				log.Printf("[CREW_PAIR] project=%s event=pair_request_cancel agent=%s requester=%s", project, agentID, logUsernameForUserID(caller))
			}
			return changed, nil

		case "approve", "approve_everyone", "decline":
			idx := -1
			for i, req := range t.PairRequests {
				if req.OwnerID != caller {
					continue
				}
				if in.RequestID != "" && req.ID == in.RequestID {
					idx = i
					break
				}
				if in.AgentID != "" && req.AgentID == strings.TrimSpace(in.AgentID) && (in.RequesterID == "" || req.RequesterID == strings.TrimSpace(in.RequesterID)) {
					idx = i
					break
				}
			}
			if idx < 0 {
				return false, errors.New("pair request not found")
			}
			req := t.PairRequests[idx]
			if action == "decline" {
				t.PairRequests[idx].Status = "declined"
				t.PairRequests[idx].CreatedAt = now
				log.Printf("[CREW_PAIR] project=%s event=pair_request_declined agent=%s requester=%s owner=%s", project, req.AgentID, logUsernameForUserID(req.RequesterID), logUsernameForUserID(caller))
				return true, nil
			}
			if t.Pairs == nil {
				t.Pairs = map[string]crewTeamPairSession{}
			}
			scope, people := crewTeamAudienceChosen, []string{req.RequesterID}
			if action == "approve_everyone" {
				scope, people = crewTeamAudienceWholeTeam, nil
			}
			if err := t.editChatAccess(req.AgentID, caller, "participate", scope, people, now); err != nil {
				return false, err
			}
			outPair = t.pairViewFor(req.AgentID, now)
			log.Printf("[CREW_PAIR] project=%s event=pair_request_approved action=%s agent=%s requester=%s owner=%s", project, action, req.AgentID, logUsernameForUserID(req.RequesterID), logUsernameForUserID(caller))
			return true, nil
		}
		return false, errors.New("unknown pair-request action")
	})
	if err != nil {
		return crewTeam{}, nil, nil, err
	}
	if notifyOwner != "" {
		go notifyPairRequestToMaker(notifyOwner, notifyProject, notifyChat, notifyAgent, crewPersonShortName(caller))
	}
	return saved, outPair, outReq, nil
}

// notifyPairRequestToMaker tells an online agent's maker that a teammate asked to Pair, opening that chat.
func notifyPairRequestToMaker(owner, project, chatKey, agentName, requester string) {
	title := firstNonEmptyTrimmed(requester, "A teammate") + " asks to Pair on " + firstNonEmptyTrimmed(agentName, "your agent")
	session := "pair-request:" + project
	notifyEnqueue(notifyJob{
		event:   notifyEventNeedsYou,
		session: session,
		owner:   owner,
		direct: []notifyDirect{{
			user: owner,
			msg:  notifyMessage{Title: title, Body: "Open the chat to approve or decline.", Route: notifyChatRoute(project, chatKey), Session: session},
		}},
	})
}

// handleCrewTeamPair is POST /api/crew-teams/{project}/pair.
func (api *StreamingAPI) handleCrewTeamPair(w http.ResponseWriter, r *http.Request) {
	if IsLocalMode() {
		externalError(w, http.StatusConflict, "pair_needs_server", "Pair runs through your Team's server.")
		return
	}
	claims := GetUserFromContext(r.Context())
	if !crewChatWebsiteClaims(claims) {
		externalError(w, http.StatusForbidden, "chat_signin_required", "Sign in through the app or website to manage Pair.")
		return
	}
	project := strings.TrimSpace(mux.Vars(r)["project"])
	var in struct {
		AgentID  string   `json:"agent_id"`
		AgentKey string   `json:"agent_key"`
		Action   string   `json:"action"`
		Scope    string   `json:"scope"`
		People   []string `json:"people"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&in); err != nil {
		externalError(w, http.StatusBadRequest, "invalid_json", "Send a valid Pair request.")
		return
	}
	key := firstNonEmptyTrimmed(in.AgentID, in.AgentKey)
	if key == "" {
		externalError(w, http.StatusBadRequest, "missing_agent", "Choose which chat to Pair.")
		return
	}
	var (
		agentID string
		pair    *crewTeamTabPair
		err     error
	)
	if strings.EqualFold(strings.TrimSpace(in.Action), "join") {
		_, agentID, pair, err = joinCrewTeamPairSession(r.Context(), project, claims.UserID, key)
	} else {
		_, agentID, pair, err = setCrewTeamPairSession(r.Context(), project, claims.UserID, key, in.Action, in.Scope, in.People)
	}
	if err != nil {
		status := http.StatusBadRequest
		code := "pair_invalid"
		switch {
		case errors.Is(err, errCrewPairForbidden), errors.Is(err, errCrewPairNotVisible):
			status, code = http.StatusForbidden, "pair_forbidden"
		case errors.Is(err, errCrewPairTeamOff):
			status, code = http.StatusConflict, "team_off"
		case errors.Is(err, errCrewPairTerminal):
			status, code = http.StatusForbidden, "pair_unsupported"
		}
		log.Printf("[CREW_PAIR] project=%s event=pair_refused user=%s agent=%q action=%s reason=%s", project, logUsernameForUserID(claims.UserID), key, in.Action, code)
		externalError(w, status, code, err.Error())
		return
	}
	externalJSON(w, map[string]any{
		"ok":       true,
		"agent_id": agentID,
		"pair":     pair,
	})
}

// handleCrewTeamPairRequest is POST /api/crew-teams/{project}/pair-request.
func (api *StreamingAPI) handleCrewTeamPairRequest(w http.ResponseWriter, r *http.Request) {
	if IsLocalMode() {
		externalError(w, http.StatusConflict, "pair_needs_server", "Pair requests run through your Team's server.")
		return
	}
	claims := GetUserFromContext(r.Context())
	if !crewChatWebsiteClaims(claims) {
		externalError(w, http.StatusForbidden, "chat_signin_required", "Sign in through the app or website to request Pair.")
		return
	}
	project := strings.TrimSpace(mux.Vars(r)["project"])
	var in crewPairRequestInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&in); err != nil {
		externalError(w, http.StatusBadRequest, "invalid_json", "Send a valid Pair request.")
		return
	}
	_, pair, reqView, err := mutateCrewTeamPairRequest(r.Context(), project, claims.UserID, in)
	if err != nil {
		status := http.StatusBadRequest
		code := "pair_request_invalid"
		if errors.Is(err, errCrewPairNotVisible) || errors.Is(err, errCrewPairTerminal) {
			status, code = http.StatusForbidden, "pair_request_forbidden"
		}
		externalError(w, status, code, err.Error())
		return
	}
	externalJSON(w, map[string]any{
		"ok":      true,
		"pair":    pair,
		"request": reqView,
	})
}
