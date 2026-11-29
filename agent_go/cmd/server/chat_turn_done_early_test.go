package server

import (
	"context"
	"testing"
)

// A person's answered turn shows completed before its transcript save; a stop, a failure, a cancelled turn and
// scheduled runs keep the old order.
func TestChatTurnDoneBeforeSave(t *testing.T) {
	for _, c := range []struct {
		name      string
		ctxErr    error
		stopped   bool
		status    string
		scheduled bool
		failure   string
		want      bool
	}{
		{"answered", nil, false, "running", false, "", true},
		{"cancelled", context.Canceled, false, "running", false, "", false},
		{"stopped", nil, true, "running", false, "", false},
		{"stopped status", nil, false, "stopped", false, "", false},
		{"failed status", nil, false, "error", false, "", false},
		{"no response", nil, false, "running", false, "model unavailable", false},
		{"scheduled", nil, false, "running", true, "", false},
	} {
		if got := chatTurnDoneBeforeSave(c.ctxErr, c.stopped, c.status, c.scheduled, c.failure); got != c.want {
			t.Errorf("%s: chatTurnDoneBeforeSave = %t, want %t", c.name, got, c.want)
		}
	}
}
