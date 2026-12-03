package apicontract

import "github.com/invopop/jsonschema"

// LiveFeedKind names what changed on the GET /api/live SSE stream.
type LiveFeedKind string

const (
	LiveFeedAccountLimits    LiveFeedKind = "account_limits"
	LiveFeedAgentGroups      LiveFeedKind = "agent_groups"
	LiveFeedAppearance       LiveFeedKind = "appearance"
	LiveFeedBrowser          LiveFeedKind = "browser"
	LiveFeedCrewPanel        LiveFeedKind = "crew_panel"
	LiveFeedHumanInputs      LiveFeedKind = "human_inputs"
	LiveFeedMenuFilter       LiveFeedKind = "menu_filter"
	LiveFeedNeedsYou         LiveFeedKind = "needs_you"
	LiveFeedNotifications    LiveFeedKind = "notifications"
	LiveFeedPlan             LiveFeedKind = "plan"
	LiveFeedReport           LiveFeedKind = "report"
	LiveFeedSchedules        LiveFeedKind = "schedules"
	LiveFeedSessions         LiveFeedKind = "sessions"
	LiveFeedSoundAlert       LiveFeedKind = "sound_alert"
	LiveFeedUIControl        LiveFeedKind = "ui_control"
	LiveFeedVaultConnections LiveFeedKind = "vault_connections"
)

// AllLiveFeedKinds returns every valid LiveFeedKind in deterministic order.
func AllLiveFeedKinds() []LiveFeedKind {
	return []LiveFeedKind{
		LiveFeedAccountLimits,
		LiveFeedAgentGroups,
		LiveFeedAppearance,
		LiveFeedBrowser,
		LiveFeedCrewPanel,
		LiveFeedHumanInputs,
		LiveFeedMenuFilter,
		LiveFeedNeedsYou,
		LiveFeedNotifications,
		LiveFeedPlan,
		LiveFeedReport,
		LiveFeedSchedules,
		LiveFeedSessions,
		LiveFeedSoundAlert,
		LiveFeedUIControl,
		LiveFeedVaultConnections,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (LiveFeedKind) JSONSchema() *jsonschema.Schema {
	kinds := AllLiveFeedKinds()
	values := make([]any, len(kinds))
	for i, k := range kinds {
		values[i] = string(k)
	}
	return &jsonschema.Schema{
		Title: "LiveFeedKind",
		Type:  "string",
		Enum:  values,
	}
}

// LiveFeedAlertEvent names the alert type for sound_alert notices.
type LiveFeedAlertEvent string

const (
	LiveFeedAlertFailed   LiveFeedAlertEvent = "failed"
	LiveFeedAlertFinished LiveFeedAlertEvent = "finished"
	LiveFeedAlertNeedsYou LiveFeedAlertEvent = "needs_you"
)

// AllLiveFeedAlertEvents returns every valid LiveFeedAlertEvent in deterministic order.
func AllLiveFeedAlertEvents() []LiveFeedAlertEvent {
	return []LiveFeedAlertEvent{
		LiveFeedAlertFailed,
		LiveFeedAlertFinished,
		LiveFeedAlertNeedsYou,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (LiveFeedAlertEvent) JSONSchema() *jsonschema.Schema {
	events := AllLiveFeedAlertEvents()
	values := make([]any, len(events))
	for i, e := range events {
		values[i] = string(e)
	}
	return &jsonschema.Schema{
		Title: "LiveFeedAlertEvent",
		Type:  "string",
		Enum:  values,
	}
}

// LiveFeedNotice is one coalesced change emitted on GET /api/live.
type LiveFeedNotice struct {
	Project  string             `json:"project,omitempty"`
	Kind     LiveFeedKind       `json:"kind"`
	Workflow string             `json:"workflow,omitempty"`
	// Session names a chat session for session-scoped kinds (ui_control, sound_alert).
	Session string `json:"session,omitempty"`
	// Event names the alert type for sound_alert notices ("finished" | "failed" | "needs_you").
	Event LiveFeedAlertEvent `json:"event,omitempty"`
	// User, when set, limits delivery to that user's streams. Never sent on the wire.
	User string `json:"-"`
}

// LiveFeedSchema is the root container reflected by cmd/schema-gen into
// agent_go/schemas/livefeed.schema.json -> frontend/src/generated/livefeed.ts.
type LiveFeedSchema struct {
	Kind       LiveFeedKind       `json:"kind"`
	AlertEvent LiveFeedAlertEvent `json:"alert_event"`
	Notice     LiveFeedNotice     `json:"notice"`
}
