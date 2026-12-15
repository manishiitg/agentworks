package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
)

func TestProjectManagerListChats(t *testing.T) {
	f := newMultiUserFixture(t, sharedIdentityLayout())
	f.WithSharing(true)
	registry := agentprofiles.NewRegistry()
	crew := f.Crew
	crew.UIPanels.Schedules = true
	for _, profile := range []agentprofiles.Profile{f.Code, crew} {
		if err := registry.RegisterProfile(profile); err != nil {
			t.Fatal(err)
		}
	}
	f.API.agentProfiles = registry
	f.API.projectActions = NewProjectActionDispatcher(f.API, registry)

	// Private owned project (no role="agentworks", no co-owners, Users, or Team).
	priv := f.Layout.CrewPhysical(fixtureUserA, "private-folder")
	f.put(priv+"/product.json", `{"schema_version":1,"product":"work","id":"private-crew","title":"Private Owned","session_id":"work:project:private-crew","owner_id":"`+fixtureUserA+`"}`)
	f.put(priv+"/workflow.json", `{"schema_version":1,"id":"private-crew","label":"Private Owned","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "private-folder", OwnerID: fixtureUserA, ProjectID: "private-crew", Shared: false}); err != nil {
		t.Fatal(err)
	}

	// Second private owned project.
	beta := f.Layout.CrewPhysical(fixtureUserA, "beta-folder")
	f.put(beta+"/product.json", `{"schema_version":1,"product":"work","id":"beta-crew","title":"Beta Owned","session_id":"work:project:beta-crew","owner_id":"`+fixtureUserA+`"}`)
	f.put(beta+"/workflow.json", `{"schema_version":1,"id":"beta-crew","label":"Beta Owned","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "beta-folder", OwnerID: fixtureUserA, ProjectID: "beta-crew", Shared: false}); err != nil {
		t.Fatal(err)
	}

	// Owned project shared with a co-owner (fixtureUserB) — must be refused as caller with project_shared,
	// and must refuse fixtureUserB with not_owner.
	coowned := f.Layout.CrewPhysical(fixtureUserA, "coowned-folder")
	f.put(coowned+"/product.json", `{"schema_version":1,"product":"work","id":"coowned-crew","title":"Co-Owned Project","session_id":"work:project:coowned-crew","owner_id":"`+fixtureUserA+`"}`)
	f.put(coowned+"/workflow.json", `{"schema_version":1,"id":"coowned-crew","label":"Co-Owned Project","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product:   "work",
		Folder:    "coowned-folder",
		OwnerID:   fixtureUserA,
		ProjectID: "coowned-crew",
		Shared:    true,
		CoOwners:  []string{fixtureUserB},
	}); err != nil {
		t.Fatal(err)
	}

	// Owned project shared with a User (fixtureUserB) — must be refused as caller with project_shared.
	usersProj := f.Layout.CrewPhysical(fixtureUserA, "users-folder")
	f.put(usersProj+"/product.json", `{"schema_version":1,"product":"work","id":"users-crew","title":"Users Project","session_id":"work:project:users-crew","owner_id":"`+fixtureUserA+`"}`)
	f.put(usersProj+"/workflow.json", `{"schema_version":1,"id":"users-crew","label":"Users Project","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product:   "work",
		Folder:    "users-folder",
		OwnerID:   fixtureUserA,
		ProjectID: "users-crew",
		Shared:    true,
		Users:     []string{fixtureUserB},
	}); err != nil {
		t.Fatal(err)
	}

	// Owned project with a shared chat/agent — must be refused as caller with project_shared.
	chatShared := f.Layout.CrewPhysical(fixtureUserA, "chatshared-folder")
	f.put(chatShared+"/product.json", `{"schema_version":1,"product":"work","id":"chatshared-crew","title":"Chat Shared Project","session_id":"work:project:chatshared-crew","owner_id":"`+fixtureUserA+`"}`)
	f.put(chatShared+"/workflow.json", `{"schema_version":1,"id":"chatshared-crew","label":"Chat Shared Project","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product:      "work",
		Folder:       "chatshared-folder",
		OwnerID:      fixtureUserA,
		ProjectID:    "chatshared-crew",
		Shared:       true,
		SharedAgents: []string{"chatshared-crew:chat:shared-1"},
	}); err != nil {
		t.Fatal(err)
	}

	// Shared project owned by fixtureUserB and shared with fixtureUserA (must NEVER be included).
	sharedFromB := f.Layout.CrewPhysical(fixtureUserB, "shared-folder")
	f.put(sharedFromB+"/product.json", `{"schema_version":1,"product":"work","id":"shared-crew","title":"Shared From B","session_id":"work:project:shared-crew","owner_id":"`+fixtureUserB+`"}`)
	f.put(sharedFromB+"/workflow.json", `{"schema_version":1,"id":"shared-crew","label":"Shared From B","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "shared-folder", OwnerID: fixtureUserB, ProjectID: "shared-crew", Shared: true}); err != nil {
		t.Fatal(err)
	}
	shareCrewUsersForTest(t, sharedFromB, fixtureUserA)

	call := func(userID string, args map[string]any) (int, map[string]any) {
		req := httptest.NewRequest(http.MethodPost, "/api/external/call", nil)
		req = req.WithContext(f.Ctx(userID))
		rec := httptest.NewRecorder()
		f.API.externalCrewChatsCall(rec, req, args)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	// Open a named agent tab inside Beta Owned so we verify chat metadata (title, activity, etc.).
	if code, out := call(fixtureUserA, map[string]any{"crew_id": "beta-crew", "action": "side_open", "name": "Ops Helper"}); code != http.StatusOK {
		t.Fatalf("side_open in beta-crew failed: code=%d out=%v", code, out)
	}

	// 1. Private owned project lists ONLY fixtureUserA's owned projects; shared-crew (owned by B) is excluded.
	code, out := call(fixtureUserA, map[string]any{"crew_id": "private-crew", "action": "list", "all_projects": true})
	if code != http.StatusOK {
		t.Fatalf("private all_projects list failed: code=%d out=%v", code, out)
	}
	if _, leaked := out["provider_connections"]; leaked {
		t.Fatalf("cross-project list must return metadata only, found provider_connections: %v", out)
	}
	if _, leaked := out["earlier"]; leaked {
		t.Fatalf("cross-project list must return metadata only, found earlier history: %v", out)
	}
	rawProjects, _ := out["projects"].([]any)
	foundIDs := map[string]map[string]any{}
	for _, entry := range rawProjects {
		m, _ := entry.(map[string]any)
		id, _ := m["project_id"].(string)
		foundIDs[id] = m
	}
	if _, ok := foundIDs["private-crew"]; !ok {
		t.Fatalf("expected private-crew in owned projects list, got %v", foundIDs)
	}
	if _, ok := foundIDs["beta-crew"]; !ok {
		t.Fatalf("expected beta-crew in owned projects list, got %v", foundIDs)
	}
	if _, leaked := foundIDs["shared-crew"]; leaked {
		t.Fatalf("other owner's shared project shared-crew must be excluded, got %v", foundIDs)
	}
	betaChats, _ := foundIDs["beta-crew"]["chats"].([]any)
	sawOps := false
	for _, item := range betaChats {
		cm, _ := item.(map[string]any)
		if cm["title"] == "Ops Helper" {
			sawOps = true
			if cm["activity"] != "idle" {
				t.Fatalf("expected activity=idle for Ops Helper, got %v", cm["activity"])
			}
			if _, hasMessages := cm["messages"]; hasMessages {
				t.Fatalf("chat metadata must not include chat text/messages: %v", cm)
			}
		}
	}
	if !sawOps {
		t.Fatalf("expected Ops Helper chat metadata in beta-crew, got %v", betaChats)
	}

	// 2. Private owned project targeting another owner's shared project explicitly is refused with 403 not_owner.
	if code, out := call(fixtureUserA, map[string]any{"crew_id": "private-crew", "action": "list", "project_id": "shared-crew"}); code != http.StatusForbidden {
		t.Fatalf("expected 403 for shared project_id, got %d out=%v", code, out)
	}

	// 3. Private owned project targeting a single owned project returns only that project.
	code, single := call(fixtureUserA, map[string]any{"crew_id": "private-crew", "action": "list", "project_id": "beta-crew"})
	if code != http.StatusOK {
		t.Fatalf("single owned project_id failed: code=%d out=%v", code, single)
	}
	if singleProjs, _ := single["projects"].([]any); len(singleProjs) != 1 {
		t.Fatalf("expected 1 project for project_id=beta-crew, got %v", single)
	}

	// 4. Owned projects shared with co-owners, Users, or chat shares are refused with 403 project_shared.
	for _, sharedCaller := range []string{"coowned-crew", "users-crew", "chatshared-crew"} {
		if code, out := call(fixtureUserA, map[string]any{"crew_id": sharedCaller, "action": "list", "all_projects": true}); code != http.StatusForbidden {
			t.Fatalf("shared caller %s all_projects must be refused with 403, got %d out=%v", sharedCaller, code, out)
		}
		if code, out := call(fixtureUserA, map[string]any{"crew_id": sharedCaller, "action": "list", "project_id": "beta-crew"}); code != http.StatusForbidden {
			t.Fatalf("shared caller %s project_id must be refused with 403, got %d out=%v", sharedCaller, code, out)
		}
	}

	// 5. Shared caller project without all_projects/project_id keeps working normally as today.
	if code, out := call(fixtureUserA, map[string]any{"crew_id": "coowned-crew", "action": "list"}); code != http.StatusOK || out["chats"] == nil {
		t.Fatalf("normal list on shared caller project should still succeed, got %d out=%v", code, out)
	}

	// 6. Co-owner (fixtureUserB) calling all_projects on coowned-crew is refused with 403 not_owner.
	if code, out := call(fixtureUserB, map[string]any{"crew_id": "coowned-crew", "action": "list", "all_projects": true}); code != http.StatusForbidden {
		t.Fatalf("co-owner all_projects must be refused with 403, got %d out=%v", code, out)
	}
}
