package dashboards

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
)

// PLAT-750-50: unmanaged HTML is a file, not a dashboard definition.
func TestDashboardDiscoveryExcludesUnmanagedFiles(t *testing.T) {
	docs := t.TempDir()
	root := "Crew/example"
	if err := os.MkdirAll(filepath.Join(docs, root, "db/reports"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docs, root, "db/reports/index.html"), []byte("<h1>File</h1>"), 0644); err != nil {
		t.Fatal(err)
	}
	out, err := Execute(context.Background(), docs, Request{Root: root, Action: "list", Edit: true})
	if err != nil || len(out.Dashboards) != 0 {
		t.Fatalf("unmanaged listing: %+v %v", out, err)
	}
}

// The workspace service receives authoring admission from the API, and must
// still enforce it and folder grants before removing the definition.
func TestDashboardDeleteKeepsFilesAndRefusesRunAccess(t *testing.T) {
	docs := t.TempDir()
	root := "Workflow/example"
	if err := os.MkdirAll(filepath.Join(docs, root), 0755); err != nil {
		t.Fatal(err)
	}
	call := func(req Request) (Result, error) { req.Root = root; return Execute(context.Background(), docs, req) }
	created, err := call(Request{Action: "create", ID: "overview", Title: "Overview", Edit: true, Files: map[string]string{"index.html": "<h1>Overview</h1>"}})
	if err != nil {
		t.Fatal(err)
	}
	rev := created.Dashboard.Revision
	for _, req := range []Request{
		{Action: "delete", ID: "overview"},
		{Action: "delete", ID: "overview", Edit: true, Guard: &wf.FolderGuard{WritePaths: []string{"other"}}},
	} {
		if _, err = call(req); wf.StatusCode(err) != 403 {
			t.Fatalf("delete admission: %v", err)
		}
	}
	deleted, err := call(Request{Action: "delete", ID: "overview", Edit: true})
	if err != nil || !deleted.Deleted {
		t.Fatalf("delete: %+v %v", deleted, err)
	}
	if _, err = os.Stat(filepath.Join(docs, root, StatePath("overview"))); !os.IsNotExist(err) {
		t.Fatalf("record remains: %v", err)
	}
	if _, err = os.Stat(filepath.Join(docs, root, Document("overview", rev))); err != nil {
		t.Fatalf("revision removed: %v", err)
	}
	listed, err := call(Request{Action: "list", Edit: true})
	if err != nil || len(listed.Dashboards) != 0 {
		t.Fatalf("deleted listed: %+v %v", listed, err)
	}
	if _, err = call(Request{Action: "resolve", DocumentPath: Document("overview", rev)}); err == nil {
		t.Fatal("deleted revision still resolves")
	}
	// Undo of a delete (the Artifacts page's Undo): the page lists again with its revision.
	if _, err = call(Request{Action: "undelete", ID: "overview"}); wf.StatusCode(err) != 403 {
		t.Fatalf("undelete without edit access: %v", err)
	}
	back, err := call(Request{Action: "undelete", ID: "overview", Edit: true})
	if err != nil || back.Dashboard == nil || back.Dashboard.Revision != rev {
		t.Fatalf("undelete: %+v %v", back, err)
	}
	if listed, err = call(Request{Action: "list"}); err != nil || len(listed.Dashboards) != 1 {
		t.Fatalf("undeleted page not listed: %+v %v", listed, err)
	}
}

