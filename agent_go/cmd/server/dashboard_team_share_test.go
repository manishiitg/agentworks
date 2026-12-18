package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/workspace/dashboards"
)

// Sharing an Artifact with the Team (#3987): the copy is one self-contained page in the Team's shared folder, only
// Artifacts go, someone outside the Team can't reach it, and a teammate's copy is listed and opened under From the Team.
func TestDashboardTeamShareCopiesArtifactIntoTeamFolder(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","role":"member","products":["work"]},{"id":"member","role":"member","products":["work"]},{"id":"outsider","role":"member","products":["work"]}]}`)
	shareCrewUsersForTest(t, externalCommandCrewRoot, "member")
	if err := writeCrewTeam(crewTeam{ProjectID: "team", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "member"}}, Folder: crewTeamFolder{ID: "f1", Folders: []string{"team"}}}); err != nil {
		t.Fatal(err)
	}
	owner := &UserClaims{UserID: "owner", Username: "owner"}
	ctx := context.WithValue(context.Background(), UserContextKey, owner)
	artifact, plain := true, false
	for id, page := range map[string]struct {
		artifact *bool
		files    map[string]string
	}{
		"plan":  {&artifact, map[string]string{"index.html": `<html><head><link rel="stylesheet" href="style.css"></head><body><img src="./logo.svg"></body></html>`, "style.css": "body{color:red}", "logo.svg": "<svg/>"}},
		"sales": {&plain, map[string]string{"index.html": "<p>Sales</p>"}},
	} {
		_, err := dashboardWorkspaceRequest(ctx, dashboards.Request{Root: externalCommandCrewRoot, Action: "create", ID: id, Title: "Page " + id, Artifact: page.artifact, Edit: true, Files: page.files})
		if err != nil {
			t.Fatal(err)
		}
	}
	roots, found, err := crewStorageRoots(externalCommandCrewRoot)
	if err != nil || !found {
		t.Fatalf("project roots: %v %v", found, err)
	}
	copyPath := filepath.Join(roots.Files, "team", "artifacts", "plan.html")

	action := func(user, id, name, mode string) *httptest.ResponseRecorder {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"dashboard_id": id, "action": name, "mode": mode})
		w := httptest.NewRecorder()
		f.api.handleCrewTeamDashboardAction(w, adminRequest(http.MethodPost, "/api/crew-teams/team/dashboards/action", string(body), &UserClaims{UserID: user, Username: user}, map[string]string{"project": "team"}))
		return w
	}
	if w := action("outsider", "plan", dashboardTeamAction, "on"); w.Code == http.StatusOK {
		t.Fatalf("someone outside the Team shared a page: %s", w.Body.String())
	}
	if w := action("owner", "sales", dashboardTeamAction, "on"); w.Code != http.StatusConflict {
		t.Fatalf("a live dashboard went to the Team: %d %s", w.Code, w.Body.String())
	}
	if w := action("owner", "plan", dashboardTeamAction, "on"); w.Code != http.StatusOK {
		t.Fatalf("share: %d %s", w.Code, w.Body.String())
	}
	copied, err := os.ReadFile(copyPath)
	page := string(copied)
	if err != nil || !strings.Contains(page, "<style>\nbody{color:red}") || !strings.Contains(page, `src="data:image/svg+xml;base64,`) || strings.Contains(page, "style.css") || !strings.Contains(page, `content="owner"`) {
		t.Fatalf("Team copy is not self-contained: %v %s", err, page)
	}

	// What a teammate's sync brings in: another project's page in the same shared folder.
	if err := os.WriteFile(filepath.Join(roots.Files, "team", "artifacts", "roadmap.html"), []byte(dashboardTeamStamp("<html><head><title>Roadmap</title></head><body>Q1</body></html>", dashboardTeamMark{ID: "roadmap", Title: "Roadmap", By: "teammate", Code: "23456789ab", Project: "elsewhere"})), 0o644); err != nil {
		t.Fatal(err)
	}
	tabW := httptest.NewRecorder()
	f.api.handleCrewTeamDashboardsTab(tabW, adminRequest(http.MethodGet, "/api/crew-teams/team/dashboards-tab", "", &UserClaims{UserID: "member", Username: "member"}, map[string]string{"project": "team"}))
	var tab crewDashboardsTab
	if tabW.Code != http.StatusOK || json.Unmarshal(tabW.Body.Bytes(), &tab) != nil {
		t.Fatalf("tab: %d %s", tabW.Code, tabW.Body.String())
	}
	var own, theirs *crewDashboardsTabItem
	for i := range tab.Items {
		switch tab.Items[i].ID {
		case "plan":
			own = &tab.Items[i]
		case "roadmap":
			theirs = &tab.Items[i]
		}
	}
	if own == nil || !own.TeamShared || own.FromTeam || theirs == nil || !theirs.FromTeam || theirs.Title != "Roadmap" || !strings.Contains(theirs.Line, "teammate") {
		t.Fatalf("From the Team: %s", tabW.Body.String())
	}
	if w := action("member", "roadmap", "team_open", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Q1") {
		t.Fatalf("open Team copy: %d %s", w.Code, w.Body.String())
	}

	// Every later save refreshes the copy; Stop sharing stays off through the next save; deleting the page takes the
	// copy with it and Undo brings both back (owner, 11 Dec, #7062).
	dashboard := func(body map[string]any) {
		t.Helper()
		body["workspace"], body["dashboard_id"] = externalCommandCrewRoot, "plan"
		if body["action"] == "update" {
			got, err := dashboardWorkspaceRequest(ctx, dashboards.Request{Root: externalCommandCrewRoot, Action: "get", ID: "plan"})
			if err != nil {
				t.Fatal(err)
			}
			body["expected_revision"] = got.Dashboard.Revision
		}
		raw, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		f.api.handleDashboards(w, adminRequest(http.MethodPost, "/api/dashboards", string(raw), owner, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%v: %d %s", body["action"], w.Code, w.Body.String())
		}
	}
	save := func(text string) {
		t.Helper()
		dashboard(map[string]any{"action": "update", "title": "Page plan", "description": testPageDescription, "icon": testPageIcon, "files": map[string]string{"index.html": "<html><head></head><body>" + text + "</body></html>"}})
	}
	copyHas := func(text string) {
		t.Helper()
		if raw, err := os.ReadFile(copyPath); err != nil || !strings.Contains(string(raw), text) {
			t.Fatalf("Team copy does not have %q: %v %s", text, err, raw)
		}
	}
	noCopy := func() {
		t.Helper()
		if _, err := os.Stat(copyPath); !os.IsNotExist(err) {
			t.Fatalf("Team copy still there: %v", err)
		}
	}
	save("Second version")
	copyHas("Second version")
	dashboard(map[string]any{"action": "delete"})
	noCopy()
	dashboard(map[string]any{"action": "undelete"})
	copyHas("Second version")
	if w := action("owner", "plan", dashboardTeamAction, "off"); w.Code != http.StatusOK {
		t.Fatalf("remove: %d %s", w.Code, w.Body.String())
	}
	noCopy()
	save("Third version")
	noCopy()
	if w := action("owner", "plan", dashboardTeamAction, "on"); w.Code != http.StatusOK {
		t.Fatalf("share again: %d %s", w.Code, w.Body.String())
	}
	copyHas("Third version")
}

