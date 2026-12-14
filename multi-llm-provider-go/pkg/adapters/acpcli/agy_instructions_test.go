package acpcli

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/internal/instructions"
)

type capturedACPRequests struct {
	mu      sync.Mutex
	loads   []map[string]any
	news    []map[string]any
	prompts []string
}

func (c *capturedACPRequests) record(method string, params map[string]any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch method {
	case "session/load":
		c.loads = append(c.loads, params)
	case "session/new":
		c.news = append(c.news, params)
	case "session/prompt":
		if list, ok := params["prompt"].([]any); ok && len(list) > 0 {
			if block, ok := list[0].(map[string]any); ok {
				if txt, ok := block["text"].(string); ok {
					c.prompts = append(c.prompts, txt)
				}
			}
		}
	}
}

func installAgyInstructionsPeer(t *testing.T, loadErr bool) *capturedACPRequests {
	t.Helper()
	captured := &capturedACPRequests{}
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
			for {
				line, err := r.ReadBytes('\n')
				if err != nil {
					return
				}
				var req struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
					Params map[string]any  `json:"params"`
				}
				if json.Unmarshal(line, &req) != nil {
					continue
				}
				captured.record(req.Method, req.Params)
				switch req.Method {
				case "initialize":
					_, _ = io.WriteString(agentW, `{"jsonrpc":"2.0","id":`+string(req.ID)+`,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true},"agentInfo":{"version":"1.5.30"}}}`+"\n")
				case "session/load":
					if loadErr {
						_, _ = io.WriteString(agentW, `{"jsonrpc":"2.0","id":`+string(req.ID)+`,"error":{"code":-32002,"message":"session not found"}}`+"\n")
					} else {
						_, _ = io.WriteString(agentW, `{"jsonrpc":"2.0","id":`+string(req.ID)+`,"result":{}}`+"\n")
					}
				case "session/new":
					_, _ = io.WriteString(agentW, `{"jsonrpc":"2.0","id":`+string(req.ID)+`,"result":{"sessionId":"agy_fresh"}}`+"\n")
				case "session/set_config_option", "session/set_model":
					_, _ = io.WriteString(agentW, `{"jsonrpc":"2.0","id":`+string(req.ID)+`,"result":{}}`+"\n")
				case "session/prompt":
					sid, _ := req.Params["sessionId"].(string)
					if sid == "" {
						sid = "agy_sess"
					}
					_, _ = io.WriteString(agentW, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":`+strconv.Quote(sid)+`,"update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"ok"}}}}`+"\n")
					_, _ = io.WriteString(agentW, `{"jsonrpc":"2.0","id":`+string(req.ID)+`,"result":{"stopReason":"end_turn"}}`+"\n")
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
	return captured
}

func agySystemMessages(system, user string) []llmtypes.MessageContent {
	return []llmtypes.MessageContent{
		{Role: llmtypes.ChatMessageTypeSystem, Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: system}}},
		{Role: llmtypes.ChatMessageTypeHuman, Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: user}}},
	}
}

// Resuming an agy session via session/load must omit _meta (so agy does not
// stack a duplicate copy of systemPrompt.append on top of its persisted base),
// diff against BaseInstructions when changed, and resend the diff after
// MarkAgentSessionCompacted.
func TestAgySessionLoadOmitsSystemPromptMetaAndTracksCompaction(t *testing.T) {
	baseLines := strings.Join([]string{
		"line 01: stable header for workspace instructions",
		"line 02: keep responses direct and concise",
		"line 03: workspace path /example/project",
		"line 04: preserve unrelated files in the repo",
		"line 05: read matching skills before platform actions",
		"line 06: never print secret values in output",
		"line 07: use guarded tools for external channels",
		"line 08: old rule alpha",
		"line 09: track multi-step work with a checklist",
		"line 10: keep durable notes inside the project folder",
		"line 11: verify results before reporting completion",
		"line 12: quote log lines when proving a bug cause",
		"line 13: open pull requests against main branch",
		"line 14: keep commit messages public-safe",
		"line 15: remove temporary worktrees once merged",
		"line 16: trailing steady instruction line",
	}, "\n")
	updatedLines := strings.Replace(baseLines, "line 08: old rule alpha", "line 08: new rule beta", 1)

	var storedBase string
	var storeOK bool
	SetLaunch("agy", func(LaunchRequest) (*LaunchSpec, error) {
		return &LaunchSpec{
			AutoApprove:      true,
			QuestionIDPrefix: "interaction_",
			NoSessionMCP:     true,
			Outcome:          refusalOutcome{},
			BaseInstructions: func(sessionID string) (string, bool) {
				if sessionID != "agy_persisted" {
					return "", false
				}
				return storedBase, storeOK
			},
		}, nil
	})
	t.Cleanup(func() { SetLaunch("agy", nil) })

	// Subcase 1: resumed with unchanged stored base -> no _meta on session/load and no prompt prefix.
	storedBase, storeOK = baseLines, true
	captured := installAgyInstructionsPeer(t, false)
	workdir, owner := t.TempDir(), "chat-agy-load-same"
	if _, err := Generate(context.Background(), "agy", "gemini-4-pro-high", agySystemMessages(baseLines, "hi"), agyCall(owner, workdir, "", WithResumeSessionID("agy_persisted"))); err != nil {
		t.Fatal(err)
	}
	if len(captured.loads) != 1 {
		t.Fatalf("session/load count = %d, want 1", len(captured.loads))
	}
	if _, hasMeta := captured.loads[0]["_meta"]; hasMeta {
		t.Fatalf("session/load must not send _meta (would duplicate agy persisted systemPrompt): %+v", captured.loads[0])
	}
	if len(captured.prompts) != 1 || captured.prompts[0] != "hi" {
		t.Fatalf("unchanged resume prompt = %q, want plain %q", captured.prompts, "hi")
	}

	// Mid-chat edit -> diff sent once on the next turn.
	if _, err := Generate(context.Background(), "agy", "gemini-4-pro-high", agySystemMessages(updatedLines, "second"), agyCall(owner, workdir, "", WithResumeSessionID("agy_persisted"))); err != nil {
		t.Fatal(err)
	}
	if got := captured.prompts[1]; !strings.HasPrefix(got, instructions.ChangesStart) || !strings.Contains(got, "+line 08: new rule beta") {
		t.Fatalf("changed turn prompt = %q, want diff prefix", got)
	}
	// Following turn with same updated instructions -> plain text again.
	if _, err := Generate(context.Background(), "agy", "gemini-4-pro-high", agySystemMessages(updatedLines, "third"), agyCall(owner, workdir, "", WithResumeSessionID("agy_persisted"))); err != nil {
		t.Fatal(err)
	}
	if got := captured.prompts[2]; got != "third" {
		t.Fatalf("steady turn prompt = %q, want plain %q", got, "third")
	}

	// Compaction drops earlier diff messages -> MarkAgentSessionCompacted makes the next turn resend the diff vs base.
	if !MarkAgentSessionCompacted(owner, "agy") {
		t.Fatal("MarkAgentSessionCompacted returned false for active agy session")
	}
	if _, err := Generate(context.Background(), "agy", "gemini-4-pro-high", agySystemMessages(updatedLines, "after compact"), agyCall(owner, workdir, "", WithResumeSessionID("agy_persisted"))); err != nil {
		t.Fatal(err)
	}
	if got := captured.prompts[3]; !strings.HasPrefix(got, instructions.ChangesStart) || !strings.Contains(got, "+line 08: new rule beta") {
		t.Fatalf("post-compaction prompt = %q, want diff resent against base", got)
	}
	if _, err := Generate(context.Background(), "agy", "gemini-4-pro-high", agySystemMessages(updatedLines, "steady again"), agyCall(owner, workdir, "", WithResumeSessionID("agy_persisted"))); err != nil {
		t.Fatal(err)
	}
	if got := captured.prompts[4]; got != "steady again" {
		t.Fatalf("post-compaction steady prompt = %q, want plain %q", got, "steady again")
	}
	CloseAgentSession(owner, "agy")

	// Subcase 2: resumed when stored base differs -> no _meta on session/load, diff delivered on turn 1.
	storedBase, storeOK = baseLines, true
	captured = installAgyInstructionsPeer(t, false)
	owner = "chat-agy-load-diff"
	if _, err := Generate(context.Background(), "agy", "gemini-4-pro-high", agySystemMessages(updatedLines, "resumed"), agyCall(owner, workdir, "", WithResumeSessionID("agy_persisted"))); err != nil {
		t.Fatal(err)
	}
	if _, hasMeta := captured.loads[0]["_meta"]; hasMeta {
		t.Fatalf("session/load sent _meta on diff resume: %+v", captured.loads[0])
	}
	if got := captured.prompts[0]; !strings.HasPrefix(got, instructions.ChangesStart) || !strings.Contains(got, "+line 08: new rule beta") {
		t.Fatalf("diff resume prompt = %q, want diff prefix", got)
	}
	CloseAgentSession(owner, "agy")

	// Subcase 3: unreadable stored base -> safe fallback delivers full instructions once in-message.
	storedBase, storeOK = "", false
	captured = installAgyInstructionsPeer(t, false)
	owner = "chat-agy-load-unreadable"
	if _, err := Generate(context.Background(), "agy", "gemini-4-pro-high", agySystemMessages(updatedLines, "fallback"), agyCall(owner, workdir, "", WithResumeSessionID("agy_persisted"))); err != nil {
		t.Fatal(err)
	}
	if got := captured.prompts[0]; !strings.HasPrefix(got, instructions.FullStart) {
		t.Fatalf("unreadable store prompt = %q, want full instructions fallback", got)
	}
	CloseAgentSession(owner, "agy")

	// Subcase 4: session/load fails and falls back to session/new -> session/new MUST still include _meta.
	captured = installAgyInstructionsPeer(t, true)
	owner = "chat-agy-load-recover"
	ctx := llmtypes.WithCodingAgentResumeFallback(context.Background(), owner, func(prompt string) string {
		return "[RECOVERED]\n" + prompt
	})
	if _, err := Generate(ctx, "agy", "gemini-4-pro-high", agySystemMessages(updatedLines, "recover"), agyCall(owner, workdir, "", WithResumeSessionID("agy_missing"))); err != nil {
		t.Fatal(err)
	}
	if len(captured.loads) != 1 || len(captured.news) != 1 {
		t.Fatalf("loads=%d news=%d, want 1/1", len(captured.loads), len(captured.news))
	}
	if _, hasMeta := captured.loads[0]["_meta"]; hasMeta {
		t.Fatalf("failed session/load should not send _meta: %+v", captured.loads[0])
	}
	if _, hasMeta := captured.news[0]["_meta"]; !hasMeta {
		t.Fatalf("recovered session/new must send _meta: %+v", captured.news[0])
	}
	CloseAgentSession(owner, "agy")
}
