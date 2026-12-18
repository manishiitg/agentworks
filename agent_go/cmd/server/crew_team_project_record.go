package server

import (
	"context"
	"log"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
)

// Online project chats in a linked Team always use the project's own record (#4940, #6102). A Team that includes an
// online project keeps a row for each of the project's agents (owner project:<id>/<maker>) so the agent has an ID
// and an address there. Whether it is shared, at which chat level and with which limits is saved once, on
// the project's own team.json by (maker, chat), and every read of the Team takes it from there. Changes made from the
// Team are saved on the project's record, and the Teams are told to read again. Whether it is Team follows the
// project (onlineAgentInTeam, #7878), never the Team's copy: one agent has one Team value, and several Teams may use
// one project (live 14 Dec, PLAT-746-2191: a Team copy said Team while the project, and so its sharing, said
// Private). Its limits and purpose stay the Team row's own.

// crewTeamProjectRecordAgent is the project's own saved row for maker's chat, read as saved (no other record
// applied), or false when the project has none for it.
func crewTeamProjectRecordAgent(project, maker, chatKey string) (crewTeamRegisteredAgent, bool) {
	if IsLocalMode() || project == "" || maker == "" || chatKey == "" {
		return crewTeamRegisteredAgent{}, false
	}
	pt, ok := crewTeamProjectRecordRaw(project)
	if !ok {
		return crewTeamRegisteredAgent{}, false
	}
	return pt.registeredAgent(maker, chatKey)
}

func crewTeamProjectRecordRaw(project string) (crewTeam, bool) {
	dir, err := crewTeamDir(project)
	if err != nil {
		return crewTeam{}, false
	}
	return readCrewTeamRecordUnchanged(filepath.Join(dir, "team.json"), project)
}

// projectRecordRow is a, an online project's agent row in this Team, with its sharing as the project's own record
// has it; false when a is not such a row or the project's record does not have the chat.
func (t crewTeam) projectRecordRow(a crewTeamRegisteredAgent) (crewTeamRegisteredAgent, bool) {
	project, isProject := crewTeamMemberProjectID(a.OwnerID)
	maker := crewTeamProjectMaker(a.OwnerID)
	if !isProject || maker == "" || project == t.ProjectID || !t.hasProject(project) {
		return a, false
	}
	if IsLocalMode() {
		return a, false
	}
	a.PairAccess = nil
	a.PairExpiresAt = ""
	space := t.onlineSpaceOf(project)
	canon, ok := crewTeamProjectRecordAgent(project, maker, a.ChatKey)
	if !ok {
		a.InTeam, a.People, a.Shared, a.OrgShared, a.OrgAskTeams, a.OrgAskPeople, a.AskPeople = onlineAgentInTeamIn(space, project, maker, a.ChatKey, false, false), nil, false, false, nil, nil, nil
		return a, true
	}
	expired := canon.pairExpiredNow()
	a.InTeam, a.Rule, a.Shared, a.OrgShared = onlineAgentInTeamIn(space, project, maker, a.ChatKey, canon.pairedWithWholeTeam(), true), canon.Rule, canon.Shared && space == onlineSpaceTeam, canon.OrgShared
	a.OrgAskTeams, a.OrgAskPeople = slices.Clone(canon.OrgAskTeams), slices.Clone(canon.OrgAskPeople)
	a.People, a.AskPeople = nil, nil
	if space == onlineSpaceTeam {
		a.PairExpiresAt = canon.PairExpiresAt
		if !expired {
			a.PairAccess = canon.PairAccess
		}
	}
	if space == onlineSpaceTeam && !a.InTeam && !expired && len(canon.People) > 0 {
		a.People = slices.Clone(canon.People)
	}
	if space == onlineSpaceTeam && !a.Shared && len(canon.AskPeople) > 0 {
		a.AskPeople = slices.Clone(canon.AskPeople)
	}
	if strings.TrimSpace(canon.Purpose) != "" {
		a.Purpose = canon.Purpose
	}
	return a, true
}

// withProjectRecord is a as the project's own record has it, or a unchanged.
func (t crewTeam) withProjectRecord(a crewTeamRegisteredAgent) crewTeamRegisteredAgent {
	row, _ := t.projectRecordRow(a)
	return row
}

