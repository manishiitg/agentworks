package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTeamContextMembershipAndVersionedRemoval(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	f, _ := newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","products":["work"]},{"id":"other","products":["work"]},{"id":"outsider","products":["work"]}]}`)
	if err := writeCrewTeamAgentFixture(crewTeam{ProjectID: "team", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "other"}}, Folder: crewTeamFolder{ID: "shared", Folders: []string{"team"}}}); err != nil {
		t.Fatal(err)
	}
	call := func(person, body string, status int) teamSourceView {
		t.Helper()
		rec := httptest.NewRecorder()
		f.api.handleCrewTeamChecklists(rec, adminRequest(http.MethodPost, "/api/crew-teams/team/checklists", body, &UserClaims{UserID: person, Username: person}, map[string]string{"project": "team"}))
		if rec.Code != status {
			t.Fatalf("%s: %d %s", person, rec.Code, rec.Body.String())
		}
		var v teamSourceView
		if status == 200 {
			if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
				t.Fatal(err)
			}
		}
		return v
	}
	const add = `{"action":"context_save","context_version":0,"source_title":"Decisions","source_url":"https://docs.google.com/document/d/example/edit?tracking=ignore#section","source_purpose":"Launch"}`
	call("outsider", add, 403)
	call("owner", add, 200)
	call("other", add, 403)
	call("outsider", `{"action":"context","context_since":0}`, 403)
	v := call("other", `{"action":"context","context_since":0}`, 200)
	if v.Full || v.Version != 1 || len(v.Sources) != 1 || v.Sources[0].URL != "https://docs.google.com/document/d/example/edit" {
		t.Fatalf("bad delta: %+v", v)
	}
	call("owner", `{"action":"context_remove","context_version":1,"source_id":"`+v.Sources[0].ID+`"}`, 200)
	delta := call("other", `{"action":"context","context_since":1}`, 200)
	if delta.Version != 2 || len(delta.Sources) != 0 || len(delta.Removed) != 1 || delta.Removed[0] != v.Sources[0].ID {
		t.Fatalf("removed reference resurfaced: %+v", delta)
	}
}
func TestTeamContextHintDoesNotAdvanceUnreadCursor(t *testing.T) {
	key := sourceSession{"owner", "project", "chat"}
	defer sourceSessions.Delete(key)
	recordSourceRead(key, "team", `{"version":12}`)
	hint := func(n uint64) string { x, _ := sourceSessions.Load(key); return sourceNotice(key, x.(sourceCursor), n) }
	if hint(12) != "" || !strings.Contains(hint(13), "context_since=12") || hint(13) != "" || !strings.Contains(hint(14), "context_since=12") {
		t.Fatal("lost or repeated unread changes")
	}
	recordSourceRead(key, "team", `{"version":14}`)
	if hint(14) != "" {
		t.Fatal("already current")
	}
}

func TestTeamContextGitHubSkipsLocalAndForeignOrigins(t *testing.T) {
	sources := teamGitHubSources([]string{"Example/App", "local/clone", "gitlab.com/example/app", "../bad"}, []string{
		"https://github.com/example/app/issues", "https://github.com/Example/Docs/issues/",
		"https://github.com.example.org/example/another/issues", "https://github.com/example/%2e%2e/issues", "https://linear.app/example/issue",
	})
	if len(sources) != 2 || sources[0].URL != "https://github.com/example/app" || sources[1].URL != "https://github.com/example/docs" {
		t.Fatalf("wrong GitHub references: %+v", sources)
	}
}
