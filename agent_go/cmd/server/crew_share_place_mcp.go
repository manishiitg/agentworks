package server

import (
	"context"
	"strings"
)

// crewShareMCPPlace is the "Other AI apps (MCP)" place of an agent's Share menu (#8529). Another AI app the person
// signed in to AgentWorks with their own login (Connect AI tools, OAuth) reaches exactly one chat through that chat's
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
				return false, "", "This agent runs on your Mac. To reach it from another AI app, connect that app to AgentWorks on the same Mac (the agentworks command), not to this website.", "runs_on_mac"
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
		return true, action, "Your AI apps signed in to AgentWorks can message this agent by its address.", "registered"
	}
	return false, action, "Not connected yet. Your AI apps can reach this agent once you sign one in to AgentWorks and send it a first message.", "not_registered"
}

// crewShareMCPAction is the agent's instruction for connecting one AI app to exactly one agent address.
func crewShareMCPAction(address string) string {
	return "Help the person reach only this agent from another AI app (for example Claude, ChatGPT or Cursor). " +
		"Point them to Connect AI tools in AgentWorks: they add AgentWorks as a connector, sign in as themselves and allow messaging; never ask for, print or paste a token or key. " +
		"Then have that app use the AgentWorks messages tool: first action=register with a short agent_name for the app, then action=send with that agent_name and target=" + address + "; this agent answers in the returned inbox_id. " +
		"Don't change who can use this agent, don't publish it to the network and don't connect the whole project."
}
