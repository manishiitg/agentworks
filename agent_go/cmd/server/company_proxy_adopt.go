package server

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// claudeCLICredentials mirrors the OAuth section of Claude Code's ~/.claude/.credentials.json.
type claudeCLICredentials struct {
	OAuth struct {
		AccessToken   string `json:"accessToken"`
		RefreshToken  string `json:"refreshToken"`
		ExpiresAt     int64  `json:"expiresAt"`
		RateLimitTier string `json:"rateLimitTier"`
	} `json:"claudeAiOauth"`
}

// claudeCLIConfig mirrors the optional account identity section of ~/.claude.json.
type claudeCLIConfig struct {
	OAuthAccount struct {
		EmailAddress     string `json:"emailAddress"`
		AccountUUID      string `json:"accountUuid"`
		OrganizationUUID string `json:"organizationUuid"`
		OrganizationName string `json:"organizationName"`
	} `json:"oauthAccount"`
}

// claudeProxyLogin converts Claude Code's .credentials.json (and optional .claude.json account
// metadata) into CLIProxyAPI's ClaudeTokenStorage JSON format (type="claude").
func claudeProxyLogin(credRaw, configRaw []byte) ([]byte, string, error) {
	var creds claudeCLICredentials
	if err := json.Unmarshal(credRaw, &creds); err != nil {
		return nil, "", fmt.Errorf("cannot parse Claude credentials")
	}
	access := strings.TrimSpace(creds.OAuth.AccessToken)
	refresh := strings.TrimSpace(creds.OAuth.RefreshToken)
	if access == "" || refresh == "" {
		return nil, "", fmt.Errorf("this is not a Claude OAuth browser login")
	}

	var cfg claudeCLIConfig
	if len(configRaw) > 0 {
		_ = json.Unmarshal(configRaw, &cfg)
	}
	email := strings.TrimSpace(cfg.OAuthAccount.EmailAddress)
	expired := ""
	if creds.OAuth.ExpiresAt > 0 {
		if creds.OAuth.ExpiresAt > 1e12 {
			expired = time.UnixMilli(creds.OAuth.ExpiresAt).UTC().Format(time.RFC3339)
		} else {
			expired = time.Unix(creds.OAuth.ExpiresAt, 0).UTC().Format(time.RFC3339)
		}
	}

	payload := map[string]any{
		"type":          "claude",
		"access_token":  access,
		"refresh_token": refresh,
		"email":         email,
		"last_refresh":  time.Now().UTC().Format(time.RFC3339),
		"expired":       expired,
	}
	if v := strings.TrimSpace(cfg.OAuthAccount.AccountUUID); v != "" {
		payload["account_uuid"] = v
	}
	if v := strings.TrimSpace(cfg.OAuthAccount.OrganizationUUID); v != "" {
		payload["organization_uuid"] = v
	}
	if v := strings.TrimSpace(cfg.OAuthAccount.OrganizationName); v != "" {
		payload["organization_name"] = v
	}
	if v := strings.TrimSpace(creds.OAuth.RateLimitTier); v != "" {
		payload["rate_limit_tier"] = v
	}
	stored, err := json.Marshal(payload)
	return stored, email, err
}

func serverClaudeCredentialPaths() (credPath, configPath string) {
	home, _ := os.UserHomeDir()
	claudeDir := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR"))
	if claudeDir != "" {
		credPath = filepath.Join(claudeDir, ".credentials.json")
		candidate := filepath.Join(claudeDir, ".claude.json")
		if _, err := os.Stat(candidate); err == nil {
			configPath = candidate
		} else if home != "" {
			configPath = filepath.Join(home, ".claude.json")
		}
		return credPath, configPath
	}
	if home == "" {
		return "", ""
	}
	return filepath.Join(home, ".claude", ".credentials.json"), filepath.Join(home, ".claude.json")
}

func serverCodexAuthPath() string {
	if codexHome := strings.TrimSpace(os.Getenv("CODEX_HOME")); codexHome != "" {
		return filepath.Join(codexHome, "auth.json")
	}
	home, _ := os.UserHomeDir()
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".codex", "auth.json")
}

// adoptServerCLILoginIntoCompanyProxy moves an existing server CLI browser OAuth login
// (Claude Code's .credentials.json or Codex's auth.json) into companyProxy so turning on
// "Enable for desktop app" is a 1-click toggle with no second OAuth sign-in or callback URL.
//
// The source credential file is removed only after atomic write into companyProxy/auth/ succeeds
// and companyProxy reports the login active, guaranteeing a single refresher owns the single-use
// OAuth refresh token (server turns already route through companyProxyServerRuntimeKeys).
func adoptServerCLILoginIntoCompanyProxy(provider string) (adopted bool, identity string, reason string) {
	loginMeta, supported := modelProxyLogins[provider]
	if !supported || (provider != "claude-code" && provider != "codex-cli") {
		return false, "", "provider_not_adoptable"
	}
	if modelProxyBinary() == "" {
		return false, "", "proxy_binary_missing"
	}

	var srcPath string
	var stored []byte
	var email string
	switch provider {
	case "claude-code":
		credPath, configPath := serverClaudeCredentialPaths()
		if credPath == "" {
			return false, "", "server_cli_login_missing"
		}
		credRaw, err := os.ReadFile(credPath)
		if err != nil {
			return false, "", "server_cli_login_missing"
		}
		var configRaw []byte
		if configPath != "" {
			configRaw, _ = os.ReadFile(configPath)
		}
		stored, email, err = claudeProxyLogin(credRaw, configRaw)
		if err != nil {
			return false, "", "not_oauth_login"
		}
		srcPath = credPath
	case "codex-cli":
		authPath := serverCodexAuthPath()
		if authPath == "" {
			return false, "", "server_cli_login_missing"
		}
		raw, err := os.ReadFile(authPath)
		if err != nil {
			return false, "", "server_cli_login_missing"
		}
		stored, email, err = codexProxyLogin(raw)
		if err != nil {
			return false, "", "not_oauth_login"
		}
		srcPath = authPath
	}

	dir, err := companyProxy.dir()
	if err != nil {
		return false, "", "proxy_dir_unavailable"
	}
	name := loginMeta.prefix + unsafeLoginFileChars.ReplaceAllString(firstNonEmptyTrimmed(email, "server"), "_") + ".json"
	destPath := filepath.Join(dir, "auth", name)

	companyProxy.cancelSignIn(provider)
	if err := writeFileAtomic(destPath, stored); err != nil {
		log.Printf("[MODEL_PROXY] event=adopt_failed provider=%s reason=write_failed error=%v", provider, err)
		return false, "", "write_failed"
	}
	companyProxy.restart()
	companyProxy.upstream()

	signed := companyProxy.signedInAs(provider)
	if signed == "" {
		_ = os.Remove(destPath)
		log.Printf("[MODEL_PROXY] event=adopt_failed provider=%s reason=proxy_unreadable", provider)
		return false, "", "proxy_unreadable"
	}

	removed := os.Remove(srcPath) == nil
	log.Printf("[MODEL_PROXY] event=adopted_server_login provider=%s identity=%q removed_source=%t", provider, safeIdentity(signed), removed)
	return true, signed, ""
}
