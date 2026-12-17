package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/claudeauth"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/llmguard"
	"github.com/manishiitg/mcpagent/llm"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/picli"
)

const (
	providerConnectionsPath       = "config/provider-connections.json"
	providerConnectionHistoryPath = "config/provider-connection-history.json"
)

var providerConnectionsMu sync.Mutex

// ProviderConnection is safe public metadata. Credentials are stored only in
// the encrypted registry and resolved for an authorized execution principal.
type ProviderConnection = apicontract.ProviderConnection
type storedProviderConnection struct {
	ProviderConnection
	Credential          string `json:"credential"`
	AccentColorOverride bool   `json:"accent_color_override,omitempty"`
	Removed             bool   `json:"-"`
}

// Keep only the metadata needed to attribute historical costs after an
// account's credential and runtime files have been deleted.
type providerConnectionHistory struct {
	ID          string `json:"id"`
	Provider    string `json:"provider"`
	DisplayName string `json:"display_name"`
	OwnerUserID string `json:"owner_user_id"`
}

func loadProviderConnectionHistory(ctx context.Context) ([]providerConnectionHistory, error) {
	raw, exists, err := readFileFromWorkspace(ctx, providerConnectionHistoryPath)
	if err != nil || !exists {
		return nil, err
	}
	ciphertext, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid provider connection history storage")
	}
	plain, err := decryptProviderKeys(ciphertext)
	if err != nil {
		return nil, fmt.Errorf("cannot decrypt provider connection history")
	}
	var records []providerConnectionHistory
	if err := json.Unmarshal(plain, &records); err != nil {
		return nil, fmt.Errorf("invalid provider connection history records")
	}
	return records, nil
}

func saveProviderConnectionHistory(ctx context.Context, records []providerConnectionHistory) error {
	plain, err := json.Marshal(records)
	if err != nil {
		return err
	}
	ciphertext, err := encryptProviderKeys(plain)
	if err != nil {
		return err
	}
	return writeFileToWorkspace(ctx, providerConnectionHistoryPath, base64.StdEncoding.EncodeToString(ciphertext))
}

// The registry is cached in memory: this server is its only writer, so it is
// read from the workspace once (per workspace API) and every save through
// saveProviderConnections updates the cache. A turn therefore never waits on
// the workspace to admit its account.
var providerConnectionsCache struct {
	sync.Mutex
	url     string
	loaded  bool
	records []storedProviderConnection
}

func copyProviderConnections(records []storedProviderConnection) []storedProviderConnection {
	return append([]storedProviderConnection(nil), records...)
}

func loadProviderConnections(ctx context.Context) ([]storedProviderConnection, error) {
	url := getWorkspaceAPIURL()
	providerConnectionsCache.Lock()
	if providerConnectionsCache.loaded && providerConnectionsCache.url == url {
		records := copyProviderConnections(providerConnectionsCache.records)
		providerConnectionsCache.Unlock()
		return records, nil
	}
	providerConnectionsCache.Unlock()
	records, err := readProviderConnections(ctx)
	if err != nil {
		return nil, err
	}
	providerConnectionsCache.Lock()
	providerConnectionsCache.url, providerConnectionsCache.loaded, providerConnectionsCache.records = url, true, copyProviderConnections(records)
	providerConnectionsCache.Unlock()
	return records, nil
}

func readProviderConnections(ctx context.Context) ([]storedProviderConnection, error) {
	raw, exists, err := readFileFromWorkspace(ctx, providerConnectionsPath)
	if err != nil || !exists {
		return nil, err
	}
	ciphertext, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid provider connection storage")
	}
	plain, err := decryptProviderKeys(ciphertext)
	if err != nil {
		return nil, fmt.Errorf("cannot decrypt provider connections")
	}
	var records []storedProviderConnection
	if err := json.Unmarshal(plain, &records); err != nil {
		return nil, fmt.Errorf("invalid provider connection records")
	}
	return records, nil
}

