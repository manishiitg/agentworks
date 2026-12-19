package apicontract

import "time"

// CrewFunctionProgress is one progress note a running function call posted.
type CrewFunctionProgress struct {
	At      time.Time `json:"at"`
	Message string    `json:"message"`
	Percent *float64  `json:"percent,omitempty"`
}

// CrewFunctionFile is one file a function call returned.
type CrewFunctionFile struct {
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	MIMEType string `json:"mime_type"`
}

// CrewFunction is one function a project offers, as the Functions tab lists it.
type CrewFunction struct {
	Name         string         `json:"name"`
	Description  string         `json:"description,omitempty"`
	InputSchema  map[string]any `json:"input_schema,omitempty"`
	ResultSchema map[string]any `json:"result_schema,omitempty"`
	Instructions string         `json:"instructions,omitempty"`
	CreatedBy    string         `json:"created_by,omitempty"`
	CreatedAt    time.Time      `json:"created_at"`
	UpdatedAt    time.Time      `json:"updated_at"`
	TriggerID    string         `json:"trigger_id,omitempty"`
	// Execution is "tab" (default, also when empty) or "new" (a new chat for every call).
	Execution string `json:"execution,omitempty"`
	Agent     string `json:"agent,omitempty"`
	// RequireApproval pauses calls from non-maintainers and asks maintainers via Needs you before running.
	RequireApproval bool `json:"require_approval,omitempty"`
	// Implicit marks a function the project offers without declaring it (its built-in ask).
	Implicit bool `json:"implicit,omitempty"`
}

// CrewFunctionPatchRequest is PATCH /api/crew-functions/{name}: maintainer updates to function settings.
type CrewFunctionPatchRequest struct {
	RequireApproval *bool `json:"require_approval,omitempty"`
}

// CrewFunctionCall is one recent call to a project's function.
type CrewFunctionCall struct {
	CallID            string                 `json:"call_id"`
	Function          string                 `json:"function"`
	CallerKind        string                 `json:"caller_kind"`
	CallerLabel       string                 `json:"caller_label"`
	Status            string                 `json:"status"`
	LatestProgress    *CrewFunctionProgress  `json:"latest_progress,omitempty"`
	Progress          []CrewFunctionProgress `json:"progress,omitempty"`
	Result            any                    `json:"result,omitempty"`
	Answer            string                 `json:"answer,omitempty"`
	Files             []CrewFunctionFile     `json:"files,omitempty"`
	IsolatedExecution bool                   `json:"isolated_execution,omitempty"`
	Error             string                 `json:"error,omitempty"`
	StartedAt         time.Time              `json:"started_at"`
	FinishedAt        *time.Time             `json:"finished_at,omitempty"`
}

// CrewFunctionsResponse is GET /api/crew-functions: the project's functions, its recent calls, and whether the
// caller may change them.
type CrewFunctionsResponse struct {
	CanManage bool               `json:"can_manage"`
	Functions []CrewFunction     `json:"functions"`
	Calls     []CrewFunctionCall `json:"calls"`
}

// CrewFunctionsSchema is the schema-gen root for the Functions tab wire contract.
type CrewFunctionsSchema struct {
	Response CrewFunctionsResponse `json:"response"`
}
