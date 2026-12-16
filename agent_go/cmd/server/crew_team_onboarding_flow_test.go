package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// #8644 end to end over the real Team routes, for people with no chats: the owner saves a plan, a fresh invitee sees
// it on the invitation (names and purposes only), accepts, retries the accept without an error, and reads their
// onboarding (first task, setup steps) and each agent's access. A revoked invitation can't be accepted and shows no
// plan. Featuring grants nothing: the newcomer's access to the agent comes only from its existing sharing.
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
	// Servers with company Teams add people at once; where people are still invited (that flag off), they start as
	// invited, which is the path tested here.
	for i := range team.People {
		team.People[i].Invited = true
	}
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
	if w := call("owner", "POST", base+"/checklists", `{"action":"onboarding_save","first_task":"Run the checkout test","featured":["`+guide+`"]}`); w.Code != 200 {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}

	// The invitation shows the plan before joining, without any chat.
	var listed struct {
		Invites []struct {
			ProjectID  string              `json:"project_id"`
			Onboarding *crewTeamInvitePlan `json:"onboarding"`
		} `json:"invites"`
	}
	decode(call("newbie", "GET", "/api/crew-teams", ""), &listed)
	if len(listed.Invites) != 1 || listed.Invites[0].Onboarding == nil || listed.Invites[0].Onboarding.FirstTask != "Run the checkout test" || len(listed.Invites[0].Onboarding.Agents) != 1 {
		t.Fatalf("invite preview: %s", mustJSON(t, listed))
	}
	// Before accepting there is no onboarding to read: the plan on the invitation is all they see.
	if w := call("newbie", "POST", base+"/checklists", `{"action":"onboarding"}`); w.Code == 200 {
		t.Fatalf("an invited person read the Team's onboarding before joining: %s", w.Body.String())
	}

	// Accept, then retry the accept (an interrupted join): the same answer, never an error.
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

	// Revoked before accepting: refused, and nothing is listed for them.
	if w := call("owner", "PUT", base, `{"name":"Example","on":true,"people":[{"user_id":"newbie"}],"folder":{"folders":[{"path":"team"}]}}`); w.Code != 200 {
		t.Fatalf("revoke: %d %s", w.Code, w.Body.String())
	}
	if w := call("late", "POST", base+"/invite", `{"accept":true}`); w.Code != 404 || !strings.Contains(w.Body.String(), "Nothing was connected") {
		t.Fatalf("revoked accept: %d %s", w.Code, w.Body.String())
	}
	decode(call("late", "GET", "/api/crew-teams", ""), &listed)
	if len(listed.Invites) != 0 {
		t.Fatalf("a revoked invitation is still listed: %s", mustJSON(t, listed))
	}
}
