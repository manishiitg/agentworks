package server

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/manishiitg/mcpagent/mcpclient"
)

// A chat's own personal Slack workspace (#7326). A project uses one personal Slack workspace; one chat of the person
// may use another of their own saved workspaces instead. The choice is saved on the chat (ProductAgentIdentity
// SlackConnectionID) and applied only to turns the person typed in that chat (personTypedChatTurn): schedules,
// Watchers, webhooks, bots and other people's asks keep the project's workspace.

// chatSlackSelection swaps the personal Slack workspaces in a turn's runtime app list for the chat's own one. It changes
// nothing when the project uses every Vault app automatically (no chosen-apps sentinel): every workspace is already
// there. provider names a Vault connection's app.
func chatSlackSelection(servers []string, chatConnection string, provider func(string) string) ([]string, int, string) {
	chatConnection = strings.TrimSpace(chatConnection)
	if chatConnection == "" {
		return servers, 0, "no_chat_choice"
	}
	chosenOnly := false
	for _, name := range servers {
		if name == mcpclient.NoServers {
			chosenOnly = true
			break
		}
	}
	if !chosenOnly {
		return servers, 0, "automatic_apps"
	}
	out := make([]string, 0, len(servers)+1)
	replaced, present := 0, false
	for _, name := range servers {
		if id, ok := strings.CutPrefix(vaultSelectionName(name), "vault_"); ok && provider(id) == "slack" {
			if id == chatConnection {
				present = true
				out = append(out, name)
				continue
			}
			replaced++
			continue
		}
		out = append(out, name)
	}
	if !present {
		out = append(out, vaultServerName(chatConnection))
	}
	return out, replaced, "applied"
}

// chatSlackConnectionFor is the chat's own Slack connection ID for a session the owner owns, or "".
func chatSlackConnectionFor(ctx context.Context, owner, sessionID string) (chatContextTab, string, bool) {
	tab, found := chatContextTabForSession(ctx, owner, sessionID)
	if !found {
		return tab, "", false
	}
	if shared, err := projectAgentSession(tab.Record.ConversationKey, sessionID); shared || err != nil {
		return tab, "", false
	}
	return tab, strings.TrimSpace(tab.Identity.SlackConnectionID), true
}

// setChatSlackAccount saves (on) or clears (off) the chat's own Slack workspace. Only the chat's owner can, and only
// with one of their own connected Slack workspaces.
func (api *StreamingAPI) setChatSlackAccount(r *http.Request, sessionID, connectionID string, on bool) (map[string]any, error) {
	ctx := r.Context()
	actor := personalConnectionActor(ctx)
	owner := productWorkspaceUserID(ctx)
	sessionID, connectionID = strings.TrimSpace(sessionID), strings.TrimSpace(connectionID)
	tab, current, found := chatSlackConnectionFor(ctx, owner, sessionID)
	if !found {
		log.Printf("[SLACK_ACCOUNTS] event=chat_choice_refused actor=%s session=%s reason=chat_not_found", actor, sessionID)
		return nil, fmt.Errorf("Only this chat's owner can choose its Slack workspace. Open the chat and try again.")
	}
	chat := tab.Record.ConversationKey
	value := ""
	name := ""
	if on {
		slacks, err := ownVaultSlacks(ctx, actor)
		if err != nil {
			return nil, err
		}
		for _, candidate := range slacks {
			if candidate.ID == connectionID {
				if candidate.Status != "active" {
					log.Printf("[SLACK_ACCOUNTS] event=chat_choice_refused actor=%s session=%s chat=%s account=%s reason=not_connected", actor, sessionID, chat, connectionID)
					return nil, fmt.Errorf("Sign in to this Slack workspace again first, then choose it for this chat.")
				}
				value = candidate.ID
				name = firstNonBlank(api.vaultSlackIdentityCached(ctx, candidate.ID, true).TeamName, candidate.Label)
			}
		}
		if value == "" {
			log.Printf("[SLACK_ACCOUNTS] event=chat_choice_refused actor=%s session=%s chat=%s account=%s reason=not_own_account", actor, sessionID, chat, connectionID)
			return nil, fmt.Errorf("Choose one of your own saved Slack workspaces from list_saved.")
		}
	}
	if _, err := defaultProductConversationRegistryStore().setChatContextOptions(ctx, owner, tab.ProfileID, chat, chatContextChange{SlackConnection: &value}, actor); err != nil {
		return nil, err
	}
	event := "chat_attach"
	if !on {
		event = "chat_detach"
	}
	log.Printf("[SLACK_ACCOUNTS] event=%s actor=%s session=%s chat=%s account=%s previous=%s", event, actor, sessionID, chat, value, current)
	out := map[string]any{"connection_id": value, "chat_selected": on, "scope": "chat", "notice": slackAccountNotice}
	if name != "" {
		out["workspace"] = name
	}
	return out, nil
}
