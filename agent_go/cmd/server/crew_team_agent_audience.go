package server

import (
	"errors"
	"slices"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// Every agent has two separate choices (#8197, owner 15 Dec 10:03, "Pair vs Share"):
//   - Pair, "Work together in this chat": only its person (default), chosen people or the Whole Team. They read the
//     whole chat and type in it. Works on any chat, private ones too.
//   - Share, "Let the Team ask it": off for new chats. On, the whole Team and their agents may message it and get
//     answers; they don't see the chat.
const (
	crewTeamAudienceOnlyMe    = "only_me"
	crewTeamAudienceWholeTeam = "whole_team"
	crewTeamAudienceChosen    = "chosen"
	crewTeamAudienceMaxPeople = 200
	// crewTeamSharingModel marks a Team record already moved to Pair and Share (#8197).
	crewTeamSharingModel = 1
)

var errCrewTeamAudiencePerson = errors.New("choose people who are in this Team")

// crewTeamAudiencePerson is one chosen person the agent is paired with.
type crewTeamAudiencePerson = apicontract.TeamAudiencePerson

// audience is the agent's Pair choice: only_me, chosen or whole_team.
func (a crewTeamRegisteredAgent) audience() string {
	switch {
	case a.pairedWithWholeTeam():
		return crewTeamAudienceWholeTeam
	case len(a.People) > 0:
		return crewTeamAudienceChosen
	}
	return crewTeamAudienceOnlyMe
}

// private: only its person works in it or asks it (Pair only_me and Share off), the #8197 meaning of "Private".
func (a crewTeamRegisteredAgent) private() bool {
	return a.audience() == crewTeamAudienceOnlyMe && !a.Shared
}

// pairedWithWholeTeam: Pair is the Whole Team, so every Team member reads and types in its chat.
func (a crewTeamRegisteredAgent) pairedWithWholeTeam() bool {
	return a.InTeam
}

// pairedWithAnyone: someone besides its person reads its chat (Pair is chosen people or the Whole Team). For chat
// content with no single viewer at hand, such as keeping the server copy teammates' agents read.
func (a crewTeamRegisteredAgent) pairedWithAnyone() bool {
	return a.audience() != crewTeamAudienceOnlyMe
}

// canRead: viewer reads and types in this chat (Pair: the Whole Team, or viewer is one of its chosen people). Its own
// person is not "shared with"; callers check ownership and Team membership (crewPairViewerInScope) themselves.
func (a crewTeamRegisteredAgent) canRead(viewer string) bool {
	viewer = strings.TrimSpace(viewer)
	if viewer == "" || viewer == a.OwnerID {
		return false
	}
	return a.pairedWithWholeTeam() || slices.Contains(a.People, viewer)
}

// canBeAsked: viewer (or their agent) may message this agent: it is Shared with the Team, or viewer is paired with it.
// Team membership is checked by the callers (crewTeamReachRow, crewTeamMessageAdmits).
func (a crewTeamRegisteredAgent) canBeAsked(viewer string) bool {
	viewer = strings.TrimSpace(viewer)
	if viewer == "" || viewer == a.OwnerID {
		return false
	}
	return a.Shared || a.canRead(viewer)
}

// setAudience saves the Pair choice; Whole Team and Chosen people never both hold.
func (a *crewTeamRegisteredAgent) setAudience(audience string, people []string) {
	a.InTeam, a.People = audience == crewTeamAudienceWholeTeam, nil
	if audience == crewTeamAudienceChosen && len(people) > 0 {
		a.People = append([]string(nil), people...)
	}
}

// withSharingModel is the one-off move to Pair and Share (#8197, owner 15 Dec 10:03; delete once every server has
// moved): an agent Shared today stays Share on; an existing Pair session becomes its Pair (chosen people or Whole
// Team); an online project's own agent (Always on) turns Share on; everything else is private (Pair only its person,
// Share off). Applied on every read of an unmoved record; the next save persists it with SharingModel set. Only with
// company_teams on.
func (t crewTeam) withSharingModel(pairs map[string]crewTeamOldPair) crewTeam {
	if t.SharingModel >= crewTeamSharingModel || !agentSharingOn() {
		return t
	}
	agents := make(map[string]crewTeamRegisteredAgent, len(t.Agents))
	paired, shared := 0, 0
	for id, a := range t.Agents {
		_, onlineRow := crewTeamMemberProjectID(a.OwnerID)
		alwaysOn := onlineRow || crewLivesOnServer(t.ProjectID) && a.Place != "mac"
		a.Shared = a.Shared || alwaysOn
		a.InTeam, a.People = false, nil
		if p, ok := pairs[id]; ok {
			if p.Scope == crewTeamAudienceWholeTeam {
				a.InTeam = true
			} else if len(p.People) > 0 {
				a.People = slices.Clone(p.People)
			}
		}
		if a.audience() != crewTeamAudienceOnlyMe {
			paired++
		}
		if a.Shared {
			shared++
		}
		agents[id] = a
	}
	t.Agents, t.SharingModel = agents, crewTeamSharingModel
	logOnChangeEvery("sharing_model:"+t.ProjectID, logOnChangeSteady, "[CREW_TEAM] event=sharing_model_moved project=%s agents=%d paired=%d shared=%d", t.ProjectID, len(agents), paired, shared)
	return t
}

// empty: no choice was made on this agent (every part at its default).
func (r crewTeamAgentRule) empty() bool {
	return r.Features == "" && r.Responsibilities == "" && r.WhenOthersAsk == "" && len(r.WhenAsks) == 0 && !r.QuestionsOnly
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

// The same four answers on a Team list row (crewTeamAgent), which carries its saved Pair and Share
// (crewTeamAgent.withSharing). owner is the person whose agent it is.
func (a crewTeamAgent) asRegistered(owner string) crewTeamRegisteredAgent {
	return crewTeamRegisteredAgent{OwnerID: owner, InTeam: a.InTeam, People: a.people, Shared: a.shared}
}

func (a crewTeamAgent) private() bool             { return a.asRegistered("").private() }
func (a crewTeamAgent) pairedWithWholeTeam() bool { return a.InTeam }
func (a crewTeamAgent) canRead(owner, viewer string) bool {
	return a.asRegistered(owner).canRead(viewer)
}
func (a crewTeamAgent) canBeAsked(owner, viewer string) bool {
	return a.asRegistered(owner).canBeAsked(viewer)
}

// withSharing copies a saved agent's Pair and Share onto its list row.
func (a *crewTeamAgent) withSharing(saved crewTeamRegisteredAgent) {
	a.InTeam, a.people, a.shared = saved.InTeam, slices.Clone(saved.People), saved.Shared
}
