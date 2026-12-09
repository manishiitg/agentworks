package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/mux"
)

// A motion dashboard's videos (owner, 9 Dec): everyone who can open the dashboard sees and plays its exported videos,
// with the last frame as the picture; only people who build the project start one (export_dashboard_motion).

type dashboardVideo struct {
	ID        string  `json:"export_id"`
	Status    string  `json:"status"`
	By        string  `json:"created_by"`
	ByName    string  `json:"created_by_name"`
	CreatedAt int64   `json:"created_at"`
	Duration  float64 `json:"duration_s,omitempty"`
	Theme     string  `json:"theme,omitempty"`
	Width     int     `json:"width,omitempty"`
	Height    int     `json:"height,omitempty"`
	Revision  string  `json:"revision,omitempty"`
	Error     string  `json:"error,omitempty"`
	// Paths in the project for agents with file access; people use the video routes.
	VideoPath   string `json:"video_path,omitempty"`
	PicturePath string `json:"picture_path,omitempty"`
}

// listDashboardVideos returns this dashboard's finished videos, newest first, and the caller's own running or failed
// ones (so the person who started an export sees it finish). Videos of separate compositions are not a dashboard's.
func listDashboardVideos(ctx context.Context, root, dashboardID, caller string) ([]dashboardVideo, error) {
	store, err := openDashboardMotionStore()
	if err != nil {
		return nil, err
	}
	defer store.Close()
	rows, err := store.db.QueryContext(ctx, `SELECT id,user_id,status,result,error,created_at,runtime_id,composition FROM dashboard_motion_exports WHERE workspace=? ORDER BY created_at DESC LIMIT 200`, root)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	videos := []dashboardVideo{}
	for rows.Next() {
		var v dashboardVideo
		var raw, runtimeID, signature string
		if err := rows.Scan(&v.ID, &v.By, &v.Status, &raw, &v.Error, &v.CreatedAt, &runtimeID, &signature); err != nil {
			return nil, err
		}
		var options dashboardExportOptions
		if encoded, ok := strings.CutPrefix(signature, "dashboard:"); !ok || json.Unmarshal([]byte(encoded), &options) != nil || options.Dashboard != dashboardID {
			continue
		}
		if v.Status == "running" && runtimeID != dashboardMotionRuntimeID {
			v.Status, v.Error = "failed", "The server restarted before this export finished. Start a new export."
		}
		if v.Status != "completed" && v.By != caller {
			continue
		}
		v.Theme, v.Width, v.Height = options.Theme, options.Width, options.Height
		var result struct {
			Duration float64 `json:"duration_s"`
			Width    int     `json:"width"`
			Height   int     `json:"height"`
			Revision string  `json:"revision"`
			Path     string  `json:"path"`
			Picture  string  `json:"final_frame_path"`
		}
		if raw != "" && json.Unmarshal([]byte(raw), &result) == nil {
			v.Duration, v.Revision, v.VideoPath, v.PicturePath = result.Duration, result.Revision, result.Path, result.Picture
			if result.Width > 0 {
				v.Width, v.Height = result.Width, result.Height
			}
		}
		v.ByName = crewPersonShortName(v.By)
		videos = append(videos, v)
	}
	return videos, rows.Err()
}

func (api *StreamingAPI) handleDashboardVideos(w http.ResponseWriter, r *http.Request) {
	resolved, ok := api.dashboardQuestionRequest(w, r, "")
	if !ok {
		return
	}
	claims := GetUserFromContext(r.Context())
	videos, err := listDashboardVideos(r.Context(), resolved.Target.Root, resolved.Resource.Dashboard, claims.UserID)
	if err != nil {
		dashboardError(w, err)
		return
	}
	canExport := dashboardAuthoringAllowed(claims, &resolved.Target)
	logOnChange("dashboard_videos|"+resolved.Resource.ID+"|"+claims.UserID, "[DASHBOARD_VIDEOS] event=listed dashboard=%s project=%s user=%s videos=%d can_export=%t", resolved.Resource.Dashboard, resolved.Target.ID, claims.UserID, len(videos), canExport)
	externalJSON(w, map[string]any{"videos": videos, "can_export": canExport})
}

// handleDashboardVideoFile streams a finished video or its picture to anyone who can open the dashboard.
func (api *StreamingAPI) handleDashboardVideoFile(w http.ResponseWriter, r *http.Request) {
	file := mux.Vars(r)["file"]
	contentType := map[string]string{"animation.mp4": "video/mp4", "final-frame.png": "image/png"}[file]
	if contentType == "" {
		externalError(w, 404, "not_found", "This video file does not exist.")
		return
	}
	resolved, ok := api.dashboardQuestionRequest(w, r, "")
	if !ok {
		return
	}
	claims := GetUserFromContext(r.Context())
	exportID := mux.Vars(r)["export"]
	videos, err := listDashboardVideos(r.Context(), resolved.Target.Root, resolved.Resource.Dashboard, claims.UserID)
	if err != nil {
		dashboardError(w, err)
		return
	}
	found := false
	for _, v := range videos {
		found = found || v.ID == exportID && v.Status == "completed"
	}
	if !found {
		log.Printf("[DASHBOARD_VIDEOS] event=file_refused dashboard=%s user=%s export=%s reason=not_this_dashboards_video", resolved.Resource.Dashboard, claims.UserID, exportID)
		externalError(w, 404, "not_found", "This video is not available on this dashboard.")
		return
	}
	data, err := api.reportPreviewWorkspaceClient(r.Context(), claims, resolved.Target.Root).DownloadFile(r.Context(), resolved.Target.Root+"/db/assets/motion/"+exportID+"/"+file)
	if err != nil {
		dashboardError(w, err)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Disposition", `attachment; filename="`+resolved.Resource.Dashboard+"-"+file+`"`)
	}
	http.ServeContent(w, r, file, time.Time{}, bytes.NewReader(data))
}
