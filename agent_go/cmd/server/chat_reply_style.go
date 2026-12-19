package server

import (
	"context"
	"fmt"
	"log"
	"strings"
)

// A chat's replies (owner, 26 Nov, like Claude Desktop's Output style and Summary and next steps): picked from the
// mode menu in the message box, for every coding app; since owner 29 Nov one choice per person for all their chats
// (chat_replies_preferences.go). Owner, 26 Nov: style at prompt level, card at message level. Owner, 27 Nov: every
// rule lives in the chat's prompt (chatReplyStylePrompt), so the person's messages stay what they typed; a change mid-chat reaches the running app as the one-time "instructions changed" note. A short
// reminder goes on the person's message only when the rules may be fading (chat_rules_reminder.go): after a
// compaction, when the card stopped being followed, after a long break, or every 20 messages. The screen hides it
// (chatMessageContent.ts, the "⚙️ Chat settings" marker).
//   - ReplyStyle: "" (Default) or one of chatReplyStyles.
//   - NextSteps: on by default unless "off" (owner, 29 Nov; was opt-in from 27 Nov). On a turn the person sends from the app, the agent may end its reply with a short
//     summary, one question and two or three answers as a ```next block; the screen shows it as a card with one-click
//     answers instead of as text.
//   - UnrelatedTask (owner, 26 Nov, like Claude Desktop's "When you ask for an unrelated task"): what the agent does
//     when the person asks in this chat for a different piece of work. "" / "ask" (the default since owner 29 Nov)
//     asks them (new tab or here); new_tab opens a new tab; here adds nothing (the coding app's usual way).

var chatReplyStyles = []string{"default", "concise", "explanatory", "learning", "proactive"}

var chatReplyStyleNotes = map[string]string{
	"concise":     "Reply concisely: lead with the result, a few short lines, no recap of the question or your steps.",
	"explanatory": "Explain as you go: say why you chose an approach and point out the patterns and trade-offs in the code you touch.",
	"learning":    "Teach as you go: explain the key ideas, and where it helps the person learn, leave a small, clearly marked part for them to write themselves.",
	"proactive":   "Be proactive: after the asked work, name the next useful steps and do the safe, clearly related ones without waiting to be asked.",
}

// chatNextStepsBlock/Modes/Learn/End build the card's prompt rule; chatNextStepsModes is left out when Suggest
// Goal or Plan first is off, and chatNextStepsLearn is left out when Suggest learning (or the card itself) is off.
// The block's format is read by the screen (nextSteps.ts) and backend (next_card_waiting.go); keep them in step.
const chatNextStepsBlock = "When a reply has a clear next step or waits on a choice, end with a block: a line ```next, then one line of JSON {\"summary\":\"1-2 sentences on status\",\"question\":\"short question\",\"options\":[\"most likely answer\",\"other answer\"]} (2-3 short user-phrased answers), then a line ```."

const chatNextStepsModes = " For multi-step work only, an option may be {\"goal\":\"clear done check\",\"label\":\"plain answer\"} (Start as goal) or {\"plan\":\"what to plan\",\"label\":\"...\"} (Plan first)."

// chatNextStepsLearn is the short 5-trigger learning-pill instruction gated by Replies > Suggest learning (#9152).
// Populated once the next card's optional "learn" field and pill ship after mockup approval; when Suggest learning
// or Summary and next steps is off, this text is omitted completely.
const chatNextStepsLearn = ""

const chatNextStepsEnd = " Omit on quick answers with no clear follow-up; never mention the block."

func chatNextStepsPrompt(identity ProductAgentIdentity, learnNote string) string {
	if !chatNextStepsOn(identity) {
		return ""
	}
	note := chatNextStepsBlock
	if !identity.GoalPlanOff {
		note += chatNextStepsModes
	}
	if chatSuggestLearningActive(identity) && learnNote != "" {
		note += learnNote
	}
	return note + chatNextStepsEnd
}

