package server

import (
	"errors"
	"fmt"
	"testing"
)

// #8147: a fork warns its sender only when its own chat's copy may be old. Another chat in the project failing to
// sync must not, and the log names our own fixed cause instead of operation_failed.
func TestForkSyncStaleOnlyForItsOwnChat(t *testing.T) {
	other := &crewOfflineSyncError{Session: "s-other", Stage: "remote_status", Agent: "agent-other", Err: fmt.Errorf("source agent unavailable")}
	mine := &crewOfflineSyncError{Session: "s-mine", Stage: "cursor_prefix", Agent: "agent-mine", Err: errCrewOfflineCopyBehind}
	early := &crewOfflineSyncError{Session: "s-early", Stage: "source_connection", Err: errors.New("no connection")}
	for name, c := range map[string]struct {
		err  error
		want bool
	}{
		"synced":              {nil, false},
		"other chat failed":   {errors.Join(other), false},
		"own chat failed":     {errors.Join(other, mine), true},
		"agent not yet known": {errors.Join(early), true},
		"chat list failed":    {errors.New("registry"), true},
	} {
		if got := crewForkSyncStale("p", "agent-mine", c.err); got != c.want {
			t.Errorf("%s: stale = %v, want %v", name, got, c.want)
		}
	}
	if got := crewOfflineErrorReason(other); got != "source_agent_unavailable" {
		t.Fatalf("reason = %q, want our fixed cause by name", got)
	}
}
