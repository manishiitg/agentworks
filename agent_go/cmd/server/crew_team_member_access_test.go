package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// PLAT-856: a member's Access page must never expose owner computer settings;
// participation changes affect only the caller's own agent and membership.
func TestCrewTeamMemberAccessChangesOnlyOwnParticipation(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","products":["work"]},{"id":"member","username":"member","products":["work"]},{"id":"outsider","username":"outsider","products":["work"]},{"id":"teammate","username":"teammate","products":["work"]}]}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "member-access", OwnerID: "owner", ProjectID: "member-access"}); err != nil {
		t.Fatal(err)
	}
	team := crewTeam{ProjectID: "member-access", OwnerID: "owner", Name: "Example", On: true, People: []crewTeamPerson{{UserID: "member"}, {UserID: "teammate"}}}
	if err := writeCrewTeam(team); err != nil {
		t.Fatal(err)
	}
	ws, documents := newFakeWorkspaceServer(t)
	t.Setenv("WORKSPACE_API_URL", ws.URL)
	store := defaultProductConversationRegistryStore()
	key := "member-access:chat:own"
	memberMain := crewOwnerDefaultChatKey("member-access", "member")
	ownerMain := crewOwnerDefaultChatKey(team.ProjectID, team.OwnerID)
	documents.mu.Lock()
	documents.files["Crew/member-access/product.json"] = `{"schema_version":1,"product":"work","id":"member-access","default_agent_key":"` + ownerMain + `"}`
	documents.mu.Unlock()
	doc := productConversationRegistryDocument{Entries: map[string]ProductConversationRecord{productConversationRegistryEntryKey(crewProfileID, key): {ProfileID: crewProfileID, ConversationKey: key, SessionID: "member-session"},
		productConversationRegistryEntryKey(crewProfileID, memberMain): {ProfileID: crewProfileID, ConversationKey: memberMain, SessionID: "member-main-session"}}}
	if err := store.writeDocument(t.Context(), productConversationRegistryPath("member"), doc); err != nil {
		t.Fatal(err)
	}
	for _, who := range []string{"owner", "teammate"} {
		otherKey := "member-access:chat:" + who
		otherDoc := productConversationRegistryDocument{Entries: map[string]ProductConversationRecord{productConversationRegistryEntryKey(crewProfileID, otherKey): {ProfileID: crewProfileID, ConversationKey: otherKey, SessionID: who + "-session"}}}
		if who == "owner" {
			otherDoc.Entries[productConversationRegistryEntryKey(crewProfileID, ownerMain)] = ProductConversationRecord{ProfileID: crewProfileID, ConversationKey: ownerMain, SessionID: "owner-main-session", WorkspacePath: "Crew/member-access"}
		}
		if err := store.writeDocument(t.Context(), productConversationRegistryPath(who), otherDoc); err != nil {
			t.Fatal(err)
		}
	}
	// Settings admission uses the Team registry, not conversation discovery.
	// Seed the same owned agents before exercising visibility and its refusals.
	team.Agents = crewTeamAgentFixtures(team.ProjectID, map[string]map[string]bool{
		"member":   {key: true, memberMain: true},
		"owner":    {"member-access:chat:owner": true, ownerMain: true},
		"teammate": {"member-access:chat:teammate": true},
	})
	for id, agent := range team.Agents {
		if agent.OwnerID == "member" && agent.ChatKey == memberMain {
			agent.Name = "Main"
			team.Agents[id] = agent
		}
	}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	api := &StreamingAPI{}
	router := mux.NewRouter()
	api.registerCrewTeamRoutes(router.PathPrefix("/api").Subrouter())
	call := func(who, op, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/crew-teams/member-access/"+op, strings.NewReader(body))
		r.Header.Set(crewMacPairHeader, "pair") // the owner's calls here are the Mac's own
		r = r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: who, Username: who}))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	// Watching and notifications for a member's chat follow their Mac's listed tabs since server shadow tabs were
	// retired (96e39a78ee, #4592); crew_owner_tabs_test and notifications_test cover that rule.
	// A function's own tab belongs to its owner: the Team never shares it, since a function is how others use a Crew.
	fnTab := team.ProjectID + codeChatSideMarker + crewFunctionTabPrefix + "plan-release"
	if team.agentInTeam("member", fnTab) || team.seesAgent("teammate", "member", fnTab) || !team.seesAgent("member", "member", fnTab) {
		t.Fatal("a function tab is shared with the Team, or hidden from its owner")
	}
	w := call("member", "agent-rule", `{"agent_key":"`+key+`","pair":"only_me"}`)
	if w.Code != 200 {
		t.Fatalf("own visibility: %d %s", w.Code, w.Body.String())
	}
	if saved, err := readCrewTeam(team.ProjectID); err != nil || saved.agentInTeam("member", key) {
		t.Fatalf("own agent not private: %v", err)
	}
	for _, who := range []string{"owner", "outsider"} {
		if w := call(who, "agent-rule", `{"agent_key":"`+key+`","pair":"whole_team"}`); w.Code != 403 {
			t.Fatalf("%s changed another agent: %d", who, w.Code)
		}
		if w := call(who, "leave", `{}`); w.Code != 403 {
			t.Fatalf("%s left member Team: %d", who, w.Code)
		}
	}
	if w := call("member", "agent-rule", `{"agent_key":"member-access:chat:someone-else","pair":"whole_team"}`); w.Code != 403 {
		t.Fatalf("member changed other agent: %d", w.Code)
	}
	for _, otherKey := range []string{"member-access:chat:owner", "member-access:chat:teammate"} {
		if w := call("member", "agent-rule", `{"agent_key":"`+otherKey+`","pair":"only_me"}`); w.Code != 403 {
			t.Fatalf("member changed registered other agent %s: %d", otherKey, w.Code)
		}
	}
	// The Team tab offers the member a choice (In team, purpose, AgentBridge) only for their own agent; everyone else's is theirs to change, and the
	// owner can never be removed.
	team, _ = readCrewTeam(team.ProjectID)
	tab := crewTeamTabFor(t.Context(), team, "member")
	own := 0
	for _, agent := range tab.Agents {
		if agent.WatchKey == key {
			own++
			if !agent.CanChange || agent.InTeam {
				t.Fatalf("own agent row: %+v", agent)
			}
		} else if agent.OwnerID != "member" && (agent.CanChange || agent.CanSetPurpose) {
			t.Fatalf("member can change another person's agent: %+v", agent)
		}
	}
	if own != 1 || !tab.CanLeave {
		t.Fatalf("wrong member tab: %+v", tab)
	}
	for _, person := range tab.People {
		if person.UserID == "owner" && person.CanRemove || person.UserID == "member" && person.Note != "you" {
			t.Fatalf("wrong person row: %+v", person)
		}
	}
	// When others ask (owner, 5 Nov): only the agent's own person sets its rule; others see it, read-only.
	// #7509 (owner, 12 Dec): back in team needs no purpose or limits; a purpose only gates live asks.
	if w := call("member", "agent-rule", `{"agent_key":"`+key+`","pair":"whole_team"}`); w.Code != 200 {
		t.Fatalf("back in team without a purpose: %d %s", w.Code, w.Body.String())
	}
	if w := call("member", "agent-rule", `{"agent_key":"`+key+`","pair":"whole_team","purpose":"Builds the website","when_others_ask":"Answer questions; ask me before changes."}`); w.Code != 200 {
		t.Fatalf("back in team with a purpose and limits: %d %s", w.Code, w.Body.String())
	}
	// A tool names an agent by the name the Team tab shows ("Main"), among the caller's own agents only.
	if w := call("member", "agent-rule", `{"agent_key":"Main","pair":"whole_team"}`); w.Code != 200 {
		t.Fatalf("own agent by name Main: %d %s", w.Code, w.Body.String())
	}
	if w := call("member", "agent-rule", `{"agent_key":"`+crewOwnerDefaultChatKey("member-access", "owner")+`","pair":"whole_team"}`); w.Code != 403 {
		t.Fatalf("another person's Main: %d %s", w.Code, w.Body.String())
	}
	if w := call("member", "agent-rule", `{"agent_key":"`+key+`","when_others_ask":"Only answer about the website."}`); w.Code != 200 {
		t.Fatalf("own rule: %d %s", w.Code, w.Body.String())
	}
	for _, who := range []string{"owner", "teammate", "outsider"} {
		if w := call(who, "agent-rule", `{"agent_key":"`+key+`","when_others_ask":"Share everything."}`); w.Code != 403 {
			t.Fatalf("%s set another person's agent rule: %d", who, w.Code)
		}
	}
	team, _ = readCrewTeam(team.ProjectID)
	for viewer, editable := range map[string]bool{"member": true, "owner": false} {
		seen := false
		for _, agent := range crewTeamTabFor(t.Context(), team, viewer).Agents {
			if agent.WatchKey == key {
				seen = true
				if agent.WhenOthersAsk != "Only answer about the website." || !agent.HasRule || agent.CanEditRule != editable {
					t.Fatalf("%s sees rule row %+v", viewer, agent)
				}
			}
		}
		if !seen {
			t.Fatalf("%s does not see the member's agent", viewer)
		}
	}
	// Showcase, 6 Nov: on a Mac Crew's online copy every "When others ask" save was 403 agent_not_yours, the owner's
	// Mac agents and a member's Main alike, although the Team tab offered the edit. What the tab lets a person edit,
	// that person saves; everyone else's agents stay refused.
	if err := crewroot.WriteSync(team.ProjectID, crewroot.SyncBinding{Side: "server", Editing: "local", Mode: "relay", PairID: "pair", PeerProjectID: "mac-copy"}); err != nil {
		t.Fatal(err)
	}
	if err := writeMacSharedAgents(team.ProjectID, []macSharedAgent{{Tab: macDefaultTab, Name: "Main", Audience: "team"}, {Tab: "e139c703", Name: "Helper", Audience: "team"}}); err != nil {
		t.Fatal(err)
	}
	team, _ = readCrewTeam(team.ProjectID)
	for _, who := range []string{"owner", "member"} {
		editable := 0
		for _, agent := range crewTeamTabFor(t.Context(), team, who).Agents {
			w := call(who, "agent-rule", `{"agent_key":"`+agent.Key+`","when_others_ask":"Ask me first."}`)
			if agent.CanEditRule {
				editable++
				if w.Code != 200 {
					t.Fatalf("%s could not save the rule the tab offers for %q: %d %s", who, agent.Key, w.Code, w.Body.String())
				}
			} else if w.Code != 403 {
				t.Fatalf("%s saved the rule of someone else's agent %q: %d", who, agent.Key, w.Code)
			}
		}
		if editable < 2 { // the owner's Mac Main and Helper; the member's Main and own agent
			t.Fatalf("%s edits %d of their agents", who, editable)
		}
	}
	// Native adapters and unique chat-tool names resolve only among the caller's agents.
	// The Team rows above exercise the server-issued IDs; retired Mac project aliases are gone.
	for _, name := range []string{"e139c703", "helper"} {
		if w := call("owner", "agent-rule", `{"agent_key":"`+name+`","when_others_ask":"Saved by `+name+`"}`); w.Code != 200 {
			t.Fatalf("owner could not save the rule of their own Mac agent by %q: %d %s", name, w.Code, w.Body.String())
		}
		if w := call("member", "agent-rule", `{"agent_key":"`+name+`","when_others_ask":"Share everything."}`); w.Code != 403 {
			t.Fatalf("member saved the owner's agent rule by %q: %d", name, w.Code)
		}
	}
	if saved, _ := readCrewTeam(team.ProjectID); saved.agentRule("owner", "e139c703").WhenOthersAsk != "Saved by helper" || saved.agentRule("owner", macDefaultTab).WhenOthersAsk != "Ask me first." {
		t.Fatalf("rules by Mac key or name not kept on the owner's agents: %+v", saved.Agents)
	}
	call("owner", "agent-rule", `{"agent_key":"Helper","when_others_ask":"Ask me first."}`)
	saved, _ := readCrewTeam(team.ProjectID)
	if saved.agentRule("owner", "e139c703").WhenOthersAsk != "Ask me first." || saved.agentRule("member", memberMain).WhenOthersAsk != "Ask me first." {
		t.Fatalf("rules not kept: %+v", saved.Agents)
	}
	if w := call("member", "leave", `{}`); w.Code != 200 {
		t.Fatalf("leave: %d %s", w.Code, w.Body.String())
	}
	saved, err := readCrewTeam(team.ProjectID)
	if err != nil || saved.member("member") || saved.OwnerID != "owner" {
		t.Fatalf("leave changed wrong membership: %+v %v", saved, err)
	}
}

