package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/livefeed"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	"github.com/manishiitg/coding-agent-loop/workspace/sqlpolicy"
	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
)

// Actual Streamable HTTP MCP -> authorized service -> real workspace handlers
// -> immutable files -> authenticated live report reads. No storage mock.
func TestDashboardMCPAuthoringAndTeamRead(t *testing.T) {
	f := newExternalToolsFixture(t)
	registry := withProjectOwnerRegistry(t)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","can_create":true,"products":["work","agentworks"]},{"id":"reader","username":"reader","can_create":false,"products":["agentworks"]},{"id":"readonly-owner","username":"readonly-owner","role":"member","products":["agentworks"]},{"id":"outsider","username":"outsider","can_create":true,"products":["agentworks"]}]}`)

	t.Setenv("AGENTWORKS_MCP_BUILDER_ENABLED", "true")
	t.Setenv("PUBLIC_URL", "https://example.com")
	owner := &UserClaims{UserID: "owner", Username: "owner", AccessToken: &accesstokens.Token{ID: "dashboard-writer", Scopes: []string{"dashboards:read", "workflows:read", "files:read", "runs:execute", "builder:chat", "crews:write"}, WorkflowIDs: []string{"invoices"}, AllCrews: true}}
	srv := serveExternalMCP(t, f.api, owner)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cli := dialExternalMCP(t, ctx, srv.URL+externalMCPPath)
	initializeExternalMCP(t, ctx, cli)
	call := func(name string, args map[string]any) map[string]any {
		t.Helper()
		result := callRemoteTool(t, ctx, cli, externalMCPToolCall, map[string]any{"name": name, "arguments": args})
		requireRemoteSuccess(t, result, name)
		var body map[string]any
		if err := json.Unmarshal([]byte(marshalStructured(t, result)), &body); err != nil {
			t.Fatal(err)
		}
		return body
	}
	spec := callRemoteTool(t, ctx, cli, externalMCPToolSpec, map[string]any{"names": []any{"dashboard", "share"}})
	requireRemoteSuccess(t, spec, "dashboard schemas")
	if shares := call("share", map[string]any{"action": "artifact", "mode": "list"}); shares["shares"] == nil {
		t.Fatal("missing Artifact share inventory")
	}
	for _, retired := range []string{"create_dashboard", "get_dashboard_catalog", "get_report_link", "share_dashboard"} {
		result := callRemoteTool(t, ctx, cli, externalMCPToolCall, map[string]any{"name": retired, "arguments": map[string]any{}})
		requireRemoteError(t, result, "retired dashboard entry point", "unknown_tool")
	}
	created := call("dashboard", map[string]any{"action": "create", "workspace": "Workflow/invoices", "dashboard_id": "overview", "title": "Overview", "files": map[string]any{"index.html": "<!doctype html><html><head><title>Overview</title></head><body><p>First</p></body></html>"}})
	rev1 := created["dashboard"].(map[string]any)["revision"].(string)
	validation := call("dashboard", map[string]any{"action": "validate", "workflow_id": "invoices", "dashboard_id": "overview", "revision": rev1})
	if validation["valid"] != true {
		t.Fatalf("validation: %v", validation)
	}
	link := call("dashboard", map[string]any{"action": "link", "workspace": "Workflow/invoices", "dashboard_id": "overview"})["url"].(string)
	parsed, _ := url.Parse(link)
	code := strings.TrimPrefix(parsed.Path, "/d/")
	if strings.Contains(link, "token=") || !strings.HasPrefix(parsed.Path, "/d/") || !validDashboardShortCode(code) {
		t.Fatalf("bad live link: %s", link)
	}
	// PLAT-856 short links name the same authorized dashboard; they do not
	// encode a document query. Resolve the real saved code before file reads.
	resolved := httptest.NewRecorder()
	f.api.handleDashboardByCode(resolved, mux.SetURLVars(adminRequest(http.MethodGet, "/api/dashboards/by-code/"+code, "", owner, nil), map[string]string{"code": code}))
	var target map[string]any
	if resolved.Code != http.StatusOK || json.Unmarshal(resolved.Body.Bytes(), &target) != nil || target["root"] != "Workflow/invoices" || target["document_path"] != "db/reports/managed/overview/index.html" {
		t.Fatalf("short link resolved another dashboard: %d %s", resolved.Code, resolved.Body.String())
	}
	document := target["document_path"].(string)
	updated := call("dashboard", map[string]any{"action": "update", "workspace": "Workflow/invoices", "dashboard_id": "overview", "expected_revision": rev1, "title": "Overview v2", "files": map[string]any{"index.html": "<html><title>Overview</title><body>Second</body></html>"}})
	rev2 := updated["dashboard"].(map[string]any)["revision"].(string)
	// The library is the same HTTP/MCP list and shows the latest save: there are no drafts (owner, 9 Dec 2026).
	library := call("dashboard", map[string]any{"action": "list", "limit": 1})
	if _, ok := library["page_look"]; ok {
		t.Fatal("ordinary list supplied unsolicited page styling")
	}
	branded := call("dashboard", map[string]any{"action": "list", "include_page_look": true})
	if branded["page_look"] == nil {
		t.Fatal("requested brand reference missing")
	}
	liveRows := library["dashboards"].([]any)
	if library["total"] != float64(1) || library["has_more"] != false || len(liveRows) != 1 {
		t.Fatalf("library: %v", library)
	}
	live := liveRows[0].(map[string]any)
	if live["dashboard_id"] != "overview" || live["revision"] != rev2 || live["title"] != "Overview v2" || live["shared_with_me"] != false {
		t.Fatalf("library does not show the latest save: %v", live)
	}
	web := httptest.NewRecorder()
	f.api.handleDashboards(web, adminRequest(http.MethodPost, "/api/dashboards", `{"action":"list","limit":1}`, owner, nil))
	var webList map[string]any
	if web.Code != http.StatusOK || json.Unmarshal(web.Body.Bytes(), &webList) != nil {
		t.Fatalf("website library: %d %s", web.Code, web.Body.String())
	}
	webRows, _ := json.Marshal(webList["dashboards"])
	mcpRows, _ := json.Marshal(library["dashboards"])
	if string(webRows) != string(mcpRows) {
		t.Fatalf("HTTP/MCP library differ: %s / %s", webRows, mcpRows)
	}
	stale := callRemoteTool(t, ctx, cli, externalMCPToolCall, map[string]any{"name": "dashboard", "arguments": map[string]any{"action": "update", "workspace": "Workflow/invoices", "dashboard_id": "overview", "expected_revision": rev1, "files": map[string]any{"index.html": "<p>stale</p>"}}})
	requireRemoteError(t, stale, "stale save", "revision_conflict")
	reader := &UserClaims{UserID: "reader", Username: "reader", AccessToken: &accesstokens.Token{ID: "reader", Scopes: []string{"dashboards:read"}, WorkflowIDs: []string{"invoices"}, AllCrews: true}}
	rsrv := serveExternalMCP(t, f.api, reader)
	rcli := dialExternalMCP(t, ctx, rsrv.URL+externalMCPPath)
	initializeExternalMCP(t, ctx, rcli)
	guide := callRemoteTool(t, ctx, rcli, externalMCPToolCall, map[string]any{"name": "help", "arguments": map[string]any{"action": "topic", "topic": "dashboard-authoring"}})
	requireRemoteSuccess(t, guide, "dashboard-only connection usage guidance")
	// A read-only connection is shown one dashboard tool without write actions,
	// and no old names.
	menu := marshalStructured(t, callRemoteTool(t, ctx, rcli, externalMCPToolSpec, map[string]any{}))
	if !strings.Contains(menu, `"name":"dashboard"`) || strings.Contains(menu, "list_dashboards") {
		t.Fatalf("reader menu: %s", menu)
	}
	readerSpec := marshalStructured(t, callRemoteTool(t, ctx, rcli, externalMCPToolSpec, map[string]any{"names": []any{"dashboard"}}))
	if !strings.Contains(readerSpec, `"link"`) || strings.Contains(readerSpec, `"restore"`) || strings.Contains(readerSpec, `"create"`) {
		t.Fatalf("reader dashboard actions: %s", readerSpec)
	}
	requireRemoteError(t, callRemoteTool(t, ctx, rcli, externalMCPToolCall, map[string]any{"name": "dashboard", "arguments": map[string]any{"action": "restore", "workspace": "Workflow/invoices", "dashboard_id": "overview", "expected_revision": rev2, "revision": rev1}}), "reader restore", "insufficient_scope")
	discovered := callRemoteTool(t, ctx, rcli, externalMCPToolCall, map[string]any{"name": "dashboard", "arguments": map[string]any{"action": "list"}})
	requireRemoteSuccess(t, discovered, "reader discovery")
	text := marshalStructured(t, discovered)
	if !strings.Contains(text, "overview") || strings.Contains(text, "secret") {
		t.Fatalf("wrong discovery: %s", text)
	}
	denied := callRemoteTool(t, ctx, rcli, externalMCPToolCall, map[string]any{"name": "dashboard", "arguments": map[string]any{"action": "update", "workspace": "Workflow/invoices", "dashboard_id": "overview", "expected_revision": rev2}})
	if !denied.IsError {
		t.Fatal("read connection can edit")
	}
	direct := callRemoteTool(t, ctx, rcli, externalMCPToolCall, map[string]any{"name": "dashboard", "arguments": map[string]any{"action": "link", "workflow_id": "invoices", "document_path": "db/reports/managed/overview/index.html"}})
	requireRemoteSuccess(t, direct, "read-only direct URL")
	// Website ownership cannot upgrade a read-only or retired dashboard grant.
	for _, scopes := range [][]string{{"dashboards:read"}, {"dashboards:read", "dashboards:write"}, {"dashboards:read", "code:run"}} {
		limited := &UserClaims{UserID: "owner", Username: "owner", AccessToken: &accesstokens.Token{ID: "limited", Scopes: scopes, WorkflowIDs: []string{"invoices"}, AllCrews: true}}
		limitedSrv := serveExternalMCP(t, f.api, limited)
		limitedClient := dialExternalMCP(t, ctx, limitedSrv.URL)
		initializeExternalMCP(t, ctx, limitedClient)
		got := callRemoteTool(t, ctx, limitedClient, externalMCPToolCall, map[string]any{"name": "dashboard", "arguments": map[string]any{"action": "update", "workflow_id": "invoices", "dashboard_id": "overview", "expected_revision": rev2}})
		if !got.IsError {
			t.Fatal("non-authoring consent edited a dashboard", scopes)
		}
	}
	// The same stable link serves the latest save; earlier revisions stay readable to people who may open it.
	read := func(p string, claims *UserClaims) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, reportPreviewAPIPrefix+"file?workspace=Workflow/invoices&path="+url.QueryEscape(p), nil)
		r = r.WithContext(context.WithValue(r.Context(), UserContextKey, claims))
		w := httptest.NewRecorder()
		f.api.handleReportPreviewFile(w, r)
		return w
	}
	if w := read(document, &UserClaims{UserID: "reader"}); w.Code != 200 || !strings.Contains(w.Body.String(), "Second") {
		t.Fatalf("live read: %d %s", w.Code, w.Body.String())
	}
	if w := read("db/reports/managed/overview/"+rev1+"/index.html", &UserClaims{UserID: "reader"}); w.Code != 200 || !strings.Contains(w.Body.String(), "First") {
		t.Fatalf("earlier revision: %d %s", w.Code, w.Body.String())
	}
	if w := read(document, &UserClaims{UserID: "outsider"}); w.Code != 403 {
		t.Fatalf("link granted access: %d", w.Code)
	}
	if again := call("dashboard", map[string]any{"action": "link", "workspace": "Workflow/invoices", "dashboard_id": "overview"})["url"]; again != link {
		t.Fatalf("URL changed: %s -> %v", link, again)
	}
	call("dashboard", map[string]any{"action": "restore", "workspace": "Workflow/invoices", "dashboard_id": "overview", "expected_revision": rev2, "revision": rev1})
	// PLAT-750-90: the save check must not apply a homemade JS/DOM checker.
	// The page creates its target at runtime; future browser APIs can be guarded.
	browserPage := `<html><body><script>
const target = document.createElement('div'); target.id = ['dynamic', 'target'].join('-'); document.body.append(target);
document.getElementById('dynamic-target').textContent = 'Ready';
if (typeof FutureBrowserAPI !== 'undefined') new FutureBrowserAPI();
</script></body></html>`
	// A save tells open pages to show the new version (#7153).
	feed := livefeed.Default.Subscribe()
	defer livefeed.Default.Unsubscribe(feed)
	browserSave := call("dashboard", map[string]any{"action": "update", "workspace": "Workflow/invoices", "dashboard_id": "overview", "expected_revision": rev1, "files": map[string]any{"index.html": browserPage}})
	if check, _ := browserSave["check"].(map[string]any); check == nil || check["valid"] != true {
		t.Fatalf("a runtime-built page failed the save check: %v", browserSave["check"])
	}
	if notices, _ := feed.Drain(); !slices.Contains(notices, livefeed.Notice{Kind: livefeed.Report, Workflow: "Workflow/invoices"}) {
		t.Fatalf("the save did not notify open pages: %v", notices)
	}
	browserRevision := browserSave["dashboard"].(map[string]any)["revision"]
	// A save is live at once, so its reply carries the check for the agent to fix.
	badSave := call("dashboard", map[string]any{"action": "update", "workspace": "Workflow/invoices", "dashboard_id": "overview", "expected_revision": browserRevision, "files": map[string]any{"index.html": "<html><body><script>window.report.unknown()</script></body></html>"}})
	if check, _ := badSave["check"].(map[string]any); check == nil || check["valid"] != false {
		t.Fatalf("the save reply must report the invalid page: %v", badSave["check"])
	}
	// Preview credentials retain their originating connection's live bounds,
	// even for a legacy document that has no bundle resolver.
	previewClaims := *owner
	previewClaims.Scope = reportPreviewScope
	previewClaims.ScopeWorkspace = "Workflow/invoices"
	previewClaims.PreviewConnectionID = owner.AccessToken.ID
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	if err := reportPreviewReadable(request, &previewClaims, "Workflow/invoices"); err != nil {
		t.Fatalf("authorized preview: %v", err)
	}
	restricted := *owner.AccessToken
	restricted.WorkflowIDs = []string{"other"}
	previewClaims.AccessToken = &restricted
	if err := reportPreviewReadable(request, &previewClaims, "Workflow/invoices"); err == nil {
		t.Fatal("preview widened revoked workflow bounds")
	}
	// Crew uses the same save/read path at its canonical root.
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","can_create":true,"products":["agentworks","work"]},{"id":"reader","username":"reader","products":["agentworks","work"]}]}`)
	reader.AccessToken.ProjectKind = "work"
	reader.AccessToken.Scopes = append(reader.AccessToken.Scopes, "crews:read")
	// The changed product grants invalidate the owner's catalog; reconnect
	// both clients before testing Crew operations under the new grants.
	cli = reconnectAfterCatalogChange(t, ctx, cli, srv.URL+externalMCPPath)
	rcli = dialExternalMCP(t, ctx, rsrv.URL+externalMCPPath)
	initializeExternalMCP(t, ctx, rcli)
	stubCrewLookups(t, map[string]string{"Crew/dashboard-team": "owner"}, nil)
	registerTestCrew(t, "dashboard-team", "owner", false, "dashboard-team")
	if err := registry.SetRunPeople("work", "dashboard-team", []string{"reader"}); err != nil {
		t.Fatal(err)
	}
	f.write(t, "Crew/dashboard-team/.agentworks/settings/product.json", `{"id":"dashboard-team","product":"work","title":"Team"}`)
	crewCreated := call("dashboard", map[string]any{"action": "create", "workspace": "Crew/dashboard-team", "dashboard_id": "team", "title": "Team", "files": map[string]any{"index.html": "<html><title>Team</title><body>Shared Crew</body></html>"}})
	crewRevision := crewCreated["dashboard"].(map[string]any)["revision"].(string)
	crewList := callRemoteTool(t, ctx, rcli, externalMCPToolCall, map[string]any{"name": "dashboard", "arguments": map[string]any{"action": "list", "workspace": "Crew/dashboard-team"}})
	requireRemoteSuccess(t, crewList, "Crew reader discovery through canonical root")
	if !strings.Contains(marshalStructured(t, crewList), "document=") {
		t.Fatal("Crew discovery lacks its live URL")
	}
	crewRequest := httptest.NewRequest(http.MethodGet, reportPreviewAPIPrefix+"file?workspace=Crew/dashboard-team&path=db/reports/managed/team/index.html", nil)
	crewRequest = crewRequest.WithContext(context.WithValue(crewRequest.Context(), UserContextKey, &UserClaims{UserID: "reader", Username: "reader"}))
	crewResponse := httptest.NewRecorder()
	f.api.handleReportPreviewFile(crewResponse, crewRequest)
	if crewResponse.Code != 200 || !strings.Contains(crewResponse.Body.String(), "Shared Crew") {
		t.Fatalf("Crew reader: %d %s", crewResponse.Code, crewResponse.Body.String())
	}
	// Crew authoring uses current Crew consent, including folder grants.
	owner.AccessToken.Scopes = []string{"dashboards:read", "crews:write"}
	cli = dialExternalMCP(t, ctx, srv.URL+externalMCPPath)
	initializeExternalMCP(t, ctx, cli)
	for _, deniedCase := range []struct {
		user   string
		scopes []string
		ids    []string
		root   string
		id     string
		rev    string
	}{
		{"reader", []string{"dashboards:read", "crews:write"}, []string{"invoices"}, "Crew/dashboard-team", "team", crewRevision},
		{"owner", []string{"dashboards:read", "crews:review"}, []string{"invoices"}, "Crew/dashboard-team", "team", crewRevision},
	} {
		claims := &UserClaims{UserID: deniedCase.user, Username: deniedCase.user, AccessToken: &accesstokens.Token{ID: "denied", Scopes: deniedCase.scopes, WorkflowIDs: deniedCase.ids, AllCrews: true}}
		data, _ := json.Marshal(map[string]any{"workspace": deniedCase.root, "action": "update", "dashboard_id": deniedCase.id, "expected_revision": deniedCase.rev})
		response := httptest.NewRecorder()
		f.api.handleDashboards(response, adminRequest(http.MethodPost, "/api/dashboards", string(data), claims, nil))
		if response.Code == 200 {
			t.Fatal("denied author edited", deniedCase.user, deniedCase.scopes, deniedCase.root)
		}
	}
	// Folder caps still refuse a dashboard mutation with otherwise valid consent.
	owner.AccessToken.FileGuard = &wf.FolderGuard{WritePaths: []string{"docs"}}
	folderDenied := callRemoteTool(t, ctx, cli, externalMCPToolCall, map[string]any{"name": "dashboard", "arguments": map[string]any{"action": "update", "workspace": "Crew/dashboard-team", "dashboard_id": "team", "expected_revision": crewRevision, "files": map[string]any{"index.html": "<html><title>Team</title><body>Changed</body></html>"}}})
	if !folderDenied.IsError {
		t.Fatal("dashboard edit bypassed folder caps")
	}
	owner.AccessToken.FileGuard = nil
	// The existing connection loses editing immediately when the account is disabled.
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","role":"member","disabled":true,"products":["work"]}]}`)
	data, _ := json.Marshal(map[string]any{"workspace": "Crew/dashboard-team", "action": "update", "dashboard_id": "team", "expected_revision": crewRevision})
	roleDenied := httptest.NewRecorder()
	f.api.handleDashboards(roleDenied, adminRequest(http.MethodPost, "/api/dashboards", string(data), owner, nil))
	if roleDenied.Code != http.StatusForbidden {
		t.Fatal("disabled account retained dashboard editing", roleDenied.Code, roleDenied.Body.String())
	}
}

