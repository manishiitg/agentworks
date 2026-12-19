package server

import (
	"context"
	"strings"
	"testing"
)

// Owner, 27 Nov: the rules live in the chat's prompt; the person's message carries nothing unless a reminder is due.
func TestChatRulesLiveInThePromptNotTheMessage(t *testing.T) {
	on := ProductAgentIdentity{ReplyStyle: "concise", NextSteps: "on", UnrelatedTask: "ask"}
	prompt := chatReplyStylePrompt(on)
	if !strings.Contains(prompt, "```next") || !strings.Contains(prompt, "Reply concisely") || !strings.Contains(prompt, "new tab") || !strings.Contains(prompt, "never an agent message") {
		t.Fatalf("card, style and unrelated question are prompt rules for the person's own turns, got %q", prompt)
	}
	if note := chatRulesTurnNote(on, true, false, false, false); note != "" {
		t.Fatalf("the person's message stays what they typed, got %q", note)
	}
	note := chatRulesTurnNote(on, true, true, false, false)
	if !strings.HasPrefix(note, chatRepliesMarker) || !strings.Contains(note, "Reminder") || len(note) > 220 {
		t.Fatalf("a due reminder is one short marked line, got %q", note)
	}
	if note := chatRulesTurnNote(on, true, true, false, true); !strings.Contains(note, "Plan turn") || !strings.Contains(note, "do not include") {
		t.Fatalf("a plan turn suppresses the next card even when a reminder would be due, got %q", note)
	}
	if note := chatRulesTurnNote(ProductAgentIdentity{NextSteps: "off", UnrelatedTask: "ask"}, true, true, false, true); note != "" {
		t.Fatalf("a plan turn with next card already off adds no note, got %q", note)
	}
	if note := chatRulesTurnNote(on, false, false, false, false); !strings.Contains(note, "not from the person") {
		t.Fatalf("an agent/schedule/Slack turn is told the rules don't apply, got %q", note)
	}
	// Owner 8 Dec: a worker's scheduled turn may end with a next card, since it goes to the parent when nobody picks.
	if note := chatRulesTurnNote(on, false, false, true, false); !strings.Contains(note, "```next") {
		t.Fatalf("a worker's own unattended turn is allowed its next card, got %q", note)
	}
	if note := chatRulesTurnNote(ProductAgentIdentity{ReplyStyle: "concise", NextSteps: "off", UnrelatedTask: "here"}, false, true, false, false); note != "" {
		t.Fatalf("with no card or question on, nothing is ever added, got %q", note)
	}
	if !isNativePlanTurnRequest(&QueryRequest{Query: "add auth", PlanMode: true}) || !isNativePlanTurnRequest(&QueryRequest{Query: "/plan add auth"}) {
		t.Fatal("plan switch and /plan <task> must be recognized as plan turns")
	}
	if isNativePlanTurnRequest(&QueryRequest{Query: "/plan"}) || isNativePlanTurnRequest(&QueryRequest{Query: "add auth", PlanMode: true, AgentMessageInbox: "inbox-1"}) {
		t.Fatal("bare /plan and agent messages must not be treated as plan turns")
	}
	if line := chatReplyStylePrompt(ProductAgentIdentity{ReplyStyle: "Learning"}); !strings.Contains(line, "Teach as you go") {
		t.Fatalf("the style is a prompt line, got %q", line)
	}
	// #8206: with every setting off, only "Asking your person" remains, and it carries the card format itself,
	// because asking the person in the chat replaced the Needs-you card.
	if line := chatReplyStylePrompt(ProductAgentIdentity{NextSteps: "off", UnrelatedTask: "here", TrackStepsOff: true}); !strings.HasPrefix(line, "\n\nAsking your person") || !strings.Contains(line, "```next") {
		t.Fatalf("with the card off the prompt still says how to ask the person, got %q", line)
	}
	if line := chatReplyStylePrompt(ProductAgentIdentity{}); !strings.Contains(line, "```next") || !strings.Contains(line, "Plan first") || !strings.Contains(line, "ask whether to open a new tab") || !strings.Contains(line, "Track steps") {
		t.Fatalf("new chats default to Ask me, Summary and next steps, Suggest Goal or Plan first and Track steps, got %q", line)
	}
}

