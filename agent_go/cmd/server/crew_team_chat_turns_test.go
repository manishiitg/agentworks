package server

import (
	"net/http"
	"strings"
	"testing"
	"time"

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
		llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "<bash-input>agentworks attach</bash-input>"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "<bash-stdout>attached</bash-stdout><bash-stderr></bash-stderr>"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "Base directory for this skill: /example/skills/crew"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "[Request interrupted by user for tool use]"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeAI, "Run the stop command."),
	}
	day := func(d int) time.Time { return time.Date(2026, 11, d, 9, 0, 0, 0, time.UTC) }
	times := make([]time.Time, len(history))
	for i := range times {
		times[i] = day(map[bool]int{true: 24, false: 22}[i >= 11])
	}
	lines, turns := chatHistoryLines(history), crewTeamChatTurns(history, times)
	if len(turns) != 3 {
		t.Fatalf("want 3 turns (CLI notices, shell rows, skill text, a pasted screenshot and tool rows start none), got %d", len(turns))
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
	if last, err := crewTeamChatRange(turns, -1, 0, crewTeamChatWindow{}); err != nil || len(last) != 1 || last[0].Turn != 3 {
		t.Fatalf("from=-1 is not the newest turn: %+v %v", last, err)
	}
	if full, err := crewTeamChatTurnText(lines, turns, 1, 0); err != nil || !strings.Contains(full.Text, "deploy log ok") {
		t.Fatalf("a whole turn lacks its tool results: %+v %v", full, err)
	}
	found, err := crewTeamChatSearch(lines, turns, "stop|ledger", true, crewTeamChatWindow{})
	if err != nil || len(found.Matches) != 2 || found.Matches[0].Turn != 3 || found.Matches[1].Turn != 1 {
		t.Fatalf("regex search: %+v %v", found, err)
	}
	// "What did they decide in the last X days": each request has its time, and a short answer ("yes, do it") shows
	// the end of the reply it answered.
	since, err := crewTeamChatTime("2026-11-23", day(30))
	if err != nil {
		t.Fatal(err)
	}
	if list, _ := crewTeamChatRequests(turns, crewTeamChatWindow{since: since}); len(list) != 1 || list[0].Turn != 3 || list[0].At != "2026-11-24T09:00:00Z" || list[0].Before != "Checked." {
		t.Fatalf("requests since a date: %+v", list)
	}
	if week, _ := crewTeamChatTime("7d", day(30)); !week.Equal(day(23)) {
		t.Fatalf("7d back from the 30th is %v", week)
	}
	// Live (30 Nov): a bad regex or an offset past the turn's end came back as an access refusal, or as page one.
	if _, err = crewTeamChatSearch(lines, turns, "(", true, crewTeamChatWindow{}); crewTeamChatReadStatus(err) != http.StatusBadRequest {
		t.Fatalf("bad regex: %v", err)
	}
	if _, err = crewTeamChatTurnText(lines, turns, 1, 1<<20); crewTeamChatReadStatus(err) != http.StatusBadRequest {
		t.Fatalf("offset past the end: %v", err)
	}
}
