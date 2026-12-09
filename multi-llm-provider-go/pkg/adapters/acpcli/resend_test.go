package acpcli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/llmerrors"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

type resumableTestError struct{ error }

func (resumableTestError) ResumeWith() string { return "continue" }
func (e resumableTestError) Unwrap() error    { return e.error }

// resumeOutcome fails the first failCount checks with a resumable 404 failure (or every check when failCount < 0).
type resumeOutcome struct {
	refusalOutcome
	checks    *atomic.Int32
	failCount int32
}

func (o resumeOutcome) BeginTurn(string) func(model, stop string) error {
	return func(model, stop string) error {
		n := o.checks.Add(1)
		if o.failCount < 0 || n <= o.failCount {
			return resumableTestError{&llmerrors.Error{Provider: "agy-cli", Model: model, Kind: llmerrors.KindServerError, Status: 404, Err: errors.New("Antigravity stopped this turn: Requested entity was not found (404 NOT_FOUND).")}}
		}
		return nil
	}
}

// T3 Code #39869: a prompt that ended with a resumable failure is resent as "continue" into the same turn,
// shows a NativeRetry status while retrying, and ends with the reply that follows.
func TestAgyResumableFailureResendsContinueOnce(t *testing.T) {
	checks := &atomic.Int32{}
	SetLaunch("agy", func(LaunchRequest) (*LaunchSpec, error) {
		return &LaunchSpec{Env: []string{"GEMINI_API_KEY=test-only"}, AutoApprove: true, QuestionIDPrefix: "interaction_", NoSessionMCP: true, Outcome: resumeOutcome{checks: checks, failCount: 1}}, nil
	})
	t.Cleanup(func() { SetLaunch("agy", nil) })
	workdir, owner := t.TempDir(), "chat-agy-resend"
	peer := installReplay(t, "agy_resend_404", workdir)
	stream := make(chan llmtypes.StreamChunk, 128)
	resp, err := Generate(context.Background(), "agy", "gemini-4-pro-high", human("write it"), agyCall(owner, workdir, "", llmtypes.WithStreamingChan(stream)))
	if err != nil {
		t.Fatal(err)
	}
	if answer := resp.Choices[0].Content; answer != "All written." {
		t.Fatalf("answer = %q, want the reply after the resend", answer)
	}
	if n := checks.Load(); n != 2 {
		t.Fatalf("outcome checks = %d, want 2", n)
	}
	var starts, ends int
	var endedSuccess bool
	for len(stream) > 0 {
		c := <-stream
		if c.Type == llmtypes.StreamChunkTypeNativeRetry && c.NativeRetry != nil {
			switch c.NativeRetry.Phase {
			case "start":
				starts++
			case "end":
				ends++
				endedSuccess = c.NativeRetry.Success
			}
		}
	}
	if starts != 1 || ends != 1 || !endedSuccess {
		t.Fatalf("native retry starts=%d ends=%d endedSuccess=%t, want 1/1/true", starts, ends, endedSuccess)
	}
	CloseAgentSession(owner, "agy")
	peer.wait(t)
}

func installMultiPrompt404Peer(t *testing.T, failPrompts int) {
	t.Helper()
	previous := startAgent
	t.Cleanup(func() { startAgent = previous })
	startAgent = func(agent Agent, opts *llmtypes.CallOptions, owner, workdir string, full bool, _ []mcpServer, spec *LaunchSpec) (*conn, []string, error) {
		clientR, clientW := io.Pipe()
		agentR, agentW := io.Pipe()
		c := newConn(owner, agent.ID, clientW)
		var stopOnce sync.Once
		c.stop = func() {
			stopOnce.Do(func() {
				_ = agentW.Close()
				_ = clientW.Close()
			})
		}
		go c.read(agentR)
		go func() {
			defer close(c.exited)
			defer agentW.Close()
			defer clientR.Close()
			r := bufio.NewReader(clientR)
			promptCount := 0
			for {
				line, err := r.ReadBytes('\n')
				if err != nil {
					return
				}
				var req struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
				}
				if json.Unmarshal(line, &req) != nil {
					continue
				}
				switch req.Method {
				case "initialize":
					_, _ = io.WriteString(agentW, `{"jsonrpc":"2.0","id":`+string(req.ID)+`,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true},"agentInfo":{"version":"1.5.26"}}}`+"\n")
				case "session/new":
					_, _ = io.WriteString(agentW, `{"jsonrpc":"2.0","id":`+string(req.ID)+`,"result":{"sessionId":"agy_404_sess"}}`+"\n")
				case "session/set_config_option", "session/set_model":
					_, _ = io.WriteString(agentW, `{"jsonrpc":"2.0","id":`+string(req.ID)+`,"result":{}}`+"\n")
				case "session/prompt":
					promptCount++
					if failPrompts < 0 || promptCount <= failPrompts {
						// Mirror agy's exact ACP warning chunk emitted before a failed prompt ends.
						_, _ = io.WriteString(agentW, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy_404_sess","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"\n⚠ NOT_FOUND (code 404): Requested entity was not found.\n"}}}}`+"\n")
					} else {
						_, _ = io.WriteString(agentW, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy_404_sess","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Plan complete."}}}}`+"\n")
					}
					_, _ = io.WriteString(agentW, `{"jsonrpc":"2.0","id":`+string(req.ID)+`,"result":{"stopReason":"end_turn","usage":{"inputTokens":10,"outputTokens":2,"totalTokens":12}}}`+"\n")
				case "session/close":
					_, _ = io.WriteString(agentW, `{"jsonrpc":"2.0","id":`+string(req.ID)+`,"result":{}}`+"\n")
					return
				}
			}
		}()
		var env []string
		if spec != nil {
			env = spec.Env
		}
		return c, env, nil
	}
}

