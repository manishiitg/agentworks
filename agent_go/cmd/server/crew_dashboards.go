package server

import (
	"context"
	"errors"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"

	"github.com/manishiitg/coding-agent-loop/workspace/dashboards"
	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
)

// Dashboard discovery reads admitted workflow bindings, never tracking tables.
func (api *StreamingAPI) handleCrewDashboards(w http.ResponseWriter, r *http.Request) {
	if api.projectActions == nil || api.projectActions.registry == nil {
		http.Error(w, "Project services are unavailable", 503)
		return
	}
	caller := GetUserIDFromContext(r.Context())
	claims := GetUserFromContext(r.Context())
	if caller == "" || claims == nil || userAccessForClaims(claims).Disabled {
		http.Error(w, "Sign in to open this project.", 401)
		return
	}
	profile, err := api.projectActions.registry.Resolve("work", 0, caller)
	if err != nil {
		http.Error(w, "Project is unavailable", 404)
		return
	}
	project, err := resolveCrewProjectBinding(r.Context(), caller, profile, r.URL.Query().Get("crew_id"), "")
	if err != nil {
		http.Error(w, "This project is unavailable. Open a project shared with you.", 403)
		return
	}
	root := project.Binding.WorkspacePath
	if isExternalCrewDirectCall(r.Context()) && !api.externalCrewReferenceAllowed(r.Context(), claims, root, r.Method != http.MethodGet) {
		http.Error(w, "This project is outside the connection's access.", 403)
		return
	}

	records, err := readCrewExecutables()
	if err != nil {
		log.Printf("[CREW_DASHBOARDS] project=%s list failed: %v", root, err)
		http.Error(w, "Could not load dashboards.", 500)
		return
	}
	type dashboard struct {
		WorkspacePath string `json:"workspace_path"`
		Name          string `json:"name"`
	}
	scriptRoots := make([]string, 0, len(records))
	for _, binding := range records {
		if binding.CrewRoot == root && binding.Kind == "script" {
			scriptRoots = append(scriptRoots, binding.Root)
		}
	}

	var (
		parentReport bool
		parentErr    error
		results      = make([]*dashboard, len(scriptRoots))
		errs         = make([]error, len(scriptRoots))
		wg           sync.WaitGroup
		sem          = make(chan struct{}, 6)
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		parentReport, parentErr = crewDashboardExists(r.Context(), root)
	}()
	for i, scriptRoot := range scriptRoots {
		wg.Add(1)
		go func(idx int, bRoot string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			exists, err := crewDashboardExists(r.Context(), bRoot)
			if err != nil {
				errs[idx] = err
				return
			}
			if !exists {
				return
			}
			manifest, found, err := ReadWorkflowManifest(r.Context(), bRoot)
			// A saved output can outlive its script. Skip only that binding,
			// not storage errors or identity mismatches.
			if errors.Is(err, errCrewScriptMissing) {
				logOnChange("dashboard_script_missing|"+root+"|"+caller+"|"+bRoot, "[CREW_DASHBOARDS] event=list_skip project=%s viewer=%s workflow=%s reason=script_missing", root, caller, bRoot)
				return
			}
			if err != nil {
				errs[idx] = err
				return
			}
			if !found {
				return
			}
			name := strings.TrimSpace(manifest.Label)
			if name == "" {
				name = "Workflow dashboard"
			}
			results[idx] = &dashboard{bRoot, name}
		}(i, scriptRoot)
	}
	wg.Wait()
	if parentErr != nil {
		log.Printf("[CREW_DASHBOARDS] project=%s list failed: %v", root, parentErr)
		http.Error(w, "Could not load dashboards.", 500)
		return
	}
	dashboards := []dashboard{}
	for i, res := range results {
		if errs[i] != nil {
			log.Printf("[CREW_DASHBOARDS] project=%s list failed: %v", root, errs[i])
			http.Error(w, "Could not load dashboards.", 500)
			return
		}
		if res != nil {
			dashboards = append(dashboards, *res)
		}
	}
	sort.Slice(dashboards, func(i, j int) bool {
		if dashboards[i].Name == dashboards[j].Name {
			return dashboards[i].WorkspacePath < dashboards[j].WorkspacePath
		}
		return dashboards[i].Name < dashboards[j].Name
	})
	defaultDashboard := ""
	if parentReport {
		defaultDashboard = root
	}
	if !parentReport && len(dashboards) > 0 {
		defaultDashboard = dashboards[0].WorkspacePath
	}
	writeAIJSON(w, map[string]any{"dashboards": dashboards, "default_dashboard_workspace": defaultDashboard})
}

// Only current managed dashboards count as a Crew entry point. Retained HTML
// and revision files after deletion do not keep a removed dashboard alive.
func crewDashboardExists(ctx context.Context, root string) (bool, error) {
	listed, err := dashboardWorkspaceRequest(ctx, dashboards.Request{Root: root, Action: "has_any"})
	if wf.StatusCode(err) == http.StatusNotFound {
		// A workflow that has not run yet has no storage folder, so it has no
		// dashboards. It must not break the whole project's dashboard list.
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return listed.HasAny, nil
}

func crewHasDashboardEntry(ctx context.Context, root string) (bool, error) {
	if found, err := crewDashboardExists(ctx, root); err != nil || found {
		return found, err
	}
	records, err := readCrewExecutables()
	if err != nil {
		return false, err
	}
	for _, binding := range records {
		if binding.CrewRoot == root && binding.Kind == "script" {
			if found, err := crewDashboardExists(ctx, binding.Root); err != nil || found {
				return found, err
			}
		}
	}
	return false, nil
}
