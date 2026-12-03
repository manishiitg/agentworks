package events

import "testing"

// A failed tool call's log line carries a safe class, never its error text (PLAT-746-2041).
func TestToolErrorClass(t *testing.T) {
	for text, want := range map[string]string{
		"": "empty",
		"ACCESS DENIED: write outside scoped folder": "permission_denied",
		"Working directory does not exist":           "not_found",
		"context deadline exceeded":                  "timeout",
		"Plan mode: messages can change things":      "plan_mode",
		"exit status 2":                              "exit_nonzero",
		"something odd happened":                     "other",
	} {
		if got := toolErrorClass(text); got != want {
			t.Errorf("toolErrorClass(%q) = %q, want %q", text, got, want)
		}
	}
}
