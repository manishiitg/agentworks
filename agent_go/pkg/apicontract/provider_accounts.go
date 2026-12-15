package apicontract

import (
	"time"

	"github.com/invopop/jsonschema"
)

// ProviderAccountSharingMode controls whether a user provider account is private or shared.
type ProviderAccountSharingMode string

const (
	ProviderAccountSharingPrivate ProviderAccountSharingMode = "private"
	ProviderAccountSharingShared  ProviderAccountSharingMode = "shared"
)

func AllProviderAccountSharingModes() []ProviderAccountSharingMode {
	return []ProviderAccountSharingMode{
		ProviderAccountSharingPrivate,
		ProviderAccountSharingShared,
	}
}

func (ProviderAccountSharingMode) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllProviderAccountSharingModes()))
	for _, v := range AllProviderAccountSharingModes() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{Title: "ProviderAccountSharingMode", Type: "string", Enum: values}
}

// ProviderAccountKind classifies where a provider account comes from.
type ProviderAccountKind string

const (
	ProviderAccountKindInstalled ProviderAccountKind = "installed"
	ProviderAccountKindAdmin     ProviderAccountKind = "admin"
	ProviderAccountKindUser      ProviderAccountKind = "user"
)

func AllProviderAccountKinds() []ProviderAccountKind {
	return []ProviderAccountKind{
		ProviderAccountKindInstalled,
		ProviderAccountKindAdmin,
		ProviderAccountKindUser,
	}
}

func (ProviderAccountKind) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllProviderAccountKinds()))
	for _, v := range AllProviderAccountKinds() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{Title: "ProviderAccountKind", Type: "string", Enum: values}
}

// ProviderAccountRelation describes how the caller reaches a provider account.
type ProviderAccountRelation string

const (
	ProviderAccountRelationServer             ProviderAccountRelation = "server"
	ProviderAccountRelationOwn                ProviderAccountRelation = "own"
	ProviderAccountRelationSharedWithYou      ProviderAccountRelation = "shared_with_you"
	ProviderAccountRelationSharedWithWorkflow ProviderAccountRelation = "shared_with_workflow"
	ProviderAccountRelationSharedWithCrew     ProviderAccountRelation = "shared_with_crew"
	ProviderAccountRelationAdminView          ProviderAccountRelation = "admin_view"
)

func AllProviderAccountRelations() []ProviderAccountRelation {
	return []ProviderAccountRelation{
		ProviderAccountRelationServer,
		ProviderAccountRelationOwn,
		ProviderAccountRelationSharedWithYou,
		ProviderAccountRelationSharedWithWorkflow,
		ProviderAccountRelationSharedWithCrew,
		ProviderAccountRelationAdminView,
	}
}

func (ProviderAccountRelation) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllProviderAccountRelations()))
	for _, v := range AllProviderAccountRelations() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{Title: "ProviderAccountRelation", Type: "string", Enum: values}
}

// ProviderSetupAction is an allowed provider setup terminal action.
type ProviderSetupAction string

const (
	ProviderSetupActionAuthenticate ProviderSetupAction = "authenticate"
	ProviderSetupActionInspect      ProviderSetupAction = "inspect"
	ProviderSetupActionInstall      ProviderSetupAction = "install"
)

func AllProviderSetupActions() []ProviderSetupAction {
	return []ProviderSetupAction{
		ProviderSetupActionAuthenticate,
		ProviderSetupActionInspect,
		ProviderSetupActionInstall,
	}
}

func (ProviderSetupAction) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllProviderSetupActions()))
	for _, v := range AllProviderSetupActions() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{Title: "ProviderSetupAction", Type: "string", Enum: values}
}

// ProviderKind classifies whether a provider runs as a local CLI or an API service.
type ProviderKind string

const (
	ProviderKindLocalCLI ProviderKind = "local_cli"
	ProviderKindAPI      ProviderKind = "api"
)

func AllProviderKinds() []ProviderKind {
	return []ProviderKind{
		ProviderKindLocalCLI,
		ProviderKindAPI,
	}
}

