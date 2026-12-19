package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentworksclient"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
)

func TestRecipientFirstShareNamedAskMixedAtomicAndRevocation(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","role":"member","products":["work"]},
		{"id":"coowner","username":"coowner","role":"member","products":["work"]},
		{"id":"rakesh","username":"rakesh","role":"member","products":["work"]},
		{"id":"ayush","username":"ayush","role":"member","products":["work"]},
		{"id":"maya","username":"maya","role":"member","products":["work"]},
		{"id":"vaibhav","username":"vaibhav","role":"member","products":["work"]},
		{"id":"extuser","username":"extuser","role":"member","products":["work"]},
		{"id":"saleslead","username":"saleslead","role":"member","products":["work"]},
		{"id":"outsider","username":"outsider","role":"member","products":["work"]}
	]}`)
	activateTestAccounts(t, "owner", "coowner", "rakesh", "ayush", "maya", "vaibhav", "extuser", "saleslead", "outsider")

	t.Setenv(featureflags.RingEnv, featureflags.RingTest)

	if _, err := defaultProjectOwners().AddCoOwner(crewProfileID, "test-team", "coowner"); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"rakesh", "ayush", "maya", "vaibhav"} {
		if _, err := defaultProjectOwners().AddUser(crewProfileID, "test-team", u); err != nil {
			t.Fatal(err)
		}
	}
	resetCrewOwnerCache()

	ownerClaims := &UserClaims{UserID: "owner", Username: "owner"}
	createdTeam, refusal := f.api.companyTeamsDo(ownerClaims, "create", "", "Sales", "")
	if refusal != nil || createdTeam.Team == nil {
		t.Fatalf("create company team failed: %+v", refusal)
	}
	salesTeam := createdTeam.Team
	if _, refusal := f.api.companyTeamsDo(ownerClaims, "add_person", salesTeam.ID, "", "saleslead"); refusal != nil {
		t.Fatalf("add saleslead to company team failed: %+v", refusal)
	}

	ownerCtx := internalBotRequestContext(t.Context(), "owner")
	profile, err := f.api.agentProfiles.Resolve(crewProfileID, 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	chatKey := "team" + codeChatSideMarker + "launch"
	binding, _, err := resolveConversationBindingForUser(ownerCtx, "owner", profile, chatKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := defaultProductConversationRegistryStore().resolveOrCreate(ownerCtx, "owner", profile, binding, ""); err != nil {
		t.Fatal(err)
	}
	crewServerRegisterNewAgent(ownerCtx, "team", "owner", chatKey, "Launch planner")

	postRule := func(actor string, payload map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		raw, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/api/crew-teams/team/agent-rule", bytes.NewReader(raw))
		req = mux.SetURLVars(req, map[string]string{"project": "team", "op": "agent-rule"})
		req = req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: actor, Username: actor}))
		w := httptest.NewRecorder()
		f.api.handleCrewTeamMemberAction(w, req)
		return w
	}

	// 1. Named Can ask for Maya only: no Team-wide Ask, no full-chat history, works with empty purpose.
	w := postRule("owner", map[string]any{
		"agent_key": chatKey,
		"access_changes": []map[string]any{
			{"target": "person", "id": "maya", "level": "ask"},
		},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("named ask grant got %d: %s", w.Code, w.Body.String())
	}
	var resp apicontract.TeamAgentRuleResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Share || resp.Pair != apicontract.TeamAudienceOnlyMe || len(resp.AskPeople) != 1 || resp.AskPeople[0].UserID != "maya" || !resp.DraftCard {
		t.Fatalf("unexpected named ask response: %+v", resp)
	}
	reg, ok := crewServerProjectAgent("team", "owner", chatKey)
	if !ok || reg.Shared || reg.InTeam || len(reg.People) != 0 || !slices.Equal(reg.AskPeople, []string{"maya"}) {
		t.Fatalf("unexpected saved agent after named ask: %+v", reg)
	}
	if !crewServerAskAdmits("team", "owner", chatKey, "maya") {
		t.Fatal("maya must be admitted to ask")
	}
	if reg.canRead("maya") || reg.canPairType("maya") {
		t.Fatal("named Ask must not grant chat history or typing to maya")
	}
	if crewServerAskAdmits("team", "owner", chatKey, "ayush") || crewServerAskAdmits("team", "owner", chatKey, "rakesh") {
		t.Fatal("named Ask for maya must not widen to Team-wide Ask")
	}

	// Receiver /tab for Maya sees access="ask" without owner-only recipient lists, even with empty purpose.
	teamRec, err := readCrewTeam("team")
	if err != nil {
		t.Fatal(err)
	}
	mayaTab := crewTeamTabFor(internalBotRequestContext(t.Context(), "maya"), teamRec, "maya")
	var mayaRow *crewTeamTabAgent
	for i := range mayaTab.Agents {
		if mayaTab.Agents[i].ID == reg.ID {
			mayaRow = &mayaTab.Agents[i]
			break
		}
	}
	if mayaRow == nil || mayaRow.Access != "ask" || !mayaRow.CanMessage || mayaRow.ChatInvited || mayaRow.CanPairWrite || mayaRow.Shared {
		t.Fatalf("maya receiver row mismatch: %+v", mayaRow)
	}
	if len(mayaRow.AskPeople) != 0 || mayaRow.PairAccess != nil || len(mayaRow.OrgAskTeams) != 0 || len(mayaRow.OrgAskPeople) != 0 {
		t.Fatalf("non-owner receiver row leaked owner-only lists: %+v", mayaRow)
	}

	// Owner /tab and /share expose ask_people, can_org_share, and ask.on=true.
	ownerTab := crewTeamTabFor(ownerCtx, teamRec, "owner")
	var ownerRow *crewTeamTabAgent
	for i := range ownerTab.Agents {
		if ownerTab.Agents[i].ID == reg.ID {
			ownerRow = &ownerTab.Agents[i]
			break
		}
	}
	if ownerRow == nil || !ownerRow.CanOrgShare || len(ownerRow.AskPeople) != 1 || ownerRow.AskPeople[0].UserID != "maya" {
		t.Fatalf("owner tab row missing ask_people/can_org_share: %+v", ownerRow)
	}
	card := crewShareAgentCard(teamRec, *ownerRow)
	if card.Ask == nil || !card.Ask.On || len(card.Ask.AskPeople) != 1 || card.Ask.AskPeople[0].UserID != "maya" {
		t.Fatalf("share card missing ask_people or on=true: %+v", card.Ask)
	}

	// 2. Mixed atomic batch: Team Ask + Rakesh collaborate + Ayush view + Sales org_team ask + extuser org_person ask.
	// Maya's existing named Ask stays preserved because Maya is unlisted.
	w = postRule("owner", map[string]any{
		"agent_key": chatKey,
		"access_changes": []map[string]any{
			{"target": "team", "level": "ask"},
			{"target": "person", "id": "rakesh", "level": "collaborate"},
			{"target": "person", "id": "ayush", "level": "view"},
			{"target": "org_team", "id": salesTeam.ID, "level": "ask"},
			{"target": "org_person", "id": "extuser", "level": "ask"},
		},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("mixed atomic batch got %d: %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode mixed response: %v", err)
	}
	if !resp.Share || resp.Pair != apicontract.TeamAudienceChosen || resp.PairAccess == nil || resp.PairAccess.Default != "view" || resp.PairAccess.People["rakesh"] != "type" {
		t.Fatalf("unexpected mixed pair state: %+v", resp)
	}
	if len(resp.AskPeople) != 1 || resp.AskPeople[0].UserID != "maya" || len(resp.OrgAskTeams) != 1 || resp.OrgAskTeams[0].TeamID != salesTeam.ID || len(resp.OrgAskPeople) != 1 || resp.OrgAskPeople[0].UserID != "extuser" {
		t.Fatalf("mixed batch dropped unrelated or org grants: %+v", resp)
	}
	reg, _ = crewServerProjectAgent("team", "owner", chatKey)
	if !reg.canRead("rakesh") || !reg.canPairType("rakesh") {
		t.Fatal("rakesh must have Can collaborate (read + reply)")
	}
	if !reg.canRead("ayush") || reg.canPairType("ayush") {
		t.Fatal("ayush must have Can view (read, no posting)")
	}
	if !crewServerAskAdmits("team", "owner", chatKey, "vaibhav") || reg.canRead("vaibhav") {
		t.Fatal("vaibhav must have Team Ask only, no chat history")
	}
	if !crewServerOrgAskAdmits("team", "owner", chatKey, "saleslead") || !crewServerOrgAskAdmits("team", "owner", chatKey, "extuser") {
		t.Fatal("external org targets must be admitted for Ask")
	}
	if reg.canRead("saleslead") || reg.canRead("extuser") || crewServerOrgAskAdmits("team", "owner", chatKey, "outsider") {
		t.Fatal("external org targets must never get chat history and outsider must stay refused")
	}

	// Receiver /tab on t.On==false online project emits TeamTabAgent rows for paired non-builders (Ayush=view, Rakesh=type).
	teamRec, _ = readCrewTeam("team")
	ayushTab := crewTeamTabFor(internalBotRequestContext(t.Context(), "ayush"), teamRec, "ayush")
	var ayushRow *crewTeamTabAgent
	for i := range ayushTab.Agents {
		if ayushTab.Agents[i].ID == reg.ID {
			ayushRow = &ayushTab.Agents[i]
			break
		}
	}
	if ayushRow == nil || ayushRow.Access != "view" || !ayushRow.ChatInvited || ayushRow.CanPairWrite || !ayushRow.CanMessage {
		t.Fatalf("ayush non-builder paired view row mismatch: %+v", ayushRow)
	}
	rakeshTab := crewTeamTabFor(internalBotRequestContext(t.Context(), "rakesh"), teamRec, "rakesh")
	var rakeshRow *crewTeamTabAgent
	for i := range rakeshTab.Agents {
		if rakeshTab.Agents[i].ID == reg.ID {
			rakeshRow = &rakeshTab.Agents[i]
			break
		}
	}
	if rakeshRow == nil || rakeshRow.Access != "type" || !rakeshRow.ChatInvited || !rakeshRow.CanPairWrite {
		t.Fatalf("rakesh non-builder paired collaborate row mismatch: %+v", rakeshRow)
	}

	// 3. Removing Rakesh's direct access preserves Ayush, Team Ask (so Rakesh still has Team Ask), Maya, and Org Ask.
	w = postRule("owner", map[string]any{
		"agent_key": chatKey,
		"access_changes": []map[string]any{
			{"target": "person", "id": "rakesh", "level": "none"},
		},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("revoke rakesh got %d: %s", w.Code, w.Body.String())
	}
	reg, _ = crewServerProjectAgent("team", "owner", chatKey)
	if reg.canRead("rakesh") || !crewServerAskAdmits("team", "owner", chatKey, "rakesh") {
		t.Fatal("rakesh should lose full chat but retain Team Ask")
	}
	if !reg.canRead("ayush") || reg.canPairType("ayush") || !slices.Equal(reg.AskPeople, []string{"maya"}) || !slices.Equal(reg.OrgAskTeams, []string{salesTeam.ID}) || !slices.Equal(reg.OrgAskPeople, []string{"extuser"}) {
		t.Fatalf("revoking rakesh clobbered unrelated grants: %+v", reg)
	}

	// 4. Revoking Team Ask + Maya named Ask stops Maya live immediately.
	w = postRule("owner", map[string]any{
		"agent_key": chatKey,
		"access_changes": []map[string]any{
			{"target": "team", "level": "none"},
			{"target": "person", "id": "maya", "level": "none"},
		},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("revoke team+maya got %d: %s", w.Code, w.Body.String())
	}
	if crewServerAskAdmits("team", "owner", chatKey, "maya") || crewServerAskAdmits("team", "owner", chatKey, "rakesh") {
		t.Fatal("maya and rakesh must be revoked immediately after team+maya none")
	}
	reg, _ = crewServerProjectAgent("team", "owner", chatKey)
	if !reg.canRead("ayush") || len(reg.OrgAskTeams) != 1 || len(reg.OrgAskPeople) != 1 {
		t.Fatalf("revoking team+maya clobbered ayush or org grants: %+v", reg)
	}
}

func TestRecipientFirstShareAtomicRejectsBroadeningAndPreservesLegacyTimer(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","role":"member","products":["work"]},
		{"id":"coowner","username":"coowner","role":"member","products":["work"]},
		{"id":"rakesh","username":"rakesh","role":"member","products":["work"]},
		{"id":"ayush","username":"ayush","role":"member","products":["work"]},
		{"id":"maya","username":"maya","role":"member","products":["work"]},
		{"id":"outsider","username":"outsider","role":"member","products":["work"]}
	]}`)
	activateTestAccounts(t, "owner", "coowner", "rakesh", "ayush", "maya", "outsider")

	t.Setenv(featureflags.RingEnv, featureflags.RingTest)

	if _, err := defaultProjectOwners().AddCoOwner(crewProfileID, "test-team", "coowner"); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"rakesh", "ayush", "maya"} {
		if _, err := defaultProjectOwners().AddUser(crewProfileID, "test-team", u); err != nil {
			t.Fatal(err)
		}
	}
	// Solo online project (onlineSpaceMine).
	const soloProj = "solo-share-proj"
	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product: crewProfileID, Folder: soloProj, OwnerID: "owner", ProjectID: soloProj, Shared: true,
	}); err != nil {
		t.Fatal(err)
	}
	f.write(t, filepath.Join("Crew", soloProj, ".agentworks", "settings", "product.json"), `{"schema_version":1,"product":"work","id":"`+soloProj+`","title":"Solo","session_id":"sess-solo"}`)
	f.write(t, filepath.Join("Crew", soloProj, ".agentworks", "settings", "workflow.json"), `{"id":"`+soloProj+`","label":"Solo","created_by":"owner"}`)

	// Mac relay-twin project with an ordinary Mac agent and a terminal agent.
	const macProj = "mac-share-proj"
	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product: crewProfileID, Folder: "mac-share-folder", OwnerID: "owner", ProjectID: macProj, Shared: true,
	}); err != nil {
		t.Fatal(err)
	}
	macCrewOnlineCopy(t, macProj)
	macDir, err := crewTeamDir(macProj)
	if err != nil {
		t.Fatal(err)
	}
	if err := agentworksclient.EnsurePrivateDirectory(macDir); err != nil {
		t.Fatal(err)
	}
	if err := writeCrewTeamFileAtomic(macDir, crewTeam{
		RegistryVersion: 1, SharingModel: crewTeamSharingModel, ProjectID: macProj, OwnerID: "owner", On: true,
		People: []crewTeamPerson{{UserID: "rakesh"}, {UserID: "maya"}},
		Agents: map[string]crewTeamRegisteredAgent{
			"team-agent-mac":  {ID: "team-agent-mac", OwnerID: "owner", Tab: "m1", ChatKey: macProj + codeChatSideMarker + "m1", Name: "Mac Helper", Place: "mac"},
			"team-agent-term": {ID: "team-agent-term", OwnerID: "owner", Tab: "t1", ChatKey: "term:t1", Name: "CLI Helper", Kind: "terminal", Place: "mac"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	resetCrewOwnerCache()

	ownerCtx := internalBotRequestContext(t.Context(), "owner")
	profile, err := f.api.agentProfiles.Resolve(crewProfileID, 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	makeChat := func(proj, rawID, name string) string {
		t.Helper()
		key := proj + codeChatSideMarker + rawID
		binding, _, err := resolveConversationBindingForUser(ownerCtx, "owner", profile, key)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := defaultProductConversationRegistryStore().resolveOrCreate(ownerCtx, "owner", profile, binding, ""); err != nil {
			t.Fatal(err)
		}
		crewServerRegisterNewAgent(ownerCtx, proj, "owner", key, name)
		return key
	}
	chatKey := makeChat("team", "timer-chat", "Timer Planner")
	soloKey := makeChat(soloProj, "solo-chat", "Solo Agent")

	ownerClaims := &UserClaims{UserID: "owner", Username: "owner"}
	createdTeam, refusal := f.api.companyTeamsDo(ownerClaims, "create", "", "Sales2", "")
	if refusal != nil || createdTeam.Team == nil {
		t.Fatalf("create company team failed: %+v", refusal)
	}
	salesTeam := createdTeam.Team
	if _, refusal := f.api.companyTeamsDo(ownerClaims, "add_person", salesTeam.ID, "", "outsider"); refusal != nil {
		t.Fatalf("add outsider to company team failed: %+v", refusal)
	}

	fixedNow := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	prevNow := crewPairNow
	crewPairNow = func() time.Time { return fixedNow }
	t.Cleanup(func() { crewPairNow = prevNow })

	// Seed an active legacy timer (T+20m) with Rakesh collaborate + Shared + Maya AskPeople + OrgShared.
	legacyExpires := fixedNow.Add(20 * time.Minute).Format(time.RFC3339)
	reg, ok := crewServerProjectAgent("team", "owner", chatKey)
	if !ok {
		t.Fatal("agent not registered")
	}
	if err := updateCrewTeamRegisteredAgent("team", "owner", reg.ID, func(a *crewTeamRegisteredAgent) {
		a.People = []string{"rakesh"}
		a.PairExpiresAt = legacyExpires
		a.Shared = true
		a.AskPeople = []string{"maya"}
		a.OrgShared = true
	}); err != nil {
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

	// 1. Adding Ayush as Can view via access_changes preserves active legacy timer & all unrelated grants.
	w := postRule("owner", "team", map[string]any{
		"agent_key": chatKey,
		"access_changes": []map[string]any{
			{"target": "person", "id": "ayush", "level": "view"},
		},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("add ayush under legacy timer got %d: %s", w.Code, w.Body.String())
	}
	reg, _ = crewServerProjectAgent("team", "owner", chatKey)
	if reg.PairExpiresAt != legacyExpires || !reg.Shared || !reg.OrgShared || !slices.Equal(reg.AskPeople, []string{"maya"}) {
		t.Fatalf("legacy timer or unrelated grants changed: %+v", reg)
	}

	// 2. Early stop via pair_timer="end" still ends Pair cleanly while preserving Shared, AskPeople, OrgShared.
	w = postRule("owner", "team", map[string]any{"agent_key": chatKey, "pair_timer": "end"})
	if w.Code != http.StatusOK {
		t.Fatalf("pair_timer=end got %d: %s", w.Code, w.Body.String())
	}
	reg, _ = crewServerProjectAgent("team", "owner", chatKey)
	if reg.audience() != crewTeamAudienceOnlyMe || reg.PairExpiresAt != "" || !reg.Shared || !reg.OrgShared || !slices.Equal(reg.AskPeople, []string{"maya"}) {
		t.Fatalf("pair_timer=end failed to end pair cleanly: %+v", reg)
	}

	// 3. Whole-Team Can view + Rakesh Can collaborate: lowering Ayush is refused; lowering Team to Ask promotes Rakesh.
	w = postRule("owner", "team", map[string]any{
		"agent_key": chatKey,
		"access_changes": []map[string]any{
			{"target": "team", "level": "view"},
			{"target": "person", "id": "rakesh", "level": "collaborate"},
		},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("team view + rakesh collaborate got %d: %s", w.Code, w.Body.String())
	}
	reg, _ = crewServerProjectAgent("team", "owner", chatKey)
	if reg.PairExpiresAt != "" {
		t.Fatalf("fresh share must not create a timer: %q", reg.PairExpiresAt)
	}
	if w := postRule("owner", "team", map[string]any{
		"agent_key": chatKey,
		"purpose":   "ShouldNotSave",
		"access_changes": []map[string]any{
			{"target": "person", "id": "ayush", "level": "ask"},
		},
	}); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "team_access_applies") {
		t.Fatalf("narrowing under whole-Team view should fail with 400 team_access_applies, got %d: %s", w.Code, w.Body.String())
	}
	if reg, _ = crewServerProjectAgent("team", "owner", chatKey); reg.Purpose == "ShouldNotSave" {
		t.Fatal("failed access_changes mutated purpose")
	}
	if w := postRule("owner", "team", map[string]any{
		"agent_key": chatKey,
		"access_changes": []map[string]any{
			{"target": "team", "level": "ask"},
		},
	}); w.Code != http.StatusOK {
		t.Fatalf("lowering team view -> ask got %d: %s", w.Code, w.Body.String())
	}
	reg, _ = crewServerProjectAgent("team", "owner", chatKey)
	if reg.InTeam || !reg.Shared || !slices.Equal(reg.People, []string{"rakesh"}) || !reg.canPairType("rakesh") || reg.canRead("ayush") {
		t.Fatalf("lowering team view -> ask should promote rakesh collaborate and keep Team Ask: %+v", reg)
	}

	// 4. Whole-Team Can collaborate + Ayush Can view cap: removing Ayush (none) is refused so Ayush is never broadened.
	if w := postRule("owner", "team", map[string]any{
		"agent_key": chatKey,
		"access_changes": []map[string]any{
			{"target": "team", "level": "collaborate"},
			{"target": "person", "id": "ayush", "level": "view"},
		},
	}); w.Code != http.StatusOK {
		t.Fatalf("team collaborate + ayush view got %d: %s", w.Code, w.Body.String())
	}
	if w := postRule("owner", "team", map[string]any{
		"agent_key": chatKey,
		"access_changes": []map[string]any{
			{"target": "person", "id": "ayush", "level": "none"},
		},
	}); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "team_access_applies") {
		t.Fatalf("removing view cap under whole-Team collaborate should fail with 400 team_access_applies, got %d: %s", w.Code, w.Body.String())
	}

	// 5. Reject unsupported/ambiguous changes atomically (zero mutation):
	cases := []struct {
		name    string
		actor   string
		proj    string
		payload map[string]any
		status  int
		code    string
	}{
		{"org_view_rejected", "owner", "team", map[string]any{"agent_key": chatKey, "access_changes": []map[string]any{{"target": "org", "level": "view"}}}, http.StatusBadRequest, "org_ask_only"},
		{"org_team_collaborate_rejected", "owner", "team", map[string]any{"agent_key": chatKey, "access_changes": []map[string]any{{"target": "org_team", "id": salesTeam.ID, "level": "collaborate"}}}, http.StatusBadRequest, "org_ask_only"},
		{"org_person_view_rejected", "owner", "team", map[string]any{"agent_key": chatKey, "access_changes": []map[string]any{{"target": "org_person", "id": "outsider", "level": "view"}}}, http.StatusBadRequest, "org_ask_only"},
		{"ambiguous_mixed_raw_and_changes", "owner", "team", map[string]any{"agent_key": chatKey, "share": false, "access_changes": []map[string]any{{"target": "person", "id": "maya", "level": "ask"}}}, http.StatusBadRequest, "ambiguous_share_change"},
		{"duplicate_target", "owner", "team", map[string]any{"agent_key": chatKey, "access_changes": []map[string]any{{"target": "person", "id": "maya", "level": "ask"}, {"target": "person", "id": "maya", "level": "view"}}}, http.StatusBadRequest, "ambiguous_share_change"},
		{"non_team_person_rejected", "owner", "team", map[string]any{"agent_key": chatKey, "access_changes": []map[string]any{{"target": "person", "id": "outsider", "level": "ask"}}}, http.StatusBadRequest, "invalid_people"},
		{"non_builder_user_rejected", "rakesh", "team", map[string]any{"agent_key": chatKey, "access_changes": []map[string]any{{"target": "person", "id": "maya", "level": "ask"}}}, http.StatusForbidden, "team_member_required"},
		{"non_owner_coowner_rejected", "coowner", "team", map[string]any{"agent_key": chatKey, "access_changes": []map[string]any{{"target": "person", "id": "maya", "level": "ask"}}}, http.StatusForbidden, "agent_not_yours"},
		{"own_space_team_rejected", "owner", soloProj, map[string]any{"agent_key": soloKey, "access_changes": []map[string]any{{"target": "team", "level": "ask"}}}, http.StatusConflict, "online_space_rule"},
		{"mac_org_rejected", "owner", macProj, map[string]any{"agent_key": "team-agent-mac", "access_changes": []map[string]any{{"target": "org_team", "id": salesTeam.ID, "level": "ask"}}}, http.StatusBadRequest, "online_only_org_share"},
		{"terminal_chosen_view_rejected", "owner", macProj, map[string]any{"agent_key": "team-agent-term", "access_changes": []map[string]any{{"target": "person", "id": "rakesh", "level": "view"}}}, http.StatusBadRequest, "terminal_agent"},
		{"terminal_team_collaborate_rejected", "owner", macProj, map[string]any{"agent_key": "team-agent-term", "access_changes": []map[string]any{{"target": "team", "level": "collaborate"}}}, http.StatusBadRequest, "terminal_agent"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := postRule(tc.actor, tc.proj, tc.payload)
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.code) {
				t.Fatalf("%s: got %d %s, want %d containing %q", tc.name, w.Code, w.Body.String(), tc.status, tc.code)
			}
		})
	}

	// 6. Scoped Org Ask via access_changes respects unified_share feature flag (403 feature_off when customer ring).
	t.Setenv(featureflags.RingEnv, featureflags.RingCustomer)
	if w := postRule("owner", "team", map[string]any{
		"agent_key": chatKey,
		"access_changes": []map[string]any{
			{"target": "org_team", "id": salesTeam.ID, "level": "ask"},
		},
	}); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "feature_off") {
		t.Fatalf("scoped org_team with unified_share off got %d: %s", w.Code, w.Body.String())
	}
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)

	// Terminal agent DOES support named person Can ask (AskPeople) without granting Team-wide Ask or chat history.
	if w := postRule("owner", macProj, map[string]any{
		"agent_key": "team-agent-term",
		"access_changes": []map[string]any{
			{"target": "person", "id": "maya", "level": "ask"},
		},
	}); w.Code != http.StatusOK {
		t.Fatalf("terminal named ask got %d: %s", w.Code, w.Body.String())
	}
	macTeam, err := readCrewTeam(macProj)
	if err != nil {
		t.Fatal(err)
	}
	termRow := macTeam.Agents["team-agent-term"]
	if termRow.Shared || termRow.InTeam || !slices.Equal(termRow.AskPeople, []string{"maya"}) {
		t.Fatalf("unexpected terminal agent state after named ask: %+v", termRow)
	}
}

func TestRecipientFirstShareRawAskPeopleAndChatPaths(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","role":"member","products":["work"]},
		{"id":"alice","username":"alice","role":"member","products":["work"]},
		{"id":"bob","username":"bob","role":"member","products":["work"]}
	]}`)
	activateTestAccounts(t, "owner", "alice", "bob")

	for _, u := range []string{"alice", "bob"} {
		if _, err := defaultProjectOwners().AddUser(crewProfileID, "test-team", u); err != nil {
			t.Fatal(err)
		}
	}
	resetCrewOwnerCache()

	ownerCtx := internalBotRequestContext(t.Context(), "owner")
	profile, err := f.api.agentProfiles.Resolve(crewProfileID, 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	chatKey := "team" + codeChatSideMarker + "chatpath"
	binding, _, err := resolveConversationBindingForUser(ownerCtx, "owner", profile, chatKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := defaultProductConversationRegistryStore().resolveOrCreate(ownerCtx, "owner", profile, binding, ""); err != nil {
		t.Fatal(err)
	}
	crewServerRegisterNewAgent(ownerCtx, "team", "owner", chatKey, "Chat Path Agent")

	// 1. Agent chat path (setOwnAgentTeam, used by set_my_agent_identity) applies atomic access_changes.
	err = f.api.setOwnAgentTeam(ownerCtx, "owner", chatKey, crewTeamAgentRuleChange{
		AccessChanges: []apicontract.TeamShareAccessChange{
			{Target: apicontract.TeamShareTargetPerson, ID: "alice", Level: apicontract.TeamShareAccessAsk},
			{Target: apicontract.TeamShareTargetPerson, ID: "bob", Level: apicontract.TeamShareAccessView},
		},
		FromChat: true,
	})
	if err != nil {
		t.Fatalf("setOwnAgentTeam access_changes failed: %v", err)
	}
	reg, ok := crewServerProjectAgent("team", "owner", chatKey)
	if !ok || reg.Shared || !slices.Equal(reg.AskPeople, []string{"alice"}) || !slices.Equal(reg.People, []string{"bob"}) || reg.canPairType("bob") {
		t.Fatalf("unexpected state after setOwnAgentTeam access_changes: %+v", reg)
	}

	// 2. Agent chat path enforces the same rejections (external Org view refused).
	err = f.api.setOwnAgentTeam(ownerCtx, "owner", chatKey, crewTeamAgentRuleChange{
		AccessChanges: []apicontract.TeamShareAccessChange{
			{Target: apicontract.TeamShareTargetOrg, Level: apicontract.TeamShareAccessView},
		},
		FromChat: true,
	})
	if err == nil || !strings.Contains(err.Error(), "Can ask") {
		t.Fatalf("expected org_ask_only error from setOwnAgentTeam, got: %v", err)
	}

	// 3. Raw share=false + ask_people=[alice] preserves explicit ask_people without clobbering.
	shareFalse := false
	askList := []string{"alice"}
	if err := f.api.setOwnAgentTeam(ownerCtx, "owner", chatKey, crewTeamAgentRuleChange{
		Share:     &shareFalse,
		AskPeople: &askList,
		FromChat:  true,
	}); err != nil {
		t.Fatalf("raw share=false + ask_people failed: %v", err)
	}
	reg, _ = crewServerProjectAgent("team", "owner", chatKey)
	if reg.Shared || !slices.Equal(reg.AskPeople, []string{"alice"}) {
		t.Fatalf("raw share=false clobbered explicit ask_people: %+v", reg)
	}

	// 4. Compact chat agents view retains user_id + ask_people + pair_access + can_org_share for Via chat inspection.
	teamRec, err := readCrewTeam("team")
	if err != nil {
		t.Fatal(err)
	}
	tab := crewTeamTabFor(ownerCtx, teamRec, "owner")
	rawTab, _ := json.Marshal(tab)
	compact := crewTeamChatAgents(rawTab)
	var decoded struct {
		People []map[string]any `json:"people"`
		Agents []map[string]any `json:"agents"`
	}
	if err := json.Unmarshal(compact, &decoded); err != nil {
		t.Fatalf("decode compact chat view: %v", err)
	}
	foundAlicePerson := false
	for _, p := range decoded.People {
		if p["user_id"] == "alice" {
			foundAlicePerson = true
		}
	}
	if !foundAlicePerson {
		t.Fatalf("compact chat view missing user_id on people: %+v", decoded.People)
	}
	foundAgent := false
	for _, a := range decoded.Agents {
		if a["key"] == reg.ID {
			foundAgent = true
			if a["ask_people"] == nil || a["pair_access"] == nil || a["can_org_share"] != true {
				t.Fatalf("compact chat agent missing ask_people/pair_access/can_org_share: %+v", a)
			}
		}
	}
	if !foundAgent {
		t.Fatalf("compact chat view missing agent %s", reg.ID)
	}
}

// Online Agents v1 (#9057): an agent's Pairing list may name active company members outside the Team. View only and
// Read and reply save as that person's own level, also while the whole Team is paired; deactivated people are refused,
// and with the flag off people outside the Team stay refused (unchanged).
func TestShareOutsiderPairLevelsSaved(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","role":"member","products":["work"]},
		{"id":"rakesh","username":"rakesh","role":"member","products":["work"]},
		{"id":"sam","username":"sam","role":"member","products":["work"]},
		{"id":"gone","username":"gone","role":"member","products":["work"],"disabled":true}
	]}`)
	activateTestAccounts(t, "owner", "rakesh", "sam")
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	if _, err := defaultProjectOwners().AddUser(crewProfileID, "test-team", "rakesh"); err != nil {
		t.Fatal(err)
	}
	resetCrewOwnerCache()
	ownerCtx := internalBotRequestContext(t.Context(), "owner")
	profile, err := f.api.agentProfiles.Resolve(crewProfileID, 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	chatKey := "team" + codeChatSideMarker + "helper"
	binding, _, err := resolveConversationBindingForUser(ownerCtx, "owner", profile, chatKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := defaultProductConversationRegistryStore().resolveOrCreate(ownerCtx, "owner", profile, binding, ""); err != nil {
		t.Fatal(err)
	}
	crewServerRegisterNewAgent(ownerCtx, "team", "owner", chatKey, "Release helper")
	post := func(changes ...map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"agent_key": chatKey, "access_changes": changes})
		req := httptest.NewRequest(http.MethodPost, "/api/crew-teams/team/agent-rule", bytes.NewReader(raw))
		req = mux.SetURLVars(req, map[string]string{"project": "team", "op": "agent-rule"})
		req = req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: "owner", Username: "owner"}))
		w := httptest.NewRecorder()
		f.api.handleCrewTeamMemberAction(w, req)
		return w
	}
	person := func(id, level string) map[string]any {
		return map[string]any{"target": "person", "id": id, "level": level}
	}

	if w := post(person("sam", "view")); w.Code != http.StatusOK {
		t.Fatalf("outsider View only got %d: %s", w.Code, w.Body.String())
	}
	reg, _ := crewServerProjectAgent("team", "owner", chatKey)
	if !reg.canRead("sam") || reg.canPairType("sam") || reg.canRead("rakesh") {
		t.Fatalf("outsider view saved wrong: %+v", reg)
	}
	if w := post(person("sam", "collaborate")); w.Code != http.StatusOK {
		t.Fatalf("outsider Read and reply got %d: %s", w.Code, w.Body.String())
	}
	if reg, _ = crewServerProjectAgent("team", "owner", chatKey); !reg.canPairType("sam") {
		t.Fatalf("outsider collaborate saved wrong: %+v", reg)
	}
	// Whole Team View only keeps Sam's own Read and reply.
	if w := post(map[string]any{"target": "team", "level": "view"}); w.Code != http.StatusOK {
		t.Fatalf("team view got %d: %s", w.Code, w.Body.String())
	}
	if reg, _ = crewServerProjectAgent("team", "owner", chatKey); !reg.InTeam || !reg.canPairType("sam") || reg.canPairType("rakesh") || !reg.canRead("rakesh") {
		t.Fatalf("team view must keep the outsider's own level: %+v", reg)
	}
	if w := post(person("sam", "none")); w.Code != http.StatusOK {
		t.Fatalf("removing outsider got %d: %s", w.Code, w.Body.String())
	}
	// canRead does not check scope (callers do); a removed outsider must be off the saved lists.
	if reg, _ = crewServerProjectAgent("team", "owner", chatKey); slices.Contains(reg.People, "sam") || (reg.PairAccess != nil && reg.PairAccess.People["sam"] != "") {
		t.Fatalf("removed outsider still listed: %+v", reg)
	}
	if w := post(person("gone", "view")); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "invalid_people") {
		t.Fatalf("deactivated person got %d: %s", w.Code, w.Body.String())
	}
	t.Setenv(featureflags.RingEnv, featureflags.RingCustomer)
	if w := post(person("sam", "view")); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "invalid_people") {
		t.Fatalf("flag off: outsider got %d: %s", w.Code, w.Body.String())
	}
}

