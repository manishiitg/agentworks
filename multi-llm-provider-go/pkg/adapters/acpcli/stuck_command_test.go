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
	"time"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

type stuckCommandOutcome struct {
	refusalOutcome
	finished *atomic.Bool
	wake     *atomic.Bool
	children *atomic.Bool
}

func (o stuckCommandOutcome) BeginFinished(string) func() bool {
	return func() bool { return o.finished != nil && o.finished.Load() }
}

func (o stuckCommandOutcome) PendingWork(string, []string) (bool, bool) {
	w := o.wake != nil && o.wake.Load()
	c := o.children != nil && o.children.Load()
	return w, c
}

// installStuckCommandPeer simulates agy 1.5.26+ keeping session/prompt open while a backgrounded
// run_command remains in_progress, even after the assistant finishes replying and across steers.
func installStuckCommandPeer(t *testing.T, onPrompt func(promptNum int, id string, send func(string))) {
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
		var writeMu sync.Mutex
		send := func(line string) {
			writeMu.Lock()
			defer writeMu.Unlock()
			_, _ = io.WriteString(agentW, line+"\n")
		}
		go c.read(agentR)
		go func() {
			defer close(c.exited)
			defer agentW.Close()
			defer clientR.Close()
			r := bufio.NewReader(clientR)
			promptCount := 0
			var lastPromptID string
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
					send(`{"jsonrpc":"2.0","id":` + string(req.ID) + `,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true},"agentInfo":{"version":"1.5.27"}}}`)
				case "session/new":
					send(`{"jsonrpc":"2.0","id":` + string(req.ID) + `,"result":{"sessionId":"agy_stuck_sess"}}`)
				case "session/set_config_option", "session/set_model":
					send(`{"jsonrpc":"2.0","id":` + string(req.ID) + `,"result":{}}`)
				case "session/prompt":
					promptCount++
					id := string(req.ID)
					lastPromptID = id
					onPrompt(promptCount, id, send)
				case "session/cancel":
					if lastPromptID != "" {
						send(`{"jsonrpc":"2.0","id":` + lastPromptID + `,"result":{"stopReason":"cancelled"}}`)
					}
				case "session/close":
					send(`{"jsonrpc":"2.0","id":` + string(req.ID) + `,"result":{}}`)
					return
				}
			}
		}()
		return c, nil, nil
	}
}

func fastSilentTimers(t *testing.T, silentAfter, checkEvery, replyQuiet, cmdQuiet time.Duration) {
	t.Helper()
	pAfter, pEvery := silentPromptAfter, silentCheckEvery
	pReply, pCmd := holdReplyQuiet, holdCommandQuiet
	silentPromptAfter, silentCheckEvery = silentAfter, checkEvery
	holdReplyQuiet, holdCommandQuiet = replyQuiet, cmdQuiet
	t.Cleanup(func() {
		silentPromptAfter, silentCheckEvery = pAfter, pEvery
		holdReplyQuiet, holdCommandQuiet = pReply, pCmd
	})
}

