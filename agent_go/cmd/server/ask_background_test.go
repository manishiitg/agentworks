package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

func TestAskMainTailOnlyDirectProse(t *testing.T) {
	var h []llmtypes.MessageContent
	pair := func(q, a string) {
		h = append(h, llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, q), llmtypes.TextPart(llmtypes.ChatMessageTypeAI, a))
	}
	for i := 0; i < 16; i++ {
		pair(fmt.Sprintf("Question %d", i), "Done")
	}
	h = append(h, llmtypes.MessageContent{Role: llmtypes.ChatMessageTypeTool, Parts: []llmtypes.ContentPart{llmtypes.ToolCallResponse{Content: "omit me"}}})
	pair("password: omit me", "omit me")
	pair("Did it work", "token=omit")
	pair("[Agent message from another person]", "omit me")
	pair("Check this\nattached file", "omit me")
	pair("unfinished", "")
	tail := askMainTail(h)
	raw, _ := json.Marshal(tail)
	if len(tail) != 12 || tail[0].Question != "Question 4" || tail[11].Question != "Question 15" || strings.Contains(string(raw), "omit") {
		t.Fatal("unsafe or incorrect window")
	}
}

func TestAskBackgroundIsBoundAndWriteOnce(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	b := askBackground{Owner: "maker", Asker: "sender", Inbox: "inbox", Key: "project:chat:ask-v2-1", Session: "ask", Source: "org_ask"}
	main := ProductConversationRecord{ConversationKey: "project:chat:main", SessionID: "main"}
	prior := []agentMessage{{Text: "Earlier question", Delivery: "delivered"}, {Text: "Not delivered", Delivery: "pending"}}
	if _, err := ensureAskBackground(b, main, prior); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureAskBackground(b, main, nil); err != nil {
		t.Fatal(err)
	}
	got, err := readAskBackground(b.Owner, b.Key, b.Session)
	if err != nil || len(got.Prior) != 1 || got.Prior[0] != "Earlier question" {
		t.Fatal("background lost or changed")
	}
	b.Asker = "stranger"
	if _, err := ensureAskBackground(b, main, nil); err == nil {
		t.Fatal("changed sender accepted")
	}
	if _, err := readAskBackground("another", b.Key, b.Session); err == nil {
		t.Fatal("another owner could read snapshot")
	}
}

func TestAskStampedTailRejectsOtherSpeakers(t *testing.T) {
	var events []codeChatEventRecord
	for _, source := range []string{"", "team_pair", "agent_message", "owner_app"} {
		var q codeChatEventRecord
		q.Type = "user_message"
		q.ExecutionID = "turn" + source
		q.Data.Data.Metadata.Source = source
		q.Data.Data.Content = "Question"
		a := q
		a.Type = "unified_completion"
		a.Data.Data.FinalResult = "Answer"
		events = append(events, q, a)
	}
	if got := askStampedTail("owner", events); len(got) != 1 {
		t.Fatal("wrong speakers")
	}
}
