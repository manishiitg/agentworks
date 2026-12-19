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

// Comments on a Team copy (#7175): the Team's people write and read them, nobody else does; only the person who shared
// the page speaks for its agent; they go when the copy does.
func TestArtifactCommentsOnATeamCopyBelongToTheTeam(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AUTH_SECRET", "artifact-comments-test-secret")
	crewTeamTestDocs(t, "team-test", "team-test")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","can_create":true,"products":["work"]},{"id":"maker","username":"maker","can_create":true,"products":["work"]},{"id":"member","username":"member","can_create":true,"products":["work"]},{"id":"outsider","username":"outsider","can_create":true,"products":["work"]}]}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "team-test", OwnerID: "owner", ProjectID: "team-test"}); err != nil {
		t.Fatal(err)
	}
	if err := crewroot.WriteSync("team-test", crewroot.SyncBinding{Mode: "relay", PairID: "owner-pair", Side: "server", Editing: "local", PeerProjectID: "mac-crew"}); err != nil {
		t.Fatal(err)
	}
	if err := writeCrewTeam(crewTeam{ProjectID: "team-test", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "maker"}, {UserID: "member"}}, Folder: crewTeamFolder{ID: "f1", Folders: []string{"team"}}}); err != nil {
		t.Fatal(err)
	}
	api := &StreamingAPI{}
	router := mux.NewRouter()
	api.registerCrewTeamRoutes(router.PathPrefix("/api").Subrouter())
	call := func(user, method, route, body string, status int) string {
		t.Helper()
		r := httptest.NewRequest(method, "/api/crew-teams/team-test/"+route, strings.NewReader(body))
		r.Header.Set("X-Team-Transfer", method+body)
		r = r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: user, Username: user}))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s %s as %s: %d %s, want %d", method, route, body, user, w.Code, w.Body.String(), status)
		}
		return w.Body.String()
	}
	const file, plan = "file?folder_id=f1&path=team/artifacts/plan.html", "artifact-comments/plan?folder_id=f1"
	comments := func(body string) artifactCommentsPage {
		t.Helper()
		var page artifactCommentsPage
		if err := json.Unmarshal([]byte(body), &page); err != nil {
			t.Fatal(err)
		}
		return page
	}
	call("member", http.MethodGet, plan, "", 404)
	call("maker", http.MethodPut, file, "<p>Plan</p>", 200)
	call("outsider", http.MethodGet, plan, "", 403)
	call("outsider", http.MethodPost, plan, `{"action":"add","text":"Hello"}`, 403)

	page := comments(call("member", http.MethodPost, plan, `{"action":"add","text":"Add a budget","quote":"Plan"}`, 200))
	if len(page.Comments) != 1 || page.Comments[0].ByName != "member" || page.Builder || page.CanSend {
		t.Fatalf("a teammate's comment: %+v", page)
	}
	id := page.Comments[0].ID
	if !strings.HasPrefix(id, artifactTeamCommentID) {
		t.Fatalf("a Team comment's id: %s", id)
	}
	one := func(action, more string) string {
		return `{"action":"` + action + `","comment_id":"` + id + `"` + more + `}`
	}
	sent := `{"action":"sent","comment_ids":["` + id + `"]}`
	for user, body := range map[string]string{"member": sent, "owner": one("answer", `,"text":"Done"`)} {
		call(user, http.MethodPost, plan, body, 403)
	}
	call("owner", http.MethodPost, plan, one("resolve", ""), 403)
	if got := comments(call("maker", http.MethodPost, plan, sent, 200)); got.Comments[0].Status != artifactCommentSent || !got.Builder {
		t.Fatalf("sent: %+v", got)
	}
	got := comments(call("maker", http.MethodPost, plan, one("answer", `,"text":"Added.","agent":"Planner"`), 200))
	if c := got.Comments[0]; c.Status != artifactCommentAnswered || len(c.Replies) != 1 || c.Replies[0].ByName != "Planner" || !c.Replies[0].Agent {
		t.Fatalf("answered: %+v", got)
	}
	call("member", http.MethodPost, plan, one("resolve", ""), 200)

	var listed struct {
		Files []struct{ Path, Hash string }
	}
	if err := json.Unmarshal([]byte(call("maker", http.MethodGet, "files", "", 200)), &listed); err != nil || len(listed.Files) != 1 {
		t.Fatalf("Team files: %v %+v", err, listed)
	}
	call("maker", http.MethodDelete, file+"&base="+listed.Files[0].Hash, "", 200)
	call("member", http.MethodGet, plan, "", 404)
	if left, err := listArtifactComments(t.Context(), artifactTeamRoot+"team-test", "team/artifacts/plan.html"); err != nil || len(left) != 0 {
		t.Fatalf("comments outlived the copy: %v %+v", err, left)
	}

	// A3 (#7599): after a Team copy is deleted, a new sharer becomes maker; a later re-save by another Team
	// writer must NOT hijack maker privileges or lock out the real maker.
	call("maker", http.MethodPut, file, "<p>Plan v2</p>", 200)
	if err := json.Unmarshal([]byte(call("maker", http.MethodGet, "files", "", 200)), &listed); err != nil || len(listed.Files) != 1 {
		t.Fatalf("Team files v2: %v %+v", err, listed)
	}
	// Another Team writer re-saves the Team copy file.
	call("member", http.MethodPut, file+"&base="+listed.Files[0].Hash, "<p>Plan v2 edited by member</p>", 200)
	c2 := comments(call("owner", http.MethodPost, plan, `{"action":"add","text":"Check v2"}`, 200))
	id2 := c2.Comments[0].ID
	// Member must NOT have become maker (403 on sent/answer and resolving someone else's comment).
	call("member", http.MethodPost, plan, `{"action":"sent","comment_ids":["`+id2+`"]}`, 403)
	call("member", http.MethodPost, plan, `{"action":"answer","comment_id":"`+id2+`","text":"Spoofed"}`, 403)
	call("member", http.MethodPost, plan, `{"action":"resolve","comment_id":"`+id2+`"}`, 403)
	// Original maker STILL has maker privileges.
	if got := comments(call("maker", http.MethodPost, plan, `{"action":"sent","comment_ids":["`+id2+`"]}`, 200)); !got.Builder || got.Comments[0].Status != artifactCommentSent {
		t.Fatalf("A3 real maker locked out after teammate resave: %+v", got)
	}
	if got := comments(call("maker", http.MethodPost, plan, `{"action":"answer","comment_id":"`+id2+`","text":"Fixed","agent":"Planner"}`, 200)); got.Comments[0].Status != artifactCommentAnswered {
		t.Fatalf("A3 real maker cannot answer after teammate resave: %+v", got)
	}
	// A comment tagged while the maker's Mac was reconnecting is told to it when it connects, and to nobody else's (#9181).
	call("member", http.MethodPost, plan, `{"action":"add","text":"Add a date","ask":true}`, 200)
	for user, want := range map[string]int{"maker": 1, "member": 0} {
		if got, err := askedTeamCommentProjects(user); err != nil || len(got) != want {
			t.Fatalf("Teams with comments waiting for %s: %v %v, want %d", user, got, err, want)
		}
	}
}