// withProjectRecords applies projectRecordRow to every online project row. The Agents map is copied before a change,
// as readCrewTeamUnchanged shares one parsed record with every caller.
func (t crewTeam) withProjectRecords() crewTeam {
	if IsLocalMode() || len(t.Projects) == 0 {
		return t
	}
	var agents map[string]crewTeamRegisteredAgent
	for id, a := range t.Agents {
		row, ok := t.projectRecordRow(a)
		if !ok || row.InTeam == a.InTeam && slices.Equal(row.People, a.People) && row.Shared == a.Shared && row.OrgShared == a.OrgShared && slices.Equal(row.OrgAskTeams, a.OrgAskTeams) && slices.Equal(row.OrgAskPeople, a.OrgAskPeople) && slices.Equal(row.AskPeople, a.AskPeople) && reflect.DeepEqual(row.PairAccess, a.PairAccess) && row.PairExpiresAt == a.PairExpiresAt && row.Purpose == a.Purpose && reflect.DeepEqual(row.Rule, a.Rule) {
			continue
		}
		if agents == nil {
			agents = maps.Clone(t.Agents)
		}
		if (row.InTeam != a.InTeam || !slices.Equal(row.People, a.People) || row.Shared != a.Shared || row.OrgShared != a.OrgShared || !slices.Equal(row.OrgAskTeams, a.OrgAskTeams) || !slices.Equal(row.OrgAskPeople, a.OrgAskPeople) || !slices.Equal(row.AskPeople, a.AskPeople) || !reflect.DeepEqual(row.PairAccess, a.PairAccess) || row.PairExpiresAt != a.PairExpiresAt) && row.savedInTeam == nil {
			saved := a.InTeam
			row.savedPairAccess = a.PairAccess
			row.savedPairExpiresAt = a.PairExpiresAt
			row.savedInTeam, row.savedPeople, row.savedShared, row.savedOrgShared, row.savedOrgAskTeams, row.savedOrgAskPeople, row.savedAskPeople = &saved, a.People, a.Shared, a.OrgShared, a.OrgAskTeams, a.OrgAskPeople, a.AskPeople
		}
		agents[id] = row
		logOnChange("team_project_record_row|"+t.ProjectID+"|"+id, "[CREW_TEAM] project=%s event=project_record_row agent=%s online_project=%s team_copy_audience=%s audience=%s people=%d reason=%q",
			t.ProjectID, id, crewTeamRowProject(t, a.OwnerID), a.audience(), row.audience(), len(row.People), "the project's own record differs from the Team's copy")
	}
	if agents != nil {
		t.Agents = agents
	}
	return t
}

// crewTeamProjectRecordTarget moves a change to an online project's agent made from a Team that includes the
// project (person project:<id>/<maker>) onto the project's own record, as its maker and chat. A chat the project's
// record does not have yet is first saved there with the Team row's sharing, so changing only its purpose or limits
// never shares it. Anything else is returned unchanged.
func crewTeamProjectRecordTarget(ctx context.Context, project, person, key string) (string, string, string) {
	online, isProject := crewTeamMemberProjectID(person)
	maker := crewTeamProjectMaker(person)
	if !isProject || maker == "" || online == project || !crewServerProjectMaker(online, maker) {
		return project, person, key
	}
	t, err := readCrewTeamRecord(project)
	if err != nil || !t.hasProject(online) {
		return project, person, key
	}
	reg, ok := t.registeredAgent(person, key)
	if !ok || reg.ChatKey == "" {
		return project, person, key
	}
	if _, saved := crewTeamProjectRecordAgent(online, maker, reg.ChatKey); !saved {
		_, id, err := crewServerEnsureOwnAgent(ctx, online, maker, reg.ChatKey)
		if err != nil {
			log.Printf("[CREW_TEAM] project=%s event=project_record_target agent=%s online_project=%s user=%s outcome=refused reason=%q", project, reg.ID, online, logUsernameForUserID(maker), "the chat could not be saved on the project's record")
			return project, person, key
		}
		_ = updateCrewTeamRegisteredAgent(online, maker, id, func(a *crewTeamRegisteredAgent) {
			// The agent's one current value (the project's start rule while it has no row there), not the Team copy.
			cur := t.withProjectRecord(reg)
			a.PairAccess = cur.PairAccess
			a.PairExpiresAt = cur.activePairExpiresAt(crewPairNow())
			a.InTeam, a.People, a.Shared, a.OrgShared, a.OrgAskTeams, a.OrgAskPeople, a.AskPeople, a.Rule = cur.InTeam, cur.People, cur.Shared, cur.OrgShared, slices.Clone(cur.OrgAskTeams), slices.Clone(cur.OrgAskPeople), slices.Clone(cur.AskPeople), reg.Rule
		})
		log.Printf("[CREW_TEAM] project=%s event=project_record_seeded agent=%s online_project=%s project_agent=%s user=%s audience=%s", project, reg.ID, online, id, logUsernameForUserID(maker), t.withProjectRecord(reg).audience())
	}
	log.Printf("[CREW_TEAM] project=%s event=project_record_target agent=%s online_project=%s user=%s outcome=moved", project, reg.ID, online, logUsernameForUserID(maker))
	return online, maker, reg.ChatKey
}

// crewServerNotifyLinkedTeams tells every Team that includes the online project, and their Macs, to read again after
// a change on the project's own record.
func crewServerNotifyLinkedTeams(project string) {
	if IsLocalMode() || project == "" {
		return
	}
	for _, jt := range crewTeamsJoinedBy(project) {
		pushCrewTeamRecordChangedForce(jt)
	}
	queueCrewOfflineLinkedCopies(project)
}

// Keep the effective view in memory, but never write it back over a linked copy.
// Pair, purpose and pruning writes are not project sharing decisions.
func (t crewTeam) forRegistryWrite() crewTeam {
	var rows map[string]crewTeamRegisteredAgent
	for id, row := range t.Agents {
		if row.savedInTeam == nil {
			continue
		}
		if rows == nil {
			rows = maps.Clone(t.Agents)
		}
		row.PairAccess = row.savedPairAccess
		row.PairExpiresAt = row.savedPairExpiresAt
		row.InTeam, row.People, row.Shared, row.OrgShared, row.OrgAskTeams, row.OrgAskPeople, row.AskPeople = *row.savedInTeam, row.savedPeople, row.savedShared, row.savedOrgShared, row.savedOrgAskTeams, row.savedOrgAskPeople, row.savedAskPeople
		rows[id] = row
	}
	if rows != nil {
		t.Agents = rows
	}
	return t
}
