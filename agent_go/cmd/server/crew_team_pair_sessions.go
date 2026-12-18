package server

import (
	"context"
	"errors"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
)

// Pair controls visibility. Direct input additionally requires Can type (#8510).
var (
	errCrewPairForbidden  = errors.New("only the agent's own person changes who works in its chat")
	errCrewPairTerminal   = errors.New("a terminal agent's chat is typed in from its terminal only")
	errCrewPairNotVisible = errors.New("this agent is not shared with you")
)

// crewTeamTabPair is "you work in this chat": the agent's audience as its row shows it.
type crewTeamTabPair = apicontract.TeamPairState

// crewPairViewerInScope: viewer is someone an agent in t can be shared with (in the Team, or in the online project).
func crewPairViewerInScope(t crewTeam, viewer string) bool {
	if t.On && t.member(viewer) {
		return true
	}
	if crewLivesOnServer(t.ProjectID) && (crewServerProjectBuilder(t.ProjectID, viewer) || crewServerProjectAudienceAllows(t.ProjectID, viewer)) {
		return true
	}
	return false
}

// crewPairChosenOutsider: viewer is an active company member outside the Team whom this agent's owner chose on its
// Pairing list (Online Agents v1, #9057). It admits that one agent's chat only: never the Team's other agents, files or
// chats, which keep the Team-wide crewPairViewerInScope check.
func crewPairChosenOutsider(t crewTeam, a crewTeamRegisteredAgent, viewer string) bool {
	viewer = strings.TrimSpace(viewer)
	return viewer != "" && featureflags.On("online_agents_v1") && slices.Contains(a.People, viewer) &&
		!crewPairViewerInScope(t, viewer) && crewTeamAccountActive(viewer)
}

// crewPairViewerInScopeFor is crewPairViewerInScope for one agent's chat: the Team scope, or chosen on its Pairing list.
func crewPairViewerInScopeFor(t crewTeam, a crewTeamRegisteredAgent, viewer string) bool {
	return crewPairViewerInScope(t, viewer) || crewPairChosenOutsider(t, a, viewer)
}

// sharedAgent is agentID with its audience as saved (an online project's agent as its project's own record has it).
func (t crewTeam) sharedAgent(agentID string) (crewTeamRegisteredAgent, bool) {
	a, ok := t.Agents[strings.TrimSpace(agentID)]
	if !ok {
		return a, false
	}
	return t.withProjectRecord(a), true
}

// pairAllows and canWrite resolve the same current invitation, including
// the authoritative project record for a linked chat.
func (t crewTeam) pairAllows(agentID, viewer string, now time.Time) bool {
	a, ok := t.sharedAgent(agentID)
	return ok && viewer != crewTeamProjectMaker(a.OwnerID) && a.canReadAt(viewer, now) && crewPairViewerInScopeFor(t, a, viewer)
}

func (t crewTeam) canWrite(agentID, viewer string, now time.Time) bool {
	a, ok := t.sharedAgent(agentID)
	return ok && viewer != crewTeamProjectMaker(a.OwnerID) && a.canPairTypeAt(viewer, now) && crewPairViewerInScopeFor(t, a, viewer)
}

// chatInvite is the same answer for reading the chat and its history.
func (t crewTeam) chatInvite(id, viewer string, now time.Time) bool {
	return t.pairAllows(id, viewer, now)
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

// hasActivePairForOwnerTab: the person's agent is shared with someone.
func (t crewTeam) hasActivePairForOwnerTab(person, tab string, now time.Time) bool {
	reg, ok := t.registeredAgent(person, tab)
	if !ok || reg.ID == "" {
		return false
	}
	return t.withProjectRecord(reg).audienceAt(now) != crewTeamAudienceOnlyMe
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

// crewJoinedTeamPairAllows: an online project's chat may be shared from a Team that uses the project (#6799).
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

// crewTeamPairAllowsFor: owner's chatKey in project is shared with viewer.
func crewTeamPairAllowsFor(ctx context.Context, project, owner, chatKey, viewer string) bool {
	if IsLocalMode() || strings.TrimSpace(project) == "" || strings.TrimSpace(viewer) == "" || viewer == owner {
		return false
	}
	t, err := readCrewTeam(project)
	if err != nil {
		return false
	}
	return t.pairAllowsByOwnerKey(ctx, owner, chatKey, viewer, crewPairNow())
}

func (t crewTeam) pairViewFor(agentID string, now time.Time) *crewTeamTabPair {
	return t.pairViewForViewer(agentID, "", now)
}

// pairViewForViewer is who works in the agent's chat, or nil when it is Only me.
func (t crewTeam) pairViewForViewer(agentID, viewer string, now time.Time) *crewTeamTabPair {
	a, ok := t.sharedAgent(agentID)
	if !ok {
		return nil
	}
	scope := a.audienceAt(now)
	if scope == crewTeamAudienceOnlyMe {
		return nil
	}
	people := []crewTeamAudiencePerson{}
	if scope == crewTeamAudienceChosen {
		labels := crewTeamPersonLabels(t)
		for _, id := range a.People {
			if crewPairViewerInScope(t, id) {
				people = append(people, crewTeamAudiencePerson{UserID: id, Name: firstNonEmptyTrimmed(labels[id], crewPersonShortName(id))})
			}
		}
		if len(people) == 0 {
			return nil
		}
	}
	viewer = strings.TrimSpace(viewer)
	return &crewTeamTabPair{
		Active:    true,
		Scope:     apicontract.TeamPairScope(scope),
		People:    people,
		Joined:    viewer != "" && a.canReadAt(viewer, now),
		ExpiresAt: a.activePairExpiresAt(now),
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

// sanitizePairPeople keeps chosen people who are in scope, without the agent's own person.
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

// crewTeamAudienceRefusal logs one refused access decision on a person's agent and returns err.
func crewTeamAudienceRefusal(project, agentID, viewer, what, reason string, err error) error {
	log.Printf("[CREW_TEAM] event=agent_access project=%s agent=%s viewer=%s what=%s outcome=refused reason=%s", project, agentID, logUsernameForUserID(viewer), what, reason)
	return err
}
