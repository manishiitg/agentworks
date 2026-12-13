package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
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
		{"next card on person turn forwards", worker(nil), "next_card", "", true, 15, ""},
		{"next card on unattended turn forwards", worker(nil), "next_card", "cron", false, 15, ""},
		{"next card on parent or agent turn forwards", worker(nil), "next_card", "", false, 15, ""},
		{"plain reply on person turn forwards", worker(nil), "reply", "", true, 15, ""},
		{"plain reply on unattended turn stays silent", worker(nil), "reply", "cron", false, 0, "non_person_reply"},
		{"plain reply on agent turn stays silent", worker(nil), "reply", "", false, 0, "non_person_reply"},
		{"plain reply one level up only", worker(nil), "reply", workerForwardTrigger, true, 0, "one_level"},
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
	nextCardsWaitingMu.Lock()
	nextCards, nextCardDismissed, nextCardActive = map[string]nextCardEntry{}, nil, nil
	nextCardsWaitingMu.Unlock()
	t.Cleanup(func() {
		nextCardDismissedPath = restorePath
		nextCardsWaitingMu.Lock()
		nextCards, nextCardDismissed, nextCardActive = map[string]nextCardEntry{}, nil, nil
		nextCardsWaitingMu.Unlock()
	})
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

	// #7443: parseNextCard preserves structured goal/plan options and picks only the final ```next block (#6053).
	multi := "First pass.\n```next\n{\"summary\":\"Old\",\"question\":\"Old?\",\"options\":[\"Old A\"]}\n```\n\nSecond pass.\n```next\n{\"summary\":\"Pass 2\",\"question\":\"How?\",\"options\":[{\"goal\":\"All tests pass\",\"label\":\"Fix tests\"},{\"plan\":\"Move state to backend\"},\"Leave it\",{\"other\":1}]}\n```"
	structured := parseNextCard(multi)
	if structured == nil || structured.Summary != "Pass 2" || structured.Question != "How?" || len(structured.Options) != 3 {
		t.Fatalf("structured next card parse failed: %+v", structured)
	}
	if structured.Options[0] != (apicontract.RuntimeNextCardOption{Text: "Fix tests", Goal: "All tests pass"}) ||
		structured.Options[1] != (apicontract.RuntimeNextCardOption{Text: "Move state to backend", Plan: "Move state to backend"}) ||
		structured.Options[2] != (apicontract.RuntimeNextCardOption{Text: "Leave it"}) {
		t.Fatalf("unexpected parsed options: %+v", structured.Options)
	}

	// #7344: dismissing a next-steps card clears both runtime_state.next_card/next_card_waiting and any worker countdown,
	// including for non-worker chats where no countdown exists.
	sampleCard := &apicontract.RuntimeNextCard{EventID: "ev-sample", Question: "What next?", Options: []apicontract.RuntimeNextCardOption{{Text: "Deploy"}}}
	setActiveNextCard(session, sampleCard, "turn_end")
	start()
	if err := api.workerQuestionForwardAction(session, workerNextCardPromptID, "dismiss"); err != nil {
		t.Fatalf("dismiss with countdown: %v", err)
	}
	if api.nextCardWaiting(session) || api.activeNextCard(session) != nil {
		t.Fatal("dismiss should clear active next_card and next_card_waiting")
	}
	if at, _ := workerNextCardDue(session); at != nil {
		t.Fatal("dismiss should stop any worker countdown")
	}
	setActiveNextCard(session, &apicontract.RuntimeNextCard{EventID: "ev-sample-2", Question: "Again?", Options: []apicontract.RuntimeNextCardOption{{Text: "Yes"}}}, "turn_end")
	if err := api.workerQuestionForwardAction(session, workerNextCardPromptID, "dismiss"); err != nil {
		t.Fatalf("dismiss without countdown: %v", err)
	}
	if api.nextCardWaiting(session) || api.activeNextCard(session) != nil {
		t.Fatal("dismiss should clear active next_card even without a worker countdown")
	}

	// Backend single source of truth (#7443): observeNextCardEvent populates runtime_state.next_card immediately
	// at unified_completion, clears it on user_message, rebuilds it across restarts, and keeps dismissals saved.
	restart := func() {
		nextCardsWaitingMu.Lock()
		nextCards, nextCardDismissed, nextCardActive = map[string]nextCardEntry{}, nil, nil
		nextCardsWaitingMu.Unlock()
	}
	chat := "chat-pick-after-restart"
	completion := unifiedevents.NewUnifiedCompletionEvent("coding_agent", "retained", "", reply, "success", 0, 1)
	completionEv := events.Event{ID: "reply-1", Type: "unified_completion", Timestamp: time.Now(), SessionID: chat, Data: unifiedevents.NewAgentEvent(completion)}
	api.eventStore.AddEvent(chat, completionEv)
	api.observeNextCardEvent(chat, completionEv)
	snap := api.collectRuntimeSnapshot(chat)
	if !snap.NextCardWaiting || snap.NextCard == nil || snap.NextCard.EventID != "reply-1" || snap.NextCard.Question != "What next?" || len(snap.NextCard.Options) != 2 || snap.NextCard.Options[1].Goal != "tests pass" {
		t.Fatalf("runtime snapshot missing structured next_card after completion: %+v", snap.NextCard)
	}
	restart()
	rebuilt := api.activeNextCard(chat)
	if rebuilt == nil || rebuilt.EventID != "reply-1" || rebuilt.Question != "What next?" || len(rebuilt.Options) != 2 {
		t.Fatalf("after a restart, activeNextCard must rebuild structured card from stored reply, got %+v", rebuilt)
	}
	if err := api.workerQuestionForwardAction(chat, workerNextCardPromptID, "dismiss"); err != nil {
		t.Fatalf("dismiss: %v", err)
	}
	restart()
	if api.nextCardWaiting(chat) || api.activeNextCard(chat) != nil {
		t.Fatal("a dismissed card came back after a restart")
	}
	// Attempting to re-set the same dismissed reply (e.g. after compaction) must not resurrect it.
	setActiveNextCard(chat, rebuilt, "turn_end")
	if api.activeNextCard(chat) != nil {
		t.Fatal("turn_end must not resurrect a dismissed reply's card")
	}
	setActiveNextCard(chat, nil, "new_turn")
	if raw, _ := os.ReadFile(dismissedFile); strings.Contains(string(raw), chat) {
		t.Fatal("a new turn must drop the chat's saved dismissal")
	}

	// #7443: Mac relay stores next_card on idle completion, exposes it via activeForOwner, and clears it on dismiss or new turn.
	relayStreams := &crewRelayStreamSet{streams: map[string]*crewRelayStream{}}
	relayStreams.setTurnStateWithMeta("owner", "proj", "conv-1", "running", crewRelayTurnMeta{agentName: "Mac agent"})
	relayCard := &apicontract.RuntimeNextCard{
		EventID:  "ev-mac-1",
		Summary:  "Finished",
		Question: "Next?",
		Options:  []apicontract.RuntimeNextCardOption{{Text: "Ship"}},
	}
	relayStreams.setTurnStateWithMeta("owner", "proj", "conv-1", "idle", crewRelayTurnMeta{
		agentName:    "Mac agent",
		hasNextSteps: true,
		nextCard:     relayCard,
	})
	active := relayStreams.activeForOwner("owner")
	if len(active) != 1 || active[0].nextCard == nil || active[0].nextCard.EventID != "ev-mac-1" || !active[0].hasNextSteps {
		t.Fatalf("expected relay activeForOwner to carry next_card, got %+v", active)
	}
	if !relayStreams.clearNextCard("owner", "proj", "conv-1") {
		t.Fatal("expected clearNextCard to clear cached relay card")
	}
	active = relayStreams.activeForOwner("owner")
	if len(active) != 1 || active[0].nextCard != nil || active[0].hasNextSteps {
		t.Fatalf("expected cleared relay next_card, got %+v", active)
	}
}

