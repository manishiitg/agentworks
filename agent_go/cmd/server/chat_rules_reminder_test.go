package server

import (
	"testing"
	"time"

	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	agentevents "github.com/manishiitg/mcpagent/events"
)

func chatRulesReply(at time.Time, text string) storeevents.Event {
	return storeevents.Event{Type: string(agentevents.EventTypeUnifiedCompletion), Timestamp: at, Data: &agentevents.AgentEvent{Data: &agentevents.UnifiedCompletionEvent{FinalResult: text}}}
}

func TestChatRulesReminderOnlyWhenRulesMayFade(t *testing.T) {
	session := "chat-rules-test"
	defer func() {
		chatRulesReminders.Lock()
		delete(chatRulesReminders.bySession, session)
		chatRulesReminders.Unlock()
	}()
	t0 := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	if r := chatRulesReminderReason(session, "m0", t0, true, nil); r != "" {
		t.Fatalf("first turn the server sees: the app has the instructions, got %q", r)
	}
	if r := chatRulesReminderReason(session, "m1", t0.Add(time.Minute), true, nil); r != "" {
		t.Fatalf("an ordinary turn gets nothing, got %q", r)
	}
	if r := chatRulesReminderReason(session, "m1", t0.Add(time.Minute), true, nil); r != "" {
		t.Fatalf("the same message resolved twice is one turn, got %q", r)
	}
	// Card on, three replies asked the person something with no card.
	at := t0.Add(2 * time.Minute)
	ignored := []storeevents.Event{chatRulesReply(at, "Build it?"), chatRulesReply(at, "Which one?"), chatRulesReply(at, "Merge now?")}
	if r := chatRulesReminderReason(session, "m2", t0.Add(3*time.Minute), true, ignored); r != "not_followed" {
		t.Fatalf("an ignored card is reminded, got %q", r)
	}
	followed := []storeevents.Event{chatRulesReply(t0.Add(4*time.Minute), "Done?\n\n```next\n{}\n```"), chatRulesReply(t0.Add(4*time.Minute), "Ok?"), chatRulesReply(t0.Add(4*time.Minute), "So?")}
	if r := chatRulesReminderReason(session, "m3", t0.Add(5*time.Minute), true, followed); r != "" {
		t.Fatalf("a followed card needs no reminder, got %q", r)
	}
	compacted := []storeevents.Event{{Type: string(agentevents.ContextCompaction), Timestamp: t0.Add(6 * time.Minute), Data: &agentevents.AgentEvent{Data: &agentevents.ContextCompactionEvent{Phase: "end"}}}}
	if r := chatRulesReminderReason(session, "m4", t0.Add(7*time.Minute), true, compacted); r != "compaction" {
		t.Fatalf("a compaction is followed by a reminder, got %q", r)
	}
	if r := chatRulesReminderReason(session, "m5", t0.Add(7*time.Hour), true, nil); r != "long_break" {
		t.Fatalf("a long break is followed by a reminder, got %q", r)
	}
	now := t0.Add(7 * time.Hour)
	for i := 1; i < chatRulesEveryTurns; i++ {
		now = now.Add(time.Minute)
		if r := chatRulesReminderReason(session, "n"+time.Duration(i).String(), now, true, nil); r != "" {
			t.Fatalf("turn %d: no reminder before the fallback, got %q", i, r)
		}
	}
	if r := chatRulesReminderReason(session, "n-last", now.Add(time.Minute), true, nil); r != "every_20" {
		t.Fatalf("the fallback reminds every %d messages, got %q", chatRulesEveryTurns, r)
	}
}

