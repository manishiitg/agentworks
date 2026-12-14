package apicontract

// WorkspaceLayout is the pane layout saved with a workspace return destination.
type WorkspaceLayout struct {
	ChatOpen        bool    `json:"chat_open"`
	PanelOpen       bool    `json:"panel_open"`
	SplitRatio      float64 `json:"split_ratio"`
	NavigationMode  string  `json:"navigation_mode" jsonschema:"enum=fixed,enum=auto-hide"`
	PreviewDevice   string  `json:"preview_device,omitempty" jsonschema:"enum=mobile,enum=tablet,enum=desktop"`
	FocusedPane     string  `json:"focused_pane,omitempty" jsonschema:"enum=chat,enum=preview"`
	MobilePaneWidth float64 `json:"mobile_pane_width,omitempty"`
}

// WorkspaceChat is the chat restored with a workspace return destination. On
// save only name and view_mode are kept; the server recomputes the rest on GET.
type WorkspaceChat struct {
	Name             string `json:"name,omitempty"`
	ReadOnly         bool   `json:"read_only,omitempty"`
	ExecutionRun     bool   `json:"execution_run,omitempty"`
	ScheduledRun     bool   `json:"scheduled_run,omitempty"`
	ScheduledJobName string `json:"scheduled_job_name,omitempty"`
	BotPlatform      string `json:"bot_platform,omitempty"`
	ViewMode         string `json:"view_mode,omitempty" jsonschema:"enum=formatted,enum=terminal,enum=tree"`
	WorkshopMode     string `json:"workshop_mode,omitempty" jsonschema:"enum=workshop,enum=run"`
	ConversationKey  string `json:"conversation_key,omitempty"`
}

// WorkspaceDestination is one place a person can return to: a product surface,
// optionally a project in it, its view, chat and layout.
type WorkspaceDestination struct {
	WorkspacePath string           `json:"workspace_path,omitempty"`
	Surface       string           `json:"surface" jsonschema:"enum=agentworks,enum=work,enum=mcp-gateway,enum=llm-gateway,enum=knowledgebase,enum=bullpen"`
	ID            string           `json:"id,omitempty"`
	View          string           `json:"view,omitempty"`
	SessionID     string           `json:"session_id,omitempty"`
	Chat          *WorkspaceChat   `json:"chat,omitempty"`
	Layout        *WorkspaceLayout `json:"layout,omitempty"`
}

// WorkspaceReturnState is the JSON returned by GET and PUT /api/workspace-state
// and the record saved in the person's preferences. Note and Destination are
// response-only.
type WorkspaceReturnState struct {
	Version     int                    `json:"version" jsonschema:"enum=1"`
	Revision    uint64                 `json:"revision"`
	Last        *WorkspaceDestination  `json:"last" jsonschema:"nullable"`
	Recent      []WorkspaceDestination `json:"recent"`
	UpdatedAt   string                 `json:"updated_at,omitempty"`
	Note        string                 `json:"note,omitempty"`
	Destination *WorkspaceDestination  `json:"destination,omitempty"`
}

// WorkspaceReturnSaveRequest is the request body for PUT /api/workspace-state.
type WorkspaceReturnSaveRequest struct {
	Version  int                   `json:"version" jsonschema:"enum=1"`
	Revision uint64                `json:"revision"`
	Last     *WorkspaceDestination `json:"last"`
}

// WorkspaceReturnSchema is the root schema container exported to workspace-return.schema.json.
type WorkspaceReturnSchema struct {
	Chat        WorkspaceChat              `json:"chat"`
	Destination WorkspaceDestination       `json:"destination"`
	Layout      WorkspaceLayout            `json:"layout"`
	SaveRequest WorkspaceReturnSaveRequest `json:"save_request"`
	State       WorkspaceReturnState       `json:"state"`
}