// #6614: A stuck backgrounded run_command keeps agy's session/prompt open even across steered follow-up
// prompts that finish replying. Once the background command has been silent past holdCommandQuiet and the
// newest reply is finished and quiet, the turn ends cleanly with that reply and closes the stuck tool.
func TestAgyStuckBackgroundCommandEndsAfterReplyFinishedAndSilence(t *testing.T) {
	fastSilentTimers(t, 10*time.Second, 20*time.Millisecond, 60*time.Millisecond, 150*time.Millisecond)
	finished := &atomic.Bool{}
	SetLaunch("agy", func(LaunchRequest) (*LaunchSpec, error) {
		return &LaunchSpec{
			Env:              []string{"GEMINI_API_KEY=test-only"},
			AutoApprove:      true,
			QuestionIDPrefix: "interaction_",
			NoSessionMCP:     true,
			Outcome:          stuckCommandOutcome{finished: finished},
		}, nil
	})
	t.Cleanup(func() { SetLaunch("agy", nil) })

	var answersMu sync.Mutex
	var recorded []TurnAnswer
	prompt1Recorded := make(chan struct{}, 1)
	SetTurnAnswerListener(func(a TurnAnswer) {
		answersMu.Lock()
		recorded = append(recorded, a)
		answersMu.Unlock()
		if strings.Contains(a.Text, "Committed; waiting for push.") {
			select {
			case prompt1Recorded <- struct{}{}:
			default:
			}
		}
	})
	t.Cleanup(func() { SetTurnAnswerListener(nil) })

	var firstID string
	installStuckCommandPeer(t, func(promptNum int, id string, send func(string)) {
		switch promptNum {
		case 1:
			firstID = id
			send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy_stuck_sess","update":{"sessionUpdate":"tool_call","toolCallId":"call-git-push","title":"git push origin branch","kind":"execute","status":"in_progress","rawInput":{"CommandLine":"git push origin branch","WaitMsBeforeAsync":10000}}}}`)
			send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy_stuck_sess","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Committed; waiting for push."}}}}`)
			send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy_stuck_sess","update":{"sessionUpdate":"usage_update","used":1000,"size":100000}}}`)
			finished.Store(true)
		case 2:
			// agy ends prompt 1 when prompt 2 steers in, replies to prompt 2, and STILL keeps prompt 2 open.
			finished.Store(false)
			send(`{"jsonrpc":"2.0","id":` + firstID + `,"result":{"stopReason":"end_turn"}}`)
			send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy_stuck_sess","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Standard vs Developer is a per-project UI visibility mode."}}}}`)
			send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy_stuck_sess","update":{"sessionUpdate":"usage_update","used":1500,"size":100000}}}`)
			finished.Store(true)
		}
	})

	workdir, owner := t.TempDir(), "chat-agy-stuck-bg-cmd"
	stream := make(chan llmtypes.StreamChunk, 256)
	type result struct {
		resp *llmtypes.ContentResponse
		err  error
	}
	done := make(chan result, 1)
	go func() {
		resp, err := Generate(context.Background(), "agy", "gemini-4-pro-high", human("commit and push"), agyCall(owner, workdir, "", llmtypes.WithStreamingChan(stream)))
		done <- result{resp, err}
	}()

	select {
	case <-prompt1Recorded:
	case <-time.After(5 * time.Second):
		t.Fatal("prompt 1 never replied")
	}
	// Steer before holdCommandQuiet elapses.
	if err := SteerTurn(context.Background(), owner, "agy", "difference between standard and developer?"); err != nil {
		t.Fatalf("SteerTurn = %v", err)
	}

	var got result
	select {
	case got = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("turn stayed stuck forever behind backgrounded command")
	}
	if got.err != nil {
		t.Fatalf("Generate error = %v, want clean completion", got.err)
	}
	if got.resp == nil || !strings.HasPrefix(got.resp.Choices[0].Content, "Standard vs Developer is a per-project UI visibility mode.") || !strings.Contains(got.resp.Choices[0].Content, "Stopped waiting after") {
		t.Fatalf("answer = %+v, want steered reply with cutoff note", got.resp)
	}
	var chunks []llmtypes.StreamChunk
	for len(stream) > 0 {
		chunks = append(chunks, <-stream)
	}
	ends := chunksOf(chunks, llmtypes.StreamChunkTypeToolCallEnd)
	if len(ends) != 1 || ends[0].ToolCallID != "call-git-push" || ends[0].Metadata["tool_unfinished"] != true {
		t.Fatalf("stuck tool must close as tool_unfinished: %+v", ends)
	}

	answersMu.Lock()
	defer answersMu.Unlock()
	byBlock := map[string]TurnAnswer{}
	for _, a := range recorded {
		byBlock[a.BlockID] = a
	}
	if len(byBlock) != 2 {
		t.Fatalf("recorded %d distinct answer blocks (%+v), want 2", len(byBlock), recorded)
	}
	var sawFirst, sawSecond bool
	for _, a := range byBlock {
		if a.Text == "Committed; waiting for push." && a.Answers == "commit and push" {
			sawFirst = true
		}
		if strings.HasPrefix(a.Text, "Standard vs Developer is a per-project UI visibility mode.") && a.Answers == "difference between standard and developer?" {
			sawSecond = true
		}
	}
	if !sawFirst || !sawSecond {
		t.Fatalf("recorded answers missing prompt/steer replies: %+v", byBlock)
	}
	CloseAgentSession(owner, "agy")
}

