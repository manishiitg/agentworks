package agycli

import (
	"context"
	"os"
	"regexp"
	"strconv"
)

// agy retries a failed model request by itself (a network timeout, a dropped stream) and says so only in its own
// record, as an error step "API error (attempt N): ...". Each attempt can take minutes, so a chat with no sign of it
// looks stuck. BeginRetries lets the turn show those retries like Claude's own.
var agyRetryAttempt = regexp.MustCompile(`API error \(attempt (\d+)\)`)

// BeginRetries is called before a prompt. The returned check reports the attempt number of a retry error written
// after the turn's floor and after the last one reported, while agy has written nothing since it (0 when none).
func (o agyACPOutcome) BeginRetries(sessionID string) func() int {
	w := beginAgyACPOutcome(o.home, sessionID)
	seen := w.floor
	return func() int {
		if !w.enabled {
			return 0
		}
		path, info, err := agyACPConversationFile(w.home, w.session)
		if err != nil || info == nil || (w.before != nil && !os.SameFile(w.before, info)) {
			return 0
		}
		db, err := agyACPOpenLog(path)
		if err != nil {
			return 0
		}
		defer db.Close()
		var idx, typ int
		var payload []byte
		// Only the newest step counts: a retry followed by a reply or a tool call has already worked.
		if err := db.QueryRowContext(context.Background(), `SELECT idx,step_type,step_payload FROM steps WHERE idx>? ORDER BY idx DESC LIMIT 1`, seen).Scan(&idx, &typ, &payload); err != nil {
			return 0
		}
		if typ != agyStepExecutorError {
			return 0
		}
		seen = idx
		if len(payload) > 16384 {
			payload = payload[:16384]
		}
		m := agyRetryAttempt.FindSubmatch(payload)
		if m == nil {
			return 0
		}
		n, _ := strconv.Atoi(string(m[1]))
		return n
	}
}
