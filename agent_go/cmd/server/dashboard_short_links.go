package server

import (
	"log"
	"net/http"
	"strings"

	"github.com/gorilla/mux"
)

// Short dashboard links (/d/<code>): the code names one registered dashboard
// resource, nothing more. Opening it needs a signed-in person who can already
// open that dashboard, so a code grants no access and an unknown code and a
// dashboard you cannot see answer the same way. The page stays at /d/<code> in
// the address bar (no redirect): that address is the share link.
func (api *StreamingAPI) registerDashboardShortLinkRoutes(router *mux.Router) {
	router.HandleFunc("/dashboards/artifact-share", api.receiveArtifactGrant).Methods(http.MethodPost)
	router.HandleFunc("/dashboards/by-code/{code}", api.handleDashboardByCode).Methods(http.MethodGet)
	router.HandleFunc("/dashboards/by-code/{code}/team", api.handleDashboardByCodeTeam).Methods(http.MethodGet, http.MethodPost)
	router.HandleFunc("/dashboards/by-code/{code}/comments", api.handleDashboardByCodeComments).Methods(http.MethodGet, http.MethodPost)
}

func validDashboardShortCode(code string) bool {
	if len(code) != 10 {
		return false
	}
	for _, c := range code {
		if !strings.ContainsRune(dashboardShortCodeAlphabet, c) {
			return false
		}
	}
	return true
}

func (api *StreamingAPI) handleDashboardByCode(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	claims := GetUserFromContext(r.Context())
	code := strings.TrimSpace(mux.Vars(r)["code"])
	if artifactShareCode.MatchString(code) {
		serveArtifactGrant(w, r, code, false, false)
		return
	}
	if claims == nil || claims.UserID == "" {
		log.Printf("[DASHBOARD_LINK] event=refused code=%q reason=signed_out", code)
		externalError(w, 401, "authentication_required", "sign in to open this dashboard")
		return
	}
	if !validDashboardShortCode(code) {
		log.Printf("[DASHBOARD_LINK] event=refused code=%q user=%s reason=malformed_code", code, claims.UserID)
		externalError(w, 404, "not_found", "dashboard unavailable")
		return
	}
	dashboardQuestionRegistryMu.Lock()
	var registry dashboardQuestionRegistry
	err := readDashboardQuestionJSON(r.Context(), dashboardQuestionRegistryPath, &registry)
	dashboardQuestionRegistryMu.Unlock()
	if err != nil {
		log.Printf("[DASHBOARD_LINK] event=refused code=%s user=%s reason=registry_unreadable err=%v", code, claims.UserID, err)
		dashboardError(w, err)
		return
	}
	for _, resource := range registry.Resources {
		if resource.Code != code {
			continue
		}
		if resource.Removed {
			log.Printf("[DASHBOARD_LINK] event=refused code=%s user=%s resource=%s reason=removed", code, claims.UserID, resource.ID)
			externalError(w, http.StatusGone, "dashboard_removed", dashboardRemovedMessage)
			return
		}
		resolved, err := api.resolveDashboardQuestionResource(r.Context(), claims, resource, "")
		if err != nil || !resolved.Capability.CanView {
			if api.answerTeamArtifactByCode(w, r, claims, code) {
				return
			}
			log.Printf("[DASHBOARD_LINK] event=refused code=%s user=%s resource=%s reason=no_access err=%v", code, claims.UserID, resource.ID, err)
			externalError(w, 404, "not_found", "dashboard unavailable")
			return
		}
		if isDirectTunnelRequest(r) && !directRemote.AllowsProject(resolved.Target.ID) {
			writeDirectTunnelProjectForbidden(w, r, resolved.Target.ID)
			return
		}
		log.Printf("[DASHBOARD_LINK] event=opened code=%s user=%s resource=%s project=%s product=%s dashboard=%s", code, claims.UserID, resource.ID, resolved.Target.ID, resolved.Target.Kind, resource.Dashboard)
		externalJSON(w, map[string]any{
			"resource_id": resource.ID, "project_id": resolved.Target.ID, "product": resolved.Target.Kind,
			"root": resource.Root, "document_path": "db/reports/managed/" + resource.Dashboard + "/index.html", "title": resolved.Document.Title,
		})
		return
	}
	if macProject := strings.TrimSpace(r.URL.Query().Get("mac_project")); macProject != "" {
		if api.routeCrewMacDashboardByCode(w, r, code, macProject) {
			return
		}
	}
	// A teammate's page: its copy in a Team this person is in, so it opens with the maker's computer off.
	if api.answerTeamArtifactByCode(w, r, claims, code) {
		return
	}
	log.Printf("[DASHBOARD_LINK] event=refused code=%s user=%s reason=unknown_code", code, claims.UserID)
	externalError(w, 404, "not_found", "dashboard unavailable")
}
