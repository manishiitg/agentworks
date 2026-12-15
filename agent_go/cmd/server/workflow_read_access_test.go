package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
)

// readAccessRouter serves the real workflow read registrations with the
// caller named by the X-Test-User header (none: unauthenticated context).
func readAccessRouter(t *testing.T) http.Handler {
	h, _ := readAccessRouterWithAPI(t)
	return h
}

func readAccessRouterWithAPI(t *testing.T) (http.Handler, *StreamingAPI) {
	t.Helper()
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("WORKSPACE_DOCS_PATH", t.TempDir())
	withMemoryUserDirectory(t, `{"users":[
	  {"id":"alice","username":"alice","can_create":true,"products":[]},
	  {"id":"bob","username":"bob","can_create":true,"products":[]},
	  {"id":"carol","username":"carol","can_create":true,"products":[]},
	  {"id":"root","username":"root","admin":true,"products":[]}
	]}`)
	workspace := httptest.NewServer(&mockWorkspaceAPI{files: map[string]string{
		"Workflow/unsupported/workflow.json":             `{"id":"unsupported","kind":"retired","created_by":"bob"}`,
		"Workflow/w/workflow.json":                       `{"id":"w","name":"W","access":{"owners":["alice"]}}`,
		"Workflow/w/planning/plan.json":                  `{"steps":[]}`,
		"Workflow/shared/planning/plan.json":             `{"steps":[]}`,
		"Workflow/shared/workflow.json":                  `{"id":"shared","name":"Shared","access":{"owners":["alice"],"readers":["bob","carol"]}}`,
		"config/user-product-access.json":                `{"carol":{"products":["agentworks"],"workflow_ids":["w"]}}`,
		"Workflow/w/runs/iteration-0/logs/step.json":     `{"secret":"alice-run"}`,
		"Workflow/shared/runs/iteration-0/logs/a.json":   `{"ok":true}`,
		"_users/alice/Chats/runs/private/logs/chat.json": `{"secret":"alice-chat"}`,
		"_users/bob/Chats/runs/own/logs/chat.json":       `{"ok":true}`,
	}})
	t.Cleanup(workspace.Close)
	t.Setenv("WORKSPACE_API_URL", workspace.URL)

	router := mux.NewRouter()
	router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if id := r.Header.Get("X-Test-User"); id != "" {
				r = r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: id, Username: id}))
			}
			next.ServeHTTP(w, r)
		})
	})
	api := &StreamingAPI{}
	registerWorkflowReadRoutes(router.PathPrefix("/api").Subrouter(), api)
	return router, api
}