func (ProviderKind) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllProviderKinds()))
	for _, v := range AllProviderKinds() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{Title: "ProviderKind", Type: "string", Enum: values}
}

// ProviderIntegrationKind classifies a provider's role in the catalog.
type ProviderIntegrationKind string

const (
	ProviderIntegrationKindCodingAgent   ProviderIntegrationKind = "coding_agent"
	ProviderIntegrationKindAPIModel      ProviderIntegrationKind = "api_model"
	ProviderIntegrationKindAudioProvider ProviderIntegrationKind = "audio_provider"
)

func AllProviderIntegrationKinds() []ProviderIntegrationKind {
	return []ProviderIntegrationKind{
		ProviderIntegrationKindCodingAgent,
		ProviderIntegrationKindAPIModel,
		ProviderIntegrationKindAudioProvider,
	}
}

func (ProviderIntegrationKind) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllProviderIntegrationKinds()))
	for _, v := range AllProviderIntegrationKinds() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{Title: "ProviderIntegrationKind", Type: "string", Enum: values}
}

// ModelSelectionMode describes whether a provider offers fixed tiers or dynamic model lists.
type ModelSelectionMode string

const (
	ModelSelectionModeFixedTier ModelSelectionMode = "fixed_tier"
	ModelSelectionModeDynamic   ModelSelectionMode = "dynamic"
)

func AllModelSelectionModes() []ModelSelectionMode {
	return []ModelSelectionMode{
		ModelSelectionModeFixedTier,
		ModelSelectionModeDynamic,
	}
}

func (ModelSelectionMode) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllModelSelectionModes()))
	for _, v := range AllModelSelectionModes() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{Title: "ModelSelectionMode", Type: "string", Enum: values}
}

// CLIUpdateStatus compares an installed coding-agent CLI version against its certified floor.
type CLIUpdateStatus string

const (
	CLIUpdateStatusSupported   CLIUpdateStatus = "supported"
	CLIUpdateStatusUnsupported CLIUpdateStatus = "unsupported"
	CLIUpdateStatusUnknown     CLIUpdateStatus = "unknown"
)

func AllCLIUpdateStatuses() []CLIUpdateStatus {
	return []CLIUpdateStatus{
		CLIUpdateStatusSupported,
		CLIUpdateStatusUnsupported,
		CLIUpdateStatusUnknown,
	}
}

func (CLIUpdateStatus) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllCLIUpdateStatuses()))
	for _, v := range AllCLIUpdateStatuses() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{Title: "CLIUpdateStatus", Type: "string", Enum: values}
}

// ProviderAvailableTo represents server account availability on the wire:
// "all", "admins", or {"users": [...]}.
type ProviderAvailableTo struct{}

func (ProviderAvailableTo) JSONSchema() *jsonschema.Schema {
	props := jsonschema.NewProperties()
	props.Set("users", &jsonschema.Schema{
		Type:  "array",
		Items: &jsonschema.Schema{Type: "string"},
	})
	return &jsonschema.Schema{
		Title: "ProviderAvailableTo",
		OneOf: []*jsonschema.Schema{
			{Type: "string", Enum: []any{"all", "admins"}},
			{
				Type:                 "object",
				Properties:           props,
				Required:             []string{"users"},
				AdditionalProperties: jsonschema.FalseSchema,
			},
		},
	}
}

// --- Provider Connections & Accounts ---

type ProviderAccountSharing struct {
	Mode      string   `json:"mode" jsonschema:"enum=private,enum=shared"`
	Workflows []string `json:"workflows,omitempty"`
	Crews     []string `json:"crews,omitempty"`
	Users     []string `json:"users,omitempty"`
}

type ServerAccountAvailability struct {
	AvailableTo ProviderAvailableTo `json:"available_to"`
	Text        string              `json:"text"`
	Source      string              `json:"source" jsonschema:"enum=default,enum=installation,enum=admin"`
	Pinned      bool                `json:"pinned"`
}

type UserTokenLimits struct {
	Daily  int64 `json:"daily,omitempty"`
	Weekly int64 `json:"weekly,omitempty"`
}

