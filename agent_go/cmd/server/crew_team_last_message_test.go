package server

import (
	"context"
	"encoding/json"
	storeEvents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	agentevents "github.com/manishiitg/mcpagent/events"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// PLAT-746-926: cached Mac metadata must not bypass a current Private
// choice; tool output and index rewrites must not become message previews.
func TestCrewTeamLastMessageRequiresLiveSharedChat(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	newExternalCrewCommandFixture(t)
	shareCrewUsersForTest(t, externalCommandCrewRoot, "other")
	team := crewTeam{ProjectID: "team", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "other"}}, Agents: crewTeamAgentFixtures("team", map[string]map[string]bool{"other": {"live": true, "private": false, "terminal-private": true, "terminal-live": true}})}
	preview := crewTeamMessagePreview{Typing: true, LastMessage: "Visible update", LastMessageAt: time.Now().UTC().Format(time.RFC3339Nano)}
	person := crewTeamAgentsPerson{UserID: "other", Name: "Colleague"}
	for id, agent := range team.Agents {
		switch agent.Tab {
		case "terminal-private", "terminal-live":
			agent.Kind = "terminal"
		}
		team.Agents[id] = agent
		person.Agents = append(person.Agents, crewTeamAgent{ID: id, Tab: agent.Tab, ChatKey: agent.ChatKey, Name: agent.Tab, Place: "mac", InTeam: agent.InTeam, Activity: "running", lastMessage: preview})
	}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}

	live := crewTeamLiveFor(t.Context(), team, []crewTeamAgentsPerson{person}, "owner")
	seen := false
	for _, row := range live.Agents {
		if row.Tab == "live" {
			seen = row.LastMessage == preview.LastMessage && row.LastMessageAt == preview.LastMessageAt && row.Typing
		} else if row.LastMessage != "" || row.LastMessageAt != "" || row.Typing {
			t.Fatal("private chat metadata leaked")
		}
	}

	// A terminal chat shows only its explicit Team posts (request threads, #2965), never chat text or typing.
	posts := crewTeamActivityPostsFor(team, "owner")
	for _, agent := range person.Agents {
		registered := team.Agents[agent.ID]
		switch registered.Tab {
		case "terminal-private":
			posts.Decisions = append(posts.Decisions, crewTeamActivityPost{Kind: "decision", Line: "Explicit Team decision", AgentID: agent.ID, OwnerID: "other", At: time.Now().UTC()})
		}
	}
	reader := crewTeamAgentMessagePreviews(t.Context(), team, posts, "owner")
	for _, agent := range person.Agents {
		got := reader("other", agent)
		switch team.Agents[agent.ID].Tab {
		case "terminal-private":
			if got.LastMessage != "Explicit Team decision" || got.Typing {
				t.Fatal("terminal preview exposed native text/typing or lost explicit post")
			}
		case "terminal-live":
			// #6242: a native turn's end keeps it in Working now as a time only, never chat text.
			agent.lastWorkedAt = time.Now().UTC()
			if got = reader("other", agent); got.LastMessage != "" || got.Typing || got.LastMessageAt == "" {
				t.Fatalf("native turn end must give a time without text: %+v", got)
			}
		}
	}
	for _, agent := range person.Agents {
		forged := agent
		forged.ChatKey = "forged"
		if got := reader("other", forged); got.LastMessage != "" || got.Typing {
			t.Fatal("chat-key mismatch exposed a preview")
		}
	}
	leaver := team
	stopCrewUsersForTest(t, externalCommandCrewRoot)
	leaver.People = nil
	for _, agent := range person.Agents {
		if got := crewTeamAgentMessagePreviews(t.Context(), leaver, posts, "owner")("other", agent); got.LastMessage != "" || got.Typing {
			t.Fatal("removed member retained live text")
		}
	}
	shareCrewUsersForTest(t, externalCommandCrewRoot, "other")
	off := team
	off.On = false
	if got := crewTeamLiveFor(t.Context(), off, []crewTeamAgentsPerson{person}, "owner"); len(got.Agents) > 0 {
		for _, row := range got.Agents {
			if row.LastMessage != "" || row.Typing {
				t.Fatal("Team-off retained preview")
			}
		}
	}
	if !seen {
		t.Fatal("current Live shared chat preview was not shown")
	}
	raw, _ := json.Marshal(live)
	if strings.Contains(string(raw), `"name":"private"`) {
		t.Fatal("Only-me agent leaked")
	}
	if got := crewTeamMessageLine("example-schedule · update\n\nStarting the check"); got != "Starting the check" {
		t.Fatalf("scheduled preview repeated its title/kind: %q", got)
	}
	now := time.Now().UTC()
	history := []llmtypes.MessageContent{{Role: llmtypes.ChatMessageType("user"), Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: "Hello\n  there API_KEY=fixture-key-value"}}}}
	updated := crewTeamMessagePreviewUpdate(ChatHistorySession{}, chatHistoryPreviewMessages(history), history, now)
	if updated.LastMessageAt == "" || strings.Contains(updated.LastMessage, "fixture-key-value") || strings.Contains(updated.LastMessage, "\n") {
		t.Fatal("message timestamp/redaction/one-line rule failed")
	}
	previous := ChatHistorySession{PreviewMessages: chatHistoryPreviewMessages(history), LastMessageAt: updated.LastMessageAt}
	history = append(history, llmtypes.MessageContent{Role: llmtypes.ChatMessageType("tool"), Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: "private tool output"}}})
	unchanged := crewTeamMessagePreviewUpdate(previous, chatHistoryPreviewMessages(history), history, now.Add(time.Hour))
	if unchanged.LastMessageAt != updated.LastMessageAt || strings.Contains(unchanged.LastMessage, "tool output") {
		t.Fatal("tool-only rewrite changed last visible message")
	}
	old := previous
	old.LastMessageAt = ""
	if got := crewTeamMessagePreviewUpdate(old, chatHistoryPreviewMessages(history), history, now); got.LastMessageAt != "" {
		t.Fatal("old preview invented a timestamp")
	}
	if len([]rune(crewTeamMessageLine(strings.Repeat("界", 100)))) > 80 {
		t.Fatal("preview exceeded Unicode character limit")
	}
	// A real disk-index refresh reparses the transcript without these fields.
	// It must not erase metadata that the turn-save writer already stamped.
	file := localChatHistoryFile{workspacePath: "_system/crew-data/team/builder/conversation/2026-11-13/main-conversation.json", sessionID: "code:project:team", size: 42, modTime: now.Add(time.Hour)}
	parsed := ChatHistorySession{SessionID: file.sessionID, PreviewMessages: previous.PreviewMessages}
	index := newChatHistoryIndex()
	index.Entries[file.workspacePath] = chatHistoryIndexEntry{Session: ChatHistorySession{SessionID: file.sessionID, PreviewMessages: previous.PreviewMessages, LastMessage: updated.LastMessage, LastMessageAt: updated.LastMessageAt}}
	putLocalChatHistoryIndexEntry(&index, file, parsed)
	saved := index.Entries[file.workspacePath].Session
	if saved.LastMessage != updated.LastMessage || saved.LastMessageAt != updated.LastMessageAt {
		t.Fatal("disk refresh erased the turn writer's preview or clock")
	}
	parsed.PreviewMessages = nil
	putLocalChatHistoryIndexEntry(&index, file, parsed)
	if saved := index.Entries[file.workspacePath].Session; saved.LastMessage != "" || saved.LastMessageAt != "" {
		t.Fatal("changed or old content reused a saved preview or invented a clock")
	}

}

