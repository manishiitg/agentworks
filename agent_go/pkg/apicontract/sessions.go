package apicontract

import (
	"time"

	"github.com/invopop/jsonschema"
)

// RuntimePhase is the coordinator's normalized lifecycle vocabulary exposed by
// every session-facing runtime API.
type RuntimePhase string

const (
	RuntimePhaseCanceled  RuntimePhase = "canceled"
	RuntimePhaseCompleted RuntimePhase = "completed"
	RuntimePhaseFailed    RuntimePhase = "failed"
	RuntimePhaseIdle      RuntimePhase = "idle"
	RuntimePhaseRunning   RuntimePhase = "running"
	RuntimePhaseStarting  RuntimePhase = "starting"
	RuntimePhaseWaiting   RuntimePhase = "waiting"
)

// AllRuntimePhases returns every valid RuntimePhase in deterministic order.
func AllRuntimePhases() []RuntimePhase {
	return []RuntimePhase{
		RuntimePhaseCanceled,
		RuntimePhaseCompleted,
		RuntimePhaseFailed,
		RuntimePhaseIdle,
		RuntimePhaseRunning,
		RuntimePhaseStarting,
		RuntimePhaseWaiting,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (RuntimePhase) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllRuntimePhases()))
	for _, v := range AllRuntimePhases() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "RuntimePhase",
		Type:  "string",
		Enum:  values,
	}
}

// SessionDisplayStatusValue is the collapsed live display status computed from
// a session's authoritative RuntimeSnapshot.
type SessionDisplayStatusValue string

const (
	SessionDisplayBusy    SessionDisplayStatusValue = "busy"
	SessionDisplayIdle    SessionDisplayStatusValue = "idle"
	SessionDisplayStopped SessionDisplayStatusValue = "stopped"
)

// AllSessionDisplayStatuses returns every valid SessionDisplayStatusValue in deterministic order.
func AllSessionDisplayStatuses() []SessionDisplayStatusValue {
	return []SessionDisplayStatusValue{
		SessionDisplayBusy,
		SessionDisplayIdle,
		SessionDisplayStopped,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (SessionDisplayStatusValue) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllSessionDisplayStatuses()))
	for _, v := range AllSessionDisplayStatuses() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "SessionDisplayStatusValue",
		Type:  "string",
		Enum:  values,
	}
}

// RuntimeForegroundSnapshot describes the foreground turn of a session.
type RuntimeForegroundSnapshot struct {
	Busy      bool `json:"busy"`
	HasCancel bool `json:"has_cancel"`
	CanSteer  bool `json:"can_steer"`
	Synthetic bool `json:"synthetic"`
}

// RuntimeChildSnapshot describes one child execution owned by a session.
type RuntimeChildSnapshot struct {
	ExecutionID string     `json:"execution_id"`
	Kind        string     `json:"kind,omitempty"`
	Status      string     `json:"status"`
	StartedAt   time.Time  `json:"started_at"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
}

// RuntimeBackgroundSnapshot describes one background agent owned by a session.
type RuntimeBackgroundSnapshot struct {
	AgentID     string     `json:"agent_id"`
	Status      string     `json:"status"`
	CreatedAt   time.Time  `json:"created_at"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
}

