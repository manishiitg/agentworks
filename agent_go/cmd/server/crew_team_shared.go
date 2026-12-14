package server

import (
	"context"
	"log"
	"strconv"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentworksclient"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
)

// Agent sharing (#8179; owner 14–15 Dec, decisions "Agent sharing: Team (read) / Private / Shared (message) / Paired
// (type)" and "Agent sharing mockup approved"): Team lets the Team read an agent, Shared also lets people and their
// agents message it, Private hides it, and typing in its chat needs an approved Pair. Behind company_teams while the
// owner tests the new Teams as one package; with the flag off, Team keeps today's read + ask + type.
const crewShareShared = "shared"

// agentSharingOn is the flag for Team (read) / Shared (message) / Pair (type). Unlike companyTeamsOn it holds on a Mac
// too, so a Mac run from source and its test server decide the same way.
func agentSharingOn() bool { return featureflags.On(companyTeamsFlag) }

// crewTeamRowShared: people and their agents may message the row. An online project's agent (Always on) counts as
// Shared (owner, 14 Dec Q2); every other agent only when its person chose Shared. A Private row is never Shared.
func crewTeamRowShared(a crewTeamRegisteredAgent) bool {
	if !a.InTeam {
		return false
	}
	if a.Shared {
		return true
	}
	_, online := crewTeamMemberProjectID(a.OwnerID)
	return online
}

// crewTeamMessageAdmits is the one message rule for people and agents alike (owner, 14 Dec Q7): a new message or ask
// to someone else's Team agent needs it Shared. Reading (Summarize, history, Catch up) keeps the Team rule. The agent's
// own person (or, for an online project's agent, its maker) always reaches it. via names the path for the log.
func crewTeamMessageAdmits(t crewTeam, a crewTeamRegisteredAgent, viewer, via string) error {
	if !agentSharingOn() || viewer == "" || viewer == a.OwnerID || viewer == crewTeamProjectMaker(a.OwnerID) {
		return nil
	}
	a = t.withProjectRecord(a)
	if crewTeamRowShared(a) {
		logOnChange("team_message|"+t.ProjectID+"|"+a.ID+"|"+viewer, "[CREW_TEAM] event=team_message project=%s agent=%s caller=%s via=%s in_team=%t shared=%t outcome=allowed", t.ProjectID, a.ID, logUsernameForUserID(viewer), via, a.InTeam, a.Shared)
		return nil
	}
	reason := "team_read_only"
	if !a.InTeam {
		reason = "private"
	}
	log.Printf("[CREW_TEAM] event=team_message project=%s agent=%s caller=%s via=%s in_team=%t shared=false outcome=refused reason=%s", t.ProjectID, a.ID, logUsernameForUserID(viewer), via, a.InTeam, reason)
	person := crewAgentPersonName(a.OwnerID)
	return admissionRefused(a.Name + " is a Team agent: you can read it but not message it. Ask " + person + " to make it Shared, or ask to pair to type in its chat.")
}

// setCrewTeamAgentShared saves Shared on one of the person's own agents. Shared implies Team (the caller saves Team
// first); turning Shared off leaves it Team. Only its own person chooses, like Team / Private.
func setCrewTeamAgentShared(ctx context.Context, project, person, key string, shared bool) error {
	project, person, key = crewTeamProjectRecordTarget(ctx, project, person, key)
	dir, err := crewTeamDir(project)
	if err != nil {
		return err
	}
	if err = agentworksclient.EnsurePrivateDirectory(dir); err != nil {
		return err
	}
	unlock, err := wf.LockWorkspace(ctx, dir)
	if err != nil {
		return err
	}
	defer unlock()
	t, stored, err := crewTeamOwnAgent(ctx, project, person, key)
	if err != nil {
		return err
	}
	was := t.Agents[stored].Shared
	if err = updateCrewTeamRegisteredAgent(project, person, stored, func(a *crewTeamRegisteredAgent) { a.Shared = shared && a.InTeam }); err != nil {
		return err
	}
	if was != shared {
		defer noteCrewTeamAgentChanged(project, person, stored)
	}
	crewMacTeamTabsCache.Delete(project + "\x00" + person)
	log.Printf("[CREW_TEAM] project=%s event=agent_shared user=%s agent=%s shared=%t was=%t revision=%d", project, logUsernameForUserID(person), stored, shared, was, t.Revision)
	return nil
}

// crewTeamSharedFillAsk is what a Shared agent is sent in its own chat so it fills its card itself (owner, 15 Dec: no
// typing): what people can ask it and its "when others ask" limits, saved at once with the identity action. The owner
// changes them later by telling the agent, or Redo sends this again.
func crewTeamSharedFillAsk(a crewTeamTabAgent) string {
	return "You are now a Shared agent: teammates and their agents can message you, and you answer in this chat. Fill in your own agent card now from our work so far, with no questions: " +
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
