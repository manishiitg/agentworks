package server

import (
	"context"
)

// Only the last runtime selection and dependency counts are portable hints.
// A connection ID belongs to its own installation, not to the next agent.
type agentRequirements struct {
	connection string   // source only
	selected   []string // source only
	Provider   string   `json:"last_provider,omitempty"`
	Model      string   `json:"last_model,omitempty"`
	Effort     string   `json:"last_effort,omitempty"`
	MCPs       int      `json:"selected_servers"`
	Skills     int      `json:"selected_skills"`
}

func requirementsFromChat(r ProductConversationRecord) agentRequirements {
	return agentRequirements{selected: r.SelectedSkills, connection: r.ConnectionID, Provider: r.Provider, Model: r.ModelID, Effort: r.ReasoningEffort,
		MCPs: len(r.EnabledServers), Skills: len(r.SelectedSkills)}
}

// A place can offer a provider without having the source subscription, model
// or project access. Never treat the place's suggested account as a match.
type agentDestinationReport struct {
	AccountScope        string `json:"account_scope,omitempty"`
	AccountReason       string `json:"account_reason"`
	model               *destinationModel
	Source              agentRequirements         `json:"source"`
	ProviderState       string                    `json:"provider_at_destination"`
	SameAccountVerified bool                      `json:"same_account_verified"`
	AutomationState     string                    `json:"automation_state"`
	Staying             *agentAutomationInventory `json:"staying_at_source,omitempty"`
}

type agentAutomationInventory struct {
	StayingReasons  map[string]int `json:"not_movable_by_reason,omitempty"`
	ReviewSlack     []string       `json:"slack_watch_ids_for_review,omitempty"`
	MovablePR       []string       `json:"movable_pr_watch_ids,omitempty"`
	Movable         []string       `json:"movable_timer_ids,omitempty"`
	Schedules       int            `json:"schedules"`
	Watchers        int            `json:"watchers"`
	PausedSchedules int            `json:"paused_schedules"`
	PausedWatchers  int            `json:"paused_watchers"`
}

func chatAutomationInventory(jobs []productScheduleJob) agentAutomationInventory {
	var out agentAutomationInventory
	for _, job := range jobs {
		s := job.Effective()
		if portablePRWatch(s) {
			out.MovablePR = append(out.MovablePR, s.ID)
		} else if portableSlackWatch(s) {
			out.ReviewSlack = append(out.ReviewSlack, s.ID)
		} else if portableTimer(s) {
			out.Movable = append(out.Movable, s.ID)
		} else {
			if out.StayingReasons == nil {
				out.StayingReasons = make(map[string]int)
			}
			out.StayingReasons[automationStayReason(s)]++
		}
		switch {
		case s.Condition != nil && s.Enabled:
			out.Watchers++
		case s.Condition != nil:
			out.PausedWatchers++
		case s.Enabled:
			out.Schedules++
		default:
			out.PausedSchedules++
		}
	}
	return out
}

func destinationProviderState(place aiPlaceView, provider string) string {
	if !place.Reachable {
		return "unreachable"
	}
	for _, tool := range place.Tools {
		if tool.Provider == provider {
			return tool.State
		}
	}
	return "unknown"
}

// Same-person planning only, after the caller verified source ownership and
// resolved the connection. No setup actions, account switches or timer writes.
func (api *StreamingAPI) agentDestinationCheck(ctx context.Context, user string, conn desktopConnection, root, project, chat string, needs agentRequirements) agentDestinationReport {
	report := agentDestinationReport{Source: needs, ProviderState: "unknown", AutomationState: "unknown"}
	if jobs, err := api.destinationChatJobs(ctx, user, project, chat); err == nil {
		inventory := chatAutomationInventory(jobs)
		report.AutomationState = "remain_at_source"
		report.Staying = &inventory
	}
	api.resolveDestinationAI(ctx, user, conn, &report)
	logOnChange("agent_destination|"+user+"|"+project+"|"+chat+"|"+conn.ID,
		"[AGENT_DESTINATION] event=plan scope=personal user=%s project=%s chat=%s destination=%s provider_state=%s automations=%s reason=%s",
		user, project, chat, conn.ID, report.ProviderState, report.AutomationState, report.AccountReason)
	return report
}
