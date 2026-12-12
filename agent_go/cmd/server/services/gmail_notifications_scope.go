package services

import (
	"context"
	"fmt"
	"strings"
)

// Explicit senders always reach validation, so removed, disabled or wrong-item
// accounts produce a visible failure.
func (g *GmailService) IsEnabledForDestination(dest *NotificationDestination) bool {
	if g.IsEnabled() || len(destGmailConnectionIDs(dest)) > 0 {
		return true
	}
	if dest != nil && dest.Gmail != nil && strings.TrimSpace(dest.Gmail.ChatConnectionID) != "" {
		return true
	}
	if dest != nil && strings.TrimSpace(dest.UserID) != "" && gmailNotificationWorkspace(dest) != "" {
		if _, _, ok := g.ResolvePersonalProjectAccount(dest.UserID, gmailNotificationWorkspace(dest)); ok {
			return true
		}
	}
	return false
}

func gmailNotificationWorkspace(dest *NotificationDestination) string {
	if dest == nil || dest.Gmail == nil {
		return ""
	}
	return strings.TrimSpace(dest.Gmail.Workspace)
}

func gmailNotificationChatConnection(dest *NotificationDestination) string {
	if dest == nil || dest.Gmail == nil {
		return ""
	}
	return strings.TrimSpace(dest.Gmail.ChatConnectionID)
}

func (g *GmailService) notificationSendConfig(dest *NotificationDestination, id string) (*GmailConfig, string, string, error) {
	id = strings.TrimSpace(id)
	// Preserve the unscoped legacy API: it cannot use a private account.
	if dest == nil {
		cfg, resolved, err := g.resolveSendConfig(id)
		return cfg, resolved, "company", err
	}
	if id != "" {
		conn, found := g.GetConnection(id)
		if !found {
			return nil, "", "unknown", unavailableNotificationAccount()
		}
		if conn.IsPrivate() {
			item := gmailNotificationWorkspace(dest)
			scope := GmailUseScope{Workspace: item, UserID: dest.UserID, ChatConnectionID: gmailNotificationChatConnection(dest)}
			if item == "" || !conn.Enabled {
				return nil, "", "personal", unavailableNotificationAccount()
			}
			if _, err := g.ConnectionForScope(id, scope); err != nil {
				return nil, "", "personal", unavailableNotificationAccount()
			}
			// New scoped notifications require the exact selected credential. A
			// missing OAuth grant must never inherit a server CLI login.
			token := ""
			if conn.AuthBackend != "gog" {
				var err error
				token, err = accessTokenForConnection(context.Background(), conn.ID, conn.ClientName)
				if err != nil || token == "" {
					return nil, conn.ID, "personal", unavailableNotificationAccount()
				}
			}
			cfg := gmailConnectionConfig(conn)
			if token != "" {
				cfg.Token = token
			}
			return cfg, conn.ID, "personal", nil
		}
	}
	cfg, resolved, err := g.resolveSendConfig(id)
	return cfg, resolved, "company", err
}

func unavailableNotificationAccount() error {
	return fmt.Errorf("The Google account added to this item for notifications is no longer available; add one again in Google apps")
}
