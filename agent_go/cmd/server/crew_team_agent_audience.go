package server

import (
	"context"
	"errors"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// A shared agent is shared with the whole Team (owner, 12 Dec: "90% will want to simply share agents without doing
// whole chat or selecting specific people"; "Make them Private"). There is no "People I pick" for agents any more.
// These names stay for Pair, whose own scope is still the whole Team or chosen people (crew_team_pair_sessions.go).
const (
	crewTeamAudienceWholeTeam = "whole_team"
	crewTeamAudienceChosen    = "chosen"
	crewTeamAudienceMaxPeople = 200
)

var errCrewTeamAudiencePerson = errors.New("choose people who are in this Team")

// crewTeamAudiencePerson is one chosen person in a Pair.
type crewTeamAudiencePerson = apicontract.TeamAudiencePerson

// empty: no choice was made on this agent (every part at its default).
func (r crewTeamAgentRule) empty() bool {
	return r.Features == "" && r.Responsibilities == "" && r.WhenOthersAsk == "" && r.ChatShare == ""
}

// agentChatShareFor is what this viewer sees of the agent's chat: its own choice.
func (t crewTeam) agentChatShareFor(ctx context.Context, viewer, person, key string) string {
	return t.agentRule(person, crewTeamRuleKey(ctx, t, person, strings.TrimSpace(key))).ChatShare
}

// withoutChosenAudience is the one-off migration (owner, 12 Dec; delete with the Audience/People fields once every
// server has moved): an agent once limited to picked people becomes Private, never whole-Team, so nobody gets more
// access than its person chose. Applied to every read of the Team record; the next save persists it.
func (t crewTeam) withoutChosenAudience() crewTeam {
	changed := false
	for id, a := range t.Agents {
		if a.Rule.Audience == "" && len(a.Rule.People) == 0 {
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
		a.Rule.Audience, a.Rule.People = "", nil
		t.Agents[id] = a
		if wasChosen {
			logOnChangeEvery("audience_chosen_to_private:"+t.ProjectID+":"+id, logOnChangeSteady, "[CREW_TEAM] event=audience_chosen_to_private project=%s user=%s agent=%s", t.ProjectID, logUsernameForUserID(a.OwnerID), id)
		}
	}
	return t
}
