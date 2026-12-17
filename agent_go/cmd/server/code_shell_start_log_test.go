package server

import (
	"errors"
	"strings"
	"testing"
)

// An open terminal retries a refused start every few seconds: the log says why once, without the raw server answer.
func TestCodeShellStartRefusalLogsASafeReasonOnce(t *testing.T) {
	logs := captureLogs(t)
	denied := errors.New(`workspace /api/shell/interactive/start: status 500: {"success":false,"message":"The shell did not start: slotctl: could not start: fork/exec /srv/example/bin/runner: permission denied"}`)
	for range 5 {
		logCodeShellStartRefused("code-safe-reason", "member", "owner", "project", denied)
	}
	got := logs.String()
	if strings.Count(got, "event=start_refused") != 1 || !strings.Contains(got, "person_is_owner=false reason=permission_denied") || strings.Contains(got, "/srv/example") {
		t.Fatalf("log = %s", got)
	}
	// A new reason is a change, and an unknown one keeps a short detail.
	logCodeShellStartRefused("code-safe-reason", "member", "owner", "project", errors.New(`workspace /x: status 500: {"message":"tmux is missing"}`))
	if got = logs.String(); strings.Count(got, "event=start_refused") != 2 || !strings.Contains(got, `reason=start_failed detail="tmux is missing"`) {
		t.Fatalf("log = %s", got)
	}
}
