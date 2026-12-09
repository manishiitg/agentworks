package acpcli

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// A plan turn refuses the agent's changing tools, whatever the tools mode, and
// lets reads, plain read commands and the agent's own plan file through.
func TestPlanTurnRefusesChanges(t *testing.T) {
	for _, tc := range []struct {
		kind, raw, want string
	}{
		{"switch_mode", `{"modeId":"default"}`, "plan_turn_mode_switch"},
		{"edit", `{"TargetFile":"/work/repo/main.go"}`, "plan_turn_file_change"},
		{"edit", `{"TargetFile":"/Users/a/.gemini/antigravity/brain/x/implementation_plan.md"}`, ""},
		{"edit", `{"TargetFile":"/Users/a/.gemini/plan.md","Other":"/work/repo/x"}`, "plan_turn_file_change"},
		{"delete", `{"path":"/work/repo/a"}`, "plan_turn_file_change"},
		{"edit", `{}`, "plan_turn_file_change"},
		{"execute", `{"CommandLine":"gh issue create --title x"}`, "plan_turn_command"},
		{"execute", `{"CommandLine":"git worktree add ../x"}`, "plan_turn_command"},
		{"execute", `{"CommandLine":"git commit -m x"}`, "plan_turn_command"},
		{"execute", `{"command":"./deploy.sh verify"}`, "plan_turn_command"},
		{"execute", `{"command":"ls > out.txt"}`, "plan_turn_command"},
		{"execute", `{"command":"find . -name x -delete"}`, "plan_turn_command"},
		{"execute", `{"CommandLine":"git -C repo log --oneline -5"}`, ""},
		{"execute", `{"command":"gh issue view 12"}`, ""},
		{"execute", `{"command":"grep -rn plan src"}`, ""},
		{"read", `{"path":"/work/repo/main.go"}`, ""},
		{"search", `{}`, ""},
		{"other", `{"ServerName":"agentworks","ToolName":"list_files"}`, ""},
	} {
		var req permissionRequest
		req.ToolCall.Kind = tc.kind
		req.ToolCall.RawInput = json.RawMessage(tc.raw)
		if got := planTurnRefusal(req); got != tc.want {
			t.Errorf("%s %s: refusal = %q, want %q", tc.kind, tc.raw, got, tc.want)
		}
	}
}

func TestPlanArtifactPathsAndWriteDetection(t *testing.T) {
	rawWrite := json.RawMessage(`{"Path":"/tmp/home/.gemini/antigravity-cli/brain/s1/company_skills_plan.md","Content":"# Plan\n1. Do it"}`)
	if !isPlanArtifactWrite("edit", rawWrite) {
		t.Fatal("edit tool must count as a plan write")
	}
	if !isPlanArtifactWrite("", rawWrite) {
		t.Fatal("omitted kind with Content must count as a plan write")
	}
	if isPlanArtifactWrite("read", rawWrite) {
		t.Fatal("read tool must not count as a plan write")
	}
	paths := planArtifactPaths(rawWrite)
	if len(paths) != 1 || paths[0] != "/tmp/home/.gemini/antigravity-cli/brain/s1/company_skills_plan.md" {
		t.Fatalf("planArtifactPaths = %#v", paths)
	}
	for _, ignored := range []string{
		`{"Path":"/work/repo/plan.md","Content":"# Not gemini"}`,
		`{"Path":"/tmp/home/.gemini/antigravity-cli/brain/s1/.system_generated/logs/plan.md","Content":"# Internal"}`,
		`{"Path":"/tmp/home/.gemini/antigravity-cli/brain/s1/scratch/notes.md","Content":"# Scratch"}`,
		`{"Path":"/tmp/home/.gemini/antigravity-cli/brain/s1/image.png","Content":"png"}`,
		`{"Content":"/tmp/home/.gemini/antigravity-cli/brain/s1/fake.md"}`,
	} {
		if got := planArtifactPaths(json.RawMessage(ignored)); len(got) != 0 {
			t.Errorf("planArtifactPaths(%s) = %#v, want empty", ignored, got)
		}
	}
}

