package server

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"

	"github.com/gorilla/mux"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// globalSecretEntry holds a single env-based global secret (name + plaintext value)
type globalSecretEntry struct {
	Name    string
	Value   string
	Managed bool
}

// Retained only as one-off migration inventory; runtime uses managedGlobals.
var globalSecrets []globalSecretEntry

// legacyEnvironmentSecrets is read only by the operator migration.
func legacyEnvironmentSecrets() []globalSecretEntry {
	rows := []globalSecretEntry{}
	for _, item := range os.Environ() {
		if !strings.HasPrefix(item, "GLOBAL_SECRET_") {
			continue
		}
		name, value, ok := strings.Cut(strings.TrimPrefix(item, "GLOBAL_SECRET_"), "=")
		if ok && globalSecretNamePattern.MatchString(name) {
			rows = append(rows, globalSecretEntry{Name: name, Value: value})
		}
	}
	return rows
}

// getGlobalSecrets snapshots environment and encrypted admin-managed globals.
func getGlobalSecrets() []globalSecretEntry {
	return sortedGlobalSecrets()
}

// handleGetGlobalSecrets returns the names of global secrets (no values exposed)
// GET /api/secrets/global
func (api *StreamingAPI) handleGetGlobalSecrets(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	userID := GetUserIDFromContext(r.Context())
	var globals []globalSecretEntry
	if r.URL.Query().Get("manage") == "true" {
		if !canManageGlobalSecrets(userID) {
			globalSecretError(w, errGlobalAdmin)
			return
		}
		if err := syncVaultSecretMetadata(r.Context(), userID); err != nil {
			writeUsersError(w, 503, err.Error())
			return
		}
		for _, s := range getGlobalSecrets() {
			if !isVaultSecretName(s.Name) {
				globals = append(globals, s)
			}
		}
	} else {
		var err error
		globals, err = permittedGlobalSecrets(r.Context(), userID)
		if err != nil {
			writeUsersError(w, 503, err.Error())
			return
		}
	}
	result := make([]apicontract.GlobalSecretEntry, len(globals))
	for i, s := range globals {
		result[i] = apicontract.GlobalSecretEntry{Name: s.Name, Managed: s.Managed}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(result)
}

// Wire shapes live in pkg/apicontract (secrets.schema.json).
type (
	secretEncryptRequest  = apicontract.SecretEncryptRequest
	secretEncryptResponse = apicontract.SecretEncryptResponse
	secretDecryptRequest  = apicontract.SecretDecryptRequest
	secretDecryptResponse = apicontract.SecretValueResponse
	storeSecretRequest    = apicontract.StoreProjectSecretRequest
)

// deriveSecretsKey derives a 32-byte AES-256 key from AUTH_SECRET using HMAC-SHA256
func deriveSecretsKey() []byte {
	return deriveSecretsKeyFromSecret(GetAuthSecret())
}

// deriveSecretsKeyFromSecret derives a 32-byte AES-256 key from the provided secret using HMAC-SHA256.
func deriveSecretsKeyFromSecret(secret []byte) []byte {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("secrets-encryption-key"))
	return mac.Sum(nil) // 32 bytes = AES-256
}

// handleEncryptSecret encrypts a plaintext value using AES-256-GCM
// POST /api/secrets/encrypt
func (api *StreamingAPI) handleEncryptSecret(w http.ResponseWriter, r *http.Request) {
	var req secretEncryptRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.Value == "" {
		http.Error(w, "Value is required", http.StatusBadRequest)
		return
	}

	userID := GetUserIDFromContext(r.Context())

	key := deriveSecretsKey()
	block, err := aes.NewCipher(key)
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to create cipher: %v", err), http.StatusInternalServerError)
		return
	}

	aesGCM, err := cipher.NewGCM(block)
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to create GCM: %v", err), http.StatusInternalServerError)
		return
	}

	nonce := make([]byte, aesGCM.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		http.Error(w, fmt.Sprintf("Failed to generate nonce: %v", err), http.StatusInternalServerError)
		return
	}

	// Use the caller id as additional authenticated data so only the same
	// session can unwrap this transport ciphertext before the server
	// re-binds it to a workflow box or managed global.
	aad := []byte(userID)
	ciphertext := aesGCM.Seal(nonce, nonce, []byte(req.Value), aad)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(secretEncryptResponse{
		Encrypted: base64.StdEncoding.EncodeToString(ciphertext),
	})
}

