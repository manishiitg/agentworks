package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	workspacehandlers "github.com/manishiitg/coding-agent-loop/workspace/handlers"
)

// PLAT-856-572: reuse unchanged bytes, never a stale access decision. Exercise
// the actual workspace handlers and store writes, including preserved-mtime
// external edits, deletion/creation and a write racing a cache fill.
func TestHotWorkspaceBytesReuseWithoutStalePermissions(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t, func(router *gin.Engine) {
		// The shared command fixture has GET/PUT/POST but not DELETE. Exercise the
		// real deletion route; a router-level 404 is not proof the file was deleted.
		router.DELETE("/api/documents/*filepath", workspacehandlers.DeleteDocument)
	})
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	const file = "config/user-product-access.json"
	const alpha = `{"owner":{"workflow_ids":["alpha"]}}`
	const bravo = `{"owner":{"workflow_ids":["bravo"]}}`
	f.write(t, file, alpha)
	invalidateHotDocuments(file, false)
	original := workspaceHTTPClient
	client := *original
	base := original.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	var gets atomic.Int32
	client.Transport = inspectionRoundTripper(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/documents/"+file {
			gets.Add(1)
		}
		return base.RoundTrip(r)
	})
	workspaceHTTPClient = &client
	t.Cleanup(func() { workspaceHTTPClient = original; invalidateHotDocuments(file, false) })
	claims := &UserClaims{UserID: "owner", Username: "owner"}
	for range 100 {
		if !userAllowedWorkflowID(claims, "alpha") {
			t.Fatal("allowed case refused")
		}
	}
	if gets.Load() != 1 {
		t.Fatalf("100 access decisions caused %d document GETs, want one", gets.Load())
	}
	// #2989: server-side project scans exceed 64 metadata files. Another
	// project's mutation must not flush these unchanged byte snapshots.
	for i := range 100 {
		other := fmt.Sprintf("Crew/project-%d/product.json", i)
		f.write(t, other, `{}`)
		if _, _, err := readFileFromWorkspace(t.Context(), other); err != nil {
			t.Fatal(err)
		}
	}
	other := "Crew/project-0/product.json"
	if err := writeFileToWorkspace(t.Context(), other, `{"title":"changed"}`); err != nil {
		t.Fatal(err)
	}
	if !userAllowedWorkflowID(claims, "alpha") || gets.Load() != 1 {
		t.Fatal("project scan or unrelated mutation evicted unchanged access bytes")
	}
	ctx := context.WithValue(t.Context(), UserContextKey, claims)
	if err := writeFileToWorkspace(ctx, file, bravo); err != nil {
		t.Fatal(err)
	}
	if userAllowedWorkflowID(claims, "alpha") || !userAllowedWorkflowID(claims, "bravo") {
		t.Fatal("store write did not immediately revoke old access")
	}
	if gets.Load() != 2 {
		t.Fatalf("post-write GETs=%d, want two total", gets.Load())
	}
	physical := filepath.Join(f.docs, filepath.FromSlash(file))
	before, err := os.Stat(physical)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	if err = os.WriteFile(physical, []byte(alpha), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Chtimes(physical, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	if !userAllowedWorkflowID(claims, "alpha") || userAllowedWorkflowID(claims, "bravo") {
		t.Fatal("same-size, restored-mtime external edit reused old permissions")
	}
	if gets.Load() != 3 {
		t.Fatalf("external edit GETs=%d", gets.Load())
	}
	if err = deleteWorkspaceFile(ctx, file); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		_, exists, e := readFileFromWorkspace(ctx, file)
		if e != nil || exists {
			t.Fatalf("deleted file: exists=%t err=%v", exists, e)
		}
	}
	// #3147: an absent hot document was asked for again on every pass. An absent file is fetched once and then
	// remembered until its folder changes; the creation below must show at once.
	if gets.Load() != 4 {
		t.Fatalf("absent file not remembered against its folder: GETs=%d", gets.Load())
	}
	f.write(t, file, bravo)
	if userAllowedWorkflowID(claims, "alpha") {
		t.Fatal("creation did not revoke access")
	}
	invalidateHotDocuments(file, false)
	var loads int
	load := func() (string, bool, error) { loads++; invalidateHotDocuments(file, false); return bravo, true, nil }
	for range 2 {
		if _, _, err = readFileFromWorkspaceHotDocument(ctx, file, load); err != nil {
			t.Fatal(err)
		}
	}
	if loads != 2 {
		t.Fatal("a racing write's invalidation was lost to a cache fill")
	}
	t.Log("100 access decisions => 1 GET; store writes/external preserved-mtime edits/deletion/creation observed immediately")
}

