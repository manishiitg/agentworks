package server

import (
	"context"
	"net/http"
	"path"
	"strings"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspaceref"
)

// logicalPathOwner says whose tree a logical per-user path names for a route.
type logicalPathOwner int

const (
	logicalPathIsDefaultUser logicalPathOwner = iota
	logicalPathIsCaller
)

var workspaceLogicalPerUserRoots = map[string]bool{"Chats": true, "Downloads": true, "chat_history": true, "memories": true}

// cleanWorkspaceReadPath validates an untrusted workspace path: no "..",
// no empty or "." segments, no backslash or NUL. A leading slash is refused
// unless trimLeading (workspace_path params, which callers have always sent
// with or without one).
func cleanWorkspaceReadPath(raw string, trimLeading bool) (string, bool) {
	raw = strings.TrimSpace(raw)
	if trimLeading {
		raw = strings.TrimPrefix(raw, "/")
	}
	raw = strings.TrimSuffix(raw, "/")
	if raw == "" || strings.HasPrefix(raw, "/") || strings.ContainsAny(raw, "\\\x00") {
		return "", false
	}
	for _, segment := range strings.Split(raw, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return "", false
		}
	}
	if path.Clean(raw) != raw {
		return "", false
	}
	return raw, true
}

// workspaceReadAllowed reports whether claims may read the workspace data
// at raw (a workflow root, or a file below one).
func workspaceReadAllowed(ctx context.Context, claims *UserClaims, raw string, logical logicalPathOwner, trimLeading bool) bool {
	allowed, _ := workspaceReadDecision(ctx, claims, raw, logical, trimLeading)
	return allowed
}

// workspaceReadDecision is workspaceReadAllowed with the reason for a refusal,
// so a denied read can be explained from the server log.
func workspaceReadDecision(ctx context.Context, claims *UserClaims, raw string, logical logicalPathOwner, trimLeading bool) (bool, string) {
	clean, ok := cleanWorkspaceReadPath(raw, trimLeading)
	if !ok {
		return false, "invalid_path"
	}
	// Saved internal release archives stay unreadable after product retirement.
	if clean == "Workflow/.relay_releases" || strings.HasPrefix(clean, "Workflow/.relay_releases/") {
		return false, "release_archive"
	}
	if claims == nil {
		return true, ""
	}
	segments := strings.Split(clean, "/")
	botRoute := claims.Provider == "bot_route"
	admin := !botRoute && userAccessForClaims(claims).Admin
	if segments[0] == "Workflow" {
		if len(segments) < 2 || strings.HasPrefix(segments[1], ".") {
			return deniedUnless(admin, "workflow_root_admin_only")
		}
		level, manifest := workflowAccessForWorkspacePath(ctx, claims, "Workflow/"+segments[1])
		if level == WorkflowAccessNone {
			return false, "no_workflow_access"
		}
		return deniedUnless(manifest == nil || userAllowedWorkflowID(claims, manifest.ID), "workflow_not_in_allow_list")
	}
	if botRoute {
		return false, "bot_route_outside_workflow"
	}
	if admin {
		return true, ""
	}
	caller := sanitizeUserIDForPath(claims.UserID)
	if caller == "" {
		return false, "no_caller"
	}
	if workspaceLogicalPerUserRoots[segments[0]] {
		owner := sanitizeUserIDForPath(GetDefaultUserID())
		if logical == logicalPathIsCaller {
			owner = caller
		}
		clean = workspaceref.PhysicalPath(owner, clean)
		segments = strings.Split(clean, "/")
	}
	// A migrated crew's old spelling is the shared Crew/<id> crew: its manifest owner decides, not the folder the
	// path names (PLAT-442 step 4).
	if crewRef, found := resolveCrewPath(ctx, claims.UserID, clean); found && crewRef.Shared {
		return deniedUnless(crewAccessFor(claims, crewRef) == crewAccessOwner, "not_project_owner")
	}
	if ref := workspaceref.MustParse(clean); ref.HasOwner() || ref.IsUsersRoot() {
		if !ref.HasOwner() {
			return false, "users_root"
		}
		if ref.Owner() == caller {
			return true, ""
		}
		switch root, _, ok := ref.Project(); {
		case !ok:
		case root == workspaceref.CrewProjectsRoot:
			crewRef, found := resolveCrewPath(ctx, claims.UserID, clean)
			return deniedUnless(found && crewAccessFor(claims, crewRef) == crewAccessOwner, "not_project_owner")
		}
		return false, "other_user_path"
	}
	switch segments[0] {
	case crewSharedRootName:
		ref, ok := resolveCrewPath(ctx, claims.UserID, clean)
		return deniedUnless(ok && crewAccessFor(claims, ref) == crewAccessOwner, "not_project_owner")
	}
	return false, "unreadable_root"
}

