package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

func TestProjectTeamSelection(t *testing.T) {
	for _, place := range []string{"online", "mac"} {
		t.Run(place, func(t *testing.T) {
			api, project, _ := companyTeamsTestProject(t, "test")
			if place == "mac" {
				project = "mac-proj"
				if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "mac-12345678", OwnerID: "owner", Shared: true, ProjectID: project}); err != nil {
					t.Fatal(err)
				}
				if err := crewroot.WriteSync(project, crewroot.SyncBinding{Mode: "relay", Side: "server", Editing: "local", PairID: "owner-pair", PeerProjectID: "owner-mac"}); err != nil {
					t.Fatal(err)
				}
			}
			owner := &UserClaims{UserID: "owner", Username: "owner"}
			created, refusal := api.companyTeamsDo(owner, "create", "", "Design", "")
			if refusal != nil || created.Team == nil {
				t.Fatal(refusal)
			}
			id := created.Team.ID
			add := func(person string) {
				if _, refusal := api.companyTeamsDo(owner, "add_person", id, "", person); refusal != nil {
					t.Fatal(refusal)
				}
			}
			add("bob")
			add("cara")
			call := func(actor string, in crewPeopleChange, want int) apicontract.CrewPeopleReply {
				t.Helper()
				claims := &UserClaims{UserID: actor, Username: actor}
				r := httptest.NewRequest(http.MethodPost, "/people", nil)
				r.Header.Set(crewMacPairHeader, "owner-pair")
				r = r.WithContext(context.WithValue(r.Context(), UserContextKey, claims))
				w := httptest.NewRecorder()
				api.changeCrewPerson(w, r, claims, project, in)
				if w.Code != want {
					t.Fatalf("got %d, want %d: %s", w.Code, want, w.Body.String())
				}
				var out apicontract.CrewPeopleReply
				if want == 200 {
					if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
						t.Fatal(err)
					}
				}
				return out
			}
			access := func(user string) bool {
				if place == "mac" {
					team, err := readCrewTeam(project)
					return err == nil && team.member(user)
				}
				_, ok := crewServerPeopleView(project, user)
				return ok
			}
			edit := crewPeopleChange{Team: id, Level: "team_select"}
			call("ada", edit, 403)
			if got := call("owner", edit, 200); got.Selection == nil || got.Selection.Mode != "none" {
				t.Fatalf("bad candidates: %+v", got)
			}
			edit.TeamMode = "chosen"
			call("owner", edit, 400)
			edit.SelectedPeople = []string{"ada"}
			call("owner", edit, 400)
			edit.SelectedPeople = []string{"bob"}
			apply := func(in crewPeopleChange) apicontract.CrewPeopleReply {
				t.Helper()
				review := call("owner", in, 200)
				if review.ReviewKey == "" || !review.ConfirmNeeded || review.Preview == nil {
					t.Fatal("no preview")
				}
				in.Confirm = true
				in.ReviewKey = review.ReviewKey
				return call("owner", in, 200)
			}
			first := apply(edit)
			if first.View == nil || !access("bob") || access("cara") {
				t.Fatalf("wrong chosen access: %+v", first)
			}
			if len(first.View.Teams) != 1 || !first.View.Teams[0].Selected {
				t.Fatal("missing edit selection")
			}
			call("owner", crewPeopleChange{Level: "team_remove", Team: id, Confirm: true}, 409)
			stale := edit
			stale.ReviewKey = call("owner", edit, 200).ReviewKey
			stale.Confirm = true
			add("ada")
			if access("ada") {
				t.Fatal("future member was automatically added")
			}
			call("owner", stale, 409)
			whole := crewPeopleChange{Team: id, Level: "team_select", TeamMode: "everyone"}
			apply(whole)
			if !access("cara") || !access("ada") {
				t.Fatal("switch to everyone did not admit current members")
			}
			call("owner", crewPeopleChange{Person: "cara", Level: "works", Confirm: true}, 200)
			review := call("owner", edit, 200)
			if !strings.Contains(strings.Join(review.Preview.Happens, " "), "ada") || !strings.Contains(strings.Join(review.Preview.Stays, " "), "cara") {
				t.Fatalf("bad preview %+v", review.Preview)
			}
			apply(edit)
			if !access("bob") || !access("cara") || access("ada") {
				t.Fatal("narrowing lost an independent grant or retained a removed person")
			}
			rec, _ := crewOwnerRecord(project)
			if slices.Contains(rec.CompanyTeams, id) {
				t.Fatal("live link still present")
			}
			edit.TeamMode = "remove"
			edit.SelectedPeople = nil
			apply(edit)
			if access("bob") || !access("cara") {
				t.Fatal("removal did not preserve independent access")
			}
			t.Setenv("AGENTWORKS_INSTALL_RING", "customer")
			call("owner", whole, 400)
		})
	}
}