// ProviderConnection is the base provider account record returned by
// POST /api/provider-connections and embedded in ProviderAccountView.
type ProviderConnection struct {
	ID                      string                  `json:"id"`
	Provider                string                  `json:"provider"`
	DisplayName             string                  `json:"display_name"`
	OwnerUserID             string                  `json:"owner_user_id,omitempty"`
	Scope                   string                  `json:"scope" jsonschema:"enum=global,enum=user"`
	AuthMethod              string                  `json:"auth_method"`
	UnderlyingProvider      string                  `json:"underlying_provider,omitempty"`
	BaseURL                 string                  `json:"base_url,omitempty"`
	PersonalAccountsAllowed *bool                   `json:"personal_accounts_allowed,omitempty"`
	UpdatedAt               time.Time               `json:"updated_at"`
	AllowedModels           []string                `json:"allowed_models,omitempty"`
	Sharing                 *ProviderAccountSharing `json:"sharing,omitempty"`
	ViaConnection           string                  `json:"via_connection,omitempty"`
	OwnOnServer             bool                    `json:"own_on_server,omitempty"`
	AccentColor             string                  `json:"accent_color,omitempty"`
	Paused                  bool                    `json:"paused,omitempty"`
	MaxEffort               string                  `json:"max_effort,omitempty"`
}

// ProviderAccountView is the enriched account row returned by GET /api/provider-connections.
type ProviderAccountView struct {
	ProviderConnection
	Kind                 ProviderAccountKind        `json:"kind"`
	Relation             ProviderAccountRelation    `json:"relation"`
	OwnerName            string                     `json:"owner_name,omitempty"`
	Source               string                     `json:"source,omitempty"`
	Availability         *ServerAccountAvailability `json:"availability,omitempty"`
	AvailabilityEditable bool                       `json:"availability_editable,omitempty"`
	TokenLimits          *UserTokenLimits           `json:"token_limits,omitempty"`
	DefaultAllowedModels *[]string                  `json:"default_allowed_models,omitempty"`
	Usable               bool                       `json:"usable"`
	Configured           *bool                      `json:"configured,omitempty"`
	Identity             string                     `json:"identity,omitempty"`
	CanManage            bool                       `json:"can_manage"`
	Health               string                     `json:"health,omitempty"`
	LastWorkedAt         *time.Time                 `json:"last_worked_at,omitempty"`
	AccentColorDefault   bool                       `json:"accent_color_default,omitempty"`
	DuplicateOf          string                     `json:"duplicate_of,omitempty"`
	ClaudeAILinkEligible bool                       `json:"claude_ai_link_eligible,omitempty"`
	ClaudeAILinkReason   string                     `json:"claude_ai_link_reason,omitempty"`
}

// ProviderAccountStatus is the response of GET /api/provider-connections/{id}/status.
type ProviderAccountStatus struct {
	State     string    `json:"state" jsonschema:"enum=signed_in,enum=signed_out,enum=key_rejected,enum=unknown"`
	Identity  string    `json:"identity,omitempty"`
	Detail    string    `json:"detail,omitempty"`
	Verified  bool      `json:"verified"`
	CheckedAt time.Time `json:"checked_at"`
}

// SignOutAccountResult is the response of POST /api/provider-connections/{id}/sign-out.
type SignOutAccountResult struct {
	SignedOut     bool                   `json:"signed_out"`
	MacAppStopped bool                   `json:"mac_app_stopped,omitempty"`
	KeyCleared    bool                   `json:"key_cleared,omitempty"`
	EnvManaged    bool                   `json:"env_managed,omitempty"`
	Status        *ProviderAccountStatus `json:"status,omitempty"`
}

// ProviderShareTarget is one selectable workflow, project, or user in share-targets.
type ProviderShareTarget struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Owner string `json:"owner,omitempty"`
	Email string `json:"email,omitempty"`
	Self  bool   `json:"self,omitempty"`
}

// ProviderShareTargets is the response of GET /api/provider-connections/share-targets.
type ProviderShareTargets struct {
	Workflows []ProviderShareTarget `json:"workflows"`
	Crews     []ProviderShareTarget `json:"crews"`
	Users     []ProviderShareTarget `json:"users"`
}

