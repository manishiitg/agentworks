package server

import (
	"errors"
	"testing"
)

// 138 offline-copy-status 400s a day had no reason in the log (health check 19 Dec): each refusal names its cause.
func TestCrewOfflineStatusInputReasonNamesEachRefusal(t *testing.T) {
	good := crewOfflineBinding{Provider: "agentworks", Session: "product-session-fixture", Attachment: "conversation-fixture"}
	cases := []struct {
		err  error
		b    crewOfflineBinding
		want string
	}{
		{nil, good, ""},
		{errors.New("unexpected EOF"), good, "bad_body"},
		{nil, crewOfflineBinding{Provider: "claude", Session: good.Session, Attachment: good.Attachment}, "not_app_provider"},
		{nil, crewOfflineBinding{Provider: "agentworks", Session: "", Attachment: good.Attachment}, "invalid_session"},
		{nil, crewOfflineBinding{Provider: "agentworks", Session: good.Session, Attachment: "tab-1"}, "invalid_attachment"},
	}
	for _, c := range cases {
		if got := crewOfflineStatusInputReason(c.err, c.b); got != c.want {
			t.Fatalf("reason for %+v / %v = %q, want %q", c.b, c.err, got, c.want)
		}
	}
}
