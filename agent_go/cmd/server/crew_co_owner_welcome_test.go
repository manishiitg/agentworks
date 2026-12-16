package server

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestCoOwnerWelcomeOnlyForCurrentOnlineCoOwner(t *testing.T) {
	env := newTriggerLinkEnv(t)
	env.api.agentProfiles = env.svc.registry
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("AGENTWORKS_INSTALL_RING", "test")
	t.Setenv("WORKSPACE_DOCS_PATH", t.TempDir())
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","can_create":true},{"id":"coowner","username":"coowner","can_create":true},{"id":"member","username":"member","can_create":true},{"id":"outsider","username":"outsider","can_create":true}]}`)
	crewOwnerTabsFixture(t, env, "coowner")
	reg := defaultProjectOwners()
	if _, err := reg.AddUser("work", "owner-tabs", "member"); err != nil {
		t.Fatal(err)
	}
	read := func(user, query string, want int) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		r := adminRequest("GET", "/api/crew-teams/beta/co-owner-welcome"+query, "", &UserClaims{UserID: user, Username: user}, map[string]string{"project": "beta"})
		(&StreamingAPI{}).handleCrewCoOwnerWelcome(w, r)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: status %d, want %d, no-store", user, w.Code, want)
		}
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body
	}
	for _, user := range []string{"owner", "member", "outsider"} {
		read(user, "", 403)
	}
	if body := read("coowner", "?compact=1", 200); len(body) != 1 || body["enabled"] != true {
		t.Fatal("compact lookup must only return availability")
	}
	if body := read("coowner", "", 200); body["enabled"] != true || body["owner"] != "owner" || body["schedules"] != nil {
		t.Fatal("wrong owner or unavailable schedules reported as empty")
	}
	if _, err := reg.RemoveCoOwner("work", "owner-tabs", "coowner"); err != nil {
		t.Fatal(err)
	}
	read("coowner", "", 403)
}