func TestNextCardPreservedAcrossAgentMessageTurns(t *testing.T) {
	dismissedFile := filepath.Join(t.TempDir(), "next-card-dismissed.json")
	restorePath := nextCardDismissedPath
	nextCardDismissedPath = func() (string, error) { return dismissedFile, nil }
	t.Cleanup(func() {
		nextCardDismissedPath = restorePath
		nextCardsWaitingMu.Lock()
		nextCards, nextCardDismissed, nextCardActive = map[string]nextCardEntry{}, nil, nil
		nextCardsWaitingMu.Unlock()
	})
	resetCards := func() {
		nextCardsWaitingMu.Lock()
		nextCards, nextCardDismissed, nextCardActive = map[string]nextCardEntry{}, nil, nil
		nextCardsWaitingMu.Unlock()
	}
	resetCards()

	api := &StreamingAPI{
		eventStore:     events.NewEventStore(100),
		activeSessions: map[string]*ActiveSessionInfo{},
	}
	chat := "chat-next-card-agent-msg"
	replyWithCard := "Done.\n\n```next\n{\"summary\":\"Ready to merge\",\"question\":\"What next?\",\"options\":[\"Merge\",\"Hold\"]}\n```"

	// 1. Person asks -> agent finishes with a next card.
	personEv := events.Event{
		ID:        "u-person-1",
		Type:      "user_message",
		Timestamp: time.Now(),
		SessionID: chat,
		Data:      unifiedevents.NewAgentEvent(unifiedevents.NewUserMessageEvent(0, "Check PR", "user")),
	}
	api.eventStore.AddEvent(chat, personEv)
	api.observeNextCardEvent(chat, personEv)

	cardComp := unifiedevents.NewUnifiedCompletionEvent("coding_agent", "retained", "", replyWithCard, "success", 0, 1)
	cardCompEv := events.Event{
		ID:        "reply-1",
		Type:      "unified_completion",
		Timestamp: time.Now(),
		SessionID: chat,
		Data:      unifiedevents.NewAgentEvent(cardComp),
	}
	api.eventStore.AddEvent(chat, cardCompEv)
	api.observeNextCardEvent(chat, cardCompEv)
	if got := api.activeNextCard(chat); got == nil || got.EventID != "reply-1" {
		t.Fatalf("expected initial next card reply-1, got %+v", got)
	}

	// 2. Another agent messages this chat in real time (agent_message_only turn).
	api.trackActiveSessionWithTurnFlags(chat, "chat", "FYI update", "user", "", "agent_message", "Chat", "", "", true, false)
	api.trackConversationTurnStart("q-agent-1", chat, QueryRequest{
		Query:             "FYI update",
		TriggeredBy:       "agent_message",
		AgentMessageInbox: "inbox-1",
		AgentMessageID:    "msg-agent-1",
	})
	if got := api.activeNextCard(chat); got == nil || got.EventID != "reply-1" {
		t.Fatalf("trackConversationTurnStart for agent_message cleared active next card: %+v", got)
	}
	snapRunning := api.collectRuntimeSnapshot(chat)
	if !snapRunning.SilentCompletion || snapRunning.NextCard == nil || snapRunning.NextCard.EventID != "reply-1" {
		t.Fatalf("expected silent_completion=true and preserved next_card while agent_message turn runs, got silent=%t card=%+v", snapRunning.SilentCompletion, snapRunning.NextCard)
	}

	// Agent message user_message event must not clear the card.
	agentUM := unifiedevents.NewUserMessageEvent(0, "FYI update", "user")
	agentUM.Metadata = map[string]interface{}{"source": "agent_message", "message_id": "msg-agent-1"}
	agentUMEv := events.Event{
		ID:        "u-agent-1",
		Type:      "user_message",
		Timestamp: time.Now(),
		SessionID: chat,
		Data:      unifiedevents.NewAgentEvent(agentUM),
	}
	api.eventStore.AddEvent(chat, agentUMEv)
	api.observeNextCardEvent(chat, agentUMEv)
	if got := api.activeNextCard(chat); got == nil || got.EventID != "reply-1" {
		t.Fatalf("agent_message user_message cleared active next card: %+v", got)
	}

	// Agent replies to the other agent without a ```next block (as instructed by chat_reply_style.go).
	agentReply := unifiedevents.NewUnifiedCompletionEvent("coding_agent", "retained", "", "Got it, thanks.", "success", 0, 1)
	agentReplyEv := events.Event{
		ID:                    "reply-agent-1",
		Type:                  "unified_completion",
		Timestamp:             time.Now(),
		SessionID:             chat,
		ReplyToAgentMessageID: "msg-agent-1",
		Data:                  unifiedevents.NewAgentEvent(agentReply),
	}
	api.eventStore.AddEvent(chat, agentReplyEv)
	api.observeNextCardEvent(chat, agentReplyEv)
	if got := api.activeNextCard(chat); got == nil || got.EventID != "reply-1" {
		t.Fatalf("agent_message cardless completion cleared active next card: %+v", got)
	}

	// latestTurnNextCard must be nil so workerNextCardAfterTurn won't start a countdown for the older card.
	if latest := latestTurnNextCard(api.eventStore.LastEventsRaw(chat, 120)); latest != nil {
		t.Fatalf("expected latestTurnNextCard=nil after cardless agent reply, got %+v", latest)
	}

	// Also verify a second agent_message completion WITHOUT ReplyToAgentMessageID (relying on preceding user_message).
	agentUM2 := unifiedevents.NewUserMessageEvent(0, "Second FYI", "user")
	agentUM2.Metadata = map[string]interface{}{"source": "queued_batch", "combined_person_input": false}
	agentUM2Ev := events.Event{ID: "u-agent-2", Type: "user_message", Timestamp: time.Now(), SessionID: chat, Data: unifiedevents.NewAgentEvent(agentUM2)}
	api.eventStore.AddEvent(chat, agentUM2Ev)
	api.observeNextCardEvent(chat, agentUM2Ev)
	agentReply2 := unifiedevents.NewUnifiedCompletionEvent("coding_agent", "retained", "", "Noted.", "success", 0, 1)
	agentReply2Ev := events.Event{ID: "reply-agent-2", Type: "unified_completion", Timestamp: time.Now(), SessionID: chat, Data: unifiedevents.NewAgentEvent(agentReply2)}
	api.eventStore.AddEvent(chat, agentReply2Ev)
	api.observeNextCardEvent(chat, agentReply2Ev)

	// 3. Server restart rebuild must walk past both agent-message turns and restore reply-1.
	resetCards()
	if rebuilt := api.activeNextCard(chat); rebuilt == nil || rebuilt.EventID != "reply-1" {
		t.Fatalf("after restart, expected reply-1 to survive intervening agent_message turns, got %+v", rebuilt)
	}

	// 4. Dismissing reply-1 before another agent message must stay dismissed across the agent message and restart.
	api.dismissNextCard(chat)
	api.trackConversationTurnStart("q-agent-3", chat, QueryRequest{Query: "Third FYI", TriggeredBy: "agent_message"})
	resetCards()
	if got := api.activeNextCard(chat); got != nil {
		t.Fatalf("dismissed card must stay dismissed after an agent_message turn and restart, got %+v", got)
	}

	// 5. A real person message (or mixed queued_batch with combined_person_input=true) clears the active card.
	chat2 := "chat-next-card-person-clears"
	api.eventStore.AddEvent(chat2, events.Event{ID: "reply-p1", Type: "unified_completion", Timestamp: time.Now(), SessionID: chat2, Data: unifiedevents.NewAgentEvent(cardComp)})
	api.observeNextCardEvent(chat2, events.Event{ID: "reply-p1", Type: "unified_completion", Timestamp: time.Now(), SessionID: chat2, Data: unifiedevents.NewAgentEvent(cardComp)})
	api.trackActiveSessionWithTurnFlags(chat2, "chat", "FYI", "user", "", "agent_message", "Chat", "", "", true, false)
	api.noteTurnInputOrigin(chat2, false, false) // person steers input -> upgrades turn to user-facing
	mixedUM := unifiedevents.NewUserMessageEvent(0, "Actually hold on", "user")
	mixedUM.Metadata = map[string]interface{}{"source": "queued_batch", "combined_person_input": true}
	mixedUMEv := events.Event{ID: "u-mixed", Type: "user_message", Timestamp: time.Now(), SessionID: chat2, Data: unifiedevents.NewAgentEvent(mixedUM)}
	api.eventStore.AddEvent(chat2, mixedUMEv)
	api.observeNextCardEvent(chat2, mixedUMEv)
	if got := api.activeNextCard(chat2); got != nil {
		t.Fatalf("mixed person+agent message must clear active next card, got %+v", got)
	}
	resetCards()
	if got := api.activeNextCard(chat2); got != nil {
		t.Fatalf("after restart, mixed person+agent message must keep next card cleared, got %+v", got)
	}

	// 6. Mac relay preserves next_card and marks silent_completion during & after an agent_message_only turn,
	// and clears it when a normal person turn starts.
	relayStreams := &crewRelayStreamSet{streams: map[string]*crewRelayStream{}}
	relayCard := &apicontract.RuntimeNextCard{EventID: "ev-mac-1", Summary: "Done", Question: "Next?", Options: []apicontract.RuntimeNextCardOption{{Text: "Ship"}}}
	relayStreams.setTurnStateWithMeta("owner", "proj", "conv-silent", "running", crewRelayTurnMeta{agentName: "Mac agent"})
	relayStreams.setTurnStateWithMeta("owner", "proj", "conv-silent", "idle", crewRelayTurnMeta{agentName: "Mac agent", hasNextSteps: true, nextCard: relayCard})

	// Silent agent-message turn runs and finishes with no new card -> existing card must stay!
	relayStreams.setTurnStateWithMeta("owner", "proj", "conv-silent", "running", crewRelayTurnMeta{agentName: "Mac agent", agentMessageOnlyTurn: true})
	active := relayStreams.activeForOwner("owner")
	if len(active) != 1 || !active[0].silentCompletion || active[0].nextCard == nil || active[0].nextCard.EventID != "ev-mac-1" {
		t.Fatalf("relay should preserve next_card and set silentCompletion during silent turn, got %+v", active)
	}
	relayStreams.setTurnStateWithMeta("owner", "proj", "conv-silent", "idle", crewRelayTurnMeta{agentName: "Mac agent", agentMessageOnlyTurn: true})
	active = relayStreams.activeForOwner("owner")
	if len(active) != 1 || active[0].nextCard == nil || active[0].nextCard.EventID != "ev-mac-1" {
		t.Fatalf("relay should preserve next_card after cardless silent turn, got %+v", active)
	}
	// Normal person turn starts -> clears cached relay card.
	relayStreams.setTurnStateWithMeta("owner", "proj", "conv-silent", "running", crewRelayTurnMeta{agentName: "Mac agent"})
	active = relayStreams.activeForOwner("owner")
	if len(active) != 1 || active[0].nextCard != nil || active[0].hasNextSteps || active[0].silentCompletion {
		t.Fatalf("normal person turn should clear relay next_card and silentCompletion, got %+v", active)
	}
}

