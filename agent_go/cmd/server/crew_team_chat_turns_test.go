package server

import (
	"strings"
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// A teammate's chat is read by turn (owner, 30 Nov): reading "what is it working on" one saved row at a time took
// six calls on a 2,225-row chat, because one exchange is many rows (model steps and empty tool-result rows).
func TestCrewTeamChatReadsByTurn(t *testing.T) {
	call := func(id, name string) llmtypes.MessageContent {
		return llmtypes.MessageContent{Role: llmtypes.ChatMessageTypeAI, Parts: []llmtypes.ContentPart{llmtypes.ToolCall{ID: id, Type: "function", FunctionCall: &llmtypes.FunctionCall{Name: name, Arguments: `{"cmd":"ls"}`}}}}
	}
	result := func(id string) llmtypes.MessageContent {
		return llmtypes.MessageContent{Role: llmtypes.ChatMessageTypeTool, Parts: []llmtypes.ContentPart{llmtypes.ToolCallResponse{ToolCallID: id, Name: "Bash", Content: "deploy log ok"}}}
	}
	history := []llmtypes.MessageContent{
		llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "why does Costs show only my costs"),
		call("1", "Bash"), result("1"), call("2", "Bash"), result("2"), call("3", "Read"), result("3"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeAI, "It reads only this Mac's ledger."),
		llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "<task-notification>done</task-notification>"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "AgentWorks message from reviewer.\n<<<BEGIN msg-1>>>\nplease check\n<<<END msg-1>>>"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeAI, "Checked."),
		llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "how do I stop the local server"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "[Image: original 2644x1862, displayed at 2296x1617. Multiply coordinates by 1.15 to map to original image.]"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeAI, "Run the stop command."),
	}
	lines, turns := chatHistoryLines(history), crewTeamChatTurns(history)
	if len(turns) != 3 {
		t.Fatalf("want 3 turns (a CLI notice, a pasted screenshot and tool rows start none), got %d", len(turns))
	}
	if v := turns[0].view(1); v.From != "person" || v.Tools != "Bash ×2, Read ×1" || v.Reply != "It reads only this Mac's ledger." {
		t.Fatalf("first turn summary: %+v", v)
	}
	if !turns[1].agent {
		t.Fatal("an agent's delivered message read as the person's request")
	}
	now, requests := crewTeamChatOverview(turns)
	if len(now) != 3 || len(requests) != 2 || requests[0].Turn != 1 || requests[1].Turn != 3 {
		t.Fatalf("overview: now=%d requests=%+v", len(now), requests)
	}
	if last, err := crewTeamChatRange(turns, -1, 0); err != nil || len(last) != 1 || last[0].Turn != 3 {
		t.Fatalf("from=-1 is not the newest turn: %+v %v", last, err)
	}
	if full, err := crewTeamChatTurnText(lines, turns, 1, 0); err != nil || !strings.Contains(full.Text, "deploy log ok") {
		t.Fatalf("a whole turn lacks its tool results: %+v %v", full, err)
	}
	found, err := crewTeamChatSearch(lines, turns, "stop|ledger", true)
	if err != nil || len(found.Matches) != 2 || found.Matches[0].Turn != 3 || found.Matches[1].Turn != 1 {
		t.Fatalf("regex search: %+v %v", found, err)
	}
}
