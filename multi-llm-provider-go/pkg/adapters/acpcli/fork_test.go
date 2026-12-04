package acpcli

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// #5593: agy 1.5.23 advertises sessionCapabilities.fork. Calling ForkAgentSession while a turn is in flight
// sends session/fork and session/close(forkId) on the live process without disturbing the running turn or
// leaking updates from the forked session into the parent turn.
func TestAgyForksActiveSessionWhileTurnRuns(t *testing.T) {
	withAgyLaunch(t, "GEMINI_API_KEY=test-only")
	workdir, owner := t.TempDir(), "chat-agy-fork-busy"
	peer := installReplay(t, "agy_fork_busy", workdir)
	ctx := context.Background()

	if AgentSessionCanFork(owner, "agy") {
		t.Fatal("session should not be forkable before launch")
	}
	if _, err := ForkAgentSession(ctx, owner, "agy", "agy_sess", workdir); !errors.Is(err, ErrForkUnsupported) {
		t.Fatalf("fork with no session = %v, want ErrForkUnsupported", err)
	}

	type outcome struct {
		resp *llmtypes.ContentResponse
		err  error
	}
	done := make(chan outcome, 1)
	go func() {
		resp, err := Generate(ctx, "agy", "gemini-4-pro-high", human("run the build"), agyCall(owner, workdir, ""))
		done <- outcome{resp, err}
	}()

	deadline := time.Now().Add(5 * time.Second)
	for !TurnSteerable(owner, "agy") {
		if time.Now().After(deadline) {
			t.Fatal("the running turn never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !AgentSessionCanFork(owner, "agy") {
		t.Fatal("expected agy 1.5.23 session to advertise fork capability")
	}
	// Mismatched expectedNativeID must refuse without touching the agent.
	if _, err := ForkAgentSession(ctx, owner, "agy", "wrong_session", workdir); !errors.Is(err, ErrForkUnsupported) {
		t.Fatalf("fork with mismatched native id = %v, want ErrForkUnsupported", err)
	}

	forkID, err := ForkAgentSession(ctx, owner, "agy", "agy_sess", workdir)
	if err != nil {
		t.Fatalf("ForkAgentSession = %v", err)
	}
	if forkID != "agy_fork_1" {
		t.Fatalf("forkID = %q, want agy_fork_1", forkID)
	}

	var got outcome
	select {
	case got = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the running turn never finished after session/fork")
	}
	if got.err != nil {
		t.Fatal(got.err)
	}
	answer := got.resp.Choices[0].Content
	if strings.Contains(answer, "MUST_NOT_LEAK") {
		t.Fatalf("forked session update leaked into parent reply: %q", answer)
	}
	if answer != "Build finished." {
		t.Fatalf("answer = %q, want %q", answer, "Build finished.")
	}
	CloseAgentSession(owner, "agy")
	peer.wait(t)
}

// Older agy releases (e.g. 1.5.16) omit sessionCapabilities.fork; AgentSessionCanFork and ForkAgentSession
// report unsupported cleanly so callers fall back to SQLite copy.
func TestAgyWithoutForkCapabilityReportsUnsupported(t *testing.T) {
	withAgyLaunch(t, "GEMINI_API_KEY=test-only")
	workdir, owner := t.TempDir(), "chat-agy-no-fork"
	peer := installReplay(t, "agy_steer", workdir)
	ctx := context.Background()

	type outcome struct {
		resp *llmtypes.ContentResponse
		err  error
	}
	done := make(chan outcome, 1)
	go func() {
		resp, err := Generate(ctx, "agy", "gemini-4-pro-high", human("run the build"), agyCall(owner, workdir, ""))
		done <- outcome{resp, err}
	}()

	deadline := time.Now().Add(5 * time.Second)
	for !TurnSteerable(owner, "agy") {
		if time.Now().After(deadline) {
			t.Fatal("the running turn never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if AgentSessionCanFork(owner, "agy") {
		t.Fatal("expected agy 1.5.16 session without sessionCapabilities.fork not to report forkable")
	}
	if _, err := ForkAgentSession(ctx, owner, "agy", "agy_sess", workdir); !errors.Is(err, ErrForkUnsupported) {
		t.Fatalf("ForkAgentSession = %v, want ErrForkUnsupported", err)
	}
	// Finish the steer transcript cleanly so peer.wait passes.
	if err := SteerTurn(ctx, owner, "agy", "also say BANANA"); err != nil {
		t.Fatalf("steer = %v", err)
	}
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatal(got.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("turn never finished")
	}
	CloseAgentSession(owner, "agy")
	peer.wait(t)
}
