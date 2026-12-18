package server

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/mcpagent/toolguard"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// A worker chat's question goes to its parent, not the person (#5592): only a turn its own parent's message
// started counts; the person's own turn, another chat's message or a chat with Worker off asks the person as before.
func TestWorkerTurnOnlyFromParent(t *testing.T) {
	off, on := false, true
	tab := func(parent string, worker *bool) chatContextTab {
		return chatContextTab{Identity: ProductAgentIdentity{Name: "tests", ForkedFrom: parent, Worker: worker}, Record: ProductConversationRecord{ConversationKey: "chat-child"}}
	}
	delivered := func(sender, user string) context.Context {
		return context.WithValue(context.Background(), deliveredAgentMessageKey{}, map[string]interface{}{"source": "agent_message", "sender_chat_key": sender, "sender_user_id": user, "sender_label": "Release planner", "agent_message_inbox": "inbox-1"})
	}
	cases := []struct {
		name   string
		ctx    context.Context
		tab    chatContextTab
		worker bool
	}{
		{"parent's message", delivered("chat-parent", "owner"), tab("chat-parent", &on), true},
		{"person's own turn", context.Background(), tab("chat-parent", &on), false},
		{"another chat's message", delivered("chat-other", "owner"), tab("chat-parent", &on), false},
		{"another person's chat with the same key", delivered("chat-parent", "teammate"), tab("chat-parent", &on), false},
		{"worker turned off", delivered("chat-parent", "owner"), tab("chat-parent", &off), false},
		// Existing sub-chats with Worker unset (nil) default to worker ON (owner, 8 Dec); explicit false turns it off.
		{"legacy sub-chat nil worker defaults ON", delivered("chat-parent", "owner"), tab("chat-parent", nil), true},
		{"no parent", delivered("chat-parent", "owner"), tab("", &on), false},
		{"no parent nil worker", delivered("chat-parent", "owner"), tab("", nil), false},
	}
	for _, c := range cases {
		w, ok := workerTurnFor(c.ctx, "owner", "session", c.tab)
		if ok != c.worker {
			t.Fatalf("%s: worker=%t, want %t", c.name, ok, c.worker)
		}
		if ok && (w.Inbox != "inbox-1" || w.ParentName != "Release planner") {
			t.Fatalf("%s: got %+v", c.name, w)
		}
	}
}

// In a worker turn a question is sent to the parent's inbox and the agent is told to wait; the chat does not show
// "Needs you" for it, and the parent's next message closes the card. An approval is declined at once.
func TestWorkerQuestionWaitsOnParentNotPerson(t *testing.T) {
	session := "chat-worker-question"
	api := &StreamingAPI{eventStore: events.NewEventStore(100)}
	var sent []map[string]interface{}
	var kinds []string
	workerSenders.Store(session, &agentSendHolder{send: func(ctx context.Context, args map[string]interface{}) (string, error) {
		sent, kinds = append(sent, args), append(kinds, workerSendKind(ctx))
		return "{}", nil
	}})
	defer workerSenders.Delete(session)
	w := workerTurn{Owner: "owner", ChatKey: "chat-child", Name: "tests", ParentKey: "chat-parent", ParentName: "Release planner", Inbox: "inbox-worker-question"}
	end := api.markWorkerTurn(session, w)
	defer end()

	question := map[string]interface{}{"native_request_kind": "question", "questions": []interface{}{map[string]interface{}{"id": "q1", "question": "Which branch?", "options": []interface{}{map[string]interface{}{"label": "main"}, map[string]interface{}{"label": "dev"}}}}}
	_, err := api.waitForCodingAgentClarification(context.Background(), session, "claude-code", question)
	text, redirected := llmtypes.HostRedirectText(err)
	if !redirected || !strings.Contains(text, "Release planner") {
		t.Fatalf("the agent should be told its parent has the question, got %v", err)
	}
	if len(sent) != 1 || sent[0]["inbox_id"] != w.Inbox || kinds[0] != workerSendQuestion || !strings.Contains(sent[0]["message"].(string), "Which branch?") {
		t.Fatalf("the question should go to the parent's inbox, got %v %v", sent, kinds)
	}
	if _, _, waiting := api.pendingCodingAgentQuestion(session); waiting {
		t.Fatal("a forwarded question must not make the chat Needs you")
	}
	if got := api.workerAwaitingParent(session); got != w.ParentName {
		t.Fatalf("the chat should show it waits on its parent, got %q", got)
	}

	approval := map[string]interface{}{"native_request_kind": "command_approval", "questions": []interface{}{map[string]interface{}{"id": "command_permission", "question": "Run rm?", "options": []interface{}{map[string]interface{}{"label": "Deny"}, map[string]interface{}{"label": "Allow"}}}}}
	if _, err := api.waitForCodingAgentClarification(context.Background(), session, "claude-code", approval); err == nil {
		t.Fatal("an approval in a worker turn is declined")
	} else if text, ok := llmtypes.HostRedirectText(err); !ok || !strings.Contains(text, "Not approved") {
		t.Fatalf("got %v", err)
	}
	if len(sent) != 1 {
		t.Fatalf("an approval is not sent to the parent, got %d sends", len(sent))
	}

	api.markWorkerTurn(session, w)() // the parent's answer starts the next worker turn
	api.codingAgentClarificationsMu.Lock()
	open := 0
	for _, p := range api.codingAgentClarifications {
		if p.sessionID == session {
			open++
		}
	}
	api.codingAgentClarificationsMu.Unlock()
	if open != 0 {
		t.Fatalf("the parent's answer should close the worker's card, %d still open", open)
	}
	if got := api.workerAwaitingParent(session); got != "" {
		t.Fatalf("after the parent answers the chat no longer waits on it, got %q", got)
	}
}

