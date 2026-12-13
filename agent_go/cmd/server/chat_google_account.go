package server

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/cmd/server/services"
)

// A chat's own personal Google account (#7447). Each person has an all-projects
// default Google account (with optional per-project override or off); one chat
// of the person may use another of their own connected Google accounts instead.
// The choice is saved on the chat (ProductAgentIdentity.GoogleConnectionID) and
// applied only to turns the person typed in that chat (personTypedChatTurn):
// schedules, Watchers, webhooks, bots and other people's asks keep the
// project's Google account.

// chatGoogleConnectionFor returns the chat's own Google connection ID for a session the owner owns, or "".
func chatGoogleConnectionFor(ctx context.Context, owner, sessionID string) (chatContextTab, string, bool) {
	tab, found := chatContextTabForSession(ctx, owner, sessionID)
	if !found {
		return tab, "", false
	}
	if shared, err := projectAgentSession(tab.Record.ConversationKey, sessionID); shared || err != nil {
		return tab, "", false
	}
	return tab, strings.TrimSpace(tab.Identity.GoogleConnectionID), true
}

// setChatGoogleAccount saves (on) or clears (off) the chat's own Google account.
// Only the chat's owner can change it, and only to one of their own connected personal Google accounts.
func (api *StreamingAPI) setChatGoogleAccount(r *http.Request, sessionID, connectionID string, on bool) (map[string]any, error) {
	ctx := r.Context()
	actor := personalConnectionActor(ctx)
	owner := productWorkspaceUserID(ctx)
	sessionID, connectionID = strings.TrimSpace(sessionID), strings.TrimSpace(connectionID)
	tab, current, found := chatGoogleConnectionFor(ctx, owner, sessionID)
	if !found {
		log.Printf("[GOOGLE_ACCOUNTS] event=chat_choice_refused actor=%s session=%s reason=chat_not_found", actor, sessionID)
		return nil, fmt.Errorf("Only this chat's owner can choose its Google account. Open the chat and try again.")
	}
	chat := tab.Record.ConversationKey
	value := ""
	name := ""
	if on {
		svc, err := ensureGmailService()
		if err != nil {
			return nil, err
		}
		conn, ok := svc.GetConnection(connectionID)
		if !ok || !conn.Personal || conn.OwnerID != actor {
			log.Printf("[GOOGLE_ACCOUNTS] event=chat_choice_refused actor=%s session=%s chat=%s account=%s reason=not_own_account", actor, sessionID, chat, connectionID)
			return nil, fmt.Errorf("Choose one of your own saved Google accounts from list_saved.")
		}
		if !conn.Enabled {
			log.Printf("[GOOGLE_ACCOUNTS] event=chat_choice_refused actor=%s session=%s chat=%s account=%s reason=disabled", actor, sessionID, chat, connectionID)
			return nil, fmt.Errorf("Enable this Google account first, then choose it for this chat.")
		}
		st, hasStatus := svc.AuthStatusForConnection(conn.ID)
		connected := (hasStatus && st.Authenticated) || conn.Status == services.GmailConnectionConnected || (strings.TrimSpace(conn.Email) != "" && conn.AuthBackend == "gog")
		if !connected {
			log.Printf("[GOOGLE_ACCOUNTS] event=chat_choice_refused actor=%s session=%s chat=%s account=%s reason=not_connected", actor, sessionID, chat, connectionID)
			return nil, fmt.Errorf("Sign in to this Google account again first, then choose it for this chat.")
		}
		value = conn.ID
		name = firstNonBlank(strings.TrimSpace(st.Email), strings.TrimSpace(conn.Email), strings.TrimSpace(conn.DisplayName))
	}
	if _, err := defaultProductConversationRegistryStore().setChatContextOptions(ctx, owner, tab.ProfileID, chat, chatContextChange{GoogleConnection: &value}, actor); err != nil {
		return nil, err
	}
	if on {
		log.Printf("[GOOGLE_ACCOUNTS] event=chat_attach actor=%s session=%s chat=%s account=%s previous=%s", actor, sessionID, chat, value, current)
		return map[string]any{"scope": "chat", "selected": true, "connection_id": value, "message": fmt.Sprintf("This chat now uses %s for email and Google apps. Other chats, schedules and Watchers keep the project's Google account.", firstNonBlank(name, "that Google account"))}, nil
	}
	log.Printf("[GOOGLE_ACCOUNTS] event=chat_detach actor=%s session=%s chat=%s previous=%s", actor, sessionID, chat, current)
	return map[string]any{"scope": "chat", "selected": false, "connection_id": "", "message": "This chat uses the project's Google account again."}, nil
}
