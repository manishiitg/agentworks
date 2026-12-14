package server

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestMineSpaceIsPersonalAndUnique(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	r := defaultProjectOwners()
	rec := projectOwnerRecord{Product: crewProfileID, Folder: "sample", OwnerID: "owner", ProjectID: "private", Private: true, Shared: true, MineFor: "mac:mac"}
	if err := r.Register(rec); err != nil {
		t.Fatal(err)
	}
	call := func(user, method string) mineSpaceView {
		w := httptest.NewRecorder()
		f.api.handleMineSpace(w, adminRequest(method, "/?via=mac", "{}", &UserClaims{UserID: user, Username: user}, map[string]string{"project": "mac"}))
		var got mineSpaceView
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("space: %d %s", w.Code, w.Body.String())
		}
		return got
	}
	if got := call("other", "GET"); got.Project != "" {
		t.Fatal("another person can discover Mine")
	}
	if got := call("owner", "POST"); got.Created || got.Project != "private" {
		t.Fatal("did not reuse the original space")
	}
	if err := r.SetPrivate(crewProfileID, "sample", false); err == nil {
		t.Fatal("opened Mine")
	}
	if _, err := r.AddUser(crewProfileID, "sample", "other"); err == nil {
		t.Fatal("added user to Mine")
	}
	if _, err := r.AddCoOwner(crewProfileID, "sample", "other"); err == nil {
		t.Fatal("added co-owner to Mine")
	}
	rec.Folder, rec.ProjectID = "sample2", "private2"
	if err := r.Register(rec); err == nil {
		t.Fatal("duplicate Mine for same owner and source")
	}
	rec.OwnerID = "other"
	if err := r.Register(rec); err != nil {
		t.Fatal(err)
	}
	if got := call("other", "GET"); got.Project != "private2" {
		t.Fatal("wrong space for second person")
	}
}

// #7878: a linked Mac and the server project must find the very same Mine.
func TestMineSpaceOnlineAndLinked(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	call := func(user, project, via string, status int) string {
		w := httptest.NewRecorder()
		f.api.handleMineSpace(w, adminRequest("GET", "/?via="+via, "", &UserClaims{UserID: user, Username: user}, map[string]string{"project": project}))
		var got mineSpaceView
		if w.Code != status || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("%s: %d %s", via, w.Code, w.Body.String())
		}
		if status == 200 && got.Project == "" && got.Name != "Test Team · Just me" {
			t.Fatalf("missing source project in new space preview via %s: %q", via, got.Name)
		}
		return got.Project
	}
	if call("owner", "team", "online", 200) != "team" {
		t.Fatal("sole owner already has a personal space")
	}
	call("other", "team", "online", 403)
	r := defaultProjectOwners()
	if _, err := r.AddUser(crewProfileID, "test-team", "other"); err != nil {
		t.Fatal(err)
	}
	if err := r.Register(projectOwnerRecord{Product: crewProfileID, Folder: "personal", ProjectID: "personal", OwnerID: "other", Private: true, Shared: true, MineFor: "team"}); err != nil {
		t.Fatal(err)
	}
	if call("other", "team", "online", 200) != "personal" || call("owner", "team", "online", 200) != "" {
		t.Fatal("wrong personal space for server project")
	}
	team := crewTeam{ProjectID: "source", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "other"}}, Projects: []crewTeamProject{{ProjectID: "team"}}}
	if err := writeCrewTeam(team); err != nil {
		t.Fatal(err)
	}
	if call("other", "source", "team", 200) != "personal" || call("owner", "source", "team", 200) != "" {
		t.Fatal("Mac did not resolve server project")
	}
	if _, err := r.RemoveUser(crewProfileID, "test-team", "other"); err != nil {
		t.Fatal(err)
	}
	if call("owner", "team", "online", 200) != "" || call("other", "team", "online", 200) != "personal" {
		t.Fatal("linked Team alone makes the project shared")
	}
	team.People = nil
	if err := writeCrewTeam(team); err != nil {
		t.Fatal(err)
	}
	call("other", "source", "team", 403)
}

func TestSpaceLinkReviewOwnerAndAudience(t *testing.T) {
	newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	r := defaultProjectOwners()
	if _, err := r.AddCoOwner(crewProfileID, "test-team", "other"); err != nil {
		t.Fatal(err)
	}
	team := crewTeam{ProjectID: "source", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "other"}}, Projects: []crewTeamProject{{ProjectID: "prior"}}}
	if err := writeCrewTeam(team); err != nil {
		t.Fatal(err)
	}
	row, err := reviewSpaceLink(team, "owner", "team")
	if err != nil || row.Space != "team" || row.Key == "" || len(row.People) != 2 {
		t.Fatalf("owner review: %+v %v", row, err)
	}
	other, err := reviewSpaceLink(team, "other", "team")
	if err != nil || other.Key != "" || other.Owner == "" {
		t.Fatal("co-owner got link authority")
	}
	team.People = append(team.People, crewTeamPerson{UserID: "new"})
	changed, err := reviewSpaceLink(team, "owner", "team")
	if err != nil || changed.Key == row.Key {
		t.Fatal("stale audience accepted")
	}
}

// #8136: a Mac owner with Team off must be able to continue privately
// without creating a Team project or reactivating a dormant link.
func TestContinueOnlineTeamOff(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	view := continueTeamView{CanSwitch: true}
	if view.teamPlace("source", "server").Problem == "" {
		t.Fatal("off Team offered")
	}
	view.Team.On = true
	if view.teamPlace("source", "server").Problem != "" {
		t.Fatal("owner cannot create with active Team")
	}
	view.CanSwitch = false
	if view.teamPlace("source", "server").Problem == "" {
		t.Fatal("nonmember offered Team creation")
	}
	view.CanLeave = true
	if view.teamPlace("source", "server").Problem != "" {
		t.Fatal("joined member cannot create")
	}
	owner := &UserClaims{UserID: "owner", Username: "owner"}
	team := crewTeam{ProjectID: "source", OwnerID: "owner", People: []crewTeamPerson{{UserID: "other"}}, Projects: []crewTeamProject{{ProjectID: "team"}}}
	if err := writeCrewTeam(team); err != nil {
		t.Fatal(err)
	}
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: crewProfileID, Folder: "personal", ProjectID: "personal", OwnerID: "owner", Private: true, Shared: true, MineFor: "team:source"}); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	f.api.handleMineSpace(w, adminRequest("POST", "/?via=team", "{}", owner, map[string]string{"project": "source"}))
	var got mineSpaceView
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Project != "personal" || got.Created {
		t.Fatalf("retry did not find own space: %d %s", w.Code, w.Body.String())
	}
	if continuationSpace(team, owner, "personal") != onlineSpaceMine || continuationSpace(team, owner, "team") != "" || continuationSpace(team, &UserClaims{UserID: "other"}, "personal") != "" {
		t.Fatal("inactive Team must allow only the owner's personal target")
	}
}