func TestWorkerNextCardForwardedAndParentTurnDoNotResurrect(t *testing.T) {
	dismissedFile := filepath.Join(t.TempDir(), "next-card-dismissed.json")
	restorePath := nextCardDismissedPath
	nextCardDismissedPath = func() (string, error) { return dismissedFile, nil }
	restoreParentLookup := workerParentLookup
	const parentKey = "crew-1:chat:parent"
	const peerKey = "crew-1:chat:peer"
	const ownerID = "default"
	workerParentLookup = func(_ *StreamingAPI, sessionID string) (string, string, bool) {
		if strings.HasPrefix(sessionID, "worker-") {
			return parentKey, ownerID, true
		}
		return "", "", false
	}
	t.Cleanup(func() {
		nextCardDismissedPath = restorePath
		workerParentLookup = restoreParentLookup
		nextCardsWaitingMu.Lock()
		nextCards, nextCardDismissed, nextCardActive = map[string]nextCardEntry{}, nil, nil
		nextCardsWaitingMu.Unlock()
	})
	restart := func() {
		nextCardsWaitingMu.Lock()
		nextCards, nextCardDismissed, nextCardActive = map[string]nextCardEntry{}, nil, nil
		nextCardsWaitingMu.Unlock()
	}
	restart()

	api := &StreamingAPI{
		eventStore:               events.NewEventStore(200),
		activeSessions:           make(map[string]*ActiveSessionInfo),
		trackedWorkflowExecutions: make(map[string]*TrackedWorkflowExecution),
	}
	cardReply := "Checked releases.\n\n```next\n{\"summary\":\"SDK 1.5.7 checked\",\"question\":\"Build subagent support?\",\"options\":[\"Yes, build it\",\"Not now\"]}\n```"
	cardComp := unifiedevents.NewUnifiedCompletionEvent("coding_agent", "retained", "", cardReply, "success", 0, 1)

	// 1. Forwarding a worker's next card to its parent must persist its resolution so a restart never resurrects it.
	fwdSession := "worker-forwarded"
	defer workerForwardsOut.Delete(fwdSession)
	fwdEv := events.Event{ID: "reply-fwd-1", Type: "unified_completion", Timestamp: time.Now(), SessionID: fwdSession, Data: unifiedevents.NewAgentEvent(cardComp)}
	api.eventStore.AddEvent(fwdSession, fwdEv)
	api.observeNextCardEvent(fwdSession, fwdEv)
	workerCard := &workerNextCard{
		EventID:   "reply-fwd-1",
		At:        time.Now().Add(time.Hour),
		Minutes:   15,
		Parent:    "Parent chat",
		ParentKey: parentKey,
		Owner:     ownerID,
		Question:  "Build subagent support?",
		Options:   []string{"Yes, build it", "Not now"},
	}
	workerNextCardsMu.Lock()
	workerNextCards[fwdSession] = workerCard
	workerNextCardsMu.Unlock()
	if !api.forwardNextCardToParent(fwdSession, workerCard, "timer") {
		t.Fatal("expected forwardNextCardToParent to succeed")
	}
	if api.activeNextCard(fwdSession) != nil {
		t.Fatal("forwarded card should be cleared immediately")
	}
	restart()
	if got := api.activeNextCard(fwdSession); got != nil {
		t.Fatalf("forwarded worker card must not resurrect after restart, got %+v", got)
	}

	// 2. Existing history without a saved dismissal: a parent-to-worker turn (followed by peer agent messages)
	// must stop lastReplyNextCardForSession from walking back to a pre-parent card on restart.
	histSession := "worker-historical-parent-answered"
	histCardEv := events.Event{ID: "reply-old-1", Type: "unified_completion", Timestamp: time.Now(), SessionID: histSession, Data: unifiedevents.NewAgentEvent(cardComp)}
	api.eventStore.AddEvent(histSession, histCardEv)
	parentUM := unifiedevents.NewUserMessageEvent(0, "Yes, build it.", "user")
	parentUM.Metadata = map[string]interface{}{
		"source":          "agent_message",
		"sender_chat_key": parentKey,
		"sender_user_id":  ownerID,
		"sender_label":    "user · Parent chat",
	}
	api.eventStore.AddEvent(histSession, events.Event{ID: "u-parent-1", Type: "user_message", Timestamp: time.Now(), SessionID: histSession, Data: unifiedevents.NewAgentEvent(parentUM)})
	parentReply := unifiedevents.NewUnifiedCompletionEvent("coding_agent", "retained", "", "Built and merged.", "success", 0, 1)
	api.eventStore.AddEvent(histSession, events.Event{ID: "reply-built-1", Type: "unified_completion", Timestamp: time.Now(), SessionID: histSession, ReplyToAgentMessageID: "msg-parent-1", Data: unifiedevents.NewAgentEvent(parentReply)})
	peerUM := unifiedevents.NewUserMessageEvent(0, "FYI: usage PR merged", "user")
	peerUM.Metadata = map[string]interface{}{
		"source":          "agent_message",
		"sender_chat_key": peerKey,
		"sender_user_id":  ownerID,
		"sender_label":    "user · Peer chat",
	}
	api.eventStore.AddEvent(histSession, events.Event{ID: "u-peer-1", Type: "user_message", Timestamp: time.Now(), SessionID: histSession, Data: unifiedevents.NewAgentEvent(peerUM)})
	peerReply := unifiedevents.NewUnifiedCompletionEvent("coding_agent", "retained", "", "Noted, nothing needed.", "success", 0, 1)
	api.eventStore.AddEvent(histSession, events.Event{ID: "reply-peer-1", Type: "unified_completion", Timestamp: time.Now(), SessionID: histSession, ReplyToAgentMessageID: "msg-peer-1", Data: unifiedevents.NewAgentEvent(peerReply)})

	restart()
	if got := api.activeNextCard(histSession); got != nil {
		t.Fatalf("card answered by parent turn must not resurrect across later peer turns on restart, got %+v", got)
	}

	// 3. Live worker session: a peer agent message still preserves the active card,
	// whereas markWorkerTurn (parent turn) clears and persists resolution across restart.
	liveSession := "worker-live-peer-then-parent"
	liveCardEv := events.Event{ID: "reply-live-1", Type: "unified_completion", Timestamp: time.Now(), SessionID: liveSession, Data: unifiedevents.NewAgentEvent(cardComp)}
	api.eventStore.AddEvent(liveSession, liveCardEv)
	api.observeNextCardEvent(liveSession, liveCardEv)

	// Peer message arrives -> card stays active live and across restart.
	api.eventStore.AddEvent(liveSession, events.Event{ID: "u-live-peer", Type: "user_message", Timestamp: time.Now(), SessionID: liveSession, Data: unifiedevents.NewAgentEvent(peerUM)})
	api.observeNextCardEvent(liveSession, events.Event{ID: "u-live-peer", Type: "user_message", Timestamp: time.Now(), SessionID: liveSession, Data: unifiedevents.NewAgentEvent(peerUM)})
	api.eventStore.AddEvent(liveSession, events.Event{ID: "reply-live-peer", Type: "unified_completion", Timestamp: time.Now(), SessionID: liveSession, ReplyToAgentMessageID: "msg-peer-2", Data: unifiedevents.NewAgentEvent(peerReply)})
	api.observeNextCardEvent(liveSession, events.Event{ID: "reply-live-peer", Type: "unified_completion", Timestamp: time.Now(), SessionID: liveSession, ReplyToAgentMessageID: "msg-peer-2", Data: unifiedevents.NewAgentEvent(peerReply)})
	if got := api.activeNextCard(liveSession); got == nil || got.EventID != "reply-live-1" {
		t.Fatalf("peer agent message should preserve worker's active card, got %+v", got)
	}
	restart()
	if got := api.activeNextCard(liveSession); got == nil || got.EventID != "reply-live-1" {
		t.Fatalf("after restart, peer agent message should still preserve worker's active card, got %+v", got)
	}

	// Parent starts a worker turn -> clears active card immediately and keeps it cleared across restart.
	endWorkerTurn := api.markWorkerTurn(liveSession, workerTurn{Owner: ownerID, ParentKey: parentKey, ParentName: "Parent chat"})
	defer endWorkerTurn()
	if got := api.activeNextCard(liveSession); got != nil {
		t.Fatalf("markWorkerTurn should clear active card, got %+v", got)
	}
	restart()
	if got := api.activeNextCard(liveSession); got != nil {
		t.Fatalf("card cleared by markWorkerTurn must not resurrect after restart, got %+v", got)
	}
}

