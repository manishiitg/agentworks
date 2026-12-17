package server

import (
	"context"
	"fmt"
	"log"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productschedule"
)

// Use the same target as delivery. A native Watcher stores its source chat
// inside the condition. A scripted Watcher targets a tab, function or new chat;
// neither can be attributed from the enclosing timer's tab.
func destinationJobTargetsChat(job productScheduleJob, user, project, chat string) bool {
	if job.UserID != user || job.ProjectID != project || job.Profile.ID != crewProfileID || job.Schedule.WorkflowID != "" {
		return false
	}
	s := job.Schedule
	if cfg := s.Condition; cfg != nil {
		if cfg.Target.Kind != "agent" {
			return false
		}
		if key, _, bound := cfg.BoundChat(); bound {
			return key != "" && key == chat
		}
		id := strings.TrimSpace(cfg.Target.ChatID)
		return id != "" && id != codeChatMainName && !strings.EqualFold(id, conditionNewChatTab) && project+codeChatSideMarker+id == chat
	}
	if s.Isolated || s.New || job.AgentName != "" {
		return false
	}
	return firstNonEmptyTrimmed(scheduleChatKey(job), project) == chat
}

// JobsForUserProject combines project timers with the caller's private
// Watchers. Never send the detector, its cursor or its sign-in to the agent.
func (api *StreamingAPI) destinationChatJobs(ctx context.Context, user, project, chat string) ([]productScheduleJob, error) {
	jobs, err := api.projectActions.JobsForUserProject(ctx, user, project)
	if err != nil {
		return nil, err
	}
	var out []productScheduleJob
	for _, job := range jobs {
		if !destinationJobTargetsChat(job, user, project, chat) {
			continue
		}
		if cfg := job.Schedule.Condition; cfg != nil && (cfg.Once || cfg.Native()) {
			if watcherKnownCompleted(job) {
				continue
			}
			ledger, err := api.projectActions.conditionService().engine.Read(ctx, conditionKey(job))
			if err != nil {
				return nil, err
			}
			if !ledger.OnceCompletedAt.IsZero() || !ledger.CompletedAt.IsZero() {
				continue
			}
		}
		out = append(out, job)
	}
	return out, nil
}

// Count reasons, not detector names, messages, file paths or secret names.
func automationStayReason(s productschedule.Schedule) string {
	if c := s.Condition; c != nil {
		switch {
		case c.GitHubPR != nil && c.GitHubPR.FollowsHead():
			return "requires_checkout_and_review_history"
		case c.GitHubPR != nil:
			return "missing_pr_binding"
		case c.EffectiveReplyWait() != nil:
			return "waiting_on_original_account_and_thread"
		case c.CheckMode == "inbox":
			return "bound_to_original_inbox"
		case c.WakesOnEvents():
			return "bound_to_original_webhook"
		default:
			return "private_script_and_event_history"
		}
	}
	if s.When != nil && s.When.After != nil {
		return "depends_on_another_schedule"
	}
	if s.RunAt != "" || (s.When != nil && len(s.When.Dates) > 0) {
		return "date_due_or_custom_input"
	}
	return "requires_original_timer_settings"
}

// A schedule is moved only after the person chose it, to the chat that this
// session actually opened. Never recreate a Watcher as a message timer: its
// ledger, account grants and target belong to the Watcher service.
func portableTimer(s productschedule.Schedule) bool {
	_, ok := destinationTimerRequest(s, time.Now())
	return ok
}

// Use the scheduler's canonical date form. Replaying past occurrences or
// dropping a per-date payload would change what the person scheduled.
func destinationTimerRequest(s productschedule.Schedule, now time.Time) (CreateScheduleRequest, bool) {
	return appTimerRequest(s, now, "")
}

