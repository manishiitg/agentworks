package server

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/dashboardvalidation"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspace"
	"github.com/manishiitg/coding-agent-loop/workspace/dashboards"
	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
)

type dashboardTarget struct {
	Root, Kind, ID, Title string
	Edit                  bool
	// PageOnly: the caller has the dashboard but not the project (#4545). Only page reads accept such a target.
	PageOnly bool
}

// dashboardPageActions are what a page-only caller may do: open, list and link the pages, and see a page's videos and comments.
func dashboardPageAction(action string) bool {
	return action == "get" || action == "list" || action == "link" || action == "videos" || action == "comments"
}

func dashboardPageIDFromArgs(id, document string) string {
	id = strings.TrimSpace(id)
	document = strings.TrimSpace(document)
	if strings.HasPrefix(id, "db/reports/") {
		document = id
		id = ""
	}
	if id != "" {
		return id
	}
	if strings.HasPrefix(document, dashboards.Prefix) {
		parts := strings.Split(strings.TrimPrefix(document, dashboards.Prefix), "/")
		if len(parts) >= 2 {
			return strings.TrimSpace(parts[0])
		}
	}
	return ""
}

// dashboardPageTargetForPage enforces per-agent Artifact & Live App scoping for paired
// Collaborators under online_agents_v1 (#9151 slice B), admitting both Team-member and
// outsider Collaborators to view/comment on ONLY their paired agent's Artifacts and Live
// Apps while refusing other agents' pages in the same Space. Owners, co-owners, Ask-only
// viewers, and non-paired Run-mode viewers fall through to dashboardPageTarget unchanged.
func (api *StreamingAPI) dashboardPageTargetForPage(ctx context.Context, claims *UserClaims, root, dashboardID string) (dashboardTarget, error) {
	if claims != nil && claims.UserID != "" {
		if clean, err := wf.CleanRelative(root); err == nil && clean == root {
			if crew, ok := resolveCrewPath(ctx, claims.UserID, clean); ok && crew.Rest == "" {
				projectID := crewProjectIDForWorkspace(crew.Root)
				if crewCollaboratorRestricted(projectID, claims.UserID) {
					if allowedIDs, paired := crewCollaboratorAllowedDashboardIDs(ctx, projectID, crew.Root, claims.UserID); paired {
						if dashboardID != "" && !allowedIDs[dashboardID] {
							logCollaboratorViewRefusal(projectID, "", claims.UserID, "dashboard", "not_agent_artifact", "dashboard", dashboardID)
							return dashboardTarget{}, dashboardFailure(404, "dashboard unavailable")
						}
						product, _, _ := projectProductForPath(crew.Root)
						manifest, readErr := readCrewProjectManifests(ctx, product.ProfileID, crew.Root)
						if readErr != nil {
							return dashboardTarget{}, dashboardFailure(404, "project unavailable")
						}
						id, title := path.Base(crew.Root), path.Base(crew.Root)
						if manifest.ID != "" {
							id = manifest.ID
						}
						if displayTitle := manifest.displayTitle(); displayTitle != "" {
							title = displayTitle
						}
						if claims.AccessToken != nil && !workspaceDashboardTokenAllows(claims, product.ProfileID, id) {
							return dashboardTarget{}, dashboardFailure(404, "project unavailable")
						}
						return dashboardTarget{Root: crew.Root, Kind: "crew", ID: id, Title: title, PageOnly: true}, nil
					}
				}
			}
		}
	}
	return api.dashboardPageTarget(ctx, claims, root)
}

// dashboardPageTarget is dashboardTarget for reading the pages themselves: it also admits someone the project's
// dashboard is shared with (people added or anyone at the company) as PageOnly. Never use it for anything but pages.
func (api *StreamingAPI) dashboardPageTarget(ctx context.Context, claims *UserClaims, root string) (dashboardTarget, error) {
	target, err := api.dashboardTarget(ctx, claims, root)
	if err == nil || claims == nil {
		return target, err
	}
	crew, ok := resolveCrewPath(ctx, claims.UserID, root)
	if !ok || crew.Rest != "" || !crewPageAccess(claims, crew) {
		return target, err
	}
	product, _, _ := projectProductForPath(crew.Root)
	manifest, readErr := readCrewProjectManifests(ctx, product.ProfileID, crew.Root)
	if readErr != nil {
		return target, err
	}
	id, title := path.Base(crew.Root), path.Base(crew.Root)
	if manifest.ID != "" {
		id = manifest.ID
	}
	if displayTitle := manifest.displayTitle(); displayTitle != "" {
		title = displayTitle
	}
	if claims.AccessToken != nil && !workspaceDashboardTokenAllows(claims, product.ProfileID, id) {
		return target, err
	}
	return dashboardTarget{Root: crew.Root, Kind: "crew", ID: id, Title: title, PageOnly: true}, nil
}

func dashboardFailure(status int, message string) error {
	return &wf.FileError{Status: status, Message: message}
}
func dashboardMutation(action string) bool {
	return action == "create" || action == "update" || action == "restore" || action == "delete" || action == "undelete"
}

