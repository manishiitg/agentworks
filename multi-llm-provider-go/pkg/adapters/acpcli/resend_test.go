package acpcli

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/llmerrors"
)

type resumableTestError struct{ error }

func (resumableTestError) ResumeWith() string { return "continue" }
func (e resumableTestError) Unwrap() error    { return e.error }

// resumeOnceOutcome fails every prompt after the first check with a resumable failure, the way agy's record reads a
// 404 after the model already answered; later checks find the turn clean unless always is set.
type resumeOnceOutcome struct {
	refusalOutcome
	checks *atomic.Int32
	always bool
}

func (o resumeOnceOutcome) BeginTurn(string) func(model, stop string) error {
	return func(model, stop string) error {
		if o.checks.Add(1) == 1 || o.always {
			return resumableTestError{&llmerrors.Error{Provider: "agy-cli", Model: model, Kind: llmerrors.KindServerError, Status: 404, Err: errors.New("Antigravity stopped this turn: Requested entity was not found (404 NOT_FOUND).")}}
		}
		return nil
	}
}

// T3 Code #39869: a prompt that ended with a resumable failure is resent once as "continue" into the same turn, and
// the turn ends with the reply that follows.
func TestAgyResumableFailureResendsContinueOnce(t *testing.T) {
	checks := &atomic.Int32{}
	SetLaunch("agy", func(LaunchRequest) (*LaunchSpec, error) {
		return &LaunchSpec{Env: []string{"GEMINI_API_KEY=test-only"}, AutoApprove: true, QuestionIDPrefix: "interaction_", NoSessionMCP: true, Outcome: resumeOnceOutcome{checks: checks}}, nil
	})
	t.Cleanup(func() { SetLaunch("agy", nil) })
	workdir, owner := t.TempDir(), "chat-agy-resend"
	peer := installReplay(t, "agy_resend_404", workdir)
	resp, err := Generate(context.Background(), "agy", "gemini-4-pro-high", human("write it"), agyCall(owner, workdir, ""))
	if err != nil {
		t.Fatal(err)
	}
	if answer := resp.Choices[0].Content; answer != "All written." {
		t.Fatalf("answer = %q, want the reply after the resend", answer)
	}
	if n := checks.Load(); n != 2 {
		t.Fatalf("outcome checks = %d, want 2", n)
	}
	CloseAgentSession(owner, "agy")
	peer.wait(t)
}

// A failure that repeats after the one resend fails the turn with its own message.
func TestAgyResumableFailureFailsAfterOneResend(t *testing.T) {
	checks := &atomic.Int32{}
	SetLaunch("agy", func(LaunchRequest) (*LaunchSpec, error) {
		return &LaunchSpec{Env: []string{"GEMINI_API_KEY=test-only"}, AutoApprove: true, QuestionIDPrefix: "interaction_", NoSessionMCP: true, Outcome: resumeOnceOutcome{checks: checks, always: true}}, nil
	})
	t.Cleanup(func() { SetLaunch("agy", nil) })
	workdir, owner := t.TempDir(), "chat-agy-resend-fails"
	installReplay(t, "agy_resend_404", workdir)
	_, err := Generate(context.Background(), "agy", "gemini-4-pro-high", human("write it"), agyCall(owner, workdir, ""))
	if err == nil || llmerrors.KindOf(err) != llmerrors.KindServerError || checks.Load() != 2 {
		t.Fatalf("err = %v after %d checks, want the 404 after one resend", err, checks.Load())
	}
	CloseAgentSession(owner, "agy")
}
