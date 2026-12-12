package server

import "fmt"

// Presentation only. Invitation admission and creation still use the ordinary join handlers.
// One-tap Join (owner, 12 Dec, #7510): the invite is a bar across the top with Join and Not now; on a Mac, Join makes
// ~/AgentWorks/<Team>, pins it and opens it, and "join into a project you already have" lists the person's projects.
type crewTeamInviteNotice struct {
	Line               string `json:"line"`
	Detail             string `json:"detail"`
	Multiple           string `json:"multiple"`
	Joined             string `json:"joined"`
	Join               string `json:"join"`
	NotNow             string `json:"not_now"`
	Decline            string `json:"decline"`
	JoinAll            string `json:"join_all"`
	Review             string `json:"review"`
	Open               string `json:"open"`
	ConnectionRequired string `json:"connection_required"`
	// Join into a project you already have (Mac only).
	Existing     string `json:"existing"`
	PickTitle    string `json:"pick_title"`
	PickHint     string `json:"pick_hint"`
	Search       string `json:"search"`
	SameCode     string `json:"same_code"`
	NewInstead   string `json:"new_instead"`
	Back         string `json:"back"`
	NoProjects   string `json:"no_projects"`
	PickFailed   string `json:"pick_failed"`
	JoinFailed   string `json:"join_failed"`
	ProjectsLoad string `json:"projects_loading"`
}

func crewTeamInvitePresentation(t crewTeam) crewTeamInviteNotice {
	people := 1
	for _, p := range t.People {
		if !p.Invited && crewTeamAccountActive(p.UserID) {
			people++
		}
	}
	owner := shareOwnerLabel(t.OwnerID)
	kind := "Online project"
	if crewRelayTwin(t.ProjectID) {
		kind = fmt.Sprintf("%s's Mac project", owner)
	}
	count := fmt.Sprintf("%d people", people)
	if people == 1 {
		count = "1 person"
	}
	return crewTeamInviteNotice{
		Line: fmt.Sprintf("%s invited you to %s", owner, t.Name), Detail: kind + " · " + count,
		Multiple: "{count} Team invites · {names}", Joined: crewTeamJoinedNotice(t.Name, ""),
		Join: "Join", NotNow: "Not now", Decline: "Decline", JoinAll: "Join all", Review: "Review", Open: "Open",
		ConnectionRequired: "Connect this Team's server in AgentWorks, then try Join again.",
		Existing:           "or join into a project you already have ›",
		PickTitle:          fmt.Sprintf("Join %s into…", t.Name), PickHint: "Pick one of your projects. Nothing in it moves.",
		Search: "Search your projects", SameCode: "Same code", NewInstead: "New project instead", Back: "Back",
		NoProjects: "No projects of yours on this Mac yet. Use New project instead.",
		PickFailed: "Your projects could not be listed. Try again, or use Join.",
		JoinFailed: "Could not join. Try again.", ProjectsLoad: "Loading your projects…",
	}
}
func crewTeamJoinedNotice(name, folder string) string {
	if folder == "" {
		return fmt.Sprintf("Joined %s · its own project · available online", name)
	}
	return fmt.Sprintf("Joined %s · its own project · files syncing to %s", name, folder)
}
