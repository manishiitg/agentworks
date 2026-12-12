package apicontract

import "github.com/invopop/jsonschema"

// ChatDeliveryMode selects whether a message sent while a turn is active steers
// the running turn or queues behind it.
type ChatDeliveryMode string

const (
	ChatDeliveryModeQueue ChatDeliveryMode = "queue"
	ChatDeliveryModeSteer ChatDeliveryMode = "steer"
)

// AllChatDeliveryModes returns every valid ChatDeliveryMode in deterministic order.
func AllChatDeliveryModes() []ChatDeliveryMode {
	return []ChatDeliveryMode{
		ChatDeliveryModeQueue,
		ChatDeliveryModeSteer,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (ChatDeliveryMode) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllChatDeliveryModes()))
	for _, v := range AllChatDeliveryModes() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "ChatDeliveryMode",
		Type:  "string",
		Enum:  values,
	}
}

// WorkflowContextRefKind identifies whether a composer # reference names a Crew
// project or a standalone workflow.
type WorkflowContextRefKind string

const (
	WorkflowContextRefCrew     WorkflowContextRefKind = "crew"
	WorkflowContextRefWorkflow WorkflowContextRefKind = "workflow"
)

// AllWorkflowContextRefKinds returns every valid WorkflowContextRefKind in deterministic order.
func AllWorkflowContextRefKinds() []WorkflowContextRefKind {
	return []WorkflowContextRefKind{
		WorkflowContextRefCrew,
		WorkflowContextRefWorkflow,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (WorkflowContextRefKind) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllWorkflowContextRefKinds()))
	for _, v := range AllWorkflowContextRefKinds() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "WorkflowContextRefKind",
		Type:  "string",
		Enum:  values,
	}
}

// QueryDeliveryStatus reports how the server routed a submitted message into a
// retained coding-agent CLI or durable turn queue.
type QueryDeliveryStatus string

const (
	QueryDeliveryNextTurnStarted    QueryDeliveryStatus = "next_turn_started"
	QueryDeliveryQueuedForInjection QueryDeliveryStatus = "queued_for_injection"
	QueryDeliveryQueuedForTurn      QueryDeliveryStatus = "queued_for_turn"
	QueryDeliverySentToCLI          QueryDeliveryStatus = "sent_to_cli"
)

// AllQueryDeliveryStatuses returns every valid QueryDeliveryStatus in deterministic order.
func AllQueryDeliveryStatuses() []QueryDeliveryStatus {
	return []QueryDeliveryStatus{
		QueryDeliveryNextTurnStarted,
		QueryDeliveryQueuedForInjection,
		QueryDeliveryQueuedForTurn,
		QueryDeliverySentToCLI,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (QueryDeliveryStatus) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllQueryDeliveryStatuses()))
	for _, v := range AllQueryDeliveryStatuses() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "QueryDeliveryStatus",
		Type:  "string",
		Enum:  values,
	}
}

// PendingChatAttachment names a file upload planned for a chat message before
// its bytes finish transferring.
type PendingChatAttachment struct {
	Hash string `json:"hash"`
	Name string `json:"name"`
}

// WorkflowContextRef is one # project/workflow reference as picked in the composer.
type WorkflowContextRef struct {
	Path  string                 `json:"path"`
	Label string                 `json:"label"`
	Kind  WorkflowContextRefKind `json:"kind,omitempty"`
}

// AgentContextRef is an agent picked from the composer's # menu.
type AgentContextRef struct {
	Target    string `json:"target"`
	Label     string `json:"label,omitempty"`
	ProjectID string `json:"project_id,omitempty"`
}

// LaptopConnectionTarget identifies a connected Mac device and optional resource.
type LaptopConnectionTarget struct {
	DeviceID   string `json:"device_id"`
	ResourceID string `json:"resource_id,omitempty"`
}

// AgentProfileChatRequest is the body of POST /api/agent-profiles/{id}/chat.
type AgentProfileChatRequest struct {
	RequestedSkillID        string                  `json:"requested_skill_id,omitempty"`
	PlanMode                bool                    `json:"plan_mode,omitempty"`
	PendingAttachments      []PendingChatAttachment `json:"pending_attachments,omitempty"`
	DeliveryMode            ChatDeliveryMode        `json:"delivery_mode,omitempty"`
	LaptopConnection        *LaptopConnectionTarget `json:"laptop_connection,omitempty"`
	ConnectionID            string                  `json:"connection_id,omitempty"`
	Message                 string                  `json:"message"`
	ConversationKey         string                  `json:"conversation_key,omitempty"`
	Engine                  string                  `json:"engine,omitempty"`
	ModelID                 string                  `json:"model_id,omitempty"`
	ReasoningEffort         string                  `json:"reasoning_effort,omitempty"`
	EnabledServers          []string                `json:"enabled_servers,omitempty"`
	SelectedSkills          []string                `json:"selected_skills,omitempty"`
	WorkflowContextPaths    []string                `json:"workflow_context_paths,omitempty"`
	WorkflowContextRefs     []WorkflowContextRef    `json:"workflow_context_refs,omitempty"`
	AgentContextRefs        []AgentContextRef       `json:"agent_context_refs,omitempty"`
	KnowledgebaseFolderPath *string                 `json:"knowledgebase_folder_path,omitempty"`
}

