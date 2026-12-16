package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
)

// claudeAILinkPlatformHeader is the truthful client platform header verified
// against Anthropic's /v1/code/sessions endpoint (#8241).
const (
	claudeAILinkPlatformHeader   = "agentworks"
	claudeAILinkAnthropicVersion = "2023-06-01"
	claudeAILinkAnthropicBeta    = "ccr-byoc-2025-07-29"
)

// claudeAILinkBaseURL and claudeAILinkHTTPClient are swappable in tests.
var (
	claudeAILinkBaseURL    = "https://api.anthropic.com"
	claudeAILinkHTTPClient = &http.Client{
		Transport: &http.Transport{
			ResponseHeaderTimeout: 20 * time.Second,
		},
	}
)

// claudeAILinkAuth holds an in-memory claude.ai OAuth token resolved for an
// eligible personal Claude Code account on this Mac. Never log or serialize
// AccessToken.
type claudeAILinkAuth struct {
	AccountID      string
	AccessToken    string
	Source         string // "keychain" or "credentials_file"
	PlatformHeader string
}

// claudeAILinkHost is where this AgentWorks runs, as the claude.ai link rules read it.
type claudeAILinkHost struct {
	localHost bool // run on the person's own Mac
	multiUser bool // a server several people use
	serverOK  bool // claude_ai_link_server: the link may run on a server (owner, 16 Dec 2026)
}

func currentClaudeAILinkHost() claudeAILinkHost {
	return claudeAILinkHost{localHost: IsLocalMode(), multiUser: IsMultiUserMode(), serverOK: featureflags.On(claudeAILinkServerFlag)}
}

func (h claudeAILinkHost) onServer() bool { return h.multiUser || !h.localHost }

// allowed: the link may run on this host at all (a Mac always; a server only with claude_ai_link_server on).
func (h claudeAILinkHost) allowed() bool { return !h.onServer() || h.serverOK }

// claudeAILinkEligibility decides whether a Claude account view may use the claude.ai link (bridge.mjs) and session
// discovery (/v1/code/sessions, /browser). It needs a claude.ai subscription login: never a company proxy, an API key,
// a setup token or a model-proxy server login. On a Mac only the person's own login (owner, 15 Dec, #8241). On a
// server with claude_ai_link_server on, also the server's company Claude login and logins shared with the person
// (owner, 16 Dec 2026 21:09 IST: "Yes, both").
func claudeAILinkEligibility(v providerAccountView, host claudeAILinkHost) (bool, string) {
	if v.Provider != "claude-code" {
		return false, "not_claude"
	}
	if strings.TrimSpace(v.ViaConnection) != "" {
		return false, "proxy"
	}
	if v.AuthMethod == providerAuthServerLogin {
		return false, "server_login"
	}
	if v.AuthMethod == "api_key" {
		return false, "api_key"
	}
	if v.Relation == "server" {
		if !host.allowed() {
			if host.multiUser {
				return false, "shared_org"
			}
			return false, "server_host"
		}
		if v.Kind == "admin" {
			return false, "api_key"
		}
		if strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY")) != "" || strings.TrimSpace(os.Getenv("CLAUDE_CODE_OAUTH_TOKEN")) != "" {
			return false, "api_key"
		}
	} else {
		if v.Relation != "own" && !host.onServer() {
			return false, "not_owner"
		}
		if !host.allowed() {
			if v.Relation != "own" {
				return false, "not_owner"
			}
			return false, "server_host"
		}
		if v.AuthMethod != "cli_login" {
			return false, "api_key"
		}
	}
	if v.Configured != nil && !*v.Configured {
		return false, "not_signed_in"
	}
	return true, ""
}

// fillProviderAccountClaudeAILink stamps backend-decided claude.ai link
// eligibility onto Claude account views and logs state changes or refusals.
func fillProviderAccountClaudeAILink(views []providerAccountView) {
	host := currentClaudeAILinkHost()
	for i := range views {
		v := &views[i]
		if v.Provider != "claude-code" {
			continue
		}
		eligible, reason := claudeAILinkEligibility(*v, host)
		v.ClaudeAILinkEligible = eligible
		v.ClaudeAILinkReason = reason
		stateKey := fmt.Sprintf("claude_ai_link_elig|%s|%t|%s", v.ID, eligible, reason)
		logOnChange(stateKey, "[CLAUDE_AI_LINK] event=eligibility account=%s scope=%s eligible=%t reason=%s", v.ID, v.Scope, eligible, reason)
	}
}

type claudeCredentialsFile struct {
	ClaudeAIOAuth *struct {
		AccessToken string `json:"accessToken"`
	} `json:"claudeAiOauth"`
}

func parseClaudeOAuthAccessToken(raw []byte) (string, bool) {
	var parsed claudeCredentialsFile
	if err := json.Unmarshal(raw, &parsed); err != nil || parsed.ClaudeAIOAuth == nil {
		return "", false
	}
	token := strings.TrimSpace(parsed.ClaudeAIOAuth.AccessToken)
	if token == "" {
		return "", false
	}
	return token, true
}

