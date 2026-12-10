package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
)

// #6932: exhaustive parity + fail-closed test for request-scoped single-pass
// Team membership (crewCallerTeamProjectSet) vs legacy per-project scans across
// crewRoleOf, crewIsCoOwner, and ownerHasCrewCoOwnedBy.
func TestCrewTeamMembershipSinglePassParityAndFailClosed(t *testing.T) {
	stateRoot := t.TempDir()
	t.Setenv("AGENTWORKS_STATE_ROOT", stateRoot)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")

	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner-a","username":"owner-a","can_create":true,"products":["work"]},
		{"id":"owner-b","username":"owner-b","can_create":true,"products":["work"]},
		{"id":"member-joined","username":"member-joined","can_create":true,"products":["work"]},
		{"id":"member-invited","username":"member-invited","can_create":true,"products":["work"]},
		{"id":"member-removed","username":"member-removed","can_create":true,"products":["work"]},
		{"id":"co-owner","username":"co-owner","can_create":true,"products":["work"]},
		{"id":"explicit-user","username":"explicit-user","can_create":true,"products":["work"]},
		{"id":"disabled-member","username":"disabled-member","can_create":true,"disabled":true,"products":["work"]},
		{"id":"outsider","username":"outsider","can_create":true,"products":["work"]}
	]}`)

	docs := t.TempDir()
	t.Setenv("WORKSPACE_DOCS_PATH", docs)
	registerProject := func(owner, projectID string, coOwners, users []string) string {
		root := "Crew/" + projectID
		if err := os.MkdirAll(filepath.Join(docs, "Crew", projectID), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(docs, "Crew", projectID, "product.json"), []byte(`{"id":"`+projectID+`","title":"`+projectID+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := defaultProjectOwners().Register(projectOwnerRecord{
			Product:   "work",
			Folder:    projectID,
			OwnerID:   owner,
			ProjectID: projectID,
			CoOwners:  coOwners,
			Users:     users,
		}); err != nil {
			t.Fatal(err)
		}
		return root
	}

	projects := map[string]string{
		"proj-in-on-team":      registerProject("owner-a", "proj-in-on-team", []string{"co-owner"}, []string{"explicit-user"}),
		"proj-in-off-team":     registerProject("owner-a", "proj-in-off-team", nil, nil),
		"proj-not-in-team":     registerProject("owner-a", "proj-not-in-team", nil, nil),
		"proj-in-corrupt-team": registerProject("owner-a", "proj-in-corrupt-team", nil, nil),
		"proj-self-team":       registerProject("owner-a", "proj-self-team", nil, nil),
		"team-on":              registerProject("owner-b", "team-on", nil, nil),
		"team-off":             registerProject("owner-b", "team-off", nil, nil),
	}

	// Active Team including proj-in-on-team: has owner-b, joined member, co-owner (also in Team!),
	// disabled member, and open invite. member-removed is absent.
	if err := writeCrewTeam(crewTeam{
		ProjectID: "team-on",
		OwnerID:   "owner-b",
		On:        true,
		People: []crewTeamPerson{
			{UserID: "member-joined"},
			{UserID: "co-owner"},
			{UserID: "disabled-member"},
			{UserID: "member-invited", Invited: true},
		},
		Projects: []crewTeamProject{{ProjectID: "proj-in-on-team"}},
	}); err != nil {
		t.Fatal(err)
	}

	// Turned-off Team including proj-in-off-team: must grant no access.
	if err := writeCrewTeam(crewTeam{
		ProjectID: "team-off",
		OwnerID:   "owner-b",
		On:        false,
		People:    []crewTeamPerson{{UserID: "member-joined"}},
		Projects:  []crewTeamProject{{ProjectID: "proj-in-off-team"}},
	}); err != nil {
		t.Fatal(err)
	}

	// Team folder referencing itself in Projects: must be excluded (entry.Name() == project guard).
	if err := writeCrewTeam(crewTeam{
		ProjectID: "proj-self-team",
		OwnerID:   "owner-a",
		On:        true,
		People:    []crewTeamPerson{{UserID: "member-joined"}},
		Projects:  []crewTeamProject{{ProjectID: "proj-self-team"}},
	}); err != nil {
		t.Fatal(err)
	}

	// Corrupt/unparseable team.json: must fail closed and never grant access.
	corruptDir := filepath.Join(stateRoot, "team-folders", "team-corrupt")
	if err := os.MkdirAll(corruptDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(corruptDir, "team.json"), []byte(`{"on":true,"projects":`), 0600); err != nil {
		t.Fatal(err)
	}

	callers := []string{
		"owner-a", "owner-b", "member-joined", "member-invited",
		"member-removed", "co-owner", "explicit-user", "disabled-member", "outsider",
	}
	profile := agentprofiles.Profile{ID: crewProfileID}

	for _, caller := range callers {
		set := buildCrewCallerTeamProjectSet(caller)
		if set.teamsScanned < 4 {
			t.Fatalf("expected single-pass scan to inspect all team-folders (>=4), got %d", set.teamsScanned)
		}
		for projID, root := range projects {
			wantRole := crewRoleOf(root, caller)
			gotRole := crewRoleOfWithTeamSet(root, caller, set)
			if gotRole != wantRole {
				t.Fatalf("crewRoleOf parity mismatch caller=%s project=%s: got=%q want=%q", caller, projID, gotRole, wantRole)
			}
			wantCoOwner := crewIsCoOwner(root, caller)
			gotCoOwner := crewIsCoOwnerWithTeamSet(root, caller, set)
			if gotCoOwner != wantCoOwner {
				t.Fatalf("crewIsCoOwner parity mismatch caller=%s project=%s: got=%t want=%t", caller, projID, gotCoOwner, wantCoOwner)
			}
		}
		for _, owner := range []string{"owner-a", "owner-b"} {
			wantHas := ownerHasCrewCoOwnedBy(context.Background(), profile, owner, caller)
			gotHas := ownerHasCrewCoOwnedByWithTeamSet(context.Background(), profile, owner, caller, set)
			if gotHas != wantHas {
				t.Fatalf("ownerHasCrewCoOwnedBy parity mismatch owner=%s caller=%s: got=%t want=%t", owner, caller, gotHas, wantHas)
			}
		}
	}

	// Explicit sanity assertions on critical permission boundaries.
	checkRole := func(projectID, caller, want string) {
		t.Helper()
		set := buildCrewCallerTeamProjectSet(caller)
		if got := crewRoleOfWithTeamSet(projects[projectID], caller, set); got != want {
			t.Fatalf("role(%s, %s) = %q, want %q", projectID, caller, got, want)
		}
	}
	checkRole("proj-in-on-team", "owner-a", crewRoleOwner)
	checkRole("proj-in-on-team", "owner-b", crewRoleUser)
	checkRole("proj-in-on-team", "member-joined", crewRoleUser)
	checkRole("proj-in-on-team", "co-owner", crewRoleCoOwner) // direct co-owner keeps co_owner role even when also in Team
	checkRole("proj-in-on-team", "explicit-user", crewRoleUser)
	checkRole("proj-in-on-team", "member-invited", crewRoleNone)
	checkRole("proj-in-on-team", "member-removed", crewRoleNone)
	checkRole("proj-in-on-team", "disabled-member", crewRoleNone)
	checkRole("proj-in-on-team", "outsider", crewRoleNone)
	checkRole("proj-in-off-team", "member-joined", crewRoleNone)
	checkRole("proj-not-in-team", "member-joined", crewRoleNone)
	checkRole("proj-in-corrupt-team", "outsider", crewRoleNone)
	checkRole("proj-self-team", "member-joined", crewRoleNone)

	// Membership-only crewTeamsJoinedByRecord matches crewTeamsJoinedBy on active Teams.
	recTeams := crewTeamsJoinedByRecord("proj-in-on-team")
	fullTeams := crewTeamsJoinedBy("proj-in-on-team")
	if len(recTeams) != 1 || len(fullTeams) != 1 || recTeams[0].ProjectID != "team-on" || fullTeams[0].ProjectID != "team-on" {
		t.Fatalf("expected team-on from both helpers, got rec=%+v full=%+v", recTeams, fullTeams)
	}
}

