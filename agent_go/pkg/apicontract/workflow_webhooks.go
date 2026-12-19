package apicontract

import "github.com/invopop/jsonschema"

// WorkflowWebhookAuthMode selects how incoming public workflow webhook deliveries are authenticated.
type WorkflowWebhookAuthMode string

const (
	WorkflowWebhookAuthModeBearer WorkflowWebhookAuthMode = "bearer"
	WorkflowWebhookAuthModeGitHub WorkflowWebhookAuthMode = "github"
	WorkflowWebhookAuthModeNone   WorkflowWebhookAuthMode = ""
)

func AllWorkflowWebhookAuthModes() []WorkflowWebhookAuthMode {
	return []WorkflowWebhookAuthMode{
		WorkflowWebhookAuthModeBearer,
		WorkflowWebhookAuthModeGitHub,
		WorkflowWebhookAuthModeNone,
	}
}

func (WorkflowWebhookAuthMode) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllWorkflowWebhookAuthModes()))
	for _, v := range AllWorkflowWebhookAuthModes() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{Title: "WorkflowWebhookAuthMode", Type: "string", Enum: values}
}

// WorkflowWebhookKind distinguishes public webhooks ("") from internal and callable function triggers.
type WorkflowWebhookKind string

const (
	WorkflowWebhookKindPublic   WorkflowWebhookKind = ""
	WorkflowWebhookKindInternal WorkflowWebhookKind = "internal"
	WorkflowWebhookKindFunction WorkflowWebhookKind = "function"
)

func AllWorkflowWebhookKinds() []WorkflowWebhookKind {
	return []WorkflowWebhookKind{
		WorkflowWebhookKindPublic,
		WorkflowWebhookKindInternal,
		WorkflowWebhookKindFunction,
	}
}

func (WorkflowWebhookKind) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllWorkflowWebhookKinds()))
	for _, v := range AllWorkflowWebhookKinds() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{Title: "WorkflowWebhookKind", Type: "string", Enum: values}
}

// WorkflowTriggerCaller identifies a workflow or project allowed to invoke an internal/function trigger.
type WorkflowTriggerCaller struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	ProfileID string `json:"profile_id,omitempty"`
}

// WorkflowFunctionSpec is the callable contract of a workflow function trigger.
type WorkflowFunctionSpec struct {
	Name            string                  `json:"name"`
	Description     string                  `json:"description,omitempty"`
	Inputs          []string                `json:"inputs,omitempty"`
	AllowedCallers  []WorkflowTriggerCaller `json:"allowed_callers,omitempty"`
	RequireApproval bool                    `json:"require_approval,omitempty"`
}

// WorkflowFunctionInputProperty describes one declared input inside a function trigger's JSON schema.
type WorkflowFunctionInputProperty struct {
	Type        string `json:"type,omitempty"`
	Description string `json:"description,omitempty"`
	Default     any    `json:"default,omitempty"`
}

// WorkflowFunctionInputSchema is the JSON schema summary exposed on function triggers.
type WorkflowFunctionInputSchema struct {
	Type                 string                                   `json:"type,omitempty"`
	Properties           map[string]WorkflowFunctionInputProperty `json:"properties,omitempty"`
	Required             []string                                 `json:"required,omitempty"`
	AdditionalProperties *bool                                    `json:"additionalProperties,omitempty"`
}

// WebhookValueMapping maps an incoming JSON path value to a bounded set of owner-configured values.
type WebhookValueMapping struct {
	Source  string            `json:"source"`
	Values  map[string]string `json:"values"`
	Default string            `json:"default,omitempty"`
}

// WebhookInputMapping selects an incoming JSON path value for a workflow input variable.
type WebhookInputMapping struct {
	Source  string         `json:"source"`
	Values  map[string]any `json:"values,omitempty"`
	Default any            `json:"default,omitempty"`
}

// WebhookPayloadMappings maps incoming webhook payload fields to workflow routes, steps, or inputs.
type WebhookPayloadMappings struct {
	Group  *WebhookValueMapping           `json:"group,omitempty"`
	Routes map[string]WebhookValueMapping `json:"routes,omitempty"`
	Step   *WebhookValueMapping           `json:"step,omitempty"`
	Inputs map[string]WebhookInputMapping `json:"inputs,omitempty"`
}

// WorkflowAPITrigger is the wire DTO returned for each workflow webhook / function trigger.
type WorkflowAPITrigger struct {
	InputPreset      string                       `json:"input_preset,omitempty"`
	Inputs           map[string]string            `json:"inputs,omitempty"`
	ChatID           string                       `json:"chat_id,omitempty"`
	StepID           string                       `json:"step_id,omitempty"`
	InputMode        string                       `json:"input_mode,omitempty"`
	AllowedVariables []string                     `json:"allowed_variables,omitempty"`
	PayloadMappings  *WebhookPayloadMappings      `json:"payload_mappings,omitempty"`
	ID               string                       `json:"id"`
	Name             string                       `json:"name"`
	Enabled          bool                         `json:"enabled"`
	AuthMode         WorkflowWebhookAuthMode      `json:"auth_mode"`
	Path             string                       `json:"path"`
	RouteSelections  map[string]string            `json:"route_selections"`
	GroupNames       []string                     `json:"group_names,omitempty"`
	MaxConcurrency   int                          `json:"max_concurrency"`
	Secret           string                       `json:"secret,omitempty"`
	Kind             WorkflowWebhookKind          `json:"kind,omitempty"`
	Caller           *WorkflowTriggerCaller       `json:"caller,omitempty"`
	Function         *WorkflowFunctionSpec        `json:"function,omitempty"`
	InputSchema      *WorkflowFunctionInputSchema `json:"input_schema,omitempty"`
	Starts           string                       `json:"starts,omitempty"`
}

