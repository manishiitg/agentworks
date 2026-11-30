package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
)

func TestSavedLinkedProjectsOneWayAgentsOnlyAndLiveAccess(t *testing.T) {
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

	alpha := f.Layout.CrewPhysical(fixtureUserA, fixtureCrewFolder)
	beta := f.Layout.CrewPhysical(fixtureUserA, "beta-folder")
	gamma := f.Layout.CrewPhysical(fixtureUserB, "gamma-folder")

	f.put(beta+"/product.json", `{"schema_version":1,"product":"work","id":"beta-crew","title":"Beta","session_id":"work:project:beta-crew","owner_id":"`+fixtureUserA+`"}`)
	f.put(beta+"/workflow.json", `{"schema_version":1,"id":"beta-crew","label":"Beta","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "beta-folder", OwnerID: fixtureUserA, ProjectID: "beta-crew", Shared: true}); err != nil {
		t.Fatal(err)
	}
	f.put(gamma+"/product.json", `{"schema_version":1,"product":"work","id":"gamma-crew","title":"Gamma","session_id":"work:project:gamma-crew","owner_id":"`+fixtureUserB+`"}`)
	f.put(gamma+"/workflow.json", `{"schema_version":1,"id":"gamma-crew","label":"Gamma","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "gamma-folder", OwnerID: fixtureUserB, ProjectID: "gamma-crew", Shared: false}); err != nil {
		t.Fatal(err)
	}

	agentMessageMu.Lock()
	store, err := readAgentMessageStore(t.Context())
	if err == nil {
		store.Agents = append(store.Agents,
			namedMessageAgent{ID: "alpha-agent", UserID: fixtureUserA, Name: "alpha-helper", CreatedAt: time.Now().UTC(),
				Attachment: &namedAgentAttachment{ID: "attach-alpha", Provider: "agentworks", RuntimeInfo: &agentRuntimeInfo{CrewID: fixtureCrewID}}},
			namedMessageAgent{ID: "beta-agent", UserID: fixtureUserA, Name: "beta-helper", CreatedAt: time.Now().UTC(),
				Attachment: &namedAgentAttachment{ID: "attach-beta", Provider: "agentworks", RuntimeInfo: &agentRuntimeInfo{CrewID: "beta-crew"}}},
		)
		err = saveAgentMessageStore(t.Context(), store)
	}
	agentMessageMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}

	ctxA := f.Ctx(fixtureUserA)
	const sid = "beta-link-guard-session"
	common.SetSessionFolderGuard(sid, []string{beta}, []string{beta})
	t.Cleanup(func() { common.ClearSessionShellConfig(sid) })

	// Builder gets link_project/unlink_project; Run mode gets discovery only.
	builderTools := &recordingRegistrar{}
	if err := f.API.registerWorkWorkflowReferenceTools(builderTools, fixtureUserA, sid, beta, false); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"list_accessible_workflows", "link_project", "unlink_project"} {
		if _, ok := builderTools.tools[name]; !ok {
			t.Fatalf("builder missing %s", name)
		}
	}
	runTools := &recordingRegistrar{}
	if err := f.API.registerWorkWorkflowReferenceTools(runTools, fixtureUserB, "run-sid", beta, true); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"link_project", "unlink_project"} {
		if _, ok := runTools.tools[name]; ok {
			t.Fatalf("read-only Run mode must not register %s", name)
		}
	}

	// Self-link and non-project link are refused.
	if _, err := builderTools.tools["link_project"].exec(ctxA, map[string]interface{}{"workspace_path": beta}); err == nil {
		t.Fatal("self-link must be refused")
	}
	if _, err := builderTools.tools["link_project"].exec(ctxA, map[string]interface{}{"workspace_path": "Workflow/some-wf"}); err == nil {
		t.Fatal("workflow link must be refused")
	}
	// Private project of another owner cannot be linked.
	if _, err := builderTools.tools["link_project"].exec(ctxA, map[string]interface{}{"workspace_path": gamma}); err == nil {
		t.Fatal("private other-owner project link must be refused")
	}

	// Link Beta -> Alpha through the tool.
	if _, err := builderTools.tools["link_project"].exec(ctxA, map[string]interface{}{"workspace_path": alpha}); err != nil {
		t.Fatalf("link Beta->Alpha failed: %v", err)
	}

	// Agents-only invariant: linking must NOT mount Alpha into Beta's session file guard.
	if cfg := common.GetSessionShellConfig(sid); cfg != nil {
		for _, p := range append(append([]string{}, cfg.ReadPaths...), cfg.WritePaths...) {
			if strings.Contains(p, fixtureCrewFolder) {
				t.Fatalf("saved project link must stay agents-only, but file guard contains %q", p)
			}
		}
	}

	// list_accessible_workflows reports linked=true for Alpha.
	listOut, err := builderTools.tools["list_accessible_workflows"].exec(ctxA, map[string]interface{}{})
	if err != nil {
		t.Fatalf("list_accessible_workflows: %v", err)
	}
	var listed struct {
		Crews []map[string]any `json:"crews"`
	}
	if err := json.Unmarshal([]byte(listOut), &listed); err != nil {
		t.Fatalf("decode list output: %v", err)
	}
	alphaLinked := false
	for _, c := range listed.Crews {
		if c["id"] == fixtureCrewID && c["linked"] == true {
			alphaLinked = true
		}
	}
	if !alphaLinked {
		t.Fatalf("expected Alpha marked linked=true in references_list, got: %s", listOut)
	}

	// Without any # tag, Beta now lists and reaches Alpha and Alpha's agents.
	betaTab := triggerLinkCaller{Stamp: triggerCaller{Type: triggerCallerUser, ID: fixtureUserA}, BridgeHosted: &hostedBridgeBinding{Profile: crewProfileID, Project: "beta-crew", Chat: "beta-main"}, NamedAgentID: "beta-tab", Path: beta}
	alphaAgent := triggerTarget{Kind: triggerCallerUser, NamedAgentID: "alpha-agent"}
	alphaCrew := triggerTarget{Kind: triggerCallerCrew, Path: alpha, CrewID: fixtureCrewID}
	for _, target := range []triggerTarget{alphaAgent, alphaCrew} {
		if err := requireLinkedOwnCrew(ctxA, fixtureUserA, betaTab, target); err != nil {
			t.Fatalf("saved link Beta->Alpha refused %+v: %v", target, err)
		}
	}

	// Strictly one-way: Alpha still cannot reach Beta without linking back or # tagging.
	alphaTab := triggerLinkCaller{Stamp: triggerCaller{Type: triggerCallerUser, ID: fixtureUserA}, BridgeHosted: &hostedBridgeBinding{Profile: crewProfileID, Project: fixtureCrewID, Chat: "alpha-main"}, NamedAgentID: "alpha-tab", Path: alpha}
	betaAgent := triggerTarget{Kind: triggerCallerUser, NamedAgentID: "beta-agent"}
	if err := requireLinkedOwnCrew(ctxA, fixtureUserA, alphaTab, betaAgent); err == nil {
		t.Fatal("one-way link Beta->Alpha unexpectedly granted reverse reach Alpha->Beta")
	}

	// Share Gamma with UserA via bot, link Beta->Gamma, verify reach, then revoke sharing and verify reach is immediately dropped.
	shareCrewBotForTest(t, gamma, fixtureUserA)
	if _, err := builderTools.tools["link_project"].exec(ctxA, map[string]interface{}{"workspace_path": gamma}); err != nil {
		t.Fatalf("link shared Gamma failed: %v", err)
	}
	reachWithGamma, err := crewReachFrom(ctxA, beta)
	if err != nil {
		t.Fatalf("crewReachFrom with shared Gamma: %v", err)
	}
	if !reachWithGamma.crew(gamma, "gamma-crew") {
		t.Fatal("linked shared Gamma was not in Beta's reach")
	}
	stopCrewBotForTest(t, gamma)
	reachRevoked, err := crewReachFrom(ctxA, beta)
	if err != nil {
		t.Fatalf("crewReachFrom after Gamma revoke: %v", err)
	}
	if reachRevoked.crew(gamma, "gamma-crew") {
		t.Fatal("revoked shared Gamma remained in Beta's reach")
	}

	// Unlinking Beta->Alpha immediately restores isolation.
	if _, err := builderTools.tools["unlink_project"].exec(ctxA, map[string]interface{}{"workspace_path": alpha}); err != nil {
		t.Fatalf("unlink Beta->Alpha failed: %v", err)
	}
	if err := requireLinkedOwnCrew(ctxA, fixtureUserA, betaTab, alphaAgent); err == nil {
		t.Fatal("unlinked Alpha still reachable from Beta")
	}

	// Deleting a linked Crew prunes it from linked_projects in other projects' workflow.json.
	if _, err := builderTools.tools["link_project"].exec(ctxA, map[string]interface{}{"workspace_path": alpha}); err != nil {
		t.Fatalf("re-link Beta->Alpha failed: %v", err)
	}
	pruneDeletedCrewReferences(ctxA, fixtureUserA, alpha)
	remaining, err := readSavedLinkedProjects(ctxA, beta)
	if err != nil {
		t.Fatalf("readSavedLinkedProjects after prune: %v", err)
	}
	if len(remaining) != 1 || remaining[0] != gamma {
		t.Fatalf("expected deleted Alpha pruned and unrelated Gamma kept, got %v", remaining)
	}
}

