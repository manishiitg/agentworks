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

	// Home project (role="agentworks", owned by fixtureUserA).
	home := f.Layout.CrewPhysical(fixtureUserA, "home-folder")
	f.put(home+"/product.json", `{"schema_version":1,"product":"work","role":"agentworks","id":"home-crew","title":"AgentWorks Home","session_id":"work:project:home-crew","owner_id":"`+fixtureUserA+`"}`)
	f.put(home+"/workflow.json", `{"schema_version":1,"id":"home-crew","label":"AgentWorks Home","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "home-folder", OwnerID: fixtureUserA, ProjectID: "home-crew", Shared: true}); err != nil {
		t.Fatal(err)
	}
	shareCrewBotForTest(t, home, fixtureUserB)

	// Second owned project (normal project, no role="agentworks", owned by fixtureUserA).
	beta := f.Layout.CrewPhysical(fixtureUserA, "beta-folder")
	f.put(beta+"/product.json", `{"schema_version":1,"product":"work","id":"beta-crew","title":"Beta Owned","session_id":"work:project:beta-crew","owner_id":"`+fixtureUserA+`"}`)
	f.put(beta+"/workflow.json", `{"schema_version":1,"id":"beta-crew","label":"Beta Owned","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "beta-folder", OwnerID: fixtureUserA, ProjectID: "beta-crew", Shared: false}); err != nil {
		t.Fatal(err)
	}

	// Shared project owned by fixtureUserB and shared with fixtureUserA (must NEVER be included).
	shared := f.Layout.CrewPhysical(fixtureUserB, "shared-folder")
	f.put(shared+"/product.json", `{"schema_version":1,"product":"work","id":"shared-crew","title":"Shared From B","session_id":"work:project:shared-crew","owner_id":"`+fixtureUserB+`"}`)
	f.put(shared+"/workflow.json", `{"schema_version":1,"id":"shared-crew","label":"Shared From B","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "shared-folder", OwnerID: fixtureUserB, ProjectID: "shared-crew", Shared: true}); err != nil {
		t.Fatal(err)
	}
	shareCrewBotForTest(t, shared, fixtureUserA)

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

	// 1. Home project lists ONLY fixtureUserA's owned projects; shared-crew is excluded.
	code, out := call(fixtureUserA, map[string]any{"crew_id": "home-crew", "action": "list", "all_projects": true})
	if code != http.StatusOK {
		t.Fatalf("home all_projects list failed: code=%d out=%v", code, out)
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
	if _, ok := foundIDs["home-crew"]; !ok {
		t.Fatalf("expected home-crew in owned projects list, got %v", foundIDs)
	}
	if _, ok := foundIDs["beta-crew"]; !ok {
		t.Fatalf("expected beta-crew in owned projects list, got %v", foundIDs)
	}
	if _, leaked := foundIDs["shared-crew"]; leaked {
		t.Fatalf("shared project shared-crew must be excluded, got %v", foundIDs)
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

	// 2. Home project targeting a shared project explicitly is refused with 403 not_owner.
	if code, out := call(fixtureUserA, map[string]any{"crew_id": "home-crew", "action": "list", "project_id": "shared-crew"}); code != http.StatusForbidden {
		t.Fatalf("expected 403 for shared project_id, got %d out=%v", code, out)
	}

	// 3. Home project targeting a single owned project returns only that project.
	code, single := call(fixtureUserA, map[string]any{"crew_id": "home-crew", "action": "list", "project_id": "beta-crew"})
	if code != http.StatusOK {
		t.Fatalf("single owned project_id failed: code=%d out=%v", code, single)
	}
	if singleProjs, _ := single["projects"].([]any); len(singleProjs) != 1 {
		t.Fatalf("expected 1 project for project_id=beta-crew, got %v", single)
	}

	// 4. Non-home project is refused for all_projects=true and project_id=...
	if code, out := call(fixtureUserA, map[string]any{"crew_id": "beta-crew", "action": "list", "all_projects": true}); code != http.StatusForbidden {
		t.Fatalf("non-home project all_projects must be refused with 403, got %d out=%v", code, out)
	}
	if code, out := call(fixtureUserA, map[string]any{"crew_id": "beta-crew", "action": "list", "project_id": "home-crew"}); code != http.StatusForbidden {
		t.Fatalf("non-home project project_id must be refused with 403, got %d out=%v", code, out)
	}

	// 5. Non-home project without all_projects/project_id keeps working normally as today.
	if code, out := call(fixtureUserA, map[string]any{"crew_id": "beta-crew", "action": "list"}); code != http.StatusOK || out["chats"] == nil {
		t.Fatalf("normal list on non-home project should still succeed, got %d out=%v", code, out)
	}

	// 6. Non-owner calling all_projects on someone else's shared home project is refused with 403 not_owner.
	if code, out := call(fixtureUserB, map[string]any{"crew_id": "home-crew", "action": "list", "all_projects": true}); code != http.StatusForbidden {
		t.Fatalf("non-owner all_projects on shared home project must be refused with 403, got %d out=%v", code, out)
	}
}
