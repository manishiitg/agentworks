package server

import "fmt"

// Presentation only. Invitation admission and creation still use the ordinary join handlers.
type crewTeamInviteNotice struct {
	Line               string `json:"line"`
	Multiple           string `json:"multiple"`
	Joined             string `json:"joined"`
	Join               string `json:"join"`
	Decline            string `json:"decline"`
	JoinAll            string `json:"join_all"`
	Review             string `json:"review"`
	Open               string `json:"open"`
	ConnectionRequired string `json:"connection_required"`
	// Where the Team lives on this Mac is required (owner, 7 Dec): New folder or Choose a folder…, the same two
	// choices and words as New project.
	Where         string `json:"where"`
	NewFolder     string `json:"new_folder"`
	ChooseFolder  string `json:"choose_folder"`
	ChooseHint    string `json:"choose_hint"`
	ChooseAnother string `json:"choose_another"`
	// After joining, the Joined line asks where the project goes in the menu, only for people who use pins or
	// sections (owner, 7 Dec).
	PlaceQuestion string `json:"place_question"`
	PinQuestion   string `json:"pin_question"`
	Pin           string `json:"pin"`
	AddToSection  string `json:"add_to_section"`
	NewSection    string `json:"new_section"`
	Leave         string `json:"leave"`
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
		Join: "Join", Decline: "Decline", JoinAll: "Join all", Review: "Review", Open: "Open",
		ConnectionRequired: "Connect this Team's server in AgentWorks, then try Join again.",
		Where:              fmt.Sprintf("Where should %s live on this Mac?", t.Name),
		NewFolder:          "New folder", ChooseFolder: "Choose a folder…", ChooseHint: "a project you already have, or any folder",
		ChooseAnother: "Choose another folder",
		PlaceQuestion: "Where should it go in your menu?", PinQuestion: "Pin it with your other projects?",
		Pin: "Pin", AddToSection: "Add to section", NewSection: "New section…", Leave: "Leave",
	}
}
func crewTeamJoinedNotice(name, folder string) string {
	if folder == "" {
		return fmt.Sprintf("Joined %s · its own project · available online", name)
	}
	return fmt.Sprintf("Joined %s · its own project · files syncing to %s", name, folder)
}
