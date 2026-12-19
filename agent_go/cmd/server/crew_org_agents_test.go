package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
)

// #8828: Organization › Bots save gates: verified online agents (solo or Team) allow owner/builder
// maker to toggle org_shared; non-builders, Mac relay-twins, and terminal agents are refused.
func TestOrgSharedBotSaveGates(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","role":"member","products":["work"]},
		{"id":"coowner","username":"coowner","role":"member","products":["work"]},
		{"id":"member","username":"member","role":"member","products":["work"]},
		{"id":"outsider","username":"outsider","role":"member","products":["work"]}
	]}`)
	activateTestAccounts(t, "owner", "coowner", "member", "outsider")

	// Solo online project (onlineSpaceMine — zero co-owners, zero Users, zero Teams).
	const soloProj = "solo-bot-proj"
	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product: crewProfileID, Folder: soloProj, OwnerID: "owner", ProjectID: soloProj, Shared: true,
	}); err != nil {
		t.Fatal(err)
	}
	f.write(t, filepath.Join("Crew", soloProj, ".agentworks", "settings", "product.json"), `{"schema_version":1,"product":"work","id":"`+soloProj+`","title":"Solo Bot Project","session_id":"sess-solo-bot"}`)
	f.write(t, filepath.Join("Crew", soloProj, ".agentworks", "settings", "workflow.json"), `{"id":"`+soloProj+`","label":"Solo Bot Project","created_by":"owner"}`)

	// Mac relay-twin project (must be refused for org sharing).
	const macProj = "mac-bot-proj"
	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product: crewProfileID, Folder: "mac-bot-folder", OwnerID: "owner", Shared: true, ProjectID: macProj,
	}); err != nil {
		t.Fatal(err)
	}
	macCrewOnlineCopy(t, macProj)
	macDir, err := crewTeamDir(macProj)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeCrewTeamFileAtomic(macDir, crewTeam{
		RegistryVersion: 1, SharingModel: crewTeamSharingModel, ProjectID: macProj, OwnerID: "owner", On: true,
		Agents: map[string]crewTeamRegisteredAgent{
			"team-agent-mac1": {ID: "team-agent-mac1", OwnerID: "owner", Tab: "m1", ChatKey: macProj + codeChatSideMarker + "m1", Name: "Mac Helper", Place: "mac"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Team online project ("team" from fixture) with coowner + member.
	if _, err := defaultProjectOwners().AddCoOwner(crewProfileID, "test-team", "coowner"); err != nil {
		t.Fatal(err)
	}
	if _, err := defaultProjectOwners().AddUser(crewProfileID, "test-team", "member"); err != nil {
		t.Fatal(err)
	}
	resetCrewOwnerCache()

	ownerCtx := internalBotRequestContext(t.Context(), "owner")
	coownerCtx := internalBotRequestContext(t.Context(), "coowner")
	profile, err := f.api.agentProfiles.Resolve(crewProfileID, 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	makeChat := func(ctx context.Context, user, proj, rawID, name string) ProductConversationRecord {
		t.Helper()
		key := proj + codeChatSideMarker + rawID
		binding, _, err := resolveConversationBindingForUser(ctx, user, profile, key)
		if err != nil {
			t.Fatal(err)
		}
		rec, err := defaultProductConversationRegistryStore().resolveOrCreate(ctx, user, profile, binding, "")
		if err != nil {
			t.Fatal(err)
		}
		crewServerRegisterNewAgent(ctx, proj, user, key, name)
		return rec
	}

	soloChat := makeChat(ownerCtx, "owner", soloProj, "b1", "IT Helper")
	coownerChat := makeChat(coownerCtx, "coowner", "team", "b2", "Release Guide")

	postRule := func(actor, proj string, payload map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		raw, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/api/crew-teams/"+proj+"/agent-rule", bytes.NewReader(raw))
		req = mux.SetURLVars(req, map[string]string{"project": proj, "op": "agent-rule"})
		req = req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: actor, Username: actor}))
		w := httptest.NewRecorder()
		f.api.handleCrewTeamMemberAction(w, req)
		return w
	}

	// 1. Solo online project owner can enable org_shared (even though onlineSpaceMine refuses Team share).
	if w := postRule("owner", soloProj, map[string]any{"agent_key": soloChat.ConversationKey, "org_shared": true}); w.Code != http.StatusOK {
		t.Fatalf("solo online owner org_shared=true got %d: %s", w.Code, w.Body.String())
	}
	if reg, ok := crewServerProjectAgent(soloProj, "owner", soloChat.ConversationKey); !ok || !reg.OrgShared {
		t.Fatalf("expected OrgShared=true on solo online agent, got ok=%v reg=%+v", ok, reg)
	}

	// 2. Mac relay-twin project is refused with online_only_org_share (400).
	if w := postRule("owner", macProj, map[string]any{"agent_key": "team-agent-mac1", "org_shared": true}); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "online_only_org_share") {
		t.Fatalf("Mac relay-twin org_shared=true got %d: %s", w.Code, w.Body.String())
	}

	// 3. Regular User (non-builder) and outsider are refused.
	if w := postRule("member", "team", map[string]any{"agent_key": coownerChat.ConversationKey, "org_shared": true}); w.Code != http.StatusForbidden {
		t.Fatalf("regular member org_shared=true got %d: %s", w.Code, w.Body.String())
	}
	if w := postRule("outsider", soloProj, map[string]any{"agent_key": soloChat.ConversationKey, "org_shared": true}); w.Code != http.StatusForbidden {
		t.Fatalf("outsider org_shared=true got %d: %s", w.Code, w.Body.String())
	}

	// 4. Co-owner enables org_shared on their own online agent; project main owner can turn it off via /turn-off.
	if w := postRule("coowner", "team", map[string]any{"agent_key": coownerChat.ConversationKey, "org_shared": true}); w.Code != http.StatusOK {
		t.Fatalf("coowner org_shared=true got %d: %s", w.Code, w.Body.String())
	}
	coReg, _ := crewServerProjectAgent("team", "coowner", coownerChat.ConversationKey)
	turnOffReq := httptest.NewRequest(http.MethodPost, "/api/org-agents/team/"+coReg.ID+"/turn-off", nil)
	turnOffReq = mux.SetURLVars(turnOffReq, map[string]string{"project": "team", "agent": coReg.ID})
	turnOffReq = turnOffReq.WithContext(context.WithValue(turnOffReq.Context(), UserContextKey, &UserClaims{UserID: "owner", Username: "owner"}))
	turnOffW := httptest.NewRecorder()
	f.api.handleTurnOffOrgAgent(turnOffW, turnOffReq)
	if turnOffW.Code != http.StatusOK {
		t.Fatalf("main owner turn-off of co-owner org bot got %d: %s", turnOffW.Code, turnOffW.Body.String())
	}
	if reg, ok := crewServerProjectAgent("team", "coowner", coownerChat.ConversationKey); !ok || reg.OrgShared {
		t.Fatalf("expected OrgShared=false after turn-off, got ok=%v reg=%+v", ok, reg)
	}
}

// #8828: Organization › Bots live enforcement: active org member outside the project discovers and asks
// the verified online bot (including fixed Only these questions enforcement), never gains Pair/read/typing,
// and loses live + queued ask access immediately when OrgShared is turned off.
func TestOrgSharedBotAskBoundaryQuestionsOnlyAndRevocation(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","role":"member","products":["work"]},
		{"id":"orguser","username":"orguser","role":"member","products":["work"]}
	]}`)
	activateTestAccounts(t, "owner", "orguser")

	// Solo online project owned by owner; orguser has ZERO membership on this project.
	const proj = "org-help-desk"
	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product: crewProfileID, Folder: proj, OwnerID: "owner", ProjectID: proj, Shared: true,
	}); err != nil {
		t.Fatal(err)
	}
	f.write(t, filepath.Join("Crew", proj, ".agentworks", "settings", "product.json"), `{"schema_version":1,"product":"work","id":"`+proj+`","title":"Help Desk","session_id":"sess-help-desk"}`)
	f.write(t, filepath.Join("Crew", proj, ".agentworks", "settings", "workflow.json"), `{"id":"`+proj+`","label":"Help Desk","created_by":"owner"}`)
	resetCrewOwnerCache()

	ownerCtx := internalBotRequestContext(t.Context(), "owner")
	orgCtx := internalBotRequestContext(t.Context(), "orguser")
	profile, err := f.api.agentProfiles.Resolve(crewProfileID, 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	chatKey := proj + codeChatSideMarker + "help1"
	binding, _, err := resolveConversationBindingForUser(ownerCtx, "owner", profile, chatKey)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := defaultProductConversationRegistryStore().resolveOrCreate(ownerCtx, "owner", profile, binding, "")
	if err != nil {
		t.Fatal(err)
	}
	crewServerRegisterNewAgent(ownerCtx, proj, "owner", chatKey, "Policy Helper")

	// Set purpose, examples, QuestionsOnly=true, and OrgShared=true.
	if err := setCrewTeamAgentPurpose(ownerCtx, proj, "owner", chatKey, "Company policy and deploy windows"); err != nil {
		t.Fatal(err)
	}
	reg, ok := crewServerProjectAgent(proj, "owner", chatKey)
	if !ok {
		t.Fatal("expected registered agent for Policy Helper")
	}
	if err := updateCrewTeamRegisteredAgent(proj, "owner", reg.ID, func(a *crewTeamRegisteredAgent) {
		a.Examples = []string{"What is the deploy window?", "Who approves hotfixes?"}
	}); err != nil {
		t.Fatal(err)
	}
	qOnly := true
	orgOn := true
	if err := applyCrewTeamAgentRule(ownerCtx, proj, "owner", crewTeamAgentRuleChange{
		Key:           chatKey,
		QuestionsOnly: &qOnly,
		OrgShared:     &orgOn,
	}); err != nil {
		t.Fatalf("applyCrewTeamAgentRule(org_shared+questions_only) failed: %v", err)
	}

	// 1. GET /api/org-agents lists the bot for orguser (non-project member).
	listReq := httptest.NewRequest(http.MethodGet, "/api/org-agents", nil)
	listReq = listReq.WithContext(context.WithValue(listReq.Context(), UserContextKey, &UserClaims{UserID: "orguser", Username: "orguser"}))
	listW := httptest.NewRecorder()
	f.api.handleListOrgAgents(listW, listReq)
	if listW.Code != http.StatusOK {
		t.Fatalf("GET /api/org-agents got %d: %s", listW.Code, listW.Body.String())
	}
	var listResp orgSharedBotsResponse
	if err := json.Unmarshal(listW.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Bots) != 1 || listResp.Bots[0].Name != "Policy Helper" || !listResp.Bots[0].QuestionsOnly || listResp.Bots[0].Mine || listResp.Bots[0].CanManage {
		t.Fatalf("unexpected GET /api/org-agents payload: %+v", listResp)
	}
	botAddr := listResp.Bots[0].Address
	t.Setenv("AGENTWORKS_ASK_THREADS", "1")
	for viewer, status := range map[string]int{"owner": 200, "orguser": 403} {
		r := httptest.NewRequest(http.MethodGet, "/api/org-agents/test/agent/asks", nil)
		r = mux.SetURLVars(r, map[string]string{"project": proj, "agent": listResp.Bots[0].ID})
		r = r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: viewer, Username: viewer}))
		w := httptest.NewRecorder()
		f.api.handleAskThreads(w, r)
		if w.Code != status {
			t.Fatalf("asks list: %s got %d", viewer, w.Code)
		}
	}
	t.Setenv("AGENTWORKS_ASK_THREADS", "0")

	// 2. listAgentDirectory includes the org bot with scope="organization".
	dirOut, err := listAgentDirectory(orgCtx, &UserClaims{UserID: "orguser", Username: "orguser"})
	if err != nil {
		t.Fatalf("listAgentDirectory failed: %v", err)
	}
	foundDir := false
	for _, row := range dirOut["agents"].([]map[string]interface{}) {
		if row["target"] == botAddr && row["scope"] == "organization" {
			foundDir = true
		}
	}
	if !foundDir {
		t.Fatalf("org bot %s missing from listAgentDirectory for orguser", botAddr)
	}

	// 3. Live Ask + Queued Ask admitted for orguser.
	if !crewServerOrgAskAdmits(proj, "owner", chatKey, "orguser") {
		t.Fatal("crewServerOrgAskAdmits refused active org user")
	}
	if _, err := f.api.resolveBridgeMessageAgent(orgCtx, &UserClaims{UserID: "orguser", Username: "orguser"}, botAddr, ""); err != nil {
		t.Fatalf("resolveBridgeMessageAgent refused orguser for org bot: %v", err)
	}
	queuedAsk := queuedConversationTurn{
		ID: "q-org-1", UserID: "owner", SessionID: rec.SessionID,
		Request: QueryRequest{AgentProfileConversationKey: chatKey, AgentMessageFromOtherPerson: true, AskedBy: "orguser"},
		Principal: queuedConversationPrincipal{
			DeliveredMessage:        map[string]interface{}{"source": "agent_message", "sender_user_id": "orguser"},
			DeliveredMessageUser:    "owner",
			DeliveredMessageSession: rec.SessionID,
		},
	}
	if err := f.api.crewAgentMessageQueuedTurnRecheck(orgCtx, queuedAsk); err != nil {
		t.Fatalf("queued ask to org bot failed while OrgShared=true: %v", err)
	}

	// 4. Ask-only boundary: ZERO Pair, chat read, typing, or co-owner read.
	if _, ok := projectAgentForViewer(orgCtx, proj, "orguser", chatKey); ok {
		t.Fatal("orguser gained Pair read via projectAgentForViewer")
	}
	if ok, _ := projectAgentCanType(orgCtx, proj, chatKey, rec.SessionID, "owner", "orguser"); ok {
		t.Fatal("orguser gained typing via projectAgentCanType")
	}
	if admitted, _ := crewServerCoOwnerAdmits(proj, "owner", chatKey, "orguser"); admitted {
		t.Fatal("orguser gained co-owner admit")
	}
	if crewCoOwnerReadsChat(proj, "owner", "orguser", rec) {
		t.Fatal("orguser gained co-owner chat read")
	}
	loadedTeam, _ := readCrewTeam(proj)
	if crewPairViewerInScope(loadedTeam, "orguser") {
		t.Fatal("orguser leaked into crewPairViewerInScope")
	}

	// 5. Fixed questions ("Only these questions") enforced on hosted org bot target.
	hostedTarget := triggerTarget{
		Hosted:           &hostedBridgeBinding{Profile: crewProfileID, Project: proj, Chat: chatKey},
		ShareOwnerUserID: "owner",
	}
	if err := crewTeamQuestionsOnlyAdmits("orguser", hostedTarget, "What is the deploy window?"); err != nil {
		t.Fatalf("listed fixed question was refused: %v", err)
	}
	if err := crewTeamQuestionsOnlyAdmits("orguser", hostedTarget, "Tell me private project secrets"); err == nil {
		t.Fatal("free-text question bypassed Only these questions on org bot")
	}

	// 6. Immediate revocation when OrgShared is turned off.
	orgOff := false
	if err := applyCrewTeamAgentRule(ownerCtx, proj, "owner", crewTeamAgentRuleChange{Key: chatKey, OrgShared: &orgOff}); err != nil {
		t.Fatal(err)
	}
	if crewServerOrgAskAdmits(proj, "owner", chatKey, "orguser") {
		t.Fatal("orguser still admitted after OrgShared=false")
	}
	if _, err := f.api.resolveBridgeMessageAgent(orgCtx, &UserClaims{UserID: "orguser", Username: "orguser"}, botAddr, ""); err == nil {
		t.Fatal("orguser still resolved org bot address after OrgShared=false")
	}
	if err := f.api.crewAgentMessageQueuedTurnRecheck(orgCtx, queuedAsk); err == nil {
		t.Fatal("queued org ask still ran after OrgShared=false")
	}
	listW2 := httptest.NewRecorder()
	f.api.handleListOrgAgents(listW2, listReq)
	var listResp2 orgSharedBotsResponse
	_ = json.Unmarshal(listW2.Body.Bytes(), &listResp2)
	if len(listResp2.Bots) != 0 {
		t.Fatalf("expected 0 org bots after turn-off, got %+v", listResp2.Bots)
	}
}