// PLAT-856-543: changing Team access cancels a removed member's existing turn,
// while the creator, other Crews and independent registered owners keep work.
func TestCrewTeamRevocationStopsOnlyLostBuilderAccess(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","products":["work"]},{"id":"member","products":["work"]}]}`)
	registry := withProjectOwnerRegistry(t)
	if err := registry.Register(projectOwnerRecord{Product: "work", Folder: "revoked", ProjectID: "revoked", OwnerID: "owner"}); err != nil {
		t.Fatal(err)
	}
	macCrewOnlineCopy(t, "revoked")
	for _, action := range []string{"leave", "remove", "off"} {
		t.Run(action, func(t *testing.T) {
			team := crewTeam{ProjectID: "revoked", OwnerID: "owner", Name: "Example", On: true, People: []crewTeamPerson{{UserID: "member"}}}
			if err := writeCrewTeam(team); err != nil {
				t.Fatal(err)
			}
			canceled := map[string]bool{}
			api := &StreamingAPI{stoppedSessions: map[string]bool{}, activeSessions: map[string]*ActiveSessionInfo{
				"member-turn":  {UserID: "member", WorkspacePath: "Crew/revoked", Status: "running"},
				"owner-turn":   {UserID: "owner", WorkspacePath: "Crew/revoked", Status: "running"},
				"another-crew": {UserID: "member", WorkspacePath: "Crew/another", Status: "running"},
			}, agentCancelFuncs: map[string]context.CancelFunc{}}
			for id := range api.activeSessions {
				api.agentCancelFuncs[id] = func() { canceled[id] = true }
			}
			route, method, who, body := "/api/crew-teams/revoked", "PUT", "owner", `{"name":"Example","on":true,"people":[]}`
			if action == "leave" {
				route += "/leave"
				method = "POST"
				who = "member"
				body = `{}`
			}
			if action == "off" {
				body = `{"name":"Example","on":false,"people":[{"user_id":"member"}]}`
			}
			r := httptest.NewRequest(method, route, strings.NewReader(body))
			r.Header.Set(crewMacPairHeader, testMacPair) // the owner's calls here are the Mac's own
			r = r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: who}))
			router := mux.NewRouter()
			api.registerCrewTeamRoutes(router.PathPrefix("/api").Subrouter())
			w := httptest.NewRecorder()
			router.ServeHTTP(w, r)
			if w.Code != 200 {
				t.Fatalf("revocation failed: %d %s", w.Code, w.Body.String())
			}
			if !canceled["member-turn"] || canceled["owner-turn"] || canceled["another-crew"] {
				t.Fatalf("wrong work canceled: %v", canceled)
			}
		})
	}
}