// ModelProxySignIn is an in-progress OAuth/device sign-in session on the model proxy.
type ModelProxySignIn struct {
	URL           string    `json:"url"`
	Code          string    `json:"code,omitempty"`
	NeedsCallback bool      `json:"needs_callback,omitempty"`
	Started       time.Time `json:"started"`
}

// MacAppLending is the response of GET/POST /api/model-proxy/{provider}/mac-app.
type MacAppLending struct {
	Available  bool              `json:"available"`
	SignedInAs string            `json:"signed_in_as,omitempty"`
	SigningIn  *ModelProxySignIn `json:"signing_in,omitempty"`
}

// ServerLoginState is the response of GET/POST /api/provider-connections/{id}/server-login.
type ServerLoginState struct {
	SignedInAs string            `json:"signed_in_as,omitempty"`
	SigningIn  *ModelProxySignIn `json:"signing_in,omitempty"`
}

// PromoteServerLoginResult is the response of POST /api/provider-connections/{id}/promote-to-company.
type PromoteServerLoginResult struct {
	Promoted         bool   `json:"promoted"`
	Provider         string `json:"provider"`
	CompanyAccountID string `json:"company_account_id"`
	SignedInAs       string `json:"signed_in_as,omitempty"`
}

// --- BYOK, Model Picker & Provider Manifest Helpers ---

type ByokCheck struct {
	State    string `json:"state" jsonschema:"enum=ok,enum=rejected,enum=rate_limited,enum=error"`
	Detail   string `json:"detail,omitempty"`
	Identity string `json:"identity,omitempty"`
}

type ByokModel struct {
	ModelID       string  `json:"model_id"`
	ModelName     string  `json:"model_name"`
	IsFree        bool    `json:"is_free,omitempty"`
	SupportsTools *bool   `json:"supports_tools,omitempty"`
	ContextWindow int     `json:"context_window,omitempty"`
	CostInput     float64 `json:"cost_input,omitempty"`
	CostOutput    float64 `json:"cost_output,omitempty"`
	Recommended   bool    `json:"recommended,omitempty"`
}

// ByokRequest is the request payload for /api/byok/{test-key,models,try-model}.
type ByokRequest struct {
	ConnectionID  string `json:"connection_id,omitempty"`
	Service       string `json:"service,omitempty"`
	Credential    string `json:"credential,omitempty"`
	BaseURL       string `json:"base_url,omitempty"`
	Model         string `json:"model,omitempty"`
	WorkspacePath string `json:"workspace_path,omitempty"`
}

// ByokModelsResponse is the response payload for POST /api/byok/models.
type ByokModelsResponse struct {
	Models       []ByokModel `json:"models"`
	DefaultModel string      `json:"default_model,omitempty"`
}

// ModelMetadata mirrors llmtypes.ModelMetadata on the HTTP wire.
type ModelMetadata struct {
	ModelID                         string             `json:"model_id"`
	ModelName                       string             `json:"model_name"`
	ContextWindow                   int                `json:"context_window"`
	InputCostPer1MTokens            float64            `json:"input_cost_per_1m"`
	OutputCostPer1MTokens           float64            `json:"output_cost_per_1m"`
	ReasoningCostPer1MTokens        float64            `json:"reasoning_cost_per_1m"`
	CachedInputCostPer1MTokens      float64            `json:"cached_input_cost_per_1m"`
	CachedInputCostWritePer1MTokens float64            `json:"cached_input_cost_write_per_1m"`
	LongContextThresholdTokens      int                `json:"long_context_threshold_tokens,omitempty"`
	LongContextInputMultiplier      float64            `json:"long_context_input_multiplier,omitempty"`
	LongContextOutputMultiplier     float64            `json:"long_context_output_multiplier,omitempty"`
	CostPerImage                    float64            `json:"cost_per_image,omitempty"`
	Provider                        string             `json:"provider"`
	SupportsToolCalls               bool               `json:"supports_tool_calls"`
	SupportsJSONMode                bool               `json:"supports_json_mode"`
	SupportsThinkingLevel           bool               `json:"supports_thinking_level"`
	ThinkingLevels                  []string           `json:"thinking_levels"`
	SupportsReasoningEffort         bool               `json:"supports_reasoning_effort"`
	ReasoningEffortLevels           []string           `json:"reasoning_effort_levels"`
	SupportsThinkingBudget          bool               `json:"supports_thinking_budget"`
	ModelSelectionMode              ModelSelectionMode `json:"model_selection_mode,omitempty"`
}