// A running foreground run_command (replyFinished == false) must NOT be cut off by holdCommandQuiet.
func TestAgyStuckBackgroundCommandDoesNotEndWhileReplyUnfinished(t *testing.T) {
	fastSilentTimers(t, 100*time.Millisecond, 20*time.Millisecond, 40*time.Millisecond, 80*time.Millisecond)
	finished := &atomic.Bool{} // stays false: newest step is the running tool, not a DONE reply
	SetLaunch("agy", func(LaunchRequest) (*LaunchSpec, error) {
		return &LaunchSpec{
			Env:              []string{"GEMINI_API_KEY=test-only"},
			AutoApprove:      true,
			QuestionIDPrefix: "interaction_",
			NoSessionMCP:     true,
			Outcome:          stuckCommandOutcome{finished: finished},
		}, nil
	})
	t.Cleanup(func() { SetLaunch("agy", nil) })

	installStuckCommandPeer(t, func(promptNum int, id string, send func(string)) {
		send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy_stuck_sess","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Running tests now."}}}}`)
		send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy_stuck_sess","update":{"sessionUpdate":"tool_call","toolCallId":"call-tests","title":"go test ./...","kind":"execute","status":"in_progress","rawInput":{"CommandLine":"go test ./..."}}}}`)
	})

	workdir, owner := t.TempDir(), "chat-agy-fg-cmd"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := Generate(ctx, "agy", "gemini-4-pro-high", human("run tests"), agyCall(owner, workdir, ""))
		done <- err
	}()

	select {
	case err := <-done:
		t.Fatalf("foreground command turn ended prematurely: %v", err)
	case <-time.After(300 * time.Millisecond):
		// Still running as expected; cancel cleanly.
		cancel()
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("after cancel err = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("turn did not stop after cancel")
	}
	CloseAgentSession(owner, "agy")
}

// #6614: When an app restart/cancel hits a steered turn while a background command still holds it open,
// every reply that already finished (usage_update) is already recorded BEFORE ctx cancels — zero race
// with drainTurnTextStream — while an interrupted mid-stream fragment is not recorded as finished.
func TestAgySteeredFinishedReplyRecordedBeforeCancel(t *testing.T) {
	fastSilentTimers(t, time.Hour, time.Minute, time.Hour, time.Hour)
	finished := &atomic.Bool{}
	SetLaunch("agy", func(LaunchRequest) (*LaunchSpec, error) {
		return &LaunchSpec{
			Env:              []string{"GEMINI_API_KEY=test-only"},
			AutoApprove:      true,
			QuestionIDPrefix: "interaction_",
			NoSessionMCP:     true,
			Outcome:          stuckCommandOutcome{finished: finished},
		}, nil
	})
	t.Cleanup(func() { SetLaunch("agy", nil) })

	var answersMu sync.Mutex
	var recorded []TurnAnswer
	prompt1Recorded := make(chan struct{}, 1)
	steerReplyRecorded := make(chan struct{}, 1)
	SetTurnAnswerListener(func(a TurnAnswer) {
		answersMu.Lock()
		recorded = append(recorded, a)
		answersMu.Unlock()
		if strings.Contains(a.Text, "Waiting on push.") {
			select {
			case prompt1Recorded <- struct{}{}:
			default:
			}
		}
		if strings.Contains(a.Text, "Standard vs Developer") {
			select {
			case steerReplyRecorded <- struct{}{}:
			default:
			}
		}
	})
	t.Cleanup(func() { SetTurnAnswerListener(nil) })

	var firstID string
	installStuckCommandPeer(t, func(promptNum int, id string, send func(string)) {
		switch promptNum {
		case 1:
			firstID = id
			send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy_stuck_sess","update":{"sessionUpdate":"tool_call","toolCallId":"call-git-push","title":"git push","kind":"execute","status":"in_progress","rawInput":{"CommandLine":"git push"}}}}`)
			send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy_stuck_sess","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Waiting on push."}}}}`)
			send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy_stuck_sess","update":{"sessionUpdate":"usage_update","used":100,"size":100000}}}`)
		case 2:
			send(`{"jsonrpc":"2.0","id":` + firstID + `,"result":{"stopReason":"end_turn"}}`)
			send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy_stuck_sess","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Standard vs Developer answer."}}}}`)
			send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy_stuck_sess","update":{"sessionUpdate":"usage_update","used":200,"size":100000}}}`)
		}
	})

	workdir, owner := t.TempDir(), "chat-agy-cancel-keeps-reply"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := Generate(ctx, "agy", "gemini-4-pro-high", human("push it"), agyCall(owner, workdir, ""))
		done <- err
	}()

	select {
	case <-prompt1Recorded:
	case <-time.After(5 * time.Second):
		t.Fatal("prompt 1 did not stream")
	}
	if err := SteerTurn(ctx, owner, "agy", "explain modes"); err != nil {
		t.Fatalf("SteerTurn = %v", err)
	}
	select {
	case <-steerReplyRecorded:
	case <-time.After(5 * time.Second):
		t.Fatal("steered finished reply was not recorded on usage_update before cancel")
	}

	// Cancel immediately (simulating app restart before turn ends).
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("turn did not exit after cancel")
	}

	answersMu.Lock()
	defer answersMu.Unlock()
	byBlock := map[string]TurnAnswer{}
	for _, a := range recorded {
		byBlock[a.BlockID] = a
	}
	if len(byBlock) != 2 {
		t.Fatalf("want 2 distinct recorded blocks, got %d: %+v", len(byBlock), byBlock)
	}
	CloseAgentSession(owner, "agy")
}

