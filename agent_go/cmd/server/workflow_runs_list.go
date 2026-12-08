package server

import (
	"encoding/json"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	workflowRunsPageDefault = 25
	workflowRunsPageMax     = 200
)

// workflowRunsSummary is the Runs card's header line, counted by the server
// over every run of the workflow, not only the page shown (#6485).
type workflowRunsSummary struct {
	WeekRuns   int `json:"week_runs"`
	WeekFailed int `json:"week_failed"`
	Running    int `json:"running"`
	Failed     int `json:"failed"`
	Total      int `json:"total"`
}

type workflowRunsResponse struct {
	Folders []RunFolderInfo     `json:"folders"`
	Matched int                 `json:"matched"` // runs matching the filter, of which Folders is one page
	Summary workflowRunsSummary `json:"summary"`
	Tasks   []string            `json:"tasks"` // input presets the runs used, for the task filter
}

// handleListWorkflowRuns is the Runs page's list (#6485): newest first, one
// page at a time (limit, offset), filtered by status=failed|running and by
// task (input_preset). Read access is checked by requireWorkflowReadAccess.
func (api *StreamingAPI) handleListWorkflowRuns(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusOK)
		return
	}
	query := r.URL.Query()
	workspacePath := strings.TrimSpace(query.Get("workspace_path"))
	if workspacePath == "" {
		http.Error(w, "workspace_path parameter is required", http.StatusBadRequest)
		return
	}
	limit, _ := strconv.Atoi(query.Get("limit"))
	if limit <= 0 {
		limit = workflowRunsPageDefault
	}
	if limit > workflowRunsPageMax {
		limit = workflowRunsPageMax
	}
	offset, _ := strconv.Atoi(query.Get("offset"))
	if offset < 0 {
		offset = 0
	}
	status, task := query.Get("status"), query.Get("task")
	if status != "" && status != "failed" && status != "running" {
		http.Error(w, "Choose status failed or running, or leave it out for every run", http.StatusBadRequest)
		return
	}
	all, err := api.listRunFolderInfos(r.Context(), workspacePath, "")
	if err != nil {
		log.Printf("[WORKFLOW_RUNS] event=list_failed workflow=%s reason=%q", workspacePath, err.Error())
		http.Error(w, "Couldn't load this workflow's runs. Try again.", http.StatusServiceUnavailable)
		return
	}
	response := filterWorkflowRuns(all, status, task, limit, offset, time.Now())
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(response)
}

// filterWorkflowRuns counts the summary over every run, then filters and pages
// the newest-first list.
func filterWorkflowRuns(all []RunFolderInfo, status, task string, limit, offset int, now time.Time) workflowRunsResponse {
	weekAgo := now.Add(-7 * 24 * time.Hour)
	response := workflowRunsResponse{Folders: []RunFolderInfo{}, Tasks: []string{}}
	tasks := map[string]bool{}
	matched := []RunFolderInfo{}
	for _, folder := range all {
		meta := folder.Metadata
		runStatus, preset := "", ""
		var started time.Time
		if meta != nil {
			runStatus, preset, started = meta.Status, meta.InputPreset, meta.StartedAt
			if started.IsZero() {
				started = meta.CreatedAt
			}
		}
		response.Summary.Total++
		switch runStatus {
		case "running":
			response.Summary.Running++
		case "failed":
			response.Summary.Failed++
		}
		if !started.IsZero() && started.After(weekAgo) {
			response.Summary.WeekRuns++
			if runStatus == "failed" {
				response.Summary.WeekFailed++
			}
		}
		if preset != "" {
			tasks[preset] = true
		}
		if (status == "" || status == runStatus) && (task == "" || task == preset) {
			matched = append(matched, folder)
		}
	}
	for name := range tasks {
		response.Tasks = append(response.Tasks, name)
	}
	sort.Strings(response.Tasks)
	response.Matched = len(matched)
	if offset < len(matched) {
		end := offset + limit
		if end > len(matched) {
			end = len(matched)
		}
		response.Folders = matched[offset:end]
	}
	return response
}
