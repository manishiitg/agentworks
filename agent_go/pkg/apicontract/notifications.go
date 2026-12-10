package apicontract

import "github.com/invopop/jsonschema"

// NotifyChats selects which chats trigger push/native notifications.
type NotifyChats string

const (
	NotifyChatsAll  NotifyChats = "all"
	NotifyChatsMine NotifyChats = "mine"
)

// AllNotifyChats returns every valid NotifyChats value in deterministic order.
func AllNotifyChats() []NotifyChats {
	return []NotifyChats{
		NotifyChatsAll,
		NotifyChatsMine,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (NotifyChats) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllNotifyChats()))
	for _, v := range AllNotifyChats() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "NotifyChats",
		Type:  "string",
		Enum:  values,
	}
}

// NotifyDeviceKind identifies whether a registered notification device is the
// native Mac app or a Web Push browser subscription.
type NotifyDeviceKind string

const (
	NotifyDeviceKindMac NotifyDeviceKind = "mac"
	NotifyDeviceKindWeb NotifyDeviceKind = "web"
)

// AllNotifyDeviceKinds returns every valid NotifyDeviceKind in deterministic order.
func AllNotifyDeviceKinds() []NotifyDeviceKind {
	return []NotifyDeviceKind{
		NotifyDeviceKindMac,
		NotifyDeviceKindWeb,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (NotifyDeviceKind) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllNotifyDeviceKinds()))
	for _, v := range AllNotifyDeviceKinds() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "NotifyDeviceKind",
		Type:  "string",
		Enum:  values,
	}
}

// NotifyDevice is one registered notification device returned to the signed-in
// person's own screens (never includes Web Push keys or endpoints).
type NotifyDevice struct {
	ID       string           `json:"id"`
	Kind     NotifyDeviceKind `json:"kind"`
	Label    string           `json:"label"`
	Sound    bool             `json:"sound"`
	Added    string           `json:"added"`
	LastSent string           `json:"last_sent,omitempty"`
}

// NotifyPhoneMode controls when web/phone push notifications are delivered
// relative to Mac activity (#6972).
type NotifyPhoneMode string

const (
	NotifyPhoneModeAwayOnly      NotifyPhoneMode = "away_only"
	NotifyPhoneModeApprovalsOnly NotifyPhoneMode = "approvals_only"
	NotifyPhoneModeAlways        NotifyPhoneMode = "always"
)

// AllNotifyPhoneModes returns every valid NotifyPhoneMode value in deterministic order.
func AllNotifyPhoneModes() []NotifyPhoneMode {
	return []NotifyPhoneMode{
		NotifyPhoneModeAwayOnly,
		NotifyPhoneModeApprovalsOnly,
		NotifyPhoneModeAlways,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (NotifyPhoneMode) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllNotifyPhoneModes()))
	for _, v := range AllNotifyPhoneModes() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "NotifyPhoneMode",
		Type:  "string",
		Enum:  values,
	}
}

// NotifySettings is the response of GET /api/notifications and PUT /api/notifications.
type NotifySettings struct {
	Chats          NotifyChats     `json:"chats"`
	NeedsMe        bool            `json:"needs_me"`
	PhoneMode      NotifyPhoneMode `json:"phone_mode,omitempty"`
	QuietStart     string          `json:"quiet_start,omitempty"`
	QuietEnd       string          `json:"quiet_end,omitempty"`
	Timezone       string          `json:"timezone,omitempty"`
	Devices        []NotifyDevice  `json:"devices"`
	VapidPublicKey string          `json:"vapid_public_key"`
}

// NotifySettingsUpdateRequest is the body of PUT /api/notifications.
type NotifySettingsUpdateRequest struct {
	Chats      NotifyChats     `json:"chats,omitempty"`
	NeedsMe    *bool           `json:"needs_me,omitempty"`
	PhoneMode  NotifyPhoneMode `json:"phone_mode,omitempty"`
	QuietStart *string         `json:"quiet_start,omitempty"`
	QuietEnd   *string         `json:"quiet_end,omitempty"`
	Timezone   *string         `json:"timezone,omitempty"`
}

// NotifyDeviceKeys carries the browser Web Push encryption keys on registration.
type NotifyDeviceKeys struct {
	P256dh string `json:"p256dh,omitempty"`
	Auth   string `json:"auth,omitempty"`
}

// NotifyDeviceAddRequest is the body of POST /api/notifications/devices.
type NotifyDeviceAddRequest struct {
	ID       string            `json:"id"`
	Kind     NotifyDeviceKind  `json:"kind"`
	Label    string            `json:"label"`
	Endpoint string            `json:"endpoint,omitempty"`
	Keys     *NotifyDeviceKeys `json:"keys,omitempty"`
	Sound    bool              `json:"sound"`
}

// NotifyDevicesResponse is the response of POST /api/notifications/devices and
// DELETE /api/notifications/devices/{id}.
type NotifyDevicesResponse struct {
	Devices []NotifyDevice `json:"devices"`
}

// NotifyFocusRequest is the body of POST /api/notifications/focus.
type NotifyFocusRequest struct {
	Device  string `json:"device"`
	Session string `json:"session"`
}

// NotifyMessage is one notification payload streamed over SSE to a Mac app
// device or delivered via Web Push.
type NotifyMessage struct {
	Title      string `json:"title"`
	Body       string `json:"body"`
	Route      string `json:"route"`
	Session    string `json:"session"`
	Event      string `json:"event"`
	Sound      bool   `json:"sound"`
	Connection string `json:"connection,omitempty"`
	// Urgent (owner, 6 Dec): an urgent Task; it shows even while the app is in front.
	Urgent bool `json:"urgent,omitempty"`
}

// NotificationsSchema is the root container reflected by cmd/schema-gen into
// agent_go/schemas/notifications.schema.json -> frontend/src/generated/notifications.ts.
type NotificationsSchema struct {
	Chats          NotifyChats                 `json:"chats"`
	DeviceKind     NotifyDeviceKind            `json:"device_kind"`
	PhoneMode      NotifyPhoneMode             `json:"phone_mode"`
	Device         NotifyDevice                `json:"device"`
	Settings       NotifySettings              `json:"settings"`
	SettingsUpdate NotifySettingsUpdateRequest `json:"settings_update"`
	DeviceKeys     NotifyDeviceKeys            `json:"device_keys"`
	DeviceAdd      NotifyDeviceAddRequest      `json:"device_add"`
	DevicesResp    NotifyDevicesResponse       `json:"devices_response"`
	FocusRequest   NotifyFocusRequest          `json:"focus_request"`
	Message        NotifyMessage               `json:"message"`
}