// There are no drafts (owner, 9 Dec 2026): every save is what people open, earlier revisions stay readable for
// restore, and folder grants still bound every write.
func TestDashboardSaveIsLiveAndGuards(t *testing.T) {
	docs := t.TempDir()
	root := "Workflow/example"
	if err := os.MkdirAll(filepath.Join(docs, root), 0755); err != nil {
		t.Fatal(err)
	}
	call := func(req Request) Result {
		t.Helper()
		req.Root = root
		out, err := Execute(context.Background(), docs, req)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	first := call(Request{Action: "create", ID: "overview", Title: "Overview", Edit: true, Files: map[string]string{"index.html": "<html><title>Overview</title><body>first {{dashboard_scripts}}</body></html>", "scripts/data.py": "print('{}')"}})
	rev1 := first.Dashboard.Revision
	if live := call(Request{Action: "resolve", DocumentPath: Document("overview", "")}); live.ResolvedPath != Document("overview", rev1) {
		t.Fatalf("a new dashboard is not live: %+v", live)
	}
	second := call(Request{Action: "update", ID: "overview", ExpectedRevision: rev1, Edit: true, Files: map[string]string{"index.html": "<html><title>Overview</title><body>second</body></html>"}})
	rev2 := second.Dashboard.Revision
	if live := call(Request{Action: "resolve", DocumentPath: Document("overview", "")}); live.ResolvedPath != Document("overview", rev2) {
		t.Fatalf("a save is not live: %+v", live)
	}
	if got := call(Request{Action: "get", ID: "overview"}); got.Snapshot.Files["index.html"] != second.Snapshot.Files["index.html"] {
		t.Fatal("people opening the dashboard do not see the latest save")
	}
	if earlier := call(Request{Action: "resolve", DocumentPath: Document("overview", rev1)}); earlier.ResolvedPath != Document("overview", rev1) {
		t.Fatalf("an earlier revision must stay readable: %+v", earlier)
	}
	if _, err := Execute(context.Background(), docs, Request{Root: root, Action: "update", ID: "overview", ExpectedRevision: rev1, Edit: true}); wf.StatusCode(err) != 409 {
		t.Fatalf("stale edit accepted: %v", err)
	}
	// A small edit changes one place, or saves nothing.
	for find, want := range map[string]int{"second": 0, "nowhere": 400, "Overview</": 0, "<": 400} {
		live := call(Request{Action: "get", ID: "overview"})
		out, err := Execute(context.Background(), docs, Request{Root: root, Action: "update", ID: "overview", ExpectedRevision: live.Dashboard.Revision, Edit: true, Edits: []Edit{{Find: find, Replace: "[" + find + "]"}}})
		if want != 0 {
			if wf.StatusCode(err) != want {
				t.Fatalf("edit of %q: %v", find, err)
			}
			continue
		}
		if err != nil || out.Snapshot.Files["index.html"] != strings.Replace(live.Snapshot.Files["index.html"], find, "["+find+"]", 1) {
			t.Fatalf("edit of %q: %v", find, err)
		}
		call(Request{Action: "update", ID: "overview", ExpectedRevision: out.Dashboard.Revision, Edit: true, Files: second.Snapshot.Files})
	}
	for _, p := range []string{"../db.sqlite", "db.sqlite", "scripts/.env", "scripts/../../workflow.json"} {
		_, err := Execute(context.Background(), docs, Request{Root: root, Action: "update", ID: "overview", ExpectedRevision: rev2, Edit: true, Files: map[string]string{p: "bad"}})
		if wf.StatusCode(err) != 400 {
			t.Fatalf("unsafe %q accepted: %v", p, err)
		}
	}
	if _, err := Execute(context.Background(), docs, Request{Root: root, Action: "update", ID: "overview", ExpectedRevision: rev2, Files: map[string]string{"index.html": "<p>x</p>"}}); wf.StatusCode(err) != 403 {
		t.Fatalf("save without edit access: %v", err)
	}
	denied := Request{Root: root, Action: "restore", ID: "overview", Revision: rev1, ExpectedRevision: rev2, Edit: true, Guard: &wf.FolderGuard{WritePaths: []string{"docs"}}}
	if _, err := Execute(context.Background(), docs, denied); wf.StatusCode(err) != 403 {
		t.Fatalf("guard widened: %v", err)
	}
	call(Request{Action: "restore", ID: "overview", Revision: rev1, ExpectedRevision: rev2, Edit: true})
	if call(Request{Action: "resolve", DocumentPath: Document("overview", "")}).ResolvedPath != Document("overview", rev1) {
		t.Fatal("restore did not switch live pointer")
	}
	if err := os.MkdirAll(filepath.Join(docs, "Workflow/unsafe"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(docs, root), filepath.Join(docs, "Workflow/unsafe/db")); err != nil {
		t.Fatal(err)
	}
	if _, err := Execute(context.Background(), docs, Request{Root: "Workflow/unsafe", Action: "create", ID: "bad", Title: "Bad", Edit: true, Files: map[string]string{"index.html": "bad"}}); wf.StatusCode(err) != 403 {
		t.Fatalf("linked write accepted: %v", err)
	}
}

// Script source remains private. Non-slot projects keep service-private page files too.
func TestDashboardScriptsStayPrivate(t *testing.T) {
	docs := t.TempDir()
	root := "Crew/example"
	if err := os.MkdirAll(filepath.Join(docs, root), 0755); err != nil {
		t.Fatal(err)
	}
	out, err := Execute(context.Background(), docs, Request{Root: root, Action: "create", ID: "status", Title: "Status", Edit: true,
		Files: map[string]string{"index.html": "<html><title>S</title></html>", "scripts/data.py": "print('{}')\n"}})
	if err != nil {
		t.Fatal(err)
	}
	page, err := os.Stat(filepath.Join(docs, root, Document("status", out.Dashboard.Revision)))
	if err != nil || page.Mode().Perm() != 0600 {
		t.Fatalf("non-slot page must stay 0600: %v %v", page, err)
	}
	script, err := os.Stat(filepath.Join(docs, root, "dashboards/status", out.Dashboard.Revision, "data.py"))
	if err != nil || script.Mode().Perm() != 0600 {
		t.Fatalf("script must stay 0600: %v %v", script, err)
	}
}

// A page is a motion dashboard when its own code uses the shared motion clock; there is no label (owner, 9 Dec 2026).
func TestMotionComesFromThePageCode(t *testing.T) {
	docs := t.TempDir()
	root := "Crew/example"
	if err := os.MkdirAll(filepath.Join(docs, root), 0755); err != nil {
		t.Fatal(err)
	}
	call := func(req Request) Result {
		t.Helper()
		req.Root = root
		out, err := Execute(context.Background(), docs, req)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	first := call(Request{Action: "create", ID: "playback", Title: "Playback", Edit: true, Files: map[string]string{"index.html": "<title>Playback</title>"}})
	if first.Dashboard.Motion {
		t.Fatal("a page without playback classified as motion")
	}
	rev1 := first.Dashboard.Revision
	played := call(Request{Action: "update", ID: "playback", ExpectedRevision: rev1, Edit: true, Files: map[string]string{"index.html": "<title>Playback</title><script>window.report.motion.create({id:'p',duration:3,render(){}})</script>"}})
	if !played.Dashboard.Motion || !call(Request{Action: "list"}).Dashboards[0].Motion {
		t.Fatal("a page using the motion clock is not listed as motion")
	}
	still := call(Request{Action: "update", ID: "playback", ExpectedRevision: played.Dashboard.Revision, Edit: true, Files: map[string]string{"index.html": "<title>Playback</title>"}})
	if still.Dashboard.Motion {
		t.Fatal("removing playback must leave Motion")
	}
	restored := call(Request{Action: "restore", ID: "playback", ExpectedRevision: still.Dashboard.Revision, Revision: played.Dashboard.Revision, Edit: true})
	if !restored.Dashboard.Motion || !call(Request{Action: "list"}).Dashboards[0].Motion {
		t.Fatal("restore lost revisioned motion metadata")
	}
}

// An Artifact is a finished page with no project data (owner rule): TSX, scripts and data calls are refused; plain HTML saves.
func TestArtifactIsStaticHTML(t *testing.T) {
	docs := t.TempDir()
	root := "Crew/example"
	if err := os.MkdirAll(filepath.Join(docs, root), 0755); err != nil {
		t.Fatal(err)
	}
	yes := true
	for name, files := range map[string]map[string]string{
		"tsx":       {"index.tsx": "export default function Page() { return null }"},
		"script":    {"index.html": "<p>hi</p>", "scripts/data.py": "print(1)"},
		"data call": {"index.html": "<script>window.report.query('select 1')</script>"},
	} {
		if _, err := Execute(context.Background(), docs, Request{Root: root, Action: "create", ID: "page", Title: "Page", Edit: true, Artifact: &yes, Files: files}); err == nil {
			t.Fatalf("%s: artifact with project data must be refused", name)
		}
	}
	if _, err := Execute(context.Background(), docs, Request{Root: root, Action: "create", ID: "page", Title: "Page", Edit: true, Artifact: &yes, Files: map[string]string{"index.html": "<h1>Plan</h1><style>h1{color:red}</style>"}}); err != nil {
		t.Fatalf("plain HTML artifact refused: %v", err)
	}
}

func TestHasAnyAndListUseStateMetadataWithoutReadingSnapshot(t *testing.T) {
	docs := t.TempDir()
	root := "Crew/example"
	if err := os.MkdirAll(filepath.Join(docs, root), 0755); err != nil {
		t.Fatal(err)
	}
	has, err := Execute(context.Background(), docs, Request{Root: root, Action: "has_any"})
	if err != nil || has.HasAny {
		t.Fatalf("empty project has_any = (%v, %v), want (false, nil)", has.HasAny, err)
	}
	created, err := Execute(context.Background(), docs, Request{Root: root, Action: "create", ID: "sales", Title: "Sales Overview", Edit: true, Files: map[string]string{"index.html": "<h1>Sales</h1>"}})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	// Remove the snapshot blob to prove both has_any and list succeed from
	// state.json metadata without opening or unmarshaling the full bundle file.
	if err := os.Remove(filepath.Join(docs, root, snapshotPath("sales", created.Dashboard.Revision))); err != nil {
		t.Fatalf("remove snapshot: %v", err)
	}
	has, err = Execute(context.Background(), docs, Request{Root: root, Action: "has_any"})
	if err != nil || !has.HasAny {
		t.Fatalf("has_any after a save = (%v, %v), want (true, nil)", has.HasAny, err)
	}
	listed, err := Execute(context.Background(), docs, Request{Root: root, Action: "list"})
	if err != nil || len(listed.Dashboards) != 1 || listed.Dashboards[0].Title != "Sales Overview" {
		t.Fatalf("list from state metadata = (%+v, %v), want 1 dashboard 'Sales Overview'", listed.Dashboards, err)
	}
}

// One-off migration (9 Dec 2026): a record saved with the old draft/published fields opens on its latest draft.
func TestLegacyDraftRecordOpensOnLatestDraft(t *testing.T) {
	docs := t.TempDir()
	root := "Crew/example"
	if err := os.MkdirAll(filepath.Join(docs, root), 0755); err != nil {
		t.Fatal(err)
	}
	created, err := Execute(context.Background(), docs, Request{Root: root, Action: "create", ID: "report", Title: "Report", Edit: true, Files: map[string]string{"index.html": "<h1>Report</h1>"}})
	if err != nil {
		t.Fatal(err)
	}
	rev := created.Dashboard.Revision
	legacy := `{"id":"report","draft":"` + rev + `","published":"","history":[],"draft_meta":{"title":"Report"}}`
	if err := os.WriteFile(filepath.Join(docs, root, StatePath("report")), []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	listed, err := Execute(context.Background(), docs, Request{Root: root, Action: "list"})
	if err != nil || len(listed.Dashboards) != 1 || listed.Dashboards[0].Revision != rev {
		t.Fatalf("legacy draft not listed as the dashboard: %+v %v", listed.Dashboards, err)
	}
}

func TestReadOnlyDashboardActionsDoNotBlockOnGlobalWorkspaceLock(t *testing.T) {
	docs := t.TempDir()
	root := "Workflow/lock-free-reads"
	if err := os.MkdirAll(filepath.Join(docs, root), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := Execute(context.Background(), docs, Request{Root: root, Action: "create", ID: "sales", Title: "Sales Overview", Edit: true, Files: map[string]string{"index.html": "<h1>Sales</h1>"}}); err != nil {
		t.Fatalf("create: %v", err)
	}

	release, err := wf.LockWorkspace(context.Background(), docs)
	if err != nil {
		t.Fatalf("LockWorkspace: %v", err)
	}
	defer release()

	readCtx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	has, err := Execute(readCtx, docs, Request{Root: root, Action: "has_any"})
	if err != nil || !has.HasAny {
		t.Fatalf("has_any blocked or failed under global lock: (%v, %v)", has.HasAny, err)
	}
	listed, err := Execute(readCtx, docs, Request{Root: root, Action: "list"})
	if err != nil || len(listed.Dashboards) != 1 {
		t.Fatalf("list blocked or failed under global lock: (%+v, %v)", listed.Dashboards, err)
	}
}

// Speed check 17 Dec: the left menu listed 227 pages to show 3 and resolved the project's storage about seven times
// per page (~315 ms). Listing resolves it a fixed number of times, and the menu's list leaves Artifacts out.
func TestDashboardListResolvesStorageOnceAndSkipsArtifacts(t *testing.T) {
	docs := t.TempDir()
	root := "Crew/example"
	if err := os.MkdirAll(filepath.Join(docs, root), 0755); err != nil {
		t.Fatal(err)
	}
	artifact, plain := true, false
	create := func(id string, kind *bool) {
		t.Helper()
		if _, err := Execute(context.Background(), docs, Request{Root: root, Action: "create", ID: id, Title: id, Artifact: kind, Edit: true, Files: map[string]string{"index.html": "<p>Page</p>"}}); err != nil {
			t.Fatal(err)
		}
	}
	list := func(skip bool) ([]Dashboard, int) {
		t.Helper()
		r, err := openProjectRoot(docs, root)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		rows, err := listDashboards(r, Request{Root: root, Action: "list", SkipArtifacts: skip})
		if err != nil {
			t.Fatal(err)
		}
		return rows, r.routes
	}
	create("sales", &plain)
	create("plan-a", &artifact)
	_, few := list(false)
	for _, id := range []string{"plan-b", "plan-c", "plan-d", "plan-e"} {
		create(id, &artifact)
	}
	rows, many := list(false)
	if len(rows) != 6 || many != few {
		t.Fatalf("listed %d pages with %d path resolutions, want 6 pages with %d as for 2 pages", len(rows), many, few)
	}
	if rows, _ = list(true); len(rows) != 1 || rows[0].ID != "sales" || rows[0].UpdatedAt == 0 {
		t.Fatalf("list without artifacts = %+v, want only sales with its save time", rows)
	}
	// A linked record is still refused, never followed.
	if err := os.Remove(filepath.Join(docs, root, StatePath("plan-a"))); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(docs, root, StatePath("sales")), filepath.Join(docs, root, StatePath("plan-a"))); err != nil {
		t.Fatal(err)
	}
	if _, err := Execute(context.Background(), docs, Request{Root: root, Action: "list"}); wf.StatusCode(err) != 403 {
		t.Fatalf("linked record: %v, want 403", err)
	}
}

func TestDashboardCanvasFollowsBundledCSS(t *testing.T) {
	for _, styled := range []bool{false, true} {
		entry := "export default function Page() { return null }"
		if styled {
			entry = "import './layout.css';" + entry
		}
		files, err := CompileTSX("Example", map[string]string{
			"index.tsx": entry, "layout.css": "main { display: grid }",
		})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(files["index.html"], " data-authored-css") != styled {
			t.Fatalf("unexpected canvas for imported CSS = %t", styled)
		}
	}
}

// A page that imports a name the runtime doesn't export saved as valid, then opened as React error #130 (#9181).
func TestTSXImportsOnlyWhatTheRuntimeExports(t *testing.T) {
	for source, missing := range map[string]string{
		`import { ButtonGroup, RefreshButton } from '@agentworks/dashboard'; import React, { useState, type FC } from 'react'; import { Treemap } from 'recharts'; const Page: FC = () => { useState(0); return <React.Fragment><ButtonGroup/><RefreshButton/><Treemap/></React.Fragment> }; export default Page`: "",
		`import { ButtonGrid } from '@agentworks/dashboard'; export default () => <ButtonGrid/>`: "ButtonGrid",
		`import * as Kit from '@agentworks/dashboard'; export default () => <Kit.ButtonGrid/>`:   "ButtonGrid",
	} {
		files, err := CompileTSX("Example", map[string]string{"index.tsx": source})
		if missing == "" {
			if err != nil || strings.Contains(files["dashboard-app.js"], "Carousel") {
				t.Fatalf("exported names must compile, and unused ones stay out of the page: %v", err)
			}
		} else if err == nil || !strings.Contains(err.Error(), `@agentworks/dashboard does not export "`+missing+`"`) {
			t.Fatalf("missing export must be named: %v", err)
		}
	}
	var catalog struct{ Components map[string]any }
	if err := json.Unmarshal(ComponentCatalog, &catalog); err != nil {
		t.Fatal(err)
	}
	for name := range catalog.Components {
		if !slices.Contains(runtimeExports()["@agentworks/dashboard"], name) {
			t.Errorf("catalog component %s is not exported", name)
		}
	}
}

// The agent names the page (#8954): its title, description and icon head the page people open and show in the list,
// replacing the page's own head tags but not an inline SVG's <title>.
func TestPageTitleDescriptionAndIcon(t *testing.T) {
	docs := t.TempDir()
	root := "Crew/example"
	if err := os.MkdirAll(filepath.Join(docs, root), 0755); err != nil {
		t.Fatal(err)
	}
	yes := true
	page := `<!doctype html><html><head><title>Old</title><link rel="icon" href="old.png"></head><body><svg><title>Bar</title></svg></body></html>`
	for _, bad := range []string{"chart", "missing.svg", "<b>"} {
		if _, err := Execute(context.Background(), docs, Request{Root: root, Action: "create", ID: "page", Title: "Plan", Icon: bad, Edit: true, Artifact: &yes, Files: map[string]string{"index.html": page}}); err == nil {
			t.Fatalf("icon %q must be refused", bad)
		}
	}
	out, err := Execute(context.Background(), docs, Request{Root: root, Action: "create", ID: "page", Title: "Q4 plan", Description: "Launch  dates\nand owners.", Icon: "📊", Edit: true, Artifact: &yes, Files: map[string]string{"index.html": page}})
	if err != nil {
		t.Fatal(err)
	}
	rendered, err := os.ReadFile(filepath.Join(docs, root, out.ResolvedPath))
	if err != nil {
		t.Fatal(err)
	}
	html := string(rendered)
	if !strings.Contains(html, "<title>Q4 plan</title>") || strings.Contains(html, "<title>Old</title>") || strings.Contains(html, "old.png") ||
		!strings.Contains(html, "<svg><title>Bar</title>") || !strings.Contains(html, `content="Launch dates and owners."`) || !strings.Contains(html, `rel="icon" href="data:image/svg+xml;base64,`) {
		t.Fatalf("page head: %s", html)
	}
	// An update without them keeps them; an icon file sent in the same save counts.
	out, err = Execute(context.Background(), docs, Request{Root: root, Action: "update", ID: "page", ExpectedRevision: out.Dashboard.Revision, Icon: "logo.svg", Edit: true, Files: map[string]string{"logo.svg": `<svg xmlns="http://www.w3.org/2000/svg"/>`}})
	if err != nil {
		t.Fatal(err)
	}
	list, err := Execute(context.Background(), docs, Request{Root: root, Action: "list", Edit: true})
	if err != nil || len(list.Dashboards) != 1 || list.Dashboards[0].Description != "Launch dates and owners." || !strings.HasPrefix(list.Dashboards[0].Icon, "data:image/svg+xml;base64,") {
		t.Fatalf("list: %v %+v", err, list.Dashboards)
	}
	// A cover image is one of the page's image files (#8960); a missing or non-image file is refused.
	for _, bad := range []string{"none.png", "index.html"} {
		if _, err := Execute(context.Background(), docs, Request{Root: root, Action: "update", ID: "page", ExpectedRevision: out.Dashboard.Revision, Image: bad, Edit: true}); err == nil {
			t.Fatalf("image %q must be refused", bad)
		}
	}
	png := "data:image/png;base64,iVBORw0KGgo="
	out, err = Execute(context.Background(), docs, Request{Root: root, Action: "update", ID: "page", ExpectedRevision: out.Dashboard.Revision, Image: "cover.png", Edit: true, Files: map[string]string{"cover.png": png}})
	if err != nil {
		t.Fatal(err)
	}
	if data, kind, err := ImageOf(*out.Snapshot); err != nil || kind != "image/png" || len(data) != 8 || out.Dashboard.Image != "cover.png" {
		t.Fatalf("cover image: %v %s %d %+v", err, kind, len(data), out.Dashboard)
	}
	// An agent's save needs a description and icon, and an App also a cover image (owner, 18 Dec 2026, #8967);
	// a refused save stores nothing. A cover sent inline is kept as a file of the page.
	app := Request{Root: root, Action: "create", ID: "app", Title: "Sales", Icon: "📈", Edit: true, RequireHead: true, Files: map[string]string{"index.html": page}}
	if _, err := Execute(context.Background(), docs, app); err == nil || !strings.Contains(err.Error(), "description") || !strings.Contains(err.Error(), "image") || strings.Contains(err.Error(), "icon (") {
		t.Fatalf("incomplete App must be refused naming what is missing: %v", err)
	}
	app.Description, app.Image = "Sales by region.", png
	out, err = Execute(context.Background(), docs, app)
	if err != nil || out.Dashboard.Image != "cover.png" || out.Snapshot.Files["cover.png"] != png {
		t.Fatalf("inline cover: %v %+v", err, out.Dashboard)
	}
}
