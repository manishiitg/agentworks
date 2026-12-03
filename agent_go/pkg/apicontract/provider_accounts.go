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
