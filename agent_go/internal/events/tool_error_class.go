package events

import "strings"

// toolErrorClasses map words in a tool's error to a short, stable class for the [TOOL] ERROR log line, so a failed
// call can be explained from the log without its error text (which may hold paths, data or secrets) (PLAT-746-2041).
// Checked in order: the first match wins.
var toolErrorClasses = []struct {
	class string
	words []string
}{
	{"plan_mode", []string{"plan mode"}},
	{"permission_denied", []string{"permission denied", "access denied", "not permitted", "operation not permitted", "forbidden", "unauthorized", "not allowed"}},
	{"canceled", []string{"context canceled", "cancelled", "canceled", "interrupted"}},
	{"timeout", []string{"timed out", "timeout", "deadline exceeded"}},
	{"not_found", []string{"not found", "no such file", "does not exist", "unknown tool"}},
	{"rate_limited", []string{"rate limit", "too many requests", "429"}},
	{"connection", []string{"connection refused", "connection reset", "broken pipe", "eof", "network", "unreachable"}},
	{"invalid_input", []string{"invalid", "required", "missing", "malformed", "unmarshal", "parse"}},
	{"exit_nonzero", []string{"exit status", "exit code", "exited with"}},
	{"refused", []string{"refused", "rejected", "declined", "denied"}},
}

func toolErrorClass(text string) string {
	lower := strings.ToLower(text)
	if strings.TrimSpace(lower) == "" {
		return "empty"
	}
	for _, c := range toolErrorClasses {
		for _, w := range c.words {
			if strings.Contains(lower, w) {
				return c.class
			}
		}
	}
	return "other"
}
