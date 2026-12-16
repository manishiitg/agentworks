package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestAdmitTurnAgentRefsEnforcesLiveReach(t *testing.T) {
	f := newMultiUserFixture(t, sharedIdentityLayout())
	f.WithSharing(true)

	alpha := f.Layout.CrewPhysical(fixtureUserA, fixtureCrewFolder)
	beta := f.Layout.CrewPhysical(fixtureUserA, "beta-folder")
	gamma := f.Layout.CrewPhysical(fixtureUserB, "gamma-folder")

	f.put(beta+"/product.json", `{"schema_version":1,"product":"work","id":"beta-crew","title":"Beta","session_id":"work:project:beta-crew","owner_id":"`+fixtureUserA+`"}`)
	f.put(beta+"/workflow.json", `{"schema_version":1,"id":"beta-crew","label":"Beta","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "beta-folder", OwnerID: fixtureUserA, ProjectID: "beta-crew", Shared: false}); err != nil {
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
			namedMessageAgent{ID: "gamma-agent", UserID: fixtureUserB, Name: "gamma-helper", CreatedAt: time.Now().UTC(),
				Attachment: &namedAgentAttachment{ID: "attach-gamma", Provider: "agentworks", RuntimeInfo: &agentRuntimeInfo{CrewID: "gamma-crew"}}},
		)
		err = saveAgentMessageStore(t.Context(), store)
	}
	agentMessageMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}

	ctxA := f.Ctx(fixtureUserA)

	// 1. From Beta (unlinked): beta-helper is admitted; alpha-helper and gamma-helper are refused.
	req := &QueryRequest{
		Query:          "Ask #agent:beta-helper and #agent:alpha-helper",
		SelectedFolder: beta,
		AgentContextRefs: []agentContextRef{
			{Target: "agent:beta-helper", Label: "beta-helper"},
			{Target: "agent:alpha-helper", Label: "alpha-helper"},
			{Target: "agent:gamma-helper", Label: "gamma-helper"},
		},
	}
	f.API.admitTurnAgentRefs(ctxA, req)
	if len(req.AgentContextRefs) != 1 || req.AgentContextRefs[0].Target != "agent:beta-helper" {
		t.Fatalf("admitted refs = %+v, want only beta-helper", req.AgentContextRefs)
	}
	if !strings.Contains(req.Query, turnContextMarker) || !strings.Contains(req.Query, `target "agent:beta-helper"`) {
		t.Fatalf("query missing verified target note: %q", req.Query)
	}
	if strings.Contains(req.Query, `target "agent:alpha-helper"`) || strings.Contains(req.Query, `target "agent:gamma-helper"`) {
		t.Fatalf("out-of-reach targets leaked into turn note: %q", req.Query)
	}
	if !strings.Contains(req.Query, "2 referenced agents are not reachable") {
		t.Fatalf("query missing refusal count note: %q", req.Query)
	}

	// 2. Same turn with #crew:Alpha admitted -> alpha-helper is now reachable and admitted.
	taggedReq := &QueryRequest{
		Query:                              "Check #crew:Alpha #agent:alpha-helper",
		SelectedFolder:                     beta,
		authorizedWorkflowContextReadPaths: []string{alpha},
		AgentContextRefs: []agentContextRef{
			{Target: "agent:alpha-helper", Label: "alpha-helper"},
		},
	}
	f.API.admitTurnAgentRefs(ctxA, taggedReq)
	if len(taggedReq.AgentContextRefs) != 1 || taggedReq.AgentContextRefs[0].Target != "agent:alpha-helper" {
		t.Fatalf("tagged turn should admit alpha-helper, got %+v", taggedReq.AgentContextRefs)
	}
	if !strings.Contains(taggedReq.Query, `target "agent:alpha-helper"`) {
		t.Fatalf("tagged query missing alpha-helper target: %q", taggedReq.Query)
	}

	// 3. Saved link Beta -> Alpha admits alpha-helper without needing #crew:Alpha.
	if _, _, err := saveLinkedProject(ctxA, fixtureUserA, beta, alpha); err != nil {
		t.Fatalf("saveLinkedProject: %v", err)
	}
	linkedReq := &QueryRequest{
		Query:          "Ask #agent:alpha-helper",
		SelectedFolder: beta,
		AgentContextRefs: []agentContextRef{
			{Target: "agent:alpha-helper", Label: "alpha-helper"},
		},
	}
	f.API.admitTurnAgentRefs(ctxA, linkedReq)
	if len(linkedReq.AgentContextRefs) != 1 || linkedReq.AgentContextRefs[0].Target != "agent:alpha-helper" {
		t.Fatalf("linked project should admit alpha-helper, got %+v", linkedReq.AgentContextRefs)
	}

	// 4. Leading slash command is never modified.
	slashReq := &QueryRequest{
		Query:            "/plan #agent:beta-helper",
		SelectedFolder:   beta,
		AgentContextRefs: []agentContextRef{{Target: "agent:beta-helper", Label: "beta-helper"}},
	}
	f.API.admitTurnAgentRefs(ctxA, slashReq)
	if slashReq.Query != "/plan #agent:beta-helper" {
		t.Fatalf("slash command was modified: %q", slashReq.Query)
	}

	// 5. #7480: #person:<user_id> admits any joined Team member even with 0 shared agents,
	// instructing direct Needs-you messaging, and refuses non-members / pending invites.
	withMemoryUserDirectory(t, `{"users":[
		{"id":"`+fixtureUserA+`","username":"alice","can_create":true,"products":["work"]},
		{"id":"`+fixtureUserB+`","username":"bob","can_create":true,"products":["work"]},
		{"id":"user-invited","username":"carol","can_create":true,"products":["work"]},
		{"id":"user-outsider","username":"eve","can_create":true,"products":["work"]}
	]}`)
	teamDir, err := crewTeamDir("beta-crew")
	if err != nil {
		t.Fatalf("crewTeamDir: %v", err)
	}
	if err := os.MkdirAll(teamDir, 0o700); err != nil {
		t.Fatalf("mkdir teamDir: %v", err)
	}
	if err := writeCrewTeamFileAtomic(teamDir, crewTeam{
		RegistryVersion: 1,
		ProjectID:       "beta-crew",
		Name:            "Beta Team",
		OwnerID:         fixtureUserA,
		On:              true,
		People: []crewTeamPerson{
			{UserID: fixtureUserB, Invited: false},
			{UserID: "user-invited", Invited: true},
		},
	}); err != nil {
		t.Fatalf("writeCrewTeamFileAtomic: %v", err)
	}
	shareCrewUsersForTest(t, "Crew/beta-folder", fixtureUserB)
	logs := captureLogs(t)
	personReq := &QueryRequest{
		Query:          "Ask #person:bob, #person:carol, and #person:eve",
		SelectedFolder: beta,
		AgentContextRefs: []agentContextRef{
			{Target: "person:" + fixtureUserB, Label: "bob"},
			{Target: "person:user-invited", Label: "carol"},
			{Target: "person:user-outsider", Label: "eve"},
		},
	}
	f.API.admitTurnAgentRefs(ctxA, personReq)
	if len(personReq.AgentContextRefs) != 1 || personReq.AgentContextRefs[0].Target != "person:"+fixtureUserB {
		t.Fatalf("expected only joined Team member %s admitted, got %+v", fixtureUserB, personReq.AgentContextRefs)
	}
	if !strings.Contains(personReq.Query, `messages send target="person:`+fixtureUserB+`"`) {
		t.Fatalf("member without shared agents must instruct direct Needs-you ask, got %q", personReq.Query)
	}
	if strings.Contains(personReq.Query, "user-outsider") || strings.Contains(personReq.Query, "user-invited") {
		t.Fatalf("non-member or invited person leaked into turn note: %q", personReq.Query)
	}
	logOut := logs.String()
	if !strings.Contains(logOut, "event=admitted_person") || !strings.Contains(logOut, "agents=0") {
		t.Fatalf("expected admitted_person log with agents=0, got %q", logOut)
	}
	if !strings.Contains(logOut, "event=refused") || !strings.Contains(logOut, "reason=person_not_in_team") {
		t.Fatalf("expected refused log with reason=person_not_in_team, got %q", logOut)
	}

	// 6. #7215 follow-up: network team_agent row with owner_id is admitted for #person:<owner_id>.
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	resetDesktopAgentNetworkCacheForTest()
	defer resetDesktopAgentNetworkCacheForTest()
	if err := writeDesktopConnections(fixtureUserA, []desktopConnection{{
		ID:     "conn-company",
		Name:   "Company",
		Server: "https://hub.example.com",
		User:   UserInfo{ID: fixtureUserA},
	}}); err != nil {
		t.Fatalf("writeDesktopConnections: %v", err)
	}
	netCacheKey := strings.Join([]string{fixtureUserA, "conn-company", "https://hub.example.com", fixtureUserA}, "\x00")
	desktopAgentNetworkCache.Lock()
	desktopAgentNetworkCache.entries[netCacheKey] = desktopAgentNetworkCacheEntry{
		owner:  fixtureUserA,
		connID: "conn-company",
		rows: []map[string]interface{}{
			{
				"kind":            "team_agent",
				"id":              "network:conn-company:agent:mate/team-agent-1",
				"target":          "network:conn-company:agent:mate/team-agent-1",
				"agent_id":        "team-agent-1",
				"name":            "Mate Helper",
				"owner":           "Mate",
				"owner_id":        "u-net-mate",
				"team_project_id": "beta-crew",
				"team_name":       "Beta Team",
				"online":          true,
				"can_read_chat":   true,
			},
		},
		teamPeople: []map[string]interface{}{
			{
				"user_id":         "u-net-mate",
				"name":            "Mate",
				"team_project_id": "beta-crew",
				"team_name":       "Beta Team",
				"connection_id":   "conn-company",
			},
		},
		freshUntil: time.Now().Add(time.Minute),
		staleUntil: time.Now().Add(2 * time.Minute),
		errUntil:   time.Now().Add(3 * time.Minute),
	}
	desktopAgentNetworkCache.Unlock()
	netPersonReq := &QueryRequest{
		Query:          "Ask #person:Mate",
		SelectedFolder: beta,
		AgentContextRefs: []agentContextRef{
			{Target: "person:u-net-mate", Label: "Mate"},
		},
	}
	f.API.admitTurnAgentRefs(ctxA, netPersonReq)
	if len(netPersonReq.AgentContextRefs) != 1 || netPersonReq.AgentContextRefs[0].Target != "person:u-net-mate" {
		t.Fatalf("network team_agent with owner_id should admit person:u-net-mate, got %+v", netPersonReq.AgentContextRefs)
	}
	if !strings.Contains(netPersonReq.Query, `target "network:conn-company:agent:mate/team-agent-1"`) {
		t.Fatalf("expected network team_agent target in turn note, got: %q", netPersonReq.Query)
	}
}

func TestHandleAgentDirectoryScopesCrewOnHostedServer(t *testing.T) {
	f := newMultiUserFixture(t, sharedIdentityLayout())
	f.WithSharing(true)

	beta := f.Layout.CrewPhysical(fixtureUserA, "beta-folder")
	f.put(beta+"/product.json", `{"schema_version":1,"product":"work","id":"beta-crew","title":"Beta","session_id":"work:project:beta-crew","owner_id":"`+fixtureUserA+`"}`)
	f.put(beta+"/workflow.json", `{"schema_version":1,"id":"beta-crew","label":"Beta","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "beta-folder", OwnerID: fixtureUserA, ProjectID: "beta-crew", Shared: false}); err != nil {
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

	// Owner requesting ?crew=beta-crew gets Beta scoped (beta-helper included, unlinked alpha-helper excluded).
	req := httptest.NewRequest(http.MethodGet, "/api/agent-directory?view=message&crew=beta-crew", nil).WithContext(f.Ctx(fixtureUserA))
	rec := httptest.NewRecorder()
	f.API.handleAgentDirectory(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner GET /api/agent-directory?crew=beta-crew status = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		ThisCrew       string           `json:"this_crew"`
		ThisProjectIDs []string         `json:"this_project_ids"`
		Agents         []map[string]any `json:"agents"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.ThisCrew != "beta-crew" || len(resp.ThisProjectIDs) == 0 || resp.ThisProjectIDs[0] != "beta-crew" {
		t.Fatalf("this_crew = %q this_project_ids = %v, want beta-crew", resp.ThisCrew, resp.ThisProjectIDs)
	}
	sawBeta, sawAlpha := false, false
	for _, row := range resp.Agents {
		switch stringField(row["agent_name"]) {
		case "beta-helper":
			sawBeta = true
		case "alpha-helper":
			sawAlpha = true
		}
	}
	if !sawBeta || sawAlpha {
		t.Fatalf("hosted ?crew=beta-crew scoping mismatch: sawBeta=%v sawAlpha=%v rows=%+v", sawBeta, sawAlpha, resp.Agents)
	}

	// Non-owner without access to private Beta gets 404.
	unauthReq := httptest.NewRequest(http.MethodGet, "/api/agent-directory?view=message&crew=beta-crew", nil).WithContext(f.Ctx(fixtureUserB))
	unauthRec := httptest.NewRecorder()
	f.API.handleAgentDirectory(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusNotFound {
		t.Fatalf("unauthorized GET /api/agent-directory?crew=beta-crew status = %d, want 404", unauthRec.Code)
	}
}

func TestAdmitTurnAgentRefsProjectDrillDown(t *testing.T) {
	f := newMultiUserFixture(t, sharedIdentityLayout())
	f.WithSharing(true)

	beta := f.Layout.CrewPhysical(fixtureUserA, "beta-folder")
	f.put(beta+"/product.json", `{"schema_version":1,"product":"work","id":"beta-crew","title":"Beta","session_id":"work:project:beta-crew","owner_id":"`+fixtureUserA+`"}`)
	f.put(beta+"/workflow.json", `{"schema_version":1,"id":"beta-crew","label":"Beta","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "beta-folder", OwnerID: fixtureUserA, ProjectID: "beta-crew", Shared: false}); err != nil {
		t.Fatal(err)
	}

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
	// Drill-down pick of alpha-writer from unlinked Alpha admits ONLY alpha-writer for this turn.
	req := &QueryRequest{
		Query:          "Ask #agent:alpha-writer",
		SelectedFolder: beta,
		AgentContextRefs: []agentContextRef{
			{Target: "agent:alpha-writer", Label: "alpha-writer", ProjectID: fixtureCrewID},
		},
	}
	f.API.admitTurnAgentRefs(ctxA, req)
	if len(req.AgentContextRefs) != 1 || req.AgentContextRefs[0].Target != "agent:alpha-writer" {
		t.Fatalf("expected alpha-writer admitted via project drill-down, got %+v", req.AgentContextRefs)
	}
	if len(req.authorizedWorkflowContextReadPaths) != 0 {
		t.Fatalf("single-agent drill-down must not grant project file/DB paths, got %v", req.authorizedWorkflowContextReadPaths)
	}
	if len(req.authorizedTurnAgentTargets) == 0 {
		t.Fatal("expected authorizedTurnAgentTargets populated for project drill-down")
	}

	turnCtx := withTurnAgentReferences(ctxA, req.authorizedTurnAgentTargets)
	reach, err := crewReachFrom(turnCtx, beta)
	if err != nil {
		t.Fatalf("crewReachFrom: %v", err)
	}
	if !reach.allowsTarget(turnCtx, fixtureUserA, triggerTarget{NamedAgentID: "alpha-one"}, "") {
		t.Fatal("admitted drill-down agent alpha-one should be reachable during this turn")
	}
	if reach.allowsTarget(turnCtx, fixtureUserA, triggerTarget{NamedAgentID: "alpha-two"}, "") {
		t.Fatal("unselected sibling alpha-two in the same project must NOT be reachable")
	}

	// Another user without access to Alpha is refused even with ProjectID supplied.
	unauthReq := &QueryRequest{
		Query:          "Ask #agent:alpha-writer",
		SelectedFolder: beta,
		AgentContextRefs: []agentContextRef{
			{Target: "agent:alpha-writer", Label: "alpha-writer", ProjectID: fixtureCrewID},
		},
	}
	f.API.admitTurnAgentRefs(f.Ctx(fixtureUserB), unauthReq)
	if len(unauthReq.AgentContextRefs) != 0 || len(unauthReq.authorizedTurnAgentTargets) != 0 {
		t.Fatalf("unauthorized user must not admit drill-down agent, got refs=%+v targets=%v", unauthReq.AgentContextRefs, unauthReq.authorizedTurnAgentTargets)
	}
}

func TestUpdateLiveTurnReachRefsForRetainedCLI(t *testing.T) {
	const sid = "retained-live-turn-refs"
	api := &StreamingAPI{
		lastQueryRequests: map[string]QueryRequest{
			sid: {SelectedFolder: "Crew/sales"},
		},
	}

	// Turn 2 live delivery with #project + #agent tags updates lastQueryRequests[sid].
	turn2 := QueryRequest{
		SelectedFolder:                     "Crew/sales",
		WorkflowContextPaths:               []string{"Crew/outreach"},
		authorizedWorkflowContextReadPaths: []string{"Crew/outreach"},
		AgentContextRefs:                   []agentContextRef{{Target: "agent:outreach-main", Label: "Main", ProjectID: "outreach"}},
		authorizedTurnAgentTargets:         []string{"agent:outreach-main", "outreach-main-id"},
	}
	restore := api.updateLiveTurnReachRefs(sid, turn2)
	got := api.lastQueryRequests[sid]
	if len(got.authorizedWorkflowContextReadPaths) != 1 || got.authorizedWorkflowContextReadPaths[0] != "Crew/outreach" {
		t.Fatalf("expected live turn project reach updated, got %v", got.authorizedWorkflowContextReadPaths)
	}
	if len(got.authorizedTurnAgentTargets) != 2 || got.authorizedTurnAgentTargets[0] != "agent:outreach-main" {
		t.Fatalf("expected live turn agent reach updated, got %v", got.authorizedTurnAgentTargets)
	}

	// If live delivery is rejected/not accepted, restore reverts to Turn 1's empty refs.
	restore()
	reverted := api.lastQueryRequests[sid]
	if len(reverted.authorizedWorkflowContextReadPaths) != 0 || len(reverted.authorizedTurnAgentTargets) != 0 {
		t.Fatalf("expected restore to revert refs, got projects=%v agents=%v", reverted.authorizedWorkflowContextReadPaths, reverted.authorizedTurnAgentTargets)
	}

	// Re-apply Turn 2 (accepted), then verify an auto-notification does NOT wipe Turn 2's refs.
	api.updateLiveTurnReachRefs(sid, turn2)
	api.updateLiveTurnReachRefs(sid, QueryRequest{SelectedFolder: "Crew/sales", IsAutoNotification: true})
	afterNotify := api.lastQueryRequests[sid]
	if len(afterNotify.authorizedTurnAgentTargets) != 2 {
		t.Fatalf("auto-notification must not clobber active turn refs, got %v", afterNotify.authorizedTurnAgentTargets)
	}

	// Turn 3 live delivery without # tags clears Turn 2's one-turn refs so they never leak.
	api.updateLiveTurnReachRefs(sid, QueryRequest{SelectedFolder: "Crew/sales"})
	turn3 := api.lastQueryRequests[sid]
	if len(turn3.authorizedWorkflowContextReadPaths) != 0 || len(turn3.authorizedTurnAgentTargets) != 0 || len(turn3.WorkflowContextPaths) != 0 || len(turn3.AgentContextRefs) != 0 {
		t.Fatalf("untagged follow-up turn must clear previous one-turn refs, got %+v", turn3)
	}

	// #6661: after a shared-agent turn finishes on a retained CLI, the owner's next
	// live-delivered turn must clear stale SharedAgentSender / reply-fence fields
	// (and restore them if live delivery is rejected).
	api.lastQueryRequests[sid] = QueryRequest{
		SelectedFolder:              "Crew/sales",
		SharedAgentSender:           "teammate@example.com",
		AgentMessageFromOtherPerson: true,
		appAgentReplyTo:             "network:conn-1:inbox-teammate",
	}
	if !desktopAppTurnRestricted(api.lastQueryRequests[sid], "owner") {
		t.Fatal("expected shared-agent turn to start restricted")
	}
	restoreOwner := api.updateLiveTurnReachRefs(sid, QueryRequest{SelectedFolder: "Crew/sales"})
	ownerTurn := api.lastQueryRequests[sid]
	if desktopAppTurnRestricted(ownerTurn, "owner") || ownerTurn.appAgentReplyTo != "" {
		t.Fatalf("owner live follow-up must clear stale shared-agent restriction, got %+v", ownerTurn)
	}
	restoreOwner()
	restoredShared := api.lastQueryRequests[sid]
	if !desktopAppTurnRestricted(restoredShared, "owner") || restoredShared.SharedAgentSender != "teammate@example.com" || restoredShared.appAgentReplyTo != "network:conn-1:inbox-teammate" {
		t.Fatalf("restore must reinstate previous shared-agent restriction if live delivery fails, got %+v", restoredShared)
	}
}


// Protects #7215 PR 4: #person:<owner_id> tags resolve strictly by stable owner_id against already-admitted
// Team agents (never display name, never own agents, never non-team agents, never unknown/private people).
func TestMatchDirectoryRowsByOwnerAndPersonTag(t *testing.T) {
	dir := map[string]interface{}{
		"agents": []map[string]interface{}{
			{"kind": "team_agent", "owner_id": "u-riya-1", "owner": "Riya", "name": "Backend", "target": "agent:riya1/backend", "can_read_chat": true, "online": true},
			{"kind": "team_agent", "owner_id": "u-riya-1", "owner": "Riya", "name": "Notes", "target": "agent:riya1/notes", "can_read_chat": false, "online": false},
			// Second teammate with identical display name must NOT merge with u-riya-1.
			{"kind": "team_agent", "owner_id": "u-riya-2", "owner": "Riya", "name": "Design", "target": "agent:riya2/design", "can_read_chat": true, "online": true},
			{"kind": "team_agent", "owner_id": "u-self", "owner": "Self", "yours": true, "name": "Mine", "target": "agent:self/mine"},
			{"kind": "hosted_agent", "owner_id": "u-riya-1", "owner": "Riya", "name": "PrivateHosted", "target": "agent:riya1/private"},
		},
	}
	rows, label := matchDirectoryRowsByOwnerID(dir, "u-riya-1")
	if label != "Riya" || len(rows) != 2 {
		t.Fatalf("expected 2 team_agent rows for u-riya-1, got label=%q len=%d", label, len(rows))
	}
	rows2, label2 := matchDirectoryRowsByOwnerID(dir, "u-riya-2")
	if label2 != "Riya" || len(rows2) != 1 || rows2[0]["target"] != "agent:riya2/design" {
		t.Fatalf("same-name teammate must resolve distinctly by ID, got label=%q rows=%+v", label2, rows2)
	}
	// Display name alone must never match as an ID.
	if rows, _ := matchDirectoryRowsByOwnerID(dir, "Riya"); len(rows) != 0 {
		t.Fatalf("display name must not match owner_id lookup, got %d", len(rows))
	}
	if rows, _ := matchDirectoryRowsByOwnerID(dir, "u-self"); len(rows) != 0 {
		t.Fatalf("own agents must not match #person: lookup, got %d", len(rows))
	}
	if rows, _ := matchDirectoryRowsByOwnerID(dir, "u-outsider"); len(rows) != 0 {
		t.Fatalf("unknown person must not match, got %d", len(rows))
	}

	// crewTeamBridgeDirectoryItemsWithLoader populates owner_id from row.PersonID even when loadTeam has no record.
	bridgeItems := crewTeamBridgeDirectoryItemsWithLoader(
		[]crewTeamReachableAgent{{
			Team:     "team-1",
			TeamName: "Core",
			ID:       "agent-1",
			Name:     "Ops",
			Address:  "agent:mate/ops",
			PersonID: "u-mate-1",
			Person:   "Mate",
			Online:   true,
		}},
		nil,
		nil,
	)
	if len(bridgeItems) != 1 || stringField(bridgeItems[0]["owner_id"]) != "u-mate-1" {
		t.Fatalf("expected owner_id from row.PersonID, got %+v", bridgeItems)
	}
}