// #6932: handleCrewTeam GET using readCrewTeamReadOnlyErr must never mutate the
// shared cached crewTeamParsed slices/maps under concurrent requests (-race).
func TestHandleCrewTeamGetReadOnlyDoesNotMutateSharedRecord(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")

	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","can_create":true,"products":["work"]},
		{"id":"active-member","username":"active-member","can_create":true,"products":["work"]},
		{"id":"disabled-member","username":"disabled-member","can_create":true,"disabled":true,"products":["work"]}
	]}`)

	project := "ro-race-team"
	crewTeamTestDocs(t, project, project)
	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product:   "work",
		Folder:    project,
		OwnerID:   "owner",
		ProjectID: project,
	}); err != nil {
		t.Fatal(err)
	}

	orig := crewTeam{
		ProjectID: project,
		OwnerID:   "owner",
		On:        true,
		Folder:    crewTeamFolder{ID: "f1", Folders: []string{"team"}},
		People: []crewTeamPerson{
			{UserID: "active-member", MacPair: "pair-active"},
			{UserID: "disabled-member", MacPair: "pair-disabled"},
		},
		Agents: map[string]crewTeamRegisteredAgent{
			"a1": {ID: "a1", OwnerID: "owner", Tab: "main", InTeam: true},
			"a2": {ID: "a2", OwnerID: "active-member", Tab: "side", InTeam: true},
		},
		Projects: []crewTeamProject{{ProjectID: "online-sub"}},
	}
	if err := writeCrewTeam(orig); err != nil {
		t.Fatal(err)
	}

	before, err := readCrewTeamReadOnlyErr(project)
	if err != nil {
		t.Fatal(err)
	}
	beforePeople := append([]crewTeamPerson(nil), before.People...)
	beforeAgentsLen := len(before.Agents)

	api := &StreamingAPI{}
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		user := "owner"
		if i%2 == 1 {
			user = "active-member"
		}
		wg.Add(1)
		go func(u string) {
			defer wg.Done()
			for j := 0; j < 5; j++ {
				req := httptest.NewRequest(http.MethodGet, "/api/crew-teams/"+project, nil)
				req = mux.SetURLVars(req, map[string]string{"project": project})
				req = req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: u, Username: u}))
				rec := httptest.NewRecorder()
				api.handleCrewTeam(rec, req)
				if rec.Code != http.StatusOK {
					t.Errorf("GET /api/crew-teams/%s as %s failed: %d %s", project, u, rec.Code, rec.Body.String())
					return
				}
				var got crewTeam
				if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
					t.Errorf("decode failed: %v", err)
					return
				}
				if len(got.People) != 1 || got.People[0].UserID != "active-member" {
					t.Errorf("expected disabled member filtered from response, got %+v", got.People)
					return
				}
				if u == "owner" && got.People[0].MacPair != "" {
					t.Errorf("expected other person's MacPair redacted, got %q", got.People[0].MacPair)
					return
				}
				if u == "active-member" && got.People[0].MacPair != "pair-active" {
					t.Errorf("expected own MacPair preserved, got %q", got.People[0].MacPair)
					return
				}
			}
		}(user)
	}
	wg.Wait()

	after, err := readCrewTeamReadOnlyErr(project)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(after.People, beforePeople) {
		t.Fatalf("shared read-only People slice was mutated!\nbefore=%+v\nafter =%+v", beforePeople, after.People)
	}
	if len(after.Agents) != beforeAgentsLen {
		t.Fatalf("shared read-only Agents map was mutated: before=%d after=%d", beforeAgentsLen, len(after.Agents))
	}
}
