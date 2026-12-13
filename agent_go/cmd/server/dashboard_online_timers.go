package server

import (
	"log"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productschedule"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/projectactions"
)

// A saved Python workflow's own timers are separate from the project dispatcher.
// Map only clocks and inputs the existing staged handoff preserves.
func appWorkflowTimer(wf string, s WorkflowSchedule, now time.Time) (productschedule.Schedule, bool) {
	var timer productschedule.Schedule
	if s.ID == "" || s.WorkshopMode != "run" || s.Webhook != nil || s.Function != nil || s.AfterScheduleID != "" || len(s.AfterScheduleIDs) > 0 || len(s.TriggerPayload) > 0 || len(s.Messages) > 0 || s.TeamAuthorizedBy != "" {
		return timer, false
	}
	timer = productschedule.Schedule{ID: s.ID, Name: s.Name, Description: s.Description, WorkflowID: wf, RunAs: s.RunAs, Enabled: s.Enabled, CronExpression: s.CronExpression, Timezone: s.Timezone, InputPreset: s.InputPreset, Inputs: s.Inputs, RouteSelections: s.RouteSelections}
	if len(s.CalendarItems) > 0 {
		for _, item := range s.CalendarItems {
			if len(item.Messages) > 0 || len(item.TriggerPayload) > 0 {
				return timer, false
			}
		}
		timer.When = &projectactions.When{Dates: crewScheduleDates(s.CalendarItems), Timezone: s.Timezone}
	}
	_, ok := appTimerRequest(timer, now, wf)
	return timer, ok
}

func (api *StreamingAPI) pauseAppWorkflowTimer(r *http.Request, root, id string) bool {
	if api.scheduler == nil {
		return false
	}
	result, err := setScheduleEnabled(r.Context(), id, false, func(found string) bool {
		return found == root && requireWorkflowScheduleOwner(httptest.NewRecorder(), r, found)
	}, nil)
	if err != nil || result.WorkspacePath != root || result.Manifest.Schedules[result.Index].Enabled {
		return false
	}
	api.scheduler.InvalidateWorkflowManifestCache()
	if err = api.scheduler.RemoveWorkflowJob(root, id); err != nil {
		return false
	}
	log.Printf("[APP_PUBLISH] event=workflow_timer_paused workflow=%q schedule=%q", result.Manifest.ID, id)
	return true
}
