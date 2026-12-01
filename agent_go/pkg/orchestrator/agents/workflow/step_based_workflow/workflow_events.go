package step_based_workflow

import (
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/orchestrator/events"
	baseevents "github.com/manishiitg/mcpagent/events"
)

type RoutingResponseEvent = events.RoutingResponseEvent
type RoutingRouteEvent = events.RoutingRouteEvent
type RoutingEvaluatedEvent = events.RoutingEvaluatedEvent
type StepTokenUsageEvent = events.StepTokenUsageEvent

var NewStepTokenUsageEvent = events.NewStepTokenUsageEvent

type PreValidationCompletedEvent = events.PreValidationCompletedEvent
type FileCheckResultForEvent = events.FileCheckResultForEvent
type JSONCheckResultForEvent = events.JSONCheckResultForEvent
type ValidationErrorForEvent = events.ValidationErrorForEvent

// AgentRouteSelectedEvent represents when the todo task orchestrator selects a route/sub-agent
type AgentRouteSelectedEvent struct {
	baseevents.BaseEventData
	StepIndex              int    `json:"step_index"`
	StepPath               string `json:"step_path"`
	StepID                 string `json:"step_id"`
	StepTitle              string `json:"step_title"`
	Iteration              int    `json:"iteration"`
	NextAction             string `json:"next_action"`                         // "delegate", "complete", "continue"
	SelectedRouteID        string `json:"selected_route_id,omitempty"`         // Route ID if predefined agent selected
	SelectedRouteName      string `json:"selected_route_name,omitempty"`       // Route name if predefined agent selected
	UseGenericAgent        bool   `json:"use_generic_agent"`                   // True if generic agent selected
	TodoIDToExecute        string `json:"todo_id_to_execute,omitempty"`        // Todo item being worked on
	TodoTitle              string `json:"todo_title,omitempty"`                // Title of the todo item
	InstructionsToSubAgent string `json:"instructions_to_sub_agent,omitempty"` // Instructions given to sub-agent
	SelectionReasoning     string `json:"selection_reasoning,omitempty"`       // Why this route was selected
	AllTasksComplete       bool   `json:"all_tasks_complete"`                  // Whether all tasks are complete
	ProgressSummary        string `json:"progress_summary,omitempty"`          // Summary of progress
	Model                  string `json:"model,omitempty"`                     // LLM model used for this decision
	PreferredTier          int    `json:"preferred_tier,omitempty"`            // LLM tier chosen (1=High, 2=Medium, 3=Low)
	PreferredTierLabel     string `json:"preferred_tier_label,omitempty"`      // Human-readable tier label
}

func (e *AgentRouteSelectedEvent) GetEventType() baseevents.EventType {
	return events.AgentRouteSelected
}

// AgentStepCompletedEvent represents when the entire todo task step is completed
type AgentStepCompletedEvent struct {
	baseevents.BaseEventData
	StepIndex        int    `json:"step_index"`
	StepPath         string `json:"step_path"`
	StepID           string `json:"step_id"`
	StepTitle        string `json:"step_title"`
	TotalIterations  int    `json:"total_iterations"`
	TotalTodosCount  int    `json:"total_todos_count"`
	CompletedCount   int    `json:"completed_count"`
	CompletionReason string `json:"completion_reason,omitempty"`
	NextStepID       string `json:"next_step_id,omitempty"`
}

func (e *AgentStepCompletedEvent) GetEventType() baseevents.EventType {
	return events.AgentStepCompleted
}
