package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime/debug"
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
	// An online project's members come from its People (#8127), not team.json.
	shareCrewUsersForTest(t, externalCommandCrewRoot, "member")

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
	var decodeStacks []string
	crewTeamFullDecodeTrace = func() { decodeStacks = append(decodeStacks, string(debug.Stack())) }
	_ = callTab()
	crewTeamFullDecodeTrace = nil
	decodes := crewTeamRecordFullDecodes.Load() - decodesBefore
	regReads := crewTeamAgentRegistryDiskReads.Load() - regReadsBefore
	regWrites := crewTeamAgentRegistryWrites.Load() - regWritesBefore

	if decodes != 1 {
		t.Fatalf("expected steady GET /tab to decode team.json once, got %d; callers:\n%s", decodes, strings.Join(decodeStacks, "\n---\n"))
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
	stopCrewUsersForTest(t, externalCommandCrewRoot)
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

// #7004 parity: running the exact same Team and discovered agents through the
// fast read-only path and the locked write path must produce identical
// people[].Agents (IDs, InTeam, Purpose, Address, and refused rows), including
// a chat already bound to another agent and a moved default agent.
func TestCrewTeamAgentRegistryFastReadOnlyMatchesWritePath(t *testing.T) {
	_, _ = newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","can_create":true,"products":["work"]},
		{"id":"member","username":"member","can_create":true,"products":["work"]},
		{"id":"outsider","username":"outsider","can_create":true,"products":["work"]}
	]}`)

	clonePeople := func(in []crewTeamAgentsPerson) []crewTeamAgentsPerson {
		out := make([]crewTeamAgentsPerson, len(in))
		for i, p := range in {
			p.Agents = append([]crewTeamAgent(nil), p.Agents...)
			out[i] = p
		}
		return out
	}

	// 1. Steady parity: valid agents (owner default with empty discovered purpose,
	// non-default with InTeam=false, member agent), refused no-chat row, refused
	// chat-already-bound-to-another-agent row, and non-member person.
	t.Run("steady_and_refused_rows", func(t *testing.T) {
		agentMain := crewTeamAgentIDPrefix + "22222222-2222-4222-8222-222222222221"
		agentOps := crewTeamAgentIDPrefix + "22222222-2222-4222-8222-222222222222"
		agentOther := crewTeamAgentIDPrefix + "22222222-2222-4222-8222-222222222223"
		agentHelper := crewTeamAgentIDPrefix + "22222222-2222-4222-8222-222222222224"
		seed := crewTeam{
			RegistryVersion: 1,
			ProjectID:       "parity-steady",
			Name:            "Parity Steady",
			OwnerID:         "owner",
			On:              true,
			People:          []crewTeamPerson{{UserID: "member"}},
			Agents: map[string]crewTeamRegisteredAgent{
				agentMain:   {ID: agentMain, OwnerID: "owner", Tab: macDefaultTab, ChatKey: "parity-steady", Name: "Agent", Purpose: "Saved owner purpose", Place: "server", InTeam: true, Rule: crewTeamDefaultRule()},
				agentOps:    {ID: agentOps, OwnerID: "owner", Tab: "ops", ChatKey: "parity-steady::ops", Name: "Ops", Purpose: "Ops purpose", Place: "server", InTeam: false, Rule: crewTeamDefaultRule()},
				agentOther:  {ID: agentOther, OwnerID: "owner", Tab: "other", ChatKey: "parity-steady::other", Name: "Other", Purpose: "Other purpose", Place: "server", InTeam: true, Rule: crewTeamDefaultRule()},
				agentHelper: {ID: agentHelper, OwnerID: "member", Tab: "helper", ChatKey: "parity-steady::helper", Name: "Helper", Purpose: "Member purpose", Place: "server", InTeam: true, Rule: crewTeamDefaultRule()},
			},
		}
		dir, err := crewTeamDir(seed.ProjectID)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := writeCrewTeamFileAtomic(dir, seed); err != nil {
			t.Fatal(err)
		}

		liveTeam, err := readCrewTeam(seed.ProjectID)
		if err != nil {
			t.Fatal(err)
		}
		discovered := []crewTeamAgentsPerson{
			{
				UserID: "owner",
				Name:   "owner",
				Agents: []crewTeamAgent{
					// Empty discovered purpose must project persisted "Saved owner purpose".
					{Tab: macDefaultTab, ChatKey: "parity-steady", Name: "Agent", Place: "server"},
					// Persisted InTeam=false must be preserved.
					{Tab: "ops", ChatKey: "parity-steady::ops", Name: "Ops", Purpose: "Ops purpose", Place: "server"},
					// Refused: no chat yet.
					{Tab: "unready", ChatKey: "", Name: "Unready", Place: "server"},
					// Refused: tab "other" is agentOther, while ChatKey "parity-steady::ops" is already bound to agentOps.
					{Tab: "other", ChatKey: "parity-steady::ops", Name: "Conflict", Place: "server"},
				},
			},
			{
				UserID: "member",
				Name:   "member",
				Agents: []crewTeamAgent{
					{Tab: "helper", ChatKey: "parity-steady::helper", Name: "Helper", Place: "server"},
				},
			},
			{
				UserID: "outsider",
				Name:   "outsider",
				Agents: []crewTeamAgent{
					{Tab: "sneaky", ChatKey: "parity-steady::sneaky", Name: "Sneaky", Place: "server"},
				},
			},
		}

		fastPeople := clonePeople(discovered)
		readsBefore := crewTeamAgentRegistryDiskReads.Load()
		writesBefore := crewTeamAgentRegistryWrites.Load()
		if err := assignCrewTeamAgentIDsWithDefault(liveTeam, fastPeople, "parity-steady"); err != nil {
			t.Fatalf("fast path error: %v", err)
		}
		if got := crewTeamAgentRegistryDiskReads.Load() - readsBefore; got != 0 {
			t.Fatalf("fast path disk reads = %d, want 0", got)
		}
		if got := crewTeamAgentRegistryWrites.Load() - writesBefore; got != 0 {
			t.Fatalf("fast path writes = %d, want 0", got)
		}

		// Force the locked write path on an identical copy by clearing sourceMtime.
		writeTeam := liveTeam
		writeTeam.sourceMtime = 0
		writePeople := clonePeople(discovered)
		readsBefore = crewTeamAgentRegistryDiskReads.Load()
		if err := assignCrewTeamAgentIDsWithDefault(writeTeam, writePeople, "parity-steady"); err != nil {
			t.Fatalf("write path error: %v", err)
		}
		if got := crewTeamAgentRegistryDiskReads.Load() - readsBefore; got != 1 {
			t.Fatalf("write path disk reads = %d, want 1", got)
		}

		if !reflect.DeepEqual(fastPeople, writePeople) {
			t.Fatalf("fast path vs write path mismatch:\nfast:  %+v\nwrite: %+v", fastPeople, writePeople)
		}
		if len(fastPeople[0].Agents) != 2 || fastPeople[0].Agents[0].ID != agentMain || fastPeople[0].Agents[0].Purpose != "Saved owner purpose" || !fastPeople[0].Agents[0].InTeam || fastPeople[0].Agents[0].Address == "" {
			t.Fatalf("unexpected owner agents: %+v", fastPeople[0].Agents)
		}
		if fastPeople[0].Agents[1].ID != agentOps || fastPeople[0].Agents[1].InTeam {
			t.Fatalf("expected ops agent with InTeam=false, got %+v", fastPeople[0].Agents[1])
		}
		if len(fastPeople[2].Agents) != 0 {
			t.Fatalf("expected outsider agents to be cleared, got %+v", fastPeople[2].Agents)
		}
	})

	// 2. Moved default agent: fast path must decline (return false) and fall back
	// to the write path so both produce identical people[].Agents and persisted roles.
	t.Run("moved_default_agent", func(t *testing.T) {
		runMovedDefault := func(projectID string, forceWritePath bool) ([]crewTeamAgentsPerson, crewTeam, bool) {
			t.Helper()
			agentOldMain := crewTeamAgentIDPrefix + "33333333-3333-4333-8333-333333333331"
			agentNewMain := crewTeamAgentIDPrefix + "33333333-3333-4333-8333-333333333332"
			seed := crewTeam{
				RegistryVersion: 1,
				ProjectID:       projectID,
				Name:            "Moved Default",
				OwnerID:         "owner",
				On:              true,
				Agents: map[string]crewTeamRegisteredAgent{
					agentOldMain: {ID: agentOldMain, OwnerID: "owner", Tab: macDefaultTab, ChatKey: projectID + codeChatSideMarker + "old-main", Name: "Old Main", Purpose: "Old purpose", Place: "server", InTeam: true, Rule: crewTeamDefaultRule()},
					agentNewMain: {ID: agentNewMain, OwnerID: "owner", Tab: "new-main", ChatKey: projectID + codeChatSideMarker + "new-main", Name: "New Main", Purpose: "Promoted main", Place: "server", InTeam: false, Rule: crewTeamDefaultRule()},
				},
			}
			dir, err := crewTeamDir(projectID)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := writeCrewTeamFileAtomic(dir, seed); err != nil {
				t.Fatal(err)
			}
			liveTeam, err := readCrewTeam(projectID)
			if err != nil {
				t.Fatal(err)
			}
			newDefaultKey := projectID + codeChatSideMarker + "new-main"
			people := []crewTeamAgentsPerson{{
				UserID: "owner",
				Name:   "owner",
				Agents: []crewTeamAgent{
					{Tab: macDefaultTab, ChatKey: newDefaultKey, Name: "New Main", Place: "server"},
					{Tab: "old-main", ChatKey: projectID + codeChatSideMarker + "old-main", Name: "Old Main", Place: "server"},
				},
			}}
			fastAccepted := assignCrewTeamAgentIDsFastReadOnly(liveTeam, filepath.Join(dir, "team.json"), clonePeople(people), newDefaultKey)
			if forceWritePath {
				liveTeam.sourceMtime = 0
			}
			if err := assignCrewTeamAgentIDsWithDefault(liveTeam, people, newDefaultKey); err != nil {
				t.Fatalf("assignCrewTeamAgentIDsWithDefault(%s): %v", projectID, err)
			}
			saved, err := readCrewTeam(projectID)
			if err != nil {
				t.Fatal(err)
			}
			return people, saved, fastAccepted
		}

		viaFastFallback, savedFast, fastAccepted := runMovedDefault("parity-moved-fast", false)
		if fastAccepted {
			t.Fatal("assignCrewTeamAgentIDsFastReadOnly must return false when default agent moves onto an existing chat")
		}
		viaWriteDirect, savedWrite, _ := runMovedDefault("parity-moved-write", true)

		// Normalize ProjectID-prefixed ChatKeys before DeepEqual comparison.
		norm := func(ps []crewTeamAgentsPerson, proj string) []crewTeamAgentsPerson {
			out := clonePeople(ps)
			for i := range out {
				for j := range out[i].Agents {
					out[i].Agents[j].ChatKey = strings.ReplaceAll(out[i].Agents[j].ChatKey, proj, "PROJ")
				}
			}
			return out
		}
		if !reflect.DeepEqual(norm(viaFastFallback, "parity-moved-fast"), norm(viaWriteDirect, "parity-moved-write")) {
			t.Fatalf("moved default agent mismatch:\nfast-fallback: %+v\nwrite-direct:  %+v", viaFastFallback, viaWriteDirect)
		}
		agentOldMain := crewTeamAgentIDPrefix + "33333333-3333-4333-8333-333333333331"
		agentNewMain := crewTeamAgentIDPrefix + "33333333-3333-4333-8333-333333333332"
		if savedFast.Agents[agentNewMain].Tab != macDefaultTab || savedFast.Agents[agentOldMain].Tab != "old-main" || savedFast.Agents[agentNewMain].InTeam != savedWrite.Agents[agentNewMain].InTeam {
			t.Fatalf("moved default agent persisted roles wrong: fast=%+v write=%+v", savedFast.Agents, savedWrite.Agents)
		}
	})
}
