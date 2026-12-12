package apicontract

import (
	"time"

	"github.com/invopop/jsonschema"
)

// QueueReason describes why a queued chat message is waiting before dispatch.
type QueueReason string

const (
	QueueReasonProviderLimit QueueReason = "provider_limit"
	QueueReasonRefreshing    QueueReason = "refreshing"
	QueueReasonRunning       QueueReason = "running"
	QueueReasonStarting      QueueReason = "starting"
	QueueReasonWaiting       QueueReason = "waiting"
)

// AllQueueReasons returns every valid QueueReason in deterministic order.
func AllQueueReasons() []QueueReason {
	return []QueueReason{
		QueueReasonProviderLimit,
		QueueReasonRefreshing,
		QueueReasonRunning,
		QueueReasonStarting,
		QueueReasonWaiting,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (QueueReason) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllQueueReasons()))
	for _, v := range AllQueueReasons() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "QueueReason",
		Type:  "string",
		Enum:  values,
	}
}

// UsageLimitRecoveryState describes the server-owned continuation status after
// a chat hits its provider usage limit.
type UsageLimitRecoveryState string

const (
	UsageLimitRecoveryNotScheduled UsageLimitRecoveryState = "not_scheduled"
	UsageLimitRecoveryScheduled    UsageLimitRecoveryState = "scheduled"
	UsageLimitRecoveryStarted      UsageLimitRecoveryState = "started"
	UsageLimitRecoveryUnavailable  UsageLimitRecoveryState = "unavailable"
)

// AllUsageLimitRecoveryStates returns every valid UsageLimitRecoveryState in deterministic order.
func AllUsageLimitRecoveryStates() []UsageLimitRecoveryState {
	return []UsageLimitRecoveryState{
		UsageLimitRecoveryNotScheduled,
		UsageLimitRecoveryScheduled,
		UsageLimitRecoveryStarted,
		UsageLimitRecoveryUnavailable,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (UsageLimitRecoveryState) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllUsageLimitRecoveryStates()))
	for _, v := range AllUsageLimitRecoveryStates() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "UsageLimitRecoveryState",
		Type:  "string",
		Enum:  values,
	}
}

// PendingQueuedMessage is a keyed message waiting in the durable turn queue.
type PendingQueuedMessage struct {
	RequestedSkillID  string         `json:"requested_skill_id,omitempty"`
	WaitingSince      *time.Time     `json:"waiting_since,omitempty"`
	AttachmentPaths   []string       `json:"attachment_paths,omitempty"`
	AttachmentPending bool           `json:"attachment_pending,omitempty"`
	MessageID         string         `json:"message_id"`
	Steering          bool           `json:"steering,omitempty"`
	DeliveryError     string         `json:"delivery_error,omitempty"`
	ClientMessageID   string         `json:"client_message_id"`
	DisplayMetadata   map[string]any `json:"display_metadata,omitempty"`
	Content           string         `json:"content"`
	QueuedAt          time.Time      `json:"queued_at"`
	QueuePosition     int            `json:"queue_position"`
	Refreshing        bool           `json:"refreshing,omitempty"`
	QueueReason       QueueReason    `json:"queue_reason"`
	QueueDetail       string         `json:"queue_detail,omitempty"`
	ShowDetail        bool           `json:"show_detail,omitempty"`
	CanSteer          bool           `json:"can_steer"`
	CanDismiss        bool           `json:"can_dismiss"`
	CanManage         bool           `json:"can_manage"`
	Started           bool           `json:"started,omitempty"`
}

// UsageLimitFallbackAccount is a ready account the server offers on a usage-limit
// failure card so the person can switch and continue in one click.
type UsageLimitFallbackAccount struct {
	Engine       string `json:"engine"`
	Provider     string `json:"provider"`
	ConnectionID string `json:"connection_id"`
	ModelID      string `json:"model_id,omitempty"`
	DisplayName  string `json:"display_name"`
	AccentColor  string `json:"accent_color,omitempty"`
	SameProvider bool   `json:"same_provider,omitempty"`
	QuotaSummary string `json:"quota_summary,omitempty"`
}

// UsageLimitRecoveryStatus is the server projection of a chat's durable
// usage-limit continuation state.
type UsageLimitRecoveryStatus struct {
	State            UsageLimitRecoveryState     `json:"state"`
	EventID          string                      `json:"event_id,omitempty"`
	RetryAt          *time.Time                  `json:"retry_at,omitempty"`
	MessageID        string                      `json:"message_id,omitempty"`
	CanCancel        bool                        `json:"can_cancel"`
	CanSwitch        bool                        `json:"can_switch,omitempty"`
	FallbackAccounts []UsageLimitFallbackAccount `json:"fallback_accounts,omitempty"`
}

