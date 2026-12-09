package acpcli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manishiitg/multi-llm-provider-go/llmerrors"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// refusalOutcome stands in for agy's conversation-store reading: a refusal
// stop is the account's quota.
type refusalOutcome struct{}

func (refusalOutcome) BeginTurn(string) func(model, stop string) error {
	return func(model, stop string) error {
		if stop == "refusal" {
			return &llmerrors.Error{Provider: "agy-cli", Model: model, Kind: llmerrors.KindQuotaExhausted, Err: errors.New("quota")}
		}
		return nil
	}
}
func (refusalOutcome) RPCFailure(_, _ string, err error) error { return err }

type modelRefusalOutcome struct{ refusalOutcome }

func (modelRefusalOutcome) RPCFailure(model, _ string, err error) error {
	return &llmerrors.Error{Provider: "agy-cli", Model: model, Kind: llmerrors.KindModelNotFound, Err: err}
}

func agyCall(owner, workdir, effort string, extra ...llmtypes.CallOption) *llmtypes.CallOptions {
	opts := &llmtypes.CallOptions{ReasoningEffort: effort}
	for _, opt := range append([]llmtypes.CallOption{WithInteractiveSessionID(owner), WithWorkingDir(workdir)}, extra...) {
		opt(opts)
	}
	return opts
}

func withAgyLaunch(t *testing.T, env ...string) {
	t.Helper()
	SetLaunch("agy", func(LaunchRequest) (*LaunchSpec, error) {
		return &LaunchSpec{Env: env, AutoApprove: true, QuestionIDPrefix: "interaction_", NoSessionMCP: true, Outcome: refusalOutcome{}}, nil
	})
	t.Cleanup(func() { SetLaunch("agy", nil) })
}

// Antigravity runs as its own provider through the connector: the Gemini key
// signs in, the chat's instructions go in session/new _meta (not the prompt),
// "<model>-<level>" picks the model and thought level, the level is set again
// every turn, the outcome hook turns a refusal into a quota error, and the
// session handle keeps agy's provider id, model id and session id.
func TestAgyRunsThroughTheConnector(t *testing.T) {
	if _, ok := LookupAgent("agy"); ok {
		t.Fatal("agy is offered as an acp-cli model")
	}
	withAgyLaunch(t, "GEMINI_API_KEY=test-only")
	workdir, owner := t.TempDir(), "chat-agy"
	peer := installReplay(t, "agy_session", workdir)
	// agy asks the person its own questions as permission requests; auto-approve must not answer them for the
	// person (it picked the first option), the person's choice goes back.
	asked := ""
	ctx := llmtypes.WithCodingAgentQuestionHandler(context.Background(), "agy-cli", owner, func(_ context.Context, args map[string]any) (string, error) {
		raw, _ := json.Marshal(args)
		asked = string(raw)
		return `{"status":"answered","answers":[{"id":"interaction_9960062f","selected_labels":["Needs review"]}]}`, nil
	})

	first, err := Generate(ctx, "agy", "gemini-4-pro-high", human("hello"), agyCall(owner, workdir, ""))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(asked, "Which result label should be used?") || !strings.Contains(asked, "Verified") {
		t.Fatalf("the person was not asked agy's question: %s", asked)
	}
	if first.Choices[0].Content != "ok" {
		t.Fatalf("answer = %q", first.Choices[0].Content)
	}
	handle, ok := llmtypes.ExtractCodingProviderSessionHandle(first.Choices[0].GenerationInfo)
	if !ok || handle.Provider != "agy-cli" || handle.Model != "gemini-4-pro-high" || handle.NativeSessionID != "agy_sess" || handle.Transport != llmtypes.CodingProviderTransportACP {
		t.Fatalf("session handle = %+v", handle)
	}
	if got := first.Choices[0].GenerationInfo.Additional["agy_session_id"]; got != "agy_sess" {
		t.Fatalf("agy_session_id = %v", got)
	}
	if status := StatusLine(owner); status == nil || status.Provider != "agy-cli" || status.Metadata[llmtypes.ContextUsedTokensMetaKey] != 900 {
		t.Fatalf("status line = %+v", status)
	}

	second := []llmtypes.MessageContent{human("")[0], {Role: llmtypes.ChatMessageTypeHuman, Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: "again"}}}}
	_, err = Generate(ctx, "agy", "gemini-4-pro", second, agyCall(owner, workdir, "low"))
	if llmerrors.KindOf(err) != llmerrors.KindQuotaExhausted {
		t.Fatalf("refusal err = %v, want quota", err)
	}
	CloseAgentSession(owner, "agy")
	peer.wait(t)
}

// A chat resumes its own agy conversation by its exact id; when agy cannot
// load it the turn fails rather than starting a fresh conversation.
func TestAgyResumeNeverStartsAFreshConversation(t *testing.T) {
	withAgyLaunch(t)
	workdir, owner := t.TempDir(), "chat-agy-resume"
	peer := installReplay(t, "agy_resume_strict", workdir)
	_, err := Generate(context.Background(), "agy", "gemini-3.8-flash", human("hello"), agyCall(owner, workdir, "", WithResumeSessionID("agy_old")))
	if err == nil {
		t.Fatal("a failed load started a fresh conversation")
	}
	CloseSession(owner)
	peer.wait(t)
}

