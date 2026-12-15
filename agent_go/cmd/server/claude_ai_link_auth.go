package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// claudeAILinkPlatformHeader is the truthful client platform header verified
// against Anthropic's /v1/code/sessions endpoint (#8241).
const claudeAILinkPlatformHeader = "agentworks"

// claudeAILinkAuth holds an in-memory claude.ai OAuth token resolved for an
// eligible personal Claude Code account on this Mac. Never log or serialize
// AccessToken.
type claudeAILinkAuth struct {
	AccountID      string
	AccessToken    string
	Source         string // "keychain" or "credentials_file"
	PlatformHeader string
}

// claudeAILinkEligibility decides whether a Claude account view may use the
// claude.ai link (bridge.mjs) and session discovery (/v1/code/sessions,
// /browser). Owner policy (2026-12-15, #8241): personal claude.ai subscription
// logins on the person's own Mac only — never shared org accounts
// (global:claude-code on a multi-user server), company proxies, API keys, or
// server-hosted logins.
func claudeAILinkEligibility(v providerAccountView, localHost, multiUser bool) (bool, string) {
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
		if multiUser {
			return false, "shared_org"
		}
		if !localHost {
			return false, "server_host"
		}
		if v.Kind == "admin" {
			return false, "api_key"
		}
		if strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY")) != "" || strings.TrimSpace(os.Getenv("CLAUDE_CODE_OAUTH_TOKEN")) != "" {
			return false, "api_key"
		}
	} else {
		if v.Relation != "own" {
			return false, "not_owner"
		}
		if multiUser || !localHost {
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
	localHost := IsLocalMode()
	multiUser := IsMultiUserMode()
	for i := range views {
		v := &views[i]
		if v.Provider != "claude-code" {
			continue
		}
		eligible, reason := claudeAILinkEligibility(*v, localHost, multiUser)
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

	localHost := IsLocalMode()
	multiUser := IsMultiUserMode()

	if accountID == "global:claude-code" {
		if multiUser {
			return refuse("shared_org", "claude.ai link requires your own claude.ai login, not a shared company account")
		}
		if !localHost {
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
	}, localHost, multiUser)
	if !eligible {
		return refuse(reason, "claude.ai link requires your own claude.ai subscription login on this Mac")
	}
	keys, err := providerConnectionRuntimeKeys(*match)
	if err != nil {
		return refuse("runtime_keys_error", "cannot read Claude account environment")
	}
	configDir := ""
	if keys != nil {
		configDir = strings.TrimSpace(keys.RuntimeEnvironment["CLAUDE_CONFIG_DIR"])
		if configDir == "" && strings.TrimSpace(keys.RuntimeEnvironment["HOME"]) != "" {
			configDir = filepath.Join(keys.RuntimeEnvironment["HOME"], ".claude")
		}
	}
	// Never fall back to the default Mac keychain for an isolated personal account.
	token, err := readClaudeOAuthTokenFromFile(configDir)
	if err != nil {
		return refuse("no_token", "sign in with your claude.ai subscription on this account to use claude.ai link")
	}
	return claudeAILinkAuth{AccountID: accountID, AccessToken: token, Source: "credentials_file", PlatformHeader: claudeAILinkPlatformHeader}, nil
}
