package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	unifiedevents "github.com/manishiitg/mcpagent/events"
)

// A worker's question waits on the person at most 15 minutes before it goes to its parent (#6139, owner 7 Dec:
// "max 15min"). Only a worker under a parent counts down; Off keeps it with the person; a command approval never
// goes; and a turn a forwarded question started never forwards again (one level up only).
func TestWorkerForwardWaitRules(t *testing.T) {
	on, off := true, false
	minutes := func(n int) *int { return &n }
	worker := func(forward *int) ProductAgentIdentity {
		return ProductAgentIdentity{ForkedFrom: "chat-parent", Worker: &on, WorkerForwardMinutes: forward}
	}
	cases := []struct {
		name       string
		identity   ProductAgentIdentity
		kind       string
		trigger    string
		personTurn bool
		minutes    int
		reason     string
	}{
		{"default is 15", worker(nil), "question", "", false, 15, ""},
		{"5 minutes", worker(minutes(5)), "plan_approval", "", false, 5, ""},
		{"capped at 15", worker(minutes(60)), "question", "", false, 15, ""},
		{"off", worker(minutes(0)), "question", "", false, 0, "setting_off"},
		{"command approval never goes", worker(nil), "command_approval", "", false, 0, "command_approval"},
		{"next card on person turn stays with person", worker(nil), "next_card", "", true, 0, "person_turn"},
		{"next card on unattended turn forwards", worker(nil), "next_card", "cron", false, 15, ""},
		{"next card on parent or agent turn forwards", worker(nil), "next_card", "", false, 15, ""},
		{"one level up only", worker(nil), "question", workerForwardTrigger, false, 0, "one_level"},
		{"worker switched off", ProductAgentIdentity{ForkedFrom: "chat-parent", Worker: &off}, "question", "", false, 0, "not_worker"},
		{"no parent", ProductAgentIdentity{Worker: &on}, "question", "", false, 0, "no_parent"},
	}
	for _, c := range cases {
		plan := planWorkerForwardFor(c.identity, "Release planner", c.kind, c.trigger, false, false, c.personTurn)
		if plan.Minutes != c.minutes || plan.Reason != c.reason {
			t.Fatalf("%s: got minutes=%d reason=%q, want %d %q", c.name, plan.Minutes, plan.Reason, c.minutes, c.reason)
		}
	}
	if !isPersonTypedTurnRequest(QueryRequest{}) || !isPersonTypedTurnRequest(QueryRequest{TriggeredBy: "interactive"}) || !isPersonTypedTurnRequest(QueryRequest{TriggeredBy: "manual"}) {
		t.Fatal("person-typed turns should be recognized")
	}
	for _, nonPerson := range []QueryRequest{
		{TriggeredBy: "cron"},
		{TriggeredBy: "webhook"},
		{TriggeredBy: workerForwardTrigger},
		{AgentMessageInbox: "inbox-1"},
		{AgentMessageID: "msg-1"},
		{IsAutoNotification: true},
		{BotPlatform: "slack"},
		{worker: &workerTurn{ParentKey: "chat-parent"}},
	} {
		if isPersonTypedTurnRequest(nonPerson) {
			t.Fatalf("non-person turn misclassified as person-typed: %+v", nonPerson)
		}
	}
	if got := clampWorkerForwardMinutes(16); got != workerForwardMaxMinutes {
		t.Fatalf("a saved wait above 15 must be 15, got %d", got)
	}
}

func forwardTestCard(session, prompt string, at time.Time) *pendingCodingAgentClarification {
	return &pendingCodingAgentClarification{sessionID: session, provider: "claude-code", promptID: prompt, requestKind: "question",
		questions: []unifiedevents.CodingAgentQuestionPrompt{{ID: "q1", Question: "Which branch?", Options: []unifiedevents.CodingAgentQuestionOption{{Label: "main"}}}},
		answers:   make(chan []unifiedevents.CodingAgentQuestionAnswer, 1), askedAt: time.Now(), forwardAt: at, forwardMinutes: 15, forwardParent: "Release planner", forwardParentKey: "chat-parent"}
}