func TestWorkerPlainReplyForward(t *testing.T) {
	// latestTurnPlainReply extracts a person's clean query + plain reply, skipping ```next cards and agent_message turns.
	personUM := unifiedevents.NewUserMessageEvent(0, "Check why Cursor tests failed\n\n⚙️ Turn context: Current local time: Sunday", "user")
	plainComp := unifiedevents.NewUnifiedCompletionEvent("coding_agent", "retained", "", "Fixed in PR #9999; needs a backend restart to verify live.", "success", 0, 1)
	rows := []events.Event{
		{ID: "u-1", Type: "user_message", Data: unifiedevents.NewAgentEvent(personUM)},
		{ID: "r-1", Type: "unified_completion", Data: unifiedevents.NewAgentEvent(plainComp)},
	}
	evID, replyText, userQuery, ok := latestTurnPlainReply(rows)
	if !ok || evID != "r-1" || userQuery != "Check why Cursor tests failed" || !strings.Contains(replyText, "PR #9999") {
		t.Fatalf("latestTurnPlainReply unexpected result: ok=%t id=%q query=%q reply=%q", ok, evID, userQuery, replyText)
	}

	// Replies ending in a ```next card are handled as next_card, not plain reply.
	cardComp := unifiedevents.NewUnifiedCompletionEvent("coding_agent", "retained", "", "Done.\n\n```next\n{\"summary\":\"ok\",\"question\":\"Ship?\",\"options\":[\"Yes\"]}\n```", "success", 0, 1)
	if _, _, _, ok := latestTurnPlainReply([]events.Event{
		rows[0],
		{ID: "r-card", Type: "unified_completion", Data: unifiedevents.NewAgentEvent(cardComp)},
	}); ok {
		t.Fatal("latestTurnPlainReply must return false when reply ends with a next card")
	}

	// Agent-message turns must not be treated as person plain replies.
	agentUM := unifiedevents.NewUserMessageEvent(0, "FYI from peer", "user")
	agentUM.Metadata = map[string]interface{}{"source": "agent_message"}
	if _, _, _, ok := latestTurnPlainReply([]events.Event{
		{ID: "u-agent", Type: "user_message", Data: unifiedevents.NewAgentEvent(agentUM)},
		rows[1],
	}); ok {
		t.Fatal("latestTurnPlainReply must return false for non-person agent_message turns")
	}

	// Truncation is rune-safe.
	if got := truncateWorkerForwardRunes("hello world", 5); got != "hello…" {
		t.Fatalf("truncateWorkerForwardRunes got %q, want %q", got, "hello…")
	}

	// Plain-reply forward text tells the parent not to ping-pong back unless action is needed.
	card := &workerNextCard{
		Kind:      workerForwardKindReply,
		EventID:   "r-1",
		At:        time.Now().Add(time.Hour),
		Minutes:   15,
		Parent:    "Parent chat",
		ParentKey: "crew-1:chat:parent",
		Owner:     "default",
		UserQuery: userQuery,
		ReplyText: replyText,
	}
	msg := workerPlainReplyText("cursor fixes", "agent:user/chat-cursor", card, "timer")
	if !strings.Contains(msg, "Person asked: Check why Cursor tests failed") ||
		!strings.Contains(msg, "PR #9999") ||
		!strings.Contains(msg, "otherwise do not message the worker back") {
		t.Fatalf("unexpected workerPlainReplyText: %s", msg)
	}

	// Forwarding a plain reply clears the countdown and does NOT set workerAwaitingParent (no stuck waiting state).
	dismissedFile := filepath.Join(t.TempDir(), "next-card-dismissed.json")
	restorePath := nextCardDismissedPath
	nextCardDismissedPath = func() (string, error) { return dismissedFile, nil }
	t.Cleanup(func() {
		nextCardDismissedPath = restorePath
		nextCardsWaitingMu.Lock()
		nextCards, nextCardDismissed, nextCardActive = map[string]nextCardEntry{}, nil, nil
		nextCardsWaitingMu.Unlock()
	})
	api := &StreamingAPI{eventStore: events.NewEventStore(50)}
	session := "worker-plain-reply-fwd"
	workerNextCardsMu.Lock()
	workerNextCards[session] = card
	workerNextCardsMu.Unlock()
	if err := api.workerQuestionForwardAction(session, workerNextCardPromptID, "now"); err != nil {
		t.Fatalf("send plain reply now: %v", err)
	}
	if at, _ := workerNextCardDue(session); at != nil {
		t.Fatal("forwarded plain reply should clear countdown")
	}
	if got := api.workerAwaitingParent(session); got != "" {
		t.Fatalf("plain reply forward must not leave worker awaiting parent, got %q", got)
	}

	// Keep for me cancels a plain reply countdown cleanly.
	workerNextCardsMu.Lock()
	workerNextCards[session] = &workerNextCard{Kind: workerForwardKindReply, EventID: "r-2", At: time.Now().Add(time.Hour), Minutes: 15, Parent: "Parent chat", ParentKey: "crew-1:chat:parent"}
	workerNextCardsMu.Unlock()
	if err := api.workerQuestionForwardAction(session, workerNextCardPromptID, "keep"); err != nil {
		t.Fatalf("keep plain reply: %v", err)
	}
	if at, _ := workerNextCardDue(session); at != nil {
		t.Fatal("keep should cancel plain reply countdown")
	}
}

