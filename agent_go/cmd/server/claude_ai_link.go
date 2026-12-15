package server

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	agent "github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentwrapper"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
)

// claudeAILinkEnv carries the per-chat link state file to the Claude SDK bridge (#8241). Set only when the chat
// shows on claude.ai: the bridge starts the link helper when it sees it, and refuses at run time when the chat
// runs on an API key or a proxy instead of the person's claude.ai login.
const claudeAILinkEnv = "AGENTWORKS_CLAUDE_AI_LINK"

const claudeAILinkFlag = "claude_ai_link"

var claudeAILinkUnsafeName = regexp.MustCompile(`[^A-Za-z0-9_-]`)

// applyClaudeAILink turns on the claude.ai link for a Claude chat on the person's own claude.ai login on their Mac.
// Every Claude chat goes through here, including scheduled and automated ones. Company and shared accounts stay as
// they are.
func applyClaudeAILink(cfg *agent.LLMAgentConfig, sessionID, personUser string, account *storedProviderConnection) {
	if cfg == nil || !strings.EqualFold(strings.TrimSpace(string(cfg.Provider)), "claude-code") || strings.TrimSpace(sessionID) == "" {
		return
	}
	enabled, reason := claudeAILinkDecision(featureflags.On(claudeAILinkFlag), IsLocalMode() && !IsMultiUserMode(), personUser, account)
	path := ""
	if enabled {
		path = claudeAILinkStatePath(sessionID)
		if path == "" {
			enabled, reason = false, "no_state_dir"
		}
	}
	event := "disabled"
	if enabled {
		event = "enabled"
	}
	// One line per chat when the decision changes, not one per turn.
	logOnChange("claude_ai_link|"+sessionID, "[CLAUDE_AI_LINK] event=%s chat=%s person=%s reason=%s", event, sessionID, personUser, reason)
	if !enabled {
		return
	}
	if cfg.CodingAgentSecretEnvironment == nil {
		cfg.CodingAgentSecretEnvironment = map[string]string{}
	}
	cfg.CodingAgentSecretEnvironment[claudeAILinkEnv] = path
}

// claudeAILinkDecision: on for a Mac app chat on the person's own claude.ai login. A company proxy is proxy, an
// API-key account api_key, a company or someone else's account shared_org; a server chat waits for D4 (not_mac).
// The account list's claudeAILinkEligibility (claude_ai_link_auth.go) makes the same call for the account views.
func claudeAILinkDecision(flagOn, personalMac bool, personUser string, account *storedProviderConnection) (bool, string) {
	if !flagOn {
		return false, "flag_off"
	}
	if !personalMac {
		return false, "not_mac"
	}
	if account != nil && strings.TrimSpace(account.ViaConnection) != "" {
		return false, "proxy"
	}
	if account != nil && account.AuthMethod == "api_key" {
		return false, "api_key"
	}
	if own, why := claudeChatOnOwnLogin(personUser, account, personalMac); !own {
		return false, "shared_org"
	} else {
		return true, why
	}
}

func claudeAILinkStatePath(sessionID string) string {
	base, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(base) == "" {
		return ""
	}
	name := claudeAILinkUnsafeName.ReplaceAllString(strings.TrimSpace(sessionID), "_")
	return filepath.Join(base, "agentworks", "claude-ai-link", name+".json")
}
