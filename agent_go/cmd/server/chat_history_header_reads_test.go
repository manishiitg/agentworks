package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/terminals"
	"github.com/manishiitg/coding-agent-loop/workspace/chatlog"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/spf13/viper"
)

func TestChatHistoryRuntimeAndSnapshotsUseHeaderOnlyWithoutReadingLog(t *testing.T) {
	docs := t.TempDir()
	t.Setenv("WORKSPACE_DOCS_PATH", docs)
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	priorDocs := viper.Get("docs-dir")
	viper.Set("docs-dir", docs)
	t.Cleanup(func() { viper.Set("docs-dir", priorDocs) })
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","role":"creator"}]}`)

	const root = "Workflow/example"
	const session = "header-only-meta-test"
	relPath := root + "/builder/conversation/2026-12-06/" + chatHistoryConversationFileName(session)
	local := filepath.Join(docs, filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(local), 0o700); err != nil {
		t.Fatal(err)
	}

	rawDoc, err := json.Marshal(map[string]interface{}{
		"session_id": session,
		"user_id":    "owner",
		"agent_mode": "multi-agent",
		"runtime": &ChatHistoryAgentRuntime{
			Kind:              "coding_agent",
			Provider:          "claude-code",
			ExternalSessionID: "native-hdr-1",
			WorkspacePath:     root,
		},
		"terminal_snapshots": []terminals.Snapshot{
			{TerminalID: "term-1", DisplayTitle: "shell", Content: "$ echo ok\nok"},
		},
		"conversation_history": []llmtypes.MessageContent{
			llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "hello"),
			llmtypes.TextPart(llmtypes.ChatMessageTypeAI, "world"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := chatlog.Save(local, rawDoc); err != nil {
		t.Fatal(err)
	}

	// Remove the .history.jsonl log file to prove metadata/runtime/terminal_snapshots
	// reads never touch or load the transcript log.
	if err := os.Remove(chatlog.HistoryLogPath(local)); err != nil {
		t.Fatal(err)
	}

	readsBefore := chatHistoryHeaderReadBatch.reads.Load()

	rt, ok, err := ReadChatHistoryRuntimeForSession("owner", session, root)
	if err != nil || !ok || rt == nil || rt.ExternalSessionID != "native-hdr-1" {
		t.Fatalf("ReadChatHistoryRuntimeForSession failed without .history.jsonl: rt=%+v ok=%v err=%v", rt, ok, err)
	}
	rtPath, ok, err := ReadChatHistoryRuntimeFromPath("owner", relPath)
	if err != nil || !ok || rtPath == nil || rtPath.ExternalSessionID != "native-hdr-1" {
		t.Fatalf("ReadChatHistoryRuntimeFromPath failed without .history.jsonl: rt=%+v ok=%v err=%v", rtPath, ok, err)
	}
	snaps, ok, err := ReadChatHistoryTerminalSnapshotsForSession("owner", session, root)
	if err != nil || !ok || len(snaps) != 1 || snaps[0].TerminalID != "term-1" {
		t.Fatalf("ReadChatHistoryTerminalSnapshotsForSession failed without .history.jsonl: snaps=%+v ok=%v err=%v", snaps, ok, err)
	}
	snapsPath, ok, err := ReadChatHistoryTerminalSnapshotsFromPath("owner", relPath)
	if err != nil || !ok || len(snapsPath) != 1 || snapsPath[0].TerminalID != "term-1" {
		t.Fatalf("ReadChatHistoryTerminalSnapshotsFromPath failed without .history.jsonl: snaps=%+v ok=%v err=%v", snapsPath, ok, err)
	}
	if digest := queuedSteerNativeBinding(queuedConversationTurn{
		UserID:    "owner",
		SessionID: session,
		Request:   QueryRequest{SelectedFolder: root},
	}); digest == "" {
		t.Fatal("queuedSteerNativeBinding returned empty digest without .history.jsonl")
	}

	if got := chatHistoryHeaderReadBatch.reads.Load() - readsBefore; got < 5 {
		t.Fatalf("expected at least 5 header-only reads recorded, got %d", got)
	}
}
