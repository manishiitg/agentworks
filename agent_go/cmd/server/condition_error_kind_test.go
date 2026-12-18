package server

import (
	"errors"
	"fmt"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
	"github.com/slack-go/slack"
)

// An edit while a check runs once showed "Can't read Slack. Reconnect in Connections" although Slack read fine (#8890):
// only sign-in or permission errors offer a reconnect, and an edited or paused check is not a failure at all.
func TestWatcherErrorReconnectOnlyForSignIn(t *testing.T) {
	cases := []struct {
		name      string
		err       error
		reconnect bool
	}{
		{"slack token revoked", slack.SlackErrorResponse{Err: "token_revoked"}, true},
		{"slack missing scope wrapped", fmt.Errorf("read channel: %w", slack.SlackErrorResponse{Err: "missing_scope"}), true},
		{"no usable slack sign-in", errSlackWaitNoToken{}, true},
		{"github sign-in", errors.New("reconnect the saved GitHub account or create a watcher with your selected account"), true},
		{"slack rate limit", &slack.RateLimitedError{}, false},
		{"channel not found", slack.SlackErrorResponse{Err: "channel_not_found"}, false},
		{"timeout", errors.New("context deadline exceeded"), false},
		{"edited during check", conditiontrigger.ErrSuperseded, false},
	}
	for _, tc := range cases {
		if got := watcherErrorNeedsReconnect(tc.err); got != tc.reconnect {
			t.Errorf("%s: reconnect = %v, want %v", tc.name, got, tc.reconnect)
		}
	}
	if !watcherCheckSuperseded(fmt.Errorf("dispatch: %w", conditiontrigger.ErrSuperseded)) || !watcherCheckSuperseded(conditiontrigger.ErrPaused) {
		t.Fatal("an edited or paused check must count as superseded")
	}
	if watcherCheckSuperseded(slack.SlackErrorResponse{Err: "invalid_auth"}) {
		t.Fatal("a real sign-in failure must stay a failure")
	}
}
