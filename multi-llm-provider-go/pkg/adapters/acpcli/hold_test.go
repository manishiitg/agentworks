package acpcli

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

type heldTurn struct {
	resp   *llmtypes.ContentResponse
	err    error
	chunks []llmtypes.StreamChunk
}

// runAgyHeld plays an agy transcript through Generate, streaming its chunks; onChunk may cancel the turn.
func runAgyHeld(t *testing.T, scenario string, ctx context.Context, onChunk func(llmtypes.StreamChunk)) heldTurn {
	t.Helper()
	withAgyLaunch(t, "GEMINI_API_KEY=test-only")
	workdir, owner := t.TempDir(), "chat-"+scenario
	peer := installReplay(t, scenario, workdir)
	stream := make(chan llmtypes.StreamChunk, 256)
	done := make(chan heldTurn, 1)
	go func() {
		resp, err := Generate(ctx, "agy", "gemini-4-pro-high", human("write it"), agyCall(owner, workdir, "", llmtypes.WithStreamingChan(stream)))
		done <- heldTurn{resp: resp, err: err}
	}()
	var chunks []llmtypes.StreamChunk
	var got heldTurn
	for finished := false; !finished; {
		select {
		case c := <-stream:
			chunks = append(chunks, c)
			if onChunk != nil {
				onChunk(c)
			}
		case got = <-done:
			finished = true
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: the turn never ended", scenario)
		}
	}
	for len(stream) > 0 {
		chunks = append(chunks, <-stream)
	}
	got.chunks = chunks
	CloseAgentSession(owner, "agy")
	peer.wait(t)
	return got
}

func fastHold(t *testing.T, commandQuiet time.Duration) {
	t.Helper()
	every, reply, command := holdCheckEvery, holdReplyQuiet, holdCommandQuiet
	holdCheckEvery, holdReplyQuiet, holdCommandQuiet = 20*time.Millisecond, time.Second, commandQuiet
	t.Cleanup(func() { holdCheckEvery, holdReplyQuiet, holdCommandQuiet = every, reply, command })
}

// T3 Code #38864/#38916: agy answers its prompt while a command it backgrounded runs on. The turn stays open; when
// the command ends agy asks the person a question and replies by itself, and both reach the chat in the same turn,
// which ends on the reply's closing usage_update with that reply as the answer.
func TestAgyTurnStaysOpenForABackgroundCommand(t *testing.T) {
	fastHold(t, time.Minute)
	asked := ""
	ctx := llmtypes.WithCodingAgentQuestionHandler(context.Background(), "agy-cli", "chat-agy_background_wake", func(_ context.Context, args map[string]any) (string, error) {
		raw, _ := json.Marshal(args)
		asked = string(raw)
		return `{"status":"answered","answers":[{"id":"interaction_wake1","selected_labels":["Not now"]}]}`, nil
	})
	got := runAgyHeld(t, "agy_background_wake", ctx, nil)
	if got.err != nil {
		t.Fatal(got.err)
	}
	if answer := got.resp.Choices[0].Content; answer != "The build passed; not deploying." {
		t.Fatalf("answer = %q, want agy's own reply after the command", answer)
	}
	if !strings.Contains(asked, "Deploy the build?") {
		t.Fatalf("the question agy asked after its prompt did not reach the person: %q", asked)
	}
	ends := chunksOf(got.chunks, llmtypes.StreamChunkTypeToolCallEnd)
	if len(ends) != 1 || ends[0].ToolCallID != "call-bg" || ends[0].Metadata["tool_unfinished"] == true || ends[0].ToolResult != "build ok" {
		t.Fatalf("the background command must finish with its result: %+v", ends)
	}
}

// T3 Code #38916: Stop on a held turn sends session/cancel (it ends agy's running commands) and ends the turn.
func TestAgyStopEndsAHeldTurnWithSessionCancel(t *testing.T) {
	fastHold(t, time.Minute)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := runAgyHeld(t, "agy_background_stop", ctx, func(c llmtypes.StreamChunk) {
		if c.Type == llmtypes.StreamChunkTypeAssistantBlock && c.Metadata[llmtypes.AssistantBlockPhaseMetadataKey] == "end" {
			cancel() // the prompt has answered and its reply block closed: the turn is held
		}
	})
	if !errors.Is(got.err, context.Canceled) {
		t.Fatalf("err = %v, want the turn cancelled", got.err)
	}
}

// T3 Code #40858: a command that never reports back holds the turn only until the silence bound; the answer keeps
// the prompt's own reply plus a cutoff note explaining that waiting stopped.
func TestAgyHeldTurnEndsWhenABackgroundCommandGoesSilent(t *testing.T) {
	fastHold(t, 200*time.Millisecond)
	got := runAgyHeld(t, "agy_background_silent", context.Background(), nil)
	if got.err != nil {
		t.Fatal(got.err)
	}
	answer := got.resp.Choices[0].Content
	if !strings.HasPrefix(answer, "Started the build.") || !strings.Contains(answer, "Stopped waiting after") {
		t.Fatalf("answer = %q, want prompt reply with silent-command cutoff note", answer)
	}
	if ends := chunksOf(got.chunks, llmtypes.StreamChunkTypeToolCallEnd); len(ends) != 1 || ends[0].Metadata["tool_unfinished"] != true {
		t.Fatalf("the silent command must close as unfinished: %+v", ends)
	}
}

