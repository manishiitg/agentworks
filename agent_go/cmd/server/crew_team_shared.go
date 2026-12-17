package server

import "log"

// Agent sharing (#8197, owner 15 Dec 10:03): two choices per agent. Pair (Only me / Chosen people / Whole Team) is
// who reads its chat and types in it; Share ("Let the Team ask it") lets the whole Team and their agents ask it.

// crewTeamMessageAdmits is the one message rule for people and agents alike: a new message or ask to someone else's
// agent needs "Let the Team ask it" on, or the caller paired with it (#8197). The agent's own person (or, for an online project's agent, its maker) always
// reaches it. via names the path for the log.
func crewTeamMessageAdmits(t crewTeam, a crewTeamRegisteredAgent, viewer, via string) error {
	if viewer == "" || viewer == a.OwnerID || viewer == crewTeamProjectMaker(a.OwnerID) {
		return nil
	}
	a = t.withProjectRecord(a)
	if a.canBeAsked(viewer) {
		logOnChange("team_message|"+t.ProjectID+"|"+a.ID+"|"+viewer, "[CREW_TEAM] event=team_message project=%s agent=%s caller=%s via=%s pair=%s shared=%t ask_people=%d outcome=allowed", t.ProjectID, a.ID, logUsernameForUserID(viewer), via, a.audience(), a.Shared, len(a.AskPeople))
		return nil
	}
	log.Printf("[CREW_TEAM] event=team_message project=%s agent=%s caller=%s via=%s pair=%s shared=%t ask_people=%d outcome=refused reason=not_shared", t.ProjectID, a.ID, logUsernameForUserID(viewer), via, a.audience(), a.Shared, len(a.AskPeople))
	return admissionRefused(crewAgentPersonName(a.OwnerID) + " hasn't let the Team ask " + a.Name + ". Ask them to turn on \"Let the Team ask it\".")
}