func deniedUnless(allowed bool, reason string) (bool, string) {
	if allowed {
		return true, ""
	}
	return false, reason
}

// requireWorkflowReadAccess guards a workflow data route by the
// workspace_path it names (query string or JSON body). A request that names
// none reaches the handler, which rejects it.
func requireWorkflowReadAccess(next http.HandlerFunc) http.HandlerFunc {
	return requireWorkspaceReadParam(logicalPathIsDefaultUser, next)
}

// requireWorkflowReadAccessCallerRelative is requireWorkflowReadAccess for a
// handler that maps a logical per-user path into the caller's own tree.
func requireWorkflowReadAccessCallerRelative(next http.HandlerFunc) http.HandlerFunc {
	return requireWorkspaceReadParam(logicalPathIsCaller, next)
}

func requireWorkspaceReadParam(logical logicalPathOwner, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			next(w, r)
			return
		}
		if workspacePath := requestWorkflowWorkspacePath(r); workspacePath != "" {
			if allowed, reason := workspaceReadDecision(r.Context(), GetUserFromContext(r.Context()), workspacePath, logical, true); !allowed {
				logWorkspaceReadDenied(r, reason)
				writeWorkflowPermissionDenied(w, "read")
				return
			}
		}
		next(w, r)
	}
}

// requireLogFileReadAccess guards /workflow/logs/file by the file_path it
// reads, which must be a clean workspace-relative path.
func requireLogFileReadAccess(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			next(w, r)
			return
		}
		if filePath := r.URL.Query().Get("file_path"); filePath != "" {
			if allowed, reason := workspaceReadDecision(r.Context(), GetUserFromContext(r.Context()), filePath, logicalPathIsDefaultUser, false); !allowed {
				logWorkspaceReadDenied(r, reason)
				writeWorkflowPermissionDenied(w, "read")
				return
			}
		}
		next(w, r)
	}
}

// logWorkspaceReadDenied logs a refused read once per actor, route and reason
// while it repeats: a polled screen would otherwise log it every few seconds.
func logWorkspaceReadDenied(r *http.Request, reason string) {
	actor := sanitizeUserIDForPath(GetUserIDFromContext(r.Context()))
	logOnChange("workspace_read_denied|"+actor+"|"+r.URL.Path+"|"+reason,
		"[WORKSPACE READ] actor=%s route=%s result=denied reason=%s", actor, r.URL.Path, reason)
}

// workspacePathsReadableBy keeps the paths claims may read, in order.
func workspacePathsReadableBy(ctx context.Context, claims *UserClaims, paths []string) []string {
	kept := make([]string, 0, len(paths))
	for _, p := range paths {
		if workspaceReadAllowed(ctx, claims, p, logicalPathIsDefaultUser, true) {
			kept = append(kept, p)
		}
	}
	return kept
}

