package acpcli

import (
	"encoding/json"
	"time"
)

// An agent can answer session/prompt while work it started goes on (agy: a backgrounded command, a schedule timer,
// subagents). When that work ends it wakes and replies by itself with no prompt open, so the turn stays open
// ("held") until nothing is left, as in T3 Code (#38864, #38916, #39989).
var (
	// holdCheckEvery paces the checks of a held turn.
	holdCheckEvery = 2 * time.Second
	// holdReplyQuiet: a wake reply that has started, or a wake the record shows queued, may be silent this long
	// before the turn stops waiting for it (T3 Code's ACP_OPEN_REPLY_QUIET_LIMIT).
	holdReplyQuiet = 2 * time.Minute
	// holdCommandQuiet: agy sometimes loses a background command's last update or its wake; a turn held only by
	// running commands ends after this much silence instead of staying "working" forever (T3 Code #40858).
	holdCommandQuiet = 30 * time.Minute
)

// agyToolOutlivesPrompt: agy keeps its own schedule call open until the wake fires, and a non-daemon command it
// backgrounded runs on after the prompt (a daemon may never end, so it holds nothing). Like T3 Code's
// antigravityToolOutlivesPrompt.
func agyToolOutlivesPrompt(title, kind string, rawInput json.RawMessage) (outlives, command bool) {
	if title == "Run schedule" || title == "Running schedule" {
		return true, false
	}
	if kind != "execute" {
		return false, false
	}
	var input struct {
		IsDaemon bool `json:"IsDaemon"`
	}
	_ = json.Unmarshal(rawInput, &input)
	return !input.IsDaemon, !input.IsDaemon
}