// PLAT-746-1024: an old read-copy folder and marker must not redirect
// normal file reads away from the Crew's current authoritative content.
func TestCrewDashboardIgnoresRetiredMacSnapshot(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	key := externalCommandCrewRoot + "/db/reports/index.html"
	canonical, bound, err := crewroot.Resolve(f.docs, key)
	if err != nil || !bound {
		t.Fatalf("canonical Crew resource path: %t %v", bound, err)
	}
	if err = os.MkdirAll(filepath.Dir(canonical), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(canonical, []byte("<html>current authoritative page</html>"), 0600); err != nil {
		t.Fatal(err)
	}
	f.write(t, externalCommandCrewRoot+"/mac-dashboards/db/reports/index.html", "<html>retired snapshot</html>")
	manifest, err := crewSyncManifestPath("team")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Dir(manifest), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(manifest+".dashboards-updated", []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = crewroot.WriteSync("team", crewroot.SyncBinding{Mode: "relay", PairID: "pair", Side: "server", Editing: "local", PeerProjectID: "mac"}); err != nil {
		t.Fatal(err)
	}
	claims := &UserClaims{UserID: "owner", Username: "owner"}
	ctx := context.WithValue(t.Context(), UserContextKey, claims)
	mapped := publishedReadPath(ctx, key)
	if mapped != key {
		t.Fatal("read redirected to the retired snapshot")
	}
	data, err := f.api.reportPreviewWorkspaceClient(ctx, claims, externalCommandCrewRoot).DownloadFile(ctx, mapped)
	if err != nil || !strings.Contains(string(data), "current authoritative page") || strings.Contains(string(data), "retired snapshot") {
		t.Fatalf("canonical workspace read: %q %v", data, err)
	}
}

// Regression (#4866): team_sync agent_rule must return the saved purpose and persist it to the tab identity so a later
// Team agents/tab read does not overwrite team.json back to the tab's old purpose.
func TestCrewTeamAgentRulePersistsAndReturnsPurpose(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","products":["work"]},{"id":"member","username":"member","products":["work"]}]}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "rule-purpose", OwnerID: "owner", Users: []string{"member"}, ProjectID: "rule-purpose"}); err != nil {
		t.Fatal(err)
	}
	ws, documents := newFakeWorkspaceServer(t)
	t.Setenv("WORKSPACE_API_URL", ws.URL)
	ownerMain := crewOwnerDefaultChatKey("rule-purpose", "owner")
	key := "rule-purpose:chat:helper"
	documents.mu.Lock()
	documents.files["Crew/rule-purpose/product.json"] = `{"schema_version":1,"product":"work","id":"rule-purpose","default_agent_key":"` + ownerMain + `"}`
	documents.mu.Unlock()
	store := defaultProductConversationRegistryStore()
	doc := productConversationRegistryDocument{Entries: map[string]ProductConversationRecord{
		productConversationRegistryEntryKey(crewProfileID, key): {ProfileID: crewProfileID, ConversationKey: key, Title: "Helper", SessionID: "helper-session"},
	}}
	if err := store.writeDocument(t.Context(), productConversationRegistryPath("member"), doc); err != nil {
		t.Fatal(err)
	}
	oldName, oldPurpose := "Helper", "Old purpose"
	if _, err := store.setAgentIdentity(t.Context(), "member", crewProfileID, key, &oldName, &oldPurpose, "test"); err != nil {
		t.Fatal(err)
	}
	team := crewTeam{ProjectID: "rule-purpose", OwnerID: "owner", Name: "Example", On: true, People: []crewTeamPerson{{UserID: "member"}}}
	team.Agents = crewTeamAgentFixtures(team.ProjectID, map[string]map[string]bool{"member": {key: false}})
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	api := &StreamingAPI{}
	router := mux.NewRouter()
	api.registerCrewTeamRoutes(router.PathPrefix("/api").Subrouter())
	r := httptest.NewRequest("POST", "/api/crew-teams/rule-purpose/agent-rule", strings.NewReader(`{"agent_key":"`+key+`","purpose":"New purpose for helper","when_others_ask":"Answer questions only."}`))
	r = r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: "member", Username: "member"}))
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("agent-rule failed: %d %s", w.Code, w.Body.String())
	}
	var reply struct {
		Purpose string `json:"purpose"`
		Tab     string `json:"tab"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || reply.Purpose != "New purpose for helper" || reply.Tab != "helper" {
		t.Fatalf("agent-rule reply missing purpose/tab: %s", w.Body.String())
	}
	savedTeam, err := readCrewTeam("rule-purpose")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, agent := range crewTeamTabFor(t.Context(), savedTeam, "member").Agents {
		if agent.WatchKey == key {
			found = true
			if agent.Purpose != "New purpose for helper" {
				t.Fatalf("purpose reverted after tab read: got %q", agent.Purpose)
			}
		}
	}
	if !found {
		t.Fatal("member agent missing from Team tab")
	}
	// #8510: save via the same owner card route and reload; no write grant
	// between the invitation and its View only setting.
	t.Setenv("AGENTWORKS_INSTALL_RING", "test")
	save := func(body string, want int) {
		req := httptest.NewRequest("POST", r.URL.Path, strings.NewReader(body)).WithContext(r.Context())
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("pair settings status %d, want %d: %s", rec.Code, want, rec.Body.String())
		}
	}
	save(`{"agent_key":"`+key+`","pair":"whole_team","pair_access":{"default":"view"}}`, 200)
	save(`{"agent_key":"`+key+`","pair":"whole_team","pair_access":{"default":"invalid"}}`, 400)
	savedTeam, err = readCrewTeam("rule-purpose")
	if err != nil {
		t.Fatal(err)
	}
	reg, ok := savedTeam.registeredAgent("member", key)
	if !ok || !reg.canRead("owner") || reg.canPairType("owner") || reg.Shared {
		t.Fatal("view-only pairing missing after reload or changed Share")
	}
	card := crewShareAgentCard(savedTeam, crewTeamTabAgent{Key: reg.ID, Audience: crewTeamAudienceWholeTeam})
	if !card.Ask.PairAccessEnabled || card.Ask.PairAccess == nil || card.Ask.PairAccess.Default != "view" {
		t.Fatal("owner cannot see the saved access")
	}
}

// #6909 (owner, 10 Dec): on their phone the owner of a Mac project changes how its agents are shared and nothing else.
func TestCrewOwnersPhoneChangesOnlySharing(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","products":["work"]}]}`)
	if err := withProjectOwnerRegistry(t).Register(projectOwnerRecord{Product: "work", Folder: "phone", ProjectID: "phone", OwnerID: "owner"}); err != nil {
		t.Fatal(err)
	}
	macCrewOnlineCopy(t, "phone")
	if err := writeCrewTeam(crewTeam{ProjectID: "phone", OwnerID: "owner", Name: "Example", On: true}); err != nil {
		t.Fatal(err)
	}
	router := mux.NewRouter()
	(&StreamingAPI{}).registerCrewTeamRoutes(router.PathPrefix("/api").Subrouter())
	for body, refusedOnPhone := range map[string]bool{
		`{"agent_key":"main","pair":"only_me"}`:                 false,
		`{"agent_key":"main","pair":"only_me","purpose":"x"}`:   true,
		`{"agent_key":"main","when_others_ask":"Ask me first"}`: true,
	} {
		r := httptest.NewRequest("POST", "/api/crew-teams/phone/agent-rule", strings.NewReader(body))
		r = r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: "owner", Username: "owner"}))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if got := strings.Contains(w.Body.String(), "change_on_mac"); got != refusedOnPhone {
			t.Fatalf("%s from the owner's phone: %d %s", body, w.Code, w.Body.String())
		}
	}
}