// The one-line monitor must use visible assistant content, not a terminal frame,
// tool payload, reasoning stream or child agent. Split deltas redact as one text.
func TestCrewTeamStreamingPreviewExcludesNonChatContent(t *testing.T) {
	now := time.Now().UTC()
	chunk := func(text, source string, delta, tool bool, level int) storeEvents.Event {
		return storeEvents.Event{Type: "streaming_chunk", Timestamp: now, Data: &agentevents.AgentEvent{HierarchyLevel: level, Data: &agentevents.StreamingChunkEvent{Content: text, Source: source, IsDelta: delta, IsToolCall: tool}}}
	}
	rows := []storeEvents.Event{chunk("Checking the page API_", "content", true, false, 0), chunk("KEY=fixture-secret-value", "content", true, false, 0)}
	for _, row := range []storeEvents.Event{chunk("terminal private", "terminal", false, false, 0), chunk("tool private", "content", false, true, 0), chunk("thinking private", "reasoning", false, false, 0), chunk("child private", "content", false, false, 1)} {
		rows = append(rows, row)
	}
	got := crewTeamStreamingPreview(rows)
	if !got.Typing || !strings.HasPrefix(got.LastMessage, "Checking the page") || strings.Contains(got.LastMessage, "fixture-secret-value") || strings.Contains(got.LastMessage, "private") {
		t.Fatalf("unsafe or missing visible preview: %+v", got)
	}
	rows = append(rows, storeEvents.Event{Type: "tool_call_start", Data: &agentevents.AgentEvent{}})
	if crewTeamStreamingPreview(rows).Typing {
		t.Fatal("tool execution falsely says typing")
	}
}

