package server

import "context"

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
