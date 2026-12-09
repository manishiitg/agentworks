package apicontract

import (
	"time"

	"github.com/invopop/jsonschema"
)

// GatewayNullableBytes represents a Go []byte field serialized as a base64 JSON string or null.
type GatewayNullableBytes []byte

func (GatewayNullableBytes) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Title: "GatewayNullableBytes",
		OneOf: []*jsonschema.Schema{
			{Type: "string"},
			{Type: "null"},
		},
	}
}

// GatewayAuditProvider identifies the configured audit storage backend.
type GatewayAuditProvider string

const (
	GatewayAuditProviderSQLite GatewayAuditProvider = "sqlite"
	GatewayAuditProviderOff    GatewayAuditProvider = "off"
	GatewayAuditProviderMemory GatewayAuditProvider = "memory"
)

func AllGatewayAuditProviders() []GatewayAuditProvider {
	return []GatewayAuditProvider{
		GatewayAuditProviderSQLite,
		GatewayAuditProviderOff,
		GatewayAuditProviderMemory,
	}
}

func (GatewayAuditProvider) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllGatewayAuditProviders()))
	for _, v := range AllGatewayAuditProviders() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{Title: "GatewayAuditProvider", Type: "string", Enum: values}
}

// GatewayAuditWriteMode selects how audit writes are flushed.
type GatewayAuditWriteMode string

const (
	GatewayAuditWriteModeAsync   GatewayAuditWriteMode = "async"
	GatewayAuditWriteModeDurable GatewayAuditWriteMode = "durable"
)

func AllGatewayAuditWriteModes() []GatewayAuditWriteMode {
	return []GatewayAuditWriteMode{
		GatewayAuditWriteModeAsync,
		GatewayAuditWriteModeDurable,
	}
}

func (GatewayAuditWriteMode) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllGatewayAuditWriteModes()))
	for _, v := range AllGatewayAuditWriteModes() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{Title: "GatewayAuditWriteMode", Type: "string", Enum: values}
}

// GatewayAccessConditionOp is the comparison operator on an access-package condition.
type GatewayAccessConditionOp string

const (
	GatewayAccessConditionOpEquals  GatewayAccessConditionOp = "equals"
	GatewayAccessConditionOpMatches GatewayAccessConditionOp = "matches"
)

func AllGatewayAccessConditionOps() []GatewayAccessConditionOp {
	return []GatewayAccessConditionOp{
		GatewayAccessConditionOpEquals,
		GatewayAccessConditionOpMatches,
	}
}

func (GatewayAccessConditionOp) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllGatewayAccessConditionOps()))
	for _, v := range AllGatewayAccessConditionOps() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{Title: "GatewayAccessConditionOp", Type: "string", Enum: values}
}

// GatewayAccessPackageStatus is the lifecycle state of a GatewayAccessPackage.
type GatewayAccessPackageStatus string

const (
	GatewayAccessPackageStatusDraft     GatewayAccessPackageStatus = "draft"
	GatewayAccessPackageStatusPublished GatewayAccessPackageStatus = "published"
	GatewayAccessPackageStatusRevoked   GatewayAccessPackageStatus = "revoked"
)

func AllGatewayAccessPackageStatuses() []GatewayAccessPackageStatus {
	return []GatewayAccessPackageStatus{
		GatewayAccessPackageStatusDraft,
		GatewayAccessPackageStatusPublished,
		GatewayAccessPackageStatusRevoked,
	}
}

func (GatewayAccessPackageStatus) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllGatewayAccessPackageStatuses()))
	for _, v := range AllGatewayAccessPackageStatuses() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{Title: "GatewayAccessPackageStatus", Type: "string", Enum: values}
}

// GatewayGroupPermissionSource reports where a group's effective tool permission comes from.
type GatewayGroupPermissionSource string

const (
	GatewayGroupPermissionSourceNone   GatewayGroupPermissionSource = ""
	GatewayGroupPermissionSourceTool   GatewayGroupPermissionSource = "tool"
	GatewayGroupPermissionSourceServer GatewayGroupPermissionSource = "server"
	GatewayGroupPermissionSourcePolicy GatewayGroupPermissionSource = "policy"
)

func AllGatewayGroupPermissionSources() []GatewayGroupPermissionSource {
	return []GatewayGroupPermissionSource{
		GatewayGroupPermissionSourceNone,
		GatewayGroupPermissionSourceTool,
		GatewayGroupPermissionSourceServer,
		GatewayGroupPermissionSourcePolicy,
	}
}

