package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestMentionPickerScopesOrderAndExcludesUnlinked(t *testing.T) {
	f := newMultiUserFixture(t, sharedIdentityLayout())
	f.WithSharing(true)

	// Project A (fixtureCrewID, owned by fixtureUserA) is already created by newMultiUserFixture at fixtureCrewFolder.
	alphaRoot := f.Layout.CrewPhysical(fixtureUserA, fixtureCrewFolder)

	// Project B (linked to Project A, owned by fixtureUserA, NOT accessible to fixtureUserB).
	betaRoot := f.Layout.CrewPhysical(fixtureUserA, "beta-folder")
	f.put(betaRoot+"/product.json", `{"schema_version":1,"product":"work","id":"beta-crew","title":"Backend API","session_id":"work:project:beta-crew","owner_id":"`+fixtureUserA+`"}`)
	f.put(betaRoot+"/workflow.json", `{"schema_version":1,"id":"beta-crew","label":"Backend API","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "beta-folder", OwnerID: fixtureUserA, ProjectID: "beta-crew", Shared: false}); err != nil {
		t.Fatal(err)
	}

	// Project C (UNLINKED, owned by fixtureUserA).
	gammaRoot := f.Layout.CrewPhysical(fixtureUserA, "gamma-folder")
	f.put(gammaRoot+"/product.json", `{"schema_version":1,"product":"work","id":"gamma-crew","title":"Secret Gamma","session_id":"work:project:gamma-crew","owner_id":"`+fixtureUserA+`"}`)
	f.put(gammaRoot+"/workflow.json", `{"schema_version":1,"id":"gamma-crew","label":"Secret Gamma","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "gamma-folder", OwnerID: fixtureUserA, ProjectID: "gamma-crew", Shared: false}); err != nil {
		t.Fatal(err)
	}

	// Link Project A -> Project B.
	if _, _, _, err := saveLinkedProjectWithOptions(f.Ctx(fixtureUserA), fixtureUserA, alphaRoot, betaRoot, nil, false); err != nil {
		t.Fatalf("saveLinkedProjectWithOptions: %v", err)
	}

	// Register agents in Project A, Project B (Main + Worker), Project C (unlinked), and an unattached CLI.
	agentMessageMu.Lock()
	store, err := readAgentMessageStore(t.Context())
	if err == nil {
		now := time.Now().UTC()
		store.Agents = append(store.Agents,
			namedMessageAgent{ID: "a-main", UserID: fixtureUserA, Name: "storefront-main", CreatedAt: now,
				Attachment: &namedAgentAttachment{ID: "att-a-main", Provider: "agentworks", RuntimeInfo: &agentRuntimeInfo{CrewID: fixtureCrewID, TeamTab: "main"}}},
			namedMessageAgent{ID: "a-ui", UserID: fixtureUserA, Name: "checkout-ui", CreatedAt: now,
				Attachment: &namedAgentAttachment{ID: "att-a-ui", Provider: "agentworks", RuntimeInfo: &agentRuntimeInfo{CrewID: fixtureCrewID}}},
			namedMessageAgent{ID: "b-worker", UserID: fixtureUserA, Name: "api-worker", CreatedAt: now,
				Attachment: &namedAgentAttachment{ID: "att-b-worker", Provider: "agentworks", RuntimeInfo: &agentRuntimeInfo{CrewID: "beta-crew"}}},
			namedMessageAgent{ID: "b-main", UserID: fixtureUserA, Name: "Main", CreatedAt: now,
				Attachment: &namedAgentAttachment{ID: "att-b-main", Provider: "agentworks", RuntimeInfo: &agentRuntimeInfo{CrewID: "beta-crew", TeamTab: "main"}}},
			namedMessageAgent{ID: "c-secret", UserID: fixtureUserA, Name: "gamma-agent", CreatedAt: now,
				Attachment: &namedAgentAttachment{ID: "att-c-secret", Provider: "agentworks", RuntimeInfo: &agentRuntimeInfo{CrewID: "gamma-crew"}}},
			namedMessageAgent{ID: "cli-unattached", UserID: fixtureUserA, Name: "unattached-cli", CreatedAt: now},
		)
		err = saveAgentMessageStore(t.Context(), store)
	}
	agentMessageMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}

	// Team on Project A with fixtureUserB.
	shareCrewUsersForTest(t, "Crew/"+fixtureCrewFolder, fixtureUserB)
	if err := writeCrewTeam(crewTeam{
		ProjectID: fixtureCrewID,
		Name:      "Storefront Team",
		OwnerID:   fixtureUserA,
		On:        true,
		People:    []crewTeamPerson{{UserID: fixtureUserB}},
	}); err != nil {
		t.Fatalf("saveCrewTeam alpha: %v", err)
	}

	// Team on linked Project B with fixtureUserC (must NEVER appear as a person in Project A's # picker).
	const fixtureUserC = "user-c-linked-only"
	shareCrewUsersForTest(t, "Crew/beta-folder", fixtureUserC)
	if err := writeCrewTeam(crewTeam{
		ProjectID: "beta-crew",
		Name:      "Backend Team",
		OwnerID:   fixtureUserA,
		On:        true,
		People:    []crewTeamPerson{{UserID: fixtureUserC}},
	}); err != nil {
		t.Fatalf("saveCrewTeam beta: %v", err)
	}

	// 1. Caller = User A (owner of A, B, C): gets A's own agents, A's Team member B, and linked B's agents (Main first, NO people from B, NO unlinked C, NO unattached CLI).
	req := httptest.NewRequest(http.MethodGet, "/api/agent-directory?crew="+fixtureCrewID+"&view=mention", nil).WithContext(f.Ctx(fixtureUserA))
	w := httptest.NewRecorder()
	f.API.handleAgentDirectory(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		MentionPicker mentionPickerPayload `json:"mention_picker"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	mp := resp.MentionPicker
	if len(mp.OwnAgents) != 2 {
		t.Fatalf("expected 2 own agents in Project A (excluding unattached CLI and B/C), got %+v", mp.OwnAgents)
	}
	for _, a := range mp.OwnAgents {
		if a.Name == "unattached-cli" || a.Name == "gamma-agent" || a.Name == "api-worker" {
			t.Fatalf("unexpected agent leaked into Group 1 own_agents: %+v", a)
		}
	}
	if len(mp.TeamMembers) != 1 || mp.TeamMembers[0].OwnerID != fixtureUserB {
		t.Fatalf("expected only Project A's Team member %s in Group 2, got %+v", fixtureUserB, mp.TeamMembers)
	}
	if len(mp.LinkedProjects) != 1 || mp.LinkedProjects[0].ProjectID != "beta-crew" {
		t.Fatalf("expected exactly 1 linked project group (beta-crew), got %+v", mp.LinkedProjects)
	}
	betaAgents := mp.LinkedProjects[0].Agents
	if len(betaAgents) != 2 {
		t.Fatalf("expected 2 agents in linked beta-crew group, got %+v", betaAgents)
	}
	if !betaAgents[0].IsMain {
		t.Fatalf("expected Main agent sorted first in linked project group, got %+v", betaAgents)
	}
	for _, a := range betaAgents {
		if a.Kind != "linked_agent" {
			t.Fatalf("linked project group must contain only linked_agent rows (no people), got %+v", a)
		}
	}

	// 2. Search for unlinked project C ("gamma") returns 0 rows.
	searchReq := httptest.NewRequest(http.MethodGet, "/api/agent-directory?crew="+fixtureCrewID+"&view=mention&query=gamma", nil).WithContext(f.Ctx(fixtureUserA))
	searchW := httptest.NewRecorder()
	f.API.handleAgentDirectory(searchW, searchReq)
	if searchW.Code != http.StatusOK {
		t.Fatalf("search expected 200, got %d", searchW.Code)
	}
	var searchResp struct {
		MentionPicker mentionPickerPayload `json:"mention_picker"`
	}
	if err := json.Unmarshal(searchW.Body.Bytes(), &searchResp); err != nil {
		t.Fatalf("decode search response: %v", err)
	}
	if len(searchResp.MentionPicker.OwnAgents) != 0 || len(searchResp.MentionPicker.LinkedProjects) != 0 {
		t.Fatalf("unlinked project gamma must not appear even on search, got %+v", searchResp.MentionPicker)
	}

	// 3. Viewer Access Filter: User B is in Project A's Team but has NO access to Project B -> sees 0 linked project groups.
	reqB := httptest.NewRequest(http.MethodGet, "/api/agent-directory?crew="+fixtureCrewID+"&view=mention", nil).WithContext(f.Ctx(fixtureUserB))
	wB := httptest.NewRecorder()
	f.API.handleAgentDirectory(wB, reqB)
	if wB.Code != http.StatusOK {
		t.Fatalf("viewer B expected 200, got %d: %s", wB.Code, wB.Body.String())
	}
	var respB struct {
		MentionPicker mentionPickerPayload `json:"mention_picker"`
	}
	if err := json.Unmarshal(wB.Body.Bytes(), &respB); err != nil {
		t.Fatalf("decode viewer B response: %v", err)
	}
	if len(respB.MentionPicker.LinkedProjects) != 0 {
		t.Fatalf("viewer B without access to beta-crew must see 0 linked project groups, got %+v", respB.MentionPicker.LinkedProjects)
	}
}

func TestAdmitTurnAgentRefsRefusesPersonFromLinkedProject(t *testing.T) {
	f := newMultiUserFixture(t, sharedIdentityLayout())
	f.WithSharing(true)

	alphaRoot := f.Layout.CrewPhysical(fixtureUserA, fixtureCrewFolder)

	betaRoot := f.Layout.CrewPhysical(fixtureUserA, "beta-folder")
	f.put(betaRoot+"/product.json", `{"schema_version":1,"product":"work","id":"beta-crew","title":"Beta","session_id":"work:project:beta-crew","owner_id":"`+fixtureUserA+`"}`)
	f.put(betaRoot+"/workflow.json", `{"schema_version":1,"id":"beta-crew","label":"Beta","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "beta-folder", OwnerID: fixtureUserA, ProjectID: "beta-crew", Shared: false}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := saveLinkedProjectWithOptions(f.Ctx(fixtureUserA), fixtureUserA, alphaRoot, betaRoot, nil, false); err != nil {
		t.Fatalf("link alpha->beta: %v", err)
	}

	// Team on Alpha has fixtureUserB; Team on linked Beta has linkedOnlyUser.
	const linkedOnlyUser = "linked-only-teammate"
	shareCrewUsersForTest(t, "Crew/beta-folder", linkedOnlyUser)
	shareCrewUsersForTest(t, "Crew/"+fixtureCrewFolder, fixtureUserB)
	if err := writeCrewTeam(crewTeam{ProjectID: fixtureCrewID, Name: "Alpha Team", OwnerID: fixtureUserA, On: true, People: []crewTeamPerson{{UserID: fixtureUserB}}}); err != nil {
		t.Fatal(err)
	}
	if err := writeCrewTeam(crewTeam{ProjectID: "beta-crew", Name: "Beta Team", OwnerID: fixtureUserA, On: true, People: []crewTeamPerson{{UserID: linkedOnlyUser}}}); err != nil {
		t.Fatal(err)
	}

	req := &QueryRequest{
		Query:          "Ask #person:" + linkedOnlyUser + " and #person:" + fixtureUserB,
		SelectedFolder: alphaRoot,
		AgentContextRefs: []agentContextRef{
			{Target: "person:" + linkedOnlyUser, Label: "LinkedOnly"},
			{Target: "person:" + fixtureUserB, Label: "UserB"},
		},
	}
	f.API.admitTurnAgentRefs(f.Ctx(fixtureUserA), req)
	if len(req.AgentContextRefs) != 1 || req.AgentContextRefs[0].Target != "person:"+fixtureUserB {
		t.Fatalf("expected only current project Team member %s admitted and linked-project person refused, got %+v", fixtureUserB, req.AgentContextRefs)
	}
}

func TestExternalSettingsLinkedProjectsMCP(t *testing.T) {
	f := newMultiUserFixture(t, sharedIdentityLayout())
	f.WithSharing(true)

	alphaRoot := f.Layout.CrewPhysical(fixtureUserA, fixtureCrewFolder)
	f.put(alphaRoot+"/product.json", `{"schema_version":1,"product":"work","id":"`+fixtureCrewID+`","title":"Alpha","session_id":"work:project:`+fixtureCrewID+`","owner_id":"`+fixtureUserA+`","access":{"users":[{"user_id":"`+fixtureUserB+`","role":"run"}]}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: fixtureCrewFolder, OwnerID: fixtureUserA, ProjectID: fixtureCrewID, Shared: true}); err != nil {
		t.Fatal(err)
	}

	betaRoot := f.Layout.CrewPhysical(fixtureUserA, "beta-folder")
	f.put(betaRoot+"/product.json", `{"schema_version":1,"product":"work","id":"beta-crew","title":"Beta","session_id":"work:project:beta-crew","owner_id":"`+fixtureUserA+`"}`)
	f.put(betaRoot+"/workflow.json", `{"schema_version":1,"id":"beta-crew","label":"Beta","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "beta-folder", OwnerID: fixtureUserA, ProjectID: "beta-crew", Shared: false}); err != nil {
		t.Fatal(err)
	}

	// Owner links Alpha <-> Beta via MCP settings link_project.
	w := httptest.NewRecorder()
	f.API.externalCrewSettingsCall(w, httptest.NewRequest(http.MethodPost, "/", nil).WithContext(f.Ctx(fixtureUserA)), "settings_link_project", map[string]any{
		"crew_id":           fixtureCrewID,
		"target_project_id": "beta-crew",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("link_project expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var linkedResp crewLinkedProjectsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &linkedResp); err != nil {
		t.Fatalf("decode link_project: %v", err)
	}
	if len(linkedResp.LinkedProjects) != 1 || linkedResp.LinkedProjects[0].ID != "beta-crew" {
		t.Fatalf("expected beta-crew linked, got %+v", linkedResp.LinkedProjects)
	}

	// list_linked_projects returns beta-crew.
	wList := httptest.NewRecorder()
	f.API.externalCrewSettingsCall(wList, httptest.NewRequest(http.MethodPost, "/", nil).WithContext(f.Ctx(fixtureUserA)), "settings_list_linked_projects", map[string]any{
		"crew_id": fixtureCrewID,
	})
	if wList.Code != http.StatusOK {
		t.Fatalf("list_linked_projects expected 200, got %d: %s", wList.Code, wList.Body.String())
	}

	// Non-owner User B is refused on link_project (403 forbidden when not owner/co-owner).
	wDeny := httptest.NewRecorder()
	f.API.externalCrewLinkedProjectsCall(wDeny, httptest.NewRequest(http.MethodPost, "/", nil).WithContext(f.Ctx(fixtureUserB)), "settings_link_project", map[string]any{
		"crew_id":           fixtureCrewID,
		"target_project_id": "beta-crew",
	}, fixtureCrewID, alphaRoot, false)
	if wDeny.Code != http.StatusForbidden {
		t.Fatalf("non-owner link_project expected 403, got %d: %s", wDeny.Code, wDeny.Body.String())
	}

	// Owner unlinks via unlink_project.
	wUnlink := httptest.NewRecorder()
	f.API.externalCrewSettingsCall(wUnlink, httptest.NewRequest(http.MethodPost, "/", nil).WithContext(f.Ctx(fixtureUserA)), "settings_unlink_project", map[string]any{
		"crew_id":           fixtureCrewID,
		"target_project_id": "beta-crew",
	})
	if wUnlink.Code != http.StatusOK {
		t.Fatalf("unlink_project expected 200, got %d: %s", wUnlink.Code, wUnlink.Body.String())
	}
	var unlinkedResp crewLinkedProjectsResponse
	if err := json.Unmarshal(wUnlink.Body.Bytes(), &unlinkedResp); err != nil {
		t.Fatalf("decode unlink_project: %v", err)
	}
	if len(unlinkedResp.LinkedProjects) != 0 {
		t.Fatalf("expected 0 linked projects after unlink, got %+v", unlinkedResp.LinkedProjects)
	}
}

func TestMentionPickerFooterAndSearchMissHints(t *testing.T) {
	f := newMultiUserFixture(t, sharedIdentityLayout())
	f.WithSharing(true)

	// Unlinked Project C owned by fixtureUserA (not accessible to fixtureUserB).
	gammaRoot := f.Layout.CrewPhysical(fixtureUserA, "gamma-folder")
	f.put(gammaRoot+"/product.json", `{"schema_version":1,"product":"work","id":"gamma-crew","title":"Secret Gamma","session_id":"work:project:gamma-crew","owner_id":"`+fixtureUserA+`"}`)
	f.put(gammaRoot+"/workflow.json", `{"schema_version":1,"id":"gamma-crew","label":"Secret Gamma","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "gamma-folder", OwnerID: fixtureUserA, ProjectID: "gamma-crew", Shared: false}); err != nil {
		t.Fatal(err)
	}

	// Unlinked Project D owned by fixtureUserB (accessible to fixtureUserB, NOT to fixtureUserA).
	deltaRoot := f.Layout.CrewPhysical(fixtureUserB, "delta-folder")
	f.put(deltaRoot+"/product.json", `{"schema_version":1,"product":"work","id":"delta-crew","title":"Delta Ops","session_id":"work:project:delta-crew","owner_id":"`+fixtureUserB+`"}`)
	f.put(deltaRoot+"/workflow.json", `{"schema_version":1,"id":"delta-crew","label":"Delta Ops","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "delta-folder", OwnerID: fixtureUserB, ProjectID: "delta-crew", Shared: false}); err != nil {
		t.Fatal(err)
	}

	agentMessageMu.Lock()
	store, err := readAgentMessageStore(t.Context())
	if err == nil {
		now := time.Now().UTC()
		store.Agents = append(store.Agents,
			namedMessageAgent{ID: "c-secret", UserID: fixtureUserA, Name: "gamma-agent", CreatedAt: now,
				Attachment: &namedAgentAttachment{ID: "att-c-secret", Provider: "agentworks", RuntimeInfo: &agentRuntimeInfo{CrewID: "gamma-crew"}}},
			namedMessageAgent{ID: "d-ops", UserID: fixtureUserB, Name: "delta-bot", CreatedAt: now,
				Attachment: &namedAgentAttachment{ID: "att-d-ops", Provider: "agentworks", RuntimeInfo: &agentRuntimeInfo{CrewID: "delta-crew"}}},
		)
		err = saveAgentMessageStore(t.Context(), store)
	}
	agentMessageMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}

	shareCrewUsersForTest(t, "Crew/"+fixtureCrewFolder, fixtureUserB)
	if err := writeCrewTeam(crewTeam{
		ProjectID: fixtureCrewID,
		Name:      "Alpha Team",
		OwnerID:   fixtureUserA,
		On:        true,
		People:    []crewTeamPerson{{UserID: fixtureUserB}},
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Footer hint: owner sees link action, non-owner Team member sees ask-owner hint.
	wA := httptest.NewRecorder()
	f.API.handleAgentDirectory(wA, httptest.NewRequest(http.MethodGet, "/api/agent-directory?crew="+fixtureCrewID+"&view=mention", nil).WithContext(f.Ctx(fixtureUserA)))
	var respA struct {
		MentionPicker mentionPickerPayload `json:"mention_picker"`
	}
	if err := json.Unmarshal(wA.Body.Bytes(), &respA); err != nil {
		t.Fatal(err)
	}
	if !respA.MentionPicker.CanLink || respA.MentionPicker.FooterHint != "Need an agent from another project? Link a project" {
		t.Fatalf("unexpected owner footer hint: %+v", respA.MentionPicker)
	}

	wB := httptest.NewRecorder()
	f.API.handleAgentDirectory(wB, httptest.NewRequest(http.MethodGet, "/api/agent-directory?crew="+fixtureCrewID+"&view=mention", nil).WithContext(f.Ctx(fixtureUserB)))
	var respB struct {
		MentionPicker mentionPickerPayload `json:"mention_picker"`
	}
	if err := json.Unmarshal(wB.Body.Bytes(), &respB); err != nil {
		t.Fatal(err)
	}
	if respB.MentionPicker.CanLink || respB.MentionPicker.FooterHint != "Ask the project owner to link a project" {
		t.Fatalf("unexpected non-owner footer hint: %+v", respB.MentionPicker)
	}

	// 2. Search-miss hint: owner searching "gamma" gets SearchHint with can_link=true + workspace_path.
	wSearchA := httptest.NewRecorder()
	f.API.handleAgentDirectory(wSearchA, httptest.NewRequest(http.MethodGet, "/api/agent-directory?crew="+fixtureCrewID+"&view=mention&query=gamma", nil).WithContext(f.Ctx(fixtureUserA)))
	var searchRespA struct {
		MentionPicker mentionPickerPayload `json:"mention_picker"`
	}
	if err := json.Unmarshal(wSearchA.Body.Bytes(), &searchRespA); err != nil {
		t.Fatal(err)
	}
	if searchRespA.MentionPicker.SearchHint == nil || searchRespA.MentionPicker.SearchHint.ProjectID != "gamma-crew" || !searchRespA.MentionPicker.SearchHint.CanLink || searchRespA.MentionPicker.SearchHint.WorkspacePath == "" {
		t.Fatalf("expected owner search_hint for gamma-crew with can_link=true, got %+v", searchRespA.MentionPicker.SearchHint)
	}

	// 3. Search-miss hint NEVER exposes projects the viewer cannot open: User B searching "gamma" gets nil.
	wSearchBDeny := httptest.NewRecorder()
	f.API.handleAgentDirectory(wSearchBDeny, httptest.NewRequest(http.MethodGet, "/api/agent-directory?crew="+fixtureCrewID+"&view=mention&query=gamma", nil).WithContext(f.Ctx(fixtureUserB)))
	var searchRespBDeny struct {
		MentionPicker mentionPickerPayload `json:"mention_picker"`
	}
	if err := json.Unmarshal(wSearchBDeny.Body.Bytes(), &searchRespBDeny); err != nil {
		t.Fatal(err)
	}
	if searchRespBDeny.MentionPicker.SearchHint != nil {
		t.Fatalf("must never expose inaccessible project gamma-crew to User B, got %+v", searchRespBDeny.MentionPicker.SearchHint)
	}

	// 4. Non-owner User B searching "delta" (their own accessible project) gets SearchHint with can_link=false and no workspace_path.
	wSearchB := httptest.NewRecorder()
	f.API.handleAgentDirectory(wSearchB, httptest.NewRequest(http.MethodGet, "/api/agent-directory?crew="+fixtureCrewID+"&view=mention&query=delta", nil).WithContext(f.Ctx(fixtureUserB)))
	var searchRespB struct {
		MentionPicker mentionPickerPayload `json:"mention_picker"`
	}
	if err := json.Unmarshal(wSearchB.Body.Bytes(), &searchRespB); err != nil {
		t.Fatal(err)
	}
	if searchRespB.MentionPicker.SearchHint == nil || searchRespB.MentionPicker.SearchHint.ProjectID != "delta-crew" || searchRespB.MentionPicker.SearchHint.CanLink || searchRespB.MentionPicker.SearchHint.WorkspacePath != "" {
		t.Fatalf("expected non-owner search_hint for delta-crew with can_link=false and empty workspace_path, got %+v", searchRespB.MentionPicker.SearchHint)
	}
}

// # lists only agents the viewer can message (#8179): a teammate's Team agent is
// read only and stays out, a Shared agent stays in, and each person row names
// every Team that person shares with the viewer.
func TestMentionPickerListsOnlySharedAgentsAndPersonTeams(t *testing.T) {
	f := newMultiUserFixture(t, sharedIdentityLayout())
	claims := &UserClaims{UserID: fixtureUserA}
	dir := map[string]interface{}{
		"agents": []map[string]interface{}{
			{"id": "agent:b/shared", "target": "agent:b/shared", "name": "shared-helper", "kind": "team_agent", "crew_id": fixtureCrewID, "owner_id": fixtureUserB},
			{"id": "agent:b/teamonly", "target": "agent:b/teamonly", "name": "team-only", "kind": "team_agent", "crew_id": fixtureCrewID, "owner_id": fixtureUserB, "can_message": false},
			// Real bug: untitled helper chats were registered under the project name and showed as "<project> (app-…)".
			{"id": "agent:a/app-1", "target": "agent:a/app-1", "label": "storefront (app-1)", "crew_name": "storefront", "crew_id": fixtureCrewID, "parent": "Tools review", "yours": true},
		},
		"team_people": []map[string]interface{}{
			{"user_id": fixtureUserB, "name": "Bea", "team_project_id": fixtureCrewID, "team_name": "Storefront Team"},
			{"user_id": fixtureUserB, "name": "Bea", "team_project_id": "other-crew", "team_name": "Backend Team"},
		},
	}
	mp := buildMentionPickerPayload(f.Ctx(fixtureUserA), claims, f.API, fixtureCrewID, "", "", "", dir)
	if len(mp.OwnAgents) != 1 || mp.OwnAgents[0].Name != "Tools review · helper" {
		t.Fatalf("expected an untitled helper named after its parent chat, got %+v", mp.OwnAgents)
	}
	if len(mp.TeamAgents) != 1 || mp.TeamAgents[0].Name != "shared-helper" {
		t.Fatalf("expected only the Shared agent in # team agents, got %+v", mp.TeamAgents)
	}
	if len(mp.TeamMembers) != 1 || mp.TeamMembers[0].SharedAgents != 1 {
		t.Fatalf("expected Bea with 1 shared agent, got %+v", mp.TeamMembers)
	}
	if got := mp.TeamMembers[0].Teams; len(got) != 2 || got[0] != "Storefront Team" || got[1] != "Backend Team" {
		t.Fatalf("expected Bea's shared Teams, got %v", got)
	}
}
