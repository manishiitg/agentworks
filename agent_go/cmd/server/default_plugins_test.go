package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gorilla/mux"
)

func TestDefaultPluginLifecycle(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	router := mux.NewRouter()
	RegisterSkillRoutes(router, f.api)
	call := func(user, body string, want int) []defaultPlugin {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "PUT"
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, adminRequest(method, "/skills/plugins/defaults?workspace_path="+externalCommandCrewRoot, body, crewWriter(user), nil))
		if w.Code != want {
			t.Fatalf("%s got %d want %d: %s", method, w.Code, want, w.Body)
		}
		if want != 200 {
			return nil
		}
		var data struct {
			Plugins []defaultPlugin `json:"plugins"`
			Manage  bool            `json:"can_manage"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil || len(data.Plugins) != 4 || !data.Manage {
			t.Fatalf("bad catalog: %s", w.Body)
		}
		return data.Plugins
	}
	check := func(command string, allowed bool) {
		t.Helper()
		w := httptest.NewRecorder()
		r := adminRequest("POST", "/", "", crewWriter("owner"), nil)
		if allowDefaultPlugin(w, r, externalCommandCrewRoot, command) != allowed || (!allowed && w.Code != http.StatusForbidden) {
			t.Fatalf("%s unexpected gate %d: %s", command, w.Code, w.Body)
		}
	}
	remove := `{"id":"agentworks.review","installed":false}`
	if !call("owner", "", 200)[0].Installed {
		t.Fatal("defaults missing")
	}
	call("other", remove, 403)
	call("owner", `{"id":"help","installed":false}`, 400)
	call("owner", `{"id":"agentworks.review"}`, 400)
	check("review", true)
	call("owner", remove, 200)
	call("owner", remove, 200)
	if call("owner", "", 200)[0].Installed {
		t.Fatal("removal lost on reload")
	}
	check("review", false)
	check("discuss", true)
	call("owner", `{"id":"agentworks.discuss","installed":false}`, 200)
	call("owner", `{"id":"agentworks.review","installed":true}`, 200)
	check("review", true)
	check("discuss", false)
	check("grill-me", true)
	call("owner", `{"id":"agentworks.grill-me","installed":false}`, 200)
	check("grill-me", false)
	check("simplify", true)
}
