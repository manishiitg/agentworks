package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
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

// A paired Mac project whose server project is gone (the server answers 404 unknown_project) gets the Mac's own list,
// not a 502 on every panel open, and the refusal is logged once with the server's status and reason (team health
// 15 Dec: 96 502s a day for two projects; the Mac logged only result=refused).
func TestCompanyAppsPairedProjectNotOnServerFallsBackToMac(t *testing.T) {
	desktopTestEnvironment(t)
	docsDir := t.TempDir()
	t.Setenv("WORKSPACE_DOCS_PATH", docsDir)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "false")
	resetCompanyAppsCooldownForTest()
	t.Cleanup(resetCompanyAppsCooldownForTest)

	var listCalls atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/company-apps" {
			listCalls.Add(1)
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"that project was not found on this server"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer remote.Close()

	const owner = "alice"
	const projectID = "apps-gone-proj"
	const connID = "conn-apps-gone"
	if err := os.MkdirAll(filepath.Join(docsDir, "Crew", projectID), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: projectID, ProjectID: projectID, OwnerID: owner}); err != nil {
		t.Fatal(err)
	}
	if err := writeDesktopConnections(owner, []desktopConnection{{ID: connID, Name: "Company", Server: remote.URL, Token: "tok"}}); err != nil {
		t.Fatal(err)
	}
	if err := crewroot.WriteSync(projectID, crewroot.SyncBinding{
		Mode: "relay", PairID: "pair-apps-gone", Side: "local", Editing: "local",
		ConnectionID: connID, PeerProjectID: "deleted-server-proj", PeerServer: remote.URL,
	}); err != nil {
		t.Fatal(err)
	}
	folder := "Crew/" + projectID
	if _, paired, err := pairedServerCrewFor(owner, folder); err != nil || !paired {
		t.Fatalf("pairing fixture: paired=%v err=%v", paired, err)
	}

	logs := captureLogs(t)
	api := &StreamingAPI{}
	for i := 0; i < 3; i++ {
		_, handled, result := api.pairedCompanyApps(context.Background(), owner, folder)
		if handled || result != "not_on_server" {
			t.Fatalf("open %d: handled=%t result=%q, want the Mac to answer (handled=false, not_on_server)", i, handled, result)
		}
	}
	// Team health 16 Dec: 315 unknown_project asks a day. The server is asked once; later opens answer from the Mac.
	if listCalls.Load() != 1 {
		t.Fatalf("server list calls = %d, want 1 (a project known not to be on the server is not asked again)", listCalls.Load())
	}
	// The project's panel changes (pairing rewritten, moved online): the next open asks the server again.
	publishCrewPanelChanged(projectID)
	if _, handled, result := api.pairedCompanyApps(context.Background(), owner, folder); handled || result != "not_on_server" {
		t.Fatalf("after panel change: handled=%t result=%q", handled, result)
	}
	if listCalls.Load() != 2 {
		t.Fatalf("server list calls after panel change = %d, want 2", listCalls.Load())
	}
	out := logs.String()
	if n := strings.Count(out, "reason=not_on_server_remembered asked_server=false"); n != 1 {
		t.Fatalf("want one remembered-skip line, got %d in:\n%s", n, out)
	}
	if !strings.Contains(out, "event=not_on_server_forgotten project="+projectID+" entries=1 reason=crew_panel") {
		t.Fatalf("want the forget line on panel change, got:\n%s", out)
	}
	if n := strings.Count(out, "event=server_list_refused"); n != 1 || !strings.Contains(out, "crew=deleted-server-proj server=Company status=404 result=not_on_server reason=unknown_project") {
		t.Fatalf("want one server_list_refused line with status and reason, got %d in:\n%s", n, out)
	}
	if n := strings.Count(out, "result=not_on_server fallback=mac_list"); n != 1 {
		t.Fatalf("want one fallback line, got %d in:\n%s", n, out)
	}
	if strings.Contains(out, "result=refused") {
		t.Fatalf("a missing server project must not be logged as refused:\n%s", out)
	}

	// Any other refusal still reports refused, with its status.
	forbidden := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusForbidden) }))
	defer forbidden.Close()
	src := companyAppsServer{conn: desktopConnection{ID: "conn-403", Name: "Company", Server: forbidden.URL, Token: "tok"}, crewID: "crew-x"}
	if _, result := src.fetchList(context.Background(), owner); result != "refused" {
		t.Fatalf("403 result = %q, want refused", result)
	}
	if !strings.Contains(logs.String(), "status=403 result=refused reason=server_status") {
		t.Fatalf("403 refusal not logged with its status:\n%s", logs.String())
	}
}
