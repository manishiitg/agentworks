package dashboards

import (
	"context"
	"os"
	"path/filepath"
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
	out, err := Execute(context.Background(), docs, Request{Root: root, Action: "list", IncludeDraft: true})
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
	created, err := call(Request{Action: "create", ID: "overview", Title: "Overview", IncludeDraft: true, Files: map[string]string{"index.html": "<h1>Overview</h1>"}})
	if err != nil {
		t.Fatal(err)
	}
	rev := created.Dashboard.Revision
	if _, err = call(Request{Action: "publish", ID: "overview", IncludeDraft: true, ExpectedRevision: rev}); err != nil {
		t.Fatal(err)
	}
	for _, req := range []Request{
		{Action: "delete", ID: "overview"},
		{Action: "delete", ID: "overview", IncludeDraft: true, Guard: &wf.FolderGuard{WritePaths: []string{"other"}}},
	} {
		if _, err = call(req); wf.StatusCode(err) != 403 {
			t.Fatalf("delete admission: %v", err)
		}
	}
	deleted, err := call(Request{Action: "delete", ID: "overview", IncludeDraft: true})
	if err != nil || !deleted.Deleted {
		t.Fatalf("delete: %+v %v", deleted, err)
	}
	if _, err = os.Stat(filepath.Join(docs, root, StatePath("overview"))); !os.IsNotExist(err) {
		t.Fatalf("record remains: %v", err)
	}
	if _, err = os.Stat(filepath.Join(docs, root, Document("overview", rev))); err != nil {
		t.Fatalf("revision removed: %v", err)
	}
	listed, err := call(Request{Action: "list", IncludeDraft: true})
	if err != nil || len(listed.Dashboards) != 0 {
		t.Fatalf("deleted listed: %+v %v", listed, err)
	}
	if _, err = call(Request{Action: "resolve", DocumentPath: Document("overview", rev)}); err == nil {
		t.Fatal("deleted revision still resolves")
	}
	// Undo of a delete (the Artifacts page's Undo): the page lists again with its published revision.
	if _, err = call(Request{Action: "undelete", ID: "overview"}); wf.StatusCode(err) != 403 {
		t.Fatalf("undelete without edit access: %v", err)
	}
	back, err := call(Request{Action: "undelete", ID: "overview", IncludeDraft: true})
	if err != nil || back.Dashboard == nil || back.Dashboard.Published != rev {
		t.Fatalf("undelete: %+v %v", back, err)
	}
	if listed, err = call(Request{Action: "list"}); err != nil || len(listed.Dashboards) != 1 {
		t.Fatalf("undeleted page not listed: %+v %v", listed, err)
	}
}