// A workflow clock can only follow its installed workflow, never a chat.
func appTimerRequest(s productschedule.Schedule, now time.Time, workflow string) (CreateScheduleRequest, bool) {
	req := CreateScheduleRequest{EntityType: "product", ProductProfileID: crewProfileID, Name: s.Name, Description: s.Description, Messages: s.Messages, Timezone: s.Timezone}
	if s.WorkflowID != "" {
		if workflow == "" || len(s.Messages) != 0 || s.ChatKey != "" {
			return req, false
		}
		req.TargetWorkflowID, req.InputPreset, req.Inputs, req.RouteSelections = workflow, s.InputPreset, s.Inputs, s.RouteSelections
	} else if workflow != "" || s.Isolated || len(s.Messages) != 1 || strings.TrimSpace(s.Messages[0]) == "" {
		return req, false
	}
	if s.Condition != nil || s.New || s.CadenceHours != 0 || s.QuietMinutes != 0 || (s.When != nil && s.When.After != nil) {
		return req, false
	}
	if s.When != nil && len(s.When.Dates) > 0 {
		if s.CronExpression != "" || s.RunAt != "" || s.When.Cron != "" {
			return req, false
		}
		req.Timezone = scheduleTimezoneOrDefault(s.When.Timezone)
		req.ScheduleType = "calendar"
		for _, date := range s.When.Dates {
			if len(date.Input) > 0 {
				return req, false
			}
			req.CalendarItems = append(req.CalendarItems, CalendarScheduleItem{Date: date.Date, Time: date.Time})
		}
	} else if s.RunAt != "" {
		at, err := s.RunAtTime()
		req.Timezone = scheduleTimezoneOrDefault(s.Timezone)
		loc, zoneErr := time.LoadLocation(req.Timezone)
		if err != nil || zoneErr != nil || s.CronExpression != "" {
			return req, false
		}
		local := at.In(loc)
		item := CalendarScheduleItem{Date: local.Format("2006-01-02"), Time: local.Format("15:04")}
		roundTrip, err := calendarItemRunTime(WorkflowSchedule{Timezone: req.Timezone}, item)
		if err != nil || !roundTrip.Equal(at) {
			return req, false
		}
		req.ScheduleType = "calendar"
		req.CalendarItems = []CalendarScheduleItem{item}
	} else {
		req.CronExpression = s.CronExpression
		return req, req.CronExpression != "" && req.Timezone != ""
	}
	for _, item := range req.CalendarItems {
		at, err := calendarItemRunTime(WorkflowSchedule{Timezone: req.Timezone}, item)
		if err != nil || !at.After(now) {
			return req, false
		}
	}
	return req, true
}

func stagedTimerMatches(req CreateScheduleRequest, got ScheduledJobResponse) bool {
	if got.TargetWorkflowID != req.TargetWorkflowID || got.InputPreset != req.InputPreset || !maps.Equal(got.Inputs, req.Inputs) || !maps.Equal(got.RouteSelections, req.RouteSelections) {
		return false
	}
	if got.Timezone != req.Timezone || got.CronExpression != req.CronExpression || !slices.Equal(got.Messages, req.Messages) {
		return false
	}
	if req.ScheduleType != "calendar" {
		return len(got.CalendarItems) == 0
	}
	return got.ScheduleType == "calendar" && slices.EqualFunc(req.CalendarItems, got.CalendarItems, func(a, b CalendarScheduleItem) bool { return a.Date == b.Date && a.Time == b.Time })
}

