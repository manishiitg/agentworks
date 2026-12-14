package server

import (
	"encoding/json"
	"regexp"
	"strings"
	"sync"
	"time"

	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	agentevents "github.com/manishiitg/mcpagent/events"
)

// Chat rules reminders (owner, 27 Nov). The card and the unrelated-work question live in the chat's instructions
// (chat_reply_style.go). In a long chat a rule can fade, so the person's message carries one short reminder line only
// when there is a reason:
//   - compaction: the chat was compacted since the last reminder (the summary may have dropped the rules);
//   - not_followed: the card is on, yet the last chatRulesIgnoredReplies replies that asked a question had no card;
//   - long_break: chatRulesLongBreak since the person's last message;
//   - every_20: a fallback after chatRulesEveryTurns of the person's messages with no other reminder.
// In-memory state is bootstrapped from persisted events after a server restart so resumed chats still catch missed
// cards, compactions, and long breaks (#6053).

const (
	chatRulesEveryTurns     = 20
	chatRulesLongBreak      = 6 * time.Hour
	chatRulesIgnoredReplies = 3
	chatRulesQuestionTail   = 500
)

var (
	chatRulesFencedBlockPattern  = regexp.MustCompile("(?s)```.*?```")
	chatRulesQuestionTailPattern = regexp.MustCompile(`\?(?:$|\s|["')\]*_])`)
)

type chatRulesState struct {
	// lastKey/lastReason: the same message resolved again (a live-input policy check, then the turn) gets the same
	// answer and is counted once.
	lastKey, lastReason string
	turns               int
	lastTurn            time.Time
	lastReminder        time.Time
}

type chatRulesStore struct {
	sync.Mutex
	bySession map[string]*chatRulesState
}

var chatRulesReminders = &chatRulesStore{bySession: map[string]*chatRulesState{}}

// relationshipReminders tracks the parent/worker reminder separately (worker-parent-awareness spec, owner 14 Dec):
// the same triggers, but counted on every turn of a chat that has a parent or workers, not only the person's own.
var relationshipReminders = &chatRulesStore{bySession: map[string]*chatRulesState{}}

// relationshipReminderMarker is in every relationship reminder line, so a restart can find the last one.
const relationshipReminderMarker = "(see Where you sit)"

// chatRulesBootstrapState reconstructs reminder baselines from persisted events when the server restarted mid-chat.
// Returns nil for a fresh chat with no prior completions so its first turn stays unreminded.
func chatRulesBootstrapState(events []storeevents.Event) *chatRulesState {
	var lastReply, lastReminder time.Time
	for _, event := range events {
		switch event.Type {
		case string(agentevents.EventTypeUnifiedCompletion):
			if event.Timestamp.After(lastReply) {
				lastReply = event.Timestamp
			}
			if strings.Contains(chatRulesReplyText(event), "```next") && event.Timestamp.After(lastReminder) {
				lastReminder = event.Timestamp
			}
		case string(agentevents.UserMessage):
			content := chatRulesEventField(event, "content")
			if strings.Contains(content, chatRepliesMarker+" Reminder:") && event.Timestamp.After(lastReminder) {
				lastReminder = event.Timestamp
			}
		}
	}
	if lastReply.IsZero() {
		return nil
	}
	return &chatRulesState{lastTurn: lastReply, lastReminder: lastReminder}
}

// chatRulesReminderReason is why this person turn gets a reminder, or "". It counts the turn once per message (key).
func chatRulesReminderReason(sessionID, key string, now time.Time, card bool, events []storeevents.Event) string {
	return chatRulesReminders.reason(sessionID, key, now, card, events, chatRulesBootstrapState)
}

// relationshipReminderReason is why this turn (any turn) of a parent or worker chat gets the one-line relationship
// reminder, or "": the same compaction, long-break and every-20 triggers as the chat rules reminder.
func relationshipReminderReason(sessionID, key string, now time.Time, events []storeevents.Event) string {
	return relationshipReminders.reason(sessionID, key, now, false, events, relationshipBootstrapState)
}