// This drives the durable bundle path, including readers while a new draft
// exists. Publication must never expose a partial or unapproved revision.
func TestDashboardPublicationAndGuards(t *testing.T) {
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
	first := call(Request{Action: "create", ID: "overview", Title: "Overview", IncludeDraft: true, Files: map[string]string{"index.html": "<html><title>Overview</title><body>first {{dashboard_scripts}}</body></html>", "scripts/data.py": "print('{}')"}})
	rev1 := first.Dashboard.Revision
	if _, err := Execute(context.Background(), docs, Request{Root: root, Action: "resolve", DocumentPath: Document("overview", rev1)}); wf.StatusCode(err) != 403 {
		t.Fatalf("unpublished draft exposed: %v", err)
	}
	call(Request{Action: "publish", ID: "overview", ExpectedRevision: rev1, IncludeDraft: true})
	second := call(Request{Action: "update", ID: "overview", ExpectedRevision: rev1, IncludeDraft: true, Files: map[string]string{"index.html": "<html><title>Overview</title><body>second</body></html>"}})
	rev2 := second.Dashboard.Revision
	live := call(Request{Action: "resolve", DocumentPath: Document("overview", "")})
	if live.ResolvedPath != Document("overview", rev1) {
		t.Fatalf("draft replaced live revision: %+v", live)
	}
	published := call(Request{Action: "get", ID: "overview"})
	if published.Snapshot.Files["index.html"] != first.Snapshot.Files["index.html"] {
		t.Fatal("published snapshot mutated")
	}
	if _, err := Execute(context.Background(), docs, Request{Root: root, Action: "update", ID: "overview", ExpectedRevision: rev1, IncludeDraft: true}); wf.StatusCode(err) != 409 {
		t.Fatalf("stale edit accepted: %v", err)
	}
	for _, p := range []string{"../db.sqlite", "db.sqlite", "scripts/.env", "scripts/../../workflow.json"} {
		_, err := Execute(context.Background(), docs, Request{Root: root, Action: "update", ID: "overview", ExpectedRevision: rev2, IncludeDraft: true, Files: map[string]string{p: "bad"}})
		if wf.StatusCode(err) != 400 {
			t.Fatalf("unsafe %q accepted: %v", p, err)
		}
	}
	denied := Request{Root: root, Action: "publish", ID: "overview", ExpectedRevision: rev2, IncludeDraft: true, Guard: &wf.FolderGuard{WritePaths: []string{"docs"}}}
	if _, err := Execute(context.Background(), docs, denied); wf.StatusCode(err) != 403 {
		t.Fatalf("guard widened: %v", err)
	}
	call(Request{Action: "publish", ID: "overview", ExpectedRevision: rev2, IncludeDraft: true})
	call(Request{Action: "restore", ID: "overview", Revision: rev1, ExpectedRevision: rev2, IncludeDraft: true})
	if call(Request{Action: "resolve", DocumentPath: Document("overview", "")}).ResolvedPath != Document("overview", rev1) {
		t.Fatal("restore did not switch live pointer")
	}
	if err := os.MkdirAll(filepath.Join(docs, "Workflow/unsafe"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(docs, root), filepath.Join(docs, "Workflow/unsafe/db")); err != nil {
		t.Fatal(err)
	}
	if _, err := Execute(context.Background(), docs, Request{Root: "Workflow/unsafe", Action: "create", ID: "bad", Title: "Bad", IncludeDraft: true, Files: map[string]string{"index.html": "bad"}}); wf.StatusCode(err) != 403 {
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
	out, err := Execute(context.Background(), docs, Request{Root: root, Action: "create", ID: "status", Title: "Status", IncludeDraft: true,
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

func TestMotionLabelFollowsPublishedRevision(t *testing.T) {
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
	first := call(Request{Action: "create", ID: "playback", Title: "Playback", IncludeDraft: true, Files: map[string]string{"index.html": "<title>Playback</title>"}})
	if first.Dashboard.Motion {
		t.Fatal("ordinary dashboard classified as motion")
	}
	rev1 := first.Dashboard.Revision
	call(Request{Action: "publish", ID: "playback", ExpectedRevision: rev1, IncludeDraft: true})
	yes, no := true, false
	draft := call(Request{Action: "update", ID: "playback", ExpectedRevision: rev1, IncludeDraft: true, Motion: &yes})
	rev2 := draft.Dashboard.Revision
	if !draft.Dashboard.Motion || rev1 == rev2 {
		t.Fatal("motion label must create a revision")
	}
	if call(Request{Action: "get", ID: "playback"}).Dashboard.Motion || call(Request{Action: "list"}).Dashboards[0].Motion {
		t.Fatal("draft label leaked into publication")
	}
	call(Request{Action: "publish", ID: "playback", ExpectedRevision: rev2, IncludeDraft: true})
	if !call(Request{Action: "list"}).Dashboards[0].Motion {
		t.Fatal("published motion label missing")
	}
	unchanged := call(Request{Action: "update", ID: "playback", ExpectedRevision: rev2, IncludeDraft: true, Title: "Spending history"})
	if !unchanged.Dashboard.Motion {
		t.Fatal("omitted motion must preserve label")
	}
	ordinary := call(Request{Action: "update", ID: "playback", ExpectedRevision: unchanged.Dashboard.Revision, IncludeDraft: true, Motion: &no})
	if ordinary.Dashboard.Motion {
		t.Fatal("explicit false ignored")
	}
	restored := call(Request{Action: "restore", ID: "playback", ExpectedRevision: ordinary.Dashboard.Revision, Revision: rev2, IncludeDraft: true})
	if !restored.Dashboard.Motion {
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
		if _, err := Execute(context.Background(), docs, Request{Root: root, Action: "create", ID: "page", Title: "Page", IncludeDraft: true, Artifact: &yes, Files: files}); err == nil {
			t.Fatalf("%s: artifact with project data must be refused", name)
		}
	}
	if _, err := Execute(context.Background(), docs, Request{Root: root, Action: "create", ID: "page", Title: "Page", IncludeDraft: true, Artifact: &yes, Files: map[string]string{"index.html": "<h1>Plan</h1><style>h1{color:red}</style>"}}); err != nil {
		t.Fatalf("plain HTML artifact refused: %v", err)
	}
}

func TestHasPublishedAndListUsesStateMetadataWithoutReadingSnapshot(t *testing.T) {
	docs := t.TempDir()
	root := "Crew/example"
	if err := os.MkdirAll(filepath.Join(docs, root), 0755); err != nil {
		t.Fatal(err)
	}
	has, err := Execute(context.Background(), docs, Request{Root: root, Action: "has_published"})
	if err != nil || has.HasPublished {
		t.Fatalf("empty project has_published = (%v, %v), want (false, nil)", has.HasPublished, err)
	}
	created, err := Execute(context.Background(), docs, Request{
		Root:         root,
		Action:       "create",
		ID:           "sales",
		Title:        "Sales Overview",
		IncludeDraft: true,
		Files:        map[string]string{"index.html": "<h1>Sales</h1>"},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	has, err = Execute(context.Background(), docs, Request{Root: root, Action: "has_published"})
	if err != nil || has.HasPublished {
		t.Fatalf("draft-only has_published = (%v, %v), want (false, nil)", has.HasPublished, err)
	}
	if _, err := Execute(context.Background(), docs, Request{
		Root:             root,
		Action:           "publish",
		ID:               "sales",
		ExpectedRevision: created.Dashboard.Revision,
		IncludeDraft:     true,
	}); err != nil {
		t.Fatalf("publish: %v", err)
	}
	// Remove the snapshot blob to prove both has_published and list succeed from
	// state.json metadata without opening or unmarshaling the full bundle file.
	if err := os.Remove(filepath.Join(docs, root, snapshotPath("sales", created.Dashboard.Revision))); err != nil {
		t.Fatalf("remove snapshot: %v", err)
	}
	has, err = Execute(context.Background(), docs, Request{Root: root, Action: "has_published"})
	if err != nil || !has.HasPublished {
		t.Fatalf("published has_published = (%v, %v), want (true, nil)", has.HasPublished, err)
	}
	listed, err := Execute(context.Background(), docs, Request{Root: root, Action: "list"})
	if err != nil || len(listed.Dashboards) != 1 || listed.Dashboards[0].Title != "Sales Overview" {
		t.Fatalf("list from state metadata = (%+v, %v), want 1 dashboard 'Sales Overview'", listed.Dashboards, err)
	}
}

func TestReadOnlyDashboardActionsDoNotBlockOnGlobalWorkspaceLock(t *testing.T) {
	docs := t.TempDir()
	root := "Workflow/lock-free-reads"
	if err := os.MkdirAll(filepath.Join(docs, root), 0755); err != nil {
		t.Fatal(err)
	}
	created, err := Execute(context.Background(), docs, Request{
		Root:         root,
		Action:       "create",
		ID:           "sales",
		Title:        "Sales Overview",
		IncludeDraft: true,
		Files:        map[string]string{"index.html": "<h1>Sales</h1>"},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := Execute(context.Background(), docs, Request{
		Root:             root,
		Action:           "publish",
		ID:               "sales",
		ExpectedRevision: created.Dashboard.Revision,
		IncludeDraft:     true,
	}); err != nil {
		t.Fatalf("publish: %v", err)
	}

	release, err := wf.LockWorkspace(context.Background(), docs)
	if err != nil {
		t.Fatalf("LockWorkspace: %v", err)
	}
	defer release()

	readCtx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	has, err := Execute(readCtx, docs, Request{Root: root, Action: "has_published"})
	if err != nil || !has.HasPublished {
		t.Fatalf("has_published blocked or failed under global lock: (%v, %v)", has.HasPublished, err)
	}
	listed, err := Execute(readCtx, docs, Request{Root: root, Action: "list"})
	if err != nil || len(listed.Dashboards) != 1 {
		t.Fatalf("list blocked or failed under global lock: (%+v, %v)", listed.Dashboards, err)
	}
}
