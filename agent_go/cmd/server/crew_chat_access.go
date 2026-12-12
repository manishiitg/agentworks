package server

import (
	"log"
	"slices"
	"time"
)

// A conversation invite never grants an Ask address, fork, or permission to
// send. Only the existing Pair admission path allows sending and approvals.
func (t crewTeam) chatInvite(id, viewer string, now time.Time) bool {
	if t.pairAllows(id, viewer, now) {
		return true
	}
	a, ok := t.Agents[id]
	if !ok || a.Kind == "terminal" || viewer == "" || viewer == a.OwnerID {
		return false
	}
	return (a.ChatTeam || slices.Contains(a.ChatPeople, viewer)) && crewPairViewerInScope(t, viewer)
}

// Preserve individual grants beneath a Team grant. Only the owner sees this list.
func (t crewTeam) ownerChatAccess(id string, now time.Time) map[string]string {
	a, ok := t.Agents[id]
	if !ok || a.Kind == "terminal" {
		return nil
	}
	out := map[string]string{}
	if a.ChatTeam || (a.InTeam && crewChatShareReadable(a.Rule.ChatShare)) {
		out["*"] = "view"
	}
	for _, user := range a.ChatPeople {
		out[user] = "view"
	}
	if p, ok := t.activePairForAgent(id, now); ok {
		if p.Scope == crewTeamAudienceWholeTeam {
			out["*"] = "participate"
		}
		for _, user := range p.People {
			out[user] = "participate"
		}
	}
	return out
}

// Apply a single grant under the Team record lock. Don't replace unrelated
// grants with a stale copy from the browser.
func (t *crewTeam) editChatAccess(id, owner, action, scope string, people []string, now time.Time) error {
	a, ok := t.Agents[id]
	if !ok || a.ID != id || (a.OwnerID != owner && crewTeamProjectMaker(a.OwnerID) != owner) {
		return errCrewPairForbidden
	}
	if a.Kind == "terminal" {
		return errCrewPairTerminal
	}
	whole := scope == crewTeamAudienceWholeTeam
	user := ""
	if action != "stop_chat" {
		if whole {
			if len(people) != 0 {
				return errCrewPairInvalidScope
			}
		} else {
			if scope != crewTeamAudienceChosen || len(people) != 1 {
				return errCrewPairEmptyPeople
			}
			user = people[0]
			if user == "" || user == "*" || user == owner || user == a.OwnerID || (action != "revoke" && !crewPairViewerInScope(*t, user)) {
				return errCrewTeamAudiencePerson
			}
		}
	}
	// A personal invite must leave an existing Whole chat rule unchanged.
	// Only replacing or removing the Team grant supersedes that rule.
	if (whole || action == "stop_chat") && crewChatShareReadable(a.Rule.ChatShare) {
		a.Rule.ChatShare = crewChatShareSummaries
	}
	p, active := t.activePairForAgent(id, now)
	if !active {
		p = crewTeamPairSession{OwnerID: owner, AgentID: id, Scope: crewTeamAudienceChosen, StartedAt: now}
	}
	remove := func(list []string) []string { return slices.DeleteFunc(list, func(v string) bool { return v == user }) }
	switch {
	case action == "stop_chat":
		a.ChatTeam = false
		a.ChatPeople = nil
		p.People = nil
		p.Scope = crewTeamAudienceChosen
	case whole:
		a.ChatTeam = action == "view"
		p.Scope = crewTeamAudienceChosen
		if action == "participate" {
			p.Scope = crewTeamAudienceWholeTeam
		}
	default:
		a.ChatPeople = remove(a.ChatPeople)
		p.People = remove(p.People)
		if action == "view" {
			a.ChatPeople = append(a.ChatPeople, user)
		}
		if action == "participate" {
			p.People = append(p.People, user)
		}
	}
	if action == "participate" {
		p.KeepOpen = true
		p.LastActivityAt = now
	}
	if p.Scope == crewTeamAudienceWholeTeam || len(p.People) > 0 {
		if t.Pairs == nil {
			t.Pairs = map[string]crewTeamPairSession{}
		}
		p.JoinedBy = filterJoinedBy(p.JoinedBy, p.Scope, p.People)
		t.Pairs[id] = p
	} else {
		delete(t.Pairs, id)
	}
	t.Agents[id] = a
	t.PairRequests = slices.DeleteFunc(t.PairRequests, func(r crewTeamPairRequest) bool {
		return r.AgentID == id && (action == "stop_chat" || r.RequesterID == user || (whole && action == "participate"))
	})
	log.Printf("[CREW_TEAM] event=chat_access project=%s agent=%s owner=%s action=%s scope=%s person=%s views=%d participants=%d", t.ProjectID, id, owner, action, scope, user, len(a.ChatPeople), len(p.People))
	return nil
}