// When agy no longer has the chat's conversation (agy 1.5.20 answers session/load with -32002) and the host gave
// the chat's recovered context, the turn runs in a fresh conversation that starts with that context (T3 Code #44172),
// and the session handle names the new conversation.
func TestAgyLostConversationRecoversWithHandoff(t *testing.T) {
	withAgyLaunch(t)
	workdir, owner := t.TempDir(), "chat-agy-recover"
	peer := installReplay(t, "agy_resume_recovered", workdir)
	ctx := llmtypes.WithCodingAgentResumeFallback(context.Background(), owner, func(prompt string) string {
		return "[RECOVERED CONTEXT]\n\n[USER MESSAGE]\n" + prompt
	})
	resp, err := Generate(ctx, "agy", "gemini-4-pro-high", human("hello"), agyCall(owner, workdir, "", WithResumeSessionID("agy_old")))
	if err != nil {
		t.Fatal(err)
	}
	if resp.Choices[0].Content != "ok" {
		t.Fatalf("answer = %q", resp.Choices[0].Content)
	}
	if handle, ok := llmtypes.ExtractCodingProviderSessionHandle(resp.Choices[0].GenerationInfo); !ok || handle.NativeSessionID != "agy_new" {
		t.Fatalf("session handle = %+v", handle)
	}
	CloseAgentSession(owner, "agy")
	peer.wait(t)
}

// A chat in Auto-review runs agy in its own Auto mode: the session is switched to "auto" before the prompt and
// nothing approves on agy's behalf. Its request for one of the chat's own AgentWorks tools is allowed without
// asking; any other request it sends goes to the person (here no one answers, so it is not allowed).
func TestAgyAutoReviewRunsInAgyAutoMode(t *testing.T) {
	var got LaunchRequest
	SetLaunch("agy", func(req LaunchRequest) (*LaunchSpec, error) {
		got = req
		return &LaunchSpec{Env: []string{"GEMINI_API_KEY=test-only"}, AutoApprove: true, QuestionIDPrefix: "interaction_", NoSessionMCP: true, Outcome: refusalOutcome{},
			PreApproved: func(title string, raw json.RawMessage) bool { return strings.Contains(string(raw), `"agentworks-`) }}, nil
	})
	t.Cleanup(func() { SetLaunch("agy", nil) })
	workdir, owner := t.TempDir(), "chat-agy-review"
	peer := installReplay(t, "agy_auto_review", workdir)
	ctx := llmtypes.WithCodingAgentAutoReview(context.Background(), owner)

	resp, err := Generate(ctx, "agy", "gemini-4-pro-high", human("hello"), agyCall(owner, workdir, "", WithNativeToolsMode("mcp_only")))
	if err != nil {
		t.Fatal(err)
	}
	if !got.AutoReview {
		t.Fatal("the launch was not told the chat is in Auto-review")
	}
	if resp.Choices[0].Content != "ok" {
		t.Fatalf("answer = %q", resp.Choices[0].Content)
	}
	CloseAgentSession(owner, "agy")
	peer.wait(t)
}

// Offline, agy opens a session with no model list and refuses the switch: that is a retryable connection failure,
// not a missing model (which the app would skip on later turns).
func TestAgyOfflineModelRefusalIsANetworkError(t *testing.T) {
	// Like agy's own outcome, a refused model switch maps to model_not_found.
	SetLaunch("agy", func(LaunchRequest) (*LaunchSpec, error) {
		return &LaunchSpec{Env: []string{"GEMINI_API_KEY=test-only"}, AutoApprove: true, QuestionIDPrefix: "interaction_", NoSessionMCP: true, Outcome: modelRefusalOutcome{}}, nil
	})
	t.Cleanup(func() { SetLaunch("agy", nil) })
	workdir, owner := t.TempDir(), "chat-agy-offline"
	peer := installReplay(t, "agy_offline_model", workdir)
	_, err := Generate(context.Background(), "agy", "gemini-4-pro-high", human("hello"), agyCall(owner, workdir, ""))
	if llmerrors.KindOf(err) != llmerrors.KindNetwork || !llmerrors.IsRetryable(err) {
		t.Fatalf("err = %v (kind %s), want a retryable network error", err, llmerrors.KindOf(err))
	}
	CloseAgentSession(owner, "agy")
	peer.wait(t)
}