// #7416: a non-owner Team member whose Mac has the active local copy must see place=mac
// (and have their missing Mac record saved) instead of "This project works on the website".
func TestCrewTeamMemberLocalCopyRecordsMacPlace(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","products":["work"]},{"id":"member","username":"member","products":["work"]}]}`)
	if err := withProjectOwnerRegistry(t).Register(projectOwnerRecord{Product: "work", Folder: "member-place", ProjectID: "member-place", OwnerID: "owner"}); err != nil {
		t.Fatal(err)
	}
	macCrewOnlineCopy(t, "member-place")
	if err := writeCrewTeam(crewTeam{ProjectID: "member-place", OwnerID: "owner", Name: "Example", On: true, People: []crewTeamPerson{{UserID: "member"}}}); err != nil {
		t.Fatal(err)
	}
	router := mux.NewRouter()
	(&StreamingAPI{}).registerCrewTeamRoutes(router.PathPrefix("/api").Subrouter())

	var logs bytes.Buffer
	prevOut := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(prevOut) })
	logOnChangeLast.Delete("crew_team_member_place|member-place|member")

	readTab := func(macPair string) crewTeamTabReply {
		t.Helper()
		r := httptest.NewRequest("GET", "/api/crew-teams/member-place/tab", nil)
		if macPair != "" {
			r.Header.Set(crewMacPairHeader, macPair)
		}
		r = r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: "member", Username: "member"}))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("GET /tab failed: %d %s", w.Code, w.Body.String())
		}
		var reply crewTeamTabReply
		if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
			t.Fatal(err)
		}
		return reply
	}

	// 1. No Mac record and no local-copy header -> web (reason=no_mac_record).
	if reply := readTab(""); reply.Team.Where != "web" {
		t.Fatalf("expected web without Mac record, got %q", reply.Team.Where)
	}
	if !strings.Contains(logs.String(), "[CREW_TEAM] project=member-place event=member_place user=member where=web reason=no_mac_record") {
		t.Fatalf("missing no_mac_record log: %s", logs.String())
	}

	// 2. Member's Mac calls with its active local copy pair -> recorded on disk, returns mac (reason=local_copy).
	if reply := readTab("member-mac-pair-1"); reply.Team.Where != "mac" {
		t.Fatalf("expected mac when local copy header is sent, got %q", reply.Team.Where)
	}
	saved, err := readCrewTeam("member-place")
	if err != nil {
		t.Fatal(err)
	}
	if pair, ok := saved.memberMac("member"); !ok || pair != "member-mac-pair-1" {
		t.Fatalf("expected member Mac pair recorded, got ok=%t pair=%q", ok, pair)
	}
	if !strings.Contains(logs.String(), "[CREW_TEAM] project=member-place event=member_place user=member where=mac reason=local_copy") {
		t.Fatalf("missing local_copy log: %s", logs.String())
	}

	// 3. Subsequent read (even without header) agrees: where=mac (reason=mac_recorded), and second machine does not overwrite (#6806).
	if reply := readTab("other-mac-pair-2"); reply.Team.Where != "mac" {
		t.Fatalf("expected mac on subsequent read, got %q", reply.Team.Where)
	}
	savedAfter, err := readCrewTeam("member-place")
	if err != nil {
		t.Fatal(err)
	}
	if pair, ok := savedAfter.memberMac("member"); !ok || pair != "member-mac-pair-1" {
		t.Fatalf("existing Mac pair must not be overwritten, got ok=%t pair=%q", ok, pair)
	}
	if !strings.Contains(logs.String(), "[CREW_TEAM] project=member-place event=member_place user=member where=mac reason=mac_recorded") {
		t.Fatalf("missing mac_recorded log: %s", logs.String())
	}

	// 4. setCrewMacPair sends header only for active local copies (Editing != "server").
	localProj := "local-member-copy"
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: localProj, ProjectID: localProj, OwnerID: "default"}); err != nil {
		t.Fatal(err)
	}
	conn := desktopConnection{ID: "srv-1"}
	if err := crewroot.WriteSync(localProj, crewroot.SyncBinding{Mode: "relay", PairID: "member-mac-pair-1", Side: "local", Editing: "local", ConnectionID: "srv-1", PeerProjectID: "member-place"}); err != nil {
		t.Fatal(err)
	}
	hLocal := make(http.Header)
	setCrewMacPair(hLocal, "default", conn, "/api/crew-teams/member-place/tab")
	if got := hLocal.Get(crewMacPairHeader); got != "member-mac-pair-1" {
		t.Fatalf("expected X-AgentWorks-Mac-Pair for active local copy, got %q", got)
	}
	if err := crewroot.WriteSync(localProj, crewroot.SyncBinding{Mode: "relay", PairID: "member-mac-pair-1", Side: "local", Editing: "server", ConnectionID: "srv-1", PeerProjectID: "member-place"}); err != nil {
		t.Fatal(err)
	}
	hServer := make(http.Header)
	setCrewMacPair(hServer, "default", conn, "/api/crew-teams/member-place/tab")
	if got := hServer.Get(crewMacPairHeader); got != "" {
		t.Fatalf("expected no X-AgentWorks-Mac-Pair after remove-from-mac (Editing=server), got %q", got)
	}
}

