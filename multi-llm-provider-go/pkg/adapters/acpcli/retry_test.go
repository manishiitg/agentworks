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
	attempt func() (int, string)
}

func (o retryOutcome) BeginRetries(string) func() (int, string) { return o.attempt }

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
				attempt: func() (int, string) {
					if reported.CompareAndSwap(false, true) {
						return 2, "API error (attempt 2): read tcp timeout"
					}
					return 0, ""
				},
			}}, nil
	})
	t.Cleanup(func() { SetLaunch("agy", nil) })
	workdir, owner := t.TempDir(), "chat-agy-retry"
	peer := installReplay(t, "agy_background_daemon", workdir)
	stream := make(chan llmtypes.StreamChunk, 256)
	var reportedHandle llmtypes.CodingProviderSessionHandle
	call := agyCall(owner, workdir, "", llmtypes.WithStreamingChan(stream), func(o *llmtypes.CallOptions) {
		o.OnCodingProviderSession = func(h llmtypes.CodingProviderSessionHandle) {
			reportedHandle = h
		}
	})
	if _, err := Generate(context.Background(), "agy", "gemini-4-pro-high", human("write it"), call); err != nil {
		t.Fatal(err)
	}
	CloseAgentSession(owner, "agy")
	peer.wait(t)
	if reportedHandle.NativeSessionID == "" || reportedHandle.Provider != "agy-cli" || reportedHandle.Transport != llmtypes.CodingProviderTransportACP {
		t.Fatalf("OnCodingProviderSession handle = %+v", reportedHandle)
	}
	var starts, ends int
	for len(stream) > 0 {
		c := <-stream
		if c.Type != llmtypes.StreamChunkTypeNativeRetry || c.NativeRetry == nil {
			continue
		}
		switch c.NativeRetry.Phase {
		case "start":
			starts++
			if c.NativeRetry.Attempt != 2 || c.NativeRetry.Provider != "agy-cli" || c.NativeRetry.Error != "API error (attempt 2): read tcp timeout" {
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
