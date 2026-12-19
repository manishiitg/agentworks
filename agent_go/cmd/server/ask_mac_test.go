package server

import (
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"testing"
	"time"
)

func TestMacSideScopedReceipt(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	main := ProductConversationRecord{ConversationKey: "project:chat:agent", SessionID: "main"}
	path, e := macSidePath("owner", main, "one", "request")
	if e != nil {
		t.Fatal(e)
	}
	now := time.Now().UTC()
	if e := saveMacSide(path, macSideReceipt{Started: now, Answer: "ok"}); e != nil {
		t.Fatal(e)
	}
	for _, other := range [][2]string{{"one", "other"}, {"two", "request"}} {
		p, e := macSidePath("owner", main, other[0], other[1])
		if e != nil {
			t.Fatal(e)
		}
		if _, found := macSideResult(p, time.Time{}, 0); found {
			t.Fatal("crossed submission")
		}
	}
	got, ok := macSideResult(path, time.Time{}, 0)
	if !ok || got["messages"].([]codeTurnItem)[0].Text != "ok" || got["working"] != false {
		t.Fatal("missing reply")
	}
	got, _ = macSideResult(path, now.Add(time.Second), 0)
	if got["messages"].([]codeTurnItem)[0].Text == "ok" {
		t.Fatal("old share exposed")
	}
	got, _ = macSideResult(path, time.Time{}, 1)
	if len(got["messages"].([]codeTurnItem)) != 0 {
		t.Fatal("repeated reply")
	}
}
func TestMacSideHistoryNoTools(t *testing.T) {
	h := []llmtypes.MessageContent{llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "token: omitted"), llmtypes.TextPart(llmtypes.ChatMessageTypeAI, "answer"), {Role: llmtypes.ChatMessageTypeTool, Parts: []llmtypes.ContentPart{llmtypes.ToolCallResponse{Content: "omit me"}}}}
	if got := macSideHistory(h); len(got) != 1 || got[0].Parts[0].(llmtypes.TextContent).Text != "No background available." {
		t.Fatal("copied unsafe history")
	}
}
