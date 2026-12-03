package agycli

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// agy retries a failed model request by itself (a network timeout, a dropped stream) and says so only in its own
// record, as an error step "API error (attempt N): ...". Each attempt can take minutes, so a chat with no sign of it
// looks stuck. BeginRetries lets the turn show those retries like Claude's own.
var agyRetryAttempt = regexp.MustCompile(`API error \(attempt (\d+)\)`)

// BeginRetries is called before a prompt. The returned check reports the attempt number and a credential-free
// error summary of a retry error written after the turn's floor and after the last one reported, while agy has
// written nothing since it (0, "" when none).
func (o agyACPOutcome) BeginRetries(sessionID string) func() (int, string) {
	w := beginAgyACPOutcome(o.home, sessionID)
	seen := w.floor
	return func() (int, string) {
		if !w.enabled {
			return 0, ""
		}
		path, info, err := agyACPConversationFile(w.home, w.session)
		if err != nil || info == nil || (w.before != nil && !os.SameFile(w.before, info)) {
			return 0, ""
		}
		db, err := agyACPOpenLog(path)
		if err != nil {
			return 0, ""
		}
		defer db.Close()
		var idx, typ int
		var payload []byte
		// Only the newest step counts: a retry followed by a reply or a tool call has already worked.
		if err := db.QueryRowContext(context.Background(), `SELECT idx,step_type,step_payload FROM steps WHERE idx>? ORDER BY idx DESC LIMIT 1`, seen).Scan(&idx, &typ, &payload); err != nil {
			return 0, ""
		}
		if typ != agyStepExecutorError {
			return 0, ""
		}
		seen = idx
		if len(payload) > 16384 {
			payload = payload[:16384]
		}
		m := agyRetryAttempt.FindSubmatch(payload)
		if m == nil {
			return 0, ""
		}
		n, _ := strconv.Atoi(string(m[1]))
		detail := ""
		if text := agyRecordErrorText.Find(payload); text != nil {
			detail = strings.TrimSpace(string(text))
		}
		return n, detail
	}
}

// DescribeRecord lists agy's newest steps as idx:type:status (14 user, 15 reply, 17 error, 132 tool call; status 3
// done), with the text of a newest error step, for the log when a turn is stopped.
func (o agyACPOutcome) DescribeRecord(sessionID string) string {
	path, info, err := agyACPConversationFile(o.home, sessionID)
	if err != nil || info == nil {
		return "unavailable"
	}
	db, err := agyACPOpenLog(path)
	if err != nil {
		return "unavailable"
	}
	defer db.Close()
	rows, err := db.QueryContext(context.Background(), `SELECT idx,step_type,COALESCE(status,-1),step_payload FROM steps ORDER BY idx DESC LIMIT 5`)
	if err != nil {
		return "unavailable"
	}
	defer rows.Close()
	var parts []string
	detail := ""
	for rows.Next() {
		var idx, typ, status int
		var payload []byte
		if rows.Scan(&idx, &typ, &status, &payload) != nil {
			return "unavailable"
		}
		if len(parts) == 0 && typ == agyStepExecutorError {
			if m := agyRecordErrorText.Find(payload); m != nil {
				detail = " error=" + string(m)
			}
		}
		parts = append(parts, fmt.Sprintf("%d:%d:%d", idx, typ, status))
	}
	if len(parts) == 0 {
		return "empty"
	}
	return strings.Join(parts, ",") + detail
}

var agyRecordErrorText = regexp.MustCompile(`API error[^\x00-\x1f]{0,200}`)
