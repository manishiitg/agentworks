package server

import (
	"github.com/gorilla/mux"
	"net/http"

	"github.com/manishiitg/coding-agent-loop/workspace/dashboards"
)

// A published dashboard's identity and what the person may do on it (view, press
// function buttons). Dashboards have no chat (#6414).
func (api *StreamingAPI) registerDashboardQuestionRoutes(router *mux.Router) {
	router.HandleFunc("/dashboards/{dashboard}", api.handleDashboardQuestionView).Methods(http.MethodGet)
	router.HandleFunc("/dashboards/{dashboard}/comments", api.handleDashboardComments).Methods(http.MethodGet, http.MethodPost)
	router.HandleFunc("/dashboards/{dashboard}/image", api.handleDashboardImage).Methods(http.MethodGet)
	router.HandleFunc("/dashboards/{dashboard}/videos", api.handleDashboardVideos).Methods(http.MethodGet)
	router.HandleFunc("/dashboards/{dashboard}/videos/{export}/{file}", api.handleDashboardVideoFile).Methods(http.MethodGet)
}

func (api *StreamingAPI) dashboardQuestionRequest(w http.ResponseWriter, r *http.Request, revision string) (resolvedDashboardQuestion, bool) {
	w.Header().Set("Cache-Control", "no-store")
	claims := GetUserFromContext(r.Context())
	if claims == nil || claims.UserID == "" {
		externalError(w, 401, "authentication_required", "sign in to open this dashboard")
		return resolvedDashboardQuestion{}, false
	}
	out, err := api.resolveDashboardQuestion(r.Context(), claims, mux.Vars(r)["dashboard"], revision)
	if err != nil {
		dashboardError(w, err)
		return out, false
	}
	if !out.Capability.CanView {
		externalError(w, 403, out.Capability.Reason, "this dashboard is unavailable to you")
		return out, false
	}
	return out, true
}

func (api *StreamingAPI) handleDashboardQuestionView(w http.ResponseWriter, r *http.Request) {
	resolved, ok := api.dashboardQuestionRequest(w, r, "")
	if !ok {
		return
	}
	view := map[string]any{"resource_id": resolved.Resource.ID, "project_id": resolved.Target.ID, "product": resolved.Target.Kind, "dashboard": resolved.Document, "capability": resolved.Capability}
	document := dashboards.Document(resolved.Resource.Dashboard, "")
	page, automatic, err := api.liveDefaultDashboard(r.Context(), GetUserFromContext(r.Context()), resolved.Target.Root, document, []byte(resolved.Snapshot.Files["index.html"]))
	if err != nil {
		dashboardError(w, err)
		return
	}
	if automatic {
		// Authored pages stay pinned to their publication. Only this server-owned
		// automatic view may supply current HTML beside its saved base revision.
		view["live_page"] = map[string]string{"document_path": document, "html": string(page)}
	}
	externalJSON(w, view)
}
