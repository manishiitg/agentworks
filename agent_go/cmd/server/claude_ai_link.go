package server

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	agent "github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentwrapper"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/claudecode"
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

// handleClaudeAILinkInbound takes input the person gave on claude.ai or in the Claude app for a linked chat. A
// message goes the same way as one typed in the chat (POST /api/query with the chat's own settings), so the backend
// decides as usual: a new turn when the chat is idle, a steer or a queued message while a turn runs.
func (api *StreamingAPI) handleClaudeAILinkInbound(in claudecode.ClaudeAILinkInbound) {
	if in.Kind != "message" {
		return
	}
	sessionID := strings.TrimSpace(in.Owner)
	api.lastQueryMu.RLock()
	prior, known := api.lastQueryRequests[sessionID]
	api.lastQueryMu.RUnlock()
	if !known || prior.userID == "" {
		log.Printf("[CLAUDE_AI_LINK] event=inbound kind=message chat=%s result=refused reason=no_chat_settings", sessionID)
		return
	}
	req := claudeAILinkMessageRequest(prior, in.Text)
	reqMap, err := queryRequestToMap(req)
	if err != nil {
		log.Printf("[CLAUDE_AI_LINK] event=inbound kind=message chat=%s result=refused reason=request_encode", sessionID)
		return
	}
	attachTrustedResumeTarget(reqMap, req)
	if err := api.sendFollowUpInternal(context.Background(), reqMap, sessionID, prior.userID); err != nil {
		log.Printf("[CLAUDE_AI_LINK] event=inbound kind=message chat=%s person=%s result=refused reason=query_refused err=%q", sessionID, prior.userID, oneLine(err.Error(), 160))
		return
	}
	log.Printf("[CLAUDE_AI_LINK] event=inbound kind=message chat=%s person=%s result=submitted chars=%d images=%d", sessionID, prior.userID, len([]rune(in.Text)), in.Images)
}

// claudeAILinkMessageRequest is the chat's last request with the person's claude.ai text as a new message typed by
// them: none of the earlier turn's agent-message, bot, notification or one-off fields carry over.
func claudeAILinkMessageRequest(prior QueryRequest, text string) QueryRequest {
	req := prior
	req.Query, req.Message = text, ""
	req.RequestedSkillID, req.requestedSkillName = "", ""
	req.PendingAttachments, req.admittedAttachments = nil, nil
	req.DeliveryMode = ""
	req.TriggeredBy, req.TriggeredByLabel = "", ""
	req.IsAutoNotification, req.DisableLiveInputDelivery = false, false
	req.AgentMessageInbox, req.AgentMessageID, req.AgentMessageFromOtherPerson, req.AskedBy = "", "", false, ""
	req.BotPlatform, req.BotChannelID, req.BotThreadTS, req.BotConnectionID, req.BotUserID, req.BotUserName, req.BotUserEmail = "", "", "", "", "", "", ""
	req.SharedAgentSender, req.CrewGuestCaller, req.TeammateBtw = "", "", false
	req.RestartCodingCLI = false
	return req
}