func readAs(t *testing.T, h http.Handler, user, target string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	if user != "" {
		req.Header.Set("X-Test-User", user)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

var workflowReadRoutes = []string{
	"/api/workspace/state",
	"/api/workflow/run-folders",
	"/api/workflow/runs",
	"/api/workflow/variable-groups",
	"/api/workflow/logs",
	"/api/workflow/costs",
	"/api/workflow/review-data",
	"/api/workflow/builder-doc",
	"/api/workflow/active-executions",
}

func workflowReadTarget(route, workspacePath string) string {
	q := url.Values{"workspace_path": {workspacePath}}
	switch route {
	case "/api/workflow/builder-doc":
		q.Set("doc", "card-health")
	case "/api/workflow/logs":
		q.Set("run_folder", "iteration-0")
	}
	return route + "?" + q.Encode()
}

func TestWorkflowReadRoutesRequireWorkflowAccess(t *testing.T) {
	h := readAccessRouter(t)
	for _, route := range workflowReadRoutes {
		t.Run(strings.TrimPrefix(route, "/api/"), func(t *testing.T) {
			if rec := readAs(t, h, "bob", workflowReadTarget(route, "Workflow/w")); rec.Code != http.StatusForbidden {
				t.Fatalf("user without access: got %d, want 403: %s", rec.Code, rec.Body.String())
			}
			if rec := readAs(t, h, "alice", workflowReadTarget(route, "Workflow/w")); rec.Code != http.StatusOK {
				t.Fatalf("owner: got %d, want 200: %s", rec.Code, rec.Body.String())
			}
			if rec := readAs(t, h, "bob", workflowReadTarget(route, "Workflow/shared")); rec.Code != http.StatusOK {
				t.Fatalf("read-only share: got %d, want 200: %s", rec.Code, rec.Body.String())
			}
			if rec := readAs(t, h, "root", workflowReadTarget(route, "Workflow/w")); rec.Code != http.StatusOK {
				t.Fatalf("admin: got %d, want 200: %s", rec.Code, rec.Body.String())
			}
			// PLAT-847-23: saved archives and unsupported kinds stay unavailable;
			// neither may inherit the new-folder account fallback.
			for _, archived := range []string{"Workflow/.relay_releases/saved/v1", "Workflow/unsupported"} {
				if rec := readAs(t, h, "bob", workflowReadTarget(route, archived)); rec.Code != http.StatusForbidden {
					t.Fatalf("stored archive/kind %s: got %d, want 403", archived, rec.Code)
				}
			}
			// Leading/trailing slashes address the same workflow.
			if rec := readAs(t, h, "bob", workflowReadTarget(route, "/Workflow/w/")); rec.Code != http.StatusForbidden {
				t.Fatalf("slash-wrapped path: got %d, want 403", rec.Code)
			}
			if rec := readAs(t, h, "bob", workflowReadTarget(route, "_users/alice/Chats/Work/projects/p")); rec.Code != http.StatusForbidden {
				t.Fatalf("another user's tree: got %d, want 403", rec.Code)
			}
		})
	}
}

// The overview uses current measurement data; retired Pulse protocols stay gone.

func TestLogFileReadAccess(t *testing.T) {
	h := readAccessRouter(t)
	file := func(p string) string { return "/api/workflow/logs/file?" + url.Values{"file_path": {p}}.Encode() }

	if rec := readAs(t, h, "bob", file("Workflow/w/runs/iteration-0/logs/step.json")); rec.Code != http.StatusForbidden {
		t.Fatalf("no access: got %d", rec.Code)
	}
	if rec := readAs(t, h, "alice", file("Workflow/w/runs/iteration-0/logs/step.json")); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "alice-run") {
		t.Fatalf("owner: got %d %s", rec.Code, rec.Body.String())
	}
	if rec := readAs(t, h, "bob", file("Workflow/shared/runs/iteration-0/logs/a.json")); rec.Code != http.StatusOK {
		t.Fatalf("read-only share: got %d", rec.Code)
	}
	if rec := readAs(t, h, "bob", file("_users/bob/Chats/runs/own/logs/chat.json")); rec.Code != http.StatusOK {
		t.Fatalf("own tree: got %d", rec.Code)
	}
	// Path tricks: every spelling that reaches alice's data is refused.
	for _, trick := range []string{
		"_users/alice/Chats/runs/private/logs/chat.json",
		"Workflow/shared/../w/runs/iteration-0/logs/step.json",
		"Workflow/shared/runs/../../w/runs/iteration-0/logs/step.json",
		"/Workflow/w/runs/iteration-0/logs/step.json",
		"Workflow//w/runs/iteration-0/logs/step.json",
		"Workflow/./w/runs/iteration-0/logs/step.json",
		"Workflow\\w/runs/iteration-0/logs/step.json",
		"_users/bob/../alice/Chats/runs/private/logs/chat.json",
		"Workflow/.relay_releases/x/runs/logs/a.json",
		"config/runs/logs/a.json",
		"Chats/runs/private/logs/chat.json",
	} {
		if rec := readAs(t, h, "bob", file(trick)); rec.Code != http.StatusForbidden {
			t.Fatalf("%q: got %d, want 403: %s", trick, rec.Code, rec.Body.String())
		}
	}
	// Retirement must not reveal retained archives through admin/internal fallback.
	for _, claims := range []*UserClaims{nil, {UserID: "root"}, {UserID: "alice"}} {
		if workspaceReadAllowed(context.Background(), claims, "Workflow/.relay_releases/saved/v1", logicalPathIsDefaultUser, false) {
			t.Fatal("saved internal release archive became readable")
		}
	}
	// Admins may read dot-folders and other users' trees.
	if rec := readAs(t, h, "root", file("_users/alice/Chats/runs/private/logs/chat.json")); rec.Code != http.StatusOK {
		t.Fatalf("admin: got %d", rec.Code)
	}
}

func TestWorkspaceReadAllowedRoots(t *testing.T) {
	readAccessRouter(t)
	ctx := context.Background()
	bob := &UserClaims{UserID: "bob"}
	cases := map[string]bool{
		"Workflow/w":                               false,
		"Workflow/shared":                          true,
		"Workflow/new-folder":                      true, // no manifest yet: account tier
		"Workflow":                                 false,
		"_users/bob/Chats/Work/projects/p":         true,
		"_users/alice/Chats/Code/projects/app":     false,
		"Crew/unknown":                             false,
		"skills/x":                                 false,
		"Workflow/shared/../w":                     false,
		"Chats/Work/projects/p":                    false, // resolves under the server's default user
		"_users/bob/Chats/Work/projects/p/../../x": false,
	}
	for p, want := range cases {
		got, reason := workspaceReadDecision(ctx, bob, p, logicalPathIsDefaultUser, true)
		if got != want {
			t.Errorf("%q: got %v, want %v", p, got, want)
		}
		// Every refusal must be explainable from the server log (blind 403s on workspace-snapshots).
		if !got && reason == "" {
			t.Errorf("%q: refused without a reason", p)
		}
	}
	if _, reason := workspaceReadDecision(ctx, bob, "Workflow/shared/../w", logicalPathIsDefaultUser, true); reason != "invalid_path" {
		t.Errorf("traversal reason = %q, want invalid_path", reason)
	}
	if !workspaceReadAllowed(ctx, bob, "Chats/Work/projects/p", logicalPathIsCaller, true) {
		t.Error("caller-relative logical path is the caller's own tree")
	}
	// The per-user workflow allow-list narrows even a granted share.
	carol := &UserClaims{UserID: "carol", Username: "carol"}
	if workspaceReadAllowed(ctx, carol, "Workflow/shared", logicalPathIsDefaultUser, true) {
		t.Error("allow-list must hide a shared workflow not on it")
	}
}

func TestWorkflowReadHandlersCheckInside(t *testing.T) {
	h, api := readAccessRouterWithAPI(t)
	now := time.Now()
	api.trackedWorkflowExecutions = map[string]*TrackedWorkflowExecution{
		"e1": {ExecutionID: "e1", SessionID: "s-alice", Source: trackedExecutionSourceWorkflowRun, Status: trackedExecutionStatusRunning, WorkspacePath: "Workflow/w", UserID: "alice", StartedAt: now},
		"e2": {ExecutionID: "e2", SessionID: "s-shared", Source: trackedExecutionSourceWorkflowRun, Status: trackedExecutionStatusRunning, WorkspacePath: "Workflow/shared", UserID: "alice", StartedAt: now},
	}

	// Unfiltered active executions list only what the caller may read.
	rec := readAs(t, h, "bob", "/api/workflow/active-executions")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"Workflow/w"`) || !strings.Contains(rec.Body.String(), `"Workflow/shared"`) {
		t.Fatalf("active executions for bob: %d %s", rec.Code, rec.Body.String())
	}
	if rec := readAs(t, h, "alice", "/api/workflow/active-executions"); !strings.Contains(rec.Body.String(), `"Workflow/w"`) {
		t.Fatalf("owner must see her run: %s", rec.Body.String())
	}

	// A running execution by session: another user's run is not found.
	if rec := readAs(t, h, "bob", "/api/workflow/running/s-alice"); rec.Code != http.StatusNotFound {
		t.Fatalf("bob reading alice's run: %d", rec.Code)
	}
	if rec := readAs(t, h, "alice", "/api/workflow/running/s-alice"); rec.Code != http.StatusOK {
		t.Fatalf("alice reading her run: %d", rec.Code)
	}
	if rec := readAs(t, h, "bob", "/api/workflow/running/s-shared"); rec.Code != http.StatusOK {
		t.Fatalf("bob reading a shared workflow's run: %d", rec.Code)
	}

	// Summary and overview drop the paths the caller may not read.
	for _, route := range []string{"/api/workflows/summary", "/api/workflows/overview"} {
		target := route + "?workspace_paths=" + url.QueryEscape("Workflow/w,Workflow/shared")
		rec := readAs(t, h, "bob", target)
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"Workflow/w"`) || !strings.Contains(rec.Body.String(), `"Workflow/shared"`) {
			t.Fatalf("%s for bob: %d %s", route, rec.Code, rec.Body.String())
		}
		if rec := readAs(t, h, "alice", target); !strings.Contains(rec.Body.String(), `"Workflow/w"`) {
			t.Fatalf("%s for alice: %s", route, rec.Body.String())
		}
	}

	// Runtime status is keyed by the workflow's manifest ID.
	setWorkflowRuntime(&WorkflowRuntimeState{ID: "rt-w", PresetQueryID: "w", CreatedAt: now, UpdatedAt: now})
	setWorkflowRuntime(&WorkflowRuntimeState{ID: "rt-shared", PresetQueryID: "shared", CreatedAt: now, UpdatedAt: now})
	t.Cleanup(func() { deleteWorkflowRuntime("w"); deleteWorkflowRuntime("shared") })
	if rec := readAs(t, h, "bob", "/api/workflow/status?preset_query_id=w"); rec.Code != http.StatusForbidden {
		t.Fatalf("status for bob: %d", rec.Code)
	}
	if rec := readAs(t, h, "alice", "/api/workflow/status?preset_query_id=w"); rec.Code != http.StatusOK {
		t.Fatalf("status for alice: %d", rec.Code)
	}
	if rec := readAs(t, h, "bob", "/api/workflow/status?preset_query_id=shared"); rec.Code != http.StatusOK {
		t.Fatalf("status for a reader: %d", rec.Code)
	}

	// Report preview reads name their workflow in ?workspace=.
	preview := func(ws string) string {
		return "/api/workflow/report-preview/file?" + url.Values{"workspace": {ws}, "path": {"db/reports/index.html"}}.Encode()
	}
	if rec := readAs(t, h, "bob", preview("Workflow/w")); rec.Code != http.StatusForbidden {
		t.Fatalf("preview file for bob: %d", rec.Code)
	}
	if rec := readAs(t, h, "bob", preview("Workflow/shared")); rec.Code == http.StatusForbidden {
		t.Fatalf("preview file for a reader: %d", rec.Code)
	}
	if rec := readAs(t, h, "bob", "/api/workflow/report-preview/costs?workspace=Workflow/w"); rec.Code != http.StatusForbidden {
		t.Fatalf("preview costs for bob: %d", rec.Code)
	}
	if rec := readAs(t, h, "alice", "/api/workflow/report-preview/costs?workspace=Workflow/w"); rec.Code != http.StatusOK {
		t.Fatalf("preview costs for alice: %d %s", rec.Code, rec.Body.String())
	}
}