// dashboardExportAction renders the dashboard in the server's browser with the caller's data.
func dashboardExportAction(action string) bool {
	return action == "export_motion" || action == "export_static"
}

// Dashboard editing follows website project roles and existing product authoring
// consent. A nil target is catalog discovery; dispatch always binds a target.
func dashboardAuthoringAllowed(claims *UserClaims, target *dashboardTarget) bool {
	if claims == nil {
		return false
	}
	access := userAccessForClaims(claims)
	if access.Disabled || !access.CanEdit || target != nil && !target.Edit {
		return false
	}
	if target != nil {
		product := map[string]string{"workflow": "agentworks", "crew": "work"}[target.Kind]
		if product == "" || !userAllowedProduct(claims, product) {
			return false
		}
	}
	if claims.AccessToken == nil {
		return true
	}
	token := claims.AccessToken
	if !token.Allows("dashboards:read") {
		return false
	}
	if target == nil {
		return externalFileAuthoringAllowed(claims, nil) || token.Allows("crews:write") && userAllowedProduct(claims, "work") || externalCodeRunAllowed(claims)
	}
	switch target.Kind {
	case "workflow":
		return token.BuilderAccess() && token.AllowsWorkflow(target.ID)
	case "crew":
		return token.Allows("crews:write") && token.AllowsCrew(target.ID)
	}
	return false
}

// MCP-purpose readers retain the validated connection's consent. Preview or
// share-purpose claims are not general dashboard read/Open authority.
func dashboardReadPurposeAllowed(claims *UserClaims) bool {
	return claims != nil && (claims.Scope == "" || claims.Scope == "mcp" && claims.AccessToken != nil) && dashboardScopeAllowed(claims, "get")
}

func dashboardScopeAllowed(claims *UserClaims, action string) bool {
	// Uploads reuse Crew attachment use-access, not dashboard authoring consent.
	if action == "upload" {
		return claims != nil && claims.Scope == "" && !userAccessForClaims(claims).Disabled
	}
	if claims == nil || userAccessForClaims(claims).Disabled {
		return false
	}
	if (dashboardMutation(action) || action == "share" || action == dashboardTeamAction || action == "publish_online" || action == "link_app" || dashboardOwnersWrite(action) || dashboardExportAction(action)) && !userAccessForClaims(claims).CanEdit {
		return false
	}
	if claims.AccessToken == nil {
		return true
	}
	if !claims.AccessToken.Allows("dashboards:read") {
		return false
	}
	if (dashboardMutation(action) || action == "share" || action == dashboardTeamAction || action == "publish_online" || action == "link_app" || dashboardOwnersWrite(action) || dashboardExportAction(action)) && !dashboardAuthoringAllowed(claims, nil) {
		return false
	}
	if (action == "preview" || dashboardExportAction(action)) && !claims.AccessToken.Allows("runs:execute") {
		return false
	}
	return true
}
func (api *StreamingAPI) dashboardTarget(ctx context.Context, claims *UserClaims, root string) (dashboardTarget, error) {
	var target dashboardTarget
	clean, err := wf.CleanRelative(root)
	if err != nil || clean != root {
		return target, dashboardFailure(400, "canonical project workspace required")
	}
	if crew, ok := resolveCrewPath(ctx, claims.UserID, clean); ok && crew.Rest == "" {
		if crewAccessFor(claims, crew) == crewAccessNone {
			return target, dashboardFailure(404, "project unavailable")
		}
		id := path.Base(crew.Root)
		title := id
		product, _, _ := projectProductForPath(crew.Root)
		manifest, err := readCrewProjectManifests(ctx, product.ProfileID, crew.Root)
		if err != nil {
			return target, dashboardFailure(404, "project unavailable")
		}
		if manifest.ID != "" {
			id = manifest.ID
		}
		if displayTitle := manifest.displayTitle(); displayTitle != "" {
			title = displayTitle
		}
		if claims.AccessToken != nil && (!workspaceDashboardTokenAllows(claims, product.ProfileID, id)) {
			return target, dashboardFailure(404, "project unavailable")
		}
		kind := "crew"

		return dashboardTarget{Root: crew.Root, Kind: kind, ID: id, Title: title, Edit: crewAccessFor(claims, crew) == crewAccessOwner && userAccessForClaims(claims).CanEdit}, nil
	}

	if !isReportRunWorkflowRoot(clean) {
		return target, dashboardFailure(400, "Workflow or project root required")
	}
	access, manifest := workflowAccessForWorkspacePath(ctx, claims, clean)
	if access == WorkflowAccessNone || manifest == nil || !userAllowedWorkflowID(claims, manifest.ID) {
		return target, dashboardFailure(404, "project unavailable")
	}
	if claims.AccessToken != nil && !claims.AccessToken.AllowsWorkflow(manifest.ID) {
		return target, dashboardFailure(404, "project unavailable")
	}
	return dashboardTarget{Root: clean, Kind: "workflow", ID: manifest.ID, Title: manifest.Label, Edit: (access == WorkflowAccessOwner || access == WorkflowAccessWrite) && userAccessForClaims(claims).CanEdit}, nil
}