// registerWorkflowReadRoutes registers the workflow data read routes, each
// behind its read check. Kept in one place so the router test exercises the
// exact registrations the server serves.
func registerWorkflowReadRoutes(apiRouter *mux.Router, api *StreamingAPI) {
	read := func(route string, handler http.HandlerFunc) {
		apiRouter.HandleFunc(route, requireWorkflowReadAccess(handler)).Methods("GET", "OPTIONS")
	}
	read("/workspace/state", api.handleLoadWorkspaceState)
	read("/workflow/run-folders", api.handleGetRunFolders)
	read("/workflow/runs", api.handleListWorkflowRuns)
	read("/workflow/variable-groups", api.handleGetVariableGroups)
	read("/workflow/logs", api.handleGetExecutionLogs)
	read("/workflow/review-data", api.handleGetWorkflowReviewData)
	read("/workflow/builder-doc", api.handleGetBuilderDoc)
	read("/workflow/active-executions", api.handleGetActiveExecutions)
	apiRouter.HandleFunc("/workflow/costs", requireWorkflowReadAccessCallerRelative(api.handleGetCosts)).Methods("GET", "OPTIONS")
	// Read-only git view of a workspace folder (Files pane).
	apiRouter.HandleFunc("/workspace-git", requireWorkflowReadAccessCallerRelative(api.handleWorkspaceGit)).Methods("GET", "OPTIONS")
	apiRouter.HandleFunc("/chat-file-paths", api.handleChatFilePaths).Methods("POST")
	apiRouter.HandleFunc("/workspace-snapshots", requireWorkflowReadAccessCallerRelative(api.handleCrewFileSnapshots)).Methods("GET", "POST", "OPTIONS")
	// Local git actions (stage, unstage, discard, commit); write access is checked in the handler.
	apiRouter.HandleFunc("/workspace-git", api.handleWorkspaceGitAction).Methods("POST")
	apiRouter.HandleFunc("/workspace-editor", api.handleWorkspaceEditor).Methods("GET", "POST")
	apiRouter.HandleFunc("/workflow/logs/file", requireLogFileReadAccess(api.handleGetLogFile)).Methods("GET", "OPTIONS")
	// These check inside the handler: they name a workflow by ID, by session,
	// by a list of paths, or through a report-preview token.
	apiRouter.HandleFunc("/workflow/status", api.handleGetWorkflowStatus).Methods("GET")
	apiRouter.HandleFunc("/workflow/running/{session_id}", api.handleGetRunningWorkflow).Methods("GET")
	apiRouter.HandleFunc("/workflows/summary", api.handleGetWorkflowsSummary).Methods("GET", "OPTIONS")
	apiRouter.HandleFunc("/workflows/overview", api.handleGetWorkflowsOverview).Methods("GET", "OPTIONS")
	apiRouter.HandleFunc("/workflow/report-preview/file", api.handleReportPreviewFile).Methods("GET")
	apiRouter.HandleFunc("/workflow/report-preview/costs", api.handleReportPreviewMetrics).Methods("GET")
}

// activeExecutionsReadableBy keeps the running executions on workflows
// claims may read.
func activeExecutionsReadableBy(ctx context.Context, claims *UserClaims, executions []ActiveWorkflowExecution) []ActiveWorkflowExecution {
	kept := make([]ActiveWorkflowExecution, 0, len(executions))
	for _, exec := range executions {
		if runningExecutionVisible(ctx, claims, exec) {
			kept = append(kept, exec)
		}
	}
	return kept
}

// runningExecutionVisible: the caller's own run, or a run on a workspace the
// caller may read. A run with neither owner nor workspace is listed to
// everyone, as the running list does.
func runningExecutionVisible(ctx context.Context, claims *UserClaims, exec ActiveWorkflowExecution) bool {
	if claims == nil || (exec.UserID != "" && exec.UserID == claims.UserID) {
		return true
	}
	if exec.WorkspacePath != "" {
		return workspaceReadAllowed(ctx, claims, exec.WorkspacePath, logicalPathIsDefaultUser, true)
	}
	return exec.UserID == ""
}

// workflowIDReadable reports whether claims may read the workflow whose
// manifest ID is workflowID. An ID that names no workflow protects nothing.
func workflowIDReadable(ctx context.Context, claims *UserClaims, workflowID string) bool {
	if claims == nil {
		return true
	}
	discovered, err := DiscoverWorkflowManifests(ctx)
	if err != nil {
		return false
	}
	id := strings.TrimSpace(workflowID)
	for _, item := range discovered {
		if item.Manifest != nil && strings.TrimSpace(item.Manifest.ID) == id {
			return workspaceReadAllowed(ctx, claims, item.WorkspacePath, logicalPathIsDefaultUser, true)
		}
	}
	return true
}
