package apicontract

import "time"

// Wire shapes of GET /api/workspace/state and GET /api/workflow/active-executions.
// The server keeps its own structs (run_metadata.json is storage); a strict
// round-trip test pins them to these.

// ActiveWorkflowExecution is one running workflow execution from the server's in-memory registry.
type ActiveWorkflowExecution struct {
	QueryID          string           `json:"query_id"`
	SessionID        string           `json:"session_id"`
	Kind             string           `json:"kind,omitempty"`
	PresetQueryID    string           `json:"preset_query_id,omitempty"`
	PresetName       string           `json:"preset_name,omitempty"`
	WorkspacePath    string           `json:"workspace_path"`
	RunFolder        string           `json:"run_folder,omitempty"`
	PhaseID          string           `json:"phase_id,omitempty"`
	PhaseName        string           `json:"phase_name,omitempty"`
	Status           string           `json:"status,omitempty"`
	UserID           string           `json:"user_id,omitempty"`
	Title            string           `json:"title,omitempty"`
	Query            string           `json:"query,omitempty"`
	TriggeredBy      string           `json:"triggered_by"`
	StartedAt        time.Time        `json:"started_at"`
	IsMinimized      bool             `json:"is_minimized,omitempty"`
	MinimizedAt      int64            `json:"minimized_at,omitempty"`
	CurrentStepID    string           `json:"current_step_id,omitempty"`
	CurrentStepTitle string           `json:"current_step_title,omitempty"`
	NeedsUserInput   bool             `json:"needs_user_input,omitempty"`
	WaitingMessage   string           `json:"waiting_message,omitempty"`
	WaitingSince     *time.Time       `json:"waiting_since,omitempty"`
	RuntimeState     *RuntimeSnapshot `json:"runtime_state,omitempty"`
	DisplayStatus    string           `json:"display_status,omitempty"`
}

// ActiveExecutionsResponse is returned by GET /api/workflow/active-executions.
type ActiveExecutionsResponse struct {
	Executions []ActiveWorkflowExecution `json:"executions"`
}

// RunMetadataLLM is the model one role of a run used.
type RunMetadataLLM struct {
	Provider string `json:"provider,omitempty"`
	ModelID  string `json:"model_id,omitempty"`
}

// RunMetadataModels is the model configuration a run used.
type RunMetadataModels struct {
	AllocationMode string          `json:"allocation_mode,omitempty"`
	ExecutionLLM   *RunMetadataLLM `json:"execution_llm,omitempty"`
	BuilderLLM     *RunMetadataLLM `json:"builder_llm,omitempty"`
	Tier1          *RunMetadataLLM `json:"tier_1,omitempty"`
	Tier2          *RunMetadataLLM `json:"tier_2,omitempty"`
	Tier3          *RunMetadataLLM `json:"tier_3,omitempty"`
	TempOverride   *RunMetadataLLM `json:"temp_override,omitempty"`
	TempOverride2  *RunMetadataLLM `json:"temp_override_2,omitempty"`
}

// RunMetadataFailedStep is the Python step a run failed at.
type RunMetadataFailedStep struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// RunPythonAsk is a Crew ask a Python run recorded. Reply bytes stay in answer_file.
type RunPythonAsk struct {
	ID             string `json:"id"`
	Crew           string `json:"crew"`
	Status         string `json:"status"`
	InboxID        string `json:"inbox_id,omitempty"`
	MessageID      string `json:"message_id,omitempty"`
	ReplyMessageID string `json:"reply_message_id,omitempty"`
	Detail         string `json:"detail,omitempty"`
	LogFile        string `json:"log_file,omitempty"`
	AnswerFile     string `json:"answer_file,omitempty"`
}

// RunPythonStep is one @step a Python run recorded.
type RunPythonStep struct {
	ExecutionID   string `json:"execution_id,omitempty"`
	ID            string `json:"id"`
	Name          string `json:"name"`
	SourceCall    string `json:"source_call"`
	StartedAt     string `json:"started_at"`
	CompletedAt   string `json:"completed_at,omitempty"`
	DurationMs    int64  `json:"duration_ms"`
	Status        string `json:"status"`
	Detail        string `json:"detail,omitempty"`
	LogNote       string `json:"log_note"`
	ParallelGroup string `json:"parallel_group,omitempty"`
}

// RunPythonAgent is one agent() call of a Python run and the step it ran in.
type RunPythonAgent struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Provider        string `json:"provider,omitempty"`
	Model           string `json:"model,omitempty"`
	SourceCall      string `json:"source_call,omitempty"`
	StepExecutionID string `json:"step_execution_id,omitempty"`
	StepName        string `json:"step_name,omitempty"`
	ConversationID  string `json:"conversation_id,omitempty"`
	StartedAt       string `json:"started_at"`
	CompletedAt     string `json:"completed_at,omitempty"`
	DurationMs      int64  `json:"duration_ms"`
	Status          string `json:"status"`
	Detail          string `json:"detail,omitempty"`
}

// RunPythonEvidence is a check() or notify() a Python run recorded.
type RunPythonEvidence struct {
	StepExecutionID string `json:"step_execution_id,omitempty"`
	StepName        string `json:"step_name,omitempty"`
	ID              string `json:"id,omitempty"`
	Kind            string `json:"kind" jsonschema:"enum=check,enum=notify"`
	At              string `json:"at"`
	Name            string `json:"name,omitempty"`
	OK              *bool  `json:"ok,omitempty"`
	Detail          string `json:"detail"`
	SourceCall      string `json:"source_call,omitempty"`
}