func installFakeSessionLoadPeer(t *testing.T, onLoad func(stopped <-chan struct{}, w io.Writer, id json.RawMessage)) func() []string {
	t.Helper()
	var mu sync.Mutex
	var methods []string
	previous := startAgent
	t.Cleanup(func() { startAgent = previous })
	startAgent = func(agent Agent, opts *llmtypes.CallOptions, owner, workdir string, full bool, _ []mcpServer, spec *LaunchSpec) (*conn, []string, error) {
		clientR, clientW := io.Pipe()
		agentR, agentW := io.Pipe()
		c := newConn(owner, agent.ID, clientW)
		stopped := make(chan struct{})
		var stopOnce sync.Once
		c.stop = func() {
			stopOnce.Do(func() {
				close(stopped)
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
				mu.Lock()
				methods = append(methods, req.Method)
				mu.Unlock()
				switch req.Method {
				case "initialize":
					_, _ = io.WriteString(agentW, `{"jsonrpc":"2.0","id":`+string(req.ID)+`,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true},"agentInfo":{"version":"1.5.26"}}}`+"\n")
				case "session/load":
					if onLoad != nil {
						onLoad(stopped, agentW, req.ID)
					}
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
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), methods...)
	}
}

// A session/load timeout does not mean the conversation is lost (it may simply be large after a restart).
// It must not fall back to session/new (abandoning the session), and must return a retryable KindTimeout
// error without raw context.DeadlineExceeded so downstream layers never swallow it as context_cancelled.
func TestAgySessionLoadTimeoutReturnsRetryableTimeoutWithoutAbandoningSession(t *testing.T) {
	withAgyLaunch(t)
	prevLoadTimeout := sessionLoadTimeout
	sessionLoadTimeout = 80 * time.Millisecond
	t.Cleanup(func() { sessionLoadTimeout = prevLoadTimeout })

	seenMethods := installFakeSessionLoadPeer(t, func(stopped <-chan struct{}, _ io.Writer, _ json.RawMessage) {
		<-stopped
	})

	workdir, owner := t.TempDir(), "chat-agy-load-timeout"
	ctx := llmtypes.WithCodingAgentResumeFallback(context.Background(), owner, func(p string) string {
		return "RECOVERED:\n" + p
	})
	_, err := Generate(ctx, "agy", "gemini-4-neon-high", human("first message"), agyCall(owner, workdir, "", WithResumeSessionID("agy_large_sess")))
	if err == nil {
		t.Fatal("expected timeout error from session/load")
	}
	if llmerrors.KindOf(err) != llmerrors.KindTimeout || !llmerrors.IsRetryable(err) {
		t.Fatalf("err = %v (kind %s, retryable=%t), want retryable KindTimeout", err, llmerrors.KindOf(err), llmerrors.IsRetryable(err))
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || strings.Contains(strings.ToLower(err.Error()), "context deadline exceeded") {
		t.Fatalf("err = %q wraps/exposes raw context deadline/cancel error (would be misclassified as context_cancelled)", err.Error())
	}
	for _, m := range seenMethods() {
		if m == "session/new" {
			t.Fatalf("session/load timeout must not abandon the conversation and call session/new (seen: %v)", seenMethods())
		}
	}
	CloseAgentSession(owner, "agy")
}

// If the agy process dies before answering session/load (transport EOF, not an RPC error),
// we must not declare the conversation lost or fall back to session/new.
func TestAgySessionLoadTransportCrashDoesNotAbandonSession(t *testing.T) {
	withAgyLaunch(t)
	seenMethods := installFakeSessionLoadPeer(t, func(<-chan struct{}, io.Writer, json.RawMessage) {
		// Return immediately -> defers close agentW (EOF) before answering session/load.
	})

	workdir, owner := t.TempDir(), "chat-agy-load-crash"
	ctx := llmtypes.WithCodingAgentResumeFallback(context.Background(), owner, func(p string) string {
		return "RECOVERED:\n" + p
	})
	_, err := Generate(ctx, "agy", "gemini-4-neon-high", human("first message"), agyCall(owner, workdir, "", WithResumeSessionID("agy_sess_crash")))
	if err == nil {
		t.Fatal("expected error when agent exits during session/load")
	}
	for _, m := range seenMethods() {
		if m == "session/new" {
			t.Fatalf("transport crash during session/load must not call session/new (seen: %v)", seenMethods())
		}
	}
	CloseAgentSession(owner, "agy")
}

// If the caller itself cancels during session/load (user clicked Stop), return context.Canceled without session/new.
func TestAgySessionLoadCallerCancelReturnsCanceled(t *testing.T) {
	withAgyLaunch(t)
	ctx, cancel := context.WithCancel(context.Background())
	seenMethods := installFakeSessionLoadPeer(t, func(stopped <-chan struct{}, _ io.Writer, _ json.RawMessage) {
		cancel()
		<-stopped
	})

	workdir, owner := t.TempDir(), "chat-agy-load-cancel"
	ctx = llmtypes.WithCodingAgentResumeFallback(ctx, owner, func(p string) string {
		return "RECOVERED:\n" + p
	})
	_, err := Generate(ctx, "agy", "gemini-4-neon-high", human("first message"), agyCall(owner, workdir, "", WithResumeSessionID("agy_sess_cancel")))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	for _, m := range seenMethods() {
		if m == "session/new" {
			t.Fatalf("caller cancel during session/load must not call session/new (seen: %v)", seenMethods())
		}
	}
	CloseAgentSession(owner, "agy")
}
