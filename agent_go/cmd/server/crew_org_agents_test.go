package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gorilla/mux"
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