func saveProviderConnections(ctx context.Context, records []storedProviderConnection) error {
	plain, err := json.Marshal(records)
	if err != nil {
		return err
	}
	ciphertext, err := encryptProviderKeys(plain)
	if err != nil {
		return err
	}
	if err := writeFileToWorkspace(ctx, providerConnectionsPath, base64.StdEncoding.EncodeToString(ciphertext)); err != nil {
		providerConnectionsCache.Lock()
		providerConnectionsCache.loaded = false
		providerConnectionsCache.Unlock()
		return err
	}
	providerConnectionsCache.Lock()
	providerConnectionsCache.url, providerConnectionsCache.loaded, providerConnectionsCache.records = getWorkspaceAPIURL(), true, copyProviderConnections(records)
	providerConnectionsCache.Unlock()
	return nil
}

func connectionCredentialKeys(record storedProviderConnection) (*llm.ProviderAPIKeys, error) {
	if record.AuthMethod == "cli_login" {
		// The CLI's own login, kept in the account's private HOME (and
		// CLAUDE_CONFIG_DIR / XDG dirs, see connectionAPIKeys). Empty keys
		// mean "use the stored login", never the server's.
		if !providerSupportsPrivateCLILogin(record.Provider) {
			return nil, fmt.Errorf("isolated browser login is unavailable for this provider; use a token or API key")
		}
		empty := ""
		return &llm.ProviderAPIKeys{ClaudeCodeOAuthToken: &empty, CodexCLI: &empty, CursorCLI: &empty, MuseCLI: &empty, AgyCLI: &empty}, nil
	}
	if strings.TrimSpace(record.Credential) == "" {
		return nil, fmt.Errorf("provider connection needs authentication")
	}
	keys := &llm.ProviderAPIKeys{}
	switch record.Provider {
	case "claude-code":
		keys.ClaudeCodeOAuthToken = &record.Credential
	case "codex-cli":
		keys.CodexCLI = &record.Credential
	case "cursor-cli":
		keys.CursorCLI = &record.Credential
	case "muse-cli":
		keys.MuseCLI = &record.Credential
	case "agy-cli":
		keys.AgyCLI = &record.Credential
	case "pi-cli":
		if record.UnderlyingProvider == "" && record.ViaConnection == "" {
			return nil, fmt.Errorf("Pi connection requires an underlying provider")
		}
		keys.PiProviderKeys = map[string]string{}
		if record.UnderlyingProvider != "" {
			keys.PiProviderKeys[record.UnderlyingProvider] = record.Credential
		}
		if record.UnderlyingProvider == byokCustomProvider && record.ViaConnection == "" {
			// The account's own endpoint: Pi learns it from a staged
			// models.json that names the key only by its variable.
			models := make([]string, 0, len(record.AllowedModels))
			for _, model := range record.AllowedModels {
				models = append(models, strings.TrimPrefix(model, byokCustomProvider+"/"))
			}
			custom := &picli.PiCustomProvider{Name: byokCustomProvider, BaseURL: record.BaseURL, Models: models}
			if err := custom.Validate(); err != nil {
				return nil, fmt.Errorf("the OpenAI-compatible account needs its base URL and at least one model")
			}
			keys.PiCustomProvider = custom
		}
	default:
		return nil, fmt.Errorf("unsupported provider connection")
	}
	return keys, nil
}

// connectionAPIKeys admits account id for scope (see admitProviderAccount)
// and returns the credentials a run on it uses. It runs on every turn: a
// denied account errors and never falls back to another account.
func (api *StreamingAPI) connectionAPIKeys(ctx context.Context, scope providerAccountScope, provider, id string) (*llm.ProviderAPIKeys, error) {
	record, err := api.admitProviderAccount(ctx, scope, provider, id)
	if err != nil {
		return nil, err
	}
	if record == nil {
		return MergedProviderAPIKeys(ctx), nil
	}
	return providerConnectionRuntimeKeys(*record)
}

// providerConnectionHome is a user account's own HOME. Its CLI logins live
// here, never in the service HOME.
func providerConnectionHome(id string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "state", "agentworks", "provider-connections", id, "home"), nil
}

