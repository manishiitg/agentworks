package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productschedule"
)

// syncCrewTeamDigestSchedule keeps the Team's Daily digest as one normal schedule in the Team's online project
// (when schedule_mode=online, running while Macs are off), or records Mac ownership (when schedule_mode=mac, pausing
// any previous online schedule so it never runs twice). The server makes, changes and pauses the online schedule from
// the digest setting; the Mac backend keeps its local project schedule in step via syncLocalMacCrewTeamDigestSchedule.
func (api *StreamingAPI) syncCrewTeamDigestSchedule(ctx context.Context, t crewTeam, actor string, prev, next crewTeamDigestConfig) (jobID, online string, err error) {
	refuse := func(reason, text string) (string, string, error) {
		log.Printf("[TEAM_DIGEST] project=%s actor=%s event=schedule_refused reason=%s online=%s mode=%s enabled=%t", t.ProjectID, actor, reason, online, next.ScheduleMode, next.Enabled)
		return "", "", fmt.Errorf("%s", text)
	}
	if strings.EqualFold(strings.TrimSpace(next.ScheduleMode), "mac") {
		// Switching from an online-project schedule to a Mac schedule pauses the old online job so it never double-runs.
		if api.projectActions != nil && prev.RunnerProject != "" && prev.ScheduleJobID != "" {
			if _, prevProj, _, ok := parseProjectScheduleJobID(prev.ScheduleJobID); ok && prevProj == prev.RunnerProject {
				if owner := ownerOfCrewProjectID(prevProj); owner != "" {
					if _, uerr := api.projectActions.UpdateProjectSchedule(ctx, owner, prev.ScheduleJobID, func(s *productschedule.Schedule) {
						s.Enabled = false
					}); uerr != nil && !strings.Contains(strings.ToLower(uerr.Error()), "not found") {
						return refuse("pause_online_failed", fmt.Sprintf("Could not pause the old online digest schedule: %s", uerr.Error()))
					}
				}
			}
		}
		log.Printf("[TEAM_DIGEST] project=%s actor=%s event=schedule_synced action=mac mode=mac enabled=%t cron=%q tz=%q", t.ProjectID, actor, next.Enabled, next.CronExpression, next.Timezone)
		return "", "", nil
	}
	if len(t.Projects) > 0 {
		online = strings.TrimSpace(t.Projects[0].ProjectID)
	}
	if online == "" {
		if !next.Enabled {
			return "", "", nil
		}
		return refuse("no_online_project", "This Team has no online project yet. Choose This Mac to schedule it on your laptop, or add an online project to run 24/7; Run now works any time.")
	}
	if api.projectActions == nil {
		return refuse("no_scheduler", "Schedules are not available on this server.")
	}
	owner := ownerOfCrewProjectID(online)
	if owner == "" {
		return refuse("online_owner_unknown", "The Team's online project could not be found. Check that it still exists.")
	}
	if next.Enabled && !crewTeamReachOpen(t, owner) {
		return refuse("online_owner_not_in_team", fmt.Sprintf("The online project's owner (%s) must be in this Team for the digest to run there. Add them to the Team first.", shareOwnerLabel(owner)))
	}
	message := crewTeamDigestSchedulePrompt(t.Name, t.ProjectID)
	apply := func(s *productschedule.Schedule) {
		s.Name, s.Messages, s.CronExpression, s.CadenceHours, s.RunAt = crewTeamDigestScheduleName, []string{message}, next.CronExpression, 0, ""
		s.Timezone, s.Enabled = next.Timezone, next.Enabled
	}
	action := "update"
	existingJobID := ""
	if _, project, _, ok := parseProjectScheduleJobID(prev.ScheduleJobID); ok && project == online {
		existingJobID = prev.ScheduleJobID
	} else {
		// Reuse any previously paused online digest schedule when switching back from Mac (#6020).
		if jobs, jerr := api.projectActions.JobsForUserProject(ctx, owner, online); jerr == nil {
			for _, job := range jobs {
				if crewTeamDigestScheduleOf(job.Schedule, t.ProjectID) {
					existingJobID = projectScheduleJobID(job.Profile.ID, job.ProjectID, job.Schedule.ID)
					break
				}
			}
		}
	}
	if existingJobID != "" {
		if job, uerr := api.projectActions.UpdateProjectSchedule(ctx, owner, existingJobID, apply); uerr == nil {
			jobID = projectScheduleJobID(job.Profile.ID, job.ProjectID, job.Schedule.ID)
		}
	}
	if jobID == "" && next.Enabled {
		action = "create"
		schedule := productschedule.Schedule{Isolated: true}
		apply(&schedule)
		job, cerr := api.projectActions.CreateProjectSchedule(ctx, owner, crewProfileID, online, schedule)
		if cerr != nil {
			log.Printf("[TEAM_DIGEST] project=%s actor=%s event=schedule_refused reason=create_failed online=%s error=%q", t.ProjectID, actor, online, cerr.Error())
			return "", "", fmt.Errorf("Could not make the digest schedule in the online project: %s", cerr.Error())
		}
		jobID = projectScheduleJobID(job.Profile.ID, job.ProjectID, job.Schedule.ID)
	}
	log.Printf("[TEAM_DIGEST] project=%s actor=%s event=schedule_synced action=%s mode=online online=%s owner=%s job=%s enabled=%t cron=%q tz=%q", t.ProjectID, actor, action, online, owner, jobID, next.Enabled, next.CronExpression, next.Timezone)
	return jobID, online, nil
}