// GetModelMetadataResponse is the response for GET /api/llm-config/models/metadata.
type GetModelMetadataResponse struct {
	Models []*ModelMetadata `json:"models"`
}

// ProviderTierModelRef mirrors llm.CodingAgentTierModelRef on the HTTP wire.
type ProviderTierModelRef struct {
	Provider string         `json:"provider"`
	ModelID  string         `json:"model_id"`
	Options  map[string]any `json:"options,omitempty"`
}

// ProviderDefaultTierModels mirrors llm.CodingAgentDefaultTierModels on the HTTP wire.
type ProviderDefaultTierModels struct {
	Main   ProviderTierModelRef `json:"main"`
	High   ProviderTierModelRef `json:"high"`
	Medium ProviderTierModelRef `json:"medium"`
	Low    ProviderTierModelRef `json:"low"`
}

// ProviderManifestEntry describes one discovered provider in GET /api/llm-config/providers.
type ProviderManifestEntry struct {
	ID                    string                     `json:"id"`
	DisplayName           string                     `json:"display_name"`
	Description           string                     `json:"description"`
	Kind                  ProviderKind               `json:"kind"`
	IntegrationKind       ProviderIntegrationKind    `json:"integration_kind"`
	ModelSelectionMode    ModelSelectionMode         `json:"model_selection_mode"`
	AuthDescription       string                     `json:"auth_description"`
	RuntimeCommand        string                     `json:"runtime_command,omitempty"`
	RuntimeAvailable      *bool                      `json:"runtime_available,omitempty"`
	InstallCommand        string                     `json:"install_command,omitempty"`
	InstallAvailable      bool                       `json:"install_available"`
	InstalledVersion      string                     `json:"installed_version,omitempty"`
	MinSupportedVersion   string                     `json:"min_supported_version,omitempty"`
	UpdateStatus          CLIUpdateStatus            `json:"update_status,omitempty"`
	AuthConfigured        bool                       `json:"auth_configured"`
	AuthSource            string                     `json:"auth_source,omitempty"`
	Usable                bool                       `json:"usable"`
	SetupHint             string                     `json:"setup_hint,omitempty"`
	RequiresAPIKey        bool                       `json:"requires_api_key"`
	SupportsDynamicModels bool                       `json:"supports_dynamic_models"`
	DefaultModelID        string                     `json:"default_model_id"`
	DefaultTierModels     *ProviderDefaultTierModels `json:"default_tier_models,omitempty"`
	Models                []*ModelMetadata           `json:"models"`
	Capabilities          []string                   `json:"capabilities"`
	CodingAgent           *ProviderCodingAgentInfo   `json:"coding_agent,omitempty"`
	APIKeyEnv             string                     `json:"api_key_env,omitempty"`
	APIKeyURL             string                     `json:"api_key_url,omitempty"`
}

// ProviderManifestResponse is the response for GET /api/llm-config/providers.
type ProviderManifestResponse struct {
	Providers         []ProviderManifestEntry        `json:"providers"`
	IntegrationKinds  map[string]IntegrationKindInfo `json:"integration_kinds"`
	ProviderOrder     []string                       `json:"provider_order"`
	RuntimeSearchDirs []string                       `json:"runtime_search_dirs,omitempty"`
}

