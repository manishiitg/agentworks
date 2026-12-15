package server

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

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

type persistedNextCard struct {
	Owner         string                       `json:"owner,omitempty"`
	WorkspacePath string                       `json:"workspace_path,omitempty"`
	Card          *apicontract.RuntimeNextCard `json:"card"`
}

type pendingNextCardSession struct {
	SessionID     string
	Owner         string
	WorkspacePath string
}

var (
	nextCardsWaitingMu sync.Mutex
	nextCards          = map[string]nextCardEntry{} // present = known in this process
	nextCardDismissed  map[string]string            // chat -> dismissed reply event id; loaded on first use
	nextCardActive     map[string]persistedNextCard // chat -> currently active card; persisted across restarts
)

var nextCardDismissedPath = func() (string, error) {
	root, err := workflowCLIStateRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "next-card-dismissed.json"), nil
}

var nextCardActivePath = func() (string, error) {
	p, err := nextCardDismissedPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(p), "next-card-active.json"), nil
}

func cloneNextCard(card *apicontract.RuntimeNextCard) *apicontract.RuntimeNextCard {
	if card == nil {
		return nil
	}
	cp := *card
	cp.Options = append([]apicontract.RuntimeNextCardOption(nil), card.Options...)
	return &cp
}

func isValidPersistedNextCard(card *apicontract.RuntimeNextCard) bool {
	return card != nil && strings.TrimSpace(card.Question) != "" && len(card.Options) > 0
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

func loadNextCardActiveLocked() {
	if nextCardActive != nil {
		return
	}
	nextCardActive = map[string]persistedNextCard{}
	path, err := nextCardActivePath()
	if err != nil {
		return
	}
	if raw, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(raw, &nextCardActive)
	}
}

func saveNextCardActiveLocked() {
	path, err := nextCardActivePath()
	if err != nil {
		log.Printf("[NEXT_CARD] event=active_save_failed reason=no_state_root err=%v", err)
		return
	}
	raw, _ := json.Marshal(nextCardActive)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err == nil {
		err = fsutil.WriteFileAtomic(path, raw, 0o600)
	}
	if err != nil {
		log.Printf("[NEXT_CARD] event=active_save_failed reason=write err=%v", err)
	}
}

func isDismissedNextCard(sessionID, eventID string) bool {
	sessionID = strings.TrimSpace(sessionID)
	eventID = strings.TrimSpace(eventID)
	if sessionID == "" || eventID == "" {
		return false
	}
	nextCardsWaitingMu.Lock()
	defer nextCardsWaitingMu.Unlock()
	loadNextCardDismissedLocked()
	return nextCardDismissed[sessionID] == eventID
}

// Card priority (owner, 14 Dec; default flipped 15 Dec, #8210): a card is "high" unless the agent marks it "low" (work
// done, only optional extras). With high as the opt-in, agents never marked a real choice high, so no card raised Pick
// or went to a worker's parent. Only a high card raises next_card_waiting (left-menu Pick, Mobile Needs you) and a
// worker's forward to its parent; a low card shows only inside the chat.
const (
	nextCardPriorityHigh = "high"
	nextCardPriorityLow  = "low"
)

