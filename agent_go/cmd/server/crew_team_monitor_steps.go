package server

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspacereads"
)

// crewTeamMonitorSteps times each step of one GET /api/crew-team-monitor. The route's p50 tripled (27 -> 91 ms, about
// 13k calls a day) while the request line's own ms= stayed near 10 ms, and slow lines showed 40 workspace reads per
// call: the logs could not say which step the time and reads went to (health check 19 Dec). Compare handler_ms with the
// [API] duration for the same request_id to see the time spent before the handler (sign-in, routing).
type crewTeamMonitorSteps struct {
	ctx     context.Context
	started time.Time
	last    time.Time
	reads   int64
	parts   []string
}

const crewTeamMonitorStepsSlowAfter = 100 * time.Millisecond

func newCrewTeamMonitorSteps(ctx context.Context) *crewTeamMonitorSteps {
	now := time.Now()
	return &crewTeamMonitorSteps{ctx: ctx, started: now, last: now, reads: workspacereads.FromRequest(ctx).Reads()}
}

// mark ends the step that began at the previous mark: its time and the workspace reads it made.
func (s *crewTeamMonitorSteps) mark(step string) {
	now, reads := time.Now(), workspacereads.FromRequest(s.ctx).Reads()
	s.parts = append(s.parts, fmt.Sprintf("%s_ms=%d %s_reads=%d", step, now.Sub(s.last).Milliseconds(), step, reads-s.reads))
	s.last, s.reads = now, reads
}

// line is the step line; logged at most once a minute per viewer when slow, else a sample every 10 minutes.
func (s *crewTeamMonitorSteps) line(viewer, requestID, outcome string) (string, bool) {
	total := time.Since(s.started)
	return fmt.Sprintf("[CREW_TEAM_MONITOR] event=steps viewer=%s request_id=%q outcome=%s %s handler_ms=%d", viewer, requestID, outcome, strings.Join(s.parts, " "), total.Milliseconds()), total >= crewTeamMonitorStepsSlowAfter
}

func (s *crewTeamMonitorSteps) log(viewer, requestID, outcome string) {
	line, slow := s.line(viewer, requestID, outcome)
	if slow {
		logAtMostEvery("crew_team_monitor_steps_slow|"+viewer, time.Minute, "%s slow=true", line)
		return
	}
	logAtMostEvery("crew_team_monitor_steps|"+viewer, logOnChangeRepeat, "%s", line)
}