// #8903: Scoped Organization Ask audiences (OrgAskTeams / OrgAskPeople) are gated behind unified_share,
// validate the full patch atomically before applying any change, validate exact online ownership and
// scoped Org IDs, and preserve distinct Shared / OrgShared / Pair combinations.
func TestOrgAskScopedAudiencesFlagAndValidation(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","role":"admin","products":["work"]},
		{"id":"coowner","username":"coowner","role":"member","products":["work"]},
		{"id":"member","username":"member","role":"member","products":["work"]},
		{"id":"alice","username":"alice","role":"member","products":["work"]},
		{"id":"bob","username":"bob","role":"member","products":["work"]},
		{"id":"disabled","username":"disabled","role":"member","disabled":true,"products":["work"]}
	]}`)
	activateTestAccounts(t, "owner", "coowner", "member", "alice", "bob")

	if _, err := defaultProjectOwners().AddCoOwner(crewProfileID, "test-team", "coowner"); err != nil {
		t.Fatal(err)
	}
	if _, err := defaultProjectOwners().AddUser(crewProfileID, "test-team", "member"); err != nil {
		t.Fatal(err)
	}
	// Mac relay-twin project must be refused for scoped Org Ask too.
	const macProj = "mac-scoped-proj"
	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product: crewProfileID, Folder: "mac-scoped-folder", OwnerID: "owner", Shared: true, ProjectID: macProj,
	}); err != nil {
		t.Fatal(err)
	}
	macCrewOnlineCopy(t, macProj)
	macDir, err := crewTeamDir(macProj)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeCrewTeamFileAtomic(macDir, crewTeam{
		RegistryVersion: 1, SharingModel: crewTeamSharingModel, ProjectID: macProj, OwnerID: "owner", On: true,
		Agents: map[string]crewTeamRegisteredAgent{
			"team-agent-mac-scoped": {ID: "team-agent-mac-scoped", OwnerID: "owner", Tab: "m1", ChatKey: macProj + codeChatSideMarker + "m1", Name: "Mac Helper", Place: "mac"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	resetCrewOwnerCache()

	ownerClaims := &UserClaims{UserID: "owner", Username: "owner"}
	createdTeam, refusal := f.api.companyTeamsDo(ownerClaims, "create", "", "Engineering", "")
	if refusal != nil || createdTeam.Team == nil {
		t.Fatalf("create company team failed: %+v", refusal)
	}
	engTeamID := createdTeam.Team.ID

	ownerCtx := internalBotRequestContext(t.Context(), "owner")
	profile, err := f.api.agentProfiles.Resolve(crewProfileID, 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	chatKey := "team" + codeChatSideMarker + "scoped1"
	binding, _, err := resolveConversationBindingForUser(ownerCtx, "owner", profile, chatKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := defaultProductConversationRegistryStore().resolveOrCreate(ownerCtx, "owner", profile, binding, ""); err != nil {
		t.Fatal(err)
	}
	crewServerRegisterNewAgent(ownerCtx, "team", "owner", chatKey, "Release Helper")
	if err := setCrewTeamAgentPurpose(ownerCtx, "team", "owner", chatKey, "Original purpose"); err != nil {
		t.Fatal(err)
	}
	if err := setCrewTeamAgentShare(ownerCtx, "team", "owner", chatKey, true); err != nil {
		t.Fatal(err)
	}

	postRule := func(actor, proj string, payload map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		raw, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/api/crew-teams/"+proj+"/agent-rule", bytes.NewReader(raw))
		req = mux.SetURLVars(req, map[string]string{"project": proj, "op": "agent-rule"})
		req = req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: actor, Username: actor}))
		w := httptest.NewRecorder()
		f.api.handleCrewTeamMemberAction(w, req)
		return w
	}

	// 1. Flag OFF (customer ring): scoped org_ask_teams/org_ask_people & /targets are refused (403 feature_off),
	//    while preexisting org_shared=true continues working untouched.
	t.Setenv(featureflags.RingEnv, featureflags.RingCustomer)
	if w := postRule("owner", "team", map[string]any{
		"agent_key":     chatKey,
		"purpose":       "Should not apply when flag off",
		"org_ask_teams": []string{engTeamID},
	}); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "feature_off") {
		t.Fatalf("flag off org_ask_teams got %d: %s", w.Code, w.Body.String())
	}
	if reg, _ := crewServerProjectAgent("team", "owner", chatKey); reg.Purpose != "Original purpose" {
		t.Fatalf("purpose mutated despite rejected patch: %q", reg.Purpose)
	}
	targetsReq := httptest.NewRequest(http.MethodGet, "/api/org-agents/targets", nil)
	targetsReq = targetsReq.WithContext(context.WithValue(targetsReq.Context(), UserContextKey, ownerClaims))
	targetsW := httptest.NewRecorder()
	f.api.handleOrgAgentTargets(targetsW, targetsReq)
	if targetsW.Code != http.StatusForbidden {
		t.Fatalf("flag off /api/org-agents/targets got %d: %s", targetsW.Code, targetsW.Body.String())
	}
	if w := postRule("owner", "team", map[string]any{"agent_key": chatKey, "org_shared": true}); w.Code != http.StatusOK {
		t.Fatalf("flag off org_shared=true regressed: %d %s", w.Code, w.Body.String())
	}
	if reg, _ := crewServerProjectAgent("team", "owner", chatKey); !reg.Shared || !reg.OrgShared {
		t.Fatalf("expected Shared=true AND OrgShared=true preserved, got %+v", reg)
	}

	// 2. Flag ON (test ring): full-patch atomic pre-validation refuses bad IDs without mutating purpose/share.
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	badPatches := []map[string]any{
		{"agent_key": chatKey, "purpose": "Mutated1", "share": false, "org_ask_teams": []string{"nonexistent-team"}},
		{"agent_key": chatKey, "purpose": "Mutated2", "share": false, "org_ask_people": []string{"unknown-user"}},
		{"agent_key": chatKey, "purpose": "Mutated3", "share": false, "org_ask_people": []string{"disabled"}},
		{"agent_key": chatKey, "purpose": "Mutated4", "share": false, "org_ask_people": []string{"owner"}},
	}
	for i, patch := range badPatches {
		if w := postRule("owner", "team", patch); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "invalid_org_ask_audience") {
			t.Fatalf("badPatch[%d] got %d: %s", i, w.Code, w.Body.String())
		}
		if reg, _ := crewServerProjectAgent("team", "owner", chatKey); reg.Purpose != "Original purpose" || !reg.Shared || !reg.OrgShared {
			t.Fatalf("badPatch[%d] partially mutated state: %+v", i, reg)
		}
	}

	// 3. Exact online ownership: Mac relay-twin and non-builders are refused.
	if w := postRule("owner", macProj, map[string]any{"agent_key": "team-agent-mac-scoped", "org_ask_teams": []string{engTeamID}}); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "online_only_org_share") {
		t.Fatalf("Mac relay-twin scoped org ask got %d: %s", w.Code, w.Body.String())
	}
	if w := postRule("member", "team", map[string]any{"agent_key": chatKey, "org_ask_people": []string{"alice"}}); w.Code != http.StatusForbidden {
		t.Fatalf("non-builder scoped org ask got %d: %s", w.Code, w.Body.String())
	}

	// 4. Valid scoped update preserves preexisting Shared=true and Pair, while toggling org_shared independently.
	if w := postRule("owner", "team", map[string]any{
		"agent_key":      chatKey,
		"org_shared":     false,
		"org_ask_teams":  []string{engTeamID},
		"org_ask_people": []string{"alice"},
	}); w.Code != http.StatusOK {
		t.Fatalf("valid scoped update got %d: %s", w.Code, w.Body.String())
	}
	reg, _ := crewServerProjectAgent("team", "owner", chatKey)
	if !reg.Shared || reg.OrgShared || len(reg.OrgAskTeams) != 1 || reg.OrgAskTeams[0] != engTeamID || len(reg.OrgAskPeople) != 1 || reg.OrgAskPeople[0] != "alice" {
		t.Fatalf("unexpected state after scoped save: %+v", reg)
	}
	// Updating org_ask_people alone leaves org_ask_teams and Shared intact.
	if w := postRule("owner", "team", map[string]any{"agent_key": chatKey, "org_ask_people": []string{"alice", "bob"}}); w.Code != http.StatusOK {
		t.Fatalf("org_ask_people update got %d: %s", w.Code, w.Body.String())
	}
	reg, _ = crewServerProjectAgent("team", "owner", chatKey)
	if !reg.Shared || len(reg.OrgAskTeams) != 1 || len(reg.OrgAskPeople) != 2 {
		t.Fatalf("org_ask_teams or Shared clobbered by org_ask_people update: %+v", reg)
	}

	// 5. /api/org-agents/targets returns active company teams + active non-self org people.
	targetsW2 := httptest.NewRecorder()
	f.api.handleOrgAgentTargets(targetsW2, targetsReq)
	if targetsW2.Code != http.StatusOK {
		t.Fatalf("flag on /api/org-agents/targets got %d: %s", targetsW2.Code, targetsW2.Body.String())
	}
	var targetsResp orgAgentTargetsResponse
	if err := json.Unmarshal(targetsW2.Body.Bytes(), &targetsResp); err != nil {
		t.Fatal(err)
	}
	if len(targetsResp.Teams) != 1 || targetsResp.Teams[0].TeamID != engTeamID {
		t.Fatalf("unexpected org targets teams: %+v", targetsResp.Teams)
	}
	for _, p := range targetsResp.People {
		if p.UserID == "owner" || p.UserID == "disabled" {
			t.Fatalf("targets leaked self or disabled user: %+v", p)
		}
	}

	// 6. Turn off clears org_shared, org_ask_teams, and org_ask_people while preserving Shared=true.
	turnOffReq := httptest.NewRequest(http.MethodPost, "/api/org-agents/team/"+reg.ID+"/turn-off", nil)
	turnOffReq = mux.SetURLVars(turnOffReq, map[string]string{"project": "team", "agent": reg.ID})
	turnOffReq = turnOffReq.WithContext(context.WithValue(turnOffReq.Context(), UserContextKey, ownerClaims))
	turnOffW := httptest.NewRecorder()
	f.api.handleTurnOffOrgAgent(turnOffW, turnOffReq)
	if turnOffW.Code != http.StatusOK {
		t.Fatalf("turn-off got %d: %s", turnOffW.Code, turnOffW.Body.String())
	}
	reg, _ = crewServerProjectAgent("team", "owner", chatKey)
	if !reg.Shared || reg.OrgShared || len(reg.OrgAskTeams) != 0 || len(reg.OrgAskPeople) != 0 {
		t.Fatalf("turn-off did not clear all org ask fields or touched Shared: %+v", reg)
	}
}

// #8903: Live enforcement for scoped Org Teams & People across /api/org-agents (non-manager privacy),
// listAgentDirectory (Personal MCP), mention_picker (#agent), resolveBridgeMessageAgent, queued turns,
// and immediate live revocation on Team removal or person removal, with zero project/chat grants.
func TestOrgAskScopedAudiencesLiveEnforcementDiscoveryAndNonManagerPrivacy(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","role":"admin","products":["work"]},
		{"id":"engmember","username":"engmember","role":"member","products":["work"]},
		{"id":"directuser","username":"directuser","role":"member","products":["work"]},
		{"id":"outsider","username":"outsider","role":"member","products":["work"]}
	]}`)
	activateTestAccounts(t, "owner", "engmember", "directuser", "outsider")

	const proj = "org-scoped-desk"
	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product: crewProfileID, Folder: proj, OwnerID: "owner", ProjectID: proj, Shared: true,
	}); err != nil {
		t.Fatal(err)
	}
	f.write(t, filepath.Join("Crew", proj, ".agentworks", "settings", "product.json"), `{"schema_version":1,"product":"work","id":"`+proj+`","title":"Scoped Desk","session_id":"sess-scoped-desk"}`)
	f.write(t, filepath.Join("Crew", proj, ".agentworks", "settings", "workflow.json"), `{"id":"`+proj+`","label":"Scoped Desk","created_by":"owner"}`)
	resetCrewOwnerCache()

	ownerClaims := &UserClaims{UserID: "owner", Username: "owner"}
	createdTeam, refusal := f.api.companyTeamsDo(ownerClaims, "create", "", "Engineering", "")
	if refusal != nil || createdTeam.Team == nil {
		t.Fatalf("create company team failed: %+v", refusal)
	}
	engTeamID := createdTeam.Team.ID
	if _, refusal := f.api.companyTeamsDo(ownerClaims, "add_person", engTeamID, "", "engmember"); refusal != nil {
		t.Fatalf("add_person failed: %+v", refusal)
	}

	ownerCtx := internalBotRequestContext(t.Context(), "owner")
	engCtx := internalBotRequestContext(t.Context(), "engmember")
	directCtx := internalBotRequestContext(t.Context(), "directuser")
	outsiderCtx := internalBotRequestContext(t.Context(), "outsider")
	profile, err := f.api.agentProfiles.Resolve(crewProfileID, 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	chatKey := proj + codeChatSideMarker + "ask1"
	binding, _, err := resolveConversationBindingForUser(ownerCtx, "owner", profile, chatKey)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := defaultProductConversationRegistryStore().resolveOrCreate(ownerCtx, "owner", profile, binding, "")
	if err != nil {
		t.Fatal(err)
	}
	crewServerRegisterNewAgent(ownerCtx, proj, "owner", chatKey, "Security Reviewer")
	if err := setCrewTeamAgentPurpose(ownerCtx, proj, "owner", chatKey, "Security policy Q&A"); err != nil {
		t.Fatal(err)
	}

	teamsGrant := []string{engTeamID}
	peopleGrant := []string{"directuser"}
	if err := applyCrewTeamAgentRule(ownerCtx, proj, "owner", crewTeamAgentRuleChange{
		Key:          chatKey,
		OrgAskTeams:  &teamsGrant,
		OrgAskPeople: &peopleGrant,
	}); err != nil {
		t.Fatalf("apply scoped org ask failed: %v", err)
	}

	listFor := func(user string) orgSharedBotsResponse {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/org-agents", nil)
		req = req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: user, Username: user}))
		w := httptest.NewRecorder()
		f.api.handleListOrgAgents(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("GET /api/org-agents for %s got %d: %s", user, w.Code, w.Body.String())
		}
		var out orgSharedBotsResponse
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	// 1. Non-manager privacy on GET /api/org-agents.
	ownerList := listFor("owner")
	if !ownerList.UnifiedShare || len(ownerList.Bots) != 1 || ownerList.Bots[0].Audience != "scoped" ||
		len(ownerList.Bots[0].OrgAskTeams) != 1 || len(ownerList.Bots[0].OrgAskPeople) != 1 {
		t.Fatalf("owner did not see scoped manager view: %+v", ownerList)
	}
	botAddr := ownerList.Bots[0].Address

	for _, user := range []string{"engmember", "directuser"} {
		resp := listFor(user)
		if len(resp.Bots) != 1 || resp.Bots[0].Audience != "scoped" || resp.Bots[0].CanManage {
			t.Fatalf("%s unexpected org agents view: %+v", user, resp)
		}
		if len(resp.Bots[0].OrgAskTeams) != 0 || len(resp.Bots[0].OrgAskPeople) != 0 {
			t.Fatalf("%s non-manager received scoped team/person list: %+v", user, resp.Bots[0])
		}
	}
	if outsiderList := listFor("outsider"); len(outsiderList.Bots) != 0 {
		t.Fatalf("outsider saw scoped org agent: %+v", outsiderList)
	}

	// 2. Personal MCP directory (listAgentDirectory) + #agent mention_picker include admitted org agents only.
	checkDiscovery := func(ctx context.Context, user string, want bool) {
		t.Helper()
		claims := &UserClaims{UserID: user, Username: user}
		dirOut, err := listAgentDirectory(ctx, claims)
		if err != nil {
			t.Fatalf("listAgentDirectory(%s): %v", user, err)
		}
		foundDir := false
		for _, row := range dirOut["agents"].([]map[string]interface{}) {
			if row["target"] == botAddr && row["scope"] == "organization" && row["online"] == true {
				foundDir = true
			}
		}
		if foundDir != want {
			t.Fatalf("listAgentDirectory(%s) found=%v want=%v", user, foundDir, want)
		}
		mp := buildMentionPickerPayload(ctx, claims, f.api, "other-unrelated-proj", "", "", "", dirOut)
		foundMention := false
		for _, item := range mp.OrgAgents {
			if item.Target == botAddr && item.Kind == "org_agent" {
				foundMention = true
			}
		}
		if foundMention != want {
			t.Fatalf("mention_picker(%s) org_agents found=%v want=%v", user, foundMention, want)
		}
	}
	checkDiscovery(engCtx, "engmember", true)
	checkDiscovery(directCtx, "directuser", true)
	checkDiscovery(outsiderCtx, "outsider", false)

	// 3. Live Ask + Queued Ask + Zero project/chat grants.
	makeQueued := func(sender string) queuedConversationTurn {
		return queuedConversationTurn{
			ID: "q-" + sender, UserID: "owner", SessionID: rec.SessionID,
			Request: QueryRequest{AgentProfileConversationKey: chatKey, AgentMessageFromOtherPerson: true, AskedBy: sender},
			Principal: queuedConversationPrincipal{
				DeliveredMessage:        map[string]interface{}{"source": "agent_message", "sender_user_id": sender},
				DeliveredMessageUser:    "owner",
				DeliveredMessageSession: rec.SessionID,
			},
		}
	}
	for _, tc := range []struct {
		user string
		ctx  context.Context
	}{{"engmember", engCtx}, {"directuser", directCtx}} {
		if !crewServerOrgAskAdmits(proj, "owner", chatKey, tc.user) {
			t.Fatalf("%s refused by crewServerOrgAskAdmits", tc.user)
		}
		if _, err := f.api.resolveBridgeMessageAgent(tc.ctx, &UserClaims{UserID: tc.user, Username: tc.user}, botAddr, ""); err != nil {
			t.Fatalf("%s refused by resolveBridgeMessageAgent: %v", tc.user, err)
		}
		if err := f.api.crewAgentMessageQueuedTurnRecheck(tc.ctx, makeQueued(tc.user)); err != nil {
			t.Fatalf("%s refused on queued ask: %v", tc.user, err)
		}
		// Zero project or chat grants.
		if crewServerProjectHasPerson(proj, tc.user) {
			t.Fatalf("%s leaked into crewServerProjectHasPerson", tc.user)
		}
		if _, ok := projectAgentForViewer(tc.ctx, proj, tc.user, chatKey); ok {
			t.Fatalf("%s leaked into projectAgentForViewer", tc.user)
		}
		if ok, _ := projectAgentCanType(tc.ctx, proj, chatKey, rec.SessionID, "owner", tc.user); ok {
			t.Fatalf("%s leaked into projectAgentCanType", tc.user)
		}
		if crewCoOwnerReadsChat(proj, "owner", tc.user, rec) {
			t.Fatalf("%s leaked into crewCoOwnerReadsChat", tc.user)
		}
	}
	if crewServerOrgAskAdmits(proj, "owner", chatKey, "outsider") {
		t.Fatal("outsider admitted to scoped org agent")
	}
	if _, err := f.api.resolveBridgeMessageAgent(outsiderCtx, &UserClaims{UserID: "outsider", Username: "outsider"}, botAddr, ""); err == nil {
		t.Fatal("outsider resolved scoped org agent")
	}

	// 4. Live revocation: removing engmember from Engineering immediately revokes live, queued, and discovery access.
	if _, refusal := f.api.companyTeamsDo(ownerClaims, "remove_person", engTeamID, "", "engmember"); refusal != nil {
		t.Fatalf("remove_person failed: %+v", refusal)
	}
	if crewServerOrgAskAdmits(proj, "owner", chatKey, "engmember") {
		t.Fatal("engmember still admitted after removal from Engineering")
	}
	if err := f.api.crewAgentMessageQueuedTurnRecheck(engCtx, makeQueued("engmember")); err == nil {
		t.Fatal("engmember queued ask still ran after removal from Engineering")
	}
	checkDiscovery(engCtx, "engmember", false)
	// directuser remains admitted.
	if !crewServerOrgAskAdmits(proj, "owner", chatKey, "directuser") {
		t.Fatal("directuser lost access when engmember was removed from Engineering")
	}

	// 5. Removing directuser from org_ask_people immediately revokes live, queued, and discovery access.
	emptyPeople := []string{}
	if err := applyCrewTeamAgentRule(ownerCtx, proj, "owner", crewTeamAgentRuleChange{
		Key:          chatKey,
		OrgAskPeople: &emptyPeople,
	}); err != nil {
		t.Fatalf("clear org_ask_people failed: %v", err)
	}
	if crewServerOrgAskAdmits(proj, "owner", chatKey, "directuser") {
		t.Fatal("directuser still admitted after clearing org_ask_people")
	}
	if err := f.api.crewAgentMessageQueuedTurnRecheck(directCtx, makeQueued("directuser")); err == nil {
		t.Fatal("directuser queued ask still ran after clearing org_ask_people")
	}
	checkDiscovery(directCtx, "directuser", false)
}

