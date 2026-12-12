package apicontract

import (
	"time"

	"github.com/invopop/jsonschema"
)

// BullpenShareScope describes whether an agent share targets everyone on the
// server or a single person.
type BullpenShareScope string

const (
	BullpenShareScopeEveryone BullpenShareScope = "everyone"
	BullpenShareScopePerson   BullpenShareScope = "person"
)

// AllBullpenShareScopes returns every valid BullpenShareScope in deterministic order.
func AllBullpenShareScopes() []BullpenShareScope {
	return []BullpenShareScope{
		BullpenShareScopeEveryone,
		BullpenShareScopePerson,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (BullpenShareScope) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllBullpenShareScopes()))
	for _, v := range AllBullpenShareScopes() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "BullpenShareScope",
		Type:  "string",
		Enum:  values,
	}
}

// BullpenShareState describes the lifecycle state of a share grant.
type BullpenShareState string

const (
	BullpenShareStateActive  BullpenShareState = "active"
	BullpenShareStateRevoked BullpenShareState = "revoked"
	BullpenShareStateExpired BullpenShareState = "expired"
)

// AllBullpenShareStates returns every valid BullpenShareState in deterministic order.
func AllBullpenShareStates() []BullpenShareState {
	return []BullpenShareState{
		BullpenShareStateActive,
		BullpenShareStateRevoked,
		BullpenShareStateExpired,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (BullpenShareState) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllBullpenShareStates()))
	for _, v := range AllBullpenShareStates() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "BullpenShareState",
		Type:  "string",
		Enum:  values,
	}
}

// UsageCounters holds native provider-recorded token counters.
type UsageCounters struct {
	Input  int64 `json:"input_tokens"`
	Output int64 `json:"output_tokens"`
	Cached int64 `json:"cached_tokens"`
}

// UsageSession holds session-level native usage counters and source metadata.
type UsageSession struct {
	SkippedRecords int64  `json:"skipped_records,omitempty"`
	Input          int64  `json:"input_tokens"`
	Output         int64  `json:"output_tokens"`
	Cached         int64  `json:"cached_tokens"`
	Model          string `json:"model,omitempty"`
	Source         string `json:"source"`
	Turns          *int64 `json:"turn_count,omitempty"`
	Calls          *int64 `json:"model_call_count,omitempty"`
}

// UsageReading is one hourly token usage observation returned by GET /api/bullpen/usage.
type UsageReading struct {
	ID            string        `json:"reading_id"`
	AgentID       string        `json:"agent_id"`
	AttachmentID  string        `json:"attachment_id"`
	Generation    string        `json:"generation"`
	Sequence      int64         `json:"sequence"`
	At            time.Time     `json:"observed_at"`
	Since         time.Time     `json:"window_start"`
	Native        UsageSession  `json:"session"`
	Delta         UsageCounters `json:"delta"`
	Baseline      bool          `json:"baseline"`
	Discontinuity bool          `json:"discontinuity,omitempty"`
}

// BullpenUsage is the current token usage snapshot attached to an owner's agent.
type BullpenUsage struct {
	ID            string        `json:"reading_id"`
	AgentID       string        `json:"agent_id"`
	AttachmentID  string        `json:"attachment_id"`
	Generation    string        `json:"generation"`
	Sequence      int64         `json:"sequence"`
	At            time.Time     `json:"observed_at"`
	Since         time.Time     `json:"window_start"`
	Native        UsageSession  `json:"session"`
	Delta         UsageCounters `json:"delta"`
	Baseline      bool          `json:"baseline"`
	Discontinuity bool          `json:"discontinuity,omitempty"`
	Reporting     bool          `json:"reporting"`
	Available     bool          `json:"available"`
	Reason        string        `json:"reason,omitempty"`
	Today         UsageCounters `json:"today"`
	TodayTimezone string        `json:"today_timezone"`
}

// UsageHistory is the paginated response of GET /api/bullpen/usage.
type UsageHistory struct {
	Readings      []UsageReading `json:"readings"`
	Before        int64          `json:"before"`
	HasMore       bool           `json:"has_more"`
	RetentionDays int            `json:"retention_days"`
	RowCap        int            `json:"row_cap"`
}

