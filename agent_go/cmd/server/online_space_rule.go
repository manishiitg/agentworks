package server

import (
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// The project is the privacy line, not the agent (owner, 14 Dec, #7878). An online project with more than one person
// in it (co-owners, Users, an active linked Team or a company Team with people) is a Team project: every agent, app and workflow in it is Team,
// with no Private switch. An online project with only its owner is that person's own space: only they see it.

const (
	onlineSpaceTeam = "team"
	onlineSpaceMine = "mine"
)

// onlineProjectSpace is onlineSpaceTeam or onlineSpaceMine for an online project, "" for anything else (a Mac
// project, or the website running locally). It is read on every agent row, so the answer is kept for two seconds:
// a new co-owner or User counts within that, a Team link or any Team record change at once.
func onlineProjectSpace(project string) string {
	if IsLocalMode() || project == "" || !crewLivesOnServer(project) {
		return ""
	}
	state, _ := crewroot.StateRoot()
	key, gen := state+"\x00"+project, crewTeamWriteGen.Load()
	if v, ok := onlineProjectSpaces.Load(key); ok {
		if seen := v.(onlineProjectSpaceSeen); seen.gen == gen && time.Since(seen.at) < 2*time.Second {
			return seen.space
		}
	}
	space := onlineSpaceMine
	if rec, ok := crewOwnerRecord(project); ok && (len(rec.CoOwners)+len(rec.Users) > 0 || len(crewCompanyTeamUserIDs(rec)) > 0) {
		space = onlineSpaceTeam
	} else if len(crewTeamsJoinedByRecord(project)) > 0 {
		space = onlineSpaceTeam
	}
	onlineProjectSpaces.Store(key, onlineProjectSpaceSeen{space: space, gen: gen, at: time.Now()})
	return space
}

type onlineProjectSpaceSeen struct {
	space string
	gen   uint64
	at    time.Time
}

var onlineProjectSpaces sync.Map

// onlineSpaceOf is the space of an online project t links: a Team that is on makes it a Team project, with no need to
// read the other Teams.
func (t crewTeam) onlineSpaceOf(project string) string {
	if !IsLocalMode() && t.On && project != "" && project != t.ProjectID && t.hasProject(project) {
		return onlineSpaceTeam
	}
	return onlineProjectSpace(project)
}

// onlineAgentInTeam is an online agent's one Team value from its project's own record: Team in a Team project when
// its record says Team. A Team project's agent saved Private, or never saved (the 13 Dec start rule made it Private),
// keeps its maker's only until it is moved to its maker's own space (#7878 step 5); it is logged as waiting for that
// move. In an own space no agent is Team.
func onlineAgentInTeam(project, maker, chatKey string, saved, registered bool) bool {
	return onlineAgentInTeamIn(onlineProjectSpace(project), project, maker, chatKey, saved, registered)
}

func onlineAgentInTeamIn(space, project, maker, chatKey string, saved, registered bool) bool {
	if space != onlineSpaceTeam {
		return false
	}
	if registered && saved {
		return true
	}
	// reason=unregistered: a chat with no saved Team / Private value (never shared by its maker); saved_private: one its
	// maker or the 13 Dec migration saved Private.
	reason := "saved_private"
	if !registered {
		reason = "unregistered"
	}
	logOnChange("online_space_pending|"+project+"|"+maker+"|"+chatKey, "[ONLINE_SPACE] event=pending_move project=%q chat=%q maker=%s reason=%s",
		project, chatKey, logUsernameForUserID(maker), reason)
	return false
}

// errOnlineSpaceRule refuses a Team / Private change for an online agent: its project decides (#7878).
type errOnlineSpaceRule struct{ space string }

func (e errOnlineSpaceRule) Error() string {
	if e.space == onlineSpaceTeam && companyTeamsOn() {
		// With company Teams a chat's audience reads Shared / Private (#8127); the value stays team.
		return "Every agent in an online project with more than one person is Shared, so there is no Private switch here. For a chat only you see, bring it online as Just me instead."
	}
	if e.space == onlineSpaceTeam {
		return "Every agent in a Team online project is Team, so there is no Private switch here. For a chat only you see, bring it online as Just me instead."
	}
	return "This online project is your own space: only you see its agents. To share one with your Team, move it to the Team project."
}

// onlineSpaceFixedLine is what an online agent's own Share shows in place of the switch.
func onlineSpaceFixedLine(space string, inTeam bool) string {
	switch {
	case space == onlineSpaceTeam && inTeam && companyTeamsOn():
		return "Shared: every agent in this online project is shared with everyone in it."
	case space == onlineSpaceTeam && inTeam:
		return "Team: every agent in this online project is shared with everyone in it."
	case space == onlineSpaceTeam:
		return "Only you for now: this chat moves to your own online space."
	case space == onlineSpaceMine:
		return "Only you: this is your own online space."
	}
	return ""
}
