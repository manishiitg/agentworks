package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/mux"
)

// #8241 D1/D4 on a Mac chat (a Remote Control session is one): someone who may only ask it ("Let the Team ask it")
// never answers its approvals or types in it, and a paired teammate's message held while the Mac is off is dropped
// at delivery once they are no longer paired.
func TestCrewMacChatShareAskersNeverApproveAndHeldPairRechecks(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"alex","role":"member","products":["work"]},
		{"id":"priya","username":"priya","role":"member","products":["work"]}
	]}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "rc-proj", OwnerID: "owner", ProjectID: "rc-proj"}); err != nil {
		t.Fatal(err)
	}
	team := crewTeam{ProjectID: "rc-proj", OwnerID: "owner", Name: "Example", On: true, People: []crewTeamPerson{{UserID: "priya"}},
		Agents: map[string]crewTeamRegisteredAgent{
			"team-agent-ask":  {ID: "team-agent-ask", OwnerID: "owner", Tab: "ask", ChatKey: "rc-proj:chat:ask", Name: "Asked", Place: "mac", Shared: true},
			"team-agent-pair": {ID: "team-agent-pair", OwnerID: "owner", Tab: "pair", ChatKey: "rc-proj:chat:pair", Name: "Paired", Place: "mac", People: []string{"priya"}},
		}}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	as := func(r *http.Request) *http.Request {
		claims := &UserClaims{UserID: "priya", Username: "priya", Provider: "web"}
		return mux.SetURLVars(r.WithContext(context.WithValue(r.Context(), UserContextKey, claims)), map[string]string{"project": "rc-proj"})
	}

	rec := httptest.NewRecorder()
	(&StreamingAPI{}).handleCrewTeamPairAction(rec, as(httptest.NewRequest(http.MethodPost, "/api/crew-teams/rc-proj/pair-action",
		strings.NewReader(`{"agent_id":"team-agent-ask","action":"answer","answer":{"allow":true}}`))))
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "not_shared") {
		t.Fatalf("an asker must not answer an approval, got %d %s", rec.Code, rec.Body.String())
	}

	admitted, status, code, _ := admitCrewPairChat(as(httptest.NewRequest(http.MethodPost, "/api/crew-teams/rc-proj/pair-send", nil)), "rc-proj", "team-agent-pair")
	if status != 0 {
		t.Fatalf("paired teammate refused: %d %s", status, code)
	}
	if err := holdCrewPairSend("rc-proj", admitted, crewChatCall{Operation: "pair_send", Tab: "pair", Message: "check the logs", SubmissionID: "pair-1", Caller: "priya"}); err != nil {
		t.Fatal(err)
	}
	s, _ := readCrewMacWaiting("rc-proj")
	if len(s.Waiting) != 1 {
		t.Fatalf("expected one held Pair message, got %+v", s.Waiting)
	}
	held := s.Waiting[0]
	if allowed, _ := (&StreamingAPI{}).heldMacMessageAllowed("owner", "rc-proj", held); !allowed {
		t.Fatal("a still-paired teammate's held message must be delivered")
	}
	if err := updateCrewTeamRegisteredAgent("rc-proj", "owner", "team-agent-pair", func(a *crewTeamRegisteredAgent) { a.People = nil }); err != nil {
		t.Fatal(err)
	}
	if allowed, permanent := (&StreamingAPI{}).heldMacMessageAllowed("owner", "rc-proj", held); allowed || !permanent {
		t.Fatalf("an unpaired teammate's held message must be dropped, allowed=%v permanent=%v", allowed, permanent)
	}
}