// A teammate opens /d/<code> from the Team folder their own Mac synced, so the maker's Mac can be off (#7062). The
// shared folder may have another name on this Mac.
func TestDashboardLinkOpensFromSyncedTeamCopy(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AUTH_SECRET", "artifact-comments-test-secret")
	root := t.TempDir()
	folder := filepath.Join(root, "team (team 2)", "artifacts")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	page := dashboardTeamStamp("<html><head></head><body>Q2 plan</body></html>", dashboardTeamMark{ID: "plan", Title: "Plan", By: "ann", Code: "23456789ab", Project: "anns"})
	if err := os.WriteFile(filepath.Join(folder, "plan.html"), []byte(page), 0o644); err != nil {
		t.Fatal(err)
	}
	dir, err := crewTeamLocalDir(GetDefaultUserID(), desktopConnection{Server: "https://example.com", User: UserInfo{ID: "bob"}}, "online", "f1")
	if err != nil {
		t.Fatal(err)
	}
	if err = saveCrewTeamLocal(dir, crewTeamLocal{FolderID: "f1", Connection: "saved", Project: "online", RemoteUser: "bob", Root: root, Downloaded: true, Mounted: true, Mounts: map[string]crewTeamMount{"m": {Remote: "team", Local: "team (team 2)"}}}); err != nil {
		t.Fatal(err)
	}
	api, me := &StreamingAPI{}, &UserClaims{UserID: GetDefaultUserID(), Username: "user"}
	open := func(code string) (*httptest.ResponseRecorder, bool) {
		w := httptest.NewRecorder()
		return w, api.answerTeamArtifactByCode(w, adminRequest(http.MethodGet, "/api/dashboards/by-code/"+code, "", me, nil), me, code)
	}
	if w, ok := open("23456789ab"); !ok || !strings.Contains(w.Body.String(), "Q2 plan") || !strings.Contains(w.Body.String(), `"shared_by":"ann"`) {
		t.Fatalf("synced Team copy: %t %s", ok, w.Body.String())
	}
	if _, ok := open("bcdefghjkm"); ok {
		t.Fatal("a code no Team copy carries opened something")
	}

	// Its comments come from the Team's server; one too old to keep them shows none instead of an error (#7175).
	old := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if old {
			http.NotFound(w, r)
			return
		}
		externalJSON(w, artifactCommentsPage{Comments: []artifactComment{{ID: "t-1", Text: r.URL.Path}}, Me: "bob"})
	}))
	t.Cleanup(server.Close)
	if err := writeDesktopConnections(GetDefaultUserID(), []desktopConnection{{ID: "saved", Server: server.URL, Token: "test-session", User: UserInfo{ID: "bob"}}}); err != nil {
		t.Fatal(err)
	}
	comments := func() string {
		w := httptest.NewRecorder()
		api.handleDashboardByCodeComments(w, adminRequest(http.MethodGet, "/api/dashboards/by-code/23456789ab/comments", "", me, map[string]string{"code": "23456789ab"}))
		return w.Body.String()
	}
	if got := comments(); !strings.Contains(got, "/api/crew-teams/online/artifact-comments/plan") || !strings.Contains(got, `"me":"bob"`) {
		t.Fatalf("Team comments: %s", got)
	}
	old = true
	if got := comments(); !strings.Contains(got, "comments_unavailable") {
		t.Fatalf("an older Team server: %s", got)
	}
}