// RuntimeTerminalSnapshot describes one terminal attached to a session.
type RuntimeTerminalSnapshot struct {
	TerminalID  string    `json:"terminal_id"`
	ExecutionID string    `json:"execution_id,omitempty"`
	State       string    `json:"state"`
	Active      bool      `json:"active"`
	HasTmux     bool      `json:"has_tmux"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// RuntimeNextCardOption is one selectable answer on a chat's Summary & next steps card.
type RuntimeNextCardOption struct {
	Text string `json:"text"`
	Goal string `json:"goal,omitempty"`
	Plan string `json:"plan,omitempty"`
}

// RuntimeNextCard is the active Summary & next steps card on the chat's latest reply.
// Omitted when none exists, a newer turn started, or the person dismissed/forwarded it.
type RuntimeNextCard struct {
	EventID  string                  `json:"event_id,omitempty"`
	Summary  string                  `json:"summary,omitempty"`
	Question string                  `json:"question"`
	Options  []RuntimeNextCardOption `json:"options"`
	// Priority is "high" when the agent cannot continue without the person (raises the left-menu Pick badge,
	// Mobile Needs you and a worker's forward to its parent) or "low" for optional follow-ups shown only in the chat.
	Priority string `json:"priority,omitempty"`
	// For names the teammate a high card asks instead of the chat's own person (#8206). The server sends them the
	// question; the chat shows it as waiting on them, and it doesn't raise the chat person's Pick.
	For string `json:"for,omitempty"`
}

// RuntimeSnapshot is the immutable, revisioned session lifecycle read model.
type RuntimeSnapshot struct {
	SessionID        string                      `json:"session_id"`
	Generation       uint64                      `json:"generation"`
	Revision         uint64                      `json:"revision"`
	Phase            RuntimePhase                `json:"phase"`
	Reason           string                      `json:"reason,omitempty"`
	RawSessionStatus string                      `json:"raw_session_status,omitempty"`
	ForegroundTurn   RuntimeForegroundSnapshot   `json:"foreground_turn"`
	ChildExecutions  []RuntimeChildSnapshot      `json:"child_executions,omitempty"`
	BackgroundAgents []RuntimeBackgroundSnapshot `json:"background_agents,omitempty"`
	BackgroundLive   bool                        `json:"background_live"`
	Terminals        []RuntimeTerminalSnapshot   `json:"terminals,omitempty"`
	TerminalBusy     bool                        `json:"terminal_busy"`
	WaitingForUser   bool                        `json:"waiting_for_user"`
	WaitingMessage   string                      `json:"waiting_message,omitempty"`
	// AwaitingFrom names the parent chat a worker chat waits on for an answer (not the person).
	AwaitingFrom string `json:"awaiting_from,omitempty"`
	// ForwardAt is when a worker chat's question waiting on the person goes to its parent (left-menu countdown).
	ForwardAt *time.Time `json:"forward_at,omitempty"`
	// ForwardParent names that parent while a worker's next card counts down (the question card carries its own).
	ForwardParent string `json:"forward_parent,omitempty"`
	// NextCard is the active Summary & next steps card on the chat's latest reply (single source of truth for both
	// the in-chat card and the left-menu "Pick" badge).
	NextCard *RuntimeNextCard `json:"next_card,omitempty"`
	// NextCardWaiting: true only while NextCard is a high-priority card (drives Pick and Mobile Needs you; a low card
	// shows only inside the chat).
	NextCardWaiting bool `json:"next_card_waiting,omitempty"`
	// SilentCompletion is true when the current or most recently completed turn is a pure
	// agent-to-agent turn (no person input), so the left-menu green unread dot stays quiet.
	SilentCompletion bool `json:"silent_completion,omitempty"`
	// LastNotifiableCompletedAt records the latest non-silent completion time so a later
	// silent agent-to-agent turn never hides an older unread reply meant for the person.
	LastNotifiableCompletedAt *time.Time `json:"last_notifiable_completed_at,omitempty"`
	LastProgressAt            time.Time  `json:"last_progress_at"`
	StartedAt                 time.Time  `json:"started_at"`
	CompletedAt               *time.Time `json:"completed_at,omitempty"`
	ObservedAt                time.Time  `json:"observed_at"`
}

// ActiveSession is the wire representation of an active or recently finished
// session returned by GET /api/sessions/active and GET /api/header-summary.
type ActiveSession struct {
	SessionID                   string                    `json:"session_id"`
	ParentSessionID             string                    `json:"parent_session_id,omitempty"`
	SessionKind                 string                    `json:"session_kind,omitempty"`
	AgentMode                   string                    `json:"agent_mode"`
	Status                      string                    `json:"status"`
	LastActivity                time.Time                 `json:"last_activity"`
	CreatedAt                   time.Time                 `json:"created_at"`
	Query                       string                    `json:"query,omitempty"`
	Title                       string                    `json:"title,omitempty"`
	LastLine                    string                    `json:"last_line,omitempty"`
	WorkflowName                string                    `json:"workflow_name,omitempty"`
	WorkflowLabel               string                    `json:"workflow_label,omitempty"`
	WorkspacePath               string                    `json:"workspace_path,omitempty"`
	CrewProjectID               string                    `json:"crew_project_id,omitempty"`
	PresetName                  string                    `json:"preset_name,omitempty"`
	PresetQueryID               string                    `json:"preset_query_id,omitempty"`
	PhaseID                     string                    `json:"phase_id,omitempty"`
	PhaseName                   string                    `json:"phase_name,omitempty"`
	WorkshopMode                string                    `json:"workshop_mode,omitempty"`
	BotPlatform                 string                    `json:"bot_platform,omitempty"`
	TriggeredBy                 string                    `json:"triggered_by,omitempty"`
	TriggeredByLabel            string                    `json:"triggered_by_label,omitempty"`
	LLMGuidance                 string                    `json:"llm_guidance,omitempty"`
	ChatsFolder                 string                    `json:"chats_folder,omitempty"`
	IsSyntheticTurn             bool                      `json:"is_synthetic_turn"`
	HasRunningBackgroundAgents  bool                      `json:"has_running_background_agents,omitempty"`
	RunningBackgroundAgentCount int                       `json:"running_background_agent_count,omitempty"`
	HasRetainedTmuxSession      bool                      `json:"has_retained_tmux_session,omitempty"`
	CurrentExecutionName        string                    `json:"current_execution_name,omitempty"`
	NeedsUserInput              bool                      `json:"needs_user_input,omitempty"`
	WaitingEventType            string                    `json:"waiting_event_type,omitempty"`
	WaitingMessage              string                    `json:"waiting_message,omitempty"`
	WaitingSince                *time.Time                `json:"waiting_since,omitempty"`
	DisplayStatus               SessionDisplayStatusValue `json:"display_status,omitempty"`
	CanSteer                    bool                      `json:"can_steer,omitempty"`
	TurnCount                   int                       `json:"turn_count,omitempty"`
	TotalTokens                 int64                     `json:"total_tokens,omitempty"`
	CostUSD                     float64                   `json:"cost_usd,omitempty"`
	GitBranch                   string                    `json:"git_branch,omitempty"`
	TouchedFilesCount           int                       `json:"touched_files_count,omitempty"`
	StuckReason                 string                    `json:"stuck_reason,omitempty"`
	RuntimeState                *RuntimeSnapshot          `json:"runtime_state,omitempty"`
}

// GetActiveSessionsResponse is the response of GET /api/sessions/active.
type GetActiveSessionsResponse struct {
	ActiveSessions []*ActiveSession `json:"active_sessions"`
	Total          int              `json:"total"`
}

// WorkflowScheduleSummary is the header-level workflow schedule count summary.
type WorkflowScheduleSummary struct {
	ScheduledWorkflows int `json:"scheduled_workflows"`
	RunningWorkflows   int `json:"running_workflows"`
	TotalSchedules     int `json:"total_schedules"`
	RunningSchedules   int `json:"running_schedules"`
}

// HeaderSummaryResponse is the response of GET /api/header-summary.
type HeaderSummaryResponse struct {
	ActiveSessions  []*ActiveSession        `json:"active_sessions"`
	Total           int                     `json:"total"`
	ScheduleSummary WorkflowScheduleSummary `json:"schedule_summary"`
}

// SessionsSchema is the root container reflected by cmd/schema-gen into
// agent_go/schemas/sessions.schema.json -> frontend/src/generated/sessions.ts.
type SessionsSchema struct {
	RuntimePhase            RuntimePhase              `json:"runtime_phase"`
	DisplayStatus           SessionDisplayStatusValue `json:"display_status"`
	ForegroundSnapshot      RuntimeForegroundSnapshot `json:"foreground_snapshot"`
	ChildSnapshot           RuntimeChildSnapshot      `json:"child_snapshot"`
	BackgroundSnapshot      RuntimeBackgroundSnapshot `json:"background_snapshot"`
	TerminalSnapshot        RuntimeTerminalSnapshot   `json:"terminal_snapshot"`
	RuntimeSnapshot         RuntimeSnapshot           `json:"runtime_snapshot"`
	ActiveSession           ActiveSession             `json:"active_session"`
	GetActiveSessions       GetActiveSessionsResponse `json:"get_active_sessions"`
	WorkflowScheduleSummary WorkflowScheduleSummary   `json:"workflow_schedule_summary"`
	HeaderSummary           HeaderSummaryResponse     `json:"header_summary"`
	ChatAccessMode          ChatAccessMode            `json:"chat_access_mode"`
	ChatReplyStyle          ChatReplyStyle            `json:"chat_reply_style"`
	ChatUnrelatedTask       ChatUnrelatedTask         `json:"chat_unrelated_task"`
	ChatUsageLimit          ChatUsageLimit            `json:"chat_usage_limit"`
	ChatContextSwitch       ChatContextSwitch         `json:"chat_context_switch"`
	ChatAccessOption        ChatAccessOption          `json:"chat_access_option"`
	ChatAccessView          ChatAccessView            `json:"chat_access_view"`
	ChatRepliesView         ChatRepliesView           `json:"chat_replies_view"`
	ChatMessageLimitTurn    ChatMessageLimitTurn      `json:"chat_message_limit_turn"`
	ChatMessageLimitView    ChatMessageLimitView      `json:"chat_message_limit_view"`
	ChatWorkerView          ChatWorkerView            `json:"chat_worker_view"`
	ChatModelSwitchView     ChatModelSwitchView       `json:"chat_model_switch_view"`
	ChatContextPart         ChatContextPart           `json:"chat_context_part"`
	ChatContextPartItem     ChatContextPartItem       `json:"chat_context_part_item"`
	ChatContextPartResponse ChatContextPartResponse   `json:"chat_context_part_response"`
	ChatContextTokens       ChatContextTokens         `json:"chat_context_tokens"`
	ChatContextModelCost    ChatContextModelCost      `json:"chat_context_model_cost"`
	ChatContextCostPeriod   ChatContextCostPeriod     `json:"chat_context_cost_period"`
	ChatContextCost         ChatContextCost           `json:"chat_context_cost"`
	ChatContextView         ChatContextView           `json:"chat_context_view"`
	ChatContextResponse     ChatContextResponse       `json:"chat_context_response"`
}

// --- Chat context (GET/POST /api/chat-context, GET /api/chat-context/part) ---

type ChatAccessMode string

const (
	ChatAccessModeProject    ChatAccessMode = "project"
	ChatAccessModeAutoReview ChatAccessMode = "auto_review"
)

func (ChatAccessMode) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Title: "ChatAccessMode",
		Type:  "string",
		Enum:  []any{string(ChatAccessModeProject), string(ChatAccessModeAutoReview)},
	}
}

type ChatReplyStyle string

const (
	ChatReplyStyleDefault     ChatReplyStyle = "default"
	ChatReplyStyleConcise     ChatReplyStyle = "concise"
	ChatReplyStyleExplanatory ChatReplyStyle = "explanatory"
	ChatReplyStyleLearning    ChatReplyStyle = "learning"
	ChatReplyStyleProactive   ChatReplyStyle = "proactive"
)

func (ChatReplyStyle) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Title: "ChatReplyStyle",
		Type:  "string",
		Enum: []any{
			string(ChatReplyStyleDefault),
			string(ChatReplyStyleConcise),
			string(ChatReplyStyleExplanatory),
			string(ChatReplyStyleLearning),
			string(ChatReplyStyleProactive),
		},
	}
}

type ChatUnrelatedTask string

const (
	ChatUnrelatedTaskAsk    ChatUnrelatedTask = "ask"
	ChatUnrelatedTaskNewTab ChatUnrelatedTask = "new_tab"
	ChatUnrelatedTaskHere   ChatUnrelatedTask = "here"
)

func (ChatUnrelatedTask) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Title: "ChatUnrelatedTask",
		Type:  "string",
		Enum: []any{
			string(ChatUnrelatedTaskAsk),
			string(ChatUnrelatedTaskNewTab),
			string(ChatUnrelatedTaskHere),
		},
	}
}

type ChatUsageLimit struct {
	Label       string  `json:"label"`
	UsedPercent float64 `json:"used_percent"`
	ResetsAt    string  `json:"resets_at,omitempty"`
	PaceLabel   string  `json:"pace_label,omitempty"`
	PaceTone    string  `json:"pace_tone,omitempty" jsonschema:"enum=fast,enum=hot"`
}

type ChatContextSwitch struct {
	On bool `json:"on"`
}

type ChatAccessOption struct {
	Mode      ChatAccessMode `json:"mode"`
	Available bool           `json:"available"`
	Why       string         `json:"why,omitempty"`
}

type ChatAccessView struct {
	Mode        ChatAccessMode     `json:"mode"`
	Effective   ChatAccessMode     `json:"effective"`
	Options     []ChatAccessOption `json:"options"`
	OnServer    bool               `json:"on_server,omitempty"`
	MachineKind string             `json:"machine_kind,omitempty"`
	MachineName string             `json:"machine_name,omitempty"`
}

type ChatRepliesView struct {
	Style          ChatReplyStyle      `json:"style"`
	Styles         []ChatReplyStyle    `json:"styles"`
	NextSteps      bool                `json:"next_steps"`
	UnrelatedTask  ChatUnrelatedTask   `json:"unrelated_task"`
	UnrelatedTasks []ChatUnrelatedTask `json:"unrelated_tasks"`
	GoalPlan       bool                `json:"goal_plan"`
	TrackSteps     bool                `json:"track_steps"`
}

type ChatMessageLimitTurn struct {
	USD       float64 `json:"usd"`
	Steps     int     `json:"steps"`
	Paused    string  `json:"paused,omitempty" jsonschema:"enum=usd,enum=steps"`
	USDLimit  float64 `json:"usd_limit"`
	StepLimit int     `json:"step_limit"`
	Once      bool    `json:"once,omitempty"`
}

type ChatMessageLimitView struct {
	USD       float64               `json:"usd"`
	Steps     int                   `json:"steps"`
	StepsOnly bool                  `json:"steps_only,omitempty"`
	Turn      *ChatMessageLimitTurn `json:"turn,omitempty"`
}

type ChatWorkerView struct {
	On     bool   `json:"on"`
	Parent string `json:"parent"`
	// ForwardMinutes is how long its questions wait on the person before going to the parent; 0 is off.
	ForwardMinutes int `json:"forward_minutes"`
}

type ChatModelSwitchView struct {
	Label   string `json:"label"`
	Compact bool   `json:"compact,omitempty"`
	Stage   string `json:"stage" jsonschema:"enum=waiting,enum=compacting,enum=failed"`
	Error   string `json:"error,omitempty"`
}

type ChatContextPart struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Tokens   int    `json:"tokens"`
	Note     string `json:"note,omitempty"`
	Openable bool   `json:"openable,omitempty"`
}

type ChatContextPartItem struct {
	Label  string `json:"label"`
	Text   string `json:"text"`
	Tokens int    `json:"tokens"`
	Count  int    `json:"count,omitempty"`
}

type ChatContextPartResponse struct {
	Items []ChatContextPartItem `json:"items"`
	Note  string                `json:"note,omitempty"`
}

type ChatContextTokens struct {
	NewInput   int64 `json:"new_input"`
	CacheRead  int64 `json:"cache_read"`
	CacheWrite int64 `json:"cache_write"`
	Output     int64 `json:"output"`
	Thinking   int64 `json:"thinking"`
}

type ChatContextModelCost struct {
	Model         string            `json:"model"`
	Provider      string            `json:"provider"`
	Name          string            `json:"name,omitempty"`
	App           string            `json:"app,omitempty"`
	USD           float64           `json:"usd"`
	Calls         int               `json:"calls"`
	Tokens        ChatContextTokens `json:"tokens"`
	CacheSavedUSD float64           `json:"cache_saved_usd,omitempty"`
}

type ChatContextCostPeriod struct {
	Providers     []string               `json:"providers"`
	Apps          []string               `json:"apps,omitempty"`
	From          time.Time              `json:"from"`
	To            time.Time              `json:"to"`
	TotalUSD      float64                `json:"total_usd"`
	HelperUSD     float64                `json:"helper_usd"`
	Calls         int                    `json:"calls"`
	Tokens        ChatContextTokens      `json:"tokens"`
	Models        []ChatContextModelCost `json:"models"`
	CachePercent  int                    `json:"cache_percent"`
	CacheSavedUSD float64                `json:"cache_saved_usd,omitempty"`
	UnpricedCalls int                    `json:"unpriced_calls"`
}

type ChatContextCost struct {
	TotalUSD      float64                `json:"total_usd"`
	Current       ChatContextCostPeriod  `json:"current"`
	Earlier       *ChatContextCostPeriod `json:"earlier,omitempty"`
	Basis         string                 `json:"basis" jsonschema:"enum=actual,enum=estimate,enum=mixed"`
	UnpricedCalls int                    `json:"unpriced_calls"`
	TodayUSD      float64                `json:"today_usd"`
}

type ChatContextView struct {
	SessionID        string                `json:"session_id"`
	UsedTokens       int                   `json:"used_tokens,omitempty"`
	WindowTokens     int                   `json:"window_tokens,omitempty"`
	AutoCompactAt    int                   `json:"auto_compact_at,omitempty"`
	AutoCompactNote  string                `json:"auto_compact_note,omitempty"`
	AccountLabel     string                `json:"account_label,omitempty"`
	AccountBilling   string                `json:"account_billing,omitempty" jsonschema:"enum=api_key,enum=subscription"`
	AccountSpend     *AccountSpend         `json:"account_spend,omitempty"`
	Limits           []ChatUsageLimit      `json:"limits,omitempty"`
	LimitsNote       string                `json:"limits_note,omitempty"`
	IdleCompaction   *ChatContextSwitch    `json:"idle_compaction,omitempty"`
	Access           *ChatAccessView       `json:"access,omitempty"`
	Replies          *ChatRepliesView      `json:"replies,omitempty"`
	MessageLimit     *ChatMessageLimitView `json:"message_limit,omitempty"`
	Worker           *ChatWorkerView       `json:"worker,omitempty"`
	CanCompact       bool                  `json:"can_compact"`
	CanNewChat       bool                  `json:"can_new_chat"`
	Hint             string                `json:"idle_compaction_hint,omitempty"`
	CompactEarly     *ChatContextSwitch    `json:"compact_early,omitempty"`
	CompactEarlyHint string                `json:"compact_early_hint,omitempty"`
	SwitchNote       string                `json:"switch_note,omitempty"`
	SlackWorkspace   string                `json:"slack_workspace,omitempty"`
	GoogleAccount    string                `json:"google_account,omitempty"`
	ModelSwitch      *ChatModelSwitchView  `json:"model_switch,omitempty"`
	Cost             *ChatContextCost      `json:"cost,omitempty"`
	TotalOnly        bool                  `json:"total_only,omitempty"`
	Parts            []ChatContextPart     `json:"parts,omitempty"`
}

type ChatContextResponse struct {
	Context        ChatContextView `json:"context"`
	Message        string          `json:"message,omitempty"`
	StarterMessage string          `json:"starter_message,omitempty"`
	Error          string          `json:"error,omitempty"`
}