type DynamicModelEntry struct {
	ModelID       string  `json:"model_id"`
	ModelName     string  `json:"model_name"`
	Group         string  `json:"group,omitempty"`
	IsDefault     bool    `json:"is_default,omitempty"`
	IsFree        bool    `json:"is_free,omitempty"`
	SupportsTools bool    `json:"supports_tools,omitempty"`
	ContextWindow int     `json:"context_window,omitempty"`
	CostInput     float64 `json:"cost_input,omitempty"`
	CostOutput    float64 `json:"cost_output,omitempty"`
	Family        string  `json:"family,omitempty"`
	Variant       string  `json:"variant,omitempty"`
	FamilyNote    string  `json:"family_note,omitempty"`
	Older         bool    `json:"older,omitempty"`
}

type DynamicModelsResponse struct {
	Provider           string              `json:"provider"`
	ModelSelectionMode string              `json:"model_selection_mode"`
	Models             []DynamicModelEntry `json:"models"`
	Groups             []string            `json:"groups,omitempty"`
	SupportsCustom     bool                `json:"supports_custom_model,omitempty"`
	CustomModelHint    string              `json:"custom_model_hint,omitempty"`
	Source             string              `json:"source"`
	CachedAt           string              `json:"cached_at,omitempty"`
	CacheTTLSeconds    int                 `json:"cache_ttl_seconds,omitempty"`
	Error              string              `json:"error,omitempty"`
	SelectionDisabled  bool                `json:"selection_disabled,omitempty"`
}

type IntegrationKindInfo struct {
	Label       string `json:"label"`
	Description string `json:"description"`
}

type ProviderCodingAgentInfo struct {
	Transport               string `json:"transport"`
	SupportsLiveInput       bool   `json:"supports_live_input"`
	SupportsTerminalStream  bool   `json:"supports_terminal_stream"`
	SupportsInterrupt       bool   `json:"supports_interrupt"`
	SupportsStatusLine      bool   `json:"supports_status_line"`
	UsesMCPBridge           bool   `json:"uses_mcp_bridge"`
	SupportsBridgeOnlyTools bool   `json:"supports_bridge_only_tools"`
	SupportsNativeResume    bool   `json:"supports_native_resume"`
	HandlesTmuxSessionLoss  bool   `json:"handles_tmux_session_loss"`
}

// --- Provider Setup Sessions & Account Limits ---

