package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// #8644 end to end over the real Team routes, for people with no chats: the owner saves a plan (featuring only an
// agent the whole Team can ask), a newly added person is in at once (company Teams), a retried accept is the same
// answer, the newcomer reads the first task, setup and the featured agent, and someone removed reads nothing.
func TestTeamOnboardingFlowForZeroChatInvitee(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("AGENTWORKS_INSTALL_RING", "test")
	t.Setenv("MULTI_USER_MODE", "true")
	crewTeamTestDocs(t, "team-test", "team-test")
	ws, _ := newFakeWorkspaceServer(t)
	t.Setenv("WORKSPACE_API_URL", ws.URL)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","can_create":true,"products":["work"]},{"id":"newbie","username":"newbie","can_create":true,"products":["work"]},{"id":"late","username":"late","can_create":true,"products":["work"]}]}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "team-test", OwnerID: "owner", ProjectID: "team-test"}); err != nil {
		t.Fatal(err)
	}
	if err := crewroot.WriteSync("team-test", crewroot.SyncBinding{Mode: "relay", PairID: "owner-pair", Side: "server", Editing: "local", PeerProjectID: "mac-crew"}); err != nil {
		t.Fatal(err)
	}
	api := &StreamingAPI{}
	router := mux.NewRouter()
	api.registerCrewTeamRoutes(router.PathPrefix("/api").Subrouter())
	call := func(user, method, route, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, route, strings.NewReader(body))
		r.Header.Set(crewMacPairHeader, "owner-pair")
		if team, err := readCrewTeam("team-test"); err == nil && !r.URL.Query().Has("folder_id") {
			q := r.URL.Query()
			q.Set("folder_id", team.Folder.ID)
			r.URL.RawQuery = q.Encode()
		}
		r = r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: user, Username: user}))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	decode := func(w *httptest.ResponseRecorder, out any) {
		t.Helper()
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatalf("decode %d %s: %v", w.Code, w.Body.String(), err)
		}
	}
	base := "/api/crew-teams/team-test"
	if w := call("owner", "PUT", base, `{"name":"Example","on":true,"people":[{"user_id":"newbie"},{"user_id":"late"}],"folder":{"folders":[{"path":"team"}]}}`); w.Code != 200 {
		t.Fatalf("owner config: %d %s", w.Code, w.Body.String())
	}
	// One agent the whole Team can ask (Share), plus one only its owner uses: only the first may be introduced.
	team := mustReadCrewTeam(t, "team-test")
	team.Agents = crewTeamAgentFixtures("team-test", map[string]map[string]bool{"owner": {"guide": false, "notes": false}})
	for id, a := range team.Agents {
		a.Name, a.Purpose, a.Shared = "Notes", "Personal notes", false
		if a.Tab == "guide" {
			a.Name, a.Purpose, a.Shared = "Guide", "Project questions", true
		}
		team.Agents[id] = a
	}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}

	type plan struct {
		FirstTask  string                `json:"first_task"`
		Featured   []string              `json:"featured"`
		Agents     []crewOnboardingAgent `json:"agents"`
		Candidates []crewOnboardingAgent `json:"candidates"`
		Saved      bool                  `json:"saved"`
		CanEdit    bool                  `json:"can_edit"`
		Setup      bool                  `json:"setup"`
	}
	var owner plan
	decode(call("owner", "POST", base+"/checklists", `{"action":"onboarding"}`), &owner)
	if !owner.CanEdit || len(owner.Candidates) != 1 || owner.Candidates[0].Name != "Guide" {
		t.Fatalf("owner draft: %+v", owner)
	}
	guide := owner.Candidates[0].ID
	// A desktop tool call must reach the handler with both fields intact.
	// First clear the default recommendation so reverting to it can't mask a lost list.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set(crewMacPairHeader, "owner-pair")
		q := r.URL.Query()
		q.Set("folder_id", team.Folder.ID)
		r.URL.RawQuery = q.Encode()
		router.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: "owner", Username: "owner"})))
	}))
	defer srv.Close()
	conn := &desktopConnection{ID: "test", Server: srv.URL}
	for _, ids := range [][]any{{}, {guide}} {
		raw, err := api.crewChecklistChat(context.Background(), &UserClaims{UserID: "owner"}, conn, "mac-crew", "team-test", "session", "", "", false, "onboarding_save", map[string]any{
			"first_task": "Run the checkout test", "featured": ids, "owner": "ignored",
		})
		if err != nil {
			t.Fatal(err)
		}
		var saved plan
		if err := json.Unmarshal([]byte(raw), &saved); err != nil || !saved.Saved || saved.FirstTask != "Run the checkout test" || len(saved.Featured) != len(ids) {
			t.Fatalf("desktop save: %+v, %v", saved, err)
		}
	}

	// Company Teams (on everywhere) put added people in at once: nothing to accept, no invitation listed (#8127).
	// A repeated accept from an interrupted join is the same answer, not an error.
	var listed struct {
		Invites []json.RawMessage `json:"invites"`
	}
	decode(call("newbie", "GET", "/api/crew-teams", ""), &listed)
	if len(listed.Invites) != 0 {
		t.Fatalf("company Teams: an added person still has an invitation: %s", mustJSON(t, listed))
	}
	for i := 0; i < 2; i++ {
		if w := call("newbie", "POST", base+"/invite", `{"accept":true}`); w.Code != 200 {
			t.Fatalf("accept %d: %d %s", i, w.Code, w.Body.String())
		}
	}
	var mine plan
	decode(call("newbie", "POST", base+"/checklists", `{"action":"onboarding"}`), &mine)
	if mine.FirstTask != "Run the checkout test" || !mine.Setup || len(mine.Agents) != 1 || mine.Agents[0].ID != guide {
		t.Fatalf("newcomer onboarding: %+v", mine)
	}

	if w := call("late", "POST", base+"/checklists", `{"action":"onboarding"}`); w.Code != 200 {
		t.Fatalf("a Team member could not read the onboarding: %d %s", w.Code, w.Body.String())
	}
	// Removed from the Team: no onboarding, no plan.
	if w := call("owner", "PUT", base, `{"name":"Example","on":true,"people":[{"user_id":"newbie"}],"folder":{"folders":[{"path":"team"}]}}`); w.Code != 200 {
		t.Fatalf("remove: %d %s", w.Code, w.Body.String())
	}
	if w := call("late", "POST", base+"/checklists", `{"action":"onboarding"}`); w.Code == 200 {
		t.Fatalf("a removed person still reads the onboarding: %s", w.Body.String())
	}
}