func TestCrewLinkedProjectsHTTPRoutes(t *testing.T) {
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

	alpha := f.Layout.CrewPhysical(fixtureUserA, fixtureCrewFolder)
	beta := f.Layout.CrewPhysical(fixtureUserA, "beta-folder")
	f.put(beta+"/product.json", `{"schema_version":1,"product":"work","id":"beta-crew","title":"Beta","session_id":"work:project:beta-crew","owner_id":"`+fixtureUserA+`"}`)
	f.put(beta+"/workflow.json", `{"schema_version":1,"id":"beta-crew","label":"Beta","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "beta-folder", OwnerID: fixtureUserA, ProjectID: "beta-crew", Shared: true}); err != nil {
		t.Fatal(err)
	}
	shareCrewBotForTest(t, beta, fixtureUserB)

	router := mux.NewRouter()
	router.HandleFunc("/api/crews/{project}/linked-projects", f.API.handleCrewLinkedProjects).Methods("GET", "POST", "DELETE", "OPTIONS")

	do := func(method, userID, rawBody, query string) *httptest.ResponseRecorder {
		url := "/api/crews/beta-crew/linked-projects"
		if query != "" {
			url += "?" + query
		}
		req := httptest.NewRequest(method, url, bytes.NewBufferString(rawBody))
		req = req.WithContext(f.Ctx(userID))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// Owner GET shows Alpha as available and 0 linked.
	rec := do(http.MethodGet, fixtureUserA, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("owner GET status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp crewLinkedProjectsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode GET: %v", err)
	}
	if !resp.CanEdit || len(resp.LinkedProjects) != 0 || len(resp.AvailableProjects) != 1 || resp.AvailableProjects[0].ID != fixtureCrewID {
		t.Fatalf("unexpected initial GET: %+v", resp)
	}

	// Reader GET sees can_edit=false; reader POST is refused with 403.
	readerGet := do(http.MethodGet, fixtureUserB, "", "")
	if readerGet.Code != http.StatusOK {
		t.Fatalf("reader GET status=%d body=%s", readerGet.Code, readerGet.Body.String())
	}
	var readerResp crewLinkedProjectsResponse
	if err := json.Unmarshal(readerGet.Body.Bytes(), &readerResp); err != nil {
		t.Fatalf("decode reader GET: %v", err)
	}
	if readerResp.CanEdit {
		t.Fatal("reader should have can_edit=false")
	}
	readerPost := do(http.MethodPost, fixtureUserB, `{"workspace_path":"`+alpha+`"}`, "")
	if readerPost.Code != http.StatusForbidden {
		t.Fatalf("reader POST status=%d want 403 body=%s", readerPost.Code, readerPost.Body.String())
	}

	// Owner POST links Alpha; DELETE unlinks Alpha.
	postRec := do(http.MethodPost, fixtureUserA, `{"workspace_path":"`+alpha+`"}`, "")
	if postRec.Code != http.StatusOK {
		t.Fatalf("owner POST status=%d body=%s", postRec.Code, postRec.Body.String())
	}
	if err := json.Unmarshal(postRec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode POST: %v", err)
	}
	if len(resp.LinkedProjects) != 1 || resp.LinkedProjects[0].ID != fixtureCrewID || len(resp.AvailableProjects) != 0 {
		t.Fatalf("unexpected POST response: %+v", resp)
	}

	delRec := do(http.MethodDelete, fixtureUserA, `{"workspace_path":"`+alpha+`"}`, "")
	if delRec.Code != http.StatusOK {
		t.Fatalf("owner DELETE status=%d body=%s", delRec.Code, delRec.Body.String())
	}
	if err := json.Unmarshal(delRec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode DELETE: %v", err)
	}
	if len(resp.LinkedProjects) != 0 || len(resp.AvailableProjects) != 1 {
		t.Fatalf("unexpected DELETE response: %+v", resp)
	}
}