type ProviderSetupSession struct {
	ID        string    `json:"id"`
	Provider  string    `json:"provider"`
	Action    string    `json:"action" jsonschema:"enum=authenticate,enum=inspect,enum=install"`
	Status    string    `json:"status" jsonschema:"enum=running,enum=completed,enum=failed,enum=cancelled"`
	ExitCode  *int      `json:"exit_code,omitempty"`
	Error     string    `json:"error,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type AccountLimitWindow struct {
	Label       string     `json:"label"`
	UsedPercent float64    `json:"used_percent"`
	ResetsAt    *time.Time `json:"resets_at,omitempty"`
}

type AccountLimitSnapshot struct {
	Windows   []AccountLimitWindow `json:"windows"`
	CheckedAt time.Time            `json:"checked_at"`
	Source    string               `json:"source" jsonschema:"enum=probe,enum=event"`
}

type AccountSignIn struct {
	Needed   bool      `json:"needed"`
	Since    time.Time `json:"since,omitempty"`
	FailedAt time.Time `json:"failed_at,omitempty"`
	Reason   string    `json:"reason,omitempty"`
}

type AccountSpend struct {
	TodayUSD float64 `json:"today_usd"`
	WeekUSD  float64 `json:"week_usd"`
	OwnShare bool    `json:"own_share"`
}

type AccountLimitsView struct {
	AccountID    string                `json:"account_id"`
	Provider     string                `json:"provider"`
	Name         string                `json:"name"`
	Owner        string                `json:"owner"`
	SharedServer bool                  `json:"shared_server"`
	AccentColor  string                `json:"accent_color,omitempty"`
	Paused       bool                  `json:"paused,omitempty"`
	Snapshot     *AccountLimitSnapshot `json:"snapshot,omitempty"`
	SignIn       *AccountSignIn        `json:"sign_in,omitempty"`
	Status       string                `json:"status"`
	Billing      string                `json:"billing,omitempty" jsonschema:"enum=api_key,enum=subscription"`
	Spend        *AccountSpend         `json:"spend,omitempty"`
}

// ProviderAccountsSchema is the root container reflected by cmd/schema-gen into
// agent_go/schemas/provider-accounts.schema.json -> frontend/src/generated/provider-accounts.ts.
type ProviderAccountsSchema struct {
	ProviderAccountSharingMode ProviderAccountSharingMode `json:"provider_account_sharing_mode"`
	ProviderAccountKind        ProviderAccountKind        `json:"provider_account_kind"`
	ProviderAccountRelation    ProviderAccountRelation    `json:"provider_account_relation"`
	ProviderSetupAction        ProviderSetupAction        `json:"provider_setup_action"`
	ProviderKind               ProviderKind               `json:"provider_kind"`
	ProviderIntegrationKind    ProviderIntegrationKind    `json:"provider_integration_kind"`
	ModelSelectionMode         ModelSelectionMode         `json:"model_selection_mode"`
	CLIUpdateStatus            CLIUpdateStatus            `json:"cli_update_status"`
	ProviderAvailableTo        ProviderAvailableTo        `json:"provider_available_to"`
	ProviderAccountSharing     ProviderAccountSharing     `json:"provider_account_sharing"`
	ServerAccountAvailability  ServerAccountAvailability  `json:"server_account_availability"`
	UserTokenLimits            UserTokenLimits            `json:"user_token_limits"`
	ProviderConnection         ProviderConnection         `json:"provider_connection"`
	ProviderAccountView        ProviderAccountView        `json:"provider_account_view"`
	ProviderAccountStatus      ProviderAccountStatus      `json:"provider_account_status"`
	SignOutAccountResult       SignOutAccountResult       `json:"sign_out_account_result"`
	ProviderShareTarget        ProviderShareTarget        `json:"provider_share_target"`
	ProviderShareTargets       ProviderShareTargets       `json:"provider_share_targets"`
	ModelProxySignIn           ModelProxySignIn           `json:"model_proxy_sign_in"`
	MacAppLending              MacAppLending              `json:"mac_app_lending"`
	ServerLoginState           ServerLoginState           `json:"server_login_state"`
	PromoteServerLoginResult   PromoteServerLoginResult   `json:"promote_server_login_result"`
	ByokCheck                  ByokCheck                  `json:"byok_check"`
	ByokModel                  ByokModel                  `json:"byok_model"`
	ByokRequest                ByokRequest                `json:"byok_request"`
	ByokModelsResponse         ByokModelsResponse         `json:"byok_models_response"`
	ModelMetadata              ModelMetadata              `json:"model_metadata"`
	GetModelMetadataResponse   GetModelMetadataResponse   `json:"get_model_metadata_response"`
	ProviderTierModelRef       ProviderTierModelRef       `json:"provider_tier_model_ref"`
	ProviderDefaultTierModels  ProviderDefaultTierModels  `json:"provider_default_tier_models"`
	ProviderManifestEntry      ProviderManifestEntry      `json:"provider_manifest_entry"`
	ProviderManifestResponse   ProviderManifestResponse   `json:"provider_manifest_response"`
	DynamicModelEntry          DynamicModelEntry          `json:"dynamic_model_entry"`
	DynamicModelsResponse      DynamicModelsResponse      `json:"dynamic_models_response"`
	IntegrationKindInfo        IntegrationKindInfo        `json:"integration_kind_info"`
	ProviderCodingAgentInfo    ProviderCodingAgentInfo    `json:"provider_coding_agent_info"`
	ProviderSetupSession       ProviderSetupSession       `json:"provider_setup_session"`
	AccountLimitWindow         AccountLimitWindow         `json:"account_limit_window"`
	AccountLimitSnapshot       AccountLimitSnapshot       `json:"account_limit_snapshot"`
	AccountSignIn              AccountSignIn              `json:"account_sign_in"`
	AccountSpend               AccountSpend               `json:"account_spend"`
	AccountLimitsView          AccountLimitsView          `json:"account_limits_view"`
}
