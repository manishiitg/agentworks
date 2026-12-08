package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// On the Mac (#6340 follow-up) the company's apps come from the company server: a paired project asks with its server
// project's id, an unlinked one asks for the list alone, both as the person. The Mac keeps its own minimize choices,
// and a server refusal comes back with the server's own words.
func TestCompanyAppsMacAsksTheCompanyServer(t *testing.T) {
	var seen []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.RequestURI()+" "+r.Header.Get("Authorization"))
		switch r.URL.Path {
		case "/api/company-apps":
			_, _ = w.Write([]byte(`{"apps":[{"name":"Notion","state":"connect","hidden":true},{"name":"Jam","state":"connected"}],"collapsed":true}`))
		case "/api/company-apps/connect":
			var body map[string]string
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["crew_id"] != "crew-1" || body["name"] != "Notion" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"Your admin hasn't set up Notion yet."}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	ctx := context.Background()
	paired := companyAppsServer{conn: desktopConnection{ID: "conn-1", Name: "Company", Server: ts.URL + "/", Token: "tok"}, crewID: "crew-1"}

	view, result := paired.fetchList(ctx, "owner")
	if result != "ok" || len(view.Apps) != 2 || view.Apps[0].Name != "Notion" || view.Apps[1].State != "connected" {
		t.Fatalf("paired list = %s %+v", result, view)
	}
	view = view.withPrefs(companyAppsView{Hidden: []string{"jam"}, PanelHidden: true})
	if view.Collapsed || !view.PanelHidden || view.Apps[0].Hidden || !view.Apps[1].Hidden || !view.Apps[0].NeedsYou || view.ToConnect != 1 {
		t.Fatalf("the Mac's own minimize choices were not applied: %+v", view)
	}

	if _, result := (companyAppsServer{conn: paired.conn}).fetchList(ctx, "owner"); result != "ok" {
		t.Fatalf("unlinked list = %s", result)
	}

	status, body, err := paired.do(ctx, "owner", http.MethodPost, "/api/company-apps/connect", map[string]string{"crew_id": "crew-1", "name": "Notion"})
	if err != nil || status != http.StatusConflict || !strings.Contains(string(body), "hasn't set up Notion") {
		t.Fatalf("forwarded connect = %d %s %v", status, body, err)
	}

	want := []string{
		"GET /api/company-apps?crew_id=crew-1 Bearer tok",
		"GET /api/company-apps Bearer tok",
		"POST /api/company-apps/connect Bearer tok",
	}
	if strings.Join(seen, "|") != strings.Join(want, "|") {
		t.Fatalf("server saw %q, want %q", seen, want)
	}

	ts.Close()
	if _, result := paired.fetchList(ctx, "owner"); result != "unreachable" {
		t.Fatalf("list with the server down = %s, want unreachable", result)
	}
}

// The server answers a list without a project with names and readiness only (and how many need the person) (what an unlinked Mac project asks for),
// finds a paired Mac project's server project by its id, and refuses a Connect without a project.
func TestCompanyAppsListWithoutProjectAndByProjectID(t *testing.T) {
	api := companyAppsFixture(t)
	for _, name := range []string{"Linear", "Asana"} {
		if rec := personalRoute(api, (*StreamingAPI).handlePutCompanyApp, http.MethodPut, "/x", "", "owner", map[string]string{"name": name}); rec.Code != http.StatusOK {
			t.Fatalf("add %s = %d %s", name, rec.Code, rec.Body.String())
		}
	}
	rec := personalRoute(api, (*StreamingAPI).handlePersonCompanyApps, http.MethodGet, "/x", "", "owner", nil)
	var view personCompanyAppsView
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &view) != nil {
		t.Fatalf("list without a project = %d %s", rec.Code, rec.Body.String())
	}
	states := map[string]string{}
	for _, app := range view.Apps {
		states[app.Name] = app.State
	}
	if len(states) != 2 || states["Linear"] != "connect" || states["Asana"] != "waiting_for_admin" || view.ToConnect != 1 || view.PanelHidden {
		t.Fatalf("states = %v, to_connect = %d, panel_hidden = %t", states, view.ToConnect, view.PanelHidden)
	}
	// Hiding the project panel's row is the person's own choice; the plug button keeps counting (A + B, 8 Dec).
	if rec := personalRoute(api, (*StreamingAPI).handleCompanyAppsView, http.MethodPost, "/x", `{"panel_hidden":true}`, "owner", nil); rec.Code != http.StatusOK {
		t.Fatalf("hide the panel row = %d %s", rec.Code, rec.Body.String())
	}
	rec = personalRoute(api, (*StreamingAPI).handlePersonCompanyApps, http.MethodGet, "/x", "", "owner", nil)
	view = personCompanyAppsView{}
	if json.Unmarshal(rec.Body.Bytes(), &view) != nil || !view.PanelHidden || view.ToConnect != 1 {
		t.Fatalf("after hiding the panel row = %s", rec.Body.String())
	}
	if rec := personalRoute(api, (*StreamingAPI).handlePersonCompanyApps, http.MethodGet, "/x?crew_id=no-such-project", "", "owner", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown project id = %d %s", rec.Code, rec.Body.String())
	}
	if rec := personalRoute(api, (*StreamingAPI).handleConnectCompanyApp, http.MethodPost, "/x", `{"name":"Linear"}`, "owner", nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("connect without a project = %d %s", rec.Code, rec.Body.String())
	}
}