// The task waits on the parent while its worker's question is unanswered, so it neither wakes the worker nor
// alerts the person; once the parent writes back it is in progress again.
func TestWorkerQuestionTaskAwaitsParent(t *testing.T) {
	c := agentConversation{ID: "inbox-await", Messages: []agentMessage{
		{ID: "task", From: 0, Sequence: 1, MessageType: "request", Delivery: "delivered"},
		{ID: "question", From: 1, Sequence: 2, MessageType: "notification", ReplyStatus: "in_progress", WorkerQuestion: true},
	}}
	if state, _ := agentTaskState(c, c.Messages[0], c.Messages[1].SentAt); state != agentTaskAwaitingParent {
		t.Fatalf("state=%q, want %q", state, agentTaskAwaitingParent)
	}
	c.Messages = append(c.Messages, agentMessage{ID: "answer", From: 0, Sequence: 3, MessageType: "notification", ReplyStatus: "done"})
	if state, _ := agentTaskState(c, c.Messages[0], c.Messages[1].SentAt); state != "in_progress" {
		t.Fatalf("after the parent's answer state=%q, want in_progress", state)
	}
}

// A worker can't ask the person itself, also through call_tool; replying to its parent still runs.
func TestWorkerGuardRefusesAskingThePerson(t *testing.T) {
	session := "chat-worker-guard"
	end := (&StreamingAPI{}).markWorkerTurn(session, workerTurn{ParentName: "Release planner", Inbox: "inbox-guard"})
	defer end()
	cases := []struct {
		name    string
		call    toolguard.Call
		refused bool
	}{
		{"ask the person", toolguard.Call{SessionID: session, Kind: toolguard.KindCustom, Tool: "messages", Args: map[string]any{"action": "send", "target": "person:owner"}}, true},
		{"ask the person through call_tool", toolguard.Call{SessionID: session, Kind: toolguard.KindVirtual, Tool: "call_tool", Args: map[string]any{"tool_name": "messages", "arguments": map[string]any{"action": "send", "target": "person:owner"}}}, true},
		{"ping the person", toolguard.Call{SessionID: session, Kind: toolguard.KindCustom, Tool: "messages", Args: map[string]any{"action": "ping_person"}}, true},
		{"human feedback", toolguard.Call{SessionID: session, Kind: toolguard.KindVirtual, Tool: "human_feedback"}, true},
		{"reply to the parent", toolguard.Call{SessionID: session, Kind: toolguard.KindCustom, Tool: "messages", Args: map[string]any{"action": "send", "inbox_id": "inbox-guard"}}, false},
		{"another chat asks the person", toolguard.Call{SessionID: "chat-other", Kind: toolguard.KindCustom, Tool: "messages", Args: map[string]any{"action": "send", "target": "person:owner"}}, false},
	}
	for _, c := range cases {
		if refused := serverToolGuard(context.Background(), c.call).Stub; refused != c.refused {
			t.Fatalf("%s: refused=%t, want %t", c.name, refused, c.refused)
		}
	}
}

