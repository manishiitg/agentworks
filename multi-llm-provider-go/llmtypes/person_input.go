package llmtypes

import "context"

type personTypedInputKey struct{}

// WithPersonTypedInput marks one turn (or one mid-turn message) of one chat as
// text the person typed in the app. The host sets it only from request
// attribution (never from message text): agent messages, schedules, Watchers,
// bots and webhooks never carry it. Coding programs that treat a person's words
// as consent (Claude's auto mode reads a human message as the answer to its
// question) are told the message is human only when this is set.
func WithPersonTypedInput(ctx context.Context, sessionID string) context.Context {
	return context.WithValue(ctx, personTypedInputKey{}, sessionID)
}

// PersonTypedInputForSession reports whether this input to sessionID was typed
// by the person. A parent's marker never reaches a delegated child chat.
func PersonTypedInputForSession(ctx context.Context, sessionID string) bool {
	owner, _ := ctx.Value(personTypedInputKey{}).(string)
	return sessionID != "" && owner == sessionID
}