// RunPythonResumeCall is one call a resumed Python run reused or ran again.
type RunPythonResumeCall struct {
	Key         string  `json:"key"`
	Action      string  `json:"action"`
	Reused      bool    `json:"reused"`
	Reason      string  `json:"reason"`
	SourceCall  string  `json:"source_call"`
	ExecutionID *string `json:"execution_id" jsonschema:"nullable"`
	At          string  `json:"at"`
}

// RunMetadata is the lifecycle record of one run folder.
type RunMetadata struct {
	PythonAsks         map[string]RunPythonAsk   `json:"python_asks,omitempty"`
	CanResume          *bool                     `json:"can_resume,omitempty"`
	SourceSnapshotHash string                    `json:"source_snapshot_hash,omitempty"`
	InputsSnapshotHash string                    `json:"inputs_snapshot_hash,omitempty"`
	ResumeOf           string                    `json:"resume_of,omitempty"`
	Attempts           []map[string]any          `json:"attempts,omitempty"`
	PythonResumeCalls  []RunPythonResumeCall     `json:"python_resume_calls,omitempty"`
	InputPreset        string                    `json:"input_preset,omitempty"`
	ExecutionID        string                    `json:"execution_id,omitempty"`
	PythonSteps        map[string]RunPythonStep  `json:"python_steps,omitempty"`
	PythonAgents       map[string]RunPythonAgent `json:"python_agents,omitempty"`
	PythonEvidence     []RunPythonEvidence       `json:"python_evidence,omitempty"`
	Recovery           map[string]any            `json:"recovery,omitempty"`
	RecoveryHistory    []map[string]any          `json:"recovery_history,omitempty"`
	CreatedAt          time.Time                 `json:"created_at"`
	StartedAt          time.Time                 `json:"started_at,omitempty"`
	CompletedAt        *time.Time                `json:"completed_at,omitempty"`
	DurationMs         *int64                    `json:"duration_ms,omitempty"`
	Status             string                    `json:"status"`
	Warnings           []string                  `json:"warnings,omitempty"`
	TriggeredBy        string                    `json:"triggered_by,omitempty"`
	TriggerLabel       string                    `json:"trigger_label,omitempty"`
	TriggerSource      string                    `json:"trigger_source,omitempty"`
	RunKind            string                    `json:"run_kind,omitempty"`
	ScheduleID         string                    `json:"schedule_id,omitempty"`
	Error              string                    `json:"error,omitempty"`
	FailedStep         *RunMetadataFailedStep    `json:"failed_step,omitempty"`
	Stopped            bool                      `json:"stopped,omitempty"`
	UpdatesTo          string                    `json:"updates_to,omitempty"`
	Models             *RunMetadataModels        `json:"models,omitempty"`
}

// StepProgress is how far a run folder's steps got.
type StepProgress struct {
	CompletedStepIndices []int     `json:"completed_step_indices"`
	TotalSteps           int       `json:"total_steps"`
	LastUpdated          time.Time `json:"last_updated"`
}

// RunFolderInfo is one run folder with its progress and lifecycle record.
type RunFolderInfo struct {
	Name     string        `json:"name"`
	Progress *StepProgress `json:"progress,omitempty"`
	Metadata *RunMetadata  `json:"metadata,omitempty"`
}

// Variable is one workflow input.
type Variable struct {
	Name        string         `json:"name"`
	Value       string         `json:"value"`
	Description string         `json:"description"`
	Type        string         `json:"type,omitempty" jsonschema:"enum=string,enum=integer,enum=number,enum=boolean,enum=object,enum=array"`
	Required    bool           `json:"required,omitempty"`
	Schema      map[string]any `json:"schema,omitempty"`
}

// VariableGroup is a saved set of input values.
type VariableGroup struct {
	Name   string            `json:"name"`
	Values map[string]string `json:"values"`
}

// VariablesManifest is a workflow's inputs (variables/variables.json).
type VariablesManifest struct {
	Variables      []Variable      `json:"variables"`
	Groups         []VariableGroup `json:"groups,omitempty"`
	ExtractionDate string          `json:"extraction_date"`
}

// WorkflowPhaseOption is one option of a workflow phase.
type WorkflowPhaseOption struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Group       string `json:"group"`
	Default     bool   `json:"default"`
}

// WorkflowPhase is one phase of the workflow builder.
type WorkflowPhase struct {
	ID          string                `json:"id"`
	Title       string                `json:"title"`
	Description string                `json:"description"`
	Options     []WorkflowPhaseOption `json:"options,omitempty"`
}

// WorkflowWorkspaceState is the data of GET /api/workspace/state.
type WorkflowWorkspaceState struct {
	RunFolders        []RunFolderInfo           `json:"run_folders"`
	DefaultRunFolder  string                    `json:"default_run_folder"`
	SelectedProgress  *StepProgress             `json:"selected_progress,omitempty"`
	VariablesManifest *VariablesManifest        `json:"variables_manifest,omitempty"`
	Phases            []WorkflowPhase           `json:"phases"`
	ActiveExecutions  []ActiveWorkflowExecution `json:"active_executions,omitempty"`
}

// WorkflowWorkspaceStateResponse is returned by GET /api/workspace/state.
type WorkflowWorkspaceStateResponse struct {
	Success bool                    `json:"success"`
	Data    *WorkflowWorkspaceState `json:"data,omitempty"`
	Error   string                  `json:"error,omitempty"`
}

// RunEvidenceResponse is GET /api/workspace/run-evidence: the checks and notices one run recorded.
type RunEvidenceResponse struct {
	Items []RunPythonEvidence `json:"items"`
}

// WorkflowStateSchema is the root schema container exported to workflow-state.schema.json.
type WorkflowStateSchema struct {
	ActiveExecutions ActiveExecutionsResponse       `json:"active_executions"`
	Response         WorkflowWorkspaceStateResponse `json:"response"`
	RunEvidence      RunEvidenceResponse            `json:"run_evidence"`
}