// When nobody answers, the card goes to the parent and the waiting agent is told to end its turn; the chat then waits
// on the parent. If the person writes before the parent answers, the person wins. A countdown the person stopped
// (typing, or Keep for me) never goes.
func TestWorkerForwardSendsUnlessPersonActs(t *testing.T) {
	session := "chat-worker-forward"
	api := &StreamingAPI{eventStore: events.NewEventStore(100), codingAgentClarifications: map[string]*pendingCodingAgentClarification{}}
	defer workerForwardsOut.Delete(session)

	sent := forwardTestCard(session, "prompt-sent", time.Now())
	api.codingAgentClarifications[session] = sent
	api.startWorkerForwardTimer(sent)
	select {
	case answers := <-sent.answers:
		if len(answers) != 1 || !strings.Contains(answers[0].OtherText, "Release planner") {
			t.Fatalf("the waiting agent should hear its question went to the parent, got %+v", answers)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the unanswered question was not sent to the parent")
	}
	if got := api.workerAwaitingParent(session); got != "Release planner" {
		t.Fatalf("after sending, the chat waits on its parent, got %q", got)
	}
	api.workerForwardPersonWrote(session)
	if _, still := workerForwardsOut.Load(session); still {
		t.Fatal("the person's own message wins over the parent's pending answer")
	}

	typed := forwardTestCard(session, "prompt-typed", time.Now().Add(50*time.Millisecond))
	api.codingAgentClarificationsMu.Lock()
	api.codingAgentClarifications[session] = typed
	api.codingAgentClarificationsMu.Unlock()
	api.startWorkerForwardTimer(typed)
	api.workerForwardPersonWrote(session)
	time.Sleep(150 * time.Millisecond)
	api.codingAgentClarificationsMu.Lock()
	stillHere, keptByPerson := api.codingAgentClarifications[session] == typed, typed.forwardKept
	api.codingAgentClarificationsMu.Unlock()
	if !stillHere || !keptByPerson {
		t.Fatal("a message the person types stops the countdown and keeps the question with them")
	}

	kept := forwardTestCard(session, "prompt-kept", time.Now().Add(time.Hour))
	api.codingAgentClarificationsMu.Lock()
	api.codingAgentClarifications[session] = kept
	api.codingAgentClarificationsMu.Unlock()
	if err := api.workerQuestionForwardAction(session, "prompt-kept", "keep"); err != nil {
		t.Fatalf("keep: %v", err)
	}
	if err := api.workerQuestionForwardAction(session, "prompt-kept", "now"); err == nil {
		t.Fatal("a kept question can't be sent on afterwards")
	}
}

// The parent's reply starts the worker's next turn, which ends the wait and marks the card answered by the parent.
func TestWorkerForwardAnsweredByParent(t *testing.T) {
	session := "chat-worker-forward-answered"
	api := &StreamingAPI{eventStore: events.NewEventStore(100), codingAgentClarifications: map[string]*pendingCodingAgentClarification{}}
	card := forwardTestCard(session, "prompt-answered", time.Now().Add(time.Hour))
	api.codingAgentClarifications[session] = card
	if err := api.workerQuestionForwardAction(session, "prompt-answered", "now"); err != nil {
		t.Fatalf("send now: %v", err)
	}
	if _, waiting := workerForwardsOut.Load(session); !waiting {
		t.Fatal("Send to parent now should leave the chat waiting on the parent")
	}
	api.markWorkerTurn(session, workerTurn{ParentKey: "chat-parent", ParentName: "Release planner", Inbox: "inbox-1"})()
	if _, waiting := workerForwardsOut.Load(session); waiting {
		t.Fatal("the parent's answer ends the wait")
	}
}

// A worker's reply that ends with a next card counts down like a question card (#6139, owner 7 Dec): the card is read
// from the reply's trailing block only, Send now hands it to the parent, Keep and a new turn stop it.
func TestWorkerForwardNextCard(t *testing.T) {
	reply := "Done.\n\n```next\n{\"summary\":\"PR merged\",\"question\":\"What next?\",\"options\":[\"Deploy\",{\"goal\":\"tests pass\",\"label\":\"Fix tests\"}]}\n```"
	card := parseWorkerNextCard(reply)
	if card == nil || card.Question != "What next?" || strings.Join(card.Options, "|") != "Deploy|Fix tests" {
		t.Fatalf("next card not read from the reply: %+v", card)
	}
	if parseWorkerNextCard("```next\n{\"question\":\"What next?\",\"options\":[]}\n```") != nil || parseWorkerNextCard(reply+"\nmore text") != nil {
		t.Fatal("a card needs a question and answers, and must end the reply")
	}

	session := "chat-worker-next-card"
	api := &StreamingAPI{eventStore: events.NewEventStore(100)}
	dismissedFile := filepath.Join(t.TempDir(), "next-card-dismissed.json")
	restorePath := nextCardDismissedPath
	nextCardDismissedPath = func() (string, error) { return dismissedFile, nil }
	t.Cleanup(func() { nextCardDismissedPath = restorePath })
	defer workerForwardsOut.Delete(session)
	start := func() *workerNextCard {
		c := &workerNextCard{At: time.Now().Add(time.Hour), Minutes: 15, Parent: "Release planner", ParentKey: "parent", Question: "What next?", Options: []string{"Deploy"}}
		workerNextCardsMu.Lock()
		workerNextCards[session] = c
		workerNextCardsMu.Unlock()
		return c
	}
	start()
	if at, parent := workerNextCardDue(session); at == nil || parent != "Release planner" {
		t.Fatal("a counting-down next card shows its time and parent")
	}
	if err := api.workerQuestionForwardAction(session, workerNextCardPromptID, "now"); err != nil {
		t.Fatalf("send now: %v", err)
	}
	if got := api.workerAwaitingParent(session); got != "Release planner" {
		t.Fatalf("after sending, the chat waits on its parent, got %q", got)
	}
	if at, _ := workerNextCardDue(session); at != nil {
		t.Fatal("a sent card no longer counts down")
	}
	workerForwardsOut.Delete(session)

	start()
	if err := api.workerQuestionForwardAction(session, workerNextCardPromptID, "keep"); err != nil {
		t.Fatalf("keep: %v", err)
	}
	if err := api.workerQuestionForwardAction(session, workerNextCardPromptID, "now"); err == nil {
		t.Fatal("a kept card can't be sent on afterwards")
	}
	start()
	api.dropWorkerNextCard(session, "new_turn")
	if at, _ := workerNextCardDue(session); at != nil {
		t.Fatal("a new turn in the worker stops the countdown")
	}

	// #7344: dismissing a next-steps card clears both the left-menu Pick flag and any worker countdown,
	// including for non-worker chats where no countdown exists.
	setNextCardWaiting(session, true, "turn_end")
	start()
	if err := api.workerQuestionForwardAction(session, workerNextCardPromptID, "dismiss"); err != nil {
		t.Fatalf("dismiss with countdown: %v", err)
	}
	if api.nextCardWaiting(session) {
		t.Fatal("dismiss should clear next_card_waiting")
	}
	if at, _ := workerNextCardDue(session); at != nil {
		t.Fatal("dismiss should stop any worker countdown")
	}
	setNextCardWaiting(session, true, "turn_end")
	if err := api.workerQuestionForwardAction(session, workerNextCardPromptID, "dismiss"); err != nil {
		t.Fatalf("dismiss without countdown: %v", err)
	}
	if api.nextCardWaiting(session) {
		t.Fatal("dismiss should clear next_card_waiting even without a worker countdown")
	}

	// The Pick flag lived only in memory, so a backend restart cleared every Pick. It is rebuilt from the stored
	// last reply, and a dismissal is saved, so a dismissed card stays dismissed after a restart.
	restart := func() {
		nextCardsWaitingMu.Lock()
		nextCardsWaiting, nextCardDismissed = map[string]bool{}, nil
		nextCardsWaitingMu.Unlock()
	}
	chat := "chat-pick-after-restart"
	completion := unifiedevents.NewUnifiedCompletionEvent("coding_agent", "retained", "", reply, "success", 0, 1)
	api.eventStore.AddEvent(chat, events.Event{ID: "reply-1", Type: "unified_completion", Timestamp: time.Now(), SessionID: chat, Data: unifiedevents.NewAgentEvent(completion)})
	restart()
	if !api.nextCardWaiting(chat) {
		t.Fatal("after a restart, a chat whose last reply ends with a next card must show Pick")
	}
	if err := api.workerQuestionForwardAction(chat, workerNextCardPromptID, "dismiss"); err != nil {
		t.Fatalf("dismiss: %v", err)
	}
	restart()
	if api.nextCardWaiting(chat) {
		t.Fatal("a dismissed card came back after a restart")
	}
	setNextCardWaiting(chat, false, "new_turn")
	if raw, _ := os.ReadFile(dismissedFile); strings.Contains(string(raw), chat) {
		t.Fatal("a new turn must drop the chat's saved dismissal")
	}
}