// Live test (#5592): the parent's answer to a worker question was stored quietly because it was sent as a progress
// update, the question read "no reply needed", and the answer waited behind the question's own delivery to the busy
// parent. The answer must wake the worker, the question must ask for a reply, and each direction delivers on its own.
func TestWorkerQuestionAnswerReachesWorker(t *testing.T) {
	const parent, worker = 0, 1
	c := agentConversation{Messages: []agentMessage{
		{From: parent, MessageType: "request", Delivery: "delivered"},
		{From: worker, MessageType: "notification", ReplyStatus: "in_progress", WorkerQuestion: true, Delivery: "dispatching"},
	}}
	if !workerQuestionOpenFor(c, parent) || workerQuestionOpenFor(c, worker) {
		t.Fatal("the parent's next message must count as the worker's answer, and only the parent's")
	}
	if got, want := agentMessagePurpose(c.Messages[1]), agentMessagePurpose(agentMessage{MessageType: "request"}); got != want {
		t.Fatalf("worker question purpose %q, want the request's %q", got, want)
	}
	c.Messages = append(c.Messages, agentMessage{From: parent, MessageType: "notification", ReplyStatus: "in_progress", Delivery: "pending"})
	if workerQuestionOpenFor(c, parent) {
		t.Fatal("after the parent answered, its next message is not an answer")
	}
	if !pendingInternalAgentMessageTo(c, worker) || pendingInternalAgentMessageTo(c, parent) {
		t.Fatal("the answer waits only in the worker's own delivery direction")
	}
}

