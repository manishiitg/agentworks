package server

import (
	"fmt"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
)

// Autopilot works from goals (owner, 16 Dec: "more goal driven than task driven"). Every task carries its own finish
// line (done_when) so the agent knows when it is finished; most tasks belong to one of the project's 1-3 goals and the
// rest are ongoing upkeep. The lead proposes the goals and the person approves each with one click. The lead reads
// this nudge on its tasks result only while something is missing, so it costs nothing on other turns.
const autopilotGoalsFlag = "autopilot_goals"

func autopilotGoalNext(project string, list projectTaskList, open []crewPanelProjectTask) string {
	if !featureflags.On(autopilotGoalsFlag) || list.mode() == "off" || len(open) == 0 {
		return ""
	}
	active := 0
	for _, g := range list.Goals {
		if g.State == "" {
			active++
		}
	}
	noFinish := 0
	for _, t := range open {
		if !t.Done && t.DoneWhen == "" && !t.Yours {
			noFinish++
		}
	}
	parts := []string{}
	if active == 0 {
		parts = append(parts, "No goals yet: propose 1-3 from the work you see (task_settings goal {name, done_when or target, due, proposed: true}), each with one task_add {title: \"Approve goal: <name>\", goal_id, waiting: \"Work toward this goal?\", choices: [\"Approve\", \"Not now\"]}; then give tasks their goal_id.")
	}
	if noFinish > 0 {
		parts = append(parts, fmt.Sprintf("%d open task(s) have no done_when: add the finish line the agent can check itself.", noFinish))
	}
	logOnChange("autopilot_goals|"+project, "[AUTOPILOT] event=goal_nudge project=%s active_goals=%d open=%d no_done_when=%d", project, active, len(open), noFinish)
	return strings.Join(parts, " ")
}