var chatUnrelatedTaskChoices = []string{"ask", "new_tab", "here"}

// chatNewTabHow is how the agent opens the new tab; the sessions tool is in every project chat's tools.
const chatNewTabHow = "`sessions` action=open with place=own and the full request as task"

const chatUnrelatedNewTabPrompt = "\n\nUnrelated work (the person's choice): do not handle unrelated tasks here; open a new tab (" + chatNewTabHow + ") and note in one line where it went."

func normalizeChatUnrelatedTask(value string) (string, error) {
	choice := strings.ToLower(strings.TrimSpace(value))
	switch choice {
	case "", "ask":
		return "ask", nil
	case "new_tab", "here":
		return choice, nil
	}
	return "", fmt.Errorf("unrelated_task must be one of %s", strings.Join(chatUnrelatedTaskChoices, ", "))
}

// chatTrackStepsPrompt is Track steps (owner, 2 Dec, like Claude Code's to-do list): every coding app has its own
// to-do or plan tool, whose list the chat pins above the message box (TodoBar.tsx). On unless turned off.
const chatTrackStepsPrompt = "\n\nTrack steps (the person's choice): for 3+ step work, keep a to-do list with your app's own to-do or plan tool — write steps first, keep one in progress, mark each done immediately, and add discovered steps. Skip for quick questions."

const chatRepliesMarker = "⚙️ Chat settings:"

func normalizeChatReplyStyle(value string) (string, error) {
	style := strings.ToLower(strings.TrimSpace(value))
	if style == "" || style == "default" {
		return "", nil
	}
	if _, ok := chatReplyStyleNotes[style]; ok {
		return style, nil
	}
	return "", fmt.Errorf("reply_style must be one of %s", strings.Join(chatReplyStyles, ", "))
}

// chatRepliesView is the chat's reply settings as the mode menu shows them.
type chatRepliesView struct {
	Style     string   `json:"style"`
	Styles    []string `json:"styles"`
	NextSteps bool     `json:"next_steps"`
	// UnrelatedTask is ask, new_tab or here.
	UnrelatedTask  string   `json:"unrelated_task"`
	UnrelatedTasks []string `json:"unrelated_tasks"`
	// GoalPlan lets the card suggest Start as goal and Plan first for big work.
	GoalPlan bool `json:"goal_plan"`
	// SuggestLearning lets the card suggest a non-blocking learn pill when a durable lesson turns up (#9152).
	SuggestLearning bool `json:"suggest_learning"`
	// TrackSteps asks the agent to keep a to-do list for longer work, shown above the message box.
	TrackSteps bool `json:"track_steps"`
}

func chatRepliesViewFor(identity ProductAgentIdentity) *chatRepliesView {
	style, _ := normalizeChatReplyStyle(identity.ReplyStyle)
	if style == "" {
		style = "default"
	}
	unrelated, _ := normalizeChatUnrelatedTask(identity.UnrelatedTask)
	if unrelated == "" {
		unrelated = "ask"
	}
	return &chatRepliesView{Style: style, Styles: chatReplyStyles, NextSteps: chatNextStepsOn(identity), UnrelatedTask: unrelated, UnrelatedTasks: chatUnrelatedTaskChoices, GoalPlan: !identity.GoalPlanOff, SuggestLearning: !identity.SuggestLearningOff, TrackSteps: !identity.TrackStepsOff}
}