const (
	dashboardListCacheTTL        = 20 * time.Second
	dashboardListCacheMaxEntries = 512
)

type dashboardListCacheEntry struct {
	root    string
	apiURL  string
	result  dashboards.Result
	err     error
	expires time.Time
}

var (
	dashboardListFlight singleflight.Group
	dashboardListCache  = struct {
		mu      sync.RWMutex
		entries map[string]dashboardListCacheEntry
		rootGen map[string]uint64 // apiURL + "\x00" + root -> generation
	}{
		entries: map[string]dashboardListCacheEntry{},
		rootGen: map[string]uint64{},
	}
)

func dashboardListRootKey(apiURL, root string) string {
	return apiURL + "\x00" + strings.Trim(path.Clean("/"+strings.TrimSpace(root)), "/")
}

func dashboardListRootGen(apiURL, root string) uint64 {
	key := dashboardListRootKey(apiURL, root)
	dashboardListCache.mu.RLock()
	gen := dashboardListCache.rootGen[key]
	dashboardListCache.mu.RUnlock()
	return gen
}

func invalidateDashboardListCache(apiURL, root string) {
	cleanRoot := strings.Trim(path.Clean("/"+strings.TrimSpace(root)), "/")
	rootKey := apiURL + "\x00" + cleanRoot
	dashboardListCache.mu.Lock()
	dashboardListCache.rootGen[rootKey]++
	for k, entry := range dashboardListCache.entries {
		if entry.apiURL == apiURL && (cleanRoot == "" || entry.root == cleanRoot) {
			delete(dashboardListCache.entries, k)
		}
	}
	dashboardListCache.mu.Unlock()
}

func invalidateDashboardListCacheForPath(clean string, folder bool) {
	if !folder && !liveFeedReportPath(clean) && !strings.Contains(clean, "/"+dashboards.Prefix) && !strings.Contains(clean, "/.agentworks/") {
		return
	}
	dashboardListCache.mu.Lock()
	for rootKey := range dashboardListCache.rootGen {
		dashboardListCache.rootGen[rootKey]++
	}
	for k, entry := range dashboardListCache.entries {
		if folder || clean == "" || entry.root == "" || strings.HasPrefix(clean, entry.root+"/") || clean == entry.root {
			delete(dashboardListCache.entries, k)
		}
	}
	dashboardListCache.mu.Unlock()
}

func cloneDashboardResult(in dashboards.Result) dashboards.Result {
	if in.Dashboards != nil {
		in.Dashboards = append([]dashboards.Dashboard(nil), in.Dashboards...)
	}
	return in
}

func dashboardWorkspaceRequest(ctx context.Context, req dashboards.Request) (dashboards.Result, error) {
	isMut := dashboardMutation(req.Action)
	if !isMut {
		if publication, e := readPublishedProject(ctx, req.Root); e != nil {
			return dashboards.Result{}, e
		} else if publishedDashboardSource(publication) {
			req.Root = publication.sourceRoot()
		}
	}
	apiURL := getWorkspaceAPIURL()
	if isMut || (req.Action != "list" && req.Action != "has_any") || req.Guard != nil {
		if isMut || (req.Action != "get" && req.Action != "resolve" && req.Action != "list" && req.Action != "has_any") {
			invalidateDashboardListCache(apiURL, req.Root)
			defer invalidateDashboardListCache(apiURL, req.Root)
		}
		result, err := dashboardWorkspaceRequestUncached(ctx, req)
		if isMut && err == nil {
			// Open pages show the new version by themselves (#7153).
			publishReportChanged(req.Root)
			if req.Action == "create" || req.Action == "update" || req.Action == "undelete" {
				queueAppAutoLink(req.Root, "app_saved") // a new or renamed app joins its workflows and agents (#8041)
			}
		}
		return result, err
	}
	cleanRoot := strings.Trim(path.Clean("/"+strings.TrimSpace(req.Root)), "/")
	flightKey := apiURL + "\x00" + req.Action + "\x00" + cleanRoot + "\x00" + strconv.FormatBool(req.Edit) + "\x00" + strconv.FormatBool(req.SkipArtifacts)
	now := time.Now()
	dashboardListCache.mu.RLock()
	if entry, ok := dashboardListCache.entries[flightKey]; ok && now.Before(entry.expires) {
		dashboardListCache.mu.RUnlock()
		if entry.err != nil {
			return dashboards.Result{}, entry.err
		}
		return cloneDashboardResult(entry.result), nil
	}
	dashboardListCache.mu.RUnlock()

	gen := dashboardListRootGen(apiURL, cleanRoot)
	ch := dashboardListFlight.DoChan(flightKey, func() (any, error) {
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		res, err := dashboardWorkspaceRequestUncached(fetchCtx, req)
		if err == nil || wf.StatusCode(err) == http.StatusNotFound {
			storeNow := time.Now()
			rootKey := dashboardListRootKey(apiURL, cleanRoot)
			dashboardListCache.mu.Lock()
			if dashboardListCache.rootGen[rootKey] == gen {
				if len(dashboardListCache.entries) >= dashboardListCacheMaxEntries {
					for k, e := range dashboardListCache.entries {
						if !storeNow.Before(e.expires) {
							delete(dashboardListCache.entries, k)
						}
					}
					if len(dashboardListCache.entries) >= dashboardListCacheMaxEntries {
						clear(dashboardListCache.entries)
					}
				}
				dashboardListCache.entries[flightKey] = dashboardListCacheEntry{
					root:    cleanRoot,
					apiURL:  apiURL,
					result:  cloneDashboardResult(res),
					err:     err,
					expires: storeNow.Add(dashboardListCacheTTL),
				}
			}
			dashboardListCache.mu.Unlock()
		}
		return res, err
	})
	select {
	case <-ctx.Done():
		return dashboards.Result{}, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return dashboards.Result{}, res.Err
		}
		return cloneDashboardResult(res.Val.(dashboards.Result)), nil
	}
}