// ChatQueueState is the response of GET /api/sessions/{session_id}/queued-messages.
type ChatQueueState struct {
	Messages           []PendingQueuedMessage    `json:"messages"`
	UsageLimitRecovery *UsageLimitRecoveryStatus `json:"usage_limit_recovery,omitempty"`
}

// SSEStatusMessage is sent on the "status" SSE event for a chat session.
type SSEStatusMessage struct {
	SessionStatus              string                    `json:"session_status,omitempty"`
	DisplayStatus              SessionDisplayStatusValue `json:"display_status,omitempty"`
	HasRunningBackgroundAgents bool                      `json:"has_running_background_agents,omitempty"`
	IsSyntheticTurn            bool                      `json:"is_synthetic_turn,omitempty"`
	CanSteer                   bool                      `json:"can_steer,omitempty"`
	RuntimeState               *RuntimeSnapshot          `json:"runtime_state,omitempty"`
}

// SSEEventEnvelope is the wire envelope sent on the "event" SSE event for a
// chat session (frontend narrows events to PollingEvent[]).
type SSEEventEnvelope struct {
	Events                     []any                     `json:"events"`
	SessionStatus              string                    `json:"session_status,omitempty"`
	DisplayStatus              SessionDisplayStatusValue `json:"display_status,omitempty"`
	LastProcessedIndex         int                       `json:"last_processed_index"`
	HasRunningBackgroundAgents bool                      `json:"has_running_background_agents,omitempty"`
	IsSyntheticTurn            bool                      `json:"is_synthetic_turn,omitempty"`
	CanSteer                   bool                      `json:"can_steer,omitempty"`
	CanBackgroundCommand       bool                      `json:"can_background_command,omitempty"`
	RuntimeState               *RuntimeSnapshot          `json:"runtime_state,omitempty"`
}

// GetEventsEnvelope is the wire envelope of GET /api/sessions/{session_id}/events
// (frontend narrows events and native_goal_snapshot to PollingEvent).
type GetEventsEnvelope struct {
	Events                     []any                     `json:"events"`
	HasMore                    bool                      `json:"has_more"`
	SessionID                  string                    `json:"session_id"`
	SessionStatus              string                    `json:"session_status,omitempty"`
	DisplayStatus              SessionDisplayStatusValue `json:"display_status,omitempty"`
	LastProcessedIndex         int                       `json:"last_processed_index"`
	HasRunningBackgroundAgents bool                      `json:"has_running_background_agents,omitempty"`
	IsSyntheticTurn            bool                      `json:"is_synthetic_turn,omitempty"`
	CanSteer                   bool                      `json:"can_steer,omitempty"`
	CanBackgroundCommand       bool                      `json:"can_background_command,omitempty"`
	RuntimeState               *RuntimeSnapshot          `json:"runtime_state,omitempty"`
	OldestSequence             int64                     `json:"oldest_sequence,omitempty"`
	LatestSequence             int64                     `json:"latest_sequence,omitempty"`
	PendingMessages            []PendingQueuedMessage    `json:"pending_messages,omitempty"`
	NativeGoalSnapshot         any                       `json:"native_goal_snapshot,omitempty"`
}

// ChatQueueSchema is the root container reflected by cmd/schema-gen into
// agent_go/schemas/chat-queue.schema.json -> frontend/src/generated/chat-queue.ts.
type ChatQueueSchema struct {
	QueueReason               QueueReason               `json:"queue_reason"`
	UsageLimitRecoveryState   UsageLimitRecoveryState   `json:"usage_limit_recovery_state"`
	PendingQueuedMessage      PendingQueuedMessage      `json:"pending_queued_message"`
	UsageLimitFallbackAccount UsageLimitFallbackAccount `json:"usage_limit_fallback_account"`
	UsageLimitRecoveryStatus  UsageLimitRecoveryStatus  `json:"usage_limit_recovery_status"`
	ChatQueueState            ChatQueueState            `json:"chat_queue_state"`
	SSEStatusMessage          SSEStatusMessage          `json:"sse_status_message"`
	SSEEventEnvelope          SSEEventEnvelope          `json:"sse_event_envelope"`
	GetEventsEnvelope         GetEventsEnvelope         `json:"get_events_envelope"`
}
