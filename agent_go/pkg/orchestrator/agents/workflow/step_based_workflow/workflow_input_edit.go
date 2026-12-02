package step_based_workflow

import "encoding/json"

// WorkflowToolDefinition describes a saved input or entry-point operation.
type WorkflowToolDefinition struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
}