// BullpenAgent is one agent row returned by GET /api/bullpen/agents or in
// shared_with_me of GET /api/bullpen/shares.
type BullpenAgent struct {
	Usage             *BullpenUsage     `json:"usage,omitempty"`
	UsageUnavailable  bool              `json:"usage_unavailable,omitempty"`
	AgentID           string            `json:"agent_id"`
	AgentName         string            `json:"agent_name"`
	Label             string            `json:"label,omitempty"`
	Target            string            `json:"target"`
	Examples          []string          `json:"examples,omitempty"`
	Purpose           string            `json:"purpose,omitempty"`
	Provider          string            `json:"provider,omitempty"`
	Online            bool              `json:"online"`
	VisibilityLabel   string            `json:"visibility_label,omitempty"`
	AvailabilityLabel string            `json:"availability_label,omitempty"`
	Presence          string            `json:"presence,omitempty"`
	Repository        string            `json:"repository,omitempty"`
	Branch            string            `json:"branch,omitempty"`
	Activity          string            `json:"activity,omitempty"`
	ActivityAt        string            `json:"activity_at,omitempty"`
	Type              string            `json:"type,omitempty"`
	DeliveryMode      string            `json:"delivery_mode,omitempty"`
	LastSeenAt        string            `json:"last_seen_at,omitempty"`
	LastDeliveredAt   string            `json:"last_delivered_at,omitempty"`
	UpdateNeeded      bool              `json:"update_needed,omitempty"`
	Owner             string            `json:"owner,omitempty"`
	Shared            bool              `json:"shared,omitempty"`
	Published         bool              `json:"published,omitempty"`
	Scope             BullpenShareScope `json:"scope,omitempty"`
}

// BullpenAgentsResponse is the response of GET /api/bullpen/agents.
type BullpenAgentsResponse struct {
	Agents []BullpenAgent `json:"agents"`
}

// BullpenAgentUsageRow is one item returned by GET /api/bullpen/agents/usage.
type BullpenAgentUsageRow struct {
	AgentID          string        `json:"agent_id"`
	Usage            *BullpenUsage `json:"usage,omitempty"`
	UsageUnavailable bool          `json:"usage_unavailable,omitempty"`
}

// BullpenAgentUsageResponse is the response of GET /api/bullpen/agents/usage.
type BullpenAgentUsageResponse struct {
	Agents []BullpenAgentUsageRow `json:"agents"`
}

// BullpenShare is one outgoing share grant returned by GET /api/bullpen/shares.
type BullpenShare struct {
	ShareID    string            `json:"share_id"`
	AgentName  string            `json:"agent_name"`
	AgentID    string            `json:"agent_id"`
	Person     string            `json:"person"`
	Capability string            `json:"capability,omitempty"`
	CreatedAt  time.Time         `json:"created_at"`
	ExpiresAt  *time.Time        `json:"expires_at,omitempty"`
	Scope      BullpenShareScope `json:"scope,omitempty"`
	State      BullpenShareState `json:"state"`
}

// BullpenBlock is one blocked person returned by GET /api/bullpen/shares.
type BullpenBlock struct {
	Person    string    `json:"person"`
	BlockedAt time.Time `json:"blocked_at"`
}

// BullpenIncomingShare summarizes messages from another person's agent to an owner's agent.
type BullpenIncomingShare struct {
	Person      string    `json:"person"`
	SenderAgent string    `json:"sender_agent"`
	AgentName   string    `json:"agent_name"`
	Messages    int       `json:"messages"`
	LastAt      time.Time `json:"last_at"`
}

// BullpenSharing is the response of GET /api/bullpen/shares.
type BullpenSharing struct {
	Shares       []BullpenShare         `json:"shares"`
	Blocks       []BullpenBlock         `json:"blocks"`
	SharedWithMe []BullpenAgent         `json:"shared_with_me"`
	Incoming     []BullpenIncomingShare `json:"incoming"`
}

