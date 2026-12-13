package server

import (
	"context"
	"time"
)

// Only the last runtime selection and dependency counts are portable hints.
// A connection ID belongs to its own installation, not to the next agent.
type agentRequirements struct {
	Provider string `json:"last_provider,omitempty"`
	Model    string `json:"last_model,omitempty"`
	Effort   string `json:"last_effort,omitempty"`
	MCPs     int    `json:"selected_servers"`
	Skills   int    `json:"selected_skills"`
}

func requirementsFromChat(r ProductConversationRecord) agentRequirements {
	return agentRequirements{Provider: r.Provider, Model: r.ModelID, Effort: r.ReasoningEffort,
		MCPs: len(r.EnabledServers), Skills: len(r.SelectedSkills)}
}

// A place can offer a provider without having the source subscription, model
// or project access. Never treat the place's suggested account as a match.
type agentDestinationReport struct {
	Source              agentRequirements         `json:"source"`
	ProviderState       string                    `json:"provider_at_destination"`
	SameAccountVerified bool                      `json:"same_account_verified"`
	AutomationState     string                    `json:"automation_state"`
	Staying             *agentAutomationInventory `json:"staying_at_source,omitempty"`
}

type agentAutomationInventory struct {
	Schedules       int `json:"schedules"`
	Watchers        int `json:"watchers"`
	PausedSchedules int `json:"paused_schedules"`
	PausedWatchers  int `json:"paused_watchers"`
}

// Only this owner's messages going to this exact chat. Other members' timers,
// workflows and automations with independent chats do not follow this agent.
func chatAutomationInventory(manifest productProjectManifest, chat string) agentAutomationInventory {
	var out agentAutomationInventory
	for _, s := range manifest.Schedules {
		if s.RunAs != "" || s.WorkflowID != "" || s.Isolated || s.New {
			continue
		}
		target := firstNonEmptyTrimmed(scheduleChatKey(productScheduleJob{ProjectID: manifest.ID, Schedule: s}), manifest.ID)
		if target != chat {
			continue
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
	manifest := productProjectManifest{ID: project, OwnerID: user}
	if err := loadCrewTimerActions(ctx, root, &manifest); err == nil {
		inventory := chatAutomationInventory(manifest, chat)
		report.AutomationState = "remain_at_source"
		report.Staying = &inventory
	}
	if needs.Provider != "" {
		probe, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		// No local credential inventory is needed to check remote availability.
		report.ProviderState = destinationProviderState(api.buildRemoteAIPlace(probe, user, conn, nil), needs.Provider)
	}
	logOnChange("agent_destination|"+user+"|"+project+"|"+chat+"|"+conn.ID,
		"[AGENT_DESTINATION] event=plan scope=personal user=%s project=%s chat=%s destination=%s provider_state=%s automations=%s reason=inventory_only",
		user, project, chat, conn.ID, report.ProviderState, report.AutomationState)
	return report
}
