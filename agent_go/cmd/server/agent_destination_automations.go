package server

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"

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

// A schedule is moved only after the person chose it, to the chat that this
// session actually opened. Never recreate a Watcher as a message timer: its
// ledger, account grants and target belong to the Watcher service.
func portableTimer(s productschedule.Schedule) bool {
	return s.Condition == nil && s.WorkflowID == "" && !s.Isolated && !s.New && s.RunAt == "" && s.CronExpression != "" && s.Timezone != "" &&
		len(s.Messages) == 1 && (s.When == nil || (s.When.After == nil && len(s.When.Dates) == 0))
}

func (api *StreamingAPI) moveChatTimer(ctx context.Context, user, session, project, chat, id string) (string, error) {
	if id == "" {
		return "", fmt.Errorf("choose one schedule from destination_check")
	}
	continueOnlineCards.Lock()
	plan := continueOnlineCards.plans[continueOnlineCardKey(user, session)]
	if plan == nil || plan.Status != "moved" || plan.Done == nil || plan.macProject != project || plan.sourceKey != chat || plan.Done.ChatID == "" || plan.Done.Project != plan.ProjectID {
		continueOnlineCards.Unlock()
		return "", fmt.Errorf("continue this chat online first, then move its schedule from this same chat")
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
	jobs, err := api.destinationChatJobs(ctx, user, project, chat)
	if err != nil {
		return "", fmt.Errorf("could not check your schedules")
	}
	for _, job := range jobs {
		s := job.Schedule
		if s.ID != id {
			continue
		}
		if portablePRWatch(s) {
			staged = true
			return stagePRWatch(ctx, user, conn, dest, tab, s, func() bool {
				return api.pausePRWatch(ctx, user, project, s)
			})
		}
		if !portableTimer(s) {
			continue
		}
		staged = true
		return stageChatTimer(ctx, user, conn, dest, tab, s, func() bool {
			paused, err := api.projectActions.SetEnabled(ctx, user, job.ID(), false)
			return err == nil && !paused.Schedule.Enabled
		})
	}
	return "", fmt.Errorf("choose one of this chat's recurring message schedules. Only reporting PR Watchers can move this way")
}

// Verify the paused destination before touching the original timer. Once the
// enable request is sent its outcome can be unknown: never resume both.
func stageChatTimer(ctx context.Context, user string, conn desktopConnection, dest, tab string, s productschedule.Schedule, pause func() bool) (string, error) {
	req := CreateScheduleRequest{EntityType: "product", ProductProfileID: crewProfileID, ProductProjectID: dest, ChatID: tab,
		Name: s.Name, Description: s.Description, Messages: s.Messages, CronExpression: s.CronExpression, Timezone: s.Timezone, Enabled: false}
	var created ScheduledJobResponse
	if err := crewTeamRemoteJSON(ctx, user, conn, http.MethodPost, "/api/scheduler/jobs", req, &created); err != nil {
		return "", fmt.Errorf("could not confirm the paused online schedule; check the destination. The Mac schedule is unchanged")
	}
	log.Printf("[AGENT_DESTINATION] event=timer_staged actor=%s project=%s tab=%s schedule=%s", user, dest, tab, created.ID)
	if created.ID == "" || created.WorkflowID != dest || created.ChatKey != dest+codeChatSideMarker+tab || created.Enabled || created.CronExpression != s.CronExpression || created.Timezone != s.Timezone {
		return "", fmt.Errorf("the online schedule did not match this chat and time. Check it before enabling; the Mac schedule is unchanged")
	}
	if !s.Enabled {
		return created.ID, nil
	}
	if !pause() {
		return "", fmt.Errorf("could not confirm the Mac pause; the online schedule remains paused")
	}
	var active ScheduledJobResponse
	if err := crewTeamRemoteJSON(ctx, user, conn, http.MethodPost, "/api/scheduler/jobs/"+url.PathEscape(created.ID)+"/enable", nil, &active); err != nil || !active.Enabled || active.ID != created.ID || active.ChatKey != created.ChatKey {
		return "", fmt.Errorf("the Mac schedule is paused. Check whether the online schedule is on before resuming either one")
	}
	return created.ID, nil
}
