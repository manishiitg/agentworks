package server

import (
	"context"
	"os"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/claudecode"
)

// claudeAILinkStandbyEvery is how often the server checks that every linked chat is reachable on claude.ai.
const claudeAILinkStandbyEvery = 30 * time.Second

// startClaudeAILinkStandbys keeps each chat with "Show on claude.ai" on reachable from claude.ai and the Claude app
// while no Claude process runs for it (after a restart, or once the chat went idle): before, claude.ai showed
// "Can't reach your computer" and a message typed there went nowhere (owner, 15 Dec, #8241).
func (api *StreamingAPI) startClaudeAILinkStandbys() {
	go func() {
		time.Sleep(10 * time.Second)
		for {
			api.claudeAILinkStandbyPass(context.Background())
			time.Sleep(claudeAILinkStandbyEvery)
		}
	}()
}

func (api *StreamingAPI) claudeAILinkStandbyPass(ctx context.Context) {
	if featureflags.On(claudeAILinkMirrorFlag) {
		claudecode.StopIdleClaudeAIMirrors(claudeAIMirrorMaxIdle)
	}
	if !featureflags.On(claudeAILinkFlag) || !currentClaudeAILinkHost().allowed() {
		return
	}
	for _, sessionID := range claudeAILinkOptedInChats() {
		owner := claudeAILinkOwner(sessionID)
		// Never linked yet, or its claude.ai session is gone (the helper forgot it): it links on its next turn. Its own
		// process (running, or warm with the link) or a standby already holds it: nothing to do.
		if claudeAILinkSavedSessionID(sessionID) == "" {
			if claudeAILinkStateForgotten(sessionID) {
				logOnChange("claude_ai_standby|"+sessionID, "[CLAUDE_AI_LINK] event=standby chat=%s action=skip reason=session_gone", sessionID)
			}
			continue
		}
		if claudecode.ClaudeSDKSessionActive(sessionID) || claudecode.ClaudeAILinkHeldByChat(sessionID) || claudecode.ClaudeAILinkStandbyRunning(sessionID) {
			continue
		}
		reason, detail := api.claudeAILinkStandbySkip(ctx, owner, sessionID), ""
		if reason == "" {
			record, identity, _ := claudeAILinkChat(ctx, owner, sessionID)
			configDir, why := claudeAILinkChatConfigDir(ctx, identity.ConnectionID)
			if why != "" {
				reason = why
			} else if err := claudecode.StartClaudeAILinkStandby(sessionID, claudeAILinkStatePath(sessionID), record.WorkspacePath, claudeAILinkChatTitle(ctx, owner, sessionID), configDir); err != nil {
				reason, detail = "start_failed", oneLine(err.Error(), 160)
			}
		}
		if reason != "" {
			logOnChange("claude_ai_standby|"+sessionID, "[CLAUDE_AI_LINK] event=standby chat=%s action=skip reason=%s err=%q", sessionID, reason, detail)
		}
	}
}

// claudeAILinkChatConfigDir is the Claude login folder of the account a chat runs on, so its standby links with that
// login and not the host's default one; empty for the default login. A reason when the account can't be read.
func claudeAILinkChatConfigDir(ctx context.Context, accountID string) (string, string) {
	accountID = strings.TrimSpace(accountID)
	if accountID == "" || accountID == "global:claude-code" {
		return "", ""
	}
	providerConnectionsMu.Lock()
	records, err := loadProviderConnections(ctx)
	providerConnectionsMu.Unlock()
	if err != nil {
		return "", "account_load_failed"
	}
	for _, record := range records {
		if record.ID != accountID {
			continue
		}
		if record.Provider != "claude-code" {
			return "", "not_claude"
		}
		dir, err := claudeAILinkConfigDir(record)
		if err != nil {
			return "", "runtime_keys_error"
		}
		return dir, ""
	}
	return "", "account_not_found"
}

// claudeAILinkStateForgotten: the chat was linked once (its state file exists) but the helper forgot its claude.ai
// session (session_gone or session_not_bridge), so there is nothing to keep reachable until its next turn.
func claudeAILinkStateForgotten(sessionID string) bool {
	path := claudeAILinkStatePath(sessionID)
	if strings.TrimSpace(path) == "" {
		return false
	}
	_, err := os.Stat(path)
	return err == nil
}

// claudeAILinkStandbySkip says why a linked chat gets no standby: it is gone, or it now runs another model.
func (api *StreamingAPI) claudeAILinkStandbySkip(ctx context.Context, owner, sessionID string) string {
	record, identity, ok := claudeAILinkChat(ctx, owner, sessionID)
	if !ok {
		return "no_chat"
	}
	engine := strings.TrimSpace(identity.Engine)
	if engine == "" || api.agentProfiles == nil {
		return ""
	}
	profile, err := api.agentProfiles.Resolve(record.ProfileID, 0, owner)
	if err != nil {
		return ""
	}
	if option, found := findProviderOptionByID(profile.Runtime.ProviderOptions, engine); found && !strings.EqualFold(strings.TrimSpace(option.Provider), "claude-code") {
		return "not_claude"
	}
	return ""
}

// claudeAILinkOptedInChats lists the chats the person turned "Show on claude.ai" on for.
func claudeAILinkOptedInChats() []string {
	path := claudeAILinkPrefPath()
	if strings.TrimSpace(path) == "" {
		return nil
	}
	claudeAILinkPrefMu.Lock()
	defer claudeAILinkPrefMu.Unlock()
	var out []string
	for sessionID, on := range readClaudeAILinkPrefsFrom(path).Chats {
		if on {
			out = append(out, sessionID)
		}
	}
	return out
}