// BullpenNotice is an administrator notice returned by GET /api/bullpen/notices.
type BullpenNotice struct {
	NoticeID  string    `json:"notice_id"`
	AgentName string    `json:"agent_name"`
	Text      string    `json:"text"`
	At        time.Time `json:"at"`
}

// BullpenNoticesResponse is the response of GET /api/bullpen/notices.
type BullpenNoticesResponse struct {
	Notices []BullpenNotice `json:"notices"`
}

// BullpenAdminAgent is one agent row inside GET /api/bullpen/admin/agents.
type BullpenAdminAgent struct {
	AgentID          string    `json:"agent_id"`
	AgentName        string    `json:"agent_name"`
	Label            string    `json:"label,omitempty"`
	Examples         []string  `json:"examples,omitempty"`
	Purpose          string    `json:"purpose,omitempty"`
	Provider         string    `json:"provider,omitempty"`
	Online           bool      `json:"online"`
	Presence         string    `json:"presence,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
	Attached         bool      `json:"attached"`
	AttachmentHandle string    `json:"attachment_handle,omitempty"`
	Published        bool      `json:"published,omitempty"`
	UpdateNeeded     bool      `json:"update_needed,omitempty"`
}

// BullpenAdminPerson is one account row inside GET /api/bullpen/admin/agents.
type BullpenAdminPerson struct {
	Username string              `json:"username"`
	Role     string              `json:"role"`
	Disabled bool                `json:"disabled"`
	Agents   []BullpenAdminAgent `json:"agents"`
}

// BullpenAdminPage is the response of GET /api/bullpen/admin/agents.
type BullpenAdminPage struct {
	People     []BullpenAdminPerson `json:"people"`
	Total      int                  `json:"total"`
	NextCursor string               `json:"next_cursor,omitempty"`
}

// BullpenAdminAuditRow is one audit entry inside GET /api/bullpen/admin/audit.
type BullpenAdminAuditRow struct {
	At      time.Time `json:"at"`
	Admin   string    `json:"admin"`
	Event   string    `json:"event"`
	Person  string    `json:"person"`
	AgentID string    `json:"agent_id,omitempty"`
	Reason  string    `json:"reason"`
	Result  string    `json:"result"`
}

// BullpenAdminAuditResponse is the response of GET /api/bullpen/admin/audit.
type BullpenAdminAuditResponse struct {
	Audit         []BullpenAdminAuditRow `json:"audit"`
	RetentionDays int                    `json:"retention_days"`
}

// BullpenSchema is the root container reflected by cmd/schema-gen into
// agent_go/schemas/bullpen.schema.json -> frontend/src/generated/bullpen.ts.
type BullpenSchema struct {
	ShareScope         BullpenShareScope         `json:"share_scope"`
	ShareState         BullpenShareState         `json:"share_state"`
	UsageCounters      UsageCounters             `json:"usage_counters"`
	UsageSession       UsageSession              `json:"usage_session"`
	UsageReading       UsageReading              `json:"usage_reading"`
	BullpenUsage       BullpenUsage              `json:"bullpen_usage"`
	UsageHistory       UsageHistory              `json:"usage_history"`
	Agent              BullpenAgent              `json:"agent"`
	AgentsResponse     BullpenAgentsResponse     `json:"agents_response"`
	AgentUsageRow      BullpenAgentUsageRow      `json:"agent_usage_row"`
	AgentUsageResponse BullpenAgentUsageResponse `json:"agent_usage_response"`
	Share              BullpenShare              `json:"share"`
	Block              BullpenBlock              `json:"block"`
	IncomingShare      BullpenIncomingShare      `json:"incoming_share"`
	Sharing            BullpenSharing            `json:"sharing"`
	Notice             BullpenNotice             `json:"notice"`
	NoticesResponse    BullpenNoticesResponse    `json:"notices_response"`
	AdminAgent         BullpenAdminAgent         `json:"admin_agent"`
	AdminPerson        BullpenAdminPerson        `json:"admin_person"`
	AdminPage          BullpenAdminPage          `json:"admin_page"`
	AdminAuditRow      BullpenAdminAuditRow      `json:"admin_audit_row"`
	AdminAuditResponse BullpenAdminAuditResponse `json:"admin_audit_response"`
}
