package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/slots"
	mcpagent "github.com/manishiitg/mcpagent/agent"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// #7108: deleting a chat removes the CLI runtime folders its coding agents ran in, at once on a server too (owner,
// 11 Dec), and nothing else: not a folder handed over from another chat, not a project folder, not a runtime outside
// this server's state roots, not a chat whose turn is still running. A slot's folder is removed as that slot first.
func TestDeletedChatRetiresItsRuntimeFolders(t *testing.T) {
	state := t.TempDir()
	t.Setenv("AGENTWORKS_STATE_ROOT", state)
	slotRoot := filepath.Join(t.TempDir(), "slots", "state")
	config := filepath.Join(t.TempDir(), "slotctl.json")
	if err := os.WriteFile(config, []byte(fmt.Sprintf(`{"slot_prefix":"slot","slot_state_root":%q}`, slotRoot)), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(slots.EnvConfig, config)
	previousAPI, previousOS, previousSlotRemove := runningServerAPI, cliHostOS, removeChatRuntimeAsSlot
	t.Cleanup(func() {
		runningServerAPI, cliHostOS, removeChatRuntimeAsSlot = previousAPI, previousOS, previousSlotRemove
	})
	runningServerAPI = nil
	cliHostOS = "linux"

	var slotCalls sync.Map // tomb -> slot
	slotPassFails := false
	removeChatRuntimeAsSlot = func(_ context.Context, slot, tomb string) error {
		slotCalls.Store(tomb, slot)
		if slotPassFails {
			return fmt.Errorf("slot pass failed")
		}
		return os.RemoveAll(tomb)
	}

	runtimeIn := func(stateRoot, c string) string {
		dir := filepath.Join(stateRoot, "cli-runtimes", "v1", strings.Repeat(c, 64))
		if err := os.MkdirAll(filepath.Join(dir, ".sandbox-cache", "cli-home", "claude-code", ".claude"), 0o700); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	runtime := func(c string) string { return runtimeIn(state, c) }
	claude, codex, handedOver := runtime("a"), runtime("b"), runtime("c")
	slotRuntime := runtimeIn(filepath.Join(slotRoot, "slot01"), "e")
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
			"muse-cli":   {Provider: "muse-cli", AgentSessionHandle: handle(slotRuntime)},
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
	waitGone := func(dir string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			_, errLive := os.Stat(dir)
			tombs := retiredRuntimes(filepath.Dir(dir), dir)
			if os.IsNotExist(errLive) && len(tombs) == 0 {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("runtime %s not removed: live=%v tombs=%v", dir, errLive, tombs)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	// A server (Linux): app-state folders by the server, the slot's folder as that slot; all gone at once.
	if err := removeChatHistoryConversationAndResume(write()); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{claude, codex, slotRuntime} {
		waitGone(dir)
	}
	calls := 0
	slotCalls.Range(func(tomb, slot any) bool {
		calls++
		if slot != "slot01" || filepath.Dir(tomb.(string)) != filepath.Dir(slotRuntime) {
			t.Fatalf("slot pass ran as %v on %v", slot, tomb)
		}
		return true
	})
	if calls != 1 {
		t.Fatalf("slot pass calls = %d, want 1", calls)
	}
	for _, dir := range []string{handedOver, project, outside} {
		if _, err := os.Stat(dir); err != nil {
			t.Fatalf("kept folder %s removed: %v", dir, err)
		}
	}

	// The slot pass fails but the server can remove what is left: still gone.
	slotPassFails = true
	slotRuntime = runtimeIn(filepath.Join(slotRoot, "slot01"), "e")
	if err := removeChatHistoryConversationFile(write()); err != nil {
		t.Fatal(err)
	}
	waitGone(slotRuntime)

	// A Mac app (one account): the server removes it itself.
	cliHostOS = "darwin"
	claude = runtime("a")
	if err := removeChatHistoryConversationFile(write()); err != nil {
		t.Fatal(err)
	}
	waitGone(claude)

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

// The "older than N days" sweep of the central chat history removes an old transcript but never its runtime
// folders: a Work chat's central copy stops updating while its project copy keeps using the same runtime.
func TestOldCentralChatCopySweepKeepsRuntimeFolders(t *testing.T) {
	state := t.TempDir()
	t.Setenv("AGENTWORKS_STATE_ROOT", state)
	docsRoot := t.TempDir()
	t.Setenv("WORKSPACE_DOCS_PATH", docsRoot)
	previousAPI, previousOS := runningServerAPI, cliHostOS
	t.Cleanup(func() { runningServerAPI, cliHostOS = previousAPI, previousOS })
	runningServerAPI = nil
	cliHostOS = "linux"

	live := filepath.Join(state, "cli-runtimes", "v1", strings.Repeat("a", 64))
	if err := os.MkdirAll(live, 0o700); err != nil {
		t.Fatal(err)
	}
	userID := "sweep-user"
	dateDir := filepath.Join(docsRoot, "_users", userID, "chat_history", "2026-01-02")
	if err := os.MkdirAll(dateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	central := filepath.Join(dateDir, "session-s1-conversation.json")
	old := time.Now().AddDate(0, 0, -90).UTC().Format(time.RFC3339)
	data, _ := json.Marshal(map[string]interface{}{
		"session_id":           "s1",
		"updated_at":           old,
		"conversation_history": []map[string]string{{"role": "user", "content": "hi"}},
		"runtime": &ChatHistoryAgentRuntime{Provider: "claude-code", AgentSessionHandle: &mcpagent.AgentSessionHandle{
			Provider: llmtypes.CodingProviderSessionHandle{WorkingDir: live},
		}},
	})
	if err := os.WriteFile(central, data, 0o600); err != nil {
		t.Fatal(err)
	}

	result, err := DeleteChatHistoryOlderThan(userID, 30, "")
	if err != nil {
		t.Fatal(err)
	}
	if result.DeletedCount != 1 {
		t.Fatalf("deleted %d transcripts, want 1", result.DeletedCount)
	}
	if _, err := os.Stat(central); !os.IsNotExist(err) {
		t.Fatalf("old central transcript kept: %v", err)
	}
	time.Sleep(100 * time.Millisecond) // a retire would remove in the background
	if _, err := os.Stat(live); err != nil {
		t.Fatalf("live chat's runtime folder removed by the sweep: %v", err)
	}
	if tombs := retiredRuntimes(filepath.Dir(live), live); len(tombs) != 0 {
		t.Fatalf("runtime retired by the sweep: %v", tombs)
	}
}

func retiredRuntimes(v1, dir string) []string {
	matches, _ := filepath.Glob(filepath.Join(v1, deletedChatRuntimePrefix+filepath.Base(dir)+"-*"))
	return matches
}
