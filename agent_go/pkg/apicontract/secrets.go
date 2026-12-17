package apicontract

// These are the wire shapes of the secrets and company-keys endpoints. They
// carry secret names and transport ciphertext; a plaintext value appears only
// in SecretValueResponse (reveal/decrypt) and SecretEncryptRequest.

// GlobalSecretEntry is one row of GET /api/secrets/global (names only).
type GlobalSecretEntry struct {
	Name    string `json:"name"`
	Managed bool   `json:"managed"`
}

// SaveGlobalSecretRequest is the body of PUT /api/secrets/global.
type SaveGlobalSecretRequest struct {
	Name           string `json:"name"`
	EncryptedValue string `json:"encrypted_value"`
}

// SecretEncryptRequest is the body of POST /api/secrets/encrypt.
// WorkspacePath only routes the request to the server that stores the
// project's key; the handler does not read it.
type SecretEncryptRequest struct {
	Value         string `json:"value"`
	WorkspacePath string `json:"workspace_path,omitempty"`
}

// SecretEncryptResponse is the transport ciphertext returned by POST /api/secrets/encrypt.
type SecretEncryptResponse struct {
	Encrypted string `json:"encrypted"`
}

// SecretDecryptRequest is the body of POST /api/secrets/decrypt.
type SecretDecryptRequest struct {
	Encrypted string `json:"encrypted"`
}

// SecretValueResponse is returned by POST /api/secrets/decrypt and GET /api/secrets/global/reveal.
type SecretValueResponse struct {
	Value string `json:"value"`
}

// StoreProjectSecretRequest is the body of PUT /api/secrets/workflow/store.
type StoreProjectSecretRequest struct {
	Name           string `json:"name"`
	EncryptedValue string `json:"encrypted_value"`
	WorkspacePath  string `json:"workspace_path,omitempty"`
}

// SecretsSuccessResponse acknowledges a secrets write or removal.
type SecretsSuccessResponse struct {
	Success bool `json:"success"`
}

// SecretSourceRow explains where one selected secret of a project comes from.
type SecretSourceRow struct {
	Name             string `json:"name"`
	DisplayName      string `json:"display_name"`
	VaultAvailable   *bool  `json:"vault_available" jsonschema:"nullable"`
	ConfiguredSource string `json:"configured_source" jsonschema:"enum=vault,enum=unavailable"`
	Explanation      string `json:"explanation"`
}

// SecretSources is returned by GET /api/secrets/workflow/sources.
type SecretSources struct {
	Status   string            `json:"status" jsonschema:"enum=available,enum=partial,enum=unavailable"`
	Note     string            `json:"note"`
	Warnings []string          `json:"warnings"`
	Secrets  []SecretSourceRow `json:"secrets"`
}

// CompanyKeyMoveRow is one key the one-time company-keys move would change.
type CompanyKeyMoveRow struct {
	Name   string   `json:"name"`
	Groups []string `json:"groups" jsonschema:"nullable"`
}

// CompanyKeyTarget identifies one Team or person that can be granted access to an Organization key.
type CompanyKeyTarget struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email,omitempty"`
}

// CompanyKeyItem is one Organization Vault key's metadata and access scope (never a value).
type CompanyKeyItem struct {
	Name          string             `json:"name"`
	Access        string             `json:"access" jsonschema:"enum=organization,enum=scoped"`
	AllowedTeams  []CompanyKeyTarget `json:"allowed_teams,omitempty"`
	AllowedUsers  []CompanyKeyTarget `json:"allowed_users,omitempty"`
	UpdatedAt     string             `json:"updated_at,omitempty"`
	UpdatedBy     string             `json:"updated_by,omitempty"`
	Revision      uint64             `json:"revision,omitempty"`
	AudienceLabel string             `json:"audience_label,omitempty"`
}

// CompanyKeys is returned by GET /api/vault/company-keys.
type CompanyKeys struct {
	On             bool                `json:"on"`
	Admin          bool                `json:"admin"`
	Keys           []string            `json:"keys"`
	Items          []CompanyKeyItem    `json:"items,omitempty"`
	AvailableTeams []CompanyKeyTarget  `json:"available_teams,omitempty"`
	AvailableUsers []CompanyKeyTarget  `json:"available_users,omitempty"`
	ToMove         []CompanyKeyMoveRow `json:"to_move,omitempty"`
	Note           string              `json:"note,omitempty"`
}

