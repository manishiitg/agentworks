package server

import (
	"slices"
	"sort"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// Online Agents v1 §12 (#9057): the Team panel's "Agents shared with this Team" row. An agent from another online
// project shows here when its Ask list holds a company Team this project has in its People.

func teamSharedAgents(project string) []apicontract.TeamSharedAgent {
	records, err := defaultProjectOwners().All()
	if err != nil {
		return nil
	}
	server := []projectOwnerRecord{}
	for _, rec := range records {
		if rec.ProjectID == project || crewRecordLivesOnServer(rec) {
			server = append(server, rec)
		}
	}
	out := sharedWithTeamsFrom(project, server, readCrewServerTeamCached)
	logOnChange("team_shared_agents:"+project, "[ONLINE_AGENT] event=team_shared_row project=%s agents=%d", project, len(out))
	return out
}

func sharedWithTeamsFrom(project string, records []projectOwnerRecord, teamOf func(string) (crewTeam, bool)) []apicontract.TeamSharedAgent {
	teams := map[string]bool{}
	for _, rec := range records {
		if rec.ProjectID == project {
			for _, id := range rec.CompanyTeams {
				teams[id] = true
			}
		}
	}
	out := []apicontract.TeamSharedAgent{}
	if len(teams) == 0 {
		return out
	}
	for _, rec := range records {
		if rec.Product != crewProfileID || rec.ProjectID == "" || rec.ProjectID == project {
			continue
		}
		t, ok := teamOf(rec.ProjectID)
		if !ok {
			continue
		}
		for _, a := range t.Agents {
			if a.ChatKey == "" || a.Kind == "terminal" || !slices.ContainsFunc(a.OrgAskTeams, func(id string) bool { return teams[id] }) {
				continue
			}
			out = append(out, apicontract.TeamSharedAgent{
				ID: a.ID, Address: bridgeChatAddress(a.OwnerID, crewProfileID, rec.ProjectID, a.ChatKey), ProjectID: rec.ProjectID,
				ProjectName: firstNonEmptyTrimmed(strings.TrimSpace(t.Name), rec.ProjectID), ChatKey: a.ChatKey,
				Name: firstNonEmptyTrimmed(strings.TrimSpace(a.Name), "Agent"), Purpose: strings.TrimSpace(a.Purpose),
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}