func TestCrewTeamRuleErrorReasonStableCodes(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{errOrgShareOnlineOnly, "online_only_org_share"},
		{errOrgAskFeatureOff, "feature_off"},
		{errOrgAskInvalidAudience, "invalid_org_ask_audience"},
		{errOrgAskOnly, "org_ask_only"},
		{errShareAmbiguousChange, "ambiguous_share_change"},
		{errShareTeamAccessApplies, "team_access_applies"},
		{errCrewTeamNotActive, "team_not_active"},
		{errCrewTeamAgentNotYours, "agent_not_yours"},
		{errPairAccess, "invalid_pair_access"},
		{errCrewPairTimerDisabled, "pair_timer_disabled"},
		{errCrewPairTimerInvalid, "invalid_pair_timer"},
		{errCrewPairSessionExpired, "pair_expired"},
		{errCrewShareUnknown, "invalid_pair"},
		{errCrewTeamAudiencePerson, "invalid_people"},
		{errCrewPairTerminal, "terminal_agent"},
		{errWhenAsksPerson, "invalid_people"},
		{errWhenOthersAskTooLong, "rule_too_long"},
		{errors.New("sensitive raw filesystem path /tmp/secret"), "agent_update_failed"},
	}
	for _, tc := range cases {
		if got := crewTeamRuleErrorReason(tc.err); got != tc.want {
			t.Errorf("crewTeamRuleErrorReason(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}

// Online Agents v1 live check (#9057): a co-owner saw another person's private chat in Organization › Agents with an
// Ask button. Maintaining a project lists its shared agents, never someone else's private one.
func TestOrgAgentsNeverListsSomeoneElsesPrivateChat(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","role":"admin","products":["work"]},
		{"id":"coowner","username":"coowner","role":"member","products":["work"]}
	]}`)
	activateTestAccounts(t, "owner", "coowner")
	const proj = "private-desk"
	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product: crewProfileID, Folder: proj, OwnerID: "owner", ProjectID: proj, Shared: true, CoOwners: []string{"coowner"},
	}); err != nil {
		t.Fatal(err)
	}
	f.write(t, filepath.Join("Crew", proj, ".agentworks", "settings", "product.json"), `{"schema_version":1,"product":"work","id":"`+proj+`","title":"Private Desk","session_id":"sess-private-desk"}`)
	f.write(t, filepath.Join("Crew", proj, ".agentworks", "settings", "workflow.json"), `{"id":"`+proj+`","label":"Private Desk","created_by":"owner"}`)
	resetCrewOwnerCache()
	if !crewServerProjectBuilder(proj, "coowner") {
		t.Fatal("fixture: coowner must maintain the project")
	}
	profile, err := f.api.agentProfiles.Resolve(crewProfileID, 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	for user, name := range map[string]string{"owner": "Owner notes", "coowner": "Co-owner notes"} {
		ctx := internalBotRequestContext(t.Context(), user)
		key := proj + codeChatSideMarker + user
		binding, _, err := resolveConversationBindingForUser(ctx, user, profile, key)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := defaultProductConversationRegistryStore().resolveOrCreate(ctx, user, profile, binding, ""); err != nil {
			t.Fatal(err)
		}
		crewServerRegisterNewAgent(ctx, proj, user, key, name)
	}
	names := func(user string) (out []string) {
		// #9121: builder checks read one Team snapshot per list; none falls back to a per-check Team-folder rescan.
		scansBefore := crewTeamsJoinedByRecordScans.Load()
		rows := listOrgSharedBots(internalBotRequestContext(t.Context(), user), user)
		if delta := crewTeamsJoinedByRecordScans.Load() - scansBefore; delta != 0 {
			t.Errorf("org bots list for %s rescanned Team folders %d times, want 0", user, delta)
		}
		for _, row := range rows {
			if row.ProjectName != "Private Desk" {
				t.Errorf("project name = %q, want its title", row.ProjectName)
			}
			out = append(out, row.Name)
		}
		return out
	}
	if got := names("owner"); !slices.Equal(got, []string{"Owner notes"}) {
		t.Errorf("owner sees %v, want only their own private chat", got)
	}
	if got := names("coowner"); !slices.Equal(got, []string{"Co-owner notes"}) {
		t.Errorf("co-owner sees %v, want only their own private chat", got)
	}
	// Paired with the co-owner: they work in it, so it is listed for them.
	pair, people := crewTeamAudienceChosen, []string{"coowner"}
	if err := applyCrewTeamAgentRule(internalBotRequestContext(t.Context(), "owner"), proj, "owner", crewTeamAgentRuleChange{
		Key: proj + codeChatSideMarker + "owner", Pair: &pair, People: people,
	}); err != nil {
		t.Fatal(err)
	}
	if got := names("coowner"); len(got) != 2 {
		t.Fatalf("co-owner sees %v, want their own and the paired chat", got)
	}
}