// relationshipBootstrapState: after a restart, the last relationship reminder is found in the person-side messages.
func relationshipBootstrapState(events []storeevents.Event) *chatRulesState {
	var lastReply, lastReminder time.Time
	for _, event := range events {
		switch event.Type {
		case string(agentevents.EventTypeUnifiedCompletion):
			if event.Timestamp.After(lastReply) {
				lastReply = event.Timestamp
			}
		case string(agentevents.UserMessage):
			content := chatRulesEventField(event, "content")
			if strings.Contains(content, chatRepliesMarker) && strings.Contains(content, relationshipReminderMarker) && event.Timestamp.After(lastReminder) {
				lastReminder = event.Timestamp
			}
		}
	}
	if lastReply.IsZero() {
		return nil
	}
	return &chatRulesState{lastTurn: lastReply, lastReminder: lastReminder}
}

func (store *chatRulesStore) reason(sessionID, key string, now time.Time, card bool, events []storeevents.Event, bootstrap func([]storeevents.Event) *chatRulesState) string {
	store.Lock()
	defer store.Unlock()
	st := store.bySession[sessionID]
	if st == nil {
		st = bootstrap(events)
		if st == nil {
			// Fresh chat with no prior completions: the app runs with the current instructions.
			store.bySession[sessionID] = &chatRulesState{lastKey: key, lastTurn: now, lastReminder: now}
			return ""
		}
		store.bySession[sessionID] = st
	}
	if key == st.lastKey && now.Sub(st.lastTurn) < 2*time.Minute {
		return st.lastReason
	}
	st.turns++
	reason := ""
	switch {
	case chatRulesCompactedSince(events, st.lastReminder):
		reason = "compaction"
	case card && chatRulesCardIgnored(events, st.lastReminder):
		reason = "not_followed"
	case !st.lastTurn.IsZero() && now.Sub(st.lastTurn) >= chatRulesLongBreak:
		reason = "long_break"
	case st.turns >= chatRulesEveryTurns:
		reason = "every_20"
	}
	st.lastTurn, st.lastKey, st.lastReason = now, key, reason
	if reason != "" {
		st.turns, st.lastReminder = 0, now
	}
	return reason
}

func chatRulesCompactedSince(events []storeevents.Event, since time.Time) bool {
	for i := len(events) - 1; i >= 0; i-- {
		event := events[i]
		if !since.IsZero() && !event.Timestamp.After(since) {
			break
		}
		if event.Type != string(agentevents.ContextCompaction) || event.Data == nil {
			continue
		}
		if chatRulesEventField(event, "phase") == "end" {
			return true
		}
	}
	return false
}

// chatRulesReplyAskedQuestion reports whether a reply asks the person something near its end
// (catching questions followed by option lists or closing notes, while ignoring URL query strings and code blocks).
func chatRulesReplyAskedQuestion(text string) bool {
	cleaned := strings.TrimSpace(chatRulesFencedBlockPattern.ReplaceAllString(text, ""))
	if cleaned == "" {
		return false
	}
	runes := []rune(cleaned)
	if len(runes) > chatRulesQuestionTail {
		cleaned = string(runes[len(runes)-chatRulesQuestionTail:])
	}
	return chatRulesQuestionTailPattern.MatchString(cleaned)
}

// chatRulesCardIgnored: the newest replies since the last reminder that asked a question, up to
// chatRulesIgnoredReplies of them, all lack the card.
func chatRulesCardIgnored(events []storeevents.Event, since time.Time) bool {
	asked := 0
	for i := len(events) - 1; i >= 0 && asked < chatRulesIgnoredReplies; i-- {
		event := events[i]
		if !since.IsZero() && !event.Timestamp.After(since) {
			break
		}
		text := chatRulesReplyText(event)
		if strings.Contains(text, "```next") {
			return false
		}
		if chatRulesReplyAskedQuestion(text) {
			asked++
		}
	}
	return asked >= chatRulesIgnoredReplies
}

func chatRulesReplyText(event storeevents.Event) string {
	if event.Type != string(agentevents.EventTypeUnifiedCompletion) {
		return ""
	}
	return chatRulesEventField(event, "final_result")
}

// chatRulesEventField reads one field of an event's payload, typed (live) or generic (read back from disk).
func chatRulesEventField(event storeevents.Event, field string) string {
	if event.Data == nil || event.Data.Data == nil {
		return ""
	}
	raw, err := json.Marshal(event.Data.Data)
	if err != nil {
		return ""
	}
	var fields map[string]any
	if json.Unmarshal(raw, &fields) != nil {
		return ""
	}
	value, _ := fields[field].(string)
	return value
}
