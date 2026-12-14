package server

import (
	"context"
	"log"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentworksclient"
)

// Online project chats in a linked Team always use the project's own record (#4940, #6102). A Team that includes an
// online project keeps a row for each of the project's agents (owner project:<id>/<maker>) so the agent has an ID
// and an address there. Whether it is shared, at which chat level and with which limits is saved once, on
// the project's own team.json by (maker, chat), and every read of the Team takes it from there. Changes made from the
// Team are saved on the project's record, and the Teams are told to read again. An agent the project's record does
// not have yet (its maker never switched it there) is shared as an online agent starts (crewServerNewAgentInTeam), not
// as the Team's copy says: one agent has one Team / Private value, and several Teams may use one project (live 14 Dec,
// PLAT-746-2191: a Team copy said Team while the project, and so its sharing, said Private). Its limits and purpose
// stay the Team row's own.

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
	canon, ok := crewTeamProjectRecordAgent(project, maker, a.ChatKey)
	if !ok {
		pt, _ := crewTeamProjectRecordRaw(project)
		a.InTeam = crewServerNewAgentInTeam(project, maker, nil, pt.AgentDefaults[maker])
		return a, true
	}
	a.InTeam, a.Rule = canon.InTeam, canon.Rule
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
		if !ok || row.InTeam == a.InTeam && row.Purpose == a.Purpose && reflect.DeepEqual(row.Rule, a.Rule) {
			continue
		}
		if agents == nil {
			agents = maps.Clone(t.Agents)
		}
		agents[id] = row
		logOnChange("team_project_record_row|"+t.ProjectID+"|"+id, "[CREW_TEAM] project=%s event=project_record_row agent=%s online_project=%s team_copy_in_team=%t in_team=%t reason=%q",
			t.ProjectID, id, crewTeamRowProject(t, a.OwnerID), a.InTeam, row.InTeam, "the project's own record differs from the Team's copy")
	}
	if agents != nil {
		t.Agents = agents
	}
	return t
}

// crewTeamNewAgentDefault is how owner's new agents start in t: for an online project's maker, the choice saved on
// the project's own record; otherwise t's own.
func crewTeamNewAgentDefault(t crewTeam, owner string) string {
	if project, ok := crewTeamMemberProjectID(owner); ok && project != t.ProjectID {
		if maker := crewTeamProjectMaker(owner); maker != "" {
			pt, _ := crewTeamProjectRecordRaw(project)
			return pt.AgentDefaults[maker]
		}
	}
	return t.AgentDefaults[owner]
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
			a.InTeam, a.Rule = t.withProjectRecord(reg).InTeam, reg.Rule
		})
		log.Printf("[CREW_TEAM] project=%s event=project_record_seeded agent=%s online_project=%s project_agent=%s user=%s in_team=%t", project, reg.ID, online, id, logUsernameForUserID(maker), t.withProjectRecord(reg).InTeam)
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

// setCrewTeamProjectAgentDefault saves how maker's new agents in the online project start (only_me or whole_team;
// "" is the online default, crewServerAgentsStartInTeam), on the project's own record.
func setCrewTeamProjectAgentDefault(project, maker, value string) error {
	dir, err := crewTeamDir(project)
	if err != nil {
		return err
	}
	if _, err = os.Stat(filepath.Join(dir, "team.json")); os.IsNotExist(err) {
		if value == "" {
			return nil
		}
		owner := ownerOfCrewProjectID(project)
		if owner == "" {
			return errCrewTeamAgentNotYours
		}
		if err = agentworksclient.EnsurePrivateDirectory(dir); err != nil {
			return err
		}
		mu := crewTeamRecordMutex(dir)
		mu.Lock()
		defer mu.Unlock()
		t := crewTeam{RegistryVersion: 1, ProjectID: project, OwnerID: owner, People: []crewTeamPerson{}, Agents: map[string]crewTeamRegisteredAgent{}, AgentDefaults: map[string]string{maker: value}, Revision: 1}
		return writeCrewTeamFileAtomic(dir, t)
	}
	_, err = updateCrewTeam(project, func(t *crewTeam) (bool, error) {
		if t.AgentDefaults[maker] == value {
			return false, nil
		}
		if value != "" {
			if t.AgentDefaults == nil {
				t.AgentDefaults = map[string]string{}
			}
			t.AgentDefaults[maker] = value
		} else {
			delete(t.AgentDefaults, maker)
		}
		return true, nil
	})
	return err
}