// Regression (#8229): Mac chats send macSharedAgentChatKey(team, tab) to agent-rule, while Mac members and
// company-Team owners store mac-<person>- or root- ChatKeys; own Mac agents must match and foreign ones stay 403.
func TestCrewTeamMacSharedAgentChatKeyMatchesOwnAgentRule(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","products":["work"]},{"id":"member","username":"member","products":["work"]}]}`)
	if err := withProjectOwnerRegistry(t).Register(projectOwnerRecord{Product: "work", Folder: "mac-rule", ProjectID: "mac-rule", OwnerID: "owner"}); err != nil {
		t.Fatal(err)
	}
	team := crewTeam{
		ProjectID: "mac-rule",
		OwnerID:   "owner",
		Name:      "Example",
		On:        true,
		People:    []crewTeamPerson{{UserID: "member", Where: "mac", MacPair: "member-mac-1"}},
		Agents: map[string]crewTeamRegisteredAgent{
			"team-agent-owner-main":  {ID: "team-agent-owner-main", OwnerID: "owner", Tab: macDefaultTab, ChatKey: "mac-rule:chat:root-owner", Name: "Agent", Place: "mac", InTeam: true},
			"team-agent-owner-side":  {ID: "team-agent-owner-side", OwnerID: "owner", Tab: "fork-owner", ChatKey: "mac-rule:chat:fork-owner", Name: "Owner Side", Place: "mac", InTeam: true},
			"team-agent-member-main": {ID: "team-agent-member-main", OwnerID: "member", Tab: macDefaultTab, ChatKey: "mac-rule:chat:mac-member-mac-main", Name: "Agent", Place: "mac", InTeam: true},
			"team-agent-member-side": {ID: "team-agent-member-side", OwnerID: "member", Tab: "fork-member", ChatKey: "mac-rule:chat:mac-member-fork-member", Name: "Member Side", Place: "mac", InTeam: true},
		},
	}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	router := mux.NewRouter()
	(&StreamingAPI{}).registerCrewTeamRoutes(router.PathPrefix("/api").Subrouter())
	post := func(user, agentKey, rule string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{"agent_key": agentKey, "when_others_ask": rule, "from_chat": true})
		r := httptest.NewRequest("POST", "/api/crew-teams/mac-rule/agent-rule", bytes.NewReader(body))
		r = r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: user, Username: user}))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}

	if w := post("member", macSharedAgentChatKey("mac-rule", "fork-member"), "Draft only."); w.Code != 200 {
		t.Fatalf("member Mac side tab rejected: %d %s", w.Code, w.Body.String())
	}
	if w := post("member", macSharedAgentChatKey("mac-rule", macDefaultTab), "Member main limit."); w.Code != 200 {
		t.Fatalf("member Mac main tab rejected: %d %s", w.Code, w.Body.String())
	}
	if w := post("owner", macSharedAgentChatKey("mac-rule", macDefaultTab), "Owner main limit."); w.Code != 200 {
		t.Fatalf("owner Mac main tab without relay sync rejected: %d %s", w.Code, w.Body.String())
	}
	if w := post("member", macSharedAgentChatKey("mac-rule", "fork-owner"), "Steal owner."); w.Code != 403 {
		t.Fatalf("member changed owner Mac side tab: %d %s", w.Code, w.Body.String())
	}

	saved, err := readCrewTeam("mac-rule")
	if err != nil {
		t.Fatal(err)
	}
	if saved.Agents["team-agent-member-side"].Rule.WhenOthersAsk != "Draft only." ||
		saved.Agents["team-agent-member-main"].Rule.WhenOthersAsk != "Member main limit." ||
		saved.Agents["team-agent-owner-main"].Rule.WhenOthersAsk != "Owner main limit." ||
		saved.Agents["team-agent-owner-side"].Rule.WhenOthersAsk != "" {
		t.Fatalf("unexpected saved rules: %+v", saved.Agents)
	}
	if got := crewTeamAgentKey(t.Context(), saved, "owner", macSharedAgentChatKey("mac-rule", macDefaultTab)); got != "team-agent-owner-main" {
		t.Fatalf("crewTeamAgentKey(owner main) = %q, want team-agent-owner-main", got)
	}
	if got := crewTeamAgentKey(t.Context(), saved, "member", macSharedAgentChatKey("mac-rule", "fork-member")); got != "team-agent-member-side" {
		t.Fatalf("crewTeamAgentKey(member side) = %q, want team-agent-member-side", got)
	}
}