func readClaudeOAuthTokenFromFile(configDir string) (string, error) {
	if strings.TrimSpace(configDir) == "" {
		return "", errors.New("missing Claude config directory")
	}
	raw, err := os.ReadFile(filepath.Join(configDir, ".credentials.json"))
	if err != nil {
		return "", err
	}
	token, ok := parseClaudeOAuthAccessToken(raw)
	if !ok {
		return "", errors.New("Claude subscription OAuth token not found in credentials file")
	}
	return token, nil
}

// readDefaultMacClaudeKeychainToken is swappable in tests.
var readDefaultMacClaudeKeychainToken = func(ctx context.Context) (string, error) {
	if runtime.GOOS != "darwin" {
		return "", errors.New("keychain unavailable on non-darwin host")
	}
	out, err := exec.CommandContext(ctx, "security", "find-generic-password", "-s", "Claude Code-credentials", "-w").Output()
	if err != nil {
		return "", err
	}
	token, ok := parseClaudeOAuthAccessToken(out)
	if !ok {
		return "", errors.New("Claude subscription OAuth token not found in keychain")
	}
	return token, nil
}

// resolveClaudeAILinkAuth enforces eligibility on the backend and reads the
// claude.ai OAuth access token into memory for a personal Mac Claude login.
// The token is never logged or written to disk.
func (api *StreamingAPI) resolveClaudeAILinkAuth(ctx context.Context, userID, accountID string) (claudeAILinkAuth, error) {
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		accountID = "global:claude-code"
	}
	refuse := func(reason, msg string) (claudeAILinkAuth, error) {
		log.Printf("[CLAUDE_AI_LINK] event=auth_refused account=%s user=%s reason=%s", accountID, userID, reason)
		return claudeAILinkAuth{}, errors.New(msg)
	}

	host := currentClaudeAILinkHost()

	if accountID == "global:claude-code" {
		if !host.allowed() {
			if host.multiUser {
				return refuse("shared_org", "claude.ai link requires your own claude.ai login, not a shared company account")
			}
			return refuse("server_host", "claude.ai link runs only on your own Mac")
		}
		stored, _ := LoadProviderKeys(ctx)
		kind, _ := serverAccountSource("claude-code", stored)
		if kind == "admin" || strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY")) != "" || strings.TrimSpace(os.Getenv("CLAUDE_CODE_OAUTH_TOKEN")) != "" {
			return refuse("api_key", "claude.ai link requires a claude.ai subscription login, not an API key or setup token")
		}
		if envDir := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")); envDir != "" {
			token, err := readClaudeOAuthTokenFromFile(envDir)
			if err != nil {
				return refuse("no_token", "sign in with your claude.ai subscription to use claude.ai link")
			}
			return claudeAILinkAuth{AccountID: accountID, AccessToken: token, Source: "credentials_file", PlatformHeader: claudeAILinkPlatformHeader}, nil
		}
		if token, err := readDefaultMacClaudeKeychainToken(ctx); err == nil {
			return claudeAILinkAuth{AccountID: accountID, AccessToken: token, Source: "keychain", PlatformHeader: claudeAILinkPlatformHeader}, nil
		}
		home, _ := os.UserHomeDir()
		if home != "" {
			if token, err := readClaudeOAuthTokenFromFile(filepath.Join(home, ".claude")); err == nil {
				return claudeAILinkAuth{AccountID: accountID, AccessToken: token, Source: "credentials_file", PlatformHeader: claudeAILinkPlatformHeader}, nil
			}
		}
		return refuse("no_token", "sign in with your claude.ai subscription to use claude.ai link")
	}

	providerConnectionsMu.Lock()
	records, err := loadProviderConnections(ctx)
	providerConnectionsMu.Unlock()
	if err != nil {
		return refuse("store_error", "cannot load provider accounts")
	}
	var match *storedProviderConnection
	for i := range records {
		if records[i].ID == accountID {
			rec := records[i]
			match = &rec
			break
		}
	}
	if match == nil {
		return refuse("not_found", "Claude account not found")
	}
	relation := "shared_with_you"
	if match.OwnerUserID == userID {
		relation = "own"
	}
	eligible, reason := claudeAILinkEligibility(providerAccountView{
		ProviderConnection: match.ProviderConnection,
		Kind:               "user",
		Relation:           relation,
	}, host)
	if !eligible {
		return refuse(reason, "claude.ai link requires a claude.ai subscription login")
	}
	configDir, err := claudeAILinkConfigDir(*match)
	if err != nil {
		return refuse("runtime_keys_error", "cannot read Claude account environment")
	}
	// Never fall back to the default Mac keychain for an isolated personal account.
	token, err := readClaudeOAuthTokenFromFile(configDir)
	if err != nil {
		return refuse("no_token", "sign in with your claude.ai subscription on this account to use claude.ai link")
	}
	return claudeAILinkAuth{AccountID: accountID, AccessToken: token, Source: "credentials_file", PlatformHeader: claudeAILinkPlatformHeader}, nil
}