func (GatewayGroupPermissionSource) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllGatewayGroupPermissionSources()))
	for _, v := range AllGatewayGroupPermissionSources() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{Title: "GatewayGroupPermissionSource", Type: "string", Enum: values}
}

// GatewayUser mirrors mcp-gateway/internal/store.User.
type GatewayUser struct {
	ID          string `json:"ID"`
	WorkspaceID string `json:"WorkspaceID"`
	Email       string `json:"Email"`
}

// GatewayGroup mirrors mcp-gateway/internal/store.Group.
type GatewayGroup struct {
	ID          string   `json:"ID"`
	WorkspaceID string   `json:"WorkspaceID"`
	Name        string   `json:"Name"`
	Description string   `json:"Description"`
	BuiltIn     bool     `json:"BuiltIn"`
	Kind        string   `json:"Kind,omitempty"`
	ProjectRoot string   `json:"ProjectRoot,omitempty"`
	Owners      []string `json:"Owners,omitempty"`
}

// GatewayConnector mirrors mcp-gateway/internal/store.Connector.
type GatewayConnector struct {
	ID                string `json:"ID"`
	WorkspaceID       string `json:"WorkspaceID"`
	Provider          string `json:"Provider"`
	InstanceSlug      string `json:"InstanceSlug"`
	Label             string `json:"Label"`
	UpstreamURL       string `json:"UpstreamURL"`
	OAuthServer       string `json:"OAuthServer"`
	OAuthCredentialID string `json:"OAuthCredentialID"`
	Transport         string `json:"Transport,omitempty"`
	AuthScheme        string `json:"AuthScheme"`
	Status            string `json:"Status"`
	VaultID           string `json:"VaultID,omitempty"`
}

// GatewayTool mirrors mcp-gateway/internal/store.ToolSnapshot.
type GatewayTool struct {
	ConnectorID         string               `json:"ConnectorID"`
	WorkspaceID         string               `json:"WorkspaceID"`
	UpstreamName        string               `json:"UpstreamName"`
	PublicName          string               `json:"PublicName"`
	Description         string               `json:"Description"`
	Title               string               `json:"Title"`
	InputSchema         GatewayNullableBytes `json:"InputSchema"`
	OutputSchema        GatewayNullableBytes `json:"OutputSchema"`
	Annotations         GatewayNullableBytes `json:"Annotations"`
	Fingerprint         string               `json:"Fingerprint"`
	ApprovedFingerprint string               `json:"ApprovedFingerprint"`
	Status              string               `json:"Status"`
	DiscoveredAt        time.Time            `json:"DiscoveredAt"`
	Version             int                  `json:"Version"`
}

// GatewayAuditSettings mirrors mcp-gateway/internal/store.AuditInfo.
type GatewayAuditSettings struct {
	Provider         GatewayAuditProvider  `json:"provider"`
	Enabled          bool                  `json:"enabled"`
	RetentionSeconds int64                 `json:"retention_seconds"`
	WriteMode        GatewayAuditWriteMode `json:"write_mode,omitempty"`
	PendingWrites    int64                 `json:"pending_writes"`
	WriteFailures    int64                 `json:"write_failures"`
	WriteHealthy     bool                  `json:"write_healthy"`
}

// GatewayAuditEvent mirrors mcp-gateway/internal/store.AuditEvent.
type GatewayAuditEvent struct {
	ProductID       string    `json:"ProductID,omitempty"`
	ProductEvent    any       `json:"ProductEvent,omitempty"`
	ID              string    `json:"ID"`
	CallID          string    `json:"CallID"`
	Timestamp       time.Time `json:"Timestamp"`
	WorkspaceID     string    `json:"WorkspaceID"`
	UserID          string    `json:"UserID"`
	GroupIDs        []string  `json:"GroupIDs"`
	ClientID        string    `json:"ClientID"`
	ConnectorID     string    `json:"ConnectorID"`
	PublicName      string    `json:"PublicName"`
	UpstreamName    string    `json:"UpstreamName"`
	Decision        string    `json:"Decision"`
	Outcome         string    `json:"Outcome"`
	DurationMs      int64     `json:"DurationMs"`
	ErrorText       string    `json:"ErrorText"`
	Input           any       `json:"Input,omitempty"`
	Output          any       `json:"Output,omitempty"`
	InputTruncated  bool      `json:"InputTruncated,omitempty"`
	OutputTruncated bool      `json:"OutputTruncated,omitempty"`
}

// GatewayUsageBucket mirrors mcp-gateway/internal/store.UsageBucket.
type GatewayUsageBucket struct {
	Key            string `json:"Key"`
	Count          int    `json:"Count"`
	Denied         int    `json:"Denied"`
	UpstreamErrors int    `json:"UpstreamErrors"`
}