func TestDashboardsTabSkipsUnusedQuestionResources(t *testing.T) {
	f, docsDir := newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","role":"member","products":["work"]}]}`)
	if err := writeCrewTeam(crewTeam{ProjectID: "team", OwnerID: "owner", On: true, Folder: crewTeamFolder{ID: "f1", Folders: []string{"team"}}}); err != nil {
		t.Fatal(err)
	}
	owner := &UserClaims{UserID: "owner", Username: "owner"}
	ctx := context.WithValue(context.Background(), UserContextKey, owner)
	plain := false
	_, err := dashboardWorkspaceRequest(ctx, dashboards.Request{
		Root:     externalCommandCrewRoot,
		Action:   "create",
		ID:       "live-dash",
		Title:    "Live Dash",
		Artifact: &plain,
		Edit:     true,
		Files:    map[string]string{"index.html": "<html><body><h1>Live</h1></body></html>"},
	})
	if err != nil {
		t.Fatalf("create dashboard: %v", err)
	}

	tabW := httptest.NewRecorder()
	f.api.handleCrewTeamDashboardsTab(tabW, adminRequest(http.MethodGet, "/api/crew-teams/team/dashboards-tab?kind=dashboard", "", owner, map[string]string{"project": "team"}))
	if tabW.Code != http.StatusOK {
		t.Fatalf("dashboards-tab: %d %s", tabW.Code, tabW.Body.String())
	}
	var tab crewDashboardsTab
	if err := json.Unmarshal(tabW.Body.Bytes(), &tab); err != nil {
		t.Fatalf("decode dashboards-tab: %v", err)
	}
	if len(tab.Items) != 1 || tab.Items[0].ID != "live-dash" || tab.Items[0].Kind != "dashboard" {
		t.Fatalf("unexpected dashboards-tab items: %+v", tab.Items)
	}
	// Calling dashboards-tab must not create or touch the dashboard question registry file.
	regPath := filepath.Join(docsDir, filepath.FromSlash(dashboardQuestionRegistryPath))
	if _, err := os.Stat(regPath); !os.IsNotExist(err) {
		t.Fatalf("dashboards-tab unexpectedly created %s", regPath)
	}
}

