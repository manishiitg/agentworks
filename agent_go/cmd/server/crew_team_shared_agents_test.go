package server

import "testing"

// Online Agents v1 §12: the Team panel lists agents from other projects shared with one of this project's company
// Teams; agents shared with other Teams, terminals and this project's own agents are not listed.
func TestTeamPanelListsAgentsSharedWithItsTeams(t *testing.T) {
	records := []projectOwnerRecord{
		{Product: crewProfileID, ProjectID: "here", CompanyTeams: []string{"team-eng"}},
		{Product: crewProfileID, ProjectID: "other"},
		{Product: crewProfileID, ProjectID: "third"},
	}
	teams := map[string]crewTeam{
		"here":  {Name: "Here", Agents: map[string]crewTeamRegisteredAgent{"h": {ID: "h", ChatKey: "here::h", OrgAskTeams: []string{"team-eng"}}}},
		"other": {Name: "Releases", Agents: map[string]crewTeamRegisteredAgent{"r": {ID: "r", Name: "Release helper", ChatKey: "other::r", OrgAskTeams: []string{"team-eng"}}, "x": {ID: "x", ChatKey: "other::x", OrgAskTeams: []string{"team-sales"}}, "t": {ID: "t", ChatKey: "other::t", Kind: "terminal", OrgAskTeams: []string{"team-eng"}}}},
		"third": {Name: "Third", Agents: map[string]crewTeamRegisteredAgent{"z": {ID: "z", ChatKey: "third::z"}}},
	}
	got := sharedWithTeamsFrom("here", records, func(id string) (crewTeam, bool) { t, ok := teams[id]; return t, ok })
	if len(got) != 1 || got[0].Name != "Release helper" || got[0].ProjectName != "Releases" {
		t.Fatalf("shared row = %+v, want only Release helper from Releases", got)
	}
	if none := sharedWithTeamsFrom("third", records, func(id string) (crewTeam, bool) { t, ok := teams[id]; return t, ok }); len(none) != 0 {
		t.Fatalf("a project with no Teams listed %v", none)
	}
}