func dashboardWorkspaceRequestUncached(ctx context.Context, req dashboards.Request) (dashboards.Result, error) {
	var out dashboards.Result
	data, err := json.Marshal(req)
	if err != nil {
		return out, err
	}
	upstream, err := http.NewRequestWithContext(ctx, http.MethodPost, getWorkspaceAPIURL()+"/api/dashboards", bytes.NewReader(data))
	if err != nil {
		return out, err
	}
	upstream.Header.Set("Content-Type", "application/json")
	upstream.Header.Set("X-Workspace-Token", os.Getenv("WORKSPACE_API_TOKEN"))
	response, err := workspaceHTTPClient.Do(upstream)
	if err != nil {
		return out, err
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		var failure struct {
			Error string `json:"error"`
		}
		if json.NewDecoder(io.LimitReader(response.Body, 16384)).Decode(&failure) != nil {
			failure.Error = "dashboard workspace unavailable"
		}
		return out, dashboardFailure(response.StatusCode, failure.Error)
	}
	err = json.NewDecoder(io.LimitReader(response.Body, 16<<20)).Decode(&out)
	return out, err
}

func publishedDashboardSource(publication *publishedProject) bool {
	if publication != nil {
		for _, file := range publication.SourcePaths {
			if strings.HasPrefix(file, "db/reports/") && strings.HasSuffix(strings.ToLower(file), ".html") {
				return true
			}
		}
	}
	return false
}
func (api *StreamingAPI) resolveDashboardDocument(r *http.Request, root, p string) (string, error) {
	if !strings.HasPrefix(p, dashboards.Prefix) && !strings.HasPrefix(p, dashboards.ScriptsPrefix) {
		return p, nil
	}
	claims := GetUserFromContext(r.Context())
	target, err := api.dashboardPageTargetForPage(r.Context(), claims, root, dashboardPageIDFromArgs("", p))
	// A preview token was minted after the ordinary target authorization.
	edit := false
	if claims != nil && claims.Scope == reportPreviewScope && claims.ScopeWorkspace == root && claims.PreviewConnectionID == "" {
		edit = true
		target.Root = root
		err = nil
	}
	if err != nil {
		return "", err
	}
	result, err := dashboardWorkspaceRequest(r.Context(), dashboards.Request{Root: target.Root, Action: "resolve", DocumentPath: p, Edit: edit || dashboardAuthoringAllowed(claims, &target), Guard: dashboardFileGuard(claims)})
	return result.ResolvedPath, err
}
func (api *StreamingAPI) dashboardValidation(ctx context.Context, claims *UserClaims, target dashboardTarget, p string) (string, error) {
	client := api.reportPreviewWorkspaceClient(ctx, claims, target.Root)
	data, err := client.DownloadFile(ctx, publishedReadPath(ctx, target.Root+"/"+p))
	if err != nil {
		return "", err
	}
	hooks := dashboardvalidation.ReportHTMLValidationHooks{
		ExplainSQL: func(ctx context.Context, sql string) error {
			_, err := client.QueryAuthorizedWorkflowDB(ctx, workspace.QueryWorkflowDBParams{DBPath: target.Root + "/db/db.sqlite", SQL: "EXPLAIN " + sql, PrepareOnly: true})
			return err
		},
		FileExists: func(ctx context.Context, p string) (bool, error) {
			_, err := client.DownloadFile(ctx, publishedReadPath(ctx, target.Root+"/"+p))
			if err == nil {
				return true, nil
			}
			if strings.Contains(err.Error(), "404") || strings.Contains(strings.ToLower(err.Error()), "not found") {
				return false, nil
			}
			return false, err
		},
	}

	return dashboardvalidation.ValidateDashboardHTML(ctx, p, string(data), hooks)
}
func dashboardError(w http.ResponseWriter, err error) {
	code, _ := wf.ErrorDetails(err)
	// Keep the workspace or adapter's actual refusal. Generic file-error text
	// hides the reason a dashboard could not be opened, checked or previewed.
	message := strings.ReplaceAll(err.Error(), strings.TrimRight(fsutil.WorkspaceDocsRoot(), "/\\")+string(os.PathSeparator), "")
	externalError(w, wf.StatusCode(err), code, message)
}