func providerConnectionRuntimeKeys(record storedProviderConnection) (*llm.ProviderAPIKeys, error) {
	keys, err := connectionCredentialKeys(record)
	if err != nil {
		return nil, err
	}
	accountHome, err := providerConnectionHome(record.ID)
	if err != nil {
		return nil, err
	}
	// A company account signs in only with what this Mac writes for it. A login file linked in from elsewhere (seen:
	// .codex/auth.json linked to the person's own Codex login) would make it refuse to start: drop the link, never its
	// target.
	if record.ViaConnection != "" && checkPrivateProviderCredentialLinks(accountHome) != nil {
		log.Printf("[DESKTOP_ACCOUNT] company %s account %s: removed a login file linked from elsewhere", record.Provider, record.ID)
		if err := detachPrivateProviderCredentialLinks(accountHome); err != nil {
			return nil, err
		}
	}
	if err := checkPrivateProviderCredentialLinks(accountHome); err != nil {
		return nil, err
	}
	keys.RuntimeEnvironment = map[string]string{
		"HOME":                accountHome,
		"XDG_CONFIG_HOME":     filepath.Join(accountHome, ".config"),
		"XDG_DATA_HOME":       filepath.Join(accountHome, ".local", "share"),
		"XDG_STATE_HOME":      filepath.Join(accountHome, ".local", "state"),
		"CODEX_HOME":          filepath.Join(accountHome, ".codex"),
		"CLAUDE_CONFIG_DIR":   filepath.Join(accountHome, ".claude"),
		"CURSOR_CONFIG_DIR":   filepath.Join(accountHome, ".cursor"),
		"PI_CODING_AGENT_DIR": filepath.Join(accountHome, ".pi", "agent"),
	}
	for _, dir := range keys.RuntimeEnvironment {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, fmt.Errorf("cannot prepare provider connection storage")
		}
	}
	if record.ViaConnection != "" {
		switch record.Provider {
		case "muse-cli":
			keys.RuntimeEnvironment[llmtypes.MuseBaseURLKey] = companyAccountBaseURL(record)
		case "cursor-cli":
			// The Cursor SDK talks to this Mac's backend and signs in with the placeholder login in the account home.
			keys.RuntimeEnvironment[llmtypes.CursorBackendURLKey] = strings.TrimSuffix(companyAccountBaseURL(record), "/v1") + "/cursor"
			// Cursor reads its login from ~/.cursor on a Mac and ~/.config/cursor on Linux.
			login, _ := json.Marshal(map[string]string{"accessToken": record.Credential, "refreshToken": record.Credential})
			for _, dir := range []string{filepath.Join(keys.RuntimeEnvironment["HOME"], ".cursor"), filepath.Join(keys.RuntimeEnvironment["XDG_CONFIG_HOME"], "cursor")} {
				if os.MkdirAll(dir, 0700) != nil || os.WriteFile(filepath.Join(dir, "auth.json"), login, 0600) != nil {
					return nil, fmt.Errorf("cannot configure Cursor for the company account")
				}
			}
			// The Cursor SDK on a Mac reads its own login record (~/.cursor/sdk/auth.json: a backend and a key); the key
			// is the placeholder, exchanged on this Mac for the same placeholder session.
			sdkLogin, _ := json.Marshal(map[string]any{"version": 1, "backendUrl": keys.RuntimeEnvironment[llmtypes.CursorBackendURLKey], "apiKey": record.Credential, "createdAtMs": time.Now().UnixMilli()})
			sdkDir := filepath.Join(keys.RuntimeEnvironment["HOME"], ".cursor", "sdk")
			if os.MkdirAll(sdkDir, 0700) != nil || os.WriteFile(filepath.Join(sdkDir, "auth.json"), sdkLogin, 0600) != nil {
				return nil, fmt.Errorf("cannot configure Cursor for the company account")
			}
		case "claude-code":
			// Claude Code adds /v1/messages itself.
			keys.RuntimeEnvironment[llmtypes.AnthropicBaseURLKey] = strings.TrimSuffix(companyAccountBaseURL(record), "/v1")
		case "codex-cli":
			// A confined Codex gets a home of its own with only the login linked in, so the address also goes on its
			// command line (llmtypes.CodexBaseURLKey); the config keeps it for an unconfined run.
			keys.RuntimeEnvironment[llmtypes.CodexBaseURLKey] = companyAccountBaseURL(record)
			config := fmt.Sprintf("cli_auth_credentials_store = \"file\"\nopenai_base_url = %q\n", companyAccountBaseURL(record))
			if err := os.WriteFile(filepath.Join(keys.RuntimeEnvironment["CODEX_HOME"], "config.toml"), []byte(config), 0600); err != nil {
				return nil, fmt.Errorf("cannot configure Codex for the company account")
			}
			// Codex's app server reads its key only from its login file (not CODEX_API_KEY), so the account's key is
			// saved there the way `codex login --with-api-key` does; without it Codex sent no key ("Unknown account").
			login, _ := json.Marshal(map[string]string{"auth_mode": "apikey", "OPENAI_API_KEY": record.Credential})
			if err := os.WriteFile(filepath.Join(keys.RuntimeEnvironment["CODEX_HOME"], "auth.json"), login, 0600); err != nil {
				return nil, fmt.Errorf("cannot configure Codex for the company account")
			}
		case "pi-cli":
			if err := prepareCompanyPiRuntime(record, keys); err != nil {
				return nil, err
			}
		}
	}
	if record.AuthMethod == providerAuthServerLogin && record.Provider == "codex-cli" {
		// The login stays in the owner's proxy (personal_server_login.go): Codex sends its model requests to this
		// server's relay, which uses it, and holds only the account's placeholder as an API-key login.
		keys.RuntimeEnvironment[llmtypes.CodexBaseURLKey] = personalModelProxyBase(record)
		login, _ := json.Marshal(map[string]string{"auth_mode": "apikey", "OPENAI_API_KEY": record.Credential})
		if err := os.WriteFile(filepath.Join(keys.RuntimeEnvironment["CODEX_HOME"], "auth.json"), login, 0600); err != nil {
			return nil, fmt.Errorf("cannot configure Codex for the account")
		}
	}
	if record.Provider == "codex-cli" {
		configPath := filepath.Join(keys.RuntimeEnvironment["CODEX_HOME"], "config.toml")
		if _, err := os.Stat(configPath); os.IsNotExist(err) {
			if err := os.WriteFile(configPath, []byte("cli_auth_credentials_store = \"file\"\n"), 0600); err != nil {
				return nil, fmt.Errorf("cannot configure Codex credential storage")
			}
		}
	}
	return keys, nil
}

