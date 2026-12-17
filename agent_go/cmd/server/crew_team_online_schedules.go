package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productschedule"
)

const teamOnlineSchedulerPausedReason = "All server schedules are currently paused by an admin. Ask an admin to resume them in Schedules, or ask an online agent directly."

// handleCrewTeamOnlineSchedules is GET /api/crew-teams/{project}/online-schedules (#6041).
// It lists schedules belonging to online projects linked to this Team (t.Projects),
// with server-decided run eligibility, running state, and plain refusal reasons.
func (api *StreamingAPI) handleCrewTeamOnlineSchedules(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	project := strings.TrimSpace(mux.Vars(r)["project"])
	viewer := ""
	if claims != nil {
		viewer = claims.UserID
	}
	if !crewTeamClaims(claims, project, false) {
		log.Printf("[TEAM_SCHEDULES] project=%s online_project=- schedule=- viewer=%s event=list_refused reason=account_mismatch", project, viewer)
		externalErrorWithReason(w, http.StatusForbidden, "team_forbidden", "account_mismatch", "Open this Team from your own AgentWorks account.")
		return
	}
	t, err := readCrewTeam(project)
	if err != nil || !crewTeamReachOpen(t, claims.UserID) {
		reason := crewTeamTabRefusalReason(err, ownerOfCrewProjectID(project), t)
		log.Printf("[TEAM_SCHEDULES] project=%s online_project=- schedule=- viewer=%s event=list_refused reason=%s", project, viewer, reason)
		externalErrorWithReason(w, http.StatusForbidden, "team_forbidden", reason, "You are not a member of this Team.")
		return
	}

	cfg, _ := LoadSchedulerConfig(r.Context())
	paused := cfg != nil && cfg.GloballyPaused
	pausedReason := ""
	if paused {
		pausedReason = teamOnlineSchedulerPausedReason
	}

	schedules := []apicontract.TeamOnlineSchedule{}
	if api.projectActions != nil {
		seenProject := map[string]bool{}
		for _, proj := range t.Projects {
			onlineID := strings.TrimSpace(proj.ProjectID)
			if onlineID == "" || seenProject[onlineID] {
				continue
			}
			seenProject[onlineID] = true

			onlineOwner := ownerOfCrewProjectID(onlineID)
			if onlineOwner == "" {
				logOnChange("team_schedules_skip|"+project+"|"+onlineID+"|owner_unknown", "[TEAM_SCHEDULES] project=%s online_project=%s schedule=- viewer=%s event=project_skipped reason=owner_unknown", project, onlineID, viewer)
				continue
			}
			projectName := firstNonEmptyTrimmed(crewTeamProjectName(onlineID), proj.Name, onlineID)

			ownerCtx := context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: onlineOwner, Username: onlineOwner})
			jobs, jerr := api.projectActions.JobsForUserProject(ownerCtx, onlineOwner, onlineID)
			if jerr != nil {
				logOnChange("team_schedules_skip|"+project+"|"+onlineID+"|load_failed", "[TEAM_SCHEDULES] project=%s online_project=%s schedule=- viewer=%s event=project_skipped reason=load_failed", project, onlineID, viewer)
				continue
			}
			hidden, namesOnly := 0, 0
			for _, job := range jobs {
				if job.ProjectID != onlineID || job.WatcherSource != nil || job.Schedule.Condition != nil {
					continue
				}
				// Respect personal RunAs schedules belonging to another teammate.
				runAs := strings.TrimSpace(job.Schedule.RunAs)
				if runAs != "" && runAs != onlineOwner && runAs != claims.UserID {
					continue
				}
				read, listed := crewTeamOnlineScheduleChatShared(t, onlineID, onlineOwner, claims.UserID, job.Schedule)
				if !listed {
					hidden++
					continue
				}
				eff := job.Effective()
				if !read {
					// Listed only: that it exists, not its runs or message.
					namesOnly++
					schedules = append(schedules, apicontract.TeamOnlineSchedule{
						ID:              job.Schedule.ID,
						Name:            firstNonEmptyTrimmed(eff.Name, job.Schedule.ID),
						OnlineProjectID: onlineID,
						OnlineProject:   projectName,
						Cadence:         teamOnlineScheduleCadence(eff),
						Enabled:         eff.Enabled,
						RefusalReason:   "This runs in a chat that isn't paired with you. Ask its person to pair you, or ask the agent.",
					})
					continue
				}
				jobID := job.ID()
				run, running := api.projectActions.Running(job.UserID, jobID)

				runSessionID := job.State.LastSessionID
				if running && run.SessionID != "" {
					runSessionID = run.SessionID
				}
				lastRunAt := firstNonEmptyTrimmed(job.State.LastRunAt, job.State.LastAttemptAt)
				if running && !run.StartedAt.IsZero() {
					lastRunAt = run.StartedAt.UTC().Format(time.RFC3339)
				}

				lastStatus := teamOnlineScheduleStatus(eff.Enabled, paused, running, job.State.LastStatus)
				canRun := true
				refusalReason := ""
				switch {
				case paused:
					canRun = false
					refusalReason = teamOnlineSchedulerPausedReason
				case !eff.Enabled:
					canRun = false
					refusalReason = fmt.Sprintf("This schedule is paused in %s. Ask a project owner to enable it, or ask an online agent directly.", projectName)
				case crewScheduleWorkflowAllowed(claims.UserID, onlineOwner, job.Schedule) != nil:
					// A workflow schedule runs with the owner's own keys (owner rule, 19 Nov).
					canRun = false
					refusalReason = crewWorkflowScheduleOwnerOnly
				}

				canEdit, message := api.teamOnlineScheduleEditable(r.Context(), claims, onlineID, job), ""
				if canEdit && job.Schedule.WorkflowID == "" && len(job.Schedule.Messages) == 1 {
					message = job.Schedule.Messages[0]
				}
				schedules = append(schedules, apicontract.TeamOnlineSchedule{
					ID:              job.Schedule.ID,
					JobID:           jobID,
					Name:            firstNonEmptyTrimmed(eff.Name, job.Schedule.ID),
					Description:     strings.TrimSpace(eff.Description),
					OnlineProjectID: onlineID,
					OnlineProject:   projectName,
					Cadence:         teamOnlineScheduleCadence(eff),
					Enabled:         eff.Enabled,
					Running:         running,
					RunSessionID:    runSessionID,
					LastStatus:      lastStatus,
					LastRunAt:       lastRunAt,
					CanRun:          canRun,
					RefusalReason:   refusalReason,
					CronExpression:  strings.TrimSpace(eff.CronExpression),
					Timezone:        strings.TrimSpace(eff.Timezone),
					TeamSummary:     crewTeamDigestScheduleOf(job.Schedule, project),
					CanEdit:         canEdit,
					Message:         message,
				})
			}
			if hidden > 0 || namesOnly > 0 {
				logOnChange("team_schedules_filtered|"+project+"|"+onlineID+"|"+viewer, "[CREW_TEAM] project=%s event=online_schedules_filtered online_project=%s viewer=%s hidden=%d names_only=%d reason=chat_not_paired", project, onlineID, viewer, hidden, namesOnly)
			}
		}
	}

	sort.SliceStable(schedules, func(i, j int) bool {
		if schedules[i].Running != schedules[j].Running {
			return schedules[i].Running
		}
		if schedules[i].Enabled != schedules[j].Enabled {
			return schedules[i].Enabled
		}
		pi, pj := strings.ToLower(schedules[i].OnlineProject), strings.ToLower(schedules[j].OnlineProject)
		if pi != pj {
			return pi < pj
		}
		return strings.ToLower(schedules[i].Name) < strings.ToLower(schedules[j].Name)
	})

	w.Header().Set("Cache-Control", "no-store")
	externalJSON(w, apicontract.TeamOnlineSchedulesView{
		ProjectID:       project,
		SchedulerPaused: paused,
		PausedReason:    pausedReason,
		Schedules:       schedules,
	})
}

