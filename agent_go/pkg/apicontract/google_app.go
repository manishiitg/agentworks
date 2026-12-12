package apicontract

// GoogleServiceGrant describes one Google Workspace service scope requested
// when connecting a Google account through the deployment's platform app.
type GoogleServiceGrant struct {
	Service string `json:"service"`
	Write   bool   `json:"write,omitempty"`
}

// GoogleAppStatus is the response of GET /api/human-feedback/gmail/google-app.
type GoogleAppStatus struct {
	Configured  bool   `json:"configured"`
	RedirectURI string `json:"redirect_uri"`
}

// GoogleAppConnectRequest is the body for connecting or reconnecting a Google
// account through the platform app.
type GoogleAppConnectRequest struct {
	WorkspacePath         string               `json:"workspace_path"`
	DisplayName           string               `json:"display_name,omitempty"`
	Services              []GoogleServiceGrant `json:"services,omitempty"`
	AllowReadAccess       *bool                `json:"allow_read_access,omitempty"`
	AllowAgentWriteAccess *bool                `json:"allow_agent_write_access,omitempty"`
}

// GoogleAppSchema is the root container reflected by cmd/schema-gen into
// agent_go/schemas/google-app.schema.json -> frontend/src/generated/google-app.ts.
type GoogleAppSchema struct {
	ConnectRequest GoogleAppConnectRequest `json:"connect_request"`
	ServiceGrant   GoogleServiceGrant      `json:"service_grant"`
	Status         GoogleAppStatus         `json:"status"`
}