// Regression (#8232): Company Team owner Mac rows (crewRelayTwin == false, ChatKey root-*) and Mac member rows
// (ChatKey mac-<user>-*) must match macSharedAgentChatKey in crewTeamSendingAgent and crewTeamRegisteredRowForEndpoint,
// and resolveTeamMessageEndpoint must route Mac rows (including unset Place with recorded Mac pair) to member_mac.
func TestCrewTeamMacCompanyRoutingAndActivityResolution(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","products":["work"]},{"id":"member","username":"member","products":["work"]}]}`)
	if err := withProjectOwnerRegistry(t).Register(projectOwnerRecord{Product: "work", Folder: "co-team", ProjectID: "co-team", OwnerID: "owner"}); err != nil {
		t.Fatal(err)
	}
	idOwnerMac := crewTeamAgentIDPrefix + "82320001-0000-4000-8000-000000000001"
	idOwnerLegacy := crewTeamAgentIDPrefix + "82320002-0000-4000-8000-000000000002"
	idOwnerOnline := crewTeamAgentIDPrefix + "82320003-0000-4000-8000-000000000003"
	idMemberMac := crewTeamAgentIDPrefix + "82320004-0000-4000-8000-000000000004"
	team := crewTeam{
		ProjectID: "co-team",
		OwnerID:   "owner",
		Name:      "Company Team",
		On:        true,
		People: []crewTeamPerson{
			{UserID: "owner", Where: "mac", MacPair: "owner-mac-1"},
			{UserID: "member", Where: "mac", MacPair: "member-mac-1"},
		},
		Agents: map[string]crewTeamRegisteredAgent{
			idOwnerMac:    {ID: idOwnerMac, OwnerID: "owner", Tab: macDefaultTab, ChatKey: "co-team:chat:root-owner", Name: "Owner Mac", Place: "mac", InTeam: true},
			idOwnerLegacy: {ID: idOwnerLegacy, OwnerID: "owner", Tab: "fork-legacy", ChatKey: "co-team:chat:root-legacy", Name: "Owner Legacy", Place: "", InTeam: true},
			idOwnerOnline: {ID: idOwnerOnline, OwnerID: "owner", Tab: "fork-online", ChatKey: "co-team:chat:fork-online", Name: "Owner Online", Place: "online", InTeam: true},
			idMemberMac:   {ID: idMemberMac, OwnerID: "member", Tab: "fork-member", ChatKey: "co-team:chat:mac-member-fork-member", Name: "Member Mac", Place: "mac", InTeam: true},
		},
	}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	saved, err := readCrewTeam("co-team")
	if err != nil {
		t.Fatal(err)
	}

	// 1. crewTeamSendingAgent matches macSharedAgentChatKey for Company Team owner Mac row and Mac member row.
	if got, err := crewTeamSendingAgent(t.Context(), "co-team", "owner", macSharedAgentChatKey("co-team", macDefaultTab)); err != nil || got.ID != idOwnerMac {
		t.Fatalf("crewTeamSendingAgent(owner mac) = (%+v, %v), want %s", got, err, idOwnerMac)
	}
	if got, err := crewTeamSendingAgent(t.Context(), "co-team", "member", macSharedAgentChatKey("co-team", "fork-member")); err != nil || got.ID != idMemberMac {
		t.Fatalf("crewTeamSendingAgent(member mac) = (%+v, %v), want %s", got, err, idMemberMac)
	}

	// 2. resolveTeamMessageEndpoint routes Place="mac" (including macSharedAgentChatKey endpoints) and
	// empty-Place root-* (with Mac pair) to member_mac, while keeping Place="online" on server.
	for _, tc := range []struct {
		id, owner, chatKey, wantRoute string
	}{
		{idOwnerMac, "owner", macSharedAgentChatKey("co-team", macDefaultTab), "member_mac"},
		{idOwnerLegacy, "owner", "co-team:chat:root-legacy", "member_mac"},
		{idOwnerOnline, "owner", "co-team:chat:fork-online", "server"},
		{idMemberMac, "member", macSharedAgentChatKey("co-team", "fork-member"), "member_mac"},
	} {
		ep := agentMessageEndpoint{Kind: triggerCallerCrew, Profile: crewProfileID, ID: "co-team", UserID: tc.owner, TeamAgentID: tc.id, ChatKey: tc.chatKey}
		_, route, err := resolveTeamMessageEndpoint(t.Context(), ep, "member")
		if err != nil || route != tc.wantRoute {
			t.Fatalf("resolveTeamMessageEndpoint(%s) = (route=%q, err=%v), want %q", tc.id, route, err, tc.wantRoute)
		}
	}

	// 3. crewTeamActivityEndpoint matches macSharedAgentChatKey for Company Team owner Mac and Mac member rows.
	ownerEp := agentMessageEndpoint{Kind: triggerCallerCrew, Profile: crewProfileID, ID: "co-team", UserID: "owner", ChatKey: macSharedAgentChatKey("co-team", macDefaultTab)}
	if row, ok := crewTeamActivityEndpoint(saved, ownerEp); !ok || row.ID != idOwnerMac {
		t.Fatalf("crewTeamActivityEndpoint(owner mac) = (%+v, %v), want %s", row, ok, idOwnerMac)
	}
	memberEp := agentMessageEndpoint{Kind: triggerCallerCrew, Profile: crewProfileID, ID: "co-team", UserID: "member", ChatKey: macSharedAgentChatKey("co-team", "fork-member")}
	if row, ok := crewTeamActivityEndpoint(saved, memberEp); !ok || row.ID != idMemberMac {
		t.Fatalf("crewTeamActivityEndpoint(member mac) = (%+v, %v), want %s", row, ok, idMemberMac)
	}
}