func TestShareAccessReleasesWorkspaceLockBeforeIO(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","role":"member","products":["work"]},
		{"id":"rakesh","username":"rakesh","role":"member","products":["work"]}
	]}`)
	activateTestAccounts(t, "owner", "rakesh")
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	if _, err := defaultProjectOwners().AddUser(crewProfileID, "test-team", "rakesh"); err != nil {
		t.Fatal(err)
	}
	resetCrewOwnerCache()
	ownerCtx := internalBotRequestContext(t.Context(), "owner")
	profile, err := f.api.agentProfiles.Resolve(crewProfileID, 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	chatKey := "team" + codeChatSideMarker + "lockcheck"
	binding, _, err := resolveConversationBindingForUser(ownerCtx, "owner", profile, chatKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := defaultProductConversationRegistryStore().resolveOrCreate(ownerCtx, "owner", profile, binding, ""); err != nil {
		t.Fatal(err)
	}
	crewServerRegisterNewAgent(ownerCtx, "team", "owner", chatKey, "Lock Check Agent")

	// Grant pair access first so revoking triggers purgeExpiredHeldPairSends + noteCrewTeamAgentChanged.
	if err := applyCrewTeamAccessChanges(ownerCtx, "team", "owner", chatKey, []apicontract.TeamShareAccessChange{
		{Target: apicontract.TeamShareTargetPerson, ID: "rakesh", Level: apicontract.TeamShareAccessCollaborate},
	}); err != nil {
		t.Fatalf("initial grant failed: %v", err)
	}

	origPurge := purgeExpiredHeldPairSendsFn
	origNote := noteCrewTeamAgentChangedFn
	t.Cleanup(func() {
		purgeExpiredHeldPairSendsFn = origPurge
		noteCrewTeamAgentChangedFn = origNote
	})

	var purgeCalls, noteCalls int
	purgeExpiredHeldPairSendsFn = func(project, id, notice string) int {
		purgeCalls++
		assertCrewTeamWorkspaceUnlocked(t, project, "applyCrewTeamAccessChanges purgeExpiredHeldPairSends")
		return origPurge(project, id, notice)
	}
	noteCrewTeamAgentChangedFn = func(project, person, storedKey string) {
		noteCalls++
		assertCrewTeamWorkspaceUnlocked(t, project, "shareAccess noteCrewTeamAgentChanged")
		origNote(project, person, storedKey)
	}

	// 1) Revoking the last paired person runs purge + notice after workspace lock release.
	if err := applyCrewTeamAccessChanges(ownerCtx, "team", "owner", chatKey, []apicontract.TeamShareAccessChange{
		{Target: apicontract.TeamShareTargetPerson, ID: "rakesh", Level: apicontract.TeamShareAccessNone},
	}); err != nil {
		t.Fatalf("revoke failed: %v", err)
	}
	if purgeCalls != 1 || noteCalls != 1 {
		t.Fatalf("applyCrewTeamAccessChanges post-save hooks = purge:%d note:%d, want 1/1", purgeCalls, noteCalls)
	}

	// 2) setCrewTeamAgentAskPeople runs notice after workspace lock release.
	if err := setCrewTeamAgentAskPeople(ownerCtx, "team", "owner", chatKey, []string{"rakesh"}); err != nil {
		t.Fatalf("setCrewTeamAgentAskPeople failed: %v", err)
	}
	if noteCalls != 2 {
		t.Fatalf("setCrewTeamAgentAskPeople noteCalls = %d, want 2", noteCalls)
	}
}