// #7878: a joined member can publish to a linked Team-only destination.
// Keep wider audiences, stale reviews and removed members out.
func TestAppPublishChecksTeamAndOnlineOwner(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	// A stale destination from the other dialog cannot switch the audience.
	for placement, pick := range map[string]string{"team": "ssh:box:project", "machine": "online"} {
		if _, _, _, err := f.api.appDestination(context.Background(), "owner", "source", pick, placement, &appPublishResult{}); err == nil || !strings.Contains(err.Error(), "placement") {
			t.Fatalf("%s accepted a mismatched destination or failed for the wrong reason: %v", placement, err)
		}
	}
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("PUBLIC_URL", "https://example.com")
	team := crewTeam{ProjectID: "source", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "other"}}}
	if err := writeCrewTeam(team); err != nil {
		t.Fatal(err)
	}
	key := ""
	save := func(user string) *httptest.ResponseRecorder {
		args := map[string]any{"review_key": key, "action": "receive_app", "publish_team": "source", "online_project": "team", "dashboard_id": appReleaseID("source", "local", "sales"), "release": appRelease{Page: dashboards.Snapshot{Title: "Sales", Files: map[string]string{"index.html": "<!doctype html><html><head><title>Sales</title></head><body><main>Sales</main></body></html>"}}}}
		data, _ := json.Marshal(args)
		w := httptest.NewRecorder()
		f.api.handleDashboards(w, adminRequest(http.MethodPost, "/api/dashboards", string(data), &UserClaims{UserID: user, Username: user}, nil))
		return w
	}
	if w := save("owner"); w.Code != 409 || !strings.Contains(w.Body.String(), "belonging") {
		t.Fatalf("unlinked project: %d %s", w.Code, w.Body)
	}
	team.Projects = []crewTeamProject{{ProjectID: "team"}}
	if err := writeCrewTeam(team); err != nil {
		t.Fatal(err)
	}
	// A Team member alone is not a project editor. Use an actual builder
	// for the remaining audience, stale review and removal assertions.
	if w := save("other"); w.Code != 409 || !strings.Contains(w.Body.String(), "editing access") {
		t.Fatalf("non-editor: %d %s", w.Code, w.Body)
	}
	if _, err := defaultProjectOwners().AddCoOwner("work", "test-team", "other"); err != nil {
		t.Fatal(err)
	}
	if w := save("other"); w.Code != 409 || !strings.Contains(w.Body.String(), "beyond its Team") {
		t.Fatalf("member: %d %s", w.Code, w.Body)
	}
	choices := func(person string) appTeamDestinations {
		c := &UserClaims{UserID: person, Username: person}
		return f.api.shareDestinations(context.WithValue(context.Background(), UserContextKey, c), c, team, []crewTeamTabOnlineProject{{ProjectID: "team"}, {ProjectID: "removed"}})
	}
	if got := choices("owner"); len(got.Projects) != 0 || got.Unavailable != 2 {
		t.Fatal("public or removed destination was offered")
	}
	if w := save("owner"); w.Code != 409 || !strings.Contains(w.Body.String(), "beyond its Team") {
		t.Fatalf("company audience: %d %s", w.Code, w.Body)
	}
	if err := defaultProjectOwners().SetPrivate("work", "test-team", true); err != nil {
		t.Fatal(err)
	}
	if got := choices("owner"); len(got.Projects) != 1 || got.Projects[0].ProjectID != "team" {
		t.Fatalf("missing eligible project: %+v", got)
	}
	if got := choices("other"); len(got.Projects) != 1 || got.Projects[0].ProjectID != "team" {
		t.Fatalf("member destination: %+v", got)
	}
	if w := save("owner"); w.Code != 409 || !strings.Contains(w.Body.String(), "audience") {
		t.Fatalf("unreviewed audience: %d %s", w.Code, w.Body)
	}
	args, _ := json.Marshal(map[string]string{"action": "receive_app", "publish_team": "source", "online_project": "team", "dashboard_id": appReleaseID("source", "local", "sales")})
	review := httptest.NewRecorder()
	f.api.handleDashboards(review, adminRequest(http.MethodPost, "/api/dashboards", string(args), &UserClaims{UserID: "owner", Username: "owner"}, nil))
	var preview appPublishResult
	if json.Unmarshal(review.Body.Bytes(), &preview) != nil || preview.ReviewKey == "" {
		t.Fatalf("review: %s", review.Body)
	}
	key = preview.ReviewKey
	if w := save("other"); w.Code != 200 || !strings.Contains(w.Body.String(), "target_revision") {
		t.Fatalf("member publication: %d %s", w.Code, w.Body)
	}
	team.People = nil
	if err := writeCrewTeam(team); err != nil {
		t.Fatal(err)
	}
	if w := save("other"); w.Code != 409 || !strings.Contains(w.Body.String(), "belonging") {
		t.Fatalf("removed member: %d %s", w.Code, w.Body)
	}
	if w := save("owner"); w.Code != 409 || !strings.Contains(w.Body.String(), "latest") {
		t.Fatalf("stale: %d %s", w.Code, w.Body)
	}
}