// withConnectionResolver attaches the per-turn account resolver for scope.
// A model that names no account resolves to the server account through the
// same admission (llmguard.WithServerAccountAdmission) and keeps the keys
// the caller layered for this run.
func (api *StreamingAPI) withConnectionResolver(keys *llm.ProviderAPIKeys, scope providerAccountScope) *llm.ProviderAPIKeys {
	keys = keys.Clone()
	if keys == nil {
		keys = &llm.ProviderAPIKeys{}
	}
	keys.ResolveConnection = func(ctx context.Context, provider llm.Provider, id string) (*llm.ProviderAPIKeys, error) {
		if strings.HasPrefix(id, llmguard.ServerDefaultConnectionPrefix) {
			if _, err := api.admitProviderAccount(ctx, scope, string(provider), id); err != nil {
				return nil, err
			}
			logTurnLogin(scope, string(provider), id, nil)
			if modelProxySignedInAs(string(provider)) != "" {
				return companyProxyServerRuntimeKeys(string(provider), keys)
			}
			return keys.Clone(), nil
		}
		record, err := api.admitProviderAccount(ctx, scope, string(provider), id)
		if err != nil {
			return nil, err
		}
		logTurnLogin(scope, string(provider), id, record)
		if record == nil {
			merged := MergedProviderAPIKeys(ctx)
			if modelProxySignedInAs(string(provider)) != "" {
				return companyProxyServerRuntimeKeys(string(provider), merged)
			}
			return merged, nil
		}
		return providerConnectionRuntimeKeys(*record)
	}
	return keys
}

