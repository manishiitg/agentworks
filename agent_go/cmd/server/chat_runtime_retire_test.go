package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/slots"
	mcpagent "github.com/manishiitg/mcpagent/agent"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// #7108: deleting a chat removes the CLI runtime folders its coding agents ran in, and nothing else: not a folder
// handed over from another chat, not a project folder, not a runtime outside this server's state roots.
func TestDeletedChatRetiresItsRuntimeFolders(t *testing.T) {
	state := t.TempDir()
	t.Setenv("AGENTWORKS_STATE_ROOT", state)
	t.Setenv(slots.EnvConfig, filepath.Join(t.TempDir(), "missing.json"))
	previousAPI := runningServerAPI
	runningServerAPI = nil
	t.Cleanup(func() { runningServerAPI = previousAPI })

	v1 := filepath.Join(state, "cli-runtimes", "v1")
	runtime := func(c string) string {
		dir := filepath.Join(v1, strings.Repeat(c, 64))
		if err := os.MkdirAll(filepath.Join(dir, ".sandbox-cache", "cli-home", "claude-code", ".claude"), 0o700); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	claude, codex, handedOver := runtime("a"), runtime("b"), runtime("c")
	project := t.TempDir()
	outside := filepath.Join(t.TempDir(), "cli-runtimes", "v1", strings.Repeat("d", 64))
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	handle := func(dir string) *mcpagent.AgentSessionHandle {
		return &mcpagent.AgentSessionHandle{Provider: llmtypes.CodingProviderSessionHandle{WorkingDir: dir}}
	}
	record := map[string]interface{}{"session_id": "s1", "runtime": &ChatHistoryAgentRuntime{
		Provider: "claude-code", AgentSessionHandle: handle(claude), ProjectDirID: project,
		OtherAgentSessions: map[string]*ChatHistoryAgentRuntime{
			"codex-cli":  {Provider: "codex-cli", AgentSessionHandle: handle(codex)},
			"cursor-cli": {Provider: "cursor-cli", NativeHandoff: true, AgentSessionHandle: handle(handedOver)},
			"pi-cli":     {Provider: "pi-cli", AgentSessionHandle: handle(outside)},
		},
	}}
	write := func() string {
		path := filepath.Join(t.TempDir(), "session-s1-conversation.json")
		data, _ := json.Marshal(record)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}

	// Linux: renamed out of the way; the nightly job (root) removes it.
	previousOS := cliHostOS
	t.Cleanup(func() { cliHostOS = previousOS })
	cliHostOS = "linux"
	if err := removeChatHistoryConversationAndResume(write()); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{claude, codex} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("runtime %s still in place: %v", dir, err)
		}
		if tombs := retiredRuntimes(v1, dir); len(tombs) != 1 {
			t.Fatalf("runtime %s not renamed for the nightly job: %v", dir, tombs)
		}
	}
	for _, dir := range []string{handedOver, project, outside} {
		if _, err := os.Stat(dir); err != nil {
			t.Fatalf("kept folder %s removed: %v", dir, err)
		}
	}

	// A Mac app (one account): the server removes it itself. The same folder made again (an earlier one is still
	// waiting for the nightly job) gets its own name.
	cliHostOS = "darwin"
	claude = runtime("a")
	if err := removeChatHistoryConversationFile(write()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, errLive := os.Stat(claude)
		if os.IsNotExist(errLive) && len(retiredRuntimes(v1, claude)) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("runtime not removed on darwin: live=%v tombs=%v", errLive, retiredRuntimes(v1, claude))
		}
		time.Sleep(20 * time.Millisecond)
	}

	// A chat whose turn is still running keeps its runtime.
	runningServerAPI = &StreamingAPI{agentCancelFuncs: map[string]context.CancelFunc{"s1": func() {}}}
	claude = runtime("a")
	if err := removeChatHistoryConversationFile(write()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(claude); err != nil {
		t.Fatalf("running chat's runtime removed: %v", err)
	}
}

func retiredRuntimes(v1, dir string) []string {
	matches, _ := filepath.Glob(filepath.Join(v1, deletedChatRuntimePrefix+filepath.Base(dir)+"-*"))
	return matches
}