func TestChatReplyStyleAcceptsOnlyOfferedStyles(t *testing.T) {
	for _, style := range chatReplyStyles {
		if _, err := normalizeChatReplyStyle(style); err != nil {
			t.Fatalf("offered style %q refused: %v", style, err)
		}
	}
	if _, err := normalizeChatReplyStyle("pirate"); err == nil {
		t.Fatal("an unknown style must be refused")
	}
	view := chatRepliesViewFor(ProductAgentIdentity{})
	if view.Style != "default" || !view.NextSteps || !view.GoalPlan || !view.SuggestLearning || view.UnrelatedTask != "ask" {
		t.Fatalf("a new chat defaults to Default style with Ask me, Summary and next steps, Suggest Goal or Plan first, and Suggest learning on, got %+v", view)
	}
	if chatRepliesViewFor(ProductAgentIdentity{NextSteps: "off"}).NextSteps {
		t.Fatal("a chat that turned the card off shows it off")
	}
}

func TestChatUnrelatedTaskDefaultsToAsk(t *testing.T) {
	if line := chatReplyStylePrompt(ProductAgentIdentity{}); !strings.Contains(line, "ask whether to open a new tab") {
		t.Fatalf("a new chat defaults to Ask me for unrelated work, got %q", line)
	}
	if line := chatReplyStylePrompt(ProductAgentIdentity{UnrelatedTask: "ask"}); !strings.Contains(line, "ask whether to open a new tab") {
		t.Fatalf("Ask me is a prompt rule, got %q", line)
	}
	if line := chatReplyStylePrompt(ProductAgentIdentity{UnrelatedTask: "new_tab"}); !strings.Contains(line, "open a new tab") || !strings.Contains(line, "`sessions` action=open") {
		t.Fatalf("new_tab is a prompt line naming how to open the tab, got %q", line)
	}
	// Asking the person is always on (86b665377b); with every other choice off it is all the prompt adds.
	if line := chatReplyStylePrompt(ProductAgentIdentity{UnrelatedTask: "here", NextSteps: "off", TrackStepsOff: true}); line != chatAskPersonPrompt(false) {
		t.Fatalf("here with card off adds only the ask-your-person rule, got %q", line)
	}
	if _, err := normalizeChatUnrelatedTask("sometimes"); err == nil {
		t.Fatal("an unknown choice must be refused")
	}
	if got, err := normalizeChatUnrelatedTask("here"); err != nil || got != "here" {
		t.Fatalf("explicit here must persist as \"here\" so turning Ask me off sticks, got %q (%v)", got, err)
	}
	view := chatRepliesViewFor(ProductAgentIdentity{})
	if view.UnrelatedTask != "ask" || len(view.UnrelatedTasks) != 3 {
		t.Fatalf("a new chat shows Ask me, got %+v", view)
	}
	if view := chatRepliesViewFor(ProductAgentIdentity{UnrelatedTask: "here"}); view.UnrelatedTask != "here" {
		t.Fatalf("explicit here shows Do it here, got %+v", view)
	}
}