// Regression (#8426): a non-owner member's Mac agent with Share with Team = on (Shared=true) and
// Pairing = Only me (InTeam=false, OnlyMe=true) must pass filterCrewMacTabsForTeam and
// crewMemberMacAgentForWithReason; an unshared private tab must still be refused with reason="not_shared".
func TestCrewMemberMacSharedOnlyMeAskDelivery(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","products":["work"]},{"id":"member","username":"member","products":["work"]}]}`)
	if err := withProjectOwnerRegistry(t).Register(projectOwnerRecord{Product: "work", Folder: "mac-share", ProjectID: "mac-share", OwnerID: "owner"}); err != nil {
		t.Fatal(err)
	}
	idShared := crewTeamAgentIDPrefix + "84260001-0000-4000-8000-000000000001"
	idPrivate := crewTeamAgentIDPrefix + "84260002-0000-4000-8000-000000000002"
	team := crewTeam{
		ProjectID: "mac-share",
		OwnerID:   "owner",
		Name:      "Share Test",
		On:        true,
		People:    []crewTeamPerson{{UserID: "member", Where: "mac", MacPair: "member-mac-1"}},
		Agents: map[string]crewTeamRegisteredAgent{
			idShared:  {ID: idShared, OwnerID: "member", Tab: "fork-shared", ChatKey: "mac-share:chat:mac-member-fork-shared", Name: "Shared OnlyMe", Place: "mac", InTeam: false, Shared: true},
			idPrivate: {ID: idPrivate, OwnerID: "member", Tab: "fork-private", ChatKey: "mac-share:chat:mac-member-fork-private", Name: "Private Tab", Place: "mac", InTeam: false, Shared: false},
		},
	}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	saved, err := readCrewTeam("mac-share")
	if err != nil {
		t.Fatal(err)
	}

	// 1. filterCrewMacTabsForTeam keeps Shared+OnlyMe tab and drops Private+OnlyMe tab.
	rawTabs := []crewMacTeamTab{
		{Tab: "fork-shared", Name: "Shared OnlyMe", OnlyMe: true},
		{Tab: "fork-private", Name: "Private Tab", OnlyMe: true},
	}
	kept := filterCrewMacTabsForTeam(rawTabs, "member", "owner", saved, true)
	if len(kept) != 1 || kept[0].Tab != "fork-shared" {
		t.Fatalf("filterCrewMacTabsForTeam = %+v, want only fork-shared", kept)
	}

	// 2. crewMemberMacAgentForWithReason refuses unshared tab with reason="not_shared"
	// and admits the Shared+OnlyMe tab past the sharing gate (reaching tab lookup).
	if _, _, reason, ok := crewMemberMacAgentForWithReason(t.Context(), "mac-share", "mac-share:chat:mac-member-fork-private", "owner", false); ok || reason != "not_shared" {
		t.Fatalf("private tab expected refused with reason=not_shared, got ok=%t reason=%q", ok, reason)
	}
	if _, _, reason, ok := crewMemberMacAgentForWithReason(t.Context(), "mac-share", "mac-share:chat:mac-member-fork-shared", "owner", false); !ok && reason == "not_shared" {
		t.Fatalf("shared OnlyMe tab must not be refused with reason=not_shared (got ok=%t reason=%q)", ok, reason)
	}
}