// nextCardIsHigh: the card waits on the chat's own person. A high card for a teammate (For) waits on them instead,
// through their Needs you list (next_card_ask_teammate.go), so it raises nothing here.
func nextCardIsHigh(card *apicontract.RuntimeNextCard) bool {
	return card != nil && card.Priority == nextCardPriorityHigh && card.For == ""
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
		Priority string            `json:"priority"`
		For      string            `json:"for"`
	}
	if json.Unmarshal([]byte(body), &raw) != nil {
		return nil
	}
	card := &apicontract.RuntimeNextCard{
		Summary:  strings.TrimSpace(raw.Summary),
		Question: strings.TrimSpace(raw.Question),
		Priority: nextCardPriorityHigh,
	}
	if strings.EqualFold(strings.TrimSpace(raw.Priority), nextCardPriorityLow) {
		card.Priority = nextCardPriorityLow
	} else if who := agentTaskOneLine(raw.For); who != "" && len([]rune(who)) <= 80 {
		card.For = who // a card that waits on someone may ask a teammate; askTeammateFromCard drops it when it names the chat's own person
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

// workerParentLookup resolves a worker session's parent chat key and owner (overridable in tests).
var workerParentLookup = func(api *StreamingAPI, sessionID string) (string, string, bool) {
	return api.workerParentForSession(sessionID)
}

func (api *StreamingAPI) workerParentForSession(sessionID string) (string, string, bool) {
	if api == nil || api.eventStore == nil || strings.TrimSpace(sessionID) == "" {
		return "", "", false
	}
	owner := strings.TrimSpace(api.eventStore.GetSessionOwner(sessionID))
	if owner == "" {
		return "", "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	tab, found := chatContextTabForSession(ctx, owner, sessionID)
	if !found || !tab.Identity.workerOn() {
		return "", "", false
	}
	parentKey := strings.TrimSpace(tab.Identity.ForkedFrom)
	if parentKey == "" {
		return "", "", false
	}
	return parentKey, owner, true
}

// isParentWorkerUserMessage reports whether a stored user_message came from this worker chat's own parent
// (matching the same sender_chat_key + owner rule as workerTurnFor in worker_chats.go).
func isParentWorkerUserMessage(event storeevents.Event, parentKey, owner string) bool {
	if event.Type != "user_message" || strings.TrimSpace(parentKey) == "" {
		return false
	}
	meta := userMessageEventMetadata(event)
	if len(meta) == 0 || meta["source"] != "agent_message" {
		return false
	}
	senderChat, _ := meta["sender_chat_key"].(string)
	if strings.TrimSpace(senderChat) != strings.TrimSpace(parentKey) {
		return false
	}
	if owner = strings.TrimSpace(owner); owner != "" {
		senderUser, _ := meta["sender_user_id"].(string)
		if strings.TrimSpace(senderUser) != "" && strings.TrimSpace(senderUser) != owner {
			return false
		}
	}
	return true
}

func (api *StreamingAPI) isParentWorkerUserMessageEvent(sessionID string, event storeevents.Event) bool {
	if event.Type != "user_message" {
		return false
	}
	meta := userMessageEventMetadata(event)
	if len(meta) == 0 || meta["source"] != "agent_message" {
		return false
	}
	if senderChat, _ := meta["sender_chat_key"].(string); strings.TrimSpace(senderChat) == "" {
		return false
	}
	parentKey, owner, ok := workerParentLookup(api, sessionID)
	return ok && isParentWorkerUserMessage(event, parentKey, owner)
}

func persistDismissedNextCard(sessionID, eventID string) bool {
	sessionID = strings.TrimSpace(sessionID)
	eventID = strings.TrimSpace(eventID)
	if sessionID == "" || eventID == "" {
		return false
	}
	nextCardsWaitingMu.Lock()
	loadNextCardDismissedLocked()
	nextCardDismissed[sessionID] = eventID
	saveNextCardDismissedLocked()
	nextCardsWaitingMu.Unlock()
	return true
}

// precedingUserMessageKind returns the nearest user_message before index idx within the same turn
// (before an earlier non-empty completion), reporting whether it is a non-person message and whether
// it is a parent-to-worker turn.
func precedingUserMessageKind(rows []storeevents.Event, idx int, parentLookup func() (string, string)) (nonPerson bool, parentWorker bool) {
	for j := idx - 1; j >= 0; j-- {
		switch rows[j].Type {
		case "user_message":
			if !isNonPersonUserMessageEvent(rows[j]) {
				return false, false
			}
			if parentLookup != nil {
				parentKey, owner := parentLookup()
				if isParentWorkerUserMessage(rows[j], parentKey, owner) {
					return true, true
				}
			}
			return true, false
		case "unified_completion", "llm_generation_end":
			if completionEventText(rows[j]) != "" {
				return false, false
			}
		}
	}
	return false, false
}

// precedingUserMessageIsNonPerson checks whether the nearest user_message before index idx
// (within the same turn, before an earlier non-empty completion) is a non-person message.
func precedingUserMessageIsNonPerson(rows []storeevents.Event, idx int) bool {
	nonPerson, _ := precedingUserMessageKind(rows, idx, nil)
	return nonPerson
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
// walking past intervening pure peer agent-to-agent / non-person turns so another agent messaging
// the chat never hides the person's unanswered Next steps card.
func lastReplyNextCard(rows []storeevents.Event) *apicontract.RuntimeNextCard {
	return lastReplyNextCardWithParentLookup(rows, nil)
}

func (api *StreamingAPI) lastReplyNextCardForSession(sessionID string, rows []storeevents.Event) *apicontract.RuntimeNextCard {
	resolved := false
	parentKey, owner := "", ""
	ensureParent := func() (string, string) {
		if !resolved {
			resolved = true
			if pk, ow, ok := workerParentLookup(api, sessionID); ok {
				parentKey, owner = pk, ow
			}
		}
		return parentKey, owner
	}
	return lastReplyNextCardWithParentLookup(rows, ensureParent)
}

func lastReplyNextCardWithParentLookup(rows []storeevents.Event, parentLookup func() (string, string)) *apicontract.RuntimeNextCard {
	for i := len(rows) - 1; i >= 0; i-- {
		switch rows[i].Type {
		case "user_message":
			if !isNonPersonUserMessageEvent(rows[i]) {
				return nil
			}
			if parentLookup != nil {
				parentKey, owner := parentLookup()
				if isParentWorkerUserMessage(rows[i], parentKey, owner) {
					return nil
				}
			}
			continue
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
			nonPerson, parentWorker := precedingUserMessageKind(rows, i, parentLookup)
			if parentWorker {
				return nil
			}
			if strings.TrimSpace(rows[i].ReplyToAgentMessageID) != "" || nonPerson {
				continue
			}
			return nil
		}
	}
	return nil
}

func (api *StreamingAPI) nextCardSessionMeta(sessionID string, allowLookup bool) (owner, workspacePath string) {
	sessionID = strings.TrimSpace(sessionID)
	if api == nil || sessionID == "" {
		return "", ""
	}
	if active, ok := api.getActiveSession(sessionID); ok && active != nil {
		owner = strings.TrimSpace(active.UserID)
		workspacePath = strings.TrimSpace(active.WorkspacePath)
	}
	if owner == "" && api.eventStore != nil {
		owner = strings.TrimSpace(api.eventStore.GetSessionOwner(sessionID))
	}
	if allowLookup && workspacePath == "" && owner != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if tab, found := chatContextTabForSession(ctx, owner, sessionID); found {
			workspacePath = strings.TrimSpace(tab.Record.WorkspacePath)
		}
	}
	return owner, workspacePath
}

// recoverNextCardsAndWorkerCountdowns restores persisted active Next steps cards and re-arms pending
// worker-forward countdown timers at server startup without scanning SQLite.
func (api *StreamingAPI) recoverNextCardsAndWorkerCountdowns() {
	if api == nil {
		return
	}
	activeCount := 0
	prunedActive := 0
	nextCardsWaitingMu.Lock()
	loadNextCardDismissedLocked()
	loadNextCardActiveLocked()
	dirty := false
	for sid, entry := range nextCardActive {
		if strings.TrimSpace(sid) == "" || !isValidPersistedNextCard(entry.Card) ||
			(entry.Card.EventID != "" && nextCardDismissed[sid] == entry.Card.EventID) {
			delete(nextCardActive, sid)
			dirty = true
			prunedActive++
			continue
		}
		if _, exists := nextCards[sid]; !exists {
			nextCards[sid] = nextCardEntry{card: cloneNextCard(entry.Card)}
		}
		activeCount++
	}
	if dirty {
		saveNextCardActiveLocked()
	}
	nextCardsWaitingMu.Unlock()

	countdownCount, prunedCountdowns := api.recoverWorkerNextCards()
	if activeCount > 0 || countdownCount > 0 || prunedActive > 0 || prunedCountdowns > 0 {
		log.Printf("[NEXT_CARD] event=startup_restored active=%d countdowns=%d pruned=%d", activeCount, countdownCount, prunedActive+prunedCountdowns)
	}
}

// listPendingNextCardSessions returns sessions that currently have an active Next steps card or a
// running worker-forward countdown so /api/sessions/active includes them immediately after restart.
func (api *StreamingAPI) listPendingNextCardSessions() []pendingNextCardSession {
	bySession := map[string]pendingNextCardSession{}
	nextCardsWaitingMu.Lock()
	loadNextCardDismissedLocked()
	loadNextCardActiveLocked()
	for sid, entry := range nextCardActive {
		if strings.TrimSpace(sid) == "" || !isValidPersistedNextCard(entry.Card) {
			continue
		}
		if entry.Card.EventID != "" && nextCardDismissed[sid] == entry.Card.EventID {
			continue
		}
		bySession[sid] = pendingNextCardSession{
			SessionID:     sid,
			Owner:         strings.TrimSpace(entry.Owner),
			WorkspacePath: strings.TrimSpace(entry.WorkspacePath),
		}
	}
	nextCardsWaitingMu.Unlock()

	for _, item := range listPendingWorkerCountdownSessions() {
		if existing, ok := bySession[item.SessionID]; ok {
			if existing.Owner == "" {
				existing.Owner = item.Owner
			}
			if existing.WorkspacePath == "" {
				existing.WorkspacePath = item.WorkspacePath
			}
			bySession[item.SessionID] = existing
			continue
		}
		bySession[item.SessionID] = item
	}
	out := make([]pendingNextCardSession, 0, len(bySession))
	for _, item := range bySession {
		out = append(out, item)
	}
	return out
}

// activeNextCard returns the chat's active next-steps card, using persisted active state when available
// and falling back once to rebuilding from the stored last reply when this process has not seen the chat yet.
func (api *StreamingAPI) activeNextCard(sessionID string) *apicontract.RuntimeNextCard {
	nextCardsWaitingMu.Lock()
	entry, known := nextCards[sessionID]
	if !known && strings.TrimSpace(sessionID) != "" {
		loadNextCardActiveLocked()
		if saved, ok := nextCardActive[sessionID]; ok {
			loadNextCardDismissedLocked()
			if isValidPersistedNextCard(saved.Card) && (saved.Card.EventID == "" || nextCardDismissed[sessionID] != saved.Card.EventID) {
				cloned := cloneNextCard(saved.Card)
				nextCards[sessionID] = nextCardEntry{card: cloned}
				nextCardsWaitingMu.Unlock()
				return cloneNextCard(cloned)
			}
			delete(nextCardActive, sessionID)
			saveNextCardActiveLocked()
		}
	}
	nextCardsWaitingMu.Unlock()
	if known || api == nil || api.eventStore == nil || strings.TrimSpace(sessionID) == "" {
		return cloneNextCard(entry.card)
	}
	card := api.lastReplyNextCardForSession(sessionID, api.eventStore.LastEventsRaw(sessionID, 120))
	owner, workspacePath := "", ""
	if card != nil {
		owner, workspacePath = api.nextCardSessionMeta(sessionID, true)
	}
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
			loadNextCardActiveLocked()
			nextCardActive[sessionID] = persistedNextCard{
				Owner:         owner,
				WorkspacePath: workspacePath,
				Card:          cloneNextCard(active),
			}
			saveNextCardActiveLocked()
		}
	}
	nextCards[sessionID] = nextCardEntry{card: active}
	nextCardsWaitingMu.Unlock()
	if card != nil {
		log.Printf("[NEXT_CARD] event=rebuilt session=%s card=%t waiting=%t priority=%s reason=%s event_id=%s", sessionID, active != nil, nextCardIsHigh(active), card.Priority, reason, card.EventID)
	}
	return cloneNextCard(active)
}