// Where an agent sits in the left menu is told to it (#5592): a chat under another names its parent and, as it follows
// its parent's group, that group's peers; the parent names the chats under it and which are its workers. An agent
// alone at the top gets no section, so its prompt does not change.
func TestAgentPlaceFollowsLeftMenu(t *testing.T) {
	on := true
	key := func(k string) string { return productConversationRegistryEntryKey("work", k) }
	document := productConversationRegistryDocument{
		Entries: map[string]ProductConversationRecord{key("p"): {}, key("p:chat:lead"): {}, key("p:chat:fix"): {}, key("p:chat:docs"): {}, key("p:chat:solo"): {}},
		Agents: map[string]ProductAgentIdentity{
			key("p:chat:lead"): {Name: "Lead"},
			key("p:chat:fix"):  {Name: "Fixer", ForkedFrom: "p:chat:lead", Worker: &on},
			key("p:chat:docs"): {Name: "Docs", Unpinned: true},
			key("p:chat:solo"): {Name: "Solo"},
		},
		AgentGroups: map[string]map[string]string{key("p"): {"p:chat:lead": "Build", "p:chat:docs": "Build"}},
	}
	worker := agentPlacePrompt(document, "work", "p", "p:chat:fix")
	if !strings.Contains(worker, `"Lead"`) || !strings.Contains(worker, `"Build"`) || !strings.Contains(worker, `"Docs (archived)"`) || !strings.Contains(worker, "worker") {
		t.Fatalf("worker's place = %q", worker)
	}
	lead := agentPlacePrompt(document, "work", "p", "p:chat:lead")
	// An archived peer is still listed, marked so it is not handed new work by default.
	if !strings.Contains(lead, `"Fixer (your worker)"`) || !strings.Contains(lead, `"Docs (archived)"`) || strings.Contains(lead, `"Lead"`) {
		t.Fatalf("parent's place = %q", lead)
	}
	if solo := agentPlacePrompt(document, "work", "p", "p:chat:solo"); solo != "" {
		t.Fatalf("an agent alone at the top got %q", solo)
	}
	if _, rel := agentPlace(document, "work", "p", "p:chat:fix"); rel.ParentName != "Lead" || rel.Workers != 0 {
		t.Fatalf("a worker's link names its parent, got %+v", rel)
	}

	// A parent forgot the workers past the first 8 (owner, 14 Dec): every active worker is named with its purpose,
	// and archived ones are only counted.
	for i := range 10 {
		k := fmt.Sprintf("p:chat:w%d", i)
		document.Entries[key(k)] = ProductConversationRecord{}
		document.Agents[key(k)] = ProductAgentIdentity{Name: fmt.Sprintf("Helper %d", i), ForkedFrom: "p:chat:lead", Worker: &on}
	}
	document.Entries[key("p:chat:old")] = ProductConversationRecord{}
	document.Agents[key("p:chat:old")] = ProductAgentIdentity{Name: "Retired", ForkedFrom: "p:chat:lead", Worker: &on, Unpinned: true}
	fixer := document.Agents[key("p:chat:fix")]
	fixer.Purpose = "Login bugs"
	document.Agents[key("p:chat:fix")] = fixer
	lead, rel := agentPlace(document, "work", "p", "p:chat:lead")
	for i := range 10 {
		if !strings.Contains(lead, fmt.Sprintf("Helper %d", i)) {
			t.Fatalf("worker %d is missing from the parent's place: %q", i, lead)
		}
	}
	if !strings.Contains(lead, "Login bugs") || strings.Contains(lead, "Retired") || !strings.Contains(lead, "1 archived") {
		t.Fatalf("parent's place shows purposes and only counts archived workers: %q", lead)
	}
	if rel.Workers != 11 || rel.ParentName != "" {
		t.Fatalf("parent's link counts its 11 active workers, got %+v", rel)
	}
}

// Online Agents v1 (#9057): a person's limits are not lost when the agent they asked hands the work to its own worker.
// A message the agent sends to its own chats during that person's turn carries who is asking and their line; the
// owner's own turns and messages to other people's agents carry nothing extra.
func TestWorkerTurnKeepsParentAskerLine(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	owner := agentMessageEndpoint{UserID: "owner", ChatKey: "proj:chat:main"}
	worker := agentMessageEndpoint{UserID: "owner", ChatKey: "proj:chat:worker"}
	other := agentMessageEndpoint{UserID: "someone-else", ChatKey: "other:chat:main"}
	asked := context.WithValue(context.Background(), crewMacSharedAskKey{}, &crewMacSharedAsk{Sender: "sam", SenderName: "Sam", WhenOthersAsk: "Only release questions"})

	name, line := agentMessageAskerFor(asked, owner, worker)
	if name != "Sam" || line != "Only release questions" {
		t.Fatalf("worker message from Sam's turn: name=%q line=%q", name, line)
	}
	c := agentConversation{ID: "c1", Endpoints: [2]agentMessageEndpoint{owner, worker}}
	text := agentMessageText(c, agentMessage{ID: "m1", From: 0, Text: "Check the release notes", AskerName: name, AskerLine: line})
	if !strings.Contains(text, "Sam") || !strings.Contains(text, "Only release questions") {
		t.Fatalf("worker turn text must carry the asker and line: %q", text)
	}
	if name, line := agentMessageAskerFor(context.Background(), owner, worker); name != "" || line != "" {
		t.Fatalf("owner's own turn: name=%q line=%q", name, line)
	}
	if name, _ := agentMessageAskerFor(asked, owner, other); name != "" {
		t.Fatalf("a message to another person's agent must not carry the asker, got %q", name)
	}
	ownerAsk := context.WithValue(context.Background(), crewMacSharedAskKey{}, &crewMacSharedAsk{Sender: "owner"})
	if name, _ := agentMessageAskerFor(ownerAsk, owner, worker); name != "" {
		t.Fatalf("the owner asking is not someone else, got %q", name)
	}
}
