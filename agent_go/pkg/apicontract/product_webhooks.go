package apicontract

import "github.com/invopop/jsonschema"

// ProductWebhookAuthMode selects how incoming public project webhook deliveries are authenticated.
type ProductWebhookAuthMode string

const (
	ProductWebhookAuthModeBearer ProductWebhookAuthMode = "bearer"
	ProductWebhookAuthModeGitHub ProductWebhookAuthMode = "github"
)

// AllProductWebhookAuthModes returns every valid ProductWebhookAuthMode in deterministic order.
func AllProductWebhookAuthModes() []ProductWebhookAuthMode {
	return []ProductWebhookAuthMode{
		ProductWebhookAuthModeBearer,
		ProductWebhookAuthModeGitHub,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (ProductWebhookAuthMode) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllProductWebhookAuthModes()))
	for _, v := range AllProductWebhookAuthModes() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "ProductWebhookAuthMode",
		Type:  "string",
		Enum:  values,
	}
}

// ProductWebhookRunDestination identifies where a project webhook or internal trigger delivers its turn.
type ProductWebhookRunDestination string

const (
	ProductWebhookRunDestinationChat     ProductWebhookRunDestination = "chat"
	ProductWebhookRunDestinationIsolated ProductWebhookRunDestination = "isolated"
	ProductWebhookRunDestinationNew      ProductWebhookRunDestination = "new"
)

// AllProductWebhookRunDestinations returns every valid ProductWebhookRunDestination in deterministic order.
func AllProductWebhookRunDestinations() []ProductWebhookRunDestination {
	return []ProductWebhookRunDestination{
		ProductWebhookRunDestinationChat,
		ProductWebhookRunDestinationIsolated,
		ProductWebhookRunDestinationNew,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (ProductWebhookRunDestination) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllProductWebhookRunDestinations()))
	for _, v := range AllProductWebhookRunDestinations() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "ProductWebhookRunDestination",
		Type:  "string",
		Enum:  values,
	}
}

// ProductTriggerCaller identifies a workflow, project, or user allowed to invoke an internal trigger.
type ProductTriggerCaller struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	ProfileID string `json:"profile_id,omitempty"`
}

// RunDestinationChoice describes one selectable destination returned alongside project triggers.
type RunDestinationChoice struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// ProductAPITrigger is the wire DTO returned for a project chat webhook or internal caller binding.
type ProductAPITrigger struct {
	ChatID         string                       `json:"chat_id,omitempty"`
	ID             string                       `json:"id"`
	Name           string                       `json:"name"`
	Enabled        bool                         `json:"enabled"`
	Message        string                       `json:"message"`
	AuthMode       ProductWebhookAuthMode       `json:"auth_mode,omitempty"`
	Path           string                       `json:"path,omitempty"`
	Secret         string                       `json:"secret,omitempty"`
	RunDestination ProductWebhookRunDestination `json:"run_destination"`
	EventFilter    []string                     `json:"event_filter,omitempty"`
	Kind           string                       `json:"kind,omitempty"`
	Caller         *ProductTriggerCaller        `json:"caller,omitempty"`
	ChangedBy      string                       `json:"changed_by,omitempty"`
}

// ProductWebhookRequest is the request body for POST/PUT /api/product-webhooks.
type ProductWebhookRequest struct {
	ChatID         string                       `json:"chat_id,omitempty"`
	ProfileID      string                       `json:"profile_id"`
	ProjectID      string                       `json:"project_id"`
	Name           string                       `json:"name"`
	Enabled        bool                         `json:"enabled"`
	Message        string                       `json:"message"`
	AuthMode       ProductWebhookAuthMode       `json:"auth_mode,omitempty"`
	RotateSecret   bool                         `json:"rotate_secret,omitempty"`
	RunDestination ProductWebhookRunDestination `json:"run_destination,omitempty"`
	EventFilter    []string                     `json:"event_filter,omitempty"`
	Kind           string                       `json:"kind,omitempty"`
	Caller         *ProductTriggerCaller        `json:"caller,omitempty"`
}

// ProductWebhookListResponse is the JSON payload returned by GET /api/product-webhooks.
type ProductWebhookListResponse struct {
	Triggers        []ProductAPITrigger    `json:"triggers"`
	RunDestinations []RunDestinationChoice `json:"run_destinations,omitempty"`
}

// ProductWebhookPayloadResponse is the JSON payload returned by GET /api/product-webhooks/{id}/runs/{run}/payload.
type ProductWebhookPayloadResponse struct {
	RawPayload string `json:"raw_payload"`
}

// ProductWebhookDeliveryResponse is the JSON payload returned by POST /api/hooks/{id}.
type ProductWebhookDeliveryResponse struct {
	Status     string  `json:"status"`
	Event      *string `json:"event,omitempty"`
	RunID      string  `json:"run_id,omitempty"`
	DeliveryID string  `json:"delivery_id,omitempty"`
	Duplicate  bool    `json:"duplicate,omitempty"`
}

// ProductWebhooksSchema is the root schema container exported to product-webhooks.schema.json.
type ProductWebhooksSchema struct {
	APITrigger           ProductAPITrigger              `json:"api_trigger"`
	AuthMode             ProductWebhookAuthMode         `json:"auth_mode"`
	DeliveryResponse     ProductWebhookDeliveryResponse `json:"delivery_response"`
	ListResponse         ProductWebhookListResponse     `json:"list_response"`
	PayloadResponse      ProductWebhookPayloadResponse  `json:"payload_response"`
	Request              ProductWebhookRequest          `json:"request"`
	RunDestination       ProductWebhookRunDestination   `json:"run_destination"`
	RunDestinationChoice RunDestinationChoice           `json:"run_destination_choice"`
	TriggerCaller        ProductTriggerCaller           `json:"trigger_caller"`
}
