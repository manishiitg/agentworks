package server

import (
	"context"
	"errors"
	"testing"

	mcpagent "github.com/manishiitg/mcpagent/agent"
)

func TestLiveInputNoTargetAndFailureMeta(t *testing.T) {
	noSessionErr := &mcpagent.CodingAgentDeliveryError{
		Provider: "muse-cli",
		Kind:     mcpagent.DeliveryErrorKindNoSession,
		Reason:   "no turn is running to take the message; start a new turn",
	}
	provider, reason := liveInputNoTargetMeta(noSessionErr)
	if provider != "muse-cli" || reason != string(mcpagent.DeliveryErrorKindNoSession) {
		t.Fatalf("liveInputNoTargetMeta(noSessionErr) = (%q, %q), want (muse-cli, %q)", provider, reason, mcpagent.DeliveryErrorKindNoSession)
	}
	provider, reason = liveInputNoTargetMeta(errors.New("session is closed"))
	if provider != "unknown" || reason != "session_closed" {
		t.Fatalf("liveInputNoTargetMeta(closed) = (%q, %q), want (unknown, session_closed)", provider, reason)
	}

	provider, reason = liveInputFailureMeta(context.DeadlineExceeded)
	if provider != "unknown" || reason != "timeout" {
		t.Fatalf("liveInputFailureMeta(timeout) = (%q, %q), want (unknown, timeout)", provider, reason)
	}
	provider, reason = liveInputFailureMeta(&mcpagent.CodingAgentDeliveryError{
		Provider: "codex-cli",
		Kind:     mcpagent.DeliveryErrorKindTimeout,
		Reason:   "timed out",
	})
	if provider != "codex-cli" || reason != string(mcpagent.DeliveryErrorKindTimeout) {
		t.Fatalf("liveInputFailureMeta(timeout kind) = (%q, %q), want (codex-cli, %q)", provider, reason, mcpagent.DeliveryErrorKindTimeout)
	}
}

func TestNativeResumeUnavailableReason(t *testing.T) {
	if got := nativeResumeUnavailableReason(&QueryRequest{}, "openai", "gpt-5", false); got != "not_coding_provider" {
		t.Fatalf("non-coding provider got %q, want not_coding_provider", got)
	}
	if got := nativeResumeUnavailableReason(&QueryRequest{providerSwitchedFrom: "claude-code"}, "codex-cli", "gpt-5", false); got != "provider_changed" {
		t.Fatalf("provider switch got %q, want provider_changed", got)
	}
	if got := nativeResumeUnavailableReason(&QueryRequest{}, "claude-code", "claude-sonnet-5-5", true); got != "definition_changed" {
		t.Fatalf("definition change got %q, want definition_changed", got)
	}
	if got := nativeResumeUnavailableReason(&QueryRequest{}, "codex-cli", "gpt-5", false); got != "no_saved_handle" {
		t.Fatalf("missing handle got %q, want no_saved_handle", got)
	}
	if got := nativeResumeUnavailableReason(&QueryRequest{resolvedResumeTarget: &resolvedResumeTarget{Runtime: &ChatHistoryAgentRuntime{}}}, "codex-cli", "gpt-5", false); got != "runtime_seed_failed" {
		t.Fatalf("saved handle seed failed got %q, want runtime_seed_failed", got)
	}
}

// PLAT-746-2041: the "runtime fingerprint is unavailable" line printed the raw read error and did not say whether the
// record was missing or unreadable. It now logs one bounded reason.
func TestRetainedLiveInputRuntimeMissingReason(t *testing.T) {
	cases := []struct {
		runtime *ChatHistoryAgentRuntime
		found   bool
		err     error
		want    string
	}{
		{nil, false, errors.New("open /example/path: permission denied"), "read_failed"},
		{nil, false, nil, "no_saved_runtime"},
		{nil, true, nil, "empty_runtime"},
		{&ChatHistoryAgentRuntime{}, true, nil, ""},
	}
	for _, tc := range cases {
		if got := retainedLiveInputRuntimeMissingReason(tc.runtime, tc.found, tc.err); got != tc.want {
			t.Fatalf("reason(found=%t err=%v) = %q, want %q", tc.found, tc.err, got, tc.want)
		}
	}
}
