package server

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"

	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	unifiedevents "github.com/manishiitg/mcpagent/events"
)

// Backend single source of truth for Summary & next steps cards (#7443):
// Any chat whose latest reply ends with a ```next block exposes the parsed card on runtime_state.next_card
// (and runtime_state.next_card_waiting=true for older clients). Both the left-menu "Pick" badge and the in-chat
// NextStepsCard (desktop + mobile) read that one field so they can never disagree.
//
// The stored chat is the source of truth across restarts: the first read after a restart rebuilds the card from
// the chat's stored last reply, and dismissals are persisted under the server state root as chat -> dismissed reply
// event id so they survive restarts and apply across every device.
type nextCardEntry struct {
	card *apicontract.RuntimeNextCard // nil = known to have no active card
}

var (
	nextCardsWaitingMu sync.Mutex
	nextCards          = map[string]nextCardEntry{} // present = known in this process
	nextCardDismissed  map[string]string            // chat -> dismissed reply event id; loaded on first use
)

var nextCardDismissedPath = func() (string, error) {
	root, err := workflowCLIStateRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "next-card-dismissed.json"), nil
}

func cloneNextCard(card *apicontract.RuntimeNextCard) *apicontract.RuntimeNextCard {
	if card == nil {
		return nil
	}
	cp := *card
	cp.Options = append([]apicontract.RuntimeNextCardOption(nil), card.Options...)
	return &cp
}

func loadNextCardDismissedLocked() {
	if nextCardDismissed != nil {
		return
	}
	nextCardDismissed = map[string]string{}
	path, err := nextCardDismissedPath()
	if err != nil {
		return
	}
	if raw, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(raw, &nextCardDismissed)
	}
}

func saveNextCardDismissedLocked() {
	path, err := nextCardDismissedPath()
	if err != nil {
		log.Printf("[NEXT_CARD] event=dismiss_save_failed reason=no_state_root err=%v", err)
		return
	}
	raw, _ := json.Marshal(nextCardDismissed)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err == nil {
		err = fsutil.WriteFileAtomic(path, raw, 0o600)
	}
	if err != nil {
		log.Printf("[NEXT_CARD] event=dismiss_save_failed reason=write err=%v", err)
	}
}

// parseNextCard reads a reply's trailing ```next JSON block into a structured RuntimeNextCard.
// Matches the final ```next block only (so multi-pass/steered replies with an earlier block keep the latest one),
// requires a non-empty question and 1-3 valid options (string or {label, goal, plan}).
func parseNextCard(text string) *apicontract.RuntimeNextCard {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" || !strings.HasSuffix(trimmed, "```") {
		return nil
	}
	idx := strings.LastIndex(trimmed, "```next")
	if idx < 0 {
		return nil
	}
	if idx > 0 && trimmed[idx-1] != '\n' && trimmed[idx-1] != '\r' {
		return nil
	}
	block := trimmed[idx+len("```next"):]
	// Header line after ```next must contain only spaces/tabs before the newline.
	nl := strings.IndexByte(block, '\n')
	if nl < 0 {
		return nil
	}
	if strings.Trim(block[:nl], " \t\r") != "" {
		return nil
	}
	body := block[nl+1:]
	if !strings.HasSuffix(body, "```") {
		return nil
	}
	body = strings.TrimSpace(body[:len(body)-len("```")])
	if body == "" || strings.Contains(body, "```") {
		return nil
	}
	var raw struct {
		Summary  string            `json:"summary"`
		Question string            `json:"question"`
		Options  []json.RawMessage `json:"options"`
	}
	if json.Unmarshal([]byte(body), &raw) != nil {
		return nil
	}
	card := &apicontract.RuntimeNextCard{
		Summary:  strings.TrimSpace(raw.Summary),
		Question: strings.TrimSpace(raw.Question),
	}
	for _, item := range raw.Options {
		if len(card.Options) >= 3 {
			break
		}
		var textOpt string
		if json.Unmarshal(item, &textOpt) == nil {
			if textOpt = strings.TrimSpace(textOpt); textOpt != "" {
				card.Options = append(card.Options, apicontract.RuntimeNextCardOption{Text: textOpt})
			}
			continue
		}
		var obj struct {
			Label string `json:"label"`
			Goal  string `json:"goal"`
			Plan  string `json:"plan"`
		}
		if json.Unmarshal(item, &obj) != nil {
			continue
		}
		goal := strings.TrimSpace(obj.Goal)
		plan := strings.TrimSpace(obj.Plan)
		label := strings.TrimSpace(obj.Label)
		switch {
		case goal != "":
			card.Options = append(card.Options, apicontract.RuntimeNextCardOption{
				Text: firstNonEmptyTrimmed(label, goal),
				Goal: goal,
			})
		case plan != "":
			card.Options = append(card.Options, apicontract.RuntimeNextCardOption{
				Text: firstNonEmptyTrimmed(label, plan),
				Plan: plan,
			})
		case label != "":
			card.Options = append(card.Options, apicontract.RuntimeNextCardOption{Text: label})
		}
	}
	if card.Question == "" || len(card.Options) == 0 {
		return nil
	}
	return card
}