// #7565: never round large identifiers or overwrite rows already in the destination.
func TestAppSeedPreservesIDsAndRejectsExistingTables(t *testing.T) {
	db, e := sql.Open("sqlite", ":memory:")
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	seed := appSeed{Name: "events", Schema: "CREATE TABLE events(id INTEGER PRIMARY KEY, label TEXT)", Columns: []string{"id", "label"}, Rows: `[[9007199254740993,"one"],[2,null]]`}
	statements, e := appSeedStatements([]appSeed{seed})
	if e != nil {
		t.Fatal(e)
	}
	for _, op := range statements {
		if e = sqlpolicy.ValidateMutation(op.SQL); e != nil {
			t.Fatal(e)
		}
		if _, e = db.Exec(op.SQL, op.Params...); e != nil {
			t.Fatal(e)
		}
	}
	if statements[0].RequireNewTable != seed.Name {
		t.Fatal("reimport must refuse existing data")
	}
	var id int64
	if e = db.QueryRow("SELECT id FROM events WHERE label IS NOT NULL").Scan(&id); e != nil || id != 9007199254740993 {
		t.Fatalf("id %d: %v", id, e)
	}
	seed.Schema = "CREATE TABLE other(id INTEGER)"
	if _, e = appSeedStatements([]appSeed{seed}); e == nil {
		t.Fatal("accepted mismatched table")
	}
}

// #7565: published tabs can share prefixes, or one destination can be
// another source. Neither case should change the wrong agent ID.
func TestAppLinksRouteDistinctAgents(t *testing.T) {
	routes := map[string]string{"a": "ab", "ab": "b"}
	if got := remapAgentIDs(`["a",'ab',"abc"]`, routes); got != `["ab",'b',"abc"]` {
		t.Fatal(got)
	}
	available := appPublishResult{LocalAgents: []appChoice{{ID: "a"}, {ID: "ab"}}}
	links := appLinks{Agents: []string{"a", "ab"}}
	if err := links.check(available); err != nil {
		t.Fatal(err)
	}
	links.Timers = []string{"other-project"}
	if links.check(available) == nil {
		t.Fatal("unavailable schedule accepted")
	}
}
