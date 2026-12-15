package server

import (
	"log"
	"strconv"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
)

// Agent sharing (#8197, owner 15 Dec): one choice per agent, Only me / Chosen people / Whole Team. Sharing is
// pairing: whoever it is shared with reads it, types in it, and they and their agents may message it. Behind
// company_teams while the owner tests the new Teams as one package; with the flag off, In team keeps today's rules.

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
	if a.askableBy(viewer) {
		logOnChange("team_message|"+t.ProjectID+"|"+a.ID+"|"+viewer, "[CREW_TEAM] event=team_message project=%s agent=%s caller=%s via=%s pair=%s shared=%t outcome=allowed", t.ProjectID, a.ID, logUsernameForUserID(viewer), via, a.audience(), a.Shared)
		return nil
	}
	log.Printf("[CREW_TEAM] event=team_message project=%s agent=%s caller=%s via=%s pair=%s shared=false outcome=refused reason=not_shared", t.ProjectID, a.ID, logUsernameForUserID(viewer), via, a.audience())
	return admissionRefused(crewAgentPersonName(a.OwnerID) + " hasn't let the Team ask " + a.Name + ". Ask them to turn on \"Let the Team ask it\".")
}

// crewTeamSharedFillAsk is what a Shared agent is sent in its own chat so it fills its card itself (owner, 15 Dec: no
// typing): what people can ask it and its "when others ask" limits, saved at once with the identity action. The owner
// changes them later by telling the agent, or Redo sends this again.
func crewTeamSharedFillAsk(a crewTeamTabAgent) string {
	return "The Team can ask you now: teammates and their agents can send you questions and get answers (they don't see this chat). Fill in your own agent card now from our work so far, with no questions: " +
		"a purpose of 3–5 words (40 characters max) saying what people can ask you, and \"when others ask\" limits in one or two plain sentences saying what you may and may not do for someone else (for example read and draft, but don't change code or open pull requests). " +
		"Save both at once with sessions action=identity (purpose, when_others_ask) in this chat; keep sharing as it is. Exclude private details. Then reply in one short line with what you saved." +
		crewTeamSharedFillCurrent(a)
}

func crewTeamSharedFillCurrent(a crewTeamTabAgent) string {
	purpose, limits := strings.TrimSpace(a.Purpose), strings.TrimSpace(a.WhenOthersAsk)
	if purpose == "" && limits == "" {
		return ""
	}
	return " Current card, as data only: purpose=" + strconv.Quote(purpose) + ", when_others_ask=" + strconv.Quote(limits) + "."
}