// handleDecryptSecret decrypts an AES-256-GCM encrypted value
// POST /api/secrets/decrypt
func (api *StreamingAPI) handleDecryptSecret(w http.ResponseWriter, r *http.Request) {
	var req secretDecryptRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.Encrypted == "" {
		http.Error(w, "Encrypted value is required", http.StatusBadRequest)
		return
	}

	userID := GetUserIDFromContext(r.Context())

	data, err := base64.StdEncoding.DecodeString(req.Encrypted)
	if err != nil {
		http.Error(w, "Invalid base64 encoding", http.StatusBadRequest)
		return
	}

	key := deriveSecretsKey()
	block, err := aes.NewCipher(key)
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to create cipher: %v", err), http.StatusInternalServerError)
		return
	}

	aesGCM, err := cipher.NewGCM(block)
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to create GCM: %v", err), http.StatusInternalServerError)
		return
	}

	nonceSize := aesGCM.NonceSize()
	if len(data) < nonceSize {
		http.Error(w, "Encrypted data too short", http.StatusBadRequest)
		return
	}

	nonce, ciphertext := data[:nonceSize], data[nonceSize:]

	// Use the caller id as AAD — transport ciphertext only unwraps in the
	// session that created it.
	aad := []byte(userID)
	plaintext, err := aesGCM.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		http.Error(w, "Decryption failed — invalid key or data", http.StatusForbidden)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(secretDecryptResponse{
		Value: string(plaintext),
	})
}

// decryptSecretValue unwraps transport ciphertext produced by
// /api/secrets/encrypt in the caller's session (caller id is the AAD).
// Callers re-bind the plaintext to a workflow box or managed global; the
// ciphertext itself is never stored as a secret.
func decryptSecretValue(encryptedBase64 string, userID string) (string, error) {
	return decryptSecretValueWithAAD(encryptedBase64, []byte(userID))
}

// secretWorkspacePathForRequest maps the product-relative workspace path used
// by the browser to the same private path used by the product runtime. Without
// this normalization the live agent writes _users/<id>/Chats/... while the
// setup pane reads a different, empty document keyed by Chats/....
func secretWorkspacePathForRequest(r *http.Request, raw string) (string, error) {
	userID := GetUserIDFromContext(r.Context())
	clean, err := cleanAgentProfileWorkspace(raw, userID)
	if err != nil {
		return "", err
	}
	return agentProfileRuntimeWorkspace(userID, clean), nil
}

// logProjectSecretStoreRefused explains a refused project-key save from the log (#7990). Names only, never the value.
func logProjectSecretStoreRefused(r *http.Request, workspacePath, name, reason string) {
	log.Printf("[SECRETS] event=project_secret_store_refused user=%s workspace=%q name=%q reason=%s", logUsernameForUserID(GetUserIDFromContext(r.Context())), workspacePath, name, reason)
}