// logTurnLogin names whose AI login a turn uses, so a Crew co-owner's turn can be checked: company (the server's
// shared account), own (the person's own account) or shared (another person's account shared with them, with its
// owner). A turn never uses another person's account unless it is shared with them; no credentials are logged.
func logTurnLogin(scope providerAccountScope, provider, id string, record *storedProviderConnection) {
	login, owner := "company", ""
	if record != nil {
		login, owner = "own", record.OwnerUserID
		if record.OwnerUserID != scope.Principal {
			login = "shared"
		}
	}
	log.Printf("[TURN_LOGIN] provider=%s account=%s login=%s account_owner=%s user=%s workspace=%s", provider, canonicalProviderConnectionID(provider, id), login, owner, scope.Principal, scope.WorkspacePath)
}

// The HTTP handlers for provider accounts live in provider_account_routes.go.

// Remove ambient CLI credentials before applying this connection's identity.
func providerConnectionSetupEnvironment(label string, keys *llm.ProviderAPIKeys, serverAccount ...bool) []string {
	before := os.Environ()
	blocked := map[string]bool{}
	if len(serverAccount) == 0 || !serverAccount[0] {
		for _, name := range llmtypes.ProviderAccountCredentialNames() {
			blocked[name] = true
		}
	}
	env := []string{}
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if !blocked[key] {
			env = append(env, entry)
		}
	}
	opts := &llmtypes.CallOptions{}
	llmtypes.WithProviderAccountEnvironment(keys.RuntimeEnvironment)(opts)
	env = llmtypes.MergeCodingAgentSecretEnvironment(env, opts)
	for name, value := range map[string]*string{"CODEX_API_KEY": keys.CodexCLI, "CURSOR_API_KEY": keys.CursorCLI, "META_API_KEY": keys.MuseCLI, "GEMINI_API_KEY": keys.AgyCLI} {
		if value != nil && *value != "" {
			env = append(env, name+"="+*value)
		}
	}
	if keys.ClaudeCodeOAuthToken != nil && *keys.ClaudeCodeOAuthToken != "" {
		token := *keys.ClaudeCodeOAuthToken
		env = append(env, claudeauth.CredentialEnvVar(token)+"="+token)
	}
	logChildEnv(label, before, env)
	return env
}

// providerSupportsPrivateCLILogin lists the CLIs whose login lives under
// the HOME / XDG / CLAUDE_CONFIG_DIR a private account gets, so signing in
// for the account never touches the server's own login.
func providerSupportsPrivateCLILogin(provider string) bool {
	switch provider {
	case "claude-code", "codex-cli", "cursor-cli", "muse-cli", "agy-cli", "pi-cli":
		return true
	}
	return false
}

func canonicalProviderConnectionID(provider, id string) string {
	if id == "" {
		return "global:" + provider
	}
	return id
}

// Deployments can permit private accounts while keeping shared provider/model
// administration locked. Without this opt-in, existing lock behavior remains.
func personalProviderConnectionsLocked(provider string) bool {
	allow := strings.ToLower(strings.TrimSpace(os.Getenv("ALLOW_PERSONAL_PROVIDER_CONNECTIONS")))
	return isProviderLocked(provider) && allow != "true" && allow != "1"
}

// localServerAccountReadyForDefault reports whether this host's own login (global:<provider>) is
// configured and not paused, so a Mac prefers its own CLI login over a synced company account
// (ViaConnection != "") when a chat names no account (#8711, matching frontend switchAccountFor / #6224).
// Swappable in tests.
var localServerAccountReadyForDefault = func(ctx context.Context, provider string) bool {
	if availability, err := effectiveServerAccountAvailability(ctx, provider); err == nil && availability.Paused {
		return false
	}
	configured, _ := providerAuthConfigured(provider, MergedProviderAPIKeys(ctx))
	return configured
}

