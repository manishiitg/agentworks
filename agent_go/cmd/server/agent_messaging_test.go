package server

import (
	"context"
	"encoding/json"
	"errors"
	mcpagent "github.com/manishiitg/mcpagent/agent"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	internalevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	pkgevents "github.com/manishiitg/mcpagent/events"
)

// Exercise delivery with the real workspace transport and permissions, while
// replacing only the model turn. Final prose never becomes a conversational reply.
func TestAgentMessagesRequireExplicitRepliesAndKeepInboxOwnership(t *testing.T) {
	env := newTriggerLinkEnv(t)
	env.api.eventStore = openClientIdentityTestStore(t, "attribution-test")
	env.api.agentProfiles = env.svc.registry
	crewOwnerTabsFixture(t, env)
	ctx := internalBotRequestContext(context.Background(), "owner")
	target, err := resolveTriggerTarget(ctx, GetUserFromContext(ctx), "crew:Beta")
	if err != nil {
		t.Fatal(err)
	}
	// Optional Main no longer creates an implicit destination. Select a real
	// named chat so this regression reaches message/reply admission itself.
	profile, err := env.svc.registry.Resolve("work", 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	binding, err := resolveProductConversationBinding(ctx, "owner", profile, "beta:chat:recipient")
	if err != nil {
		t.Fatal(err)
	}
	record, err := defaultProductConversationRegistryStore().resolveOrCreate(ctx, "owner", profile, binding, "")
	if err != nil {
		t.Fatal(err)
	}
	recipientName := "Review agent"
	if _, err := defaultProductConversationRegistryStore().setAgentIdentity(ctx, "owner", "work", record.ConversationKey, &recipientName, nil, "owner"); err != nil {
		t.Fatal(err)
	}
	target, err = env.api.resolveAgentChatTarget(ctx, target, record.ConversationKey)
	if err != nil {
		t.Fatal(err)
	}
	caller := triggerLinkCaller{Stamp: triggerCaller{Type: triggerCallerUser, ID: "owner"}, Label: "External agent"}
	old := agentMessageTurn
	agentMessageTurn = func(api *StreamingAPI, turnCtx context.Context, request map[string]interface{}, session, _ string) (internalSessionTurnResult, error) {
		if err := api.eventStore.SetSessionPersistenceClass(session, internalevents.SessionPersistenceInteractiveChat); err != nil {
			return internalSessionTurnResult{}, err
		}
		query, _ := request["query"].(string)
		clear := api.expectDeliveredAgentMessage(turnCtx, session, query)
		defer clear()
		api.eventStore.AddEvent(session, testUserMessage("delivered-input", query))
		return internalSessionTurnResult{FinalResponse: "implicit final answer must not be forwarded"}, nil
	}
	t.Cleanup(func() { agentMessageTurn = old })
	// #2965: the request is the task; its title defaults to the first line and its ref travels with it.
	taskCtx, err := agentTaskArgsContext(ctx, map[string]interface{}{"action": "ask", "ref": "#1"})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := env.api.sendAgentMessage(taskCtx, "owner", caller, target, "Please check this", "", "submission-first")
	if err != nil {
		t.Fatal(err)
	}
	if receipt["answered_by"] != nil {
		t.Fatal("a new ordinary ask was labelled as an answer", receipt)
	}
	if receipt["to_label"] != recipientName {
		t.Fatalf("receipt names Crew instead of recipient agent: %v", receipt)
	}
	id := receipt["inbox_id"].(string)
	if receipt["accepted"] != true || receipt["call_id"] != nil {
		t.Fatalf("not a message acknowledgement: %v", receipt)
	}
	var conv agentConversation
	deadline := time.Now().Add(5 * time.Second)
	for {
		agentMessageMu.Lock()
		s, readErr := readAgentMessageStore(ctx)
		agentMessageMu.Unlock()
		if readErr != nil {
			t.Fatal(readErr)
		}
		for _, c := range s.Conversations {
			if c.ID == id {
				conv = c
			}
		}
		if len(conv.Messages) > 0 && conv.Messages[0].Delivery == "delivered" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("delivery did not finish: %+v", conv)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if conv.Messages[0].MessageType != "request" || conv.Messages[0].TaskProgress.Session != conv.Endpoints[1].Session {
		t.Fatal("real delivered request lost exact task session")
	}
	if task := conv.Messages[0]; task.Title != "Please check this" || task.Ref != "#1" || !strings.HasPrefix(task.Text, "Ref: #1\n\n") {
		t.Fatalf("request lost its task fields: %+v", task)
	}
	page, err := env.api.readAgentMessages(ctx, "owner", caller, id, 0, 30, 0)
	if err != nil || len(page["messages"].([]map[string]interface{})) != 0 {
		t.Fatalf("final chat leaked: %v %v", page, err)
	}
	recipientName = "Renamed review agent"
	if _, err := defaultProductConversationRegistryStore().setAgentIdentity(ctx, "owner", "work", record.ConversationKey, &recipientName, nil, "owner"); err != nil {
		t.Fatal(err)
	}
	// Read again after renaming: existing inboxes resolve the current exact agent.
	page, err = env.api.readAgentMessages(ctx, "owner", caller, id, 0, 30, 0)
	if err != nil {
		t.Fatal(err)
	}
	sent := page["sent"].([]map[string]interface{})
	if len(sent) != 1 || sent[0]["to_label"] != recipientName || sent[0]["to"] != recipientName {
		t.Fatalf("sent history lost exact recipient: %v", sent)
	}
	chat := conv.Endpoints[1].Session
	// Request JSON and pasted text cannot manufacture the private delivery context.
	clear := env.api.expectDeliveredAgentMessage(ctx, chat, agentMessageText(conv, conv.Messages[0]))
	env.api.eventStore.AddEvent(chat, testUserMessage("typed-envelope", agentMessageText(conv, conv.Messages[0])))
	clear()
	saved, err := env.api.eventStore.ReadDurableChatPage(chat, internalevents.DurableEventPageOptions{Limit: 10, FromStart: true})
	if err != nil || len(saved.Events) != 2 {
		t.Fatalf("durable inputs: %d %v", len(saved.Events), err)
	}
	for index, event := range saved.Events {
		raw, _ := json.Marshal(event.Data.Data)
		var payload struct {
			Metadata map[string]interface{} `json:"metadata"`
		}
		if err := json.Unmarshal(raw, &payload); err != nil {
			t.Fatal(err)
		}
		if index == 0 && (payload.Metadata["source"] != "agent_message" || payload.Metadata["agent_message_inbox"] != id || payload.Metadata["display_content"] != "Ref: #1\n\nPlease check this") {
			t.Fatalf("missing trusted durable fields: %#v", payload.Metadata)
		}
		if index == 1 && payload.Metadata["source"] == "agent_message" {
			t.Fatal("typed envelope acquired agent identity")
		}
	}
	// #2837: a delivered request continues without any model plan. Replacing
	// only the model boundary still exercises store, current admission, exact
	// turn attribution, reservation, and the Stop guard.
	env.api.lastQueryRequests = map[string]QueryRequest{chat: {userID: "owner"}}
	clearTask := env.api.eventStore.ExpectAgentMessageSender(chat, "continue-task", map[string]interface{}{"source": "agent_message", "message_id": conv.Messages[0].ID, "agent_message_inbox": id})
	env.api.eventStore.AddEvent(chat, testUserMessage("request-resumed", "continue-task"))
	clearTask()
	env.api.eventStore.AddEvent(chat, internalevents.Event{ID: "task-end", Type: "unified_completion", Data: pkgevents.NewAgentEvent(internalevents.NewGenericEventData("unified_completion", map[string]interface{}{"status": "completed"}))})
	agentMessageMu.Lock()
	taskStore, e := readAgentMessageStore(ctx)
	if e == nil {
		for i := range taskStore.Conversations {
			if taskStore.Conversations[i].ID == id {
				taskStore.Conversations[i].Messages[0].TaskProgress.NextWake = time.Now().Add(-time.Second)
			}
		}
		e = saveAgentMessageStore(ctx, taskStore)
	}
	agentMessageMu.Unlock()
	if e != nil {
		t.Fatal(e)
	}
	// #2837 live regression: local delivery has already committed its task to
	// the mailbox. Local-mode continuation must read it even without a network
	// checkpoint, and write progress back where explicit replies are stored.
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	previousRun, previousAfter := agentTaskTurn, agentTaskAfter
	wakes := 0
	agentTaskAfter = func(time.Duration, func()) {}
	agentTaskTurn = func(_ *StreamingAPI, session, text string, _ func(error)) bool {
		if session != chat || !strings.Contains(text, "next step") {
			t.Error("wake went to wrong chat/task", session)
		}
		// #8541: synthetic task wakes must carry system_notice_kind="agent_task" so the transcript renders a collapsed notice, never a direct user bubble.
		env.api.eventStore.AddEvent(session, testUserMessage("task-wake-echo", text))
		rows := env.api.eventStore.LastEventsRaw(session, 1)
		um, _ := rows[0].Data.Data.(*pkgevents.UserMessageEvent)
		if um == nil || um.Metadata["source"] != "agent_message" || um.Metadata["system_notice_kind"] != "agent_task" {
			t.Errorf("wake event missing agent_task notice metadata: %#v", um)
		}
		wakes++
		return true
	}
	t.Cleanup(func() { agentTaskTurn = previousRun; agentTaskAfter = previousAfter })
	if !env.api.continueAgentBridgeTask(chat) || wakes != 1 {
		t.Fatal("open request without plan did not wake", wakes)
	}
	agentMessageMu.Lock()
	localTasks, readErr := readAgentMessageStore(ctx)
	agentMessageMu.Unlock()
	if readErr != nil {
		t.Fatal(readErr)
	}
	storedAttempt := 0
	for _, c := range localTasks.Conversations {
		if c.ID == id {
			storedAttempt = c.Messages[0].TaskProgress.Attempts
		}
	}
	if storedAttempt != 1 {
		t.Fatal("local wake progress was not saved in the authoritative inbox", storedAttempt)
	}
	if env.api.stoppedSessions == nil {
		env.api.stoppedSessions = map[string]bool{}
	}
	env.api.markSessionStopped(chat)
	env.api.continueAgentBridgeTask(chat)
	if wakes != 1 {
		t.Fatal("owner Stop woke again", wakes)
	}
	env.api.clearSessionStopped(chat)
	receiver := triggerLinkCaller{Stamp: triggerCaller{Type: triggerCallerCrew, ProfileID: "work", ID: target.stampID()}, Label: target.Label, Path: target.Path, Chat: &codeChat{SessionID: conv.Endpoints[1].Session}}
	if _, err = env.api.sendAgentMessage(agentTaskSendContext(ctx, "done", false), "owner", receiver, triggerTarget{}, "My explicit reply", id, ""); err != nil {
		t.Fatal(err)
	}
	page, err = env.api.readAgentMessages(ctx, "owner", caller, id, 0, 30, 0)
	if err != nil || len(page["messages"].([]map[string]interface{})) != 1 {
		t.Fatalf("explicit reply missing: %v %v", page, err)
	}
	ordinary := page["messages"].([]map[string]interface{})[0]
	if ordinary["message"] != "My explicit reply" {
		t.Fatal("plain agent reply gained an answer prefix", ordinary)
	}
	next := page["next_cursor"].(int)
	page, err = env.api.readAgentMessages(ctx, "owner", caller, id, next, 30, 0)
	if err != nil || len(page["messages"].([]map[string]interface{})) != 0 {
		t.Fatalf("cursor reread: %v %v", page, err)
	}
	retry, err := env.api.sendAgentMessage(taskCtx, "owner", caller, target, "Please check this", "", "submission-first")
	if err != nil || retry["message_id"] != receipt["message_id"] {
		t.Fatalf("uncertain first-send duplicate: %v %v", retry, err)
	}
	fresh, err := env.api.sendAgentMessage(ctx, "owner", caller, target, "Independent agent", "", "")
	if err != nil || fresh["inbox_id"] == id {
		t.Fatalf("fresh agent inbox merged: %v %v", fresh, err)
	}
	// Wait for the second delivery before restoring the injected model turn.
	secondID := fresh["inbox_id"].(string)
	for time.Now().Before(deadline) {
		agentMessageMu.Lock()
		s, _ := readAgentMessageStore(ctx)
		agentMessageMu.Unlock()
		done := false
		for _, c := range s.Conversations {
			if c.ID == secondID && len(c.Messages) > 0 && c.Messages[0].Delivery == "delivered" {
				done = true
			}
		}
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	foreign := triggerLinkCaller{Stamp: triggerCaller{Type: triggerCallerUser, ID: "other"}}
	if _, err = env.api.readAgentMessages(ctx, "other", foreign, id, 0, 30, 0); err == nil {
		t.Fatal("foreign caller read inbox")
	}
	if _, err = env.api.readAgentMessages(ctx, "owner", caller, "", 0, 30, 0); err == nil {
		t.Fatal("ambiguous cursor accepted")
	}
}

// A Crew that sets a wakeup from the chat a message started must be woken in
// that same chat. Its caller key says "session:<id>" (the main-chat form), which
// resolved to a chat that does not exist and left the wakeup undelivered.

func TestFixedMainAndPhysicalMessageChatsStayPinned(t *testing.T) {
	env := newTriggerLinkEnv(t)
	env.api.agentProfiles = env.svc.registry
	root := crewOwnerTabsFixture(t, env)
	ctx := internalBotRequestContext(context.Background(), "owner")
	profile, err := env.svc.registry.Resolve("work", 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	binding, owned, err := resolveConversationBindingForUser(ctx, "owner", profile, "beta")
	if err != nil || !owned {
		t.Fatal(err)
	}
	store := defaultProductConversationRegistryStore()
	original, err := store.resolveOrCreate(ctx, "owner", profile, binding, "")
	if err != nil {
		t.Fatal(err)
	}
	targetBinding, err := resolveProductConversationBinding(ctx, "owner", profile, "beta:chat:reviewer")
	if err != nil {
		t.Fatal(err)
	}
	target, err := store.resolveOrCreate(ctx, "owner", profile, targetBinding, "")
	if err != nil {
		t.Fatal(err)
	}
	endpoint := agentMessageEndpoint{UserID: "owner", Kind: triggerCallerCrew, ID: "beta", Profile: "work", Path: root, Label: "Beta", Session: original.SessionID, ChatKey: "beta"}
	old := agentMessageTurn
	t.Cleanup(func() { agentMessageTurn = old })
	received := ""
	agentMessageTurn = func(_ *StreamingAPI, _ context.Context, _ map[string]interface{}, session, _ string) (internalSessionTurnResult, error) {
		received = session
		return internalSessionTurnResult{}, nil
	}
	for _, check := range []struct{ key, want string }{{"beta", original.SessionID}, {target.ConversationKey, target.SessionID}, {"session:" + original.SessionID, original.SessionID}} {
		// Each address carries its own receiving chat's session.
		endpoint.ChatKey, endpoint.Session = check.key, check.want
		conversation := agentConversation{ID: "message-pointer-test", Endpoints: [2]agentMessageEndpoint{endpoint, endpoint}}
		if _, err := env.api.deliverAgentMessage(ctx, conversation, agentMessage{From: 0, Text: "wake up"}); err != nil {
			t.Fatal(err)
		}
		if received != check.want {
			t.Fatalf("address %q reached %s, want %s", check.key, received, check.want)
		}
	}
}

// PLAT-746: own-agent communications steer in either direction, never across
// another person, Run/guest scope, or an external terminal destination.
func TestOnlySamePersonAgentMessagesSteerIntoOwnerTurn(t *testing.T) {
	asker := agentMessageEndpoint{UserID: "owner", Kind: triggerCallerCrew, ID: "crew", Session: "product-asker", Mode: "builder"}
	replier := agentMessageEndpoint{UserID: "owner", Kind: triggerCallerUser, ID: "reviewer", External: true}
	conv := func(a, r agentMessageEndpoint) agentConversation {
		return agentConversation{ID: "inbox-1", Endpoints: [2]agentMessageEndpoint{a, r}}
	}
	localReplier := asker
	localReplier.Session = "product-replier"
	other := replier
	other.UserID = "colleague"
	runAsker := asker
	runAsker.Mode = "run"
	guestAsker := asker
	guestAsker.Guest = "colleague"
	watcher := agentMessageEndpoint{UserID: "owner", Kind: triggerCallerCrew, ID: "crew", ConditionJob: "watch-1", Mode: "builder"}
	for _, tc := range []struct {
		name string
		c    agentConversation
		m    agentMessage
		want bool
	}{
		{"reply from own agent", conv(asker, replier), agentMessage{From: 1}, true},
		{"external destination", conv(asker, replier), agentMessage{From: 0}, false},
		{"own Crew first request", conv(asker, localReplier), agentMessage{From: 0}, true},
		{"queued work never steers", conv(asker, localReplier), agentMessage{From: 0, QueuedRequest: true}, false},
		{"own Crew follow-up", conv(asker, localReplier), agentMessage{From: 1}, true},
		{"Run sender", conv(runAsker, localReplier), agentMessage{From: 0}, false},
		{"guest sender", conv(guestAsker, localReplier), agentMessage{From: 0}, false},
		{"another person's agent", conv(asker, other), agentMessage{From: 1}, false},
		{"Run chat asker", conv(runAsker, replier), agentMessage{From: 1}, false},
		{"guest asker", conv(guestAsker, replier), agentMessage{From: 1}, false},
		{"person ping", conv(asker, replier), agentMessage{From: 1, Kind: "ping"}, false},
		// #9050: the person's own Watcher steers instead of waiting hours for a long turn to end.
		{"own watcher", conv(watcher, localReplier), agentMessage{From: 0, OwnerOriginated: true}, true},
	} {
		if got := agentMessageMaySteer(tc.c, tc.m); got != tc.want {
			t.Errorf("%s: steerable=%v, want %v", tc.name, got, tc.want)
		}
	}
	// #3579: another person's ask running in the agent's one chat counted as the owner's turn, so the owner's own
	// agent's message steered into it and its answer went to that person. It is Run for them; the message waits, and
	// its own next turn starts as the owner's again, not as that person's.
	api := &StreamingAPI{lastQueryRequests: map[string]QueryRequest{"product-replier": {SharedAgentSender: "colleague"}}}
	fresh := localReplier
	fresh.Mode = ""
	running := conv(asker, api.agentMessageCallerRole(fresh))
	if dest := running.Endpoints[1]; dest.Mode != "run" || dest.Guest != "colleague" || agentMessageMaySteer(running, agentMessage{From: 0}) {
		t.Fatalf("own agent's message may steer into another person's turn: %+v", dest)
	}
	if next := api.agentMessageDeliveryRole(fresh); crewMessageRunMode(next, asker, firstNonEmptyTrimmed(next.Guest, asker.UserID)) {
		t.Fatalf("the owner's next turn started as the other person's: %+v", next)
	}
}

// PLAT-746: an unconfirmed native write used to reopen the same message,
// allowing the worker to send it again. Only a proven no-target may reopen.
func TestAgentSteerUnconfirmedNeverReopensForAutomaticResend(t *testing.T) {
	for _, tc := range []struct {
		name            string
		status          mcpagent.UserMessageDeliveryStatus
		err             error
		wantReopen      bool
		wantUnconfirmed bool
	}{
		{"confirmed", mcpagent.UserMessageDeliveryStatusSentToCLI, nil, false, false},
		{"no target", "", &mcpagent.CodingAgentDeliveryError{Kind: mcpagent.DeliveryErrorKindNoSession}, true, false},
		{"timeout", "", context.DeadlineExceeded, false, true},
		{"queued injection", mcpagent.UserMessageDeliveryStatusQueuedForInjection, nil, false, true},
		{"unknown result", "", nil, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := &StreamingAPI{eventStore: openClientIdentityTestStore(t, "uncertain-steer")}
			const session = "recipient"
			if err := api.eventStore.SetSessionPersistenceClass(session, internalevents.SessionPersistenceInteractiveChat); err != nil {
				t.Fatal(err)
			}
			c := agentConversation{ID: "inbox-test", Endpoints: [2]agentMessageEndpoint{
				{UserID: "owner", Kind: triggerCallerCrew, Session: session, Mode: "builder"},
				{UserID: "owner", Kind: triggerCallerUser, External: true},
			}}
			m := agentMessage{ID: "mail-test", From: 1, Text: "review update", SentAt: time.Now().UTC()}
			handled, err := api.finishAgentMessageSteer(context.Background(), c, m, "native-message", m.Text,
				mcpagent.UserMessageDeliveryResult{DeliveryStatus: tc.status}, tc.err)
			if reopen := !handled && err == nil; reopen != tc.wantReopen {
				t.Fatalf("worker reopen=%t want %t", reopen, tc.wantReopen)
			}
			if errors.Is(err, errAgentMessageSteerUnconfirmed) != tc.wantUnconfirmed {
				t.Fatalf("unconfirmed=%v err=%v", tc.wantUnconfirmed, err)
			}
			rows := api.eventStore.GetAllEventsRaw(session)
			if tc.wantReopen {
				if len(rows) != 0 {
					t.Fatal("unsent message was recorded as delivered")
				}
				return
			}
			if len(rows) != 1 {
				t.Fatalf("message rows=%d want one", len(rows))
			}
			raw, _ := json.Marshal(rows[0])
			if tc.wantUnconfirmed && !strings.Contains(string(raw), `"delivery_status":"unconfirmed"`) {
				t.Fatalf("missing durable unconfirmed receipt: %s", raw)
			}
			if tc.wantUnconfirmed {
				m.Delivery = "unconfirmed"
				c.Messages = []agentMessage{m}
				if pendingInternalAgentMessage(c) {
					t.Fatal("restart would resend unconfirmed mail")
				}
			}
		})
	}
}

// #4357: agentMessageWakeSem must be released once the receiving turn starts
// (so 3 long-running turns never stall a 4th message), and waiting for a wake
// slot must not count against agentMessageDeliveryWait.
func TestAgentMessageWakeSlotsReleaseOnTurnStartAndDontBurnDeliveryTimeout(t *testing.T) {
	env := newTriggerLinkEnv(t)
	env.api.eventStore = openClientIdentityTestStore(t, "wake-slot-test")
	env.api.agentProfiles = env.svc.registry
	crewOwnerTabsFixture(t, env)
	ctx := internalBotRequestContext(context.Background(), "owner")
	baseTarget, err := resolveTriggerTarget(ctx, GetUserFromContext(ctx), "crew:Beta")
	if err != nil {
		t.Fatal(err)
	}
	profile, err := env.svc.registry.Resolve("work", 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	makeRecipient := func(chatKey, name string) triggerTarget {
		t.Helper()
		binding, err := resolveProductConversationBinding(ctx, "owner", profile, chatKey)
		if err != nil {
			t.Fatal(err)
		}
		record, err := defaultProductConversationRegistryStore().resolveOrCreate(ctx, "owner", profile, binding, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := defaultProductConversationRegistryStore().setAgentIdentity(ctx, "owner", "work", record.ConversationKey, &name, nil, "owner"); err != nil {
			t.Fatal(err)
		}
		target, err := env.api.resolveAgentChatTarget(ctx, baseTarget, record.ConversationKey)
		if err != nil {
			t.Fatal(err)
		}
		return target
	}
	waitDelivered := func(inboxID string) agentMessage {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			agentMessageMu.Lock()
			s, readErr := readAgentMessageStore(ctx)
			agentMessageMu.Unlock()
			if readErr != nil {
				t.Fatal(readErr)
			}
			for _, c := range s.Conversations {
				if c.ID == inboxID && len(c.Messages) > 0 {
					m := c.Messages[0]
					if m.Delivery == "delivered" || m.Delivery == "undeliverable" {
						return m
					}
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("message in %s did not finish delivery", inboxID)
			}
			time.Sleep(15 * time.Millisecond)
		}
	}

	caller := triggerLinkCaller{Stamp: triggerCaller{Type: triggerCallerUser, ID: "owner"}, Label: "Coordinator"}
	oldTurn := agentMessageTurn
	t.Cleanup(func() { agentMessageTurn = oldTurn })

	// Part 1: 3 running turns must not block a 4th message from starting.
	startedCh := make(chan string, 8)
	unblockTurns := make(chan struct{})
	agentMessageTurn = func(api *StreamingAPI, turnCtx context.Context, request map[string]interface{}, session, _ string) (internalSessionTurnResult, error) {
		startedCh <- session
		<-unblockTurns
		return internalSessionTurnResult{FinalResponse: "ok"}, nil
	}
	recipients := []triggerTarget{
		makeRecipient("beta:chat:wake-1", "Wake 1"),
		makeRecipient("beta:chat:wake-2", "Wake 2"),
		makeRecipient("beta:chat:wake-3", "Wake 3"),
		makeRecipient("beta:chat:wake-4", "Wake 4"),
	}
	inboxes := make([]string, 0, len(recipients))
	for i := 0; i < 3; i++ {
		receipt, err := env.api.sendAgentMessage(ctx, "owner", caller, recipients[i], "long task", "", "wake-sub-"+string(rune('1'+i)))
		if err != nil {
			t.Fatal(err)
		}
		inboxes = append(inboxes, receipt["inbox_id"].(string))
	}
	for i := 0; i < 3; i++ {
		select {
		case <-startedCh:
		case <-time.After(5 * time.Second):
			t.Fatalf("only %d of 3 initial turns started", i)
		}
	}
	// All 3 turns are now running and blocked; a 4th message must still start.
	receipt4, err := env.api.sendAgentMessage(ctx, "owner", caller, recipients[3], "fourth task", "", "wake-sub-4")
	if err != nil {
		t.Fatal(err)
	}
	inboxes = append(inboxes, receipt4["inbox_id"].(string))
	select {
	case <-startedCh:
	case <-time.After(5 * time.Second):
		close(unblockTurns)
		t.Fatal("4th agent message stalled while 3 receiving turns were running")
	}
	close(unblockTurns)
	for _, id := range inboxes {
		if m := waitDelivered(id); m.Delivery != "delivered" {
			t.Fatalf("inbox %s delivery=%q err=%q, want delivered", id, m.Delivery, m.Error)
		}
	}

	// Part 2: waiting on a full wake semaphore must not burn agentMessageDeliveryWait.
	oldWait := agentMessageDeliveryWait
	agentMessageDeliveryWait = 120 * time.Millisecond
	t.Cleanup(func() { agentMessageDeliveryWait = oldWait })

	agentMessageTurn = func(api *StreamingAPI, turnCtx context.Context, request map[string]interface{}, session, _ string) (internalSessionTurnResult, error) {
		return internalSessionTurnResult{FinalResponse: "ok"}, nil
	}
	slots := cap(agentMessageWakeSem)
	for i := 0; i < slots; i++ {
		agentMessageWakeSem <- struct{}{}
	}
	released := false
	defer func() {
		if !released {
			for i := 0; i < slots; i++ {
				<-agentMessageWakeSem
			}
		}
	}()
	recipient5 := makeRecipient("beta:chat:wake-5", "Wake 5")
	receipt5, err := env.api.sendAgentMessage(ctx, "owner", caller, recipient5, "queued behind full slots", "", "wake-sub-5")
	if err != nil {
		t.Fatal(err)
	}
	inbox5 := receipt5["inbox_id"].(string)
	// Hold all wake slots longer than agentMessageDeliveryWait.
	time.Sleep(250 * time.Millisecond)
	for i := 0; i < slots; i++ {
		<-agentMessageWakeSem
	}
	released = true
	m5 := waitDelivered(inbox5)
	if m5.Delivery != "delivered" || m5.DeliveryAttempts != 0 {
		t.Fatalf("message timed out while waiting for wake slot: delivery=%q attempts=%d err=%q", m5.Delivery, m5.DeliveryAttempts, m5.Error)
	}
}

// A delivered message held its chat's delivery lane until the turn it started ended, so later messages to that
// chat (Slack watch replies, worker updates) queued behind a long turn without reaching the busy check
// (busy_waits=0, ~15 min lag). Once the turn runs in the chat, the lane must be free; the message still counts as
// delivered when its turn ends.
func TestAgentMessageReleasesChatLaneOnceItsTurnRuns(t *testing.T) {
	env := newTriggerLinkEnv(t)
	env.api.eventStore = openClientIdentityTestStore(t, "release-lane-test")
	env.api.agentProfiles = env.svc.registry
	crewOwnerTabsFixture(t, env)
	ctx := internalBotRequestContext(context.Background(), "owner")
	baseTarget, err := resolveTriggerTarget(ctx, GetUserFromContext(ctx), "crew:Beta")
	if err != nil {
		t.Fatal(err)
	}
	profile, err := env.svc.registry.Resolve("work", 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	binding, err := resolveProductConversationBinding(ctx, "owner", profile, "beta:chat:release-lane")
	if err != nil {
		t.Fatal(err)
	}
	record, err := defaultProductConversationRegistryStore().resolveOrCreate(ctx, "owner", profile, binding, "")
	if err != nil {
		t.Fatal(err)
	}
	name := "Busy agent"
	if _, err := defaultProductConversationRegistryStore().setAgentIdentity(ctx, "owner", "work", record.ConversationKey, &name, nil, "owner"); err != nil {
		t.Fatal(err)
	}
	target, err := env.api.resolveAgentChatTarget(ctx, baseTarget, record.ConversationKey)
	if err != nil {
		t.Fatal(err)
	}

	var running atomic.Bool
	oldOccupied := agentMessageTurnOccupied
	agentMessageTurnOccupied = func(_ *StreamingAPI, session string) bool { return session != "" && running.Load() }
	oldTurn := agentMessageTurn
	t.Cleanup(func() { agentMessageTurn = oldTurn; agentMessageTurnOccupied = oldOccupied })
	started := make(chan string, 1)
	finish := make(chan struct{})
	agentMessageTurn = func(_ *StreamingAPI, _ context.Context, _ map[string]interface{}, session, _ string) (internalSessionTurnResult, error) {
		running.Store(true)
		defer running.Store(false)
		started <- session
		<-finish
		return internalSessionTurnResult{FinalResponse: "ok"}, nil
	}

	caller := triggerLinkCaller{Stamp: triggerCaller{Type: triggerCallerUser, ID: "owner"}, Label: "Coordinator"}
	receipt, err := env.api.sendAgentMessage(ctx, "owner", caller, target, "long task", "", "release-lane-1")
	if err != nil {
		t.Fatal(err)
	}
	var session string
	select {
	case session = <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the receiving turn did not start")
	}
	got := make(chan struct{})
	go func() {
		lane := lockAgentMessageLane("owner:" + session)
		lane.Unlock()
		close(got)
	}()
	select {
	case <-got:
	case <-time.After(3 * time.Second):
		close(finish)
		t.Fatal("the chat's delivery lane stayed held while the delivered turn was running")
	}
	close(finish)
	inbox := receipt["inbox_id"].(string)
	deadline := time.Now().Add(5 * time.Second)
	for {
		agentMessageMu.Lock()
		s, readErr := readAgentMessageStore(ctx)
		agentMessageMu.Unlock()
		if readErr != nil {
			t.Fatal(readErr)
		}
		delivered := false
		for _, c := range s.Conversations {
			if c.ID == inbox && len(c.Messages) > 0 && c.Messages[0].Delivery == "delivered" {
				delivered = true
			}
		}
		if delivered {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the message was not recorded as delivered after its turn ended")
		}
		time.Sleep(15 * time.Millisecond)
	}
}