// Mid-stream cancel (no usage_update and replyFinished == false) must not record an aborted partial reply.
func TestAgyMidStreamCancelDoesNotRecordUnfinishedReply(t *testing.T) {
	fastSilentTimers(t, time.Hour, time.Minute, time.Hour, time.Hour)
	finished := &atomic.Bool{} // false
	SetLaunch("agy", func(LaunchRequest) (*LaunchSpec, error) {
		return &LaunchSpec{
			Env:              []string{"GEMINI_API_KEY=test-only"},
			AutoApprove:      true,
			QuestionIDPrefix: "interaction_",
			NoSessionMCP:     true,
			Outcome:          stuckCommandOutcome{finished: finished},
		}, nil
	})
	t.Cleanup(func() { SetLaunch("agy", nil) })

	var answersMu sync.Mutex
	var recorded []TurnAnswer
	SetTurnAnswerListener(func(a TurnAnswer) {
		answersMu.Lock()
		recorded = append(recorded, a)
		answersMu.Unlock()
	})
	t.Cleanup(func() { SetTurnAnswerListener(nil) })

	chunkSent := make(chan struct{}, 1)
	installStuckCommandPeer(t, func(promptNum int, id string, send func(string)) {
		send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy_stuck_sess","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Partial sentence..."}}}}`)
		chunkSent <- struct{}{}
	})

	workdir, owner := t.TempDir(), "chat-agy-midstream-cancel"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := Generate(ctx, "agy", "gemini-4-pro-high", human("tell me"), agyCall(owner, workdir, ""))
		done <- err
	}()
	select {
	case <-chunkSent:
	case <-time.After(5 * time.Second):
		t.Fatal("chunk not sent")
	}
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("turn did not stop")
	}
	answersMu.Lock()
	defer answersMu.Unlock()
	if len(recorded) != 0 {
		t.Fatalf("aborted mid-stream fragment should not be recorded, got %+v", recorded)
	}
	CloseAgentSession(owner, "agy")
}

// Regression: a silent long-running background command (e.g. nightly tests redirecting output to a log file)
// must keep waiting past holdCommandQuiet while its OS child process is still alive, up to holdCommandLiveMax.
func TestAgySilentCommandWaitsWhileChildAliveAndCompletesOnWake(t *testing.T) {
	fastSilentTimers(t, 10*time.Second, 20*time.Millisecond, 40*time.Millisecond, 80*time.Millisecond)
	pLiveMax, pCheckEvery, pProbe := holdCommandLiveMax, holdLiveChildCheckEvery, hasLiveCommandChild
	holdCommandLiveMax = 800 * time.Millisecond
	holdLiveChildCheckEvery = 10 * time.Millisecond
	childAlive := &atomic.Bool{}
	childAlive.Store(true)
	hasLiveCommandChild = func(int, map[string]bool) bool { return childAlive.Load() }
	t.Cleanup(func() {
		holdCommandLiveMax, holdLiveChildCheckEvery, hasLiveCommandChild = pLiveMax, pCheckEvery, pProbe
	})

	finished := &atomic.Bool{}
	SetLaunch("agy", func(LaunchRequest) (*LaunchSpec, error) {
		return &LaunchSpec{
			Env:              []string{"GEMINI_API_KEY=test-only"},
			AutoApprove:      true,
			QuestionIDPrefix: "interaction_",
			NoSessionMCP:     true,
			Outcome:          stuckCommandOutcome{finished: finished},
		}, nil
	})
	t.Cleanup(func() { SetLaunch("agy", nil) })

	installStuckCommandPeer(t, func(promptNum int, id string, send func(string)) {
		send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy_stuck_sess","update":{"sessionUpdate":"tool_call","toolCallId":"call-nightly","title":"deploy.sh nightly-tests","kind":"execute","status":"in_progress","rawInput":{"CommandLine":"deploy.sh nightly-tests > log 2>&1"}}}}`)
		send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy_stuck_sess","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Started nightly tests; waiting for it to finish."}}}}`)
		send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy_stuck_sess","update":{"sessionUpdate":"usage_update","used":500,"size":100000}}}`)
		finished.Store(true)
		go func() {
			// Finish AFTER holdCommandQuiet (80ms) while still within holdCommandLiveMax (800ms).
			time.Sleep(220 * time.Millisecond)
			childAlive.Store(false)
			finished.Store(false)
			send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy_stuck_sess","update":{"sessionUpdate":"tool_call_update","toolCallId":"call-nightly","status":"completed","rawOutput":{"output":"passed=5591"}}}}`)
			send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy_stuck_sess","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Nightly tests done: 5591 passed."}}}}`)
			send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy_stuck_sess","update":{"sessionUpdate":"usage_update","used":900,"size":100000}}}`)
			finished.Store(true)
			send(`{"jsonrpc":"2.0","id":` + id + `,"result":{"stopReason":"end_turn"}}`)
		}()
	})

	workdir, owner := t.TempDir(), "chat-agy-live-child-waits"
	resp, err := Generate(context.Background(), "agy", "gemini-4-pro-high", human("run nightly tests"), agyCall(owner, workdir, ""))
	if err != nil {
		t.Fatalf("Generate error = %v", err)
	}
	if resp == nil || !strings.Contains(resp.Choices[0].Content, "Nightly tests done: 5591 passed.") {
		t.Fatalf("answer = %+v, want final report after command finished", resp)
	}
	if strings.Contains(resp.Choices[0].Content, "Stopped waiting") {
		t.Fatalf("must not append cutoff note when command finished cleanly: %q", resp.Choices[0].Content)
	}
	CloseAgentSession(owner, "agy")
}