// ownDefaultProviderAccountID is the account a Crew or Code chat uses when it names none:
//  1. The person's own account on this host (ViaConnection == ""), newest first, skipping paused/signed-out.
//  2. This host's own login (global:<provider>, returned as "") when configured and not paused — matching
//     frontend ownDefaultConnectionId / switchAccountFor (#6224, #8711).
//  3. A synced server account (ViaConnection != "", preferring OwnOnServer) only when neither (1) nor (2)
//     is ready, so Macs with only a company account still work with zero setup (owner, 4 Nov).
//
// An account chosen explicitly in the project or chat, global:<provider> included, always wins over this default.
func ownDefaultProviderAccountID(ctx context.Context, userID, provider string) string {
	userID, provider = strings.TrimSpace(userID), strings.TrimSpace(provider)
	if userID == "" || provider == "" || personalProviderConnectionsLocked(provider) {
		return ""
	}
	providerConnectionsMu.Lock()
	records, err := loadProviderConnections(ctx)
	providerConnectionsMu.Unlock()
	if err != nil {
		return ""
	}
	bestLocal, bestSynced := "", ""
	var bestLocalAt, bestSyncedAt time.Time
	bestSyncedOwn := false
	for _, record := range records {
		if record.Removed || record.Paused || record.Scope != "user" || record.OwnerUserID != userID || record.Provider != provider {
			continue
		}
		if configured, ok := cachedProviderAccountConfigured(record.ID); ok && configured != nil && !*configured {
			continue
		}
		if strings.TrimSpace(record.ViaConnection) != "" {
			if bestSynced == "" || (record.OwnOnServer && !bestSyncedOwn) || (record.OwnOnServer == bestSyncedOwn && record.UpdatedAt.After(bestSyncedAt)) {
				bestSynced, bestSyncedAt, bestSyncedOwn = record.ID, record.UpdatedAt, record.OwnOnServer
			}
			continue
		}
		if bestLocal == "" || record.UpdatedAt.After(bestLocalAt) {
			bestLocal, bestLocalAt = record.ID, record.UpdatedAt
		}
	}
	if bestLocal != "" {
		logOnChange("default_account|"+userID+"|"+provider+"|"+bestLocal+"|own_local",
			"[CHAT_ACCOUNT] event=default_account provider=%s person=%s chosen=%s reason=own_local synced_present=%t",
			provider, userID, bestLocal, bestSynced != "")
		return bestLocal
	}
	if bestSynced != "" {
		if localServerAccountReadyForDefault(ctx, provider) {
			logOnChange("default_account|"+userID+"|"+provider+"|global:"+provider+"|local_host_login",
				"[CHAT_ACCOUNT] event=default_account provider=%s person=%s chosen=global:%s reason=local_host_login skipped_synced=%s",
				provider, userID, provider, bestSynced)
			return ""
		}
		logOnChange("default_account|"+userID+"|"+provider+"|"+bestSynced+"|synced_company_fallback",
			"[CHAT_ACCOUNT] event=default_account provider=%s person=%s chosen=%s reason=synced_company_fallback own_on_server=%t",
			provider, userID, bestSynced, bestSyncedOwn)
		return bestSynced
	}
	return ""
}

// Old setup confinement linked personal credential files to the server home.
// Never admit such a link, even if the registry marks the account private.
var privateProviderCredentialPaths = []string{
	".claude/.credentials.json", ".codex/auth.json", ".config/cursor/auth.json",
	".cursor/cli-config.json", ".cursor/sdk/auth.json", ".config/muse/auth.json",
	".pi/agent/auth.json",
}

func checkPrivateProviderCredentialLinks(home string) error {
	for _, rel := range privateProviderCredentialPaths {
		path := filepath.Join(home, rel)
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("cannot inspect private provider login")
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("private provider login is linked to another account; reconnect this account")
		}
	}
	return nil
}

// Reauthentication starts with an independent file. Only remove the link,
// never copy or modify the account it previously pointed at.
func detachPrivateProviderCredentialLinks(home string) error {
	for _, rel := range privateProviderCredentialPaths {
		path := filepath.Join(home, rel)
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("cannot inspect private provider login")
		}
		if info.Mode()&os.ModeSymlink != 0 {
			if err := os.Remove(path); err != nil {
				return fmt.Errorf("cannot detach private provider login")
			}
		}
	}
	return nil
}