// #7827: the file can still be a turn behind during two quick project sends.
func TestProjectChatLiveReceipts(t *testing.T) {
	const uuid = "8d9e6d7e-0000-4011-acde-0123456789ab"
	// #7833: same question and client nonce from two accounts. Exercise
	// real store attribution after AgentStart has nested the main input.
	store := storeEvents.NewEventStore(64)
	var turns []queuedConversationTurn
	for _, sender := range []string{"first", "second"} {
		id := "project-" + sender + "-" + uuid
		meta := crewPairAttribution(sender, sender, "same", id)
		store.ExpectClientUserMessage("chat", id, "same")
		clear := store.ExpectAgentMessageSender("chat", "wrapped request", meta)
		input := agentevents.NewAgentEvent(agentevents.NewUserMessageEvent(0, "wrapped request", "user"))
		input.HierarchyLevel = 1
		store.AddEvent("chat", storeEvents.Event{Type: "user_message", Timestamp: time.Now(), Data: input})
		clear()
		turns = append(turns, queuedConversationTurn{UserID: "owner", SessionID: "chat", Principal: queuedConversationPrincipal{
			DeliveredMessageSession: "chat", DeliveredMessageUser: "owner", DeliveredMessage: meta,
		}})
	}
	private := turns[0]
	private.Principal.DeliveredMessage = crewPairAttribution("first", "first", "private", "pair-"+uuid)
	doc, _ := json.Marshal(conversationTurnQueueDocument{Turns: append(turns, private)})
	api := StreamingAPI{internalTurnQueueRead: func(context.Context, string) (string, bool, error) { return string(doc), true, nil }}
	records := projectLiveEvents(nil, store.GetEvents("chat", storeEvents.GetEventsOptions{}).Events)
	if len(records) != 2 {
		t.Fatalf("lost nested main messages: %d", len(records))
	}
	encoded, _ := json.Marshal(store.GetEvents("chat", storeEvents.GetEventsOptions{}).Events)
	if err := json.Unmarshal(encoded, &records); err != nil {
		t.Fatal(err)
	}
	for i, viewer := range []string{"first", "second"} {
		chat := projectChatLines(nil, records, viewer)
		if len(chat) != 2 || chat[i].ClientID != "pair-"+uuid || !chat[i].Mine || chat[1-i].ClientID != "" || chat[1-i].Mine || chat[0].Text != "same" || chat[1].Text != "same" {
			t.Fatalf("two senders' receipts crossed: %+v", chat)
		}
		queued := api.projectChatQueue(t.Context(), "owner", "chat", viewer, nil)
		if left := api.projectChatQueue(t.Context(), "owner", "chat", viewer, map[string]bool{chat[i].submission: true}); len(left) != 1 || left[0].SenderLabel == "You" {
			t.Fatal("saved input still present in queue")
		}
		if len(queued) != 2 || queued[i].ID != "pair-"+uuid || queued[1-i].ID == queued[i].ID || queued[i].CanCancel {
			t.Fatalf("wrong queue audience or identity: %+v", queued)
		}
	}
	now := time.Now().UTC()
	question := agentevents.NewUserMessageEvent(0, "internal envelope", "user")
	question.Metadata = crewPairAttribution("other", "Sender", "hello", "project-other-"+uuid)
	rows := []storeEvents.Event{
		{Type: "user_message", Timestamp: now, Data: agentevents.NewAgentEvent(question)},
		{Type: "unified_completion", Timestamp: now.Add(time.Second), Data: &agentevents.AgentEvent{HierarchyLevel: 1, Data: &agentevents.UnifiedCompletionEvent{FinalResult: "internal"}}},
		{Type: "unified_completion", Timestamp: now.Add(2 * time.Second), Data: &agentevents.AgentEvent{Data: &agentevents.UnifiedCompletionEvent{FinalResult: "world"}}},
	}
	for _, viewer := range []string{"other", "peer"} {
		first := projectLiveEvents(nil, rows[:1])
		lines := projectChatLines(nil, first, viewer)
		if len(lines) != 1 || lines[0].Text != "hello" || (lines[0].ClientID == "pair-"+uuid) != (viewer == "other") {
			t.Fatalf("missing attributed input for %s: %+v", viewer, lines)
		}
		// #7829: a saved prompt followed by live work must retain the same
		// activity after reload, without exposing tool payloads or private steps.
		tool := &agentevents.ToolCallStartEvent{ToolName: "lookup", ToolCallID: "internal-id", ToolParams: agentevents.ToolParams{Arguments: "internal arguments"}}
		plan := &agentevents.CodingAgentPlanEvent{CodingAgentPlan: llmtypes.CodingAgentPlan{PlanID: "internal-plan", Items: []llmtypes.CodingAgentPlanItem{{ID: "a", Status: "running", Text: "Check totals"}}}}
		updates := []storeEvents.Event{
			{Type: "tool_call_start", Timestamp: now.Add(time.Millisecond), Data: agentevents.NewAgentEvent(tool)},
			{Type: "tool_call_end", Timestamp: now.Add(2 * time.Millisecond), Data: agentevents.NewAgentEvent(&agentevents.ToolCallEndEvent{ToolName: "lookup", ToolCallID: "internal-id", Result: "internal output"})},
			{Type: "coding_agent_plan", Timestamp: now.Add(3 * time.Millisecond), Data: agentevents.NewAgentEvent(plan)},
			{Type: "streaming_chunk", Timestamp: now.Add(4 * time.Millisecond), Data: agentevents.NewAgentEvent(&agentevents.StreamingChunkEvent{Source: "terminal", Content: "internal terminal"})},
			{Type: "streaming_chunk", Timestamp: now.Add(5 * time.Millisecond), Data: agentevents.NewAgentEvent(&agentevents.StreamingChunkEvent{Source: "transcript", Content: "Checking totals"})},
		}
		for i := range updates {
			updates[i].SessionID = "chat"
			updates[i].ExecutionKind = "main_agent"
			updates[i].ExecutionID = "main:chat"
			updates[i].Data.HierarchyLevel = 3
		}
		child := storeEvents.Event{Type: "streaming_chunk", Timestamp: now.Add(6 * time.Millisecond), SessionID: "chat", ExecutionID: "child", ExecutionKind: "agent", Data: agentevents.NewAgentEvent(&agentevents.StreamingChunkEvent{Source: "transcript", Content: "internal child"})}
		updates = append(updates, child)
		if preview := teamVisibleReply(updates, strings.TrimSpace, "chat"); preview.LastMessage != "Checking totals" {
			t.Fatal("missing main stream or included a child stream")
		}
		tail := projectLiveEvents(first, append(updates, rows[1:]...))
		all := joinProjectLiveLines(lines, projectChatLines(nil, tail, viewer))
		if len(all) != 2 || all[1].Text != "world" {
			t.Fatalf("stale answer or duplicate: %+v", all)
		}
		if n := attachProjectActivity(all, first, tail); n != 4 {
			t.Fatalf("visible work: %+v", all)
		}
		got, _ := json.Marshal(all)
		restored := projectChatLines(nil, append(first, tail...), viewer)
		attachProjectActivity(restored, append(first, tail...))
		want, _ := json.Marshal(restored)
		if string(got) != string(want) || strings.Contains(string(got), "internal") || !strings.Contains(string(got), "Checking totals") || !strings.Contains(string(got), "Check totals") || !strings.Contains(string(got), "lookup") || (viewer == "peer" && strings.Contains(string(got), uuid)) {
			t.Fatalf("live/restored activity or visibility mismatch: %s / %s", got, want)
		}
		if again := projectLiveEvents(append(first, tail...), rows); len(again) != 0 {
			t.Fatal("saved turn repeated")
		}
		saved := []projectChatLine{{Role: "user", Text: "hello"}, {Role: "assistant", Text: "world"}}
		if merged := joinProjectLiveLines(saved, all); len(merged) != 2 || merged[0].Sender != "Sender" {
			t.Fatal("model snapshot duplicated the live turn")
		}
	}
}
