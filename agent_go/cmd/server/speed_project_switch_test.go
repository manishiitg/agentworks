package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productschedule"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

func TestCrewScriptManifestStampAndMutationInvalidation(t *testing.T) {
	f := newMultiUserFixture(t, sharedIdentityLayout())
	t.Setenv("WORKSPACE_DOCS_PATH", f.Docs)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "false")

	const scriptID = "wf-script-stamp-1"
	scriptRoot := "Workflow/" + scriptID
	binding := crewExecutableBinding{
		ID:          scriptID,
		CrewID:      fixtureCrewID,
		CrewRoot:    "Crew/" + fixtureCrewFolder,
		Root:        scriptRoot,
		Kind:        "script",
		RuntimeRoot: "scripts/" + scriptID,
	}
	if err := registerCrewExecutable(binding); err != nil {
		t.Fatal(err)
	}
	crewDir := filepath.Join(f.Docs, "Crew", fixtureCrewFolder)
	codeDir := filepath.Join(crewDir, ".agentworks", "code", scriptID)
	if err := os.MkdirAll(codeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := crewroot.EnsurePrivateRoot(f.Docs, fixtureCrewID, crewDir); err != nil {
		t.Fatal(err)
	}
	scriptFile := filepath.Join(codeDir, "script.json")
	if err := os.WriteFile(scriptFile, []byte(`{"id":"`+scriptID+`","name":"Demo","outputs":["result.json"]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	autoStamp, hasAuto := crewPanelAutomationStamp(t.Context())
	if !hasAuto {
		t.Fatalf("expected colocated automation stamp")
	}
	s1 := crewScriptManifestStamp(t.Context(), binding, autoStamp, hasAuto)
	if !s1.known || !s1.present || s1.modified == "" {
		t.Fatalf("expected known script manifest stamp, got %+v", s1)
	}

	var readCalls atomic.Int32
	idx := &workflowManifestIndex{
		list: func(ctx context.Context) ([]string, map[string]manifestStamp, error) {
			a, ok := crewPanelAutomationStamp(ctx)
			return []string{scriptRoot}, map[string]manifestStamp{
				scriptRoot: crewScriptManifestStamp(ctx, binding, a, ok),
			}, nil
		},
		read: func(_ context.Context, folder string) (*WorkflowManifest, bool, error) {
			readCalls.Add(1)
			m := NewWorkflowManifest(folder)
			m.ID = scriptID
			return m, true, nil
		},
	}
	if _, err := idx.discover(t.Context(), 5*time.Second); err != nil {
		t.Fatal(err)
	}
	// Expire freshness window; unchanged script stamp must avoid re-reading.
	idx.mu.Lock()
	idx.checkedAt = time.Now().Add(-time.Minute)
	idx.mu.Unlock()
	if _, err := idx.discover(t.Context(), 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if got := readCalls.Load(); got != 1 {
		t.Fatalf("unchanged script manifest was re-read %d times (want 1)", got)
	}

	// Mutating Workflow/<id>/code/script.json must mark Workflow/<id> dirty.
	noteWorkspaceMutation(scriptRoot+"/code/script.json", false)
	if _, err := idx.discover(t.Context(), 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if got := readCalls.Load(); got != 2 {
		t.Fatalf("script.json mutation did not invalidate Workflow/<id> (reads=%d, want 2)", got)
	}

	// Mutating Workflow/<id>/schedules.json must also mark Workflow/<id> dirty.
	noteWorkspaceMutation(scriptRoot+"/schedules.json", false)
	if _, err := idx.discover(t.Context(), 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if got := readCalls.Load(); got != 3 {
		t.Fatalf("schedules.json mutation did not invalidate Workflow/<id> (reads=%d, want 3)", got)
	}
}

func TestHandleCrewRunProblemsSkipsJobsScanAndAvoidsWriteOnGET(t *testing.T) {
	state := t.TempDir()
	t.Setenv("AGENTWORKS_STATE_ROOT", state)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")

	prevStore := runProblems
	runProblems = &runProblemStore{}
	t.Cleanup(func() { runProblems = prevStore })

	var jobsCalls atomic.Int32
	api := &StreamingAPI{
		projectActions: &ProjectActionDispatcher{
			readFile: func(context.Context, string) (string, bool, error) {
				jobsCalls.Add(1)
				return "", false, nil
			},
			users: func(string) []string {
				jobsCalls.Add(1)
				return []string{"owner"}
			},
		},
	}

	req := httptest.NewRequest(http.MethodGet, "/api/crew-run-problems/crew-empty", nil).
		WithContext(context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "owner", Username: "owner"}))
	req = mux.SetURLVars(req, map[string]string{"project": "crew-empty"})
	rec := httptest.NewRecorder()
	api.handleCrewRunProblems(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET empty run problems: HTTP %d %s", rec.Code, rec.Body.String())
	}
	if got := jobsCalls.Load(); got != 0 {
		t.Fatalf("GET with zero cards called projectActions %d times (want 0)", got)
	}
	if _, err := os.Stat(filepath.Join(state, "run-problems.json")); !os.IsNotExist(err) {
		t.Fatalf("GET created run-problems.json on disk: err=%v", err)
	}

	// A failed card does not need keepAwake schedule lookup either, and GET must not rewrite disk.
	job := productScheduleJob{UserID: "owner", CrewOwner: "owner", ProjectID: "crew-1",
		Schedule: productschedule.Schedule{ID: "sched-1", Name: "Nightly", WorkflowID: "wf-1"}}
	runProblems.noteOutcome(job, "failed", "run-1", "boom")
	infoBefore, err := os.Stat(filepath.Join(state, "run-problems.json"))
	if err != nil {
		t.Fatal(err)
	}

	req2 := httptest.NewRequest(http.MethodGet, "/api/crew-run-problems/crew-1", nil).
		WithContext(context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "owner", Username: "owner"}))
	req2 = mux.SetURLVars(req2, map[string]string{"project": "crew-1"})
	rec2 := httptest.NewRecorder()
	api.handleCrewRunProblems(rec2, req2)
	if rec2.Code != http.StatusOK || !strings.Contains(rec2.Body.String(), "Nightly") {
		t.Fatalf("GET failed card: HTTP %d %s", rec2.Code, rec2.Body.String())
	}
	if got := jobsCalls.Load(); got != 0 {
		t.Fatalf("GET with only a failed card called projectActions %d times (want 0)", got)
	}
	infoAfter, err := os.Stat(filepath.Join(state, "run-problems.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(infoBefore, infoAfter) {
		t.Fatalf("GET rewrote/renamed run-problems.json on disk")
	}
}

func TestListExternalWorkspacesAndOwnSharedProjectsSkipRedundantReads(t *testing.T) {
	f := newMultiUserFixture(t, sharedIdentityLayout())
	f.WithSharing(true)

	// Add a second Crew owned by fixtureUserA and a private Crew owned by fixtureUserB.
	const secondFolder, secondID = "second-22222222", "22222222-0000"
	const privateFolder, privateID = "private-33333333", "33333333-0000"
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: secondFolder, ProjectID: secondID, OwnerID: fixtureUserA, Shared: true}); err != nil {
		t.Fatal(err)
	}
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: privateFolder, ProjectID: privateID, OwnerID: fixtureUserB, Shared: false}); err != nil {
		t.Fatal(err)
	}
	f.put("Crew/"+secondFolder+"/product.json", `{"schema_version":1,"product":"work","id":"`+secondID+`","title":"Second Crew","session_id":"work:project:`+secondID+`","owner_id":"`+fixtureUserA+`"}`)
	f.put("Crew/"+secondFolder+"/workflow.json", `{"schema_version":1,"id":"`+secondID+`","label":"Second Crew","capabilities":{}}`)
	f.put("Crew/"+privateFolder+"/product.json", `{"schema_version":1,"product":"work","id":"`+privateID+`","title":"Private B","session_id":"work:project:`+privateID+`","owner_id":"`+fixtureUserB+`"}`)

	var mu sync.Mutex
	var requestedPaths []string
	ws := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requestedPaths = append(requestedPaths, r.URL.Path)
		mu.Unlock()
		f.Mock.ServeHTTP(w, r)
	}))
	defer ws.Close()
	t.Setenv("WORKSPACE_API_URL", ws.URL)

	// 1. GET /api/agent-profiles/work/own-shared-projects must return both owned Crews without reading workflow.json.
	ownReq := httptest.NewRequest(http.MethodGet, "/api/agent-profiles/work/own-shared-projects", nil).WithContext(f.Ctx(fixtureUserA))
	ownReq = mux.SetURLVars(ownReq, map[string]string{"id": "work"})
	ownRec := httptest.NewRecorder()
	f.API.handleListOwnSharedProjects(ownRec, ownReq)
	if ownRec.Code != http.StatusOK {
		t.Fatalf("own-shared-projects: HTTP %d %s", ownRec.Code, ownRec.Body.String())
	}
	var ownBody struct {
		Projects []struct {
			ID            string `json:"id"`
			WorkspacePath string `json:"workspace_path"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(ownRec.Body.Bytes(), &ownBody); err != nil {
		t.Fatal(err)
	}
	if len(ownBody.Projects) != 2 {
		t.Fatalf("expected 2 owned projects, got %+v", ownBody.Projects)
	}
	mu.Lock()
	for _, p := range requestedPaths {
		if strings.HasSuffix(p, "/workflow.json") || strings.HasSuffix(p, "/schedules.json") || strings.HasSuffix(p, "/functions.json") {
			mu.Unlock()
			t.Fatalf("own-shared-projects read unnecessary runtime file %s", p)
		}
	}
	requestedPaths = nil
	mu.Unlock()

	// 2. POST /api/workspaces (navigation) must return fixtureUserA's two Crews, exclude fixtureUserB's private Crew,
	//    and never read workflow.json or re-read product.json per project.
	navReq := httptest.NewRequest(http.MethodPost, "/api/workspaces", strings.NewReader(`{"action":"list","detail":"navigation"}`)).WithContext(f.Ctx(fixtureUserA))
	navRec := httptest.NewRecorder()
	f.API.handleWorkspaces(navRec, navReq)
	if navRec.Code != http.StatusOK {
		t.Fatalf("workspaces navigation: HTTP %d %s", navRec.Code, navRec.Body.String())
	}
	var navBody struct {
		Workspaces []struct {
			ID string `json:"id"`
		} `json:"workspaces"`
	}
	if err := json.Unmarshal(navRec.Body.Bytes(), &navBody); err != nil {
		t.Fatal(err)
	}
	if len(navBody.Workspaces) != 2 {
		t.Fatalf("expected 2 navigation workspaces for userA, got %+v", navBody.Workspaces)
	}
	for _, item := range navBody.Workspaces {
		if item.ID == privateID {
			t.Fatalf("private Crew of userB leaked to userA: %+v", navBody.Workspaces)
		}
	}
	mu.Lock()
	for _, p := range requestedPaths {
		if strings.HasSuffix(p, "/workflow.json") {
			mu.Unlock()
			t.Fatalf("POST /api/workspaces read unused workflow.json: %s", p)
		}
	}
	mu.Unlock()

	// 3. GET /api/desktop-connections/local/inventory must run in-process (no loopback HTTP to desktopBootstrapHost).
	prevHost := desktopBootstrapHost
	desktopBootstrapHost = "127.0.0.1:1"
	t.Cleanup(func() { desktopBootstrapHost = prevHost })
	prevManifests := workflowManifests
	workflowManifests = &workflowManifestIndex{
		list: func(context.Context) ([]string, map[string]manifestStamp, error) {
			return nil, map[string]manifestStamp{}, nil
		},
		read: ReadWorkflowManifest,
	}
	t.Cleanup(func() { workflowManifests = prevManifests })

	invReq := httptest.NewRequest(http.MethodGet, "/api/desktop-connections/local/inventory", nil).WithContext(f.Ctx(fixtureUserA))
	invReq = mux.SetURLVars(invReq, map[string]string{"connection": "local"})
	invRec := httptest.NewRecorder()
	f.API.readDesktopConnectionInventory(invRec, invReq)
	if invRec.Code != http.StatusOK {
		t.Fatalf("local inventory in-process: HTTP %d %s", invRec.Code, invRec.Body.String())
	}
	var invBody struct {
		Status   string           `json:"status"`
		Projects []desktopProject `json:"projects"`
	}
	if err := json.Unmarshal(invRec.Body.Bytes(), &invBody); err != nil {
		t.Fatal(err)
	}
	if invBody.Status != "connected" || len(invBody.Projects) != 2 {
		t.Fatalf("expected connected + 2 projects from in-process local inventory, got status=%q projects=%+v", invBody.Status, invBody.Projects)
	}
}

func TestSideChatsPreviewIndexCacheAndJobsForBuilderWorkspace(t *testing.T) {
	f := newMultiUserFixture(t, sharedIdentityLayout())
	t.Setenv("WORKSPACE_DOCS_PATH", f.Docs)

	// Verify readChatIndexSessionsByID caches by raw content and refreshes immediately when changed.
	indexPath := "_users/" + fixtureUserA + "/chat_history/chat-index.json"
	idx1 := `{"version":1,"entries":{"a.json":{"session":{"session_id":"sess-1","title":"Main","last_message":"hello","last_message_at":"2026-11-30T10:00:00Z"}}}}`
	f.put(indexPath, idx1)
	sessions1 := readChatIndexSessionsByID(f.Ctx(fixtureUserA), indexPath)
	if got := sessions1["sess-1"].LastMessageAt; got != "2026-11-30T10:00:00Z" {
		t.Fatalf("first index lookup: got %q", got)
	}
	// Second read with identical content hits cache.
	sessions1b := readChatIndexSessionsByID(f.Ctx(fixtureUserA), indexPath)
	if got := sessions1b["sess-1"].LastMessage; got != "hello" {
		t.Fatalf("cached index lookup: got %q", got)
	}
	// Updated file bytes invalidate immediately.
	idx2 := `{"version":1,"entries":{"a.json":{"session":{"session_id":"sess-1","title":"Main","last_message":"updated","last_message_at":"2026-11-30T11:00:00Z"}}}}`
	f.put(indexPath, idx2)
	sessions2 := readChatIndexSessionsByID(f.Ctx(fixtureUserA), indexPath)
	if got := sessions2["sess-1"].LastMessageAt; got != "2026-11-30T11:00:00Z" {
		t.Fatalf("refreshed index lookup: got %q", got)
	}

	// Verify JobsForBuilderWorkspace does not read unrelated Crews' manifests.
	const otherFolder, otherID = "other-44444444", "44444444-0000"
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: otherFolder, ProjectID: otherID, OwnerID: fixtureUserA, Shared: true}); err != nil {
		t.Fatal(err)
	}
	f.put("Crew/"+otherFolder+"/product.json", `{"schema_version":1,"product":"work","id":"`+otherID+`","title":"Other","session_id":"work:project:`+otherID+`","owner_id":"`+fixtureUserA+`"}`)

	var readOther atomic.Int32
	ws := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, otherFolder) {
			readOther.Add(1)
		}
		f.Mock.ServeHTTP(w, r)
	}))
	defer ws.Close()
	t.Setenv("WORKSPACE_API_URL", ws.URL)

	dispatcher := &ProjectActionDispatcher{
		registry: f.API.agentProfiles,
		readFile: readFileFromWorkspace,
		users:    func(string) []string { return []string{fixtureUserA} },
	}
	if _, err := dispatcher.JobsForBuilderWorkspace(f.Ctx(fixtureUserA), fixtureUserA, "Crew/"+fixtureCrewFolder); err != nil {
		t.Fatalf("JobsForBuilderWorkspace: %v", err)
	}
	if got := readOther.Load(); got != 0 {
		t.Fatalf("JobsForBuilderWorkspace read unrelated Crew %s %d times (want 0)", otherFolder, got)
	}

	// Verify automationRecordPath resolves Crew settings paths using a single resolver.
	if _, err := crewroot.EnsurePrivateRoot(f.Docs, fixtureCrewID, filepath.Join(f.Docs, "Crew", fixtureCrewFolder)); err != nil {
		t.Fatal(err)
	}
	if physical, ok := automationRecordPath("Crew/" + fixtureCrewFolder + "/schedules.json"); !ok || physical == "" {
		t.Fatalf("expected automationRecordPath to match Crew schedules.json, got physical=%q ok=%v", physical, ok)
	}
}