// #4339: the chat-settings note is only on turns the person typed in the app; another agent's message and a
// Watcher event (delivered as an agent message) never get it, and a batch only when the person typed in it.
func TestChatPersonAppTurnOnlyForThePersonsOwnMessages(t *testing.T) {
	ctx := context.Background()
	if !chatPersonAppTurn(ctx, &QueryRequest{Query: "hi"}, "chat-1") {
		t.Fatal("the person's own typed turn lost the note")
	}
	if chatPersonAppTurn(ctx, &QueryRequest{Query: "event", AgentMessageInbox: "inbox-1"}, "chat-1") {
		t.Fatal("an agent message or Watcher event got the note")
	}
	delivered := context.WithValue(ctx, deliveredAgentMessageKey{}, map[string]interface{}{"source": "agent_message"})
	if chatPersonAppTurn(delivered, &QueryRequest{Query: "event"}, "chat-1") {
		t.Fatal("a delivered agent message without an inbox got the note")
	}
	if chatPersonAppTurn(context.WithValue(ctx, deliveredAgentMessageKey{}, map[string]interface{}{"source": "owner_app"}), &QueryRequest{Query: "x"}, "chat-1") {
		t.Fatal("the owner's other AI app got the note")
	}
	if chatPersonAppTurn(context.WithValue(ctx, deliveredAgentMessageKey{}, map[string]interface{}{"source": "queued_batch"}), &QueryRequest{Query: "x"}, "chat-1") {
		t.Fatal("a batch of agent messages got the note")
	}
	if !chatPersonAppTurn(context.WithValue(ctx, deliveredAgentMessageKey{}, map[string]interface{}{"source": "queued_batch", "combined_person_input": true}), &QueryRequest{Query: "x"}, "chat-1") {
		t.Fatal("a batch the person typed in lost the note")
	}
	if chatPersonAppTurn(ctx, &QueryRequest{Query: "x", TriggeredBy: "schedule"}, "chat-1") || chatPersonAppTurn(ctx, &QueryRequest{Query: "x", IsAutoNotification: true}, "chat-1") {
		t.Fatal("a schedule or automatic notification got the note")
	}
}