// Even with a live child process, waiting is still bounded by holdCommandLiveMax and appends a clear note.
func TestAgySilentCommandCutsOffAtLiveMaxWithActiveProcessNote(t *testing.T) {
	fastSilentTimers(t, 10*time.Second, 20*time.Millisecond, 40*time.Millisecond, 60*time.Millisecond)
	pLiveMax, pCheckEvery, pProbe := holdCommandLiveMax, holdLiveChildCheckEvery, hasLiveCommandChild
	holdCommandLiveMax = 180 * time.Millisecond
	holdLiveChildCheckEvery = 10 * time.Millisecond
	hasLiveCommandChild = func(int, map[string]bool) bool { return true }
	t.Cleanup(func() {
		holdCommandLiveMax, holdLiveChildCheckEvery, hasLiveCommandChild = pLiveMax, pCheckEvery, pProbe
	})

	finished := &atomic.Bool{}
	SetLaunch("agy", func(LaunchRequest) (*LaunchSpec, error) {
		return &LaunchSpec{
			Env:              []string{"GEMINI_API_KEY=test-only"},
			AutoApprove:      true,
			QuestionIDPrefix: "interaction_",
			NoSessionMCP:     true,
			Outcome:          stuckCommandOutcome{finished: finished},
		}, nil
	})
	t.Cleanup(func() { SetLaunch("agy", nil) })

	installStuckCommandPeer(t, func(promptNum int, id string, send func(string)) {
		send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy_stuck_sess","update":{"sessionUpdate":"tool_call","toolCallId":"call-forever","title":"sleep 9999","kind":"execute","status":"in_progress","rawInput":{"CommandLine":"sleep 9999"}}}}`)
		send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy_stuck_sess","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Waiting on long job."}}}}`)
		send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy_stuck_sess","update":{"sessionUpdate":"usage_update","used":500,"size":100000}}}`)
		finished.Store(true)
	})

	workdir, owner := t.TempDir(), "chat-agy-live-max-cutoff"
	start := time.Now()
	resp, err := Generate(context.Background(), "agy", "gemini-4-pro-high", human("run job"), agyCall(owner, workdir, ""))
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Generate error = %v", err)
	}
	if elapsed < 150*time.Millisecond {
		t.Fatalf("cut off too early (%v), expected to wait past holdCommandQuiet up to holdCommandLiveMax", elapsed)
	}
	if resp == nil || !strings.Contains(resp.Choices[0].Content, "Waiting on long job.") || !strings.Contains(resp.Choices[0].Content, "process was still active") {
		t.Fatalf("answer = %+v, want interim text plus active-process cutoff note", resp)
	}
	CloseAgentSession(owner, "agy")
}
