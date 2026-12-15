package server

import (
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// An online project with more than one person in it (co-owners, Users, an active linked Team or a company Team with
// people) is a Team project: each agent in it has its own sharing choice like any agent (#8197, owner 15 Dec, replacing
// #7878's "every agent is Team"). An online project with only its owner is that person's own space: only they see it.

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

// onlineAgentInTeam is an online agent's Whole Team value from its project's own record: as saved in a Team project,
// never in an own space.
func onlineAgentInTeam(project, maker, chatKey string, saved, registered bool) bool {
	return onlineAgentInTeamIn(onlineProjectSpace(project), project, maker, chatKey, saved, registered)
}

func onlineAgentInTeamIn(space, project, maker, chatKey string, saved, registered bool) bool {
	return space == onlineSpaceTeam && registered && saved
}

// errOnlineSpaceRule refuses sharing an agent in an online project that has only its owner in it.
type errOnlineSpaceRule struct{ space string }

func (e errOnlineSpaceRule) Error() string {
	return "Only you are in this online project, so there is nobody to share this agent with. Add people to the project first."
}

// onlineSpaceFixedLine is what an online agent's own box shows in place of the choice: only in an own space.
func onlineSpaceFixedLine(space string) string {
	if space == onlineSpaceMine {
		return "Only you: this is your own online space."
	}
	return ""
}