// Up to 3 transient 404s in one turn are automatically retried with NativeRetry indicators,
// and agy's raw "⚠ NOT_FOUND (code 404): ..." banner is suppressed from both streamed chunks and the final reply.
func TestAgyResumableFailureSuppressesWarningBannerAndRetriesUpToThreeTimes(t *testing.T) {
	checks := &atomic.Int32{}
	SetLaunch("agy", func(LaunchRequest) (*LaunchSpec, error) {
		return &LaunchSpec{AutoApprove: true, QuestionIDPrefix: "interaction_", NoSessionMCP: true, Outcome: resumeOutcome{checks: checks, failCount: 3}}, nil
	})
	t.Cleanup(func() { SetLaunch("agy", nil) })
	installMultiPrompt404Peer(t, 3)

	workdir, owner := t.TempDir(), "chat-agy-resend-3x"
	stream := make(chan llmtypes.StreamChunk, 256)
	resp, err := Generate(context.Background(), "agy", "gemini-4-pro-high", human("plan it"), agyCall(owner, workdir, "", llmtypes.WithStreamingChan(stream)))
	if err != nil {
		t.Fatalf("expected recovery after 3 retries, got err = %v", err)
	}
	if got := resp.Choices[0].Content; got != "Plan complete." {
		t.Fatalf("answer = %q, want %q", got, "Plan complete.")
	}
	if checks.Load() != 4 {
		t.Fatalf("checks = %d, want 4 (1 initial + 3 retries)", checks.Load())
	}
	var attempts []int
	var lastEndSuccess bool
	for len(stream) > 0 {
		c := <-stream
		if c.Type == llmtypes.StreamChunkTypeContent && strings.Contains(c.Content, "NOT_FOUND") {
			t.Fatalf("raw agy 404 warning banner leaked into streamed content: %q", c.Content)
		}
		if c.Type == llmtypes.StreamChunkTypeNativeRetry && c.NativeRetry != nil {
			if c.NativeRetry.Phase == "start" {
				attempts = append(attempts, c.NativeRetry.Attempt)
			}
			if c.NativeRetry.Phase == "end" {
				lastEndSuccess = c.NativeRetry.Success
			}
		}
	}
	if len(attempts) != 3 || attempts[0] != 1 || attempts[1] != 2 || attempts[2] != 3 || !lastEndSuccess {
		t.Fatalf("native retry attempts = %v, lastEndSuccess = %t, want [1 2 3] and true", attempts, lastEndSuccess)
	}
	CloseAgentSession(owner, "agy")
}

// A failure that persists beyond 3 resends fails the turn with its own error and closes the retry as failed.
func TestAgyResumableFailureFailsAfterThreeResends(t *testing.T) {
	checks := &atomic.Int32{}
	SetLaunch("agy", func(LaunchRequest) (*LaunchSpec, error) {
		return &LaunchSpec{AutoApprove: true, QuestionIDPrefix: "interaction_", NoSessionMCP: true, Outcome: resumeOutcome{checks: checks, failCount: -1}}, nil
	})
	t.Cleanup(func() { SetLaunch("agy", nil) })
	installMultiPrompt404Peer(t, -1)

	workdir, owner := t.TempDir(), "chat-agy-resend-fails"
	stream := make(chan llmtypes.StreamChunk, 256)
	_, err := Generate(context.Background(), "agy", "gemini-4-pro-high", human("write it"), agyCall(owner, workdir, "", llmtypes.WithStreamingChan(stream)))
	if err == nil || llmerrors.KindOf(err) != llmerrors.KindServerError || checks.Load() != 4 {
		t.Fatalf("err = %v after %d checks, want 404 server_error after 3 resends (4 checks)", err, checks.Load())
	}
	var sawFailedEnd bool
	for len(stream) > 0 {
		c := <-stream
		if c.Type == llmtypes.StreamChunkTypeContent && strings.Contains(c.Content, "NOT_FOUND") {
			t.Fatalf("raw agy 404 warning banner leaked into streamed content: %q", c.Content)
		}
		if c.Type == llmtypes.StreamChunkTypeNativeRetry && c.NativeRetry != nil && c.NativeRetry.Phase == "end" && !c.NativeRetry.Success {
			sawFailedEnd = true
		}
	}
	if !sawFailedEnd {
		t.Fatal("expected NativeRetry end chunk with Success=false when retries are exhausted")
	}
	CloseAgentSession(owner, "agy")
}

func TestIsAgyWarningBanner(t *testing.T) {
	for _, match := range []string{
		"\n⚠ NOT_FOUND (code 404): Requested entity was not found.\n",
		"⚠ INVALID_ARGUMENT (code 400): Request contains an invalid argument.",
		"⚠ INTERNAL (code 500): Internal error encountered.",
		"⚠ UNAVAILABLE (code 503): Service unavailable.",
	} {
		if !isAgyWarningBanner("agy", match) {
			t.Errorf("isAgyWarningBanner(agy, %q) = false, want true", match)
		}
		if isAgyWarningBanner("opencode", match) {
			t.Errorf("isAgyWarningBanner(opencode, %q) = true, want false", match)
		}
	}
	for _, keep := range []string{
		"Here is the warning I saw: ⚠ NOT_FOUND (code 404): Requested entity was not found.",
		"⚠ Watch out for null pointers.",
		"⚠ NOT_FOUND (code 404): line 1\nline 2",
	} {
		if isAgyWarningBanner("agy", keep) {
			t.Errorf("isAgyWarningBanner(agy, %q) = true, want false", keep)
		}
	}
}
