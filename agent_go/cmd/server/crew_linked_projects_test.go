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

func TestCrewLinkedProjectsSpecificAgents(t *testing.T) {
	f := newMultiUserFixture(t, sharedIdentityLayout())
	f.WithSharing(true)

	alpha := f.Layout.CrewPhysical(fixtureUserA, fixtureCrewFolder)
	beta := f.Layout.CrewPhysical(fixtureUserA, "beta-folder")
	f.put(beta+"/product.json", `{"schema_version":1,"product":"work","id":"beta-crew","title":"Beta","session_id":"work:project:beta-crew","owner_id":"`+fixtureUserA+`"}`)
	f.put(beta+"/workflow.json", `{"schema_version":1,"id":"beta-crew","label":"Beta","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "beta-folder", OwnerID: fixtureUserA, ProjectID: "beta-crew", Shared: false}); err != nil {
		t.Fatal(err)
	}

	// Register two distinct agents inside Alpha.
	agentMessageMu.Lock()
	store, err := readAgentMessageStore(t.Context())
	if err == nil {
		store.Agents = append(store.Agents,
			namedMessageAgent{ID: "alpha-one", UserID: fixtureUserA, Name: "alpha-writer", CreatedAt: time.Now().UTC(),
				Attachment: &namedAgentAttachment{ID: "attach-a1", Provider: "agentworks", RuntimeInfo: &agentRuntimeInfo{CrewID: fixtureCrewID}}},
			namedMessageAgent{ID: "alpha-two", UserID: fixtureUserA, Name: "alpha-billing", CreatedAt: time.Now().UTC(),
				Attachment: &namedAgentAttachment{ID: "attach-a2", Provider: "agentworks", RuntimeInfo: &agentRuntimeInfo{CrewID: fixtureCrewID}}},
		)
		err = saveAgentMessageStore(t.Context(), store)
	}
	agentMessageMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}

	ctxA := f.Ctx(fixtureUserA)
	// Link only alpha-one from Alpha into Beta.
	item, already, err := saveLinkedProjectWithAgents(ctxA, fixtureUserA, beta, alpha, []string{"alpha-one"}, false)
	if err != nil || already || item.AgentMode != "specific" || len(item.SelectedAgents) != 1 {
		t.Fatalf("saveLinkedProjectWithAgents specific failed: item=%+v already=%v err=%v", item, already, err)
	}

	reach, err := crewReachFrom(ctxA, beta)
	if err != nil || reach == nil {
		t.Fatalf("crewReachFrom: %v", err)
	}
	if !reach.allowsTarget(ctxA, fixtureUserA, triggerTarget{NamedAgentID: "alpha-one"}, "") {
		t.Fatal("selected agent alpha-one should be reachable from Beta")
	}
	if reach.allowsTarget(ctxA, fixtureUserA, triggerTarget{NamedAgentID: "alpha-two"}, "") {
		t.Fatal("unselected sibling agent alpha-two must NOT be reachable from Beta")
	}

	// Directory from Beta lists alpha-writer but hides alpha-billing.
	dir, err := listAgentDirectory(withDirectoryThisCrew(ctxA, beta), f.Claims(fixtureUserA), f.API)
	if err != nil {
		t.Fatalf("listAgentDirectory: %v", err)
	}
	sawOne, sawTwo := false, false
	for _, row := range dir["agents"].([]map[string]interface{}) {
		switch stringField(row["agent_id"]) {
		case "alpha-one":
			sawOne = true
		case "alpha-two":
			sawTwo = true
		}
	}
	if !sawOne || sawTwo {
		t.Fatalf("scoped directory mismatch: sawOne=%v sawTwo=%v", sawOne, sawTwo)
	}

	// Merge alpha-two into the existing specific link.
	item, already, err = saveLinkedProjectWithAgents(ctxA, fixtureUserA, beta, alpha, []string{"alpha-two"}, true)
	if err != nil || !already || item.AgentMode != "specific" || len(item.SelectedAgents) != 2 {
		t.Fatalf("merge_agents failed: item=%+v already=%v err=%v", item, already, err)
	}
	reach, _ = crewReachFrom(ctxA, beta)
	if !reach.allowsTarget(ctxA, fixtureUserA, triggerTarget{NamedAgentID: "alpha-two"}, "") {
		t.Fatal("merged agent alpha-two should now be reachable")
	}

	// Switching to all agents clears linked_project_agents.
	item, _, err = saveLinkedProjectWithAgents(ctxA, fixtureUserA, beta, alpha, nil, false)
	if err != nil || item.AgentMode != "all" || len(item.SelectedAgents) != 0 {
		t.Fatalf("switch to all agents failed: item=%+v err=%v", item, err)
	}
	configs, err := readSavedLinkedProjectConfigs(ctxA, beta)
	if err != nil || len(configs) != 1 || len(configs[0].Agents) != 0 {
		t.Fatalf("expected all-agents config after switch, got %+v err=%v", configs, err)
	}
}

func TestCrewLinkedProjectsOptionalLinkBack(t *testing.T) {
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
	delta := f.Layout.CrewPhysical(fixtureUserB, "delta-folder")

	f.put(beta+"/product.json", `{"schema_version":1,"product":"work","id":"beta-crew","title":"Beta","session_id":"work:project:beta-crew","owner_id":"`+fixtureUserA+`"}`)
	f.put(beta+"/workflow.json", `{"schema_version":1,"id":"beta-crew","label":"Beta","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "beta-folder", OwnerID: fixtureUserA, ProjectID: "beta-crew", Shared: false}); err != nil {
		t.Fatal(err)
	}

	// Delta is owned by UserB and shared with UserA (non-owner): UserA can link Beta -> Delta,
	// but cannot link Delta -> Beta.
	f.put(delta+"/product.json", `{"schema_version":1,"product":"work","id":"delta-crew","title":"Delta","session_id":"work:project:delta-crew","owner_id":"`+fixtureUserB+`"}`)
	f.put(delta+"/workflow.json", `{"schema_version":1,"id":"delta-crew","label":"Delta","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "delta-folder", OwnerID: fixtureUserB, ProjectID: "delta-crew", Shared: true}); err != nil {
		t.Fatal(err)
	}
	shareCrewBotForTest(t, delta, fixtureUserA)

	router := mux.NewRouter()
	router.HandleFunc("/api/crews/{project}/linked-projects", f.API.handleCrewLinkedProjects).Methods("GET", "POST", "DELETE")

	do := func(project, method, userID, rawBody string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/crews/"+project+"/linked-projects", bytes.NewBufferString(rawBody))
		req = req.WithContext(f.Ctx(userID))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// Initial GET from Beta: Alpha has can_link_back=true, linked_back=false; Delta has can_link_back=false.
	getRec := do("beta-crew", http.MethodGet, fixtureUserA, "")
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET beta status=%d body=%s", getRec.Code, getRec.Body.String())
	}
	var resp crewLinkedProjectsResponse
	if err := json.Unmarshal(getRec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode GET: %v", err)
	}
	availByID := map[string]crewLinkedProjectItem{}
	for _, item := range resp.AvailableProjects {
		availByID[item.ID] = item
	}
	if !availByID[fixtureCrewID].CanLinkBack || availByID[fixtureCrewID].LinkedBack {
		t.Fatalf("expected Alpha can_link_back=true linked_back=false, got %+v", availByID[fixtureCrewID])
	}
	if availByID["delta-crew"].CanLinkBack || availByID["delta-crew"].LinkedBack {
		t.Fatalf("expected Delta can_link_back=false linked_back=false, got %+v", availByID["delta-crew"])
	}

	// Non-owner link_back on Delta is refused with 403 and does NOT mutate Beta's linked_projects.
	refused := do("beta-crew", http.MethodPost, fixtureUserA, `{"workspace_path":"`+delta+`","link_back":true}`)
	if refused.Code != http.StatusForbidden {
		t.Fatalf("link_back on non-owned target status=%d want 403 body=%s", refused.Code, refused.Body.String())
	}
	if saved, err := readSavedLinkedProjects(f.Ctx(fixtureUserA), beta); err != nil || len(saved) != 0 {
		t.Fatalf("refused link_back must not mutate source links, got %v err=%v", saved, err)
	}

	// Owner POST Beta -> Alpha with link_back=true saves both directions.
	postRec := do("beta-crew", http.MethodPost, fixtureUserA, `{"workspace_path":"`+alpha+`","agents":["alpha-one"],"link_back":true}`)
	if postRec.Code != http.StatusOK {
		t.Fatalf("POST link_back status=%d body=%s", postRec.Code, postRec.Body.String())
	}
	if err := json.Unmarshal(postRec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode POST: %v", err)
	}
	if len(resp.LinkedProjects) != 1 || resp.LinkedProjects[0].ID != fixtureCrewID || !resp.LinkedProjects[0].LinkedBack || !resp.LinkedProjects[0].CanLinkBack {
		t.Fatalf("expected Alpha linked with linked_back=true, got %+v", resp.LinkedProjects)
	}

	// Alpha now also lists Beta as linked with linked_back=true.
	alphaGet := do(fixtureCrewID, http.MethodGet, fixtureUserA, "")
	if alphaGet.Code != http.StatusOK {
		t.Fatalf("GET alpha status=%d body=%s", alphaGet.Code, alphaGet.Body.String())
	}
	var alphaResp crewLinkedProjectsResponse
	if err := json.Unmarshal(alphaGet.Body.Bytes(), &alphaResp); err != nil {
		t.Fatalf("decode alpha GET: %v", err)
	}
	if len(alphaResp.LinkedProjects) != 1 || alphaResp.LinkedProjects[0].ID != "beta-crew" || !alphaResp.LinkedProjects[0].LinkedBack {
		t.Fatalf("expected Alpha -> Beta linked_back=true, got %+v", alphaResp.LinkedProjects)
	}

	// Removing Beta -> Alpha stays one-way: Alpha -> Beta remains intact.
	delRec := do("beta-crew", http.MethodDelete, fixtureUserA, `{"workspace_path":"`+alpha+`"}`)
	if delRec.Code != http.StatusOK {
		t.Fatalf("DELETE beta->alpha status=%d body=%s", delRec.Code, delRec.Body.String())
	}
	if alphaLinks, err := readSavedLinkedProjects(f.Ctx(fixtureUserA), alpha); err != nil || len(alphaLinks) != 1 {
		t.Fatalf("one-way DELETE must keep Alpha -> Beta, got %v err=%v", alphaLinks, err)
	}

	// If Alpha narrows its link to Beta to a specific agent, re-linking Beta -> Alpha with link_back=true
	// must preserve Alpha's existing specific-agent allowlist.
	if _, _, err := saveLinkedProjectWithAgents(f.Ctx(fixtureUserA), fixtureUserA, alpha, beta, []string{"beta-only"}, false); err != nil {
		t.Fatalf("narrow alpha->beta failed: %v", err)
	}
	relink := do("beta-crew", http.MethodPost, fixtureUserA, `{"workspace_path":"`+alpha+`","link_back":true}`)
	if relink.Code != http.StatusOK {
		t.Fatalf("relink status=%d body=%s", relink.Code, relink.Body.String())
	}
	alphaConfigs, err := readSavedLinkedProjectConfigs(f.Ctx(fixtureUserA), alpha)
	if err != nil || len(alphaConfigs) != 1 || len(alphaConfigs[0].Agents) != 1 || alphaConfigs[0].Agents[0] != "beta-only" {
		t.Fatalf("expected link_back to preserve Alpha's existing specific agents, got %+v err=%v", alphaConfigs, err)
	}
}
