package server

import (
	"net/http"
	"net/url"
)

// A Team link is not permission to use a workflow. Read each linked project's
// regular list as this viewer and return only the fields needed for navigation.
func (api *StreamingAPI) handleTeamSidebarWorkflows(w http.ResponseWriter, r *http.Request) {
	team, claims, ok := crewTeamForTab(w, r, false)
	if !ok {
		return
	}
	type row struct {
		ID        string `json:"id"`
		ProjectID string `json:"projectId"`
		Workspace string `json:"workspacePath"`
		Title     string `json:"title"`
		Space     string `json:"space,omitempty"` // the online project's "team" or "mine" (#7878), for its left-menu mark
	}
	rows := []row{}
	skipped := 0
	for _, link := range team.Projects {
		id := link.ProjectID
		if id == "" || id == team.ProjectID || !crewLivesOnServer(id) {
			skipped++
			continue
		}
		var list struct {
			Items []struct {
				ID        string `json:"id"`
				Workspace string `json:"workspace_path"`
				Manifest  struct {
					Label string `json:"label"`
				} `json:"manifest"`
			} `json:"executables"`
		}
		if err := crewPanelRead(r, api.handleCrewExecutables, "GET", "/api/crew-executables", nil, url.Values{"crew_id": {id}}, nil, &list); err != nil {
			skipped++
			logOnChange("team_workflow_skip|"+team.ProjectID+"|"+id+"|"+claims.UserID, "[CREW_EXECUTABLES] event=team_project_skipped project=%s member=%s viewer=%s reason=list_unavailable", team.ProjectID, id, claims.UserID)
			continue
		}
		space := team.onlineSpaceOf(id)
		for _, v := range list.Items {
			rows = append(rows, row{v.ID, id, v.Workspace, firstNonEmptyTrimmed(v.Manifest.Label, v.ID), space})
		}
	}
	logOnChangeEvery("team_workflows|"+team.ProjectID+"|"+claims.UserID, 0, "[CREW_EXECUTABLES] event=team_projects_listed project=%s viewer=%s projects=%d skipped=%d listed=%d", teamLogID(team.ProjectID), teamLogID(claims.UserID), len(team.Projects), skipped, len(rows))
	w.Header().Set("Cache-Control", "no-store")
	externalJSON(w, rows)
}