// #8644: on an online project, a project User gets the short path (setup=false, can_edit=false, no candidates) and
// onboarding_save is refused with 403, while a co-owner can edit the plan; also checks the zero-agents draft and
// server-decided access badges (type / view / ask / empty).
func TestTeamOnboardingProjectUserShortPathAndEditGuard(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("AGENTWORKS_INSTALL_RING", "test")
	t.Setenv("MULTI_USER_MODE", "true")
	const project = "online-team-test"
	crewTeamTestDocs(t, project, project)
	ws, _ := newFakeWorkspaceServer(t)
	t.Setenv("WORKSPACE_API_URL", ws.URL)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","can_create":true,"products":["work"]},{"id":"coowner","username":"coowner","can_create":true,"products":["work"]},{"id":"puser","username":"puser","can_create":true,"products":["work"]}]}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: project, OwnerID: "owner", ProjectID: project}); err != nil {
		t.Fatal(err)
	}
	if _, err := defaultProjectOwners().AddCoOwner("work", project, "coowner"); err != nil {
		t.Fatal(err)
	}
	if _, err := defaultProjectOwners().AddUser("work", project, "puser"); err != nil {
		t.Fatal(err)
	}
	if err := writeCrewTeam(crewTeam{ProjectID: project, OwnerID: "owner", On: true, People: []crewTeamPerson{}, Folder: crewTeamFolder{ID: "f-online", Folders: []string{"team"}}}); err != nil {
		t.Fatal(err)
	}
	api := &StreamingAPI{}
	router := mux.NewRouter()
	api.registerCrewTeamRoutes(router.PathPrefix("/api").Subrouter())
	call := func(user, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("POST", "/api/crew-teams/"+project+"/checklists", strings.NewReader(body))
		r = r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: user, Username: user}))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	type plan struct {
		FirstTask  string                `json:"first_task"`
		Agents     []crewOnboardingAgent `json:"agents"`
		Candidates []crewOnboardingAgent `json:"candidates"`
		Saved      bool                  `json:"saved"`
		CanEdit    bool                  `json:"can_edit"`
		Setup      bool                  `json:"setup"`
		Welcome    bool                  `json:"welcome"`
	}
	decode := func(w *httptest.ResponseRecorder) plan {
		t.Helper()
		if w.Code != 200 {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
		var out plan
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return out
	}

	// Zero-agents draft: concrete fallback first task, empty agents/candidates.
	draft := decode(call("owner", `{"action":"onboarding"}`))
	if draft.FirstTask == "" || len(draft.Agents) != 0 || len(draft.Candidates) != 0 || !draft.CanEdit || !draft.Setup || draft.Welcome {
		t.Fatalf("owner zero-agent draft: %+v", draft)
	}
	// Co-owner gets setup=true, can_edit=true, welcome=true and can save the plan.
	coView := decode(call("coowner", `{"action":"onboarding"}`))
	if !coView.CanEdit || !coView.Setup || !coView.Welcome {
		t.Fatalf("co-owner view: %+v", coView)
	}
	coSaved := decode(call("coowner", `{"action":"onboarding_save","first_task":"Check the project dashboard","featured":[]}`))
	if !coSaved.Saved || coSaved.FirstTask != "Check the project dashboard" {
		t.Fatalf("co-owner save: %+v", coSaved)
	}
	// Project User gets the short path (setup=false, can_edit=false, no candidates) and cannot overwrite the plan.
	userView := decode(call("puser", `{"action":"onboarding"}`))
	if userView.Setup || userView.CanEdit || !userView.Welcome || userView.Candidates != nil || userView.FirstTask != "Check the project dashboard" {
		t.Fatalf("project User view: %+v", userView)
	}
	if w := call("puser", `{"action":"onboarding_save","first_task":"Tampered task","featured":[]}`); w.Code != 403 {
		t.Fatalf("project User save = %d %s, want 403", w.Code, w.Body.String())
	}
	after := decode(call("owner", `{"action":"onboarding"}`))
	if after.FirstTask != "Check the project dashboard" {
		t.Fatalf("plan changed after refused save: %+v", after)
	}

	// Server-decided access badges on Team tab rows.
	rows := []crewTeamTabAgent{
		{ID: "mine", Mine: true, CanPairWrite: true},
		{ID: "writer", CanPairWrite: true, ChatInvited: true, CanMessage: true},
		{ID: "viewer", ChatInvited: true, CanMessage: true},
		{ID: "asker", CanMessage: true},
		{ID: "closed"},
	}
	crewTeamTabAccess(project, "puser", rows)
	want := []string{"", "type", "view", "ask", ""}
	for i, w := range want {
		if rows[i].Access != w {
			t.Fatalf("row %s access = %q, want %q", rows[i].ID, rows[i].Access, w)
		}
	}
}
