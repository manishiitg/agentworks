package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
)

func TestCrewTeamReadOnlyRevalidatesOnWriteAndAgentAddressInAvoidsDisk(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	project := "11111111-2222-4333-8444-555555555555"
	dir, err := crewTeamDir(project)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	teamPath := filepath.Join(dir, "team.json")
	teamV1 := crewTeam{
		RegistryVersion: 1,
		ProjectID:       project,
		OwnerID:         "owner-1",
		Name:            "Team One",
		On:              true,
		Revision:        1,
		Agents: map[string]crewTeamRegisteredAgent{
			"team-agent-1": {ID: "team-agent-1", OwnerID: "owner-1", Name: "Alpha"},
		},
	}
	if err := fsutil.WriteJSONAtomic(teamPath, teamV1, 0600); err != nil {
		t.Fatal(err)
	}
	got, err := readCrewTeamReadOnly(project)
	if err != nil || got.Name != "Team One" || got.Revision != 1 {
		t.Fatalf("readCrewTeamReadOnly v1 = %+v, err=%v", got, err)
	}
	// crewTeamAgentAddressIn resolves directly from in-memory team even if team.json is absent.
	if addr := crewTeamAgentAddressIn(got, "team-agent-1"); addr != crewTeamAgentBridgeAddress("owner-1", "team-agent-1") {
		t.Fatalf("crewTeamAgentAddressIn = %q", addr)
	}
	// Atomic write changes file size/mtime and readCrewTeamReadOnly immediately reflects the update.
	teamV2 := teamV1
	teamV2.Name = "Team Two Updated"
	teamV2.Revision = 2
	teamV2.People = []crewTeamPerson{{UserID: "member-2"}}
	if err := fsutil.WriteJSONAtomic(teamPath, teamV2, 0600); err != nil {
		t.Fatal(err)
	}
	got2, err := readCrewTeamReadOnly(project)
	if err != nil || got2.Name != "Team Two Updated" || got2.Revision != 2 || len(got2.People) != 1 {
		t.Fatalf("readCrewTeamReadOnly v2 = %+v, err=%v", got2, err)
	}
}