func (api *StreamingAPI) nextCardWaiting(sessionID string) bool {
	return nextCardIsHigh(api.activeNextCard(sessionID))
}

// setActiveNextCard records the active card (or nil to clear it) and logs state changes.
// A saved dismissal blocks resurrecting the same reply's card; a new user turn drops any saved dismissal.
func setActiveNextCard(sessionID string, card *apicontract.RuntimeNextCard, reason string) bool {
	return setActiveNextCardWithMeta(sessionID, card, reason, "", "")
}

func setActiveNextCardWithMeta(sessionID string, card *apicontract.RuntimeNextCard, reason, owner, workspacePath string) bool {
	owner = strings.TrimSpace(owner)
	workspacePath = strings.TrimSpace(workspacePath)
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
	loadNextCardActiveLocked()
	if next != nil {
		prevPersisted := nextCardActive[sessionID]
		nextPersisted := persistedNextCard{
			Owner:         firstNonEmptyTrimmed(owner, prevPersisted.Owner),
			WorkspacePath: firstNonEmptyTrimmed(workspacePath, prevPersisted.WorkspacePath),
			Card:          cloneNextCard(next),
		}
		if !reflect.DeepEqual(prevPersisted, nextPersisted) {
			nextCardActive[sessionID] = nextPersisted
			saveNextCardActiveLocked()
		}
	} else if _, hadPersisted := nextCardActive[sessionID]; hadPersisted {
		delete(nextCardActive, sessionID)
		saveNextCardActiveLocked()
	}
	changed := !hadPrev && next != nil || (hadPrev && !reflect.DeepEqual(prev.card, next))
	nextCards[sessionID] = nextCardEntry{card: next}
	nextCardsWaitingMu.Unlock()
	if changed {
		eventID, priority := "", ""
		if next != nil {
			eventID, priority = next.EventID, next.Priority
		}
		log.Printf("[NEXT_CARD] event=waiting session=%s card=%t waiting=%t priority=%s reason=%s event_id=%s", sessionID, next != nil, nextCardIsHigh(next), firstNonEmptyTrimmed(priority, "none"), reason, eventID)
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
		if _, isWorkerTurn := workerTurnOf(sessionID); isWorkerTurn || api.isParentWorkerUserMessageEvent(sessionID, event) {
			eventID := ""
			nextCardsWaitingMu.Lock()
			if entry, ok := nextCards[sessionID]; ok && entry.card != nil {
				eventID = entry.card.EventID
			}
			nextCardsWaitingMu.Unlock()
			saved := persistDismissedNextCard(sessionID, eventID)
			if saved {
				log.Printf("[NEXT_CARD] event=resolved session=%s reason=parent_turn saved=true event_id=%s", sessionID, eventID)
			}
			if setActiveNextCard(sessionID, nil, "parent_turn") {
				go func() {
					api.observeRuntimeSnapshot(sessionID)
					api.publishSessionChanged(sessionID)
				}()
			}
			return
		}
		if isNonPersonUserMessageEvent(event) && api.cardAskAnswered(sessionID, userMessageEventMetadata(event)) {
			return
		}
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
		if card == nil {
			if _, isWorkerTurn := workerTurnOf(sessionID); isWorkerTurn {
				if setActiveNextCard(sessionID, nil, "parent_turn_completion") {
					go func() {
						api.observeRuntimeSnapshot(sessionID)
						api.publishSessionChanged(sessionID)
					}()
				}
				return
			}
			if strings.TrimSpace(event.ReplyToAgentMessageID) != "" || api.isSilentCompletionSession(sessionID) {
				if existing := api.activeNextCard(sessionID); existing != nil {
					log.Printf("[NEXT_CARD] event=preserved session=%s reason=silent_completion event_id=%s", sessionID, existing.EventID)
				}
				return
			}
		}
		reason := "completion_no_card"
		owner, workspacePath := "", ""
		// The agent's next reply replaces its open question to a teammate (#8206).
		api.closeCardAsk(sessionID, event.ID, "replaced")
		if card != nil {
			card.EventID = event.ID
			reason = "completion"
			owner, workspacePath = api.nextCardSessionMeta(sessionID, false)
			if card.For != "" && card.Priority == nextCardPriorityHigh {
				go api.askTeammateFromCard(sessionID, owner, cloneNextCard(card))
			}
		}
		if setActiveNextCardWithMeta(sessionID, card, reason, owner, workspacePath) {
			go func() {
				api.observeRuntimeSnapshot(sessionID)
				api.publishSessionChanged(sessionID)
			}()
		}
	}
}

