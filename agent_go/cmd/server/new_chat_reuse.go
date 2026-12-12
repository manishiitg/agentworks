package server

import (
	"context"
	"log"
	"strings"
)

// newChatTriggerKey carries why a chat is being opened (for example "new_agent") from the conversation route into
// resolveAgentProfileConversation, so the chat's creation is logged with it.
type newChatTriggerKey struct{}

func newChatTrigger(ctx context.Context) string {
	trigger, _ := ctx.Value(newChatTriggerKey{}).(string)
	if trigger == "" {
		return "other"
	}
	return trigger
}

// emptyProjectChats lists the person's own chats in a project still waiting for their first message (#7235): opened
// with no name and never sent to. Newest first.
func emptyProjectChats(ctx context.Context, userID, profileID, projectID string) []string {
	if strings.TrimSpace(projectID) == "" {
		return nil
	}
	entries, err := defaultProductConversationRegistryStore().projectChatsAndIdentities(ctx, userID, profileID, projectID)
	if err != nil {
		return nil
	}
	var previews map[string]crewTeamMessagePreview
	type candidate struct{ key, created string }
	found := []candidate{}
	for _, entry := range entries {
		key := entry.Record.ConversationKey
		if !isSideChatConversationKey(key) || hiddenFromTabStrip(key) || entry.Record.IsDefaultAgent {
			continue
		}
		identity := entry.Identity
		if identity.AutoName != autoNameWaitingForMessage || identity.ForkedFrom != "" || strings.TrimSpace(identity.Purpose) != "" || strings.TrimSpace(identity.Instructions) != "" {
			continue
		}
		if previews == nil {
			previews = crewTeamMessagePreviews(ctx, userID, projectID)
		}
		if previews[key].LastMessageAt != "" {
			continue
		}
		found = append(found, candidate{key, entry.Record.CreatedAt})
	}
	out := make([]string, 0, len(found))
	for len(found) > 0 {
		newest := 0
		for i := range found {
			if found[i].created > found[newest].created {
				newest = i
			}
		}
		out = append(out, found[newest].key)
		found = append(found[:newest], found[newest+1:]...)
	}
	return out
}

// reuseEmptyChat answers New agent with the person's newest empty chat in the project when there is one, so pressing
// it again (or coming back later) never piles up empty chats (#7235). Returns the key to open.
func reuseEmptyChat(ctx context.Context, userID, profileID, requestedKey string) string {
	project := crewResourceProjectID(requestedKey)
	empty := emptyProjectChats(ctx, userID, profileID, project)
	if len(empty) == 0 {
		return requestedKey
	}
	log.Printf("[NEW_CHAT] event=reused actor=%s project=%s chat=%s trigger=new_agent empty=%d", logUsernameForUserID(userID), project, empty[0], len(empty))
	return empty[0]
}