// crewTeamDigestScheduleOf says whether s is the Daily digest schedule for the Team teamProject. It matches the
// origin marker the digest prompt carries (project="<teamProject>" with digest_op="run"), never the name alone, so a
// person's own schedule that happens to be called "Daily team digest" is never taken over (review of ec2c32943a).
func crewTeamDigestScheduleOf(s productschedule.Schedule, teamProject string) bool {
	if strings.TrimSpace(teamProject) == "" {
		return false
	}
	marker := fmt.Sprintf("project=\"%s\"", teamProject)
	for _, m := range s.Messages {
		if strings.Contains(m, marker) && strings.Contains(m, "digest_op=\"run\"") {
			return true
		}
	}
	return false
}

// syncLocalMacCrewTeamDigestSchedule keeps one normal local schedule ("Daily team digest") in this Mac project in
// step with the Team's saved digest config. When schedule_mode=mac and enabled=true it creates or updates the local
// schedule; when paused or switched to online it disables any existing local digest schedule so it never runs twice.
func (api *StreamingAPI) syncLocalMacCrewTeamDigestSchedule(ctx context.Context, userID, localProject, teamProject, teamName string, cfg crewTeamDigestConfig) (string, error) {
	if !IsLocalMode() || api == nil || api.projectActions == nil {
		return "", nil
	}
	wantEnabled := cfg.Enabled && strings.EqualFold(strings.TrimSpace(cfg.ScheduleMode), "mac")
	jobs, _ := api.projectActions.JobsForUserProject(ctx, userID, localProject)
	var existingID string
	for _, job := range jobs {
		if crewTeamDigestScheduleOf(job.Schedule, teamProject) {
			existingID = projectScheduleJobID(job.Profile.ID, job.ProjectID, job.Schedule.ID)
			break
		}
	}
	if !wantEnabled && existingID == "" {
		return "", nil
	}
	// The prompt names the Team; callers that only know the Team's project ID pass "" (review of 154a7bda4c).
	if teamName = strings.TrimSpace(teamName); teamName == "" || teamName == teamProject || teamName == localProject {
		teamName = firstNonEmptyTrimmed(crewProjectDisplayName(ctx, localProject), teamName)
	}
	message := crewTeamDigestSchedulePrompt(teamName, teamProject)
	apply := func(s *productschedule.Schedule) {
		s.Name, s.Messages, s.CronExpression, s.CadenceHours, s.RunAt = crewTeamDigestScheduleName, []string{message}, cfg.CronExpression, 0, ""
		s.Timezone, s.Enabled = cfg.Timezone, wantEnabled
	}
	if existingID != "" {
		job, err := api.projectActions.UpdateProjectSchedule(ctx, userID, existingID, apply)
		if err != nil {
			log.Printf("[TEAM_DIGEST] project=%s local_project=%s event=mac_schedule_failed action=update error=%q", teamProject, localProject, err.Error())
			return "", fmt.Errorf("Saved on Team, but could not update this Mac's local digest schedule: %s", err.Error())
		}
		id := projectScheduleJobID(job.Profile.ID, job.ProjectID, job.Schedule.ID)
		log.Printf("[TEAM_DIGEST] project=%s local_project=%s event=mac_schedule_synced action=update job=%s enabled=%t cron=%q tz=%q", teamProject, localProject, id, wantEnabled, cfg.CronExpression, cfg.Timezone)
		return id, nil
	}
	schedule := productschedule.Schedule{Isolated: true}
	apply(&schedule)
	job, err := api.projectActions.CreateProjectSchedule(ctx, userID, crewProfileID, localProject, schedule)
	if err != nil {
		log.Printf("[TEAM_DIGEST] project=%s local_project=%s event=mac_schedule_failed action=create error=%q", teamProject, localProject, err.Error())
		return "", fmt.Errorf("Saved on Team, but could not create this Mac's local digest schedule: %s", err.Error())
	}
	id := projectScheduleJobID(job.Profile.ID, job.ProjectID, job.Schedule.ID)
	log.Printf("[TEAM_DIGEST] project=%s local_project=%s event=mac_schedule_synced action=create job=%s enabled=%t cron=%q tz=%q", teamProject, localProject, id, wantEnabled, cfg.CronExpression, cfg.Timezone)
	return id, nil
}

