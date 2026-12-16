package server

import (
	"os"
	"slices"
	"testing"
)

// #8077: a new native chat outside any Team folder joins its person's Team by itself. Only Teams they have joined
// and that are on count: never one they are only invited to, and never a Team that is off.
func TestNativeChatJoinsOnlyTeamsItsPersonIsIn(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","can_create":true,"products":["work"]},
		{"id":"member","username":"member","can_create":true,"products":["work"]}
	]}`)
	prevAPI := runningServerAPI
	runningServerAPI = f.api
	t.Cleanup(func() { runningServerAPI = prevAPI })
	seed := func(team crewTeam) {
		t.Helper()
		if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: team.ProjectID, OwnerID: team.OwnerID, ProjectID: team.ProjectID}); err != nil {
			t.Fatal(err)
		}
		dir, err := crewTeamDir(team.ProjectID)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err = writeCrewTeamFileAtomic(dir, team); err != nil {
			t.Fatal(err)
		}
	}
	seed(crewTeam{RegistryVersion: 1, ProjectID: "joined", OwnerID: "owner", Name: "Joined", On: true, People: []crewTeamPerson{{UserID: "member"}}})
	seed(crewTeam{RegistryVersion: 1, ProjectID: "invited", OwnerID: "owner", Name: "Invited", On: true, People: []crewTeamPerson{{UserID: "member", Invited: true}}})
	seed(crewTeam{RegistryVersion: 1, ProjectID: "off", OwnerID: "owner", Name: "Off", On: false, People: []crewTeamPerson{{UserID: "member"}}})

	shareCrewUsersForTest(t, "Crew/joined", "member")
	shareCrewUsersForTest(t, "Crew/off", "member")
	if ids, _ := terminalTeamsOfPerson(t.Context(), "member"); !slices.Equal(ids, []string{"joined"}) {
		t.Fatalf("member's Teams = %v, want only the joined, switched-on one", ids)
	}
	// The owner is in every Team of theirs that is on, so with two they are asked which one.
	if ids, _ := terminalTeamsOfPerson(t.Context(), "owner"); len(ids) != 2 || slices.Contains(ids, "off") {
		t.Fatalf("owner's Teams = %v, want the two switched-on ones", ids)
	}
}