func completionEventText(event storeevents.Event) string {
	for _, field := range []string{"final_result", "content", "result"} {
		if v := strings.TrimSpace(chatRulesEventField(event, field)); v != "" {
			return v
		}
	}
	return ""
}

func userMessageEventMetadata(event storeevents.Event) map[string]interface{} {
	if event.Data == nil || event.Data.Data == nil {
		return nil
	}
	if v, ok := event.Data.Data.(*unifiedevents.UserMessageEvent); ok {
		if v != nil {
			return v.Metadata
		}
		return nil
	}
	raw, err := json.Marshal(event.Data.Data)
	if err != nil {
		return nil
	}
	var payload struct {
		Metadata map[string]interface{} `json:"metadata"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return nil
	}
	return payload.Metadata
}

// isNonPersonUserMessageEvent reports whether a user_message event came from another agent,
// a pure agent-message batch, an app-restart continuation, or a system notice rather than a person typing.
func isNonPersonUserMessageEvent(event storeevents.Event) bool {
	if event.Type != "user_message" {
		return false
	}
	meta := userMessageEventMetadata(event)
	if len(meta) == 0 {
		return false
	}
	if isAgentMessageAttribution(meta) {
		return true
	}
	if src, _ := meta["source"].(string); src == "app_restart" {
		return true
	}
	if notice, _ := meta["system_notice_kind"].(string); strings.TrimSpace(notice) != "" {
		return true
	}
	return false
}

func (api *StreamingAPI) isSilentCompletionSession(sessionID string) bool {
	if api == nil || strings.TrimSpace(sessionID) == "" {
		return false
	}
	active, ok := api.getActiveSession(strings.TrimSpace(sessionID))
	return ok && active != nil && active.isSilentCompletionTurn()
}

// precedingUserMessageIsNonPerson checks whether the nearest user_message before index idx
// (within the same turn, before an earlier non-empty completion) is a non-person message.
func precedingUserMessageIsNonPerson(rows []storeevents.Event, idx int) bool {
	for j := idx - 1; j >= 0; j-- {
		switch rows[j].Type {
		case "user_message":
			return isNonPersonUserMessageEvent(rows[j])
		case "unified_completion", "llm_generation_end":
			if completionEventText(rows[j]) != "" {
				return false
			}
		}
	}
	return false
}

// latestTurnNextCard returns the next card only if the most recent reply itself ended with one
// (never reaching past a cardless reply). Used to decide whether the just-finished turn should start
// a worker-forward countdown.
func latestTurnNextCard(rows []storeevents.Event) *apicontract.RuntimeNextCard {
	for i := len(rows) - 1; i >= 0; i-- {
		switch rows[i].Type {
		case "user_message":
			return nil
		case "unified_completion", "llm_generation_end":
			text := completionEventText(rows[i])
			if text == "" {
				continue
			}
			card := parseNextCard(text)
			if card != nil {
				card.EventID = rows[i].ID
			}
			return card
		}
	}
	return nil
}

// lastReplyNextCard returns the structured next card on the chat's latest person-facing reply,
// walking past intervening pure agent-to-agent / non-person turns so another agent messaging
// the chat never hides the person's unanswered Next steps card.
func lastReplyNextCard(rows []storeevents.Event) *apicontract.RuntimeNextCard {
	for i := len(rows) - 1; i >= 0; i-- {
		switch rows[i].Type {
		case "user_message":
			if isNonPersonUserMessageEvent(rows[i]) {
				continue
			}
			return nil
		case "unified_completion", "llm_generation_end":
			text := completionEventText(rows[i])
			if text == "" {
				continue
			}
			card := parseNextCard(text)
			if card != nil {
				card.EventID = rows[i].ID
				return card
			}
			if strings.TrimSpace(rows[i].ReplyToAgentMessageID) != "" || precedingUserMessageIsNonPerson(rows, i) {
				continue
			}
			return nil
		}
	}
	return nil
}

// activeNextCard returns the chat's active next-steps card, rebuilding it once from the stored last reply
// when this process has not seen the chat yet.
func (api *StreamingAPI) activeNextCard(sessionID string) *apicontract.RuntimeNextCard {
	nextCardsWaitingMu.Lock()
	entry, known := nextCards[sessionID]
	nextCardsWaitingMu.Unlock()
	if known || api == nil || api.eventStore == nil || strings.TrimSpace(sessionID) == "" {
		return cloneNextCard(entry.card)
	}
	card := lastReplyNextCard(api.eventStore.LastEventsRaw(sessionID, 120))
	nextCardsWaitingMu.Lock()
	if existing, known := nextCards[sessionID]; known {
		nextCardsWaitingMu.Unlock()
		return cloneNextCard(existing.card)
	}
	var active *apicontract.RuntimeNextCard
	reason := "no_card"
	if card != nil {
		loadNextCardDismissedLocked()
		if card.EventID != "" && nextCardDismissed[sessionID] == card.EventID {
			reason = "dismissed"
		} else {
			active = cloneNextCard(card)
			reason = "card"
		}
	}
	nextCards[sessionID] = nextCardEntry{card: active}
	nextCardsWaitingMu.Unlock()
	if card != nil {
		log.Printf("[NEXT_CARD] event=rebuilt session=%s waiting=%t reason=%s event_id=%s", sessionID, active != nil, reason, card.EventID)
	}
	return cloneNextCard(active)
}

func (api *StreamingAPI) nextCardWaiting(sessionID string) bool {
	return api.activeNextCard(sessionID) != nil
}

// setActiveNextCard records the active card (or nil to clear it) and logs state changes.
// A saved dismissal blocks resurrecting the same reply's card; a new user turn drops any saved dismissal.
func setActiveNextCard(sessionID string, card *apicontract.RuntimeNextCard, reason string) bool {
	nextCardsWaitingMu.Lock()
	prev, hadPrev := nextCards[sessionID]
	if reason == "new_turn" || reason == "person_message" || reason == "user_message" {
		loadNextCardDismissedLocked()
		if _, ok := nextCardDismissed[sessionID]; ok {
			delete(nextCardDismissed, sessionID)
			saveNextCardDismissedLocked()
		}
	}
	var next *apicontract.RuntimeNextCard
	if card != nil {
		loadNextCardDismissedLocked()
		if card.EventID == "" || nextCardDismissed[sessionID] != card.EventID {
			next = cloneNextCard(card)
		}
	}
	changed := !hadPrev && next != nil || (hadPrev && !reflect.DeepEqual(prev.card, next))
	nextCards[sessionID] = nextCardEntry{card: next}
	nextCardsWaitingMu.Unlock()
	if changed {
		eventID := ""
		if next != nil {
			eventID = next.EventID
		}
		log.Printf("[NEXT_CARD] event=waiting session=%s waiting=%t reason=%s event_id=%s", sessionID, next != nil, reason, eventID)
	}
	return changed
}

// observeNextCardEvent updates the session's active next card immediately as main-turn completions and
// user messages are recorded (no 2s settle lag), then publishes the updated runtime snapshot.
// Pure agent-to-agent and compaction-only turns preserve any active card (the prompt explicitly suppresses
// ```next on non-person turns, so an incoming agent message must not hide the person's unanswered card).
func (api *StreamingAPI) observeNextCardEvent(sessionID string, event storeevents.Event) {
	if api == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	switch event.Type {
	case "user_message":
		if isNonPersonUserMessageEvent(event) || api.isSilentCompletionSession(sessionID) {
			if existing := api.activeNextCard(sessionID); existing != nil {
				log.Printf("[NEXT_CARD] event=preserved session=%s reason=non_person_message event_id=%s", sessionID, existing.EventID)
			}
			return
		}
		if setActiveNextCard(sessionID, nil, "user_message") {
			go func() {
				api.observeRuntimeSnapshot(sessionID)
				api.publishSessionChanged(sessionID)
			}()
		}
	case "unified_completion":
		if (event.ParentExecutionID != "" && event.ParentExecutionID != "session:"+sessionID) ||
			(event.ExecutionKind != "" && event.ExecutionKind != "main_agent") {
			return
		}
		text := completionEventText(event)
		if text == "" {
			return
		}
		card := parseNextCard(text)
		if card == nil && (strings.TrimSpace(event.ReplyToAgentMessageID) != "" || api.isSilentCompletionSession(sessionID)) {
			if existing := api.activeNextCard(sessionID); existing != nil {
				log.Printf("[NEXT_CARD] event=preserved session=%s reason=silent_completion event_id=%s", sessionID, existing.EventID)
			}
			return
		}
		reason := "completion_no_card"
		if card != nil {
			card.EventID = event.ID
			reason = "completion"
		}
		if setActiveNextCard(sessionID, card, reason) {
			go func() {
				api.observeRuntimeSnapshot(sessionID)
				api.publishSessionChanged(sessionID)
			}()
		}
	}
}

// dismissNextCard is the card's ×: it saves which reply's card was dismissed, then clears the active card
// and any worker countdown.
func (api *StreamingAPI) dismissNextCard(sessionID string) {
	eventID := ""
	nextCardsWaitingMu.Lock()
	if entry, ok := nextCards[sessionID]; ok && entry.card != nil {
		eventID = entry.card.EventID
	}
	nextCardsWaitingMu.Unlock()
	if eventID == "" && api != nil && api.eventStore != nil {
		if card := lastReplyNextCard(api.eventStore.LastEventsRaw(sessionID, 120)); card != nil {
			eventID = card.EventID
		}
	}
	if eventID != "" {
		nextCardsWaitingMu.Lock()
		loadNextCardDismissedLocked()
		nextCardDismissed[sessionID] = eventID
		saveNextCardDismissedLocked()
		nextCardsWaitingMu.Unlock()
	}
	log.Printf("[NEXT_CARD] event=dismissed session=%s saved=%t event_id=%s", sessionID, eventID != "", eventID)
	api.dropWorkerNextCard(sessionID, "dismissed")
}