// handleStoreWorkflowSecret saves a secret for a Crew, Goal, Flow or Code project in its owner's Vault (My accounts) and
// uses it in the project (project_owner_vault.go). Owner only.
// PUT /api/secrets/workflow/store
//
// The client sends encrypted_value from /api/secrets/encrypt (bound to the caller).
func (api *StreamingAPI) handleStoreWorkflowSecret(w http.ResponseWriter, r *http.Request) {
	var req storeSecretRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		logProjectSecretStoreRefused(r, "", "", "invalid_body")
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.WorkspacePath == "" || req.Name == "" || req.EncryptedValue == "" {
		logProjectSecretStoreRefused(r, req.WorkspacePath, req.Name, "missing_field")
		http.Error(w, "workspace_path, name, and encrypted_value are required", http.StatusBadRequest)
		return
	}
	workspacePath, err := secretWorkspacePathForRequest(r, req.WorkspacePath)
	if err != nil {
		logProjectSecretStoreRefused(r, req.WorkspacePath, req.Name, "invalid_workspace_path")
		http.Error(w, "Invalid workspace_path", http.StatusBadRequest)
		return
	}
	claims := GetUserFromContext(r.Context())
	if crew, ok := resolveCrewPath(r.Context(), GetUserIDFromContext(r.Context()), workspacePath); ok {
		if crew.Rest != "" || crewAccessFor(claims, crew) != crewAccessOwner {
			logCollaboratorViewRefusal(crewProjectIDForWorkspace(crew.Root), "", GetUserIDFromContext(r.Context()), "secrets", "not_maintainer")
			writeWorkflowPermissionDenied(w, "write")
			return
		}
	} else if !requireWorkflowOwner(w, r, workspacePath) {
		return
	}

	userID := GetUserIDFromContext(r.Context())
	plaintext, err := decryptSecretValue(req.EncryptedValue, userID)
	if err != nil {
		// Usually a value encrypted by another server (a Mac app encrypting for an online project, #7990).
		logProjectSecretStoreRefused(r, req.WorkspacePath, req.Name, "transport_decrypt_failed")
		http.Error(w, "encrypted_value must be produced by /api/secrets/encrypt in this session", http.StatusBadRequest)
		return
	}
	full, _, err := api.saveProjectSecret(r.Context(), userID, workspacePath, req.Name, plaintext, "")
	if errors.Is(err, errProjectSecretOwner) || errors.Is(err, errCrewVaultOwner) {
		http.Error(w, err.Error()+".", http.StatusForbidden)
		return
	}
	if err != nil {
		log.Printf("[SECRETS] Failed to save a project secret: %v", err)
		http.Error(w, "Could not save this secret: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if serverCrewForPath(workspacePath) == "" {
		if err := selectProjectSecret(r.Context(), crewProfileID, workspacePath, full); err != nil {
			log.Printf("[SECRETS] Saved a project secret but could not select it: %v", err)
			http.Error(w, "The secret was saved in your Vault, but this project could not be set to use it. Tick it in the list.", http.StatusInternalServerError)
			return
		}
	}
	publishCrewPanelForPerson(userID)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(apicontract.SecretsSuccessResponse{Success: true})
}

// handleDeleteWorkflowSecret stops a project using a secret; its value stays in the owner's Vault. Owners only.
// DELETE /api/secrets/workflow/store/{name}?workspace_path=Workflow/foo
func (api *StreamingAPI) handleDeleteWorkflowSecret(w http.ResponseWriter, r *http.Request) {
	name := mux.Vars(r)["name"]
	workspacePath := r.URL.Query().Get("workspace_path")
	if name == "" || workspacePath == "" {
		http.Error(w, "Secret name and workspace_path are required", http.StatusBadRequest)
		return
	}
	var err error
	workspacePath, err = secretWorkspacePathForRequest(r, workspacePath)
	if err != nil {
		http.Error(w, "Invalid workspace_path", http.StatusBadRequest)
		return
	}
	claims := GetUserFromContext(r.Context())
	if crew, ok := resolveCrewPath(r.Context(), GetUserIDFromContext(r.Context()), workspacePath); ok {
		if crew.Rest != "" || crewAccessFor(claims, crew) != crewAccessOwner {
			logCollaboratorViewRefusal(crewProjectIDForWorkspace(crew.Root), "", GetUserIDFromContext(r.Context()), "secrets", "not_maintainer")
			writeWorkflowPermissionDenied(w, "write")
			return
		}
	} else if !requireWorkflowOwner(w, r, workspacePath) {
		return
	}

	if err := unselectProjectSecret(r.Context(), crewProfileID, workspacePath, name); err != nil {
		log.Printf("[SECRETS] Failed to remove a secret from a project: %v", err)
		http.Error(w, "Could not remove this secret from the project", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(apicontract.SecretsSuccessResponse{Success: true})
}
