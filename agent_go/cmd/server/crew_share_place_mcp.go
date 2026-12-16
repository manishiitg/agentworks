package server

import (
	"context"
	"strings"
)

// crewShareMCPPlace is the "Other AI apps (MCP)" place of an agent's Share menu (#8529). Another AI app the person
// signed in to AgentWorks with their own login (Connect Claude, ChatGPT or Grok, OAuth) reaches exactly one chat through that chat's
// AgentBridge address: the existing narrow per-chat scope. Nothing here grants access, shares credentials or exposes the
// project; Team asks stay the Team place.
//
// enabled: the chat's address is registered, so the person's AI apps list it and can message it now.
// action: what the agent tells the person to connect one AI app to this chat (blank when unsupported).
// why: the state in plain words, or what the person can do instead.
//
// Reads only the person's chat list for the project and the in-memory mailbox snapshot; no integration calls.
func crewShareMCPPlace(ctx context.Context, user, project, chatKey string) (enabled bool, action string, why string) {
	user, project, chatKey = strings.TrimSpace(user), strings.TrimSpace(project), strings.TrimSpace(chatKey)
	enabled, action, why, reason := crewShareMCPPlaceDecide(ctx, user, project, chatKey)
	logOnChange("share_place_mcp|"+project+"|"+chatKey+"|"+user, "[SHARE_PLACE] event=mcp project=%s chat=%s user=%s enabled=%t supported=%t reason=%s", project, chatKey, logUsernameForUserID(user), enabled, action != "", reason)
	return enabled, action, why
}

func crewShareMCPPlaceDecide(ctx context.Context, user, project, chatKey string) (bool, string, string, string) {
	if user == "" || project == "" || chatKey == "" {
		return false, "", "Choose one of your agents first.", "missing_chat"
	}
	if !ordinaryProjectChatKey(project, chatKey) || hiddenFromTabStrip(chatKey) {
		return false, "", "Other AI apps reach your ordinary agents. Choose one of your agents in this project instead of a function, worker or copy chat.", "not_ordinary_chat"
	}
	if !IsLocalMode() {
		// A Mac agent's chat lives on that Mac. The server delivers to it only from its owner's own Crew agents or Team
		// panel (crewOwnTeamAgentMessage); the owner's other AI apps over server MCP are refused (macSharedAudience
		// reason=owner), so there is no server address to hand out. They connect on that Mac instead (#8557).
		if t, err := readCrewTeamReadOnly(project); err == nil {
			if a, ok := t.registeredAgent(user, chatKey); ok && a.OwnerID == user && a.Place == "mac" {
				return false, "", "This agent runs on your Mac. To reach it from another AI app on that Mac, open this agent's Share in the AgentWorks app there.", "runs_on_mac"
			}
		}
		if crewRelayTwin(project) {
			return false, "", "Your Mac hasn't listed this agent yet. Open AgentWorks on your Mac, then try again.", "mac_agent_unlisted"
		}
	}
	records, err := defaultProductConversationRegistryStore().projectChats(ctx, user, crewProfileID, project)
	if err != nil {
		return false, "", "Couldn't check this agent right now. Try again.", "chats_unreadable"
	}
	var record ProductConversationRecord
	found := false
	for _, r := range records {
		if r.ConversationKey == chatKey && r.SessionID != "" {
			record, found = r, true
			break
		}
	}
	if !found {
		return false, "", "Only the person who owns this agent can connect it to their other AI apps.", "not_owner"
	}
	if !crewProjectOwnedByCaller(user, record.WorkspacePath) {
		return false, "", "Your AI apps can reach agents only in projects you own or co-own. Use this agent here, or ask the project's owner to add you as a co-owner.", "not_builder"
	}
	address := bridgeChatAddress(user, crewProfileID, project, chatKey)
	action := crewShareMCPAction(address)
	snapshot, err := readAgentMessageSnapshot(ctx)
	if err != nil {
		return false, action, "Couldn't check whether your AI apps can see this agent yet. You can still connect one.", "mailbox_unreadable"
	}
	binding := hostedBridgeBinding{Profile: crewProfileID, Project: project, Chat: chatKey}
	_, name, _ := strings.Cut(strings.TrimPrefix(address, "agent:"), "/")
	if _, registered, err := existingHostedBridgeRegistration(snapshot, user, binding, name); err == nil && registered {
		return true, action, crewShareMCPWhy(true), "registered"
	}
	return false, action, crewShareMCPWhy(false), "not_registered"
}

// crewShareMCPWhy is the place's state. On a Mac the person's coding apps there (Claude Code, Codex, Cursor) reach
// the Mac app's own server through the agentworks plugin; on a server it is an AI app connected with the person's login.
func crewShareMCPWhy(registered bool) string {
	switch {
	case registered && IsLocalMode():
		return "Your AI apps on this Mac can message this agent by its address."
	case IsLocalMode():
		return "Not used yet. Your AI apps on this Mac (Claude Code, Codex, Cursor) can message this agent by its address while AgentWorks is open."
	case registered:
		return "Your AI apps signed in to AgentWorks can message this agent by its address."
	}
	return "Not connected yet. Your AI apps can reach this agent once you sign one in to AgentWorks and send it a first message."
}

// crewShareMCPAction is the agent's instruction for connecting one AI app to exactly one agent address (#8557).
//
// On a Mac: the Mac app sets up Claude Code and Codex itself (agentworks setup desktop), Cursor needs
// `agentworks setup cursor` once; each chat attaches by itself and its plugin's one tool `agentworks` talks to the Mac
// app's server with no sign-in, sending as the attached chat (so no register step). A saved online `agentworks login`
// sends to that server instead, where this local address does not exist.
//
// On a server: an AI app connects with the person's own login and must register a sender before it sends
// (external_agent_messages.go named_sender_required).
func crewShareMCPAction(address string) string {
	const scope = "Don't change who can use this agent, don't publish it to the network and don't connect the whole project."
	if IsLocalMode() {
		return "Help the person reach only this agent from a coding app on this Mac (Claude Code, Codex or Cursor). " +
			"The AgentWorks Mac app already set up Claude Code and Codex; for Cursor they run `agentworks setup cursor` once. They restart the app and keep AgentWorks open; no sign-in, token or key is needed. " +
			"If that app's chat isn't connected yet, they ask it to connect this chat to AgentWorks. If it was signed in to an online server with `agentworks login`, it sends there instead and won't find this agent. " +
			"Then that chat uses its `agentworks` tool with action=ask (or action=send) and target=" + address + "; the answer comes back in the returned inbox_id (action=read). " +
			scope
	}
	return "Help the person reach only this agent from another AI app (for example Claude, ChatGPT or Cursor). " +
		"Point them to Connect Claude, ChatGPT or Grok in AgentWorks (a project's … menu): they add AgentWorks as a connector, sign in as themselves and allow messaging; never ask for, print or paste a token or key. " +
		"Then have that app use the AgentWorks messages tool: first action=register with a short agent_name for the app, then action=send with that agent_name and target=" + address + "; this agent answers in the returned inbox_id. " +
		scope
}