func TestNextCardsAndWorkerCountdownsSurviveRestart(t *testing.T) {
	dir := t.TempDir()
	restoreDismissed := nextCardDismissedPath
	restoreOverdue := workerNextCardRestoreOverdueDelay
	nextCardDismissedPath = func() (string, error) { return filepath.Join(dir, "next-card-dismissed.json"), nil }
	workerNextCardRestoreOverdueDelay = 25 * time.Millisecond

	clearMemory := func() {
		nextCardsWaitingMu.Lock()
		nextCards, nextCardDismissed, nextCardActive = map[string]nextCardEntry{}, nil, nil
		nextCardsWaitingMu.Unlock()
		workerNextCardsMu.Lock()
		for sid, c := range workerNextCards {
			if c != nil && c.timer != nil {
				c.timer.Stop()
			}
			delete(workerNextCards, sid)
		}
		workerNextCardsMu.Unlock()
	}
	clearMemory()
	t.Cleanup(func() {
		clearMemory()
		nextCardDismissedPath = restoreDismissed
		workerNextCardRestoreOverdueDelay = restoreOverdue
	})

	api := &StreamingAPI{
		eventStore:                events.NewEventStore(50),
		activeSessions:            make(map[string]*ActiveSessionInfo),
		trackedWorkflowExecutions: make(map[string]*TrackedWorkflowExecution),
	}

	// 1. Save an active Next steps card (alice) and a plain-reply worker countdown (alice) + another user's card (bob).
	cardAlice := &apicontract.RuntimeNextCard{
		EventID:  "ev-alice-1",
		Summary:  "Ready to ship",
		Question: "Deploy now?",
		Options:  []apicontract.RuntimeNextCardOption{{Text: "Deploy"}, {Text: "Wait"}},
	}
	setActiveNextCardWithMeta("sess-alice-card", cardAlice, "completion", "alice", "Crew/proj-alice")

	cardBob := &apicontract.RuntimeNextCard{
		EventID:  "ev-bob-1",
		Summary:  "Bob work",
		Question: "Ship Bob?",
		Options:  []apicontract.RuntimeNextCardOption{{Text: "Yes"}},
	}
	setActiveNextCardWithMeta("sess-bob-card", cardBob, "completion", "bob", "Crew/proj-bob")

	futureAt := time.Now().Add(10 * time.Minute).UTC()
	overdueAt := time.Now().Add(-2 * time.Minute).UTC()
	workerNextCardsMu.Lock()
	workerNextCards["sess-alice-reply"] = &workerNextCard{
		Kind:          workerForwardKindReply,
		EventID:       "ev-alice-reply-1",
		At:            futureAt,
		Minutes:       15,
		Parent:        "Parent Alice",
		ParentKey:     "crew:chat:parent-alice",
		Owner:         "alice",
		WorkspacePath: "Crew/proj-alice",
		UserQuery:     "Fix the bug",
		ReplyText:     "Fixed in main.",
	}
	workerNextCards["sess-alice-overdue"] = &workerNextCard{
		Kind:          workerForwardKindReply,
		EventID:       "ev-alice-overdue-1",
		At:            overdueAt,
		Minutes:       15,
		Parent:        "Parent Alice",
		ParentKey:     "crew:chat:parent-alice",
		Owner:         "alice",
		WorkspacePath: "Crew/proj-alice",
		UserQuery:     "Overdue ask",
		ReplyText:     "Done earlier.",
	}
	saveWorkerNextCardsLocked()
	workerNextCardsMu.Unlock()

	// 2. Simulate full server restart: wipe all in-memory maps and recover from disk (no SQLite events exist).
	clearMemory()
	api.recoverNextCardsAndWorkerCountdowns()

	// Verify multi-user isolation in collectActiveSessions: alice sees her idle pending sessions, never bob's.
	t.Setenv("MULTI_USER_MODE", "true")
	aliceCtx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "alice", Username: "alice"})
	sessions := api.collectActiveSessions(aliceCtx)
	byID := map[string]*ActiveSessionInfo{}
	for _, s := range sessions {
		byID[s.SessionID] = s
	}
	if _, leaked := byID["sess-bob-card"]; leaked {
		t.Fatal("multi-user isolation violated: bob's persisted next card leaked to alice")
	}
	aliceCardSession := byID["sess-alice-card"]
	if aliceCardSession == nil || aliceCardSession.Status != "idle" || aliceCardSession.RuntimeState == nil ||
		aliceCardSession.RuntimeState.NextCard == nil || aliceCardSession.RuntimeState.NextCard.EventID != "ev-alice-1" ||
		!aliceCardSession.RuntimeState.NextCardWaiting {
		t.Fatalf("expected restored idle session with NextCard for sess-alice-card, got %+v", aliceCardSession)
	}
	aliceReplySession := byID["sess-alice-reply"]
	if aliceReplySession == nil || aliceReplySession.Status != "idle" || aliceReplySession.RuntimeState == nil ||
		aliceReplySession.RuntimeState.ForwardAt == nil || aliceReplySession.RuntimeState.ForwardParent != "Parent Alice" {
		t.Fatalf("expected restored idle session with ForwardAt for sess-alice-reply, got %+v", aliceReplySession)
	}

	// 3. Re-armed overdue timer fires shortly after startup and clears itself from memory + disk.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if at, _ := workerNextCardDue("sess-alice-overdue"); at == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if at, _ := workerNextCardDue("sess-alice-overdue"); at != nil {
		t.Fatal("overdue restored worker countdown should have fired and cleared itself")
	}

	// 4. Dismissing sess-alice-card and keeping sess-alice-reply removes both from disk across another restart.
	api.dismissNextCard("sess-alice-card")
	if err := api.workerQuestionForwardAction("sess-alice-reply", workerNextCardPromptID, "keep"); err != nil {
		t.Fatalf("keep restored countdown: %v", err)
	}
	clearMemory()
	api.recoverNextCardsAndWorkerCountdowns()
	sessionsAfter := api.collectActiveSessions(aliceCtx)
	for _, s := range sessionsAfter {
		if s.SessionID == "sess-alice-card" || s.SessionID == "sess-alice-reply" || s.SessionID == "sess-alice-overdue" {
			t.Fatalf("cleared card/countdown resurrected after second restart: %+v", s)
		}
	}
}
