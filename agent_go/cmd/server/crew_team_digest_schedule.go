package server

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productschedule"
)

// syncCrewTeamDigestSchedule keeps the Team's Daily digest as one normal schedule in the Team's online project, so it
// runs while Macs are off and shows in that project's Schedules (owner, 2 Dec). The server makes, changes and pauses
// it from the digest setting; the screen and chat only change the setting. It runs as the online project's owner,
// who must be in the Team, because the run calls this Team's digest as them.
func (api *StreamingAPI) syncCrewTeamDigestSchedule(ctx context.Context, t crewTeam, actor string, prev, next crewTeamDigestConfig) (jobID, online string, err error) {
	refuse := func(reason, text string) (string, string, error) {
		log.Printf("[TEAM_DIGEST] project=%s actor=%s event=schedule_refused reason=%s online=%s enabled=%t", t.ProjectID, actor, reason, online, next.Enabled)
		return "", "", fmt.Errorf("%s", text)
	}
	if api.projectActions == nil {
		return refuse("no_scheduler", "Schedules are not available on this server.")
	}
	if len(t.Projects) > 0 {
		online = strings.TrimSpace(t.Projects[0].ProjectID)
	}
	if online == "" {
		if !next.Enabled {
			return "", "", nil
		}
		return refuse("no_online_project", "The Daily digest runs in the Team's online project, and this Team has none yet. Add one first (create a project on the server and put this Team in its Users); Run now works any time.")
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
	if _, project, _, ok := parseProjectScheduleJobID(prev.ScheduleJobID); ok && project == online {
		if job, uerr := api.projectActions.UpdateProjectSchedule(ctx, owner, prev.ScheduleJobID, apply); uerr == nil {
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
	log.Printf("[TEAM_DIGEST] project=%s actor=%s event=schedule_synced action=%s online=%s owner=%s job=%s enabled=%t cron=%q tz=%q", t.ProjectID, actor, action, online, owner, jobID, next.Enabled, next.CronExpression, next.Timezone)
	return jobID, online, nil
}