// setChatReplies saves a Replies change as the person's own setting for all their chats and answers with the chat
// as it now runs.
func setChatReplies(ctx context.Context, owner string, tab chatContextTab, change chatRepliesChange) (chatContextTab, error) {
	if change.ReplyStyle != nil {
		normalized, err := normalizeChatReplyStyle(*change.ReplyStyle)
		if err != nil {
			return tab, err
		}
		change.ReplyStyle = &normalized
	}
	if change.UnrelatedTask != nil {
		normalized, err := normalizeChatUnrelatedTask(*change.UnrelatedTask)
		if err != nil {
			return tab, err
		}
		change.UnrelatedTask = &normalized
	}
	if _, err := saveChatRepliesPreferences(ctx, owner, tab.Identity, change); err != nil {
		return tab, fmt.Errorf("could not save your Replies setting, try again")
	}
	log.Printf("[CHAT_REPLIES] owner=%s session=%s saved for all chats", owner, tab.Record.SessionID)
	if change.SuggestLearning != nil {
		reason := "suggest_learning_off"
		if *change.SuggestLearning {
			reason = "suggest_learning_on"
		}
		logLearnDecision("setting", "none", "saved", reason, tab.Record.SessionID, owner, crewResourceProjectID(tab.Record.ConversationKey))
	}
	tab.Identity = chatRepliesFor(ctx, owner, tab.Identity)
	return tab, nil
}

// chatReplyStylePrompt is the chat's standing reply rules as lines of its prompt, or "" when it has none: the reply
// style (not Default) and an unrelated task always going to a new tab. They live in the prompt with the chat's role,
// not on every message.
func chatReplyStylePrompt(identity ProductAgentIdentity) string {
	out := ""
	if style, _ := normalizeChatReplyStyle(identity.ReplyStyle); style != "" {
		out += "\n\nReply style (the person's choice for all their chats): " + chatReplyStyleNotes[style]
	}
	unrelated, _ := normalizeChatUnrelatedTask(identity.UnrelatedTask)
	askOn := false
	switch unrelated {
	case "new_tab":
		out += chatUnrelatedNewTabPrompt
	case "ask":
		askOn = true
		out += chatUnrelatedAskPrompt
	}
	if !identity.TrackStepsOff {
		out += chatTrackStepsPrompt
	}
	cardOn := chatNextStepsOn(identity)
	if cardOn {
		out += "\n\nSummary and next steps card (the person's choice): " + chatNextStepsPrompt(identity, chatNextStepsLearn)
	}
	if scope := chatRulesOnlyPersonTurnsLine(askOn, cardOn); scope != "" {
		out += scope
	}
	return out + chatAskPersonPrompt(cardOn)
}

// chatAskPersonPrompt (#8206, approved 15 Dec): an agent asks the person whose chat it is here, never on a separate
// Needs-you card. One card is allowed on any turn, and even with the card setting off, because it is
// the question itself; the turn's end alerts the person (notifyAskPerson). With the card off the prompt has no card
// format, so this line carries it.
func chatAskPersonPrompt(cardOn bool) string {
	how := "the ```next card above"
	if !cardOn {
		how = "a block: a line ```next, one line of JSON {\"summary\":\"1 sentence\",\"question\":\"...\",\"options\":[\"...\",\"...\"]}, then a line ```,"
	}
	return "\n\nAsking your person: when you cannot continue without the person whose chat this is (an approval, a choice between real options, a blocker), ask here on any turn: end the reply with " + how + " naming the question in plain words with 2-3 answers. At most one per turn; they get an alert. To ask a teammate in the Team instead, add \"for\":\"<their name>\" to that card: they get it in their Needs you list and their answer comes back here. Never pin a Needs-you card (messages target=person:owner or me) for them."
}

// chatRulesOnlyPersonTurnsLine limits whichever of the card and/or unrelated-work question is enabled to the person's own messages.
func chatRulesOnlyPersonTurnsLine(askOn, cardOn bool) string {
	switch {
	case askOn && cardOn:
		return " Applies to the card and unrelated-work question only when answering a message the person typed in the app; never an agent message, schedule, Slack message, or automated event (except asking your person, below)."
	case cardOn:
		return " Applies to the card only when answering a message the person typed in the app; never an agent message, schedule, Slack message, or automated event (except asking your person, below)."
	case askOn:
		return " Applies to the unrelated-work question only when answering a message the person typed in the app; never an agent message, schedule, Slack message, or automated event."
	default:
		return ""
	}
}

