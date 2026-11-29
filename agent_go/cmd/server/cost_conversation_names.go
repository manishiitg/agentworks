package server

import (
	"context"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/costledger"
)

// closedChatTitle names a Crew chat whose tab was closed: its usage stays on the Costs page, but no tab or earlier
// chat in its person's registry still holds the session, so there is no name left to show.
const closedChatTitle = "Closed chat"

// nameCostConversations gives each conversation on a cost page the name people know it by:
// for Crew chats, its tab's name (or "Default agent"), the same name for a tab's earlier chats,
// a saved chat-history title, or "Closed chat" when the tab is gone.
func nameCostConversations(ctx context.Context, summary *costledger.Summary) {
	if summary == nil {
		return
	}
	var rows []*costledger.ConversationAggregate
	for _, row := range summary.ByConversation {
		rows = append(rows, row)
	}
	for _, day := range summary.ByDate {
		if day == nil {
			continue
		}
		for _, row := range day.ByConversation {
			rows = append(rows, row)
		}
	}
	nameCostConversationRows(ctx, rows)
}

func nameCostConversationRows(ctx context.Context, rows []*costledger.ConversationAggregate) {
	if len(rows) == 0 {
		return
	}
	names := map[string]map[string]string{}
	historyTitles := map[string]map[string]string{}
	store := defaultProductConversationRegistryStore()
	lookupHistoryTitle := func(userID, workflowID, sessionID string) string {
		if strings.TrimSpace(sessionID) == "" {
			return ""
		}
		cacheKey := userID + "\x00" + workflowID
		bySession, ok := historyTitles[cacheKey]
		if !ok {
			bySession = map[string]string{}
			if sessions, err := ListChatHistorySessions(userID, 200, 0, workflowID); err == nil {
				for _, session := range sessions {
					title := strings.TrimSpace(session.Title)
					if title != "" && title != session.SessionID {
						bySession[session.SessionID] = title
					}
				}
			}
			historyTitles[cacheKey] = bySession
		}
		return bySession[sessionID]
	}
	for _, row := range rows {
		if row == nil || strings.TrimSpace(row.Title) != "" {
			continue
		}
		if strings.HasPrefix(row.SessionID, "product-") {
			byUser, ok := names[row.UserID]
			if !ok {
				byUser = costConversationNames(ctx, store, row.UserID)
				names[row.UserID] = byUser
			}
			if byUser != nil {
				if name := byUser[row.SessionID]; name != "" {
					row.Title = name
					continue
				}
			}
			if title := lookupHistoryTitle(row.UserID, row.WorkflowID, row.SessionID); title != "" {
				row.Title = title
				continue
			}
			if byUser != nil {
				row.Title = closedChatTitle
			}
			continue
		}
		if strings.HasPrefix(row.SessionID, "work:project:") {
			row.Title = "Default agent"
			continue
		}
		if title := lookupHistoryTitle(row.UserID, row.WorkflowID, row.SessionID); title != "" {
			row.Title = title
		}
	}
}

// costConversationNames maps each session in a person's registry (live tabs and their earlier chats) to its tab's
// name. nil means the registry could not be read, so no row is called closed.
func costConversationNames(ctx context.Context, store productConversationRegistryStore, userID string) map[string]string {
	document, err := store.directoryReadDocument(ctx, productConversationRegistryPath(userID))
	if err != nil {
		return nil
	}
	nameOf := func(entryKey string, record ProductConversationRecord) string {
		if name := strings.TrimSpace(document.Agents[entryKey].Name); name != "" {
			return name
		}
		if !strings.Contains(entryKey, ":") {
			return "Default agent"
		}
		return strings.TrimSpace(record.Title)
	}
	out := map[string]string{}
	for entryKey, record := range document.Entries {
		if id := strings.TrimSpace(record.SessionID); id != "" {
			out[id] = nameOf(entryKey, record)
		}
	}
	for entryKey, records := range document.Previous {
		for _, record := range records {
			if id := strings.TrimSpace(record.SessionID); id != "" && out[id] == "" {
				out[id] = nameOf(entryKey, record)
			}
		}
	}
	return out
}