// Owner, 29 Nov: the Replies settings are one choice per person for all their chats, and Suggest Goal or Plan
// first can be turned off.
func TestChatRepliesArePerPersonWithGoalPlanSwitch(t *testing.T) {
	chatA := ProductAgentIdentity{ReplyStyle: "learning", NextSteps: "on"}
	off := false
	style := "concise"
	pref := chatRepliesPreferences{}.changed(false, chatA, chatRepliesChange{ReplyStyle: &style, GoalPlan: &off})
	if pref.ReplyStyle != "concise" || pref.NextSteps != "on" || !pref.GoalPlanOff {
		t.Fatalf("the first change starts from the chat it was made in, got %+v", pref)
	}
	chatB := pref.applyTo(ProductAgentIdentity{ReplyStyle: "explanatory", AccessMode: "auto_review"})
	if chatB.ReplyStyle != "concise" || chatB.NextSteps != "on" || !chatB.GoalPlanOff || chatB.AccessMode != "auto_review" {
		t.Fatalf("every chat follows the person's saved Replies choice and keeps the rest, got %+v", chatB)
	}
	on := true
	if again := pref.changed(true, ProductAgentIdentity{ReplyStyle: "proactive"}, chatRepliesChange{NextSteps: &off}); again.ReplyStyle != "concise" || again.NextSteps != "off" {
		t.Fatalf("a later change keeps the saved choices, not another chat's, got %+v", again)
	}
	if back := pref.changed(true, chatA, chatRepliesChange{GoalPlan: &on}); back.GoalPlanOff {
		t.Fatal("Suggest Goal or Plan first turns back on")
	}
	// Track steps is the person's switch like the others: off drops its prompt line and shows unchecked.
	if steps := pref.changed(true, chatA, chatRepliesChange{TrackSteps: &off}); !steps.TrackStepsOff || strings.Contains(chatReplyStylePrompt(steps.applyTo(chatA)), "Track steps") || chatRepliesViewFor(steps.applyTo(chatA)).TrackSteps {
		t.Fatalf("Track steps off is saved, leaves the prompt and shows off, got %+v", steps)
	}
	// Suggest learning (#9152): on by default, persisted per user, disabled when either Suggest learning or Summary and next steps is off.
	if !chatSuggestLearningActive(ProductAgentIdentity{}) {
		t.Fatal("Suggest learning must be active by default")
	}
	if chatSuggestLearningActive(ProductAgentIdentity{NextSteps: "off"}) {
		t.Fatal("turning Summary and next steps off must also disable Suggest learning")
	}
	learnOff := pref.changed(true, chatA, chatRepliesChange{SuggestLearning: &off})
	if !learnOff.SuggestLearningOff || chatRepliesViewFor(learnOff.applyTo(chatA)).SuggestLearning || chatSuggestLearningActive(learnOff.applyTo(chatA)) {
		t.Fatalf("Suggest learning off must persist, show unchecked, and disable active state, got %+v", learnOff)
	}
	if learnBack := learnOff.changed(true, chatA, chatRepliesChange{SuggestLearning: &on}); learnBack.SuggestLearningOff || !chatRepliesViewFor(learnBack.applyTo(chatA)).SuggestLearning || !chatSuggestLearningActive(learnBack.applyTo(chatA)) {
		t.Fatalf("Suggest learning must turn back on cleanly, got %+v", learnBack)
	}
	const sampleLearnPrompt = " Optional learn pill."
	if got := chatNextStepsPrompt(ProductAgentIdentity{NextSteps: "on"}, sampleLearnPrompt); !strings.Contains(got, sampleLearnPrompt) {
		t.Fatalf("expected learn prompt when both Summary and next steps and Suggest learning are on, got %q", got)
	}
	if got := chatNextStepsPrompt(ProductAgentIdentity{NextSteps: "on", SuggestLearningOff: true}, sampleLearnPrompt); strings.Contains(got, sampleLearnPrompt) {
		t.Fatalf("expected learn prompt omitted when Suggest learning is off, got %q", got)
	}
	if got := chatNextStepsPrompt(ProductAgentIdentity{NextSteps: "off"}, sampleLearnPrompt); got != "" {
		t.Fatalf("expected empty next-steps prompt when Summary and next steps is off, got %q", got)
	}
	prompt := chatReplyStylePrompt(chatB)
	if !strings.Contains(prompt, "```next") || strings.Contains(prompt, "Plan first") {
		t.Fatalf("with Suggest Goal or Plan first off the card has no goal or plan answers, got %q", prompt)
	}
	if view := chatRepliesViewFor(chatB); view.GoalPlan || !view.NextSteps {
		t.Fatalf("the menu shows the person's switches, got %+v", view)
	}
	if !strings.Contains(chatReplyStylePrompt(ProductAgentIdentity{NextSteps: "on"}), "Plan first") || !chatRepliesViewFor(ProductAgentIdentity{}).GoalPlan {
		t.Fatal("Suggest Goal or Plan first is on by default")
	}
	if got := chatRepliesFor(context.Background(), "", chatA); got.ReplyStyle != "learning" {
		t.Fatalf("with no saved settings a chat keeps its own, got %+v", got)
	}
	// When both UnrelatedTask=ask and NextSteps are on, the person-only scope sentence appears once and names both.
	both := chatReplyStylePrompt(ProductAgentIdentity{NextSteps: "on", UnrelatedTask: "ask"})
	if count := strings.Count(both, "never an agent message"); count != 1 || !strings.Contains(both, "Applies to the card and unrelated-work question") {
		t.Fatalf("expected combined person-only scope sentence once when both rules are on, got %d in %q", count, both)
	}
	// When only one rule is on, the scope sentence names only that rule.
	onlyAsk := chatReplyStylePrompt(ProductAgentIdentity{NextSteps: "off", UnrelatedTask: "ask"})
	if !strings.Contains(onlyAsk, "Applies to the unrelated-work question only") || strings.Contains(onlyAsk, "Applies to the card") {
		t.Fatalf("expected ask-only scope sentence when card is off, got %q", onlyAsk)
	}
	onlyCard := chatReplyStylePrompt(ProductAgentIdentity{NextSteps: "on", UnrelatedTask: "here"})
	if !strings.Contains(onlyCard, "Applies to the card only") || strings.Contains(onlyCard, "unrelated-work question") {
		t.Fatalf("expected card-only scope sentence when unrelated_task=here, got %q", onlyCard)
	}
}

func TestSetTabModelCatalogRetainsRepliesAndTrackStepsFields(t *testing.T) {
	tool, ok := externalCatalogTool("set_tab_model")
	if !ok {
		t.Fatal("set_tab_model missing from external tool catalog")
	}
	props, _ := tool.InputSchema["properties"].(map[string]any)
	for _, field := range []string{"reply_style", "next_steps", "goal_plan", "suggest_learning", "track_steps", "unrelated_task", "message_limit"} {
		if _, exists := props[field]; !exists {
			t.Fatalf("set_tab_model catalog schema missing %q", field)
		}
	}
}
