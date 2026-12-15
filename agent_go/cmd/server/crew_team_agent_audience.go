package server

import (
	"errors"
	"slices"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// Every agent has one sharing choice (#8197, owner 15 Dec): "Who works in this chat?" Only me, Chosen people or Whole
// Team. Sharing is pairing: anyone it is shared with reads it, types in it, and their agents may message it. There is
// no read-only Team level, no separate Shared level and no Pair request or approval.
const (
	crewTeamAudienceOnlyMe    = "only_me"
	crewTeamAudienceWholeTeam = "whole_team"
	crewTeamAudienceChosen    = "chosen"
	crewTeamAudienceMaxPeople = 200
	// crewTeamSharingModel marks a Team record already moved to the one audience (#8197).
	crewTeamSharingModel = 1
)

var errCrewTeamAudiencePerson = errors.New("choose people who are in this Team")

// crewTeamAudiencePerson is one chosen person the agent is shared with.
type crewTeamAudiencePerson = apicontract.TeamAudiencePerson

// audience is the agent's sharing choice: only_me, chosen or whole_team.
func (a crewTeamRegisteredAgent) audience() string {
	switch {
	case a.InTeam:
		return crewTeamAudienceWholeTeam
	case len(a.People) > 0:
		return crewTeamAudienceChosen
	}
	return crewTeamAudienceOnlyMe
}

// sharedWith: the agent is shared with viewer (Whole Team, or viewer is one of its chosen people). Its own person is
// not "shared with"; callers check ownership and Team membership (crewPairViewerInScope) themselves.
func (a crewTeamRegisteredAgent) sharedWith(viewer string) bool {
	viewer = strings.TrimSpace(viewer)
	if viewer == "" || viewer == a.OwnerID {
		return false
	}
	return a.InTeam || slices.Contains(a.People, viewer)
}

// setAudience saves one choice; Whole Team and Chosen people never both hold.
func (a *crewTeamRegisteredAgent) setAudience(audience string, people []string) {
	a.InTeam, a.People = audience == crewTeamAudienceWholeTeam, nil
	if audience == crewTeamAudienceChosen && len(people) > 0 {
		a.People = append([]string(nil), people...)
	}
}

// withSharingModel is the one-off move to the one audience (#8197, owner 15 Dec; delete once every server has moved):
// an agent that was Shared becomes Whole Team, and every other agent (Team, Private, invited or paired) becomes Only
// me. An online project's own agents (Always on) stay Whole Team. Applied on every read of an unmoved record; the
// next save persists it with SharingModel set. Only with company_teams on: elsewhere Team stays Whole Team.
func (t crewTeam) withSharingModel(raw map[string]bool) crewTeam {
	if t.SharingModel >= crewTeamSharingModel || !agentSharingOn() {
		return t
	}
	agents := make(map[string]crewTeamRegisteredAgent, len(t.Agents))
	moved := 0
	for id, a := range t.Agents {
		_, onlineRow := crewTeamMemberProjectID(a.OwnerID)
		keep := raw[id] || onlineRow || crewLivesOnServer(t.ProjectID) && a.Place != "mac"
		if a.InTeam && !keep {
			a.InTeam, moved = false, moved+1
		}
		a.People = nil
		agents[id] = a
	}
	t.Agents, t.SharingModel = agents, crewTeamSharingModel
	logOnChangeEvery("sharing_model:"+t.ProjectID, logOnChangeSteady, "[CREW_TEAM] event=sharing_model_moved project=%s agents=%d to_only_me=%d", t.ProjectID, len(agents), moved)
	return t
}

// empty: no choice was made on this agent (every part at its default).
func (r crewTeamAgentRule) empty() bool {
	return r.Features == "" && r.Responsibilities == "" && r.WhenOthersAsk == ""
}

// withoutChosenAudience is the one-off migration (owner, 12 Dec; delete with the Audience/People fields once every
// server has moved): an agent once limited to picked people becomes Private, never whole-Team, so nobody gets more
// access than its person chose. Applied to every read of the Team record; the next save persists it.
//
// The same pass collapses the old chat levels (owner, 12 Dec, #7509): an agent saved as Summaries only or Agent only
// was already shared, so it maps to Team (listed and readable); In team itself is never rewritten.
func (t crewTeam) withoutChosenAudience() crewTeam {
	changed := false
	for id, a := range t.Agents {
		if a.Rule.Audience == "" && len(a.Rule.People) == 0 && a.Rule.ChatShare == "" {
			continue
		}
		if !changed {
			agents := make(map[string]crewTeamRegisteredAgent, len(t.Agents))
			for k, v := range t.Agents {
				agents[k] = v
			}
			t.Agents, changed = agents, true
		}
		wasChosen := a.Rule.Audience == crewTeamAudienceChosen
		if wasChosen {
			a.InTeam = false
		}
		if from := a.Rule.ChatShare; from != "" {
			logOnChangeEvery("chat_share_collapsed:"+t.ProjectID+":"+id, logOnChangeSteady, "[CREW_TEAM] event=chat_share_collapsed project=%s user=%s agent=%s in_team=%t from=%s to=team", t.ProjectID, logUsernameForUserID(a.OwnerID), id, a.InTeam, from)
		}
		a.Rule.Audience, a.Rule.People, a.Rule.ChatShare = "", nil, ""
		t.Agents[id] = a
		if wasChosen {
			logOnChangeEvery("audience_chosen_to_private:"+t.ProjectID+":"+id, logOnChangeSteady, "[CREW_TEAM] event=audience_chosen_to_private project=%s user=%s agent=%s", t.ProjectID, logUsernameForUserID(a.OwnerID), id)
		}
	}
	return t
}
