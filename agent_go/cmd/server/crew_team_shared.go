package server

import (
	"log"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
)

// Agent sharing (#8197, owner 15 Dec 10:03): two choices per agent. Pair (Only me / Chosen people / Whole Team) is
// who reads its chat and types in it; Share ("Let the Team ask it") lets the whole Team and their agents ask it.
// Behind company_teams while the owner tests the new Teams as one package; with the flag off, In team keeps today's
// rules.

// agentSharingOn is the flag for Pair and Share (#8197). Unlike companyTeamsOn it holds on a Mac too, so a Mac run from
// source and its test server decide the same way.
func agentSharingOn() bool { return featureflags.On(companyTeamsFlag) }

// crewTeamMessageAdmits is the one message rule for people and agents alike: a new message or ask to someone else's
// agent needs "Let the Team ask it" on, or the caller paired with it (#8197). The agent's own person (or, for an online project's agent, its maker) always
// reaches it. via names the path for the log.
func crewTeamMessageAdmits(t crewTeam, a crewTeamRegisteredAgent, viewer, via string) error {
	if !agentSharingOn() || viewer == "" || viewer == a.OwnerID || viewer == crewTeamProjectMaker(a.OwnerID) {
		return nil
	}
	a = t.withProjectRecord(a)
	if a.canBeAsked(viewer) {
		logOnChange("team_message|"+t.ProjectID+"|"+a.ID+"|"+viewer, "[CREW_TEAM] event=team_message project=%s agent=%s caller=%s via=%s pair=%s shared=%t outcome=allowed", t.ProjectID, a.ID, logUsernameForUserID(viewer), via, a.audience(), a.Shared)
		return nil
	}
	log.Printf("[CREW_TEAM] event=team_message project=%s agent=%s caller=%s via=%s pair=%s shared=false outcome=refused reason=not_shared", t.ProjectID, a.ID, logUsernameForUserID(viewer), via, a.audience())
	return admissionRefused(crewAgentPersonName(a.OwnerID) + " hasn't let the Team ask " + a.Name + ". Ask them to turn on \"Let the Team ask it\".")
}