// handleDashboards is shared by the browser API and the external MCP adapter.
// The authenticated transport supplies claims; JSON cannot set roles or edit rights.
func (api *StreamingAPI) handleDashboards(w http.ResponseWriter, r *http.Request) {
	var args struct {
		appPublishOptions
		ShareID               string            `json:"share_id"`
		ShareVersion          int               `json:"share_version"`
		CommentID             string            `json:"comment_id"`
		Text                  string            `json:"text"`
		ExportID              string            `json:"export_id"`
		Submission            string            `json:"submission_id"`
		Composition           string            `json:"composition_path"`
		SourceMode            string            `json:"source_mode"`
		ExportWidth           int               `json:"viewport_width"`
		ExportHeight          int               `json:"viewport_height"`
		Duration              float64           `json:"duration_s"`
		FPS                   int               `json:"fps"`
		Workspace             string            `json:"workspace"`
		Action                string            `json:"action"`
		FileName              string            `json:"file_name"`
		ContentBase64         string            `json:"content_base64"`
		ID                    string            `json:"dashboard_id"`
		Title                 string            `json:"title"`
		Description           string            `json:"description"`
		Icon                  string            `json:"icon"`
		Image                 string            `json:"image"`
		Artifact              *bool             `json:"artifact"`
		Files                 map[string]string `json:"files"`
		Edits                 []dashboards.Edit `json:"edits"`
		Remove                []string          `json:"remove"`
		Expected              string            `json:"expected_revision"`
		Revision              string            `json:"revision"`
		Document              string            `json:"document_path"`
		Theme                 string            `json:"theme"`
		Width                 string            `json:"width"`
		Limit                 int               `json:"limit"`
		Offset                int               `json:"offset"`
		Mode                  string            `json:"mode"`
		Access                string            `json:"access"`
		CreateDashboard       bool              `json:"create_dashboard"`
		IncludePageLook       bool              `json:"include_page_look"`
		SharedWithMe          bool              `json:"shared_with_me"`
		SkipQuestionResources bool              `json:"skip_question_resources"`
		SkipArtifacts         bool              `json:"skip_artifacts"`
		Emails                []string          `json:"emails"`
		crewAgentShareChange
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&args) != nil || decoder.Decode(new(any)) != io.EOF {
		externalError(w, 400, "invalid_arguments", "invalid dashboard request")
		return
	}
	claims := GetUserFromContext(r.Context())
	w.Header().Set("Cache-Control", "no-store")
	if !dashboardScopeAllowed(claims, args.Action) {
		if args.Action == "share" {
			logDashboardShareRefusal(claims, dashboardTarget{Root: args.Workspace}, args.Access, "scope", dashboardFailure(403, "dashboard access and project authoring consent required"), nil)
		}
		externalError(w, 403, "insufficient_scope", "dashboard access or explicit dashboard consent required; preview and exports additionally require runs:execute")
		return
	}
	if args.Action == "artifact_share" {
		api.artifactShareCall(w, r, claims, args.Workspace, artifactGrantRequest{ID: args.ShareID, Version: args.ShareVersion, Page: args.ID, Mode: args.Mode, Revision: args.Revision, Access: args.Access, Emails: args.Emails})
		return
	}
	if args.Action == "receive_app" {
		api.appPublishCall(w, r, claims, dashboardTarget{}, args.ID, args.Mode, args.Revision, args.Expected, args.appPublishOptions, true)
		return
	}
	if args.Action == "catalog" {
		externalJSON(w, dashboards.AuthoringCatalog())
		return
	}
	var pageLook map[string]any
	if args.Action == "list" && args.IncludePageLook {
		pageLook = dashboardPageLook()
	}
	if args.Action == "list" && args.Workspace == "" {
		api.listAccessibleDashboards(w, r, args.Limit, args.Offset, args.SharedWithMe, pageLook)
		return
	}
	var (
		target dashboardTarget
		err    error
	)
	if dashboardPageAction(args.Action) {
		target, err = api.dashboardPageTargetForPage(r.Context(), claims, args.Workspace, dashboardPageIDFromArgs(args.ID, args.Document))
	} else {
		target, err = api.dashboardTarget(r.Context(), claims, args.Workspace)
	}
	if err != nil {
		if args.Action == "share" {
			logDashboardShareRefusal(claims, dashboardTarget{Root: args.Workspace}, args.Access, "target", err, nil)
		}
		dashboardError(w, err)
		return
	}
	if args.Action == "upload" {
		api.dashboardUploadBase64(w, r, target.Root, args.FileName, args.ContentBase64)
		return
	}
	if dashboardOwnersAction(args.Action) {
		api.handleDashboardOwners(w, r, claims, target, args.Action, args.Emails)
		return
	}
	if dashboardShareAction(args.Action) {
		page := args.ID
		if page == "" {
			page = args.Document
		}
		api.handleDashboardShare(w, r, claims, target, args.Action, dashboardShareRequest{Access: args.Access, Page: page, Emails: args.Emails, CreateDashboard: args.CreateDashboard, Changes: []crewAgentShareChange{args.crewAgentShareChange}})
		return
	}
	if args.Action == dashboardTeamAction {
		api.handleDashboardTeamShare(w, r, claims, target, args.Mode, args.ID)
		return
	}
	if args.Action == "export_static" {
		api.dashboardStaticExport(w, r, target, dashboardExportOptions{Dashboard: args.ID, Revision: args.Revision, Theme: args.Theme, Width: args.ExportWidth})
		return
	}
	if args.Action == "export_motion" {
		api.dashboardMotionOperation(w, r, target, args.Composition, args.ExportID, args.Submission, dashboardExportOptions{SourceMode: args.SourceMode, Dashboard: args.ID, Revision: args.Revision, Theme: args.Theme, Width: args.ExportWidth, Height: args.ExportHeight, Duration: args.Duration, FPS: args.FPS})
		return
	}
	if args.Action == "comments" || args.Action == "answer_comment" {
		api.handleDashboardCommentTool(w, r, claims, target, args.Action, args.ID, args.CommentID, args.Text)
		return
	}
	if args.Action == "videos" {
		page, err := dashboardWorkspaceRequest(r.Context(), dashboards.Request{Root: target.Root, Action: "get", ID: args.ID, Guard: dashboardFileGuard(claims)})
		if err != nil {
			dashboardError(w, err)
			return
		}
		videos, err := listDashboardVideos(r.Context(), target.Root, page.Dashboard.ID, claims.UserID)
		if err != nil {
			dashboardError(w, err)
			return
		}
		externalJSON(w, map[string]any{"videos": videos, "can_export": dashboardAuthoringAllowed(claims, &target)})
		return
	}
	if (dashboardMutation(args.Action) || args.Action == "preview") && !target.Edit {
		externalError(w, 403, "forbidden", "project edit access required")
		return
	}
	if dashboardMutation(args.Action) {
		if p, e := readPublishedProject(r.Context(), target.Root); e != nil {
			dashboardError(w, e)
			return
		} else if p != nil {
			externalError(w, 409, "published_source", "To change this dashboard, publish again from your computer.")
			return
		}
	}
	canEdit := dashboardAuthoringAllowed(claims, &target)
	if (dashboardMutation(args.Action) || args.Action == "preview") && !canEdit {
		externalError(w, 403, "insufficient_scope", "Dashboard editing requires existing authoring consent for this project and its current owner/editor role.")
		return
	}
	if strings.HasPrefix(args.ID, "db/reports/") {
		args.Document = args.ID
		args.ID = ""
	}
	if strings.HasPrefix(args.Document, dashboards.Prefix) {
		parts := strings.Split(strings.TrimPrefix(args.Document, dashboards.Prefix), "/")
		if len(parts) < 2 {
			externalError(w, 400, "invalid_path", "invalid dashboard document")
			return
		}
		args.ID = parts[0]
		if len(parts) > 2 {
			args.Revision = parts[1]
		}
	}
	if args.Action == "link_app" {
		api.linkAppCall(w, r, claims, target, args.ID, args.appPublishOptions)
		return
	}
	if args.Action == "publish_online" {
		api.appPublishCall(w, r, claims, target, args.ID, args.Mode, args.Revision, args.Expected, args.appPublishOptions, false)
		return
	}
	req := dashboards.Request{Root: target.Root, Action: args.Action, ID: args.ID, Title: args.Title, Description: args.Description, Icon: args.Icon, Image: args.Image, RequireHead: args.Action == "create" || args.Action == "update", Artifact: args.Artifact, Files: args.Files, Edits: args.Edits, Remove: args.Remove, ExpectedRevision: args.Expected, Revision: args.Revision, DocumentPath: args.Document, Edit: canEdit, SkipArtifacts: args.SkipArtifacts}
	if claims.AccessToken != nil {
		req.Guard = claims.AccessToken.FileGuard
	}
	if args.Action == "delete" {
		api.deleteDashboard(w, r, target, req)
		return
	}
	if args.Action == "get" || args.Action == "validate" || args.Action == "preview" || args.Action == "link" {
		req.Action = "get"
		if args.Document != "" {
			p, err := cleanReportLinkPath(args.Document)
			if err != nil {
				externalError(w, 400, "invalid_path", err.Error())
				return
			}
			if guard := dashboardFileGuard(claims); guard != nil && !guard.Allows(p, false) {
				externalError(w, 403, "protected_path", "outside connection read grants")
				return
			}
			// Legacy documents remain available through the same validation/preview/link service,
			// except for paired Collaborators who may open only their paired agent's Artifacts/Live Apps.
			if !strings.HasPrefix(p, dashboards.Prefix) {
				if target.Kind == "crew" && crewCollaboratorRestricted(target.ID, claims.UserID) {
					if _, paired := crewCollaboratorPairedAgents(target.ID, claims.UserID); len(paired) > 0 {
						logCollaboratorViewRefusal(target.ID, "", claims.UserID, "dashboard", "not_agent_artifact")
						dashboardError(w, dashboardFailure(404, "dashboard unavailable"))
						return
					}
				}
				api.dashboardDocumentAction(w, r, target, args.Action, p, args.Theme, args.Width, "", "", "")
				return
			}
		}
	}
	if args.Action == "restore" {
		check := req
		check.Action = "get"
		earlier, err := dashboardWorkspaceRequest(r.Context(), check)
		if err != nil {
			dashboardError(w, err)
			return
		}
		validation, err := api.dashboardValidation(r.Context(), claims, target, earlier.ResolvedPath)
		if err != nil {
			dashboardError(w, err)
			return
		}
		var checked struct {
			Valid bool `json:"valid"`
		}
		if json.Unmarshal([]byte(validation), &checked) != nil || !checked.Valid {
			externalError(w, 422, "invalid_dashboard", validation)
			return
		}
	}
	result, err := dashboardWorkspaceRequest(r.Context(), req)
	if err != nil {
		log.Printf("[DASHBOARD_REQUEST] failed: action=%q kind=%q project_id=%q dashboard_id=%q document_path=%q status=%d reason=%q", args.Action, target.Kind, target.ID, args.ID, args.Document, wf.StatusCode(err), dashboardFailureReason(err))
		dashboardError(w, err)
		return
	}
	if dashboardMutation(args.Action) {
		page := req.ID
		if result.Dashboard != nil {
			page = result.Dashboard.ID
		}
		noteArtifactAgent(r.Context(), claims, target, args.Action, page)
		api.dashboardTeamCopyAfter(r.Context(), claims, target, args.Action, page)
	}
	if (args.Action == "create" || args.Action == "update") && result.Dashboard != nil {
		// A save is live at once (no drafts, owner 9 Dec 2026), so its reply carries the page check: the agent fixes
		// what it reports with another update.
		var check json.RawMessage
		valid := false
		if out, verr := api.dashboardValidation(r.Context(), claims, target, result.ResolvedPath); verr == nil && json.Valid([]byte(out)) {
			check = json.RawMessage(out)
			var checked struct {
				Valid bool `json:"valid"`
			}
			valid = json.Unmarshal(check, &checked) == nil && checked.Valid
		}
		log.Printf("[DASHBOARD] event=saved action=%s kind=%s project_id=%q dashboard_id=%q revision=%s check_valid=%t", args.Action, target.Kind, target.ID, result.Dashboard.ID, result.Dashboard.Revision, valid)
		result.Snapshot = nil // the agent has just sent these files; get returns them
		externalJSON(w, struct {
			dashboards.Result
			Check json.RawMessage `json:"check,omitempty"`
		}{result, check})
		return
	}
	if args.Action == "validate" || args.Action == "preview" || args.Action == "link" {
		p := result.ResolvedPath
		shortURL := ""
		if args.Action == "link" {
			p = result.Dashboard.DocumentPath
			// A managed dashboard has a short /d/<code> link; people get that one, not the long path.
			if result.Dashboard.Managed {
				row := dashboardDiscoveryRow(target, *result.Dashboard)
				addDashboardQuestionResources(r.Context(), []dashboardQuestionDiscovery{{target, *result.Dashboard, row}})
				shortURL, _ = row["short_url"].(string)
			}
		}
		artifactID, appID := "", ""
		if args.Action == "link" && result.Dashboard.Managed && !target.PageOnly {
			if result.Dashboard.Artifact {
				artifactID = result.Dashboard.ID
			} else {
				appID = result.Dashboard.ID
			}
		} else if args.Action == "link" && IsLocalMode() {
			logOnChange("page_link:"+target.ID+":"+p, "[DASHBOARD_LINK] event=no_lookup project=%q page=%q managed=%t page_only=%t", target.ID, p, result.Dashboard.Managed, target.PageOnly)
		}
		api.dashboardDocumentAction(w, r, target, args.Action, p, args.Theme, args.Width, shortURL, artifactID, appID)
		return
	}
	if args.Action == "list" {
		var collabAllowed map[string]bool
		if target.Kind == "crew" && crewCollaboratorRestricted(target.ID, claims.UserID) {
			if allowedIDs, paired := crewCollaboratorAllowedDashboardIDs(r.Context(), target.ID, target.Root, claims.UserID); paired {
				collabAllowed = allowedIDs
			}
		}
		rows := []map[string]any{}
		resources := []dashboardQuestionDiscovery{}
		for _, d := range result.Dashboards {
			if collabAllowed != nil && !collabAllowed[d.ID] {
				continue
			}
			viewTarget := target
			viewTarget.Edit = canEdit
			row := dashboardDiscoveryRow(viewTarget, d)
			resources = append(resources, dashboardQuestionDiscovery{viewTarget, d, row})
			rows = append(rows, row)
		}
		if !args.SkipQuestionResources {
			addDashboardQuestionResources(r.Context(), resources)
		}
		writeDashboardPage(w, rows, args.Limit, args.Offset, pageLook)
		return
	}
	if args.Action == "get" && result.Dashboard != nil && result.Dashboard.Managed {
		resource := map[string]any{}
		addDashboardQuestionResource(r.Context(), target, *result.Dashboard, resource)
		id, _ := resource["resource_id"].(string)
		shortPath, _ := resource["short_path"].(string)
		externalJSON(w, struct {
			dashboards.Result
			ResourceID string `json:"resource_id,omitempty"`
			ShortPath  string `json:"short_path,omitempty"`
		}{result, id, shortPath})
		return
	}
	externalJSON(w, result)
}
func (api *StreamingAPI) dashboardDocumentAction(w http.ResponseWriter, r *http.Request, target dashboardTarget, action, p, theme, width, shortURL, artifactID, appID string) {
	claims := GetUserFromContext(r.Context())
	switch action {
	case "get":
		client := api.reportPreviewWorkspaceClient(r.Context(), claims, target.Root)
		data, err := client.DownloadFile(r.Context(), target.Root+"/"+p)
		if err != nil {
			dashboardError(w, err)
			return
		}
		externalJSON(w, map[string]any{"dashboard_id": p, "document_path": p, "revision": wf.Revision(data), "managed": false, "files": map[string]string{"index.html": string(data)}})
	case "validate":
		out, err := api.dashboardValidation(r.Context(), claims, target, p)
		if err != nil {
			dashboardError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(out))
	case "preview":
		out, err := api.runReportPreview(r.Context(), "dashboard-"+claims.UserID, claims.UserID, target.Root, map[string]interface{}{"document_path": p, "theme": theme, "width": width})
		if err != nil {
			dashboardError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(out))
	case "link":
		resolved, err := api.resolveDashboardDocument(r, target.Root, p)
		if err != nil {
			dashboardError(w, err)
			return
		}
		if _, err = api.reportPreviewWorkspaceClient(r.Context(), claims, target.Root).DownloadFile(r.Context(), target.Root+"/"+resolved); err != nil {
			externalError(w, 404, "not_found", "dashboard document unavailable")
			return
		}
		base := publicBaseURL()
		if base == "" {
			externalError(w, 503, "public_url_missing", "PUBLIC_URL must be configured")
			return
		}
		url := sharedAssetPublicURLForUser(base, "report", target.Root, "")
		parsed, err := parseDashboardURL(url, p)
		if err != nil {
			dashboardError(w, err)
			return
		}
		out := map[string]any{"url": parsed, "document_path": p, "workspace": target.Root, "authentication": "Recipients must sign in and have current project access. This URL grants no access."}
		if shortURL != "" {
			out["long_url"], out["url"] = parsed, shortURL
		}
		addShareabilityMetadata(out, base)
		api.addTeamPageURL(r.Context(), claims, target, artifactID, shortURL, out)
		addAppOnlineURL(target, appID, out)
		externalJSON(w, out)
	}
}