func (api *StreamingAPI) moveChatTimer(ctx context.Context, user, session, project, chat, id string, expected *continueOnlinePlan) (string, error) {
	if id == "" {
		return "", fmt.Errorf("choose one schedule from destination_check")
	}
	continueOnlineCards.Lock()
	plan := continueOnlineCards.plans[continueOnlineCardKey(user, session)]
	if plan == nil || (expected != nil && expected != plan) || plan.Status != "moved" || plan.Done == nil || plan.macProject != project || plan.sourceKey != chat || plan.Done.ChatID == "" || plan.Done.Project != plan.ProjectID {
		continueOnlineCards.Unlock()
		return "", fmt.Errorf("continue this chat online first, then move its schedule from this same chat")
	}
	if plan.Done.SetupState != "ready" || (plan.Machine && !plan.wants("timer", id) && !plan.wants(slackWatchKind, id)) {
		continueOnlineCards.Unlock()
		return "", fmt.Errorf("finish the setup check first and choose the dev box schedule on its transfer card")
	}
	if plan.timers[id] {
		continueOnlineCards.Unlock()
		return "", fmt.Errorf("already requested: check the schedule in the online chat")
	}
	if plan.timers == nil {
		plan.timers = map[string]bool{}
	}
	plan.timers[id] = true
	dest, tab, conn := plan.ProjectID, plan.Done.ChatID, plan.conn
	continueOnlineCards.Unlock()
	staged := false
	defer func() {
		if !staged {
			continueOnlineCards.Lock()
			delete(plan.timers, id)
			continueOnlineCards.Unlock()
		}
	}()
	if plan.Machine {
		current, err := handoffMachine(ctx, user, project, conn.ID, dest)
		if err != nil || current.MachineID != conn.MachineID || current.User.ID != conn.User.ID || current.RelayDeviceID != conn.RelayDeviceID {
			return "", fmt.Errorf("dev box connection changed; schedule stays on this Mac")
		}
		conn = current
	} else if _, err := plan.checkOnlineProject(ctx, user); err != nil {
		return "", fmt.Errorf("project access changed; schedule stays on this Mac")
	}
	jobs, err := api.destinationChatJobs(ctx, user, project, chat)
	if err != nil {
		return "", fmt.Errorf("could not check your schedules")
	}
	for _, job := range jobs {
		s := job.Effective()
		if s.ID != id {
			continue
		}
		if plan.wants(slackWatchKind, id) || portableSlackWatch(s) {
			if expected != plan || !portableSlackWatch(s) || !slices.ContainsFunc(plan.Review, func(r *transferChoice) bool {
				return r.kind == slackWatchKind && r.ref == id && r.Selected && !r.Unavailable && r.signature == slackWatchSignature(s)
			}) {
				return "", fmt.Errorf("select the current Slack Watcher on the move card")
			}
			staged = true
			return api.moveSlackWatch(ctx, user, conn, dest, tab, job)
		}
		if !plan.Machine && portablePRWatch(s) {
			staged = true
			return stagePRWatch(ctx, user, conn, dest, tab, s, func() bool {
				return api.pauseNativeWatch(ctx, user, project, s)
			})
		}
		req, ok := destinationTimerRequest(s, time.Now())
		if !ok {
			continue
		}
		if err := plan.checkTimer(id, req, s.Enabled); err != nil {
			return "", err
		}
		staged = true
		return stageChatTimer(ctx, user, conn, dest, tab, s, func() bool {
			// The source may have changed while the destination was staging.
			current, readErr := api.destinationChatJobs(ctx, user, project, chat)
			if readErr != nil || !slices.ContainsFunc(current, func(j productScheduleJob) bool {
				if j.ID() != job.ID() {
					return false
				}
				now := j.Effective()
				checked, ok := destinationTimerRequest(now, time.Now())
				return ok && now.Enabled && timerSignature(checked, true) == timerSignature(req, true)
			}) {
				return false
			}
			paused, err := api.projectActions.SetEnabled(ctx, user, job.ID(), false)
			return err == nil && !paused.Schedule.Enabled
		})
	}
	return "", fmt.Errorf("choose one of this chat's recurring or future dated message schedules. Only reporting PR Watchers can move this way")
}

// Verify the paused destination before touching the original timer. Once the
// enable request is sent its outcome can be unknown: never resume both.
func stageChatTimer(ctx context.Context, user string, conn desktopConnection, dest, tab string, s productschedule.Schedule, pause func() bool) (string, error) {
	return stageAppTimer(ctx, user, conn, dest, tab, "", s, pause)
}
func stageAppTimer(ctx context.Context, user string, conn desktopConnection, dest, tab, workflow string, s productschedule.Schedule, pause func() bool) (string, error) {
	req, ok := appTimerRequest(s, time.Now(), workflow)
	if !ok || (workflow == "") == (tab == "") {
		return "", fmt.Errorf("this schedule cannot move without changing its timing or input")
	}
	req.ProductProjectID, req.ChatID = dest, tab
	var created ScheduledJobResponse
	if err := crewTeamRemoteJSON(ctx, user, conn, http.MethodPost, "/api/scheduler/jobs", req, &created); err != nil {
		return "", fmt.Errorf("could not confirm the paused online schedule; check the destination. The Mac schedule is unchanged")
	}
	log.Printf("[AGENT_DESTINATION] event=timer_staged actor=%s project=%s tab=%s schedule=%s", user, dest, tab, created.ID)
	key := ""
	if tab != "" {
		key = dest + codeChatSideMarker + tab
	}
	_, current := appTimerRequest(s, time.Now(), workflow)
	if created.ID == "" || created.WorkflowID != dest || created.ChatKey != key || created.Enabled || !stagedTimerMatches(req, created) || !current {
		return "", fmt.Errorf("the online schedule did not match this chat and time. Check it before enabling; the Mac schedule is unchanged")
	}
	if !s.Enabled {
		return created.ID, nil
	}
	if !pause() {
		return "", fmt.Errorf("could not confirm the Mac pause; the online schedule remains paused")
	}
	var active ScheduledJobResponse
	if err := crewTeamRemoteJSON(ctx, user, conn, http.MethodPost, "/api/scheduler/jobs/"+url.PathEscape(created.ID)+"/enable", nil, &active); err != nil || !active.Enabled || active.ID != created.ID || active.WorkflowID != dest || active.ChatKey != created.ChatKey || !stagedTimerMatches(req, active) {
		return "", fmt.Errorf("the Mac schedule is paused. Check whether the online schedule is on before resuming either one")
	}
	return created.ID, nil
}