// GatewayUsageSummary mirrors mcp-gateway/internal/store.AuditSummary.
type GatewayUsageSummary struct {
	Total          int                  `json:"Total"`
	Allowed        int                  `json:"Allowed"`
	Denied         int                  `json:"Denied"`
	UpstreamErrors int                  `json:"UpstreamErrors"`
	AvgDurationMs  int64                `json:"AvgDurationMs"`
	ByDay          []GatewayUsageBucket `json:"ByDay"`
	ByTool         []GatewayUsageBucket `json:"ByTool"`
}

// GatewayProvider mirrors mcp-gateway/internal/catalog.Provider.
type GatewayProvider struct {
	Name      string `json:"Name"`
	Key       string `json:"Key"`
	URL       string `json:"URL"`
	Transport string `json:"Transport"`
	OAuth     bool   `json:"OAuth"`
}

// GatewayAPIKey mirrors mcp-gateway/internal/store.APIKey.
type GatewayAPIKey struct {
	ID          string    `json:"ID"`
	WorkspaceID string    `json:"WorkspaceID"`
	GroupID     string    `json:"GroupID"`
	Label       string    `json:"Label"`
	Token       string    `json:"Token"`
	CreatedAt   time.Time `json:"CreatedAt"`
	LastUsedAt  time.Time `json:"LastUsedAt"`
}

// GatewayAccessCondition mirrors mcp-gateway/internal/access.Condition.
type GatewayAccessCondition struct {
	Path        string                   `json:"path"`
	Op          GatewayAccessConditionOp `json:"op"`
	Value       string                   `json:"value"`
	Description string                   `json:"description,omitempty"`
}

// GatewayAccessToolRule mirrors mcp-gateway/internal/access.ToolRule.
type GatewayAccessToolRule struct {
	PublicName  string                   `json:"public_name"`
	Fingerprint string                   `json:"fingerprint"`
	Conditions  []GatewayAccessCondition `json:"conditions"`
}

// GatewayAccessPackage mirrors mcp-gateway/internal/access.Package.
type GatewayAccessPackage struct {
	ID          string                     `json:"id"`
	WorkspaceID string                     `json:"workspace_id"`
	GroupID     string                     `json:"group_id"`
	Name        string                     `json:"name"`
	Status      GatewayAccessPackageStatus `json:"status"`
	Version     int                        `json:"version"`
	Rules       []GatewayAccessToolRule    `json:"rules"`
}

// GatewayGroupPermission mirrors mcp-gateway/internal/admin.groupPermission.
type GatewayGroupPermission struct {
	PublicName  string                       `json:"public_name"`
	ConnectorID string                       `json:"connector_id"`
	Allowed     bool                         `json:"allowed"`
	Governed    bool                         `json:"governed"`
	Source      GatewayGroupPermissionSource `json:"source"`
	Assigned    bool                         `json:"assigned"`
}

// MCPGatewayAdminSchema is the root schema container for mcp-gateway-admin.schema.json.
type MCPGatewayAdminSchema struct {
	NullableBytes         GatewayNullableBytes         `json:"nullable_bytes"`
	AuditProvider         GatewayAuditProvider         `json:"audit_provider"`
	AuditWriteMode        GatewayAuditWriteMode        `json:"audit_write_mode"`
	AccessConditionOp     GatewayAccessConditionOp     `json:"access_condition_op"`
	AccessPackageStatus   GatewayAccessPackageStatus   `json:"access_package_status"`
	GroupPermissionSource GatewayGroupPermissionSource `json:"group_permission_source"`
	User                  GatewayUser                  `json:"user"`
	Group                 GatewayGroup                 `json:"group"`
	Connector             GatewayConnector             `json:"connector"`
	Tool                  GatewayTool                  `json:"tool"`
	AuditSettings         GatewayAuditSettings         `json:"audit_settings"`
	AuditEvent            GatewayAuditEvent            `json:"audit_event"`
	UsageBucket           GatewayUsageBucket           `json:"usage_bucket"`
	UsageSummary          GatewayUsageSummary          `json:"usage_summary"`
	Provider              GatewayProvider              `json:"provider"`
	APIKey                GatewayAPIKey                `json:"api_key"`
	AccessCondition       GatewayAccessCondition       `json:"access_condition"`
	AccessToolRule        GatewayAccessToolRule        `json:"access_tool_rule"`
	AccessPackage         GatewayAccessPackage         `json:"access_package"`
	GroupPermission       GatewayGroupPermission       `json:"group_permission"`
}