func TestUpdateRunningWorkflowRequiresVisibility(t *testing.T) {
	_, api := readAccessRouterWithAPI(t)
	now := time.Now()
	api.trackedWorkflowExecutions = map[string]*TrackedWorkflowExecution{
		"e1": {ExecutionID: "e1", SessionID: "s-alice", Source: trackedExecutionSourceWorkflowRun, Status: trackedExecutionStatusRunning, WorkspacePath: "Workflow/w", UserID: "alice", StartedAt: now},
	}
	patch := func(user string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPatch, "/api/workflow/running/s-alice", strings.NewReader(`{"status":"completed","is_minimized":true}`))
		req = mux.SetURLVars(req, map[string]string{"session_id": "s-alice"})
		req = req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: user, Username: user}))
		rec := httptest.NewRecorder()
		api.handleUpdateRunningWorkflow(rec, req)
		return rec
	}

	if rec := patch("bob"); rec.Code != http.StatusNotFound {
		t.Fatalf("bob patching alice's run: got %d, want 404", rec.Code)
	}
	if exec := api.trackedWorkflowExecutions["e1"]; exec.Status != trackedExecutionStatusRunning || exec.IsMinimized {
		t.Fatalf("a refused patch must not change the run: %+v", exec)
	}
	if rec := patch("alice"); rec.Code != http.StatusOK {
		t.Fatalf("alice patching her run: got %d: %s", rec.Code, rec.Body.String())
	}
	if !api.trackedWorkflowExecutions["e1"].IsMinimized {
		t.Fatal("owner's patch was not applied")
	}
}