// WebhookRouteOption describes one selectable conditional route in a workflow plan.
type WebhookRouteOption struct {
	StepID    string `json:"step_id"`
	StepTitle string `json:"step_title"`
	RouteID   string `json:"route_id"`
	RouteName string `json:"route_name"`
}

// WebhookStepOption describes one selectable target step in a workflow plan.
type WebhookStepOption struct {
	StepID string `json:"step_id"`
	Title  string `json:"title"`
}

// WorkflowWebhookInputDef describes a workflow-declared input variable in GET /api/workflow-webhooks.
type WorkflowWebhookInputDef struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Description string `json:"description"`
	Required    bool   `json:"required"`
}

// WorkflowWebhookChatChoice identifies a project chat destination for a workflow webhook.
type WorkflowWebhookChatChoice struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// APITriggerOptions is the response for GET /api/workflow-webhooks.
type APITriggerOptions struct {
	Triggers          []WorkflowAPITrigger        `json:"triggers"`
	Routes            []WebhookRouteOption        `json:"routes"`
	InputPresets      []string                    `json:"input_presets"`
	DeclaredVariables []string                    `json:"declared_variables"`
	Inputs            []WorkflowWebhookInputDef   `json:"inputs"`
	RouteError        string                      `json:"route_error"`
	Steps             []WebhookStepOption         `json:"steps"`
	ChatChoices       []WorkflowWebhookChatChoice `json:"chat_choices,omitempty"`
}

// APITriggerRequest is the request body for POST/PUT /api/workflow-webhooks.
type APITriggerRequest struct {
	InputPreset      string                  `json:"input_preset,omitempty"`
	Inputs           map[string]string       `json:"inputs,omitempty"`
	ChatID           string                  `json:"chat_id,omitempty"`
	StepID           *string                 `json:"step_id,omitempty"`
	InputMode        string                  `json:"input_mode,omitempty"`
	AllowedVariables []string                `json:"allowed_variables,omitempty"`
	PayloadMappings  *WebhookPayloadMappings `json:"payload_mappings,omitempty"`
	WorkspacePath    string                  `json:"workspace_path"`
	Name             string                  `json:"name"`
	Enabled          bool                    `json:"enabled"`
	AuthMode         WorkflowWebhookAuthMode `json:"auth_mode"`
	RouteSelections  map[string]string       `json:"route_selections"`
	GroupNames       []string                `json:"group_names,omitempty"`
	RotateSecret     bool                    `json:"rotate_secret,omitempty"`
	Kind             WorkflowWebhookKind     `json:"kind,omitempty"`
	Caller           *WorkflowTriggerCaller  `json:"caller,omitempty"`
	Function         *WorkflowFunctionSpec   `json:"function,omitempty"`
}

// WorkflowWebhookPayloadResponse is the response for GET /api/workflow-webhooks/{id}/runs/{run}/payload.
type WorkflowWebhookPayloadResponse struct {
	RawPayload string `json:"raw_payload"`
}

// WorkflowWebhooksSchema is the root schema container for workflow-webhooks.schema.json.
type WorkflowWebhooksSchema struct {
	AuthMode              WorkflowWebhookAuthMode        `json:"auth_mode"`
	Kind                  WorkflowWebhookKind            `json:"kind"`
	TriggerCaller         WorkflowTriggerCaller          `json:"trigger_caller"`
	FunctionSpec          WorkflowFunctionSpec           `json:"function_spec"`
	FunctionInputProperty WorkflowFunctionInputProperty  `json:"function_input_property"`
	FunctionInputSchema   WorkflowFunctionInputSchema    `json:"function_input_schema"`
	ValueMapping          WebhookValueMapping            `json:"value_mapping"`
	InputMapping          WebhookInputMapping            `json:"input_mapping"`
	PayloadMappings       WebhookPayloadMappings         `json:"payload_mappings"`
	APITrigger            WorkflowAPITrigger             `json:"api_trigger"`
	RouteOption           WebhookRouteOption             `json:"route_option"`
	StepOption            WebhookStepOption              `json:"step_option"`
	InputDef              WorkflowWebhookInputDef        `json:"input_def"`
	ChatChoice            WorkflowWebhookChatChoice      `json:"chat_choice"`
	Options               APITriggerOptions              `json:"options"`
	Request               APITriggerRequest              `json:"request"`
	PayloadResponse       WorkflowWebhookPayloadResponse `json:"payload_response"`
}
