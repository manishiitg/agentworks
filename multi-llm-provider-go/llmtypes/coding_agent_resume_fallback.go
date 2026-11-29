package llmtypes

import "context"

type codingAgentResumeFallbackKey struct{}

type codingAgentResumeFallback struct {
	sessionID string
	handoff   func(prompt string) string
}

// WithCodingAgentResumeFallback gives one turn of one chat the handoff its coding agent sends when the native
// conversation it was told to resume is gone (the agent no longer has it): handoff(prompt) returns the prompt with
// the chat's recovered context ahead of it. The agent then starts a fresh conversation with that handoff instead
// of failing the turn (T3 Code #44172). Built lazily: it is only called when a resume actually failed.
func WithCodingAgentResumeFallback(ctx context.Context, sessionID string, handoff func(prompt string) string) context.Context {
	if sessionID == "" || handoff == nil {
		return ctx
	}
	return context.WithValue(ctx, codingAgentResumeFallbackKey{}, codingAgentResumeFallback{sessionID: sessionID, handoff: handoff})
}

// CodingAgentResumeFallbackForSession is sessionID's resume handoff for this turn, or nil when the host gave none
// (the agent must then fail rather than start a conversation without the chat's context). A parent's handoff never
// becomes a delegated child's: it names one session.
func CodingAgentResumeFallbackForSession(ctx context.Context, sessionID string) func(prompt string) string {
	fallback, _ := ctx.Value(codingAgentResumeFallbackKey{}).(codingAgentResumeFallback)
	if sessionID == "" || fallback.sessionID != sessionID {
		return nil
	}
	return fallback.handoff
}