func installPlanArtifactPeer(t *testing.T, planPath, replyText string, capturedPrompt *string) {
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
			for {
				line, err := r.ReadBytes('\n')
				if err != nil {
					return
				}
				var req struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
					Params json.RawMessage `json:"params"`
				}
				if json.Unmarshal(line, &req) != nil {
					continue
				}
				switch req.Method {
				case "initialize":
					_, _ = io.WriteString(agentW, `{"jsonrpc":"2.0","id":`+string(req.ID)+`,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true},"agentInfo":{"version":"1.5.27"}}}`+"\n")
				case "session/new":
					_, _ = io.WriteString(agentW, `{"jsonrpc":"2.0","id":`+string(req.ID)+`,"result":{"sessionId":"agy_plan_sess","modes":{"currentModeId":"default","availableModes":[{"id":"default"},{"id":"plan"}]}}}`+"\n")
				case "session/set_mode", "session/set_config_option", "session/set_model":
					_, _ = io.WriteString(agentW, `{"jsonrpc":"2.0","id":`+string(req.ID)+`,"result":{}}`+"\n")
				case "session/prompt":
					var p struct {
						Prompt []struct {
							Text string `json:"text"`
						} `json:"prompt"`
					}
					if json.Unmarshal(req.Params, &p) == nil && len(p.Prompt) > 0 && capturedPrompt != nil {
						*capturedPrompt = p.Prompt[0].Text
					}
					if planPath != "" {
						rawIn, _ := json.Marshal(map[string]any{"Path": planPath, "Content": "# plan"})
						_, _ = io.WriteString(agentW, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy_plan_sess","update":{"sessionUpdate":"tool_call","toolCallId":"call-plan-write","title":"File `+filepath.Base(planPath)+`","kind":"edit","status":"in_progress","rawInput":`+string(rawIn)+`}}}`+"\n")
						_, _ = io.WriteString(agentW, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy_plan_sess","update":{"sessionUpdate":"tool_call_update","toolCallId":"call-plan-write","status":"completed"}}}`+"\n")
					}
					if replyText != "" {
						chunk, _ := json.Marshal(replyText)
						_, _ = io.WriteString(agentW, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy_plan_sess","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":`+string(chunk)+`}}}}`+"\n")
						_, _ = io.WriteString(agentW, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy_plan_sess","update":{"sessionUpdate":"usage_update","used":1200,"size":100000}}}`+"\n")
					}
					_, _ = io.WriteString(agentW, `{"jsonrpc":"2.0","id":`+string(req.ID)+`,"result":{"stopReason":"end_turn"}}`+"\n")
				case "session/close":
					_, _ = io.WriteString(agentW, `{"jsonrpc":"2.0","id":`+string(req.ID)+`,"result":{}}`+"\n")
					return
				}
			}
		}()
		return c, nil, nil
	}
}

// #6624: During an agy planTurn, writing a .md artifact under /.gemini/ attaches the plan in a
// NativePlanFence block so AgentWorks's Plan viewer renders the full plan, and the prompt instructs
// agy not to tell the user to run /artifact.
func TestAgyPlanTurnAttachesPlanArtifactAndAddsNote(t *testing.T) {
	withAgyLaunch(t, "GEMINI_API_KEY=test-only")
	planDir := filepath.Join(t.TempDir(), ".gemini", "antigravity-cli", "brain", "agy_plan_sess")
	if err := os.MkdirAll(planDir, 0o755); err != nil {
		t.Fatal(err)
	}
	planPath := filepath.Join(planDir, "company_skills_acl_plan.md")
	planBody := "# Company Skills ACL Plan\n\n1. Add table:\n```sql\nCREATE TABLE acl (id TEXT);\n```\n2. Wire routes."
	if err := os.WriteFile(planPath, []byte(planBody), 0o600); err != nil {
		t.Fatal(err)
	}

	var capturedPrompt string
	coverNote := "Created the implementation plan. Two decisions to confirm."
	installPlanArtifactPeer(t, planPath, coverNote, &capturedPrompt)

	var recorded []TurnAnswer
	SetTurnAnswerListener(func(a TurnAnswer) { recorded = append(recorded, a) })
	t.Cleanup(func() { SetTurnAnswerListener(nil) })

	workdir, owner := t.TempDir(), "chat-agy-plan-artifact"
	ctx := llmtypes.WithNativePlanMode(context.Background(), owner)
	stream := make(chan llmtypes.StreamChunk, 64)
	resp, err := Generate(ctx, "agy", "gemini-4-pro-high", human("plan company skills ACLs"), agyCall(owner, workdir, "", llmtypes.WithStreamingChan(stream)))
	if err != nil {
		t.Fatalf("Generate = %v", err)
	}
	defer CloseAgentSession(owner, "agy")

	if !strings.Contains(capturedPrompt, agyPlanTurnNote) {
		t.Fatalf("plan turn prompt missing agyPlanTurnNote: %q", capturedPrompt)
	}
	want := coverNote + "\n\n" + llmtypes.MarkNativePlan(planBody)
	if got := resp.Choices[0].Content; got != want {
		t.Fatalf("response content =\n%s\nwant:\n%s", got, want)
	}
	var streamed strings.Builder
	for len(stream) > 0 {
		c := <-stream
		if c.Type == llmtypes.StreamChunkTypeContent {
			streamed.WriteString(c.Content)
		}
	}
	if streamed.String() != want {
		t.Fatalf("streamed content =\n%s\nwant:\n%s", streamed.String(), want)
	}
	if len(recorded) == 0 || recorded[len(recorded)-1].Text != want {
		t.Fatalf("TurnAnswerListener final text missing attached plan: %+v", recorded)
	}
}

func TestAgyPlanTurnDoesNotDuplicatePlanAlreadyInReply(t *testing.T) {
	withAgyLaunch(t, "GEMINI_API_KEY=test-only")
	planDir := filepath.Join(t.TempDir(), ".gemini", "antigravity-cli", "brain", "agy_plan_sess")
	if err := os.MkdirAll(planDir, 0o755); err != nil {
		t.Fatal(err)
	}
	planPath := filepath.Join(planDir, "plan.md")
	planBody := "# Plan\n\n1. Edit file.\n2. Run tests."
	if err := os.WriteFile(planPath, []byte(planBody), 0o600); err != nil {
		t.Fatal(err)
	}

	installPlanArtifactPeer(t, planPath, planBody, nil)
	workdir, owner := t.TempDir(), "chat-agy-plan-no-dup"
	ctx := llmtypes.WithNativePlanMode(context.Background(), owner)
	resp, err := Generate(ctx, "agy", "gemini-4-pro-high", human("plan it"), agyCall(owner, workdir, ""))
	if err != nil {
		t.Fatalf("Generate = %v", err)
	}
	defer CloseAgentSession(owner, "agy")

	if resp.Choices[0].Content != planBody {
		t.Fatalf("inline plan was duplicated: %q", resp.Choices[0].Content)
	}
}

func TestAgyNonPlanTurnDoesNotAttachArtifact(t *testing.T) {
	withAgyLaunch(t, "GEMINI_API_KEY=test-only")
	planDir := filepath.Join(t.TempDir(), ".gemini", "antigravity-cli", "brain", "agy_plan_sess")
	if err := os.MkdirAll(planDir, 0o755); err != nil {
		t.Fatal(err)
	}
	walkthroughPath := filepath.Join(planDir, "walkthrough.md")
	if err := os.WriteFile(walkthroughPath, []byte("# Walkthrough\n\nAll done."), 0o600); err != nil {
		t.Fatal(err)
	}

	var capturedPrompt string
	installPlanArtifactPeer(t, walkthroughPath, "Done.", &capturedPrompt)
	workdir, owner := t.TempDir(), "chat-agy-non-plan-artifact"
	resp, err := Generate(context.Background(), "agy", "gemini-4-pro-high", human("implement it"), agyCall(owner, workdir, ""))
	if err != nil {
		t.Fatalf("Generate = %v", err)
	}
	defer CloseAgentSession(owner, "agy")

	if strings.Contains(capturedPrompt, agyPlanTurnNote) {
		t.Fatalf("non-plan turn should not include agyPlanTurnNote: %q", capturedPrompt)
	}
	if resp.Choices[0].Content != "Done." {
		t.Fatalf("non-plan turn attached artifact unexpectedly: %q", resp.Choices[0].Content)
	}
}