func TestChatRulesReminderSurvivesRestartAndMatchesQuestionsWithOptions(t *testing.T) {
	t0 := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)

	// Questions followed by option lists or parenthetical notes count; URL query strings do not.
	if !chatRulesReplyAskedQuestion("Which option do you want?\n1. Option A\n2. Option B") {
		t.Fatal("question followed by option list must be detected")
	}
	if !chatRulesReplyAskedQuestion("Deploy to Excellence now? (needs restart)") {
		t.Fatal("question followed by parenthetical note must be detected")
	}
	if chatRulesReplyAskedQuestion("Merged cleanly. See https://example.com/run?id=123 for details.") {
		t.Fatal("URL query string must not count as a question")
	}

	// Resumed chat after restart with 3 prior questioning replies lacking ```next fires not_followed immediately.
	sIgnored := "chat-rules-restart-ignored"
	defer func() {
		chatRulesReminders.Lock()
		delete(chatRulesReminders.bySession, sIgnored)
		chatRulesReminders.Unlock()
	}()
	priorIgnored := []storeevents.Event{
		chatRulesReply(t0.Add(1*time.Minute), "Which option?\n- A\n- B"),
		chatRulesReply(t0.Add(2*time.Minute), "Should I merge? (ready)"),
		chatRulesReply(t0.Add(3*time.Minute), "Deploy now?"),
	}
	if r := chatRulesReminderReason(sIgnored, "after-restart-1", t0.Add(5*time.Minute), true, priorIgnored); r != "not_followed" {
		t.Fatalf("resumed chat ignoring cards before restart = %q, want not_followed", r)
	}

	// Resumed chat whose recent reply DID include ```next stays quiet after restart.
	sHealthy := "chat-rules-restart-healthy"
	defer func() {
		chatRulesReminders.Lock()
		delete(chatRulesReminders.bySession, sHealthy)
		chatRulesReminders.Unlock()
	}()
	priorHealthy := []storeevents.Event{
		chatRulesReply(t0.Add(1*time.Minute), "Which option?"),
		chatRulesReply(t0.Add(2*time.Minute), "Ready?\n\n```next\n{\"question\":\"Go?\",\"options\":[\"Yes\"]}\n```"),
		chatRulesReply(t0.Add(3*time.Minute), "Next?"),
	}
	if r := chatRulesReminderReason(sHealthy, "after-restart-2", t0.Add(5*time.Minute), true, priorHealthy); r != "" {
		t.Fatalf("healthy resumed chat after restart = %q, want empty", r)
	}

	// Resumed chat after a 7h break across a restart fires long_break immediately.
	sBreak := "chat-rules-restart-break"
	defer func() {
		chatRulesReminders.Lock()
		delete(chatRulesReminders.bySession, sBreak)
		chatRulesReminders.Unlock()
	}()
	priorOld := []storeevents.Event{chatRulesReply(t0, "Done.\n\n```next\n{\"question\":\"Next?\",\"options\":[\"Yes\"]}\n```")}
	if r := chatRulesReminderReason(sBreak, "after-restart-3", t0.Add(7*time.Hour), true, priorOld); r != "long_break" {
		t.Fatalf("resumed chat after 7h break = %q, want long_break", r)
	}

	// A prior reminder user_message before restart advances lastReminder so the same ignored replies don't double-remind.
	sReminded := "chat-rules-restart-reminded"
	defer func() {
		chatRulesReminders.Lock()
		delete(chatRulesReminders.bySession, sReminded)
		chatRulesReminders.Unlock()
	}()
	priorReminded := append(append([]storeevents.Event(nil), priorIgnored...),
		storeevents.Event{
			Type:      string(agentevents.UserMessage),
			Timestamp: t0.Add(4 * time.Minute),
			Data:      &agentevents.AgentEvent{Data: &agentevents.UserMessageEvent{Content: "ok\n\n" + chatRepliesMarker + " Reminder: end a reply..."}},
		},
	)
	if r := chatRulesReminderReason(sReminded, "after-restart-4", t0.Add(5*time.Minute), true, priorReminded); r != "" {
		t.Fatalf("already-reminded chat after restart = %q, want empty", r)
	}
}

// A parent or worker chat forgot the link after compaction (owner, 14 Dec): the relationship reminder rides on any
// turn, including one another agent sent, and only when the link may have faded; a restarted server reminds a
// compacted chat once, but not one already reminded after its compaction.
func TestRelationshipReminderAfterCompactionOnAnyTurn(t *testing.T) {
	session, restarted, reminded := "relationship-test", "relationship-restart", "relationship-reminded"
	defer func() {
		relationshipReminders.Lock()
		delete(relationshipReminders.bySession, session)
		delete(relationshipReminders.bySession, restarted)
		delete(relationshipReminders.bySession, reminded)
		relationshipReminders.Unlock()
	}()
	t0 := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	if r := relationshipReminderReason(session, "agent-msg-1", t0, nil); r != "" {
		t.Fatalf("a fresh chat has the link in its instructions, got %q", r)
	}
	if r := relationshipReminderReason(session, "agent-msg-2", t0.Add(time.Minute), nil); r != "" {
		t.Fatalf("an ordinary turn gets nothing, got %q", r)
	}
	compacted := storeevents.Event{Type: string(agentevents.ContextCompaction), Timestamp: t0.Add(2 * time.Minute), Data: &agentevents.AgentEvent{Data: &agentevents.ContextCompactionEvent{Phase: "end"}}}
	if r := relationshipReminderReason(session, "agent-msg-3", t0.Add(3*time.Minute), []storeevents.Event{compacted}); r != "compaction" {
		t.Fatalf("a compaction is followed by the relationship reminder, got %q", r)
	}
	// The chat rules reminder keeps its own state: the relationship reminder did not use up its compaction reminder.
	if _, tracked := chatRulesReminders.bySession[session]; tracked {
		t.Fatal("the relationship reminder must not share the chat rules reminder's state")
	}

	prior := []storeevents.Event{chatRulesReply(t0, "done"), compacted}
	if r := relationshipReminderReason(restarted, "after-restart", t0.Add(3*time.Minute), prior); r != "compaction" {
		t.Fatalf("after a restart a compacted chat is reminded once, got %q", r)
	}
	alreadyReminded := append(prior, storeevents.Event{Type: string(agentevents.UserMessage), Timestamp: t0.Add(150 * time.Second),
		Data: &agentevents.AgentEvent{Data: &agentevents.UserMessageEvent{Content: "hi\n\n" + chatRepliesMarker + " Reminder: You have 2 workers " + relationshipReminderMarker + ": ..."}}})
	if r := relationshipReminderReason(reminded, "after-restart", t0.Add(3*time.Minute), alreadyReminded); r != "" {
		t.Fatalf("a chat reminded after its compaction is not reminded again on restart, got %q", r)
	}
}