// teamOnlineScheduleTarget is one schedule of an online project this Team uses, as the caller may see it.
type teamOnlineScheduleTarget struct {
	claims                                      *UserClaims
	project, onlineProject, onlineOwner, viewer string
	job                                         *productScheduleJob
}

// teamOnlineScheduleFor resolves the schedule a run or a change names, with one set of checks for both: the caller is
// in the Team, the online project is linked to it, and the schedule is one they can see. what names the request in the
// log (run, change). A refusal is already written to w.
func (api *StreamingAPI) teamOnlineScheduleFor(w http.ResponseWriter, r *http.Request, what string) (teamOnlineScheduleTarget, bool) {
	claims := GetUserFromContext(r.Context())
	vars := mux.Vars(r)
	project := strings.TrimSpace(vars["project"])
	onlineProject := strings.TrimSpace(vars["onlineProject"])
	scheduleID := strings.TrimSpace(vars["scheduleId"])
	viewer := ""
	if claims != nil {
		viewer = claims.UserID
	}
	if !crewTeamClaims(claims, project, true) {
		log.Printf("[TEAM_SCHEDULES] project=%s online_project=%s schedule=%s viewer=%s event=%s_refused reason=account_mismatch", project, onlineProject, scheduleID, viewer, what)
		externalErrorWithReason(w, http.StatusForbidden, "team_forbidden", "account_mismatch", "Open this Team from your own AgentWorks account.")
		return teamOnlineScheduleTarget{}, false
	}
	t, err := readCrewTeam(project)
	if err != nil || !crewTeamReachOpen(t, claims.UserID) {
		reason := crewTeamTabRefusalReason(err, ownerOfCrewProjectID(project), t)
		log.Printf("[TEAM_SCHEDULES] project=%s online_project=%s schedule=%s viewer=%s event=%s_refused reason=%s", project, onlineProject, scheduleID, viewer, what, reason)
		externalErrorWithReason(w, http.StatusForbidden, "team_forbidden", reason, "You are not a member of this Team.")
		return teamOnlineScheduleTarget{}, false
	}
	if onlineProject == "" || scheduleID == "" {
		log.Printf("[TEAM_SCHEDULES] project=%s online_project=%s schedule=%s viewer=%s event=%s_refused reason=invalid_arguments", project, onlineProject, scheduleID, viewer, what)
		externalErrorWithReason(w, http.StatusBadRequest, "invalid_arguments", "invalid_arguments", "Choose an online project and schedule to run.")
		return teamOnlineScheduleTarget{}, false
	}
	if !t.hasProject(onlineProject) {
		log.Printf("[TEAM_SCHEDULES] project=%s online_project=%s schedule=%s viewer=%s event=%s_refused reason=project_not_in_team", project, onlineProject, scheduleID, viewer, what)
		externalErrorWithReason(w, http.StatusForbidden, "project_not_in_team", "project_not_in_team", "That online project is not linked to this Team. Add this Team to the project's Access › Users first.")
		return teamOnlineScheduleTarget{}, false
	}
	if api.projectActions == nil {
		log.Printf("[TEAM_SCHEDULES] project=%s online_project=%s schedule=%s viewer=%s event=%s_refused reason=scheduler_unavailable", project, onlineProject, scheduleID, viewer, what)
		externalErrorWithReason(w, http.StatusServiceUnavailable, "scheduler_unavailable", "scheduler_unavailable", "Schedules are not available on this server right now.")
		return teamOnlineScheduleTarget{}, false
	}
	onlineOwner := ownerOfCrewProjectID(onlineProject)
	if onlineOwner == "" {
		log.Printf("[TEAM_SCHEDULES] project=%s online_project=%s schedule=%s viewer=%s event=%s_refused reason=online_owner_unknown", project, onlineProject, scheduleID, viewer, what)
		externalErrorWithReason(w, http.StatusNotFound, "project_not_found", "online_owner_unknown", "That online project could not be found on this server.")
		return teamOnlineScheduleTarget{}, false
	}
	ownerCtx := context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: onlineOwner, Username: onlineOwner})
	jobs, jerr := api.projectActions.JobsForUserProject(ownerCtx, onlineOwner, onlineProject)
	if jerr != nil {
		log.Printf("[TEAM_SCHEDULES] project=%s online_project=%s schedule=%s viewer=%s event=%s_refused reason=load_failed", project, onlineProject, scheduleID, viewer, what)
		externalErrorWithReason(w, http.StatusInternalServerError, "schedule_load_failed", "load_failed", "Could not read schedules for that online project. Try again in a moment.")
		return teamOnlineScheduleTarget{}, false
	}

	var matched *productScheduleJob
	for i := range jobs {
		job := jobs[i]
		if job.ProjectID != onlineProject || job.WatcherSource != nil || job.Schedule.Condition != nil {
			continue
		}
		if job.Schedule.ID != scheduleID && job.ID() != scheduleID {
			continue
		}
		runAs := strings.TrimSpace(job.Schedule.RunAs)
		if runAs != "" && runAs != onlineOwner && runAs != claims.UserID {
			continue
		}
		matched = &job
		break
	}
	if matched == nil {
		log.Printf("[TEAM_SCHEDULES] project=%s online_project=%s schedule=%s viewer=%s event=%s_refused reason=schedule_not_found", project, onlineProject, scheduleID, viewer, what)
		externalErrorWithReason(w, http.StatusNotFound, "schedule_not_found", "schedule_not_found", "That schedule was not found in the linked online project.")
		return teamOnlineScheduleTarget{}, false
	}
	// A schedule in a chat not shared with the viewer is not theirs to see or run (review of #6041).
	if read, _ := crewTeamOnlineScheduleChatShared(t, onlineProject, onlineOwner, claims.UserID, matched.Schedule); !read {
		log.Printf("[TEAM_SCHEDULES] project=%s online_project=%s schedule=%s viewer=%s event=%s_refused reason=chat_not_shared", project, onlineProject, scheduleID, viewer, what)
		externalErrorWithReason(w, http.StatusNotFound, "schedule_not_found", "chat_not_shared", "That schedule was not found in the linked online project.")
		return teamOnlineScheduleTarget{}, false
	}
	return teamOnlineScheduleTarget{claims: claims, project: project, onlineProject: onlineProject, onlineOwner: onlineOwner, viewer: viewer, job: matched}, true
}

