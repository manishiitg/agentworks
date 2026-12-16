package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
)

// PLAT-746: discovering a shared dashboard must not expose another Crew or
// initialize a tracking database. Existing metric calls must never write it.
func TestCrewDashboardDiscoveryKeepsProjectAccessWithoutTrackingStore(t *testing.T) {
	svc, files, ctx := newCrewCreationTestEnv(t)
	docs, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("WORKSPACE_DOCS_PATH", docs)
	crew, err := svc.CreateCrewProject(ctx, CreateCrewRequest{UserID: "owner", WorkflowPath: "Workflow/build", Title: "Progress", Purpose: "Review progress", IdempotencyKey: "dashboard-access"})
	if err != nil {
		t.Fatal(err)
	}
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","role":"member"},{"id":"coowner","username":"coowner","role":"member"},{"id":"runner","username":"runner","role":"member"},{"id":"stranger","username":"stranger","role":"member"}]}`)
	for _, binding := range []crewExecutableBinding{
		{ID: "report", CrewID: crew.CrewID, CrewRoot: crew.WorkspacePath, Root: "Workflow/report", Kind: "script"},
		{ID: "missing", CrewID: crew.CrewID, CrewRoot: crew.WorkspacePath, Root: "Workflow/missing", Kind: "script"},
		{ID: "foreign", CrewID: "another", CrewRoot: "Crew/another", Root: "Workflow/foreign", Kind: "script"},
	} {
		if err := registerCrewExecutable(binding); err != nil {
			t.Fatal(err)
		}
		if binding.ID != "missing" {
			files.files[binding.Root+"/code/script.json"] = `{"id":"` + binding.ID + `","name":"Progress report"}`
		}
	}
	// #8602: managed output survives even when the script definition is gone.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/dashboards" {
			files.ServeHTTP(w, r)
			return
		}
		var req struct {
			Root string `json:"root"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		writeJSON(w, http.StatusOK, map[string]interface{}{"has_any": strings.HasPrefix(req.Root, "Workflow/")})
	}))
	t.Cleanup(server.Close)
	t.Setenv("WORKSPACE_API_URL", server.URL)
	api := &StreamingAPI{projectActions: svc}
	call := func(user string, want int) string {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, "/api/crew-dashboards?crew_id="+crew.CrewID, nil).WithContext(internalBotRequestContext(t.Context(), user))
		response := httptest.NewRecorder()
		api.handleCrewDashboards(response, request)
		if response.Code != want {
			t.Fatalf("%s: %d %s", user, response.Code, response.Body.String())
		}
		return response.Body.String()
	}
	body := call("owner", 200)
	if !strings.Contains(body, "Workflow/report") || strings.Contains(body, "foreign") || strings.Contains(body, "missing") {
		t.Fatal("incorrect admitted catalog", body)
	}
	call("stranger", 403)
	identity, _ := projectIdentityOf(crew.WorkspacePath)
	if err := defaultProjectOwners().modify(func(records map[string]projectOwnerRecord) (bool, error) {
		record := records[identity.Product+"/"+identity.Folder]
		record.CoOwners = []string{"coowner"}
		record.Private = true
		record.AudienceConfigured = true
		record.Users = []string{"runner"}
		records[identity.Product+"/"+identity.Folder] = record
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	resetCrewOwnerCache()
	if got := call("coowner", 200); got != body {
		t.Fatal("co-owner without chats got a different catalog", got)
	}
	call("runner", 200)
	call("stranger", 403)
	private, err := crewroot.PrivateRoot(docs, crew.CrewID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(private, "db/db.sqlite")); !os.IsNotExist(err) {
		t.Fatalf("discovery created a tracking store: %v", err)
	}
}

// A workflow that has never run has no storage folder, so the dashboard service
// answers 404. That used to fail the whole project's dashboard list.
func TestCrewDashboardListSkipsWorkflowWithoutStorage(t *testing.T) {
	ensureProjectStateRoot(t)
	var status atomic.Int32
	var hits atomic.Int32
	status.Store(http.StatusNotFound)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(int(status.Load()))
		_, _ = w.Write([]byte(`{"error":"project unavailable"}`))
	}))
	t.Cleanup(func() {
		invalidateDashboardListCache(server.URL, "")
		server.Close()
	})
	t.Setenv("WORKSPACE_API_URL", server.URL)
	if found, err := crewDashboardExists(t.Context(), "Workflow/not-run-yet"); found || err != nil {
		t.Fatalf("missing storage should mean no dashboards: found=%v err=%v", found, err)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("hits after 404 = %d, want 1", got)
	}
	// dashboardWorkspaceRequest intentionally caches 404 for uninitialized roots
	// for dashboardListCacheTTL (76bac6c795); query an uncached root to verify
	// a real 503 failure is reported and never cached.
	status.Store(http.StatusServiceUnavailable)
	for i := 1; i <= 2; i++ {
		_, err := crewDashboardExists(t.Context(), "Workflow/service-unavailable")
		if err == nil || wf.StatusCode(err) != http.StatusServiceUnavailable {
			t.Fatalf("attempt %d: a real dashboard service failure must still be reported with 503, got %v", i, err)
		}
		if got := hits.Load(); got != int32(1+i) {
			t.Fatalf("attempt %d: 503 must not be cached, hits = %d, want %d", i, got, 1+i)
		}
	}
}

func TestCrewDashboardExistsUsesHasAnyAction(t *testing.T) {
	ensureProjectStateRoot(t)
	var seenAction string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Action string `json:"action"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		seenAction = body.Action
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"has_any":true}`))
	}))
	t.Cleanup(server.Close)
	t.Setenv("WORKSPACE_API_URL", server.URL)

	found, err := crewDashboardExists(t.Context(), "Workflow/check-published")
	if err != nil || !found {
		t.Fatalf("crewDashboardExists = (%v, %v), want (true, nil)", found, err)
	}
	if seenAction != "has_any" {
		t.Fatalf("action = %q, want has_any", seenAction)
	}
}
