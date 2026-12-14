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

// CompanyKeys is returned by GET /api/vault/company-keys.
type CompanyKeys struct {
	On     bool                `json:"on"`
	Admin  bool                `json:"admin"`
	Keys   []string            `json:"keys"`
	ToMove []CompanyKeyMoveRow `json:"to_move,omitempty"`
	Note   string              `json:"note,omitempty"`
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
	CompanyKeyMoveRow       CompanyKeyMoveRow         `json:"company_key_move_row"`
	CompanyKeys             CompanyKeys               `json:"company_keys"`
	CompanyKeysMoveRequest  CompanyKeysMoveRequest    `json:"company_keys_move_request"`
	CompanyKeysMoveResponse CompanyKeysMoveResponse   `json:"company_keys_move_response"`
	DecryptRequest          SecretDecryptRequest      `json:"decrypt_request"`
	EncryptRequest          SecretEncryptRequest      `json:"encrypt_request"`
	EncryptResponse         SecretEncryptResponse     `json:"encrypt_response"`
	GlobalSecret            GlobalSecretEntry         `json:"global_secret"`
	SaveGlobalSecretRequest SaveGlobalSecretRequest   `json:"save_global_secret_request"`
	SecretSourceRow         SecretSourceRow           `json:"secret_source_row"`
	SecretSources           SecretSources             `json:"secret_sources"`
	StoreProjectSecret      StoreProjectSecretRequest `json:"store_project_secret"`
	Success                 SecretsSuccessResponse    `json:"success"`
	ValueResponse           SecretValueResponse       `json:"value_response"`
}
