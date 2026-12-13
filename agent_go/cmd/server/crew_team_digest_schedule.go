package server

import (
	"fmt"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productschedule"
	"strings"
)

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

func retiredTeamDigestTimer(s productschedule.Schedule) bool {
	if len(s.Messages) != 1 || s.WorkflowID != "" {
		return false
	}
	m := s.Messages[0]
	return strings.HasPrefix(m, "Run the scheduled Daily team digest for Team ") && strings.Contains(m, "call `team_sync` with `action=\"digest\"`, `digest_op=\"run\"` and `project=\"")
}