// dashboardFailureReason is a refusal's first two lines: a compile error names the problem there and quotes the page after.
func dashboardFailureReason(err error) string {
	lines := strings.SplitN(err.Error(), "\n", 3)
	reason := []rune(strings.Join(lines[:min(len(lines), 2)], " "))
	return string(reason[:min(len(reason), 300)])
}

func dashboardFileGuard(claims *UserClaims) *wf.FolderGuard {
	if claims != nil && claims.AccessToken != nil {
		return claims.AccessToken.FileGuard
	}
	return nil
}

func activeDashboardPreviewConnection(ctx context.Context, id string) (accesstokens.Token, error) {
	if strings.HasPrefix(id, "oauth-") {
		grant, err := mcpOAuthFamilyActive(ctx, strings.TrimPrefix(id, "oauth-"))
		return mcpOAuthTokenForGrant(grant), err
	}
	store, err := openAccessTokens()
	if err != nil {
		return accesstokens.Token{}, err
	}
	defer store.Close()
	return store.Active(ctx, id, time.Now())
}

// Code-only connections historically have no Crew audience field. Explicit
// machine Crew allowlists still cap every project they address.
func workspaceDashboardTokenAllows(claims *UserClaims, profileID, id string) bool {
	if claims == nil || claims.AccessToken == nil {
		return claims != nil
	}
	t := claims.AccessToken
	if t.ProjectKind != "" {
		return t.ProjectKind == profileID && t.AllowsCrew(id) && t.Allows("crews:read")
	}
	if profileID == crewProfileID {
		return userAllowedProduct(claims, crewProfileID) && (t.Allows("crews:read") || t.Allows("crews:run") || t.Allows("crews:write")) && (len(t.CrewIDs) == 0 || t.AllowsCrew(id))
	}
	return t.AllowsCrew(id)
}
