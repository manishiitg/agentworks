package apicontract

import "github.com/invopop/jsonschema"

// CrewTaskStepKind identifies whether a workflow Python @step calls an agent or runs a script.
type CrewTaskStepKind string

const (
	CrewTaskStepKindScript CrewTaskStepKind = "script"
	CrewTaskStepKindAgent  CrewTaskStepKind = "agent"
)

// AllCrewTaskStepKinds returns every valid CrewTaskStepKind in deterministic order.
func AllCrewTaskStepKinds() []CrewTaskStepKind {
	return []CrewTaskStepKind{
		CrewTaskStepKindScript,
		CrewTaskStepKindAgent,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (CrewTaskStepKind) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllCrewTaskStepKinds()))
	for _, v := range AllCrewTaskStepKinds() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "CrewTaskStepKind",
		Type:  "string",
		Enum:  values,
	}
}

// CrewCodeFile describes one visible file in a workflow's code folder.
type CrewCodeFile struct {
	Name  string `json:"name"`
	Size  int    `json:"size"`
	Lines int    `json:"lines"`
}

// CrewCodeFilesResponse is the JSON payload returned by GET /api/crew-code-files.
type CrewCodeFilesResponse struct {
	Files []CrewCodeFile `json:"files"`
}

// CrewRunFileItem describes one output file created by a workflow script run.
type CrewRunFileItem struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// CrewRunFilesResponse is the JSON payload returned by GET /api/crew-run-files.
type CrewRunFilesResponse struct {
	Files []CrewRunFileItem `json:"files"`
}

// CrewTaskStep describes one @step function extracted from a workflow Python file.
type CrewTaskStep struct {
	Title       string           `json:"title"`
	Description string           `json:"description,omitempty"`
	Kind        CrewTaskStepKind `json:"kind"`
	Line        int              `json:"line"`
}

// CrewTaskStepsResponse is the JSON payload returned by GET /api/crew-task-steps.
type CrewTaskStepsResponse struct {
	Files map[string][]CrewTaskStep `json:"files"`
}

// CrewWorkflowUsesItem describes one input, secret key, or app used by a Crew workflow.
type CrewWorkflowUsesItem struct {
	Name  string `json:"name"`
	Value string `json:"value,omitempty"`
	Ready bool   `json:"ready"`
}

// CrewWorkflowUses is the JSON payload returned by GET /api/crew-workflow-uses.
type CrewWorkflowUses struct {
	Place   string                 `json:"place"`
	Inputs  []CrewWorkflowUsesItem `json:"inputs"`
	Presets []string               `json:"presets"`
	Keys    []CrewWorkflowUsesItem `json:"keys"`
	Apps    []CrewWorkflowUsesItem `json:"apps"`
	Skills  []string               `json:"skills"`
}

// CrewInspectionSchema is the root schema container exported to crew-inspection.schema.json.
type CrewInspectionSchema struct {
	CodeFile          CrewCodeFile          `json:"code_file"`
	CodeFilesResponse CrewCodeFilesResponse `json:"code_files_response"`
	RunFile           CrewRunFileItem       `json:"run_file"`
	RunFilesResponse  CrewRunFilesResponse  `json:"run_files_response"`
	TaskStep          CrewTaskStep          `json:"task_step"`
	TaskStepKind      CrewTaskStepKind      `json:"task_step_kind"`
	TaskStepsResponse CrewTaskStepsResponse `json:"task_steps_response"`
	WorkflowUses      CrewWorkflowUses      `json:"workflow_uses"`
	WorkflowUsesItem  CrewWorkflowUsesItem  `json:"workflow_uses_item"`
}