// handleCrewTeamOnlineScheduleRun is POST /api/crew-teams/{project}/online-schedules/{onlineProject}/{scheduleId}/run (#6041).
// Any Team member may trigger an enabled chat schedule belonging to an online project linked to the Team;
// workflow schedules run with the owner's own keys, so only the owner may run them.
func (api *StreamingAPI) handleCrewTeamOnlineScheduleRun(w http.ResponseWriter, r *http.Request) {
	target, ok := api.teamOnlineScheduleFor(w, r, "run")
	if !ok {
		return
	}
	claims, project, onlineProject, onlineOwner, viewer, matched := target.claims, target.project, target.onlineProject, target.onlineOwner, target.viewer, target.job
	if cfg, _ := LoadSchedulerConfig(r.Context()); cfg != nil && cfg.GloballyPaused {
		log.Printf("[TEAM_SCHEDULES] project=%s online_project=%s schedule=%s viewer=%s event=run_refused reason=scheduler_paused", project, onlineProject, matched.Schedule.ID, viewer)
		externalErrorWithReason(w, http.StatusConflict, "scheduler_paused", "scheduler_paused", teamOnlineSchedulerPausedReason)
		return
	}

	projectName := firstNonEmptyTrimmed(crewTeamProjectName(onlineProject), onlineProject)
	eff := matched.Effective()
	if !eff.Enabled {
		log.Printf("[TEAM_SCHEDULES] project=%s online_project=%s schedule=%s viewer=%s event=run_refused reason=schedule_disabled", project, onlineProject, matched.Schedule.ID, viewer)
		externalErrorWithReason(w, http.StatusConflict, "schedule_disabled", "schedule_disabled", fmt.Sprintf("This schedule is paused in %s. Ask a project owner to enable it, or ask an online agent directly.", projectName))
		return
	}

	if crewScheduleWorkflowAllowed(claims.UserID, onlineOwner, matched.Schedule) != nil {
		log.Printf("[TEAM_SCHEDULES] project=%s online_project=%s schedule=%s viewer=%s event=run_refused reason=workflow_owner_only", project, onlineProject, matched.Schedule.ID, viewer)
		externalErrorWithReason(w, http.StatusForbidden, "workflow_owner_only", "workflow_owner_only", crewWorkflowScheduleOwnerOnly)
		return
	}

	jobID := matched.ID()
	if run, running := api.projectActions.Running(matched.UserID, jobID); running {
		log.Printf("[TEAM_SCHEDULES] project=%s online_project=%s schedule=%s viewer=%s event=run_already_active reason=already_running session=%s", project, onlineProject, matched.Schedule.ID, viewer, run.SessionID)
		w.Header().Set("Cache-Control", "no-store")
		externalJSON(w, apicontract.TeamOnlineScheduleRunReply{
			OK:              true,
			OnlineProjectID: onlineProject,
			ScheduleID:      matched.Schedule.ID,
			JobID:           jobID,
			SessionID:       run.SessionID,
			AlreadyRunning:  true,
			Message:         fmt.Sprintf("%q is already running in %s.", firstNonEmptyTrimmed(eff.Name, matched.Schedule.ID), projectName),
		})
		return
	}

	// Trigger using the online project owner's context so any Team member can run shared schedules
	// of a linked online project (matching crew_team_projects_view.go); a viewer's own personal RunAs
	// schedule runs under their own user context.
	triggerUser := onlineOwner
	if strings.TrimSpace(matched.Schedule.RunAs) == claims.UserID {
		triggerUser = claims.UserID
	}
	triggerCtx := context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: triggerUser, Username: triggerUser})
	sessionID, terr := api.projectActions.Trigger(triggerCtx, triggerUser, jobID)
	if terr != nil {
		if errors.Is(terr, productschedule.ErrAlreadyRunning) {
			run, _ := api.projectActions.Running(matched.UserID, jobID)
			log.Printf("[TEAM_SCHEDULES] project=%s online_project=%s schedule=%s viewer=%s event=run_already_active reason=already_running session=%s", project, onlineProject, matched.Schedule.ID, viewer, run.SessionID)
			w.Header().Set("Cache-Control", "no-store")
			externalJSON(w, apicontract.TeamOnlineScheduleRunReply{
				OK:              true,
				OnlineProjectID: onlineProject,
				ScheduleID:      matched.Schedule.ID,
				JobID:           jobID,
				SessionID:       run.SessionID,
				AlreadyRunning:  true,
				Message:         fmt.Sprintf("%q is already running in %s.", firstNonEmptyTrimmed(eff.Name, matched.Schedule.ID), projectName),
			})
			return
		}
		log.Printf("[TEAM_SCHEDULES] project=%s online_project=%s schedule=%s viewer=%s event=run_failed reason=trigger_error error=%q", project, onlineProject, matched.Schedule.ID, viewer, terr.Error())
		externalErrorWithReason(w, http.StatusInternalServerError, "schedule_run_failed", "trigger_error", fmt.Sprintf("Could not start %q: %s", firstNonEmptyTrimmed(eff.Name, matched.Schedule.ID), terr.Error()))
		return
	}

	log.Printf("[TEAM_SCHEDULES] project=%s online_project=%s schedule=%s viewer=%s event=run_started reason=ok session=%s", project, onlineProject, matched.Schedule.ID, viewer, sessionID)
	publishCrewPanelChanged(project)
	w.Header().Set("Cache-Control", "no-store")
	externalJSON(w, apicontract.TeamOnlineScheduleRunReply{
		OK:              true,
		OnlineProjectID: onlineProject,
		ScheduleID:      matched.Schedule.ID,
		JobID:           jobID,
		SessionID:       sessionID,
		Message:         fmt.Sprintf("Started %q in %s.", firstNonEmptyTrimmed(eff.Name, matched.Schedule.ID), projectName),
	})
}