// Regression test for A4 (#7599): unstamped files and another project's copies in team/artifacts/ must never
// be matched by filename alone or deleted by Stop sharing (team_share mode=off).
func TestArtifactTeamCopyA4StrictStampedOwnership(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","role":"member","products":["work"]},{"id":"member","role":"member","products":["work"]}]}`)
	if err := writeCrewTeam(crewTeam{ProjectID: "team", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "member"}}, Folder: crewTeamFolder{ID: "f1", Folders: []string{"team"}}}); err != nil {
		t.Fatal(err)
	}
	roots, found, err := crewStorageRoots(externalCommandCrewRoot)
	if err != nil || !found {
		t.Fatalf("roots: %v %v", found, err)
	}
	artifactsDir := filepath.Join(roots.Files, "team", "artifacts")
	if err := os.MkdirAll(artifactsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	unstampedPath := filepath.Join(artifactsDir, "report.html")
	teammatePath := filepath.Join(artifactsDir, "teammate.html")
	if err := os.WriteFile(unstampedPath, []byte("<!doctype html><html><head><title>Unstamped</title></head><body>Teammate manual file</body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	teammatePage := dashboardTeamStamp("<!doctype html><html><head><title>Teammate</title></head><body>Keep me</body></html>", dashboardTeamMark{ID: "teammate", By: "member", Project: "other-project"})
	if err := os.WriteFile(teammatePath, []byte(teammatePage), 0o644); err != nil {
		t.Fatal(err)
	}

	place := crewTeamArtifactsPlace{Files: roots.Files, Dirs: []string{"team/artifacts"}}
	if got, ok := place.own(roots.ID, "report"); ok {
		t.Fatalf("A4 unstamped copy matched by filename: %+v", got)
	}
	if got, ok := place.own(roots.ID, "teammate"); ok {
		t.Fatalf("A4 another project's copy matched: %+v", got)
	}

	// Calling team_share mode=off on this project for either ID must leave both files intact.
	owner := &UserClaims{UserID: "owner", Username: "owner"}
	for _, id := range []string{"report", "teammate"} {
		body, _ := json.Marshal(map[string]any{"action": dashboardTeamAction, "workspace": externalCommandCrewRoot, "dashboard_id": id, "mode": "off"})
		w := httptest.NewRecorder()
		f.api.handleDashboards(w, adminRequest(http.MethodPost, "/api/dashboards", string(body), owner, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("stop sharing %s: %d %s", id, w.Code, w.Body.String())
		}
	}
	if _, err := os.Stat(unstampedPath); err != nil {
		t.Fatalf("A4 Stop sharing deleted unstamped file: %v", err)
	}
	if _, err := os.Stat(teammatePath); err != nil {
		t.Fatalf("A4 Stop sharing deleted teammate's stamped file: %v", err)
	}
}

// #7736: an unowned workflow used to lose even the sole selected app assistant.
func TestAppWorkflowRouteUsesSelectedOwnerOrSoleAppAgent(t *testing.T) {
	for _, tc := range []struct {
		owner      string
		agents     []string
		standalone bool
		want       string
	}{
		{"", []string{"a"}, false, "a"},
		{"", []string{"a", "b"}, false, ""},
		{"src:chat:b", []string{"a", "b"}, false, "b"},
		{"src:chat:b", []string{"a"}, false, "a"},
		{"src:chat:b", nil, true, "workflow"},
	} {
		if got := appWorkflowRoute(tc.standalone, "src", tc.owner, tc.agents); got != tc.want {
			t.Errorf("route for %+v: got %q", tc, got)
		}
	}
}

// #7742: the caller stopped waiting while the assistant kept checking.
func TestAppAgentWaitDeadlineIsNotSetupFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	if got := appAgentCheckResult(ctx, "", ctx.Err()); got != "turn_timeout" {
		t.Fatal(got)
	}
	if got := appAgentCheckResult(ctx, "Missing connection", nil); got != "agent_blocked" {
		t.Fatal(got)
	}
	if got := appAgentCheckResult(ctx, "APP_READY\nChecked saved data", nil); got != "" {
		t.Fatal(got)
	}
}

// #7803: a stale Team response must not select a different project, even
// when both projects have the same display name.
func TestAppShareLinkedProjectReview(t *testing.T) {
	v := appTeamDestinations{}
	v.Team.On = true
	v.Projects = []crewTeamTabOnlineProject{{ProjectID: "one", Name: "Demo"}, {ProjectID: "two", Name: "Demo"}, {ProjectID: "one", Name: "Demo"}}
	var out appPublishResult
	if err := v.resolve("source", "", "network", &out, nil); err != nil || len(out.Projects) != 2 || out.Projects[0].Name == out.Projects[1].Name {
		t.Fatalf("ambiguous choices: %v %v", out.Projects, err)
	}
	if err := v.resolve("source", "two", "network", &appPublishResult{}, nil); err != nil {
		t.Fatal(err)
	}
	if err := v.resolve("source", "removed", "network", &appPublishResult{}, nil); err == nil {
		t.Fatal("accepted removed link")
	}
	var unavailable appPublishResult
	offline := v.resolve("source", "two", "network", &unavailable, context.DeadlineExceeded)
	denied := v.resolve("source", "two", "network", &unavailable, &crewRemoteHTTPError{Status: 403})
	missing := (appTeamDestinations{Team: v.Team}).resolve("source", "", "network", &unavailable, nil)
	for _, test := range []struct {
		err    error
		reason string
		status int
	}{
		{offline, "timeout", 0}, {denied, "team_access", 403}, {missing, "no_link", 0},
		{&crewRemoteHTTPError{Status: 409, Message: "private response"}, "remote_refusal", 409},
	} {
		if reason, status := appRefusal(test.err); reason != test.reason || status != test.status {
			t.Fatalf("refusal: %s %d, want %s %d", reason, status, test.reason, test.status)
		}
	}
	if offline == nil || denied == nil || missing == nil || offline.Error() == denied.Error() || offline.Error() == missing.Error() || len(unavailable.Projects) != 0 {
		t.Fatalf("offline=%v denied=%v missing=%v choices=%v", offline, denied, missing, unavailable.Projects)
	}
}

func TestLinkedWorkflowUsesStandaloneReceipt(t *testing.T) {
	if workflowReceiptKey("target", "team", "source", "shared") != "release:target:"+appReleaseID("team", "source", "workflow:shared") {
		t.Fatal("standalone and app identities differ")
	}
}
