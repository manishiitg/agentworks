package server

import (
	"errors"
	"fmt"
	"testing"
	"time"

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

// Owner, 18 Dec: five failed checks in a row (a short DNS drop) switched ongoing watchers off for good. A failing
// watcher now stays on and waits longer between timed checks; Run now always checks.
func TestWatcherFailureBackoffKeepsTrying(t *testing.T) {
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	job := func(failures int, ago time.Duration) productScheduleJob {
		var j productScheduleJob
		j.State.ConsecutiveFailures = failures
		j.State.LastAttemptAt = now.Add(-ago).Format(time.RFC3339)
		return j
	}
	cases := []struct {
		failures int
		ago      time.Duration
		source   string
		skip     bool
	}{
		{1, 30 * time.Second, "cron", false}, // one failure: normal cadence
		{3, 2 * time.Minute, "cron", true},   // 4 min wait not over
		{3, 4 * time.Minute, "cron", false},  // due again
		{12, 20 * time.Minute, "cron", true}, // capped wait, still waiting
		{12, 30 * time.Minute, "cron", false},
		{12, time.Minute, "manual", false}, // Run now always checks
	}
	for _, tc := range cases {
		wait, skip := watcherFailureBackoff(job(tc.failures, tc.ago), tc.source, now)
		if skip != tc.skip {
			t.Fatalf("failures=%d ago=%s source=%s: skip=%t want %t (wait %s)", tc.failures, tc.ago, tc.source, skip, tc.skip, wait)
		}
		if wait > watcherBackoffMax {
			t.Fatalf("failures=%d: wait %s over the cap", tc.failures, wait)
		}
	}
}

// #8946: a chat's watch that ended on its own held its last message as "watcher is paused" for good.
func TestWatchEndedAfterMessageDeliversLastMessage(t *testing.T) {
	end := time.Date(2026, 12, 17, 15, 22, 54, 0, time.UTC)
	native := &conditiontrigger.Config{ReplyWait: &conditiontrigger.ReplyWait{Source: conditiontrigger.ReplySourceSlack}}
	if !watchEndedAfterMessage(native, conditiontrigger.Ledger{CompletedAt: end}, end.Add(-time.Second)) {
		t.Fatal("the message an ended watch sent before it ended must be delivered")
	}
	if watchEndedAfterMessage(native, conditiontrigger.Ledger{}, end) {
		t.Fatal("a watch the person paused (no end time) must keep holding its messages")
	}
	if watchEndedAfterMessage(native, conditiontrigger.Ledger{CompletedAt: end}, end.Add(time.Hour)) {
		t.Fatal("a message sent long after the watch ended is not its last message")
	}
}