// handleCrewTeamOnlineScheduleChange is POST /api/crew-teams/{project}/online-schedules/{onlineProject}/{scheduleId}
// (#6979): pause or turn on an online schedule, or change when it runs and what it does, from Team › Always-on agents.
// Only whoever may change it in the online project itself; the Team's own summary is changed through its digest settings.
func (api *StreamingAPI) handleCrewTeamOnlineScheduleChange(w http.ResponseWriter, r *http.Request) {
	target, ok := api.teamOnlineScheduleFor(w, r, "change")
	if !ok {
		return
	}
	project, onlineProject, viewer, job := target.project, target.onlineProject, target.viewer, target.job
	refuse := func(status int, reason, text string) {
		log.Printf("[TEAM_SCHEDULES] project=%s online_project=%s schedule=%s viewer=%s event=change_refused reason=%s", project, onlineProject, job.Schedule.ID, viewer, reason)
		externalErrorWithReason(w, status, reason, reason, text)
	}
	if crewTeamAnyDigestSchedule(job.Schedule) {
		refuse(http.StatusConflict, "team_summary", "This is a Team summary. Change it from Team summary in Team › Always-on agents.")
		return
	}
	if !api.teamOnlineScheduleEditable(r.Context(), target.claims, onlineProject, *job) {
		refuse(http.StatusForbidden, "schedule_not_yours", "Only the person whose schedule this is can change it. Ask them, or make your own in the online project.")
		return
	}
	var req struct {
		Enabled        *bool   `json:"enabled,omitempty"`
		CronExpression *string `json:"cron_expression,omitempty"`
		Timezone       *string `json:"timezone,omitempty"`
		Message        *string `json:"message,omitempty"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&req); err != nil {
		refuse(http.StatusBadRequest, "invalid_arguments", "Say what to change: on or off, when it runs, or what it does.")
		return
	}
	if req.CronExpression != nil && strings.TrimSpace(*req.CronExpression) == "" || req.Message != nil && strings.TrimSpace(*req.Message) == "" {
		refuse(http.StatusBadRequest, "invalid_arguments", "Say when it runs and what it does.")
		return
	}
	if req.Message != nil && (job.Schedule.WorkflowID != "" || len(job.Schedule.Messages) != 1) {
		refuse(http.StatusConflict, "message_not_editable", "What this schedule does can be changed only in the online project.")
		return
	}
	// The same change the online project's own schedules screen makes, as this person, with the same checks.
	updated, err := api.projectActions.UpdateProjectSchedule(r.Context(), viewer, job.ID(), func(s *productschedule.Schedule) {
		if req.Enabled != nil {
			s.Enabled = *req.Enabled
		}
		if req.CronExpression != nil {
			s.CronExpression, s.CadenceHours, s.RunAt = strings.TrimSpace(*req.CronExpression), 0, ""
		}
		if req.Timezone != nil && strings.TrimSpace(*req.Timezone) != "" {
			s.Timezone = strings.TrimSpace(*req.Timezone)
		}
		if req.Message != nil {
			s.Messages = []string{strings.TrimSpace(*req.Message)}
		}
	})
	if err != nil {
		log.Printf("[TEAM_SCHEDULES] project=%s online_project=%s schedule=%s viewer=%s event=change_refused reason=update_failed error=%q", project, onlineProject, job.Schedule.ID, viewer, err.Error())
		externalErrorWithReason(w, http.StatusConflict, "schedule_change_failed", "update_failed", err.Error())
		return
	}
	log.Printf("[TEAM_SCHEDULES] project=%s online_project=%s schedule=%s viewer=%s event=changed enabled=%t cron=%q tz=%q message_changed=%t", project, onlineProject, updated.Schedule.ID, viewer, updated.Schedule.Enabled, updated.Schedule.CronExpression, updated.Schedule.Timezone, req.Message != nil)
	publishCrewPanelChanged(project)
	w.Header().Set("Cache-Control", "no-store")
	externalJSON(w, map[string]any{"ok": true, "online_project_id": onlineProject, "schedule_id": updated.Schedule.ID, "enabled": updated.Schedule.Enabled})
}

// teamOnlineScheduleCall turns a chat's online_schedules arguments into the Team route a screen would call.
func teamOnlineScheduleCall(args map[string]any) (op, method string, body []byte, err error) {
	onlineProject, schedule := externalArg(args, "project_id"), externalArg(args, "schedule")
	what := externalArg(args, "schedule_op")
	if what == "" || what == "list" {
		return "online-schedules", http.MethodGet, nil, nil
	}
	if onlineProject == "" || schedule == "" {
		return "", "", nil, fmt.Errorf("Say which schedule: project_id (its online_project_id) and schedule (its id), from schedule_op=list")
	}
	op = "online-schedules/" + url.PathEscape(onlineProject) + "/" + url.PathEscape(schedule)
	if what == "run" {
		return op + "/run", http.MethodPost, []byte("{}"), nil
	}
	change := map[string]any{}
	if on, ok := args["on"].(bool); ok {
		change["enabled"] = on
	}
	for arg, field := range map[string]string{"cron": "cron_expression", "timezone": "timezone", "content": "message"} {
		if v := externalArg(args, arg); v != "" {
			change[field] = v
		}
	}
	if len(change) == 0 {
		return "", "", nil, fmt.Errorf("Say what to change: on, cron, timezone or content")
	}
	body, err = json.Marshal(change)
	return op, http.MethodPost, body, err
}

// serveTeamOnlineSchedules answers a teamOnlineScheduleCall on this server.
func (api *StreamingAPI) serveTeamOnlineSchedules(w http.ResponseWriter, r *http.Request, project, op string) {
	parts := strings.Split(op, "/")
	if len(parts) < 3 {
		api.handleCrewTeamOnlineSchedules(w, mux.SetURLVars(r, map[string]string{"project": project}))
		return
	}
	onlineProject, _ := url.PathUnescape(parts[1])
	schedule, _ := url.PathUnescape(parts[2])
	r = mux.SetURLVars(r, map[string]string{"project": project, "onlineProject": onlineProject, "scheduleId": schedule})
	if len(parts) == 4 {
		api.handleCrewTeamOnlineScheduleRun(w, r)
		return
	}
	api.handleCrewTeamOnlineScheduleChange(w, r)
}

// teamOnlineScheduleEditable says whether the caller may change this schedule: the rule UpdateProjectSchedule enforces
// (their own schedule, in a project they build in), with a token that reaches the online project too.
func (api *StreamingAPI) teamOnlineScheduleEditable(ctx context.Context, claims *UserClaims, onlineID string, job productScheduleJob) bool {
	if crewTeamAnyDigestSchedule(job.Schedule) || !crewTeamClaims(claims, onlineID, true) || !crewScheduleVisibleTo(job, claims.UserID) || crewSetupLocked(crewProjectRootByID(onlineID), claims.UserID) {
		return false
	}
	_, err := api.projectActions.projectBuilderOwner(ctx, claims.UserID, job.Profile.ID, onlineID)
	return err == nil
}

// crewTeamAnyDigestSchedule: the Daily digest schedule of any Team; several Teams can use one online project.
func crewTeamAnyDigestSchedule(s productschedule.Schedule) bool {
	for _, m := range s.Messages {
		if strings.Contains(m, "`team_sync`") && strings.Contains(m, "digest_op=\"run\"") {
			return true
		}
	}
	return false
}

func teamOnlineScheduleStatus(enabled, paused, running bool, rawStatus string) string {
	switch {
	case running:
		return "running"
	case paused || !enabled:
		return "paused"
	}
	switch strings.ToLower(strings.TrimSpace(rawStatus)) {
	case "success", "ok", "completed":
		return "ok"
	case "error", "failed", "interrupted", "partial":
		return "failed"
	case "stopped":
		return "stopped"
	default:
		return ""
	}
}

func teamOnlineScheduleCadence(s productschedule.Schedule) string {
	cron := strings.TrimSpace(s.CronExpression)
	if cron != "" {
		parts := strings.Fields(cron)
		if len(parts) == 5 {
			minPart, hourPart, dom, mon, dow := parts[0], parts[1], parts[2], parts[3], parts[4]
			if dom == "*" && mon == "*" && dow == "*" {
				if hourPart == "*" && minPart == "*" {
					return "Every minute"
				}
				if hourPart == "*" && strings.HasPrefix(minPart, "*/") {
					if n, err := strconv.Atoi(strings.TrimPrefix(minPart, "*/")); err == nil && n > 0 {
						return fmt.Sprintf("Every %dm", n)
					}
				}
				if minPart == "0" && hourPart == "*" {
					return "Hourly"
				}
				if minPart == "0" && strings.HasPrefix(hourPart, "*/") {
					if n, err := strconv.Atoi(strings.TrimPrefix(hourPart, "*/")); err == nil && n > 0 {
						return fmt.Sprintf("Every %dh", n)
					}
				}
			}
			if dom == "*" && mon == "*" {
				if m, merr := strconv.Atoi(minPart); merr == nil && m >= 0 && m < 60 {
					if h, herr := strconv.Atoi(hourPart); herr == nil && h >= 0 && h < 24 {
						hhmm := fmt.Sprintf("%02d:%02d", h, m)
						switch dow {
						case "*":
							return "Daily " + hhmm
						case "1-5":
							return "Weekdays " + hhmm
						case "0", "7":
							return "Sun " + hhmm
						case "1":
							return "Mon " + hhmm
						case "2":
							return "Tue " + hhmm
						case "3":
							return "Wed " + hhmm
						case "4":
							return "Thu " + hhmm
						case "5":
							return "Fri " + hhmm
						case "6":
							return "Sat " + hhmm
						}
					}
				}
			}
		}
		return cron
	}
	if s.CadenceHours > 0 {
		switch s.CadenceHours {
		case 1:
			return "Hourly"
		case 24:
			return "Daily"
		default:
			return fmt.Sprintf("Every %dh", s.CadenceHours)
		}
	}
	if strings.TrimSpace(s.RunAt) != "" {
		return "One-time"
	}
	return "Manual"
}

// crewTeamOnlineScheduleChatShared says what viewer gets of a schedule of online project onlineID linked to Team t
// (review of #6041): read (its details, runs and Run) and listed (that it exists). Workflow schedules are listed for
// everyone (only the owner may run them, #6094). A chat schedule is the viewer's own, or the online project's
// builders', or runs in a chat the viewer is paired with (read); a chat that isn't Private only lists it (TMM, 15 Dec:
// content needs Pair, existence needs not Private). The chat is the project's own record's (#6102), else the Team's.
func crewTeamOnlineScheduleChatShared(t crewTeam, onlineID, onlineOwner, viewer string, s productschedule.Schedule) (read, listed bool) {
	if strings.TrimSpace(s.WorkflowID) != "" {
		return true, true
	}
	maker := firstNonEmptyTrimmed(s.RunAs, onlineOwner)
	if viewer == "" {
		return false, false
	}
	if maker == viewer || crewServerProjectBuilder(onlineID, viewer) {
		return true, true
	}
	key := firstNonEmptyTrimmed(s.ChatKey, macDefaultTab)
	a, ok := crewTeamProjectRecordAgent(onlineID, maker, key)
	if !ok {
		a, ok = t.registeredAgent(crewTeamProjectMakerID(onlineID, maker), key)
	}
	if !ok {
		return false, false
	}
	return a.canRead(viewer), a.canBeAsked(viewer)
}
