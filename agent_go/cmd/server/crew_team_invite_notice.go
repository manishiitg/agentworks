package server

import "fmt"

// Presentation only. Invitation admission and creation still use the ordinary join handlers.
type crewTeamInviteNotice struct {
	Line               string `json:"line"`
	Multiple           string `json:"multiple"`
	Joined             string `json:"joined"`
	Join               string `json:"join"`
	NotNow             string `json:"not_now"`
	Decline            string `json:"decline"`
	JoinAll            string `json:"join_all"`
	Review             string `json:"review"`
	Open               string `json:"open"`
	ConnectionRequired string `json:"connection_required"`
	UseProject         string `json:"use_project"`
	UseProjectTitle    string `json:"use_project_title"`
	NoProjects         string `json:"no_projects"`
	Cancel             string `json:"cancel"`
}

func crewTeamInvitePresentation(t crewTeam) crewTeamInviteNotice {
	people, agents := 1, 0
	for _, p := range t.People {
		if !p.Invited && crewTeamAccountActive(p.UserID) {
			people++
		}
	}
	for _, a := range t.Agents {
		if a.InTeam && t.member(a.OwnerID) && crewTeamAccountActive(a.OwnerID) {
			agents++
		}
	}
	return crewTeamInviteNotice{
		Line:     fmt.Sprintf("%s invited you to %s · %d people · %d agents", shareOwnerLabel(t.OwnerID), t.Name, people, agents),
		Multiple: "{count} Team invites · {names}", Joined: crewTeamJoinedNotice(t.Name, ""),
		Join: "Join", NotNow: "Not now", Decline: "Decline", JoinAll: "Join all", Review: "Review", Open: "Open",
		ConnectionRequired: "Connect this Team's server in AgentWorks, then try Join again.",
		UseProject:         "Use my project", UseProjectTitle: fmt.Sprintf("Link %s to a project on this Mac", t.Name),
		NoProjects: "No projects of yours on this Mac yet. Use Join instead.", Cancel: "Cancel",
	}
}
func crewTeamJoinedNotice(name, folder string) string {
	if folder == "" {
		return fmt.Sprintf("Joined %s · its own project · available online", name)
	}
	return fmt.Sprintf("Joined %s · its own project · files syncing to %s", name, folder)
}
