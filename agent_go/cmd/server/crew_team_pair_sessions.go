package server

import (
	"context"
	"errors"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// Sharing is pairing (#8197, owner 15 Dec: "an agent belongs to a person and when we share it with someone it is
// paired"). An agent's one choice, Only me, Chosen people or Whole Team (crewTeamRegisteredAgent.InTeam / People), is
// also who works in its chat: anyone it is shared with reads it, types in it, and their agents may message it. There
// are no Pair sessions, requests, approvals or joins.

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

// sharedAgent is agentID with its audience as saved (an online project's agent as its project's own record has it).
func (t crewTeam) sharedAgent(agentID string) (crewTeamRegisteredAgent, bool) {
	a, ok := t.Agents[strings.TrimSpace(agentID)]
	if !ok {
		return a, false
	}
	return t.withProjectRecord(a), true
}

// pairAllows: agentID is shared with viewer (Whole Team, or viewer is one of its chosen people), so viewer reads it,
// types in it and their agents may message it. Its own person (or an online project's maker) uses their own box.
func (t crewTeam) pairAllows(agentID, viewer string, now time.Time) bool {
	a, ok := t.sharedAgent(agentID)
	if !ok || viewer == crewTeamProjectMaker(a.OwnerID) || !a.sharedWith(viewer) {
		return false
	}
	return crewPairViewerInScope(t, viewer)
}

// canWrite: viewer may type into agentID's chat. A terminal agent's chat is typed in from its terminal.
func (t crewTeam) canWrite(agentID, viewer string, now time.Time) bool {
	if a, ok := t.Agents[agentID]; ok && a.Kind == "terminal" {
		return false
	}
	return t.pairAllows(agentID, viewer, now)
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
	return t.withProjectRecord(reg).audience() != crewTeamAudienceOnlyMe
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
	return t.pairAllowsByOwnerKey(ctx, owner, chatKey, viewer, time.Now().UTC())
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
	scope := a.audience()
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
		Active: true,
		Scope:  apicontract.TeamPairScope(scope),
		People: people,
		Joined: viewer != "" && a.sharedWith(viewer),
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