// PUT /api/crew-teams/{project}/mac-digest-schedule (Mac app local mode only):
// updates the paired Team's digest config on the remote server and keeps this Mac project's local schedule in step.
func (api *StreamingAPI) handleCrewTeamMacDigestSchedule(w http.ResponseWriter, r *http.Request) {
	if !IsLocalMode() {
		log.Printf("[TEAM_DIGEST] event=mac_schedule_refused reason=not_local_mode")
		externalError(w, http.StatusNotFound, "not_local_mode", "Mac digest scheduling is only available in the Mac app.")
		return
	}
	claims := GetUserFromContext(r.Context())
	localProject := strings.TrimSpace(mux.Vars(r)["project"])
	if !crewTeamClaims(claims, localProject, true) {
		log.Printf("[TEAM_DIGEST] local_project=%s event=mac_schedule_refused reason=team_forbidden", localProject)
		externalError(w, http.StatusForbidden, "team_forbidden", "Open this project from your own AgentWorks account.")
		return
	}
	raw, rerr := io.ReadAll(io.LimitReader(r.Body, 16<<10))
	if rerr != nil || len(strings.TrimSpace(string(raw))) == 0 {
		log.Printf("[TEAM_DIGEST] local_project=%s event=mac_schedule_refused reason=invalid_config", localProject)
		externalError(w, http.StatusBadRequest, "invalid_config", "Invalid Daily digest settings.")
		return
	}
	localClaims, binding, connection, err := api.desktopCrewChatBinding(r.Context(), localProject)
	if err != nil {
		log.Printf("[TEAM_DIGEST] local_project=%s event=mac_schedule_refused reason=team_unavailable error=%q", localProject, err.Error())
		externalError(w, http.StatusConflict, "team_unavailable", err.Error())
		return
	}
	var meta struct {
		TeamName string `json:"team_name,omitempty"`
	}
	_ = json.Unmarshal(raw, &meta)
	var saved crewTeamDigestConfig
	if err = crewTeamRemoteJSON(r.Context(), localClaims.UserID, connection, http.MethodPut, "/api/crew-teams/"+url.PathEscape(binding.PeerProjectID)+"/digest/config", json.RawMessage(raw), &saved); err != nil {
		log.Printf("[TEAM_DIGEST] local_project=%s project=%s event=mac_schedule_refused reason=remote_save_failed error=%q", localProject, binding.PeerProjectID, err.Error())
		externalError(w, http.StatusConflict, "digest_schedule", err.Error())
		return
	}
	teamName := strings.TrimSpace(meta.TeamName)
	if _, serr := api.syncLocalMacCrewTeamDigestSchedule(r.Context(), localClaims.UserID, localProject, binding.PeerProjectID, teamName, saved); serr != nil {
		log.Printf("[TEAM_DIGEST] local_project=%s project=%s event=mac_schedule_refused reason=local_sync_failed error=%q", localProject, binding.PeerProjectID, serr.Error())
		externalError(w, http.StatusConflict, "digest_schedule", serr.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	externalJSON(w, saved)
}