// claudeAILinkConfigDir is the Claude config folder of a saved account (its own private login), where its claude.ai
// login file lives.
func claudeAILinkConfigDir(record storedProviderConnection) (string, error) {
	keys, err := providerConnectionRuntimeKeys(record)
	if err != nil || keys == nil {
		return "", err
	}
	if dir := strings.TrimSpace(keys.RuntimeEnvironment["CLAUDE_CONFIG_DIR"]); dir != "" {
		return dir, nil
	}
	if home := strings.TrimSpace(keys.RuntimeEnvironment["HOME"]); home != "" {
		return filepath.Join(home, ".claude"), nil
	}
	return "", nil
}

// validateClaudeAILinkAPIPath restricts the personal claude.ai OAuth token to
// Anthropic's /v1/code/sessions endpoints only.
func validateClaudeAILinkAPIPath(apiPath string) error {
	if strings.ContainsAny(apiPath, "\r\n") || strings.Contains(apiPath, "..") || strings.Contains(apiPath, "//") {
		return errors.New("invalid claude.ai link API path")
	}
	if apiPath == "/v1/code/sessions" || strings.HasPrefix(apiPath, "/v1/code/sessions?") || strings.HasPrefix(apiPath, "/v1/code/sessions/") {
		return nil
	}
	return errors.New("claude.ai link API path must target /v1/code/sessions")
}

// listClaudeAILinkAccounts returns all eligible personal Mac Claude account IDs
// for userID without returning credentials. Returns an empty slice on servers.
func (api *StreamingAPI) listClaudeAILinkAccounts(ctx context.Context, userID string) ([]string, error) {
	host := currentClaudeAILinkHost()
	if host.onServer() {
		return nil, nil
	}
	var out []string
	stored, _ := LoadProviderKeys(ctx)
	kind, _ := serverAccountSource("claude-code", stored)
	if ok, _ := claudeAILinkEligibility(providerAccountView{
		ProviderConnection: ProviderConnection{ID: "global:claude-code", Provider: "claude-code", Scope: "global", AuthMethod: "server"},
		Kind:               kind,
		Relation:           "server",
	}, host); ok {
		out = append(out, "global:claude-code")
	}
	providerConnectionsMu.Lock()
	records, err := loadProviderConnections(ctx)
	providerConnectionsMu.Unlock()
	if err != nil {
		return out, err
	}
	for _, rec := range records {
		if rec.Provider != "claude-code" || rec.OwnerUserID != userID {
			continue
		}
		if ok, _ := claudeAILinkEligibility(providerAccountView{
			ProviderConnection: rec.ProviderConnection,
			Kind:               "user",
			Relation:           "own",
		}, host); ok {
			out = append(out, rec.ID)
		}
	}
	return out, nil
}

// doClaudeAILinkRequest sends an authenticated Mac-only request to Anthropic's
// /v1/code/sessions API using the caller's personal Claude login. Callers never
// receive or handle the OAuth token; credentials never cross APIs or relays.
func (api *StreamingAPI) doClaudeAILinkRequest(ctx context.Context, userID, accountID, method, apiPath string, body io.Reader) (*http.Response, error) {
	if err := validateClaudeAILinkAPIPath(apiPath); err != nil {
		return nil, err
	}
	auth, err := api.resolveClaudeAILinkAuth(ctx, userID, accountID)
	if err != nil {
		return nil, err
	}
	reqCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline && !strings.Contains(apiPath, "/events/stream") {
		reqCtx, cancel = context.WithTimeout(ctx, 20*time.Second)
	}
	reqURL := strings.TrimRight(claudeAILinkBaseURL, "/") + apiPath
	req, err := http.NewRequestWithContext(reqCtx, method, reqURL, body)
	if err != nil {
		if cancel != nil {
			cancel()
		}
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+auth.AccessToken)
	req.Header.Set("anthropic-version", claudeAILinkAnthropicVersion)
	req.Header.Set("anthropic-beta", claudeAILinkAnthropicBeta)
	req.Header.Set("anthropic-client-platform", auth.PlatformHeader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := claudeAILinkHTTPClient.Do(req)
	if err != nil {
		if cancel != nil {
			cancel()
		}
		return nil, err
	}
	if cancel != nil {
		origBody := resp.Body
		resp.Body = struct {
			io.Reader
			io.Closer
		}{
			Reader: origBody,
			Closer: closerFunc(func() error {
				defer cancel()
				return origBody.Close()
			}),
		}
	}
	return resp, nil
}

type closerFunc func() error

func (f closerFunc) Close() error { return f() }
