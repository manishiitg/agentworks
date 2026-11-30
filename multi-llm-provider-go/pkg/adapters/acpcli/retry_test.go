package acpcli

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

type retryOutcome struct {
	pendingOutcome
	attempt func() int
}

func (o retryOutcome) BeginRetries(string) func() int { return o.attempt }

// A model request agy retries by itself is shown in the chat as a native retry while the turn waits, and closed
// when the turn ends (as succeeded, since the turn answered), like Claude's own retries.
func TestAgyRetryShowsInTheChat(t *testing.T) {
	fastHold(t, time.Minute)
	every := retryCheckEvery
	retryCheckEvery = 20 * time.Millisecond
	t.Cleanup(func() { retryCheckEvery = every })
	release := time.Now().Add(400 * time.Millisecond)
	var reported atomic.Bool
	SetLaunch("agy", func(LaunchRequest) (*LaunchSpec, error) {
		return &LaunchSpec{Env: []string{"GEMINI_API_KEY=test-only"}, AutoApprove: true, QuestionIDPrefix: "interaction_", NoSessionMCP: true,
			Outcome: retryOutcome{
				pendingOutcome: pendingOutcome{pending: func() (bool, bool) { return false, time.Now().Before(release) }},
				attempt: func() int {
					if reported.CompareAndSwap(false, true) {
						return 2
					}
					return 0
				},
			}}, nil
	})
	t.Cleanup(func() { SetLaunch("agy", nil) })
	workdir, owner := t.TempDir(), "chat-agy-retry"
	peer := installReplay(t, "agy_background_daemon", workdir)
	stream := make(chan llmtypes.StreamChunk, 256)
	if _, err := Generate(context.Background(), "agy", "gemini-4-pro-high", human("write it"), agyCall(owner, workdir, "", llmtypes.WithStreamingChan(stream))); err != nil {
		t.Fatal(err)
	}
	CloseAgentSession(owner, "agy")
	peer.wait(t)
	var starts, ends int
	for len(stream) > 0 {
		c := <-stream
		if c.Type != llmtypes.StreamChunkTypeNativeRetry || c.NativeRetry == nil {
			continue
		}
		switch c.NativeRetry.Phase {
		case "start":
			starts++
			if c.NativeRetry.Attempt != 2 || c.NativeRetry.Provider != "agy-cli" {
				t.Fatalf("retry start = %+v", *c.NativeRetry)
			}
		case "end":
			ends++
			if !c.NativeRetry.Success {
				t.Fatal("a turn that answered closed its retry as failed")
			}
		}
	}
	if starts != 1 || ends != 1 {
		t.Fatalf("retry chunks: %d starts, %d ends", starts, ends)
	}
}
