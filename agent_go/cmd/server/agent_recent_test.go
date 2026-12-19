package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/workspace/chatlog"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// #3532: another agent reads this chat's recent items. A tool call carries its own result, secret values in tool
// output are blanked, and the default is the last 5 items.
func TestAgentRecentItemsPairsToolResultsAndBlanksSecrets(t *testing.T) {
	history := []llmtypes.MessageContent{
		{Role: llmtypes.ChatMessageTypeSystem, Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: "system prompt"}}},
	}
	for i := 0; i < 6; i++ {
		history = append(history, llmtypes.MessageContent{Role: llmtypes.ChatMessageTypeHuman, Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: "older ask"}}})
	}
	history = append(history,
		llmtypes.MessageContent{Role: llmtypes.ChatMessageTypeAI, Parts: []llmtypes.ContentPart{
			llmtypes.TextContent{Text: "Deploying now."},
			llmtypes.ToolCall{ID: "call-1", Type: "function", FunctionCall: &llmtypes.FunctionCall{Name: "bash", Arguments: `{"command":"./deploy.sh"}`}},
		}},
		llmtypes.MessageContent{Role: llmtypes.ChatMessageTypeTool, Parts: []llmtypes.ContentPart{
			llmtypes.ToolCallResponse{ToolCallID: "call-1", Name: "bash", Content: "failed: API_KEY=fixture-key rejected", IsError: true},
		}},
	)
	items := agentRecentItems(history, 0)
	if len(items) != agentRecentDefault {
		t.Fatalf("items = %d, want the default %d", len(items), agentRecentDefault)
	}
	last := items[len(items)-1]
	if last.Role != "tool" || !strings.Contains(last.Text, "deploy.sh") || !last.Error || last.Result == "" {
		t.Fatalf("last item = %+v, want the bash call with its failed result", last)
	}
	if strings.Contains(last.Result, "fixture-key") {
		t.Fatalf("secret value reached another agent: %q", last.Result)
	}
	if got := agentRecentItems(history, 100); len(got) != 8 {
		t.Fatalf("asking for more returned %d items, want all 8 visible items", len(got))
	}
	// #9122: agent status reads the saved file and decodes only the newest messages it needs, with the same items.
	data, err := json.Marshal(map[string]any{"conversation_history": history})
	if err != nil {
		t.Fatal(err)
	}
	fromFile, total, decoded, complete, err := agentRecentItemsFromJSON(data, 0)
	if err != nil || !complete {
		t.Fatal(err, complete)
	}
	if !reflect.DeepEqual(fromFile, items) {
		t.Fatalf("items from the saved file = %+v, want %+v", fromFile, items)
	}
	if total != len(history) || decoded >= total {
		t.Fatalf("decoded %d of %d messages, want only the newest few", decoded, total)
	}
	if all, _, decodedAll, _, _ := agentRecentItemsFromJSON(data, 100); len(all) != 8 || decodedAll != total {
		t.Fatalf("asking for more from the file returned %d items after %d decodes, want 8 after %d", len(all), decodedAll, total)
	}

	// Agent status read a 23 MB chat whole to show five items (health check 19 Dec): the header's recent tail answers
	// with the same items from a small fraction of the bytes, and says when it ran out so the caller reads the record.
	long := []llmtypes.MessageContent{}
	for i := 0; i < 1000; i++ {
		long = append(long, llmtypes.MessageContent{Role: llmtypes.ChatMessageTypeHuman, Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: strings.Repeat("older ask ", 100)}}})
	}
	long = append(long, history[1:]...)
	saved, err := json.Marshal(map[string]any{"session_id": "s", "conversation_history": long})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "builder", "conversation", "session-s-conversation.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := chatlog.Save(path, saved); err != nil {
		t.Fatal(err)
	}
	header, err := chatlog.LoadHeader(path)
	if err != nil {
		t.Fatal(err)
	}
	full, err := chatlog.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(header)*10 > len(full) {
		t.Fatalf("header is %d bytes of %d: not a small tail", len(header), len(full))
	}
	fromHeader, headerTotal, _, headerComplete, err := agentRecentItemsFromJSON(header, 0)
	fromFull, _, _, _, fullErr := agentRecentItemsFromJSON(full, 0)
	if err != nil || fullErr != nil || !headerComplete || headerTotal != len(long) || !reflect.DeepEqual(fromHeader, fromFull) {
		t.Fatalf("header items = %+v (total %d, complete %v, %v), want %+v", fromHeader, headerTotal, headerComplete, err, fromFull)
	}
	if _, _, _, more, err := agentRecentItemsFromJSON(header, agentRecentMax); err != nil || more {
		t.Fatalf("a tail that runs out before %d items must ask for the whole record (complete=%v, %v)", agentRecentMax, more, err)
	}
}