// resolveNextCard persists the current card's event_id so it never resurrects after a restart,
// then clears the active card and stops any worker-forward countdown.
func (api *StreamingAPI) resolveNextCard(sessionID, eventID, reason string) {
	sessionID = strings.TrimSpace(sessionID)
	eventID = strings.TrimSpace(eventID)
	if sessionID == "" {
		return
	}
	if eventID == "" {
		nextCardsWaitingMu.Lock()
		if entry, ok := nextCards[sessionID]; ok && entry.card != nil {
			eventID = entry.card.EventID
		}
		nextCardsWaitingMu.Unlock()
	}
	if eventID == "" && api != nil && api.eventStore != nil {
		if card := api.lastReplyNextCardForSession(sessionID, api.eventStore.LastEventsRaw(sessionID, 120)); card != nil {
			eventID = card.EventID
		}
	}
	saved := persistDismissedNextCard(sessionID, eventID)
	if reason == "dismissed" {
		api.closeCardAsk(sessionID, "", "dismissed")
	}
	if reason == "dismissed" {
		log.Printf("[NEXT_CARD] event=dismissed session=%s saved=%t event_id=%s", sessionID, saved, eventID)
	} else if saved {
		log.Printf("[NEXT_CARD] event=resolved session=%s reason=%s saved=true event_id=%s", sessionID, reason, eventID)
	}
	api.dropWorkerNextCard(sessionID, reason)
}

// dismissNextCard is the card's ×: it saves which reply's card was dismissed, then clears the active card
// and any worker countdown.
func (api *StreamingAPI) dismissNextCard(sessionID string) {
	api.resolveNextCard(sessionID, "", "dismissed")
}