// #5868: localHotDocument uses the request-scoped read-only crewroot.Resolver
// without provisioning .gitignore and still rejects mid-request file symlinks
// and next-request root symlink swaps.
func TestLocalHotDocumentHoistReadOnlyAndSymlinkSwap(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	docs, err := filepath.EvalSymlinks(f.docs)
	if err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(t.TempDir(), "state")
	outside := filepath.Join(t.TempDir(), "outside")
	crewDir := filepath.Join(docs, "Crew", "hoist-crew")
	settingsDir := filepath.Join(crewDir, ".agentworks", "settings")
	for _, dir := range []string{settingsDir, filepath.Join(state, "ownership"), outside} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("AGENTWORKS_STATE_ROOT", state)
	t.Setenv("WORKSPACE_DOCS_PATH", docs)
	raw, _ := json.Marshal(map[string]any{"projects": map[string]crewroot.Record{
		"work/hoist-crew": {Product: "work", Folder: "hoist-crew", Owner: "owner", ID: "hoist-crew-id"},
	}})
	if err := os.WriteFile(filepath.Join(state, "ownership", "projects.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	productPath := filepath.Join(settingsDir, "product.json")
	workflowPath := filepath.Join(settingsDir, "workflow.json")
	if err := os.WriteFile(productPath, []byte(`{"name":"hoist"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(workflowPath, []byte(`{"id":"wf"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.json"), []byte(`{"secret":true}`), 0o600); err != nil {
		t.Fatal(err)
	}

	before := crewroot.SnapshotMetrics()
	reqCtx := crewroot.WithReadResolver(t.Context(), fsutil.WorkspaceDocsRoot())
	p1, _, st1 := localHotDocument(reqCtx, "Crew/hoist-crew/product.json")
	p2, _, st2 := localHotDocument(reqCtx, "Crew/hoist-crew/workflow.json")
	if st1 != hotPresent || p1 != productPath || st2 != hotPresent || p2 != workflowPath {
		t.Fatalf("unexpected hot document resolution: p1=%q st1=%v p2=%q st2=%v", p1, st1, p2, st2)
	}
	if _, statErr := os.Stat(filepath.Join(crewDir, ".agentworks", ".gitignore")); !os.IsNotExist(statErr) {
		t.Fatalf("localHotDocument unexpectedly provisioned .gitignore: %v", statErr)
	}
	after := crewroot.SnapshotMetrics()
	if after.HoistedCalls-before.HoistedCalls < 2 || after.RootsReused <= before.RootsReused {
		t.Fatalf("expected hoisted resolver reuse across hot-document reads: before=%+v after=%+v", before, after)
	}

	// Mid-request symlink swap on the final file must fail immediately on the same reqCtx.
	if err := os.Remove(productPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.json"), productPath); err != nil {
		t.Fatal(err)
	}
	if _, _, st := localHotDocument(reqCtx, "Crew/hoist-crew/product.json"); st != hotIneligible {
		t.Fatalf("same-request localHotDocument admitted symlinked file: state=%v", st)
	}

	// Next-request root symlink swap on settings/ must fail immediately.
	if err := os.RemoveAll(settingsDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, settingsDir); err != nil {
		t.Fatal(err)
	}
	nextReqCtx := crewroot.WithReadResolver(t.Context(), fsutil.WorkspaceDocsRoot())
	if _, _, st := localHotDocument(nextReqCtx, "Crew/hoist-crew/workflow.json"); st != hotIneligible {
		t.Fatalf("next-request localHotDocument admitted swapped settings symlink: state=%v", st)
	}

	// Long-lived stream/WebSocket requests must never get a request-scoped Resolver.
	streamReqs := []*http.Request{
		httptest.NewRequest(http.MethodGet, "/api/live", nil),
		httptest.NewRequest(http.MethodGet, "/api/agent-wake-events", nil),
		httptest.NewRequest(http.MethodGet, "/api/sessions/abc/stream", nil),
		func() *http.Request {
			r := httptest.NewRequest(http.MethodGet, "/api/notifications", nil)
			r.Header.Set("Accept", "text/event-stream")
			return r
		}(),
		func() *http.Request {
			r := httptest.NewRequest(http.MethodGet, "/api/code/shell", nil)
			r.Header.Set("Upgrade", "websocket")
			return r
		}(),
	}
	for _, r := range streamReqs {
		if !isLongLivedCrewRootRequest(r) {
			t.Fatalf("expected long-lived stream request to skip crewroot hoist: %s", r.URL.Path)
		}
	}
	normalReq := httptest.NewRequest(http.MethodGet, "/api/agent-directory", nil)
	if isLongLivedCrewRootRequest(normalReq) {
		t.Fatalf("expected normal API request to enable crewroot hoist: %s", normalReq.URL.Path)
	}
}
