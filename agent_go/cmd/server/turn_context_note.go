package server

import (
	"fmt"
	"net/http"
	"strings"
	"time"
)

// chatDictatedHeader marks a chat submission whose text came from voice
// dictation (#6941). The server turns it into a trailing turn-context note so
// the agent expects minor speech-to-text homophones without touching the
// cached system prompt or the visible user bubble.
const chatDictatedHeader = "X-Chat-Dictated"

const dictatedTurnContextNote = "This message was dictated by voice; expect minor speech-to-text homophones or misheard names and infer the intended meaning from context."

func isDictatedChatRequest(r *http.Request) bool {
	return r != nil && strings.EqualFold(strings.TrimSpace(r.Header.Get(chatDictatedHeader)), "true")
}

// turnContextMarker heads trailing per-turn context appended to req.Query (for
// example local time of day or one-time notices). Placing it at the end keeps
// leading slash commands (/plan, /compact, /btw, native CLI commands) intact,
// and frontend chatMessageContent.ts hides everything from this marker onward
// so user bubbles never display internal notices even without a client_message_id.
const turnContextMarker = "⚙️ Turn context:"

// isSlashCommandQuery reports whether the user's message starts with a slash
// command (such as /plan, /compact, /btw, or a native CLI command). Turn
// context notices must never wrap or modify leading slash commands.
func isSlashCommandQuery(query string) bool {
	return strings.HasPrefix(strings.TrimSpace(query), "/")
}

// appendTurnContextNote appends a short per-turn note under the trailing
// turnContextMarker block. Empty notes, duplicate notes, and leading slash
// commands leave query unchanged.
func appendTurnContextNote(query, note string) string {
	trimmedNote := strings.TrimSpace(note)
	if trimmedNote == "" || isSlashCommandQuery(query) {
		return query
	}
	if strings.Contains(query, trimmedNote) {
		return query
	}
	base := strings.TrimRight(query, "\n")
	if strings.Contains(base, "\n\n"+turnContextMarker) || strings.HasPrefix(strings.TrimSpace(base), turnContextMarker) {
		return base + "\n" + trimmedNote
	}
	if strings.TrimSpace(base) == "" {
		return turnContextMarker + " " + trimmedNote
	}
	return base + "\n\n" + turnContextMarker + " " + trimmedNote
}

// formatTurnLocalTime formats the current wall-clock time for a turn message so
// agents know the time of day ("in 2 hours", "at 5pm today", schedule times)
// while keeping the cached system prompt date-only.
func formatTurnLocalTime(now time.Time) string {
	_, offsetSeconds := now.Zone()
	offsetSign := "+"
	if offsetSeconds < 0 {
		offsetSign = "-"
		offsetSeconds = -offsetSeconds
	}
	return fmt.Sprintf("Current local time: %s (UTC%s%02d:%02d)", now.Format("Monday, 2 January 2006 15:04"), offsetSign, offsetSeconds/3600, (offsetSeconds%3600)/60)
}