const chatUnrelatedAskPrompt = "\n\nUnrelated work (the person's choice): before starting unrelated work, ask whether to open a new tab or do it here, then follow the answer (" + chatNewTabHow + ")."

// chatRulesTurnNote is the note for this turn's message, or "": on the person's own app turn only a due reminder
// (reminderDue); on a plan turn, explicitly suppress the next card since Plan mode shows its own approval controls;
// on any other turn, while a rule is on, a line saying the rules don't apply to it.
// workerUnattended is a worker chat's own unattended turn (a schedule, not its parent's ask): its next card is allowed,
// because nobody may be watching and the card goes to the parent when nobody picks (worker_forward_next.go, owner 8 Dec).
func chatRulesTurnNote(identity ProductAgentIdentity, attended, reminderDue, workerUnattended, planTurn bool) string {
	ask := normalizedUnrelatedAsk(identity)
	card := chatNextStepsOn(identity)
	if !ask && !card {
		return ""
	}
	if !attended && workerUnattended && card {
		return chatRepliesMarker + " This message is not from the person in the app: no unrelated-work question. If you end waiting on a choice or a go-ahead, end with the ```next card; it goes to your parent when nobody picks."
	}
	if !attended {
		return chatRepliesMarker + " This message is not from the person in the app: no unrelated-work question and no next card, except one to ask your person if you cannot continue without them."
	}
	if planTurn {
		if card {
			return chatRepliesMarker + " Plan turn: do not include the ```next card (the app shows its own plan approval controls)."
		}
		return ""
	}
	if !reminderDue {
		return ""
	}
	parts := []string{}
	if card {
		parts = append(parts, "end a reply with a clear next step or choice with the ```next card")
	}
	if ask {
		parts = append(parts, "ask before starting work unrelated to this chat")
	}
	return chatRepliesMarker + " Reminder: " + strings.Join(parts, "; ") + " (details in your instructions)."
}

func normalizedUnrelatedAsk(identity ProductAgentIdentity) bool {
	unrelated, _ := normalizeChatUnrelatedTask(identity.UnrelatedTask)
	return unrelated == "ask"
}

// chatPersonAppTurn is a turn the person typed in the app (#4339): attended, typed by a person (not a schedule,
// bot or someone else's ask), and not delivered as a message. Another agent's message, a Watcher event (also
// delivered as an agent message) and the owner's other AI apps are attended for question cards but never get the
// chat-settings note (#4245, #4211). A batch of queued turns gets it only when the person typed one of them.
func chatPersonAppTurn(ctx context.Context, req *QueryRequest, sessionID string) bool {
	if req == nil || strings.TrimSpace(req.AgentMessageInbox) != "" || crewAskInputFromContext(ctx) != nil {
		return false
	}
	if delivery, ok := ctx.Value(deliveredAgentMessageKey{}).(map[string]interface{}); ok && len(delivery) > 0 {
		if delivery["source"] != "queued_batch" || delivery["combined_person_input"] != true {
			return false
		}
	}
	return codingAgentTurnAttended(GetUserFromContext(ctx), req, sessionID) && personTypedChatTurn(ctx, *req, sessionID, false)
}

// chatNextStepsOn: the card is on by default (owner, 29 Nov). Only chats explicitly turned off ("off") omit it.
func chatNextStepsOn(identity ProductAgentIdentity) bool {
	return strings.ToLower(strings.TrimSpace(identity.NextSteps)) != "off"
}

// chatSuggestLearningActive reports whether the next card may include learning suggestions (#9152):
// on by default, and disabled whenever either Summary and next steps or Suggest learning is off.
func chatSuggestLearningActive(identity ProductAgentIdentity) bool {
	return chatNextStepsOn(identity) && !identity.SuggestLearningOff
}