// AgentProfileConversationRequest is the body of agent-profile conversation
// lifecycle routes (resume, new, switch, remove).
type AgentProfileConversationRequest struct {
	RequestedAgent      string            `json:"requested_agent,omitempty"`
	PreviewRemoval      bool              `json:"preview_removal,omitempty"`
	RemovalConfirmation string            `json:"removal_confirmation,omitempty"`
	RemovalChoices      map[string]string `json:"removal_choices,omitempty"`
	ConversationKey     string            `json:"conversation_key,omitempty"`
	ResourceID          string            `json:"resource_id,omitempty"`
	SessionID           string            `json:"session_id,omitempty"`
	Name                string            `json:"name,omitempty"`
	OpenedFrom          string            `json:"opened_from,omitempty"`
	// Trigger says why a chat is opened, for the server log; "new_agent" also reuses the person's empty chat.
	Trigger string `json:"trigger,omitempty"`
}

// AgentProfileConversationResponse is the response of agent-profile conversation
// lifecycle routes (resume, new, switch).
type AgentProfileConversationResponse struct {
	ChooseAgent     bool                `json:"choose_agent,omitempty"`
	ChatLocation    SidebarChatLocation `json:"chat_location,omitempty"`
	ModelID         string              `json:"model_id,omitempty"`
	ReasoningEffort string              `json:"reasoning_effort,omitempty"`
	TabOwnerID      string              `json:"tab_owner_id,omitempty"`
	TabOwnerName    string              `json:"tab_owner_name,omitempty"`
	CanWrite        bool                `json:"can_write"`
	IsDefaultAgent  bool                `json:"is_default_agent,omitempty"`
	ConversationID  string              `json:"conversation_id"`
	ConversationKey string              `json:"conversation_key"`
	SessionID       string              `json:"session_id"`
	Provider        string              `json:"provider,omitempty"`
	ConnectionID    string              `json:"connection_id,omitempty"`
}

// QueryResponse is the response of POST /api/query and POST /api/agent-profiles/{id}/chat.
type QueryResponse struct {
	QueryID           string              `json:"query_id"`
	SessionID         string              `json:"session_id"`
	Status            string              `json:"status"`
	Message           string              `json:"message,omitempty"`
	OmittedContext    int                 `json:"omitted_context,omitempty"`
	DeliveryStatus    QueryDeliveryStatus `json:"delivery_status,omitempty"`
	Provider          string              `json:"provider,omitempty"`
	DeliveryTransport string              `json:"delivery_transport,omitempty"`
	DeliverySource    string              `json:"delivery_source,omitempty"`
	MessageID         string              `json:"message_id,omitempty"`
	QueuePosition     int                 `json:"queue_position,omitempty"`
	SubmissionID      string              `json:"submission_id,omitempty"`
	ServerReceivedAt  string              `json:"server_received_at,omitempty"`
	CLIAcceptedAt     string              `json:"cli_accepted_at,omitempty"`
	ServerToCLIMs     float64             `json:"server_to_cli_ms,omitempty"`
}

// CodingAgentQuestionAnswerInput is one answered question inside a coding-agent
// clarification or approval prompt.
type CodingAgentQuestionAnswerInput struct {
	ID             string   `json:"id"`
	SelectedLabels []string `json:"selected_labels"`
	SelectedLabel  string   `json:"selected_label,omitempty"`
	OtherText      string   `json:"other_text,omitempty"`
}

// CodingAgentQuestionAnswerRequest is the body of
// POST /api/sessions/{session_id}/coding-agent-question/answer.
type CodingAgentQuestionAnswerRequest struct {
	Provider string                           `json:"provider"`
	PromptID string                           `json:"prompt_id"`
	Auto     bool                             `json:"auto,omitempty"`
	Answers  []CodingAgentQuestionAnswerInput `json:"answers"`
}

// CodingAgentQuestionAnswerResponse is the response of
// POST /api/sessions/{session_id}/coding-agent-question/answer.
type CodingAgentQuestionAnswerResponse struct {
	Success  bool   `json:"success"`
	PromptID string `json:"prompt_id"`
}

// ChatSubmitSchema is the root container reflected by cmd/schema-gen into
// agent_go/schemas/chat-submit.schema.json -> frontend/src/generated/chat-submit.ts.
type ChatSubmitSchema struct {
	DeliveryMode                     ChatDeliveryMode                  `json:"delivery_mode"`
	WorkflowContextRefKind           WorkflowContextRefKind            `json:"workflow_context_ref_kind"`
	QueryDeliveryStatus              QueryDeliveryStatus               `json:"query_delivery_status"`
	PendingChatAttachment            PendingChatAttachment             `json:"pending_chat_attachment"`
	WorkflowContextRef               WorkflowContextRef                `json:"workflow_context_ref"`
	AgentContextRef                  AgentContextRef                   `json:"agent_context_ref"`
	LaptopConnectionTarget           LaptopConnectionTarget            `json:"laptop_connection_target"`
	AgentProfileChatRequest          AgentProfileChatRequest           `json:"agent_profile_chat_request"`
	AgentProfileConversationRequest  AgentProfileConversationRequest   `json:"agent_profile_conversation_request"`
	AgentProfileConversationResponse AgentProfileConversationResponse  `json:"agent_profile_conversation_response"`
	QueryResponse                    QueryResponse                     `json:"query_response"`
	CodingAgentQuestionAnswerInput   CodingAgentQuestionAnswerInput    `json:"coding_agent_question_answer_input"`
	CodingAgentQuestionAnswerRequest CodingAgentQuestionAnswerRequest  `json:"coding_agent_question_answer_request"`
	CodingAgentQuestionAnswerResp    CodingAgentQuestionAnswerResponse `json:"coding_agent_question_answer_response"`
}
