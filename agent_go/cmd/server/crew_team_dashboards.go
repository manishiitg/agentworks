package server

import (
	"encoding/json"
	"log"
	"net/http"
)

// The Crew's dashboards, artifacts and motion (owner, 6 Nov): everyone in the Team sees all of them, with
// nothing to set. The Dashboards tab (crew_dashboards_tab.go) is the one reader; it is read when the tab opens, not in
// /tab, which every screen re-reads on each panel notice.

type crewTeamDashboard struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Path     string `json:"path"`
	Artifact bool   `json:"artifact,omitempty"`
	Motion   bool   `json:"motion,omitempty"`
	// Description and Icon are the page's own (#8954); Icon is an emoji or a data:image URL.
	Description string `json:"description,omitempty"`
	Icon        string `json:"icon,omitempty"`
	// UpdatedAt is when the page last changed (Unix seconds), from the dashboard list.
	UpdatedAt int64 `json:"updated_at,omitempty"`
}

// fetchCrewTeamDashboardRows lists the Crew's dashboards, artifacts and motion for the Dashboards tab: one
// read, one set of rows. A page's public link is Share's "Anyone with the link" (#6416).
func (api *StreamingAPI) fetchCrewTeamDashboardRows(r *http.Request, t crewTeam, root string, skipArtifacts bool) ([]crewTeamDashboard, int, string, string) {
	rows := []crewTeamDashboard{}
	for offset := 0; root != ""; {
		var page struct {
			// The list sends discovery rows (dashboard_id, document_path), not the store's Dashboard.
			Dashboards []struct {
				ID           string `json:"dashboard_id"`
				Title        string `json:"title"`
				DocumentPath string `json:"document_path"`
				Artifact     bool   `json:"artifact"`
				Motion       bool   `json:"motion"`
				Description  string `json:"description"`
				Icon         string `json:"icon"`
				Managed      bool   `json:"managed"`
				UpdatedAt    int64  `json:"updated_at"`
			} `json:"dashboards"`
			HasMore bool `json:"has_more"`
		}
		status, raw := scheduleHandler(r, api.handleDashboards, http.MethodPost, "/api/dashboards", nil, nil, map[string]any{"workspace": root, "action": "list", "skip_question_resources": true, "skip_artifacts": skipArtifacts, "limit": 100, "offset": offset})
		if status < 200 || status >= 300 {
			var failure struct {
				Error struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			_ = json.Unmarshal(raw, &failure)
			log.Printf("[CREW_DASHBOARDS] project=%s action=list status=%d code=%q reason=%q", t.ProjectID, status, failure.Error.Code, failure.Error.Message)
			return nil, http.StatusConflict, "dashboards_unavailable", "This project's dashboards can't be read right now."
		}
		if err := r.Context().Err(); err != nil {
			return nil, 0, "canceled", ""
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			log.Printf("[CREW_DASHBOARDS] project=%s action=list status=%d reason=%q", t.ProjectID, status, err)
			return nil, http.StatusConflict, "dashboards_unavailable", "This project's dashboards can't be read right now."
		}

		for _, d := range page.Dashboards {
			row := crewTeamDashboard{ID: d.ID, Title: d.Title, Path: d.DocumentPath, Artifact: d.Artifact, Motion: d.Motion, Description: d.Description, Icon: d.Icon, UpdatedAt: d.UpdatedAt}
			rows = append(rows, row)
		}
		if !page.HasMore || len(page.Dashboards) == 0 {
			break
		}
		offset += len(page.Dashboards)
	}
	return rows, 0, "", ""
}

// handleCrewTeamDashboardAction is POST /crew-teams/{project}/dashboards/action: the Artifacts page's buttons for one
// page (link, delete, undelete, the Team copy), through the Team's own route so the Mac app reaches a server
// Crew's. The dashboard tool decides who may do each, the same as from chat or MCP.
func (api *StreamingAPI) handleCrewTeamDashboardAction(w http.ResponseWriter, r *http.Request) {
	t, claims, ok := crewTeamForTab(w, r, false)
	if !ok || refuseCrewOwnerOnline(w, r, t.ProjectID, claims.UserID) {
		return
	}
	var args struct {
		DashboardID string `json:"dashboard_id"`
		Action      string `json:"action"`
		Mode        string `json:"mode"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&args) != nil {
		externalError(w, 400, "invalid_arguments", "invalid dashboard request")
		return
	}
	body := map[string]any{"workspace": crewProjectRootByID(t.ProjectID), "dashboard_id": args.DashboardID}
	switch args.Action {
	case "link", "delete", "undelete":
		body["action"] = args.Action
	case dashboardTeamAction:
		body["action"], body["mode"] = dashboardTeamAction, args.Mode
	case "team_open":
		// A Team copy is a file in the Team's shared folder; anyone who sees this project's Artifacts page may open it.
		roots, found, err := crewStorageRoots(crewProjectRootByID(t.ProjectID))
		if err != nil || !found {
			externalError(w, 409, "project_unavailable", "This project's files can't be reached right now.")
			return
		}
		page, err := crewTeamArtifactPage(dashboardTeamRoots{ID: roots.ID, Files: roots.Files}, args.DashboardID+".html")
		if err != nil {
			dashboardError(w, err)
			return
		}
		var mark crewTeamArtifact
		mark.readStamp(page[:min(len(page), 8<<10)])
		externalJSON(w, map[string]any{"html": string(page), "code": mark.Code})
		return
	default:
		externalError(w, 400, "invalid_arguments", "unknown dashboard action")
		return
	}
	status, raw := scheduleHandler(r, api.handleDashboards, http.MethodPost, "/api/dashboards", nil, nil, body)
	log.Printf("[CREW_DASHBOARDS] project=%s action=%s dashboard=%s status=%d", t.ProjectID, args.Action, args.DashboardID, status)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}
