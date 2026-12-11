package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// #7004: A steady GET /api/crew-teams/{project}/tab must decode team.json
// exactly once (in crewTeamForTab), perform 0 registry re-reads/marshals/writes
// in assignCrewTeamAgentIDsWithDefault and 0 team.json re-reads in
// crewTeamPanelRuntimeForTeam even on a cold runtime cache, while still
// detecting real writes, member removals, and corrupt files immediately.
func TestCrewTeamTabSteadyReadSingleDecodeAndZeroRegistryWrites(t *testing.T) {
	logs := captureLogs(t)
	f, _ := newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","can_create":true,"products":["work"]},
		{"id":"member","username":"member","can_create":true,"products":["work"]}
	]}`)

	// Seed a Team with two registered agents (owner + member).
	agentA := crewTeamAgentIDPrefix + "11111111-1111-4111-8111-111111111111"
	agentB := crewTeamAgentIDPrefix + "11111111-1111-4111-8111-111111111112"
	team := crewTeam{
		RegistryVersion: 1,
		ProjectID:       "team",
		Name:            "Team",
		OwnerID:         "owner",
		On:              true,
		People:          []crewTeamPerson{{UserID: "member"}},
		Agents: map[string]crewTeamRegisteredAgent{
			agentA: {ID: agentA, OwnerID: "owner", Tab: macDefaultTab, ChatKey: "team", Name: "Agent", Place: "server", InTeam: true, Rule: crewTeamDefaultRule()},
			agentB: {ID: agentB, OwnerID: "member", Tab: "helper", ChatKey: "team::helper", Name: "Helper", Place: "server", InTeam: true, Rule: crewTeamDefaultRule()},
		},
	}
	dir, err := crewTeamDir("team")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeCrewTeamFileAtomic(dir, team); err != nil {
		t.Fatal(err)
	}

	// Prime once so any default server agent discovered from the fixture is saved.
	ownerClaims := &UserClaims{UserID: "owner", Username: "owner"}
	prevAPI := runningServerAPI
	runningServerAPI = f.api
	t.Cleanup(func() { runningServerAPI = prevAPI })

	callTab := func() *httptest.ResponseRecorder {
		t.Helper()
		// Clear the 30 s panel runtime label cache before every call so
		// crewTeamPanelRuntimeForTeam runs its full miss path without cheating.
		crewTeamPanelRuntimeCache.Lock()
		crewTeamPanelRuntimeCache.entries = map[crewTeamPanelRuntimeKey]crewTeamPanelRuntimeEntry{}
		crewTeamPanelRuntimeCache.Unlock()
		req := adminRequest(http.MethodGet, "/api/crew-teams/team/tab", "", ownerClaims, map[string]string{"project": "team"})
		w := httptest.NewRecorder()
		f.api.handleCrewTeamTab(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("GET /tab failed: %d %s", w.Code, w.Body.String())
		}
		return w
	}

	// First call may register the fixture's discovered default agent if not already present.
	_ = callTab()
	// Reset log throttle key so the steady call emits the [CREW_TEAM_TAB] event=reads line.
	logOnChangeLast.Delete("crew_team_tab_reads|team")

	// Second call is the steady /tab read: must decode team.json ONCE, do 0
	// registry disk reads and 0 registry writes, even with a cold runtime cache.
	decodesBefore := crewTeamRecordFullDecodes.Load()
	regReadsBefore := crewTeamAgentRegistryDiskReads.Load()
	regWritesBefore := crewTeamAgentRegistryWrites.Load()
	_ = callTab()
	decodes := crewTeamRecordFullDecodes.Load() - decodesBefore
	regReads := crewTeamAgentRegistryDiskReads.Load() - regReadsBefore
	regWrites := crewTeamAgentRegistryWrites.Load() - regWritesBefore

	if decodes != 1 {
		t.Fatalf("expected steady GET /tab to decode team.json once, got %d", decodes)
	}
	if regReads != 0 {
		t.Fatalf("expected steady GET /tab to do 0 registry disk reads, got %d", regReads)
	}
	if regWrites != 0 {
		t.Fatalf("expected steady GET /tab to do 0 registry writes, got %d", regWrites)
	}
	wantLog := fmt.Sprintf("[CREW_TEAM_TAB] project=team event=reads team_decodes=1 registry_writes=0")
	if !strings.Contains(logs.String(), wantLog) {
		t.Fatalf("expected log line containing %q, got:\n%s", wantLog, logs.String())
	}

	// Real metadata change must still fall through to the locked write path.
	liveTeam, err := readCrewTeam("team")
	if err != nil {
		t.Fatal(err)
	}
	people := []crewTeamAgentsPerson{{
		UserID: "member",
		Name:   "member",
		Agents: []crewTeamAgent{{
			Tab:     "helper",
			ChatKey: "team::helper",
			Name:    "Helper Renamed",
			Place:   "server",
		}},
	}}
	writesBefore := crewTeamAgentRegistryWrites.Load()
	if err := assignCrewTeamAgentIDsWithDefault(liveTeam, people, crewOwnerDefaultAgentKey("team")); err != nil {
		t.Fatal(err)
	}
	if got := crewTeamAgentRegistryWrites.Load() - writesBefore; got != 1 {
		t.Fatalf("expected metadata rename to trigger 1 registry write, got %d", got)
	}
	afterRename, err := readCrewTeam("team")
	if err != nil {
		t.Fatal(err)
	}
	if afterRename.Agents[agentB].Name != "Helper Renamed" {
		t.Fatalf("expected renamed agent persisted, got %q", afterRename.Agents[agentB].Name)
	}

	// Stale team snapshot after a member removal must NOT use the fast path:
	// sourceGen + os.Stat must detect the write and drop the removed member's agents.
	staleTeam := afterRename
	removedTeam := afterRename
	removedTeam.People = nil
	if err := writeCrewTeamFileAtomic(dir, removedTeam); err != nil {
		t.Fatal(err)
	}
	stalePeople := []crewTeamAgentsPerson{{
		UserID: "member",
		Name:   "member",
		Agents: []crewTeamAgent{{
			Tab:     "helper",
			ChatKey: "team::helper",
			Name:    "Helper Renamed",
			Place:   "server",
		}},
	}}
	if err := assignCrewTeamAgentIDsWithDefault(staleTeam, stalePeople, crewOwnerDefaultAgentKey("team")); err != nil {
		t.Fatal(err)
	}
	if len(stalePeople[0].Agents) != 0 {
		t.Fatalf("stale fast path exposed removed member's agents: %+v", stalePeople[0].Agents)
	}

	// Corrupt team.json written out-of-process must also bypass the fast path and fail closed.
	freshBeforeCorrupt, err := readCrewTeam("team")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "team.json"), []byte("corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := assignCrewTeamAgentIDsWithDefault(freshBeforeCorrupt, []crewTeamAgentsPerson{{UserID: "owner"}}, crewOwnerDefaultAgentKey("team")); err == nil {
		t.Fatalf("expected corrupt team.json to fail closed even with stamped sourceGen")
	}
	_ = context.Background()
}