// SaveCompanyKeyRequest is the body of PUT /api/vault/company-keys/{name}.
type SaveCompanyKeyRequest struct {
	EncryptedValue string   `json:"encrypted_value"`
	Access         string   `json:"access,omitempty"`
	AllowedTeams   []string `json:"allowed_teams,omitempty"`
	AllowedUsers   []string `json:"allowed_users,omitempty"`
}

// UpdateCompanyKeyAccessRequest is the body of PUT /api/vault/company-keys/{name}/access.
type UpdateCompanyKeyAccessRequest struct {
	Access       string   `json:"access"`
	AllowedTeams []string `json:"allowed_teams,omitempty"`
	AllowedUsers []string `json:"allowed_users,omitempty"`
}

// CompanyKeyNotice is one pending chat-area notice about a newly shared, rotated, or removed Organization key (names only).
type CompanyKeyNotice struct {
	NoticeID  string `json:"notice_id"`
	Kind      string `json:"kind" jsonschema:"enum=available,enum=removed"`
	Name      string `json:"name"`
	Audience  string `json:"audience"`
	UpdatedBy string `json:"updated_by,omitempty"`
	Revision  uint64 `json:"revision"`
	Automatic bool   `json:"automatic,omitempty"`
}

// CompanyKeyNoticesRequest is the body of POST /api/vault/company-keys/notices.
type CompanyKeyNoticesRequest struct {
	WorkspacePath string `json:"workspace_path,omitempty"`
	Project       string `json:"project,omitempty"`
	Dismiss       string `json:"dismiss,omitempty"`
	Apply         string `json:"apply,omitempty"`
	ApplyAll      bool   `json:"apply_all,omitempty"`
}

// CompanyKeyNoticesResponse is returned by POST /api/vault/company-keys/notices.
type CompanyKeyNoticesResponse struct {
	Notices []CompanyKeyNotice `json:"notices"`
}

// CompanyKeysMoveRequest is the body of POST /api/vault/company-keys.
type CompanyKeysMoveRequest struct {
	LeaveOut []string `json:"leave_out"`
}

// CompanyKeysMoveResponse is returned by POST /api/vault/company-keys.
type CompanyKeysMoveResponse struct {
	Moved   int `json:"moved"`
	LeftOut int `json:"left_out"`
}

// SecretsSchema is the root schema container exported to secrets.schema.json.
type SecretsSchema struct {
	CompanyKeyItem                CompanyKeyItem                `json:"company_key_item"`
	CompanyKeyMoveRow             CompanyKeyMoveRow             `json:"company_key_move_row"`
	CompanyKeyNotice              CompanyKeyNotice              `json:"company_key_notice"`
	CompanyKeyNoticesRequest      CompanyKeyNoticesRequest      `json:"company_key_notices_request"`
	CompanyKeyNoticesResponse     CompanyKeyNoticesResponse     `json:"company_key_notices_response"`
	CompanyKeyTarget              CompanyKeyTarget              `json:"company_key_target"`
	CompanyKeys                   CompanyKeys                   `json:"company_keys"`
	CompanyKeysMoveRequest        CompanyKeysMoveRequest        `json:"company_keys_move_request"`
	CompanyKeysMoveResponse       CompanyKeysMoveResponse       `json:"company_keys_move_response"`
	DecryptRequest                SecretDecryptRequest          `json:"decrypt_request"`
	EncryptRequest                SecretEncryptRequest          `json:"encrypt_request"`
	EncryptResponse               SecretEncryptResponse         `json:"encrypt_response"`
	GlobalSecret                  GlobalSecretEntry             `json:"global_secret"`
	SaveCompanyKeyRequest         SaveCompanyKeyRequest         `json:"save_company_key_request"`
	SaveGlobalSecretRequest       SaveGlobalSecretRequest       `json:"save_global_secret_request"`
	SecretSourceRow               SecretSourceRow               `json:"secret_source_row"`
	SecretSources                 SecretSources                 `json:"secret_sources"`
	StoreProjectSecret            StoreProjectSecretRequest     `json:"store_project_secret"`
	Success                       SecretsSuccessResponse        `json:"success"`
	UpdateCompanyKeyAccessRequest UpdateCompanyKeyAccessRequest `json:"update_company_key_access_request"`
	ValueResponse                 SecretValueResponse           `json:"value_response"`
}