// A Run share grants filtered product use, never the owner's raw workspace.
func TestCrewRunCannotReadRawWorkspaceRoutes(t *testing.T) {
	api, _ := newCodePrivacyFixture(t)
	registry := withProjectOwnerRegistry(t)
	withProjectSharing(t, true)
	if err := registry.Register(projectOwnerRecord{Product: "work", Folder: "app-c0de0001", OwnerID: "owner", ProjectID: "c0de0001-0000", Shared: true, Private: true, AudienceConfigured: true}); err != nil {
		t.Fatal(err)
	}
	shareCrewUsersForTest(t, "Crew/app-c0de0001", "other")
	ref, ok := resolveCrewPath(context.Background(), "other", codePrivacyOwnerRoot)
	if !ok || crewAccessFor(&UserClaims{UserID: "other"}, ref) != crewAccessReader {
		t.Fatal("fixture must be shared with the Run caller")
	}
	router := mux.NewRouter()
	router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := r.Header.Get("X-Test-User")
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: id, Username: id})))
		})
	})
	registerWorkflowReadRoutes(router.PathPrefix("/api").Subrouter(), api)
	for _, rel := range []string{"builder/conversation/private.json", ".env"} {
		target := "/api/workflow/logs/file?" + url.Values{"file_path": {codePrivacyOwnerRoot + "/" + rel}}.Encode()
		if rec := readAs(t, router, "other", target); rec.Code != http.StatusForbidden {
			t.Fatalf("Run read %s: %d %s", rel, rec.Code, rec.Body.String())
		}
		ctx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "owner", Username: "owner"})
		if !workspaceReadAllowed(ctx, GetUserFromContext(ctx), codePrivacyOwnerRoot+"/"+rel, logicalPathIsDefaultUser, true) {
			t.Fatalf("owner lost %s", rel)
		}
		// Shared asset links retain the same private-file filter.
		req := profileRouteRequest(http.MethodGet, "/file?uid=owner", nil, "other")
		rec := httptest.NewRecorder()
		if _, _, _, handled, ok := api.crewReaderSharedAsset(rec, req, codePrivacyOwnerRoot+"/"+rel); !handled || ok || rec.Code != http.StatusForbidden {
			t.Fatalf("private asset %s: handled=%v ok=%v status=%d", rel, handled, ok, rec.Code)
		}
	}
	for _, route := range workflowReadRoutes {
		if rec := readAs(t, router, "other", workflowReadTarget(route, codePrivacyOwnerRoot)); rec.Code != http.StatusForbidden {
			t.Fatalf("Run route %s: %d %s", route, rec.Code, rec.Body.String())
		}
	}

	// A shared file link is a mediated surface and still allows ordinary source.
	req := profileRouteRequest(http.MethodGet, "/file?uid=owner", nil, "other")
	if _, _, _, handled, ok := api.crewReaderSharedAsset(httptest.NewRecorder(), req, codePrivacyOwnerRoot+"/code/main.go"); !handled || !ok {
		t.Fatal("Run lost its mediated source link")
	}
}