func TestParseLiveCommandChildOutput(t *testing.T) {
	ps := strings.Join([]string{
		"  PID  PPID  PGID STAT COMM",
		"26960 25679 26960 Ss   agy",
		"26962 26960 26960 S    /Users/example/Application Support/agentworks/.bin/mcpbridge",
		"26963 26960 26960 S    /usr/local/bin/node",
		"26964 26960 26964 Z    zsh",
		"28307 25679 28307 Ss   agy",
		"28325 28307 28307 S    /opt/agentworks/mcpbridge",
		"28399 28307 28399 S    zsh",
	}, "\n")
	ignored := map[string]bool{"node": true}
	if parseLiveCommandChildOutput(ps, 26960, ignored) {
		t.Fatal("idle agy with only mcpbridge, configured MCP node, and zombie zsh must not count as live command child")
	}
	if !parseLiveCommandChildOutput(ps, 28307, ignored) {
		t.Fatal("agy with live zsh child in its own process group must count as live command child")
	}
	if parseLiveCommandChildOutput(ps, 99999, ignored) {
		t.Fatal("unknown pid must return false")
	}
}

// A daemon (a dev server) may never end, so it does not hold the turn.
func TestAgyDaemonDoesNotHoldTheTurn(t *testing.T) {
	fastHold(t, time.Hour)
	start := time.Now()
	got := runAgyHeld(t, "agy_background_daemon", context.Background(), nil)
	if got.err != nil {
		t.Fatal(got.err)
	}
	if time.Since(start) > 3*time.Second || got.resp.Choices[0].Content != "Started the build." {
		t.Fatalf("the daemon held the turn: %v %q", time.Since(start), got.resp.Choices[0].Content)
	}
}

func TestAgyToolOutlivesPrompt(t *testing.T) {
	for _, tc := range []struct {
		title, kind, input string
		outlives, command  bool
	}{
		{"Run schedule", "other", `{}`, true, false},
		{"Running schedule", "", `{}`, true, false},
		{"Run sleep 5", "execute", `{"CommandLine":"sleep 5"}`, true, true},
		{"Run npm run dev", "execute", `{"CommandLine":"npm run dev","IsDaemon":true}`, false, false},
		{"Read a.txt", "read", `{}`, false, false},
	} {
		outlives, command := agyToolOutlivesPrompt(tc.title, tc.kind, json.RawMessage(tc.input))
		if outlives != tc.outlives || command != tc.command {
			t.Errorf("%s/%s: got %v,%v want %v,%v", tc.title, tc.kind, outlives, command, tc.outlives, tc.command)
		}
	}
}

// pendingOutcome stands in for agy's record: a queued wake, or children at work, until released.
type pendingOutcome struct {
	refusalOutcome
	pending func() (bool, bool)
}

func (o pendingOutcome) PendingWork(string, []string) (bool, bool) { return o.pending() }

// T3 Code #45102/#39989: a subagent still at work (or a wake still queued) keeps the turn open after the prompt;
// once agy's record shows it settled, the turn ends.
func TestAgyTurnStaysOpenWhileASubagentWorks(t *testing.T) {
	fastHold(t, time.Minute)
	release := time.Now().Add(400 * time.Millisecond)
	SetLaunch("agy", func(LaunchRequest) (*LaunchSpec, error) {
		return &LaunchSpec{Env: []string{"GEMINI_API_KEY=test-only"}, AutoApprove: true, QuestionIDPrefix: "interaction_", NoSessionMCP: true,
			Outcome: pendingOutcome{pending: func() (bool, bool) { return false, time.Now().Before(release) }}}, nil
	})
	t.Cleanup(func() { SetLaunch("agy", nil) })
	workdir, owner := t.TempDir(), "chat-agy-subagent-hold"
	peer := installReplay(t, "agy_background_daemon", workdir)
	start := time.Now()
	resp, err := Generate(context.Background(), "agy", "gemini-4-pro-high", human("write it"), agyCall(owner, workdir, ""))
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) < 400*time.Millisecond || resp.Choices[0].Content != "Started the build." {
		t.Fatalf("the turn ended before the subagent settled: %v %q", time.Since(start), resp.Choices[0].Content)
	}
	CloseAgentSession(owner, "agy")
	peer.wait(t)
}

// T3 Code #39767: a message sent while the turn is held for a background command steers into it as another prompt;
// that prompt's answer ends the turn once nothing holds it.
func TestAgyMessageSteersIntoAHeldTurn(t *testing.T) {
	fastHold(t, time.Minute)
	withAgyLaunch(t, "GEMINI_API_KEY=test-only")
	workdir, owner := t.TempDir(), "chat-agy-held-steer"
	peer := installReplay(t, "agy_background_steer", workdir)
	ctx := context.Background()
	stream := make(chan llmtypes.StreamChunk, 256)
	done := make(chan heldTurn, 1)
	go func() {
		resp, err := Generate(ctx, "agy", "gemini-4-pro-high", human("write it"), agyCall(owner, workdir, "", llmtypes.WithStreamingChan(stream)))
		done <- heldTurn{resp: resp, err: err}
	}()
	for held := false; !held; {
		select {
		case c := <-stream:
			held = c.Type == llmtypes.StreamChunkTypeAssistantBlock && c.Metadata[llmtypes.AssistantBlockPhaseMetadataKey] == "end"
		case <-time.After(5 * time.Second):
			t.Fatal("the turn was never held")
		}
	}
	if err := SteerTurn(ctx, owner, "agy", "check the logs too"); err != nil {
		t.Fatalf("a held turn refused the message: %v", err)
	}
	var got heldTurn
	for finished := false; !finished; {
		select {
		case <-stream:
		case got = <-done:
			finished = true
		case <-time.After(10 * time.Second):
			t.Fatal("the steered turn never ended")
		}
	}
	if got.err != nil {
		t.Fatal(got.err)
	}
	if answer := got.resp.Choices[0].Content; answer != "Build and logs are clean." {
		t.Fatalf("answer = %q", answer)
	}
	CloseAgentSession(owner, "agy")
	peer.wait(t)
}
