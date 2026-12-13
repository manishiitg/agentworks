package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
)

// Worker forward for next cards and plain-text person replies (#6139, updated 13 Dec):
// - A worker chat's reply that ends with a next card (the ```next block, chat_reply_style.go) counts down like a
//   question card — whether the person, a schedule, or another agent started the turn. When nobody picks in time,
//   the card's summary, question and answers go to the parent, which picks one (or "nothing for now") and messages
//   the worker.
// - A worker chat's plain-text reply (no next card, no open question) on a person-typed turn also counts down and
//   sends a capped digest to the parent so nothing the person kicked off goes unacknowledged; the parent is told
//   to only message the worker back if action is actually needed (no ping-pong).
// The same per-worker wait setting (default 15m, 0 = off), left-menu countdown, Send now / Keep for me, and
// one-level-up cap apply. A new turn in the worker, or the person writing, stops it.

// workerNextCardPromptID is the next-card / plain-reply forward id on the forward route (one active per chat).
const workerNextCardPromptID = "next-card"

const (
	workerForwardKindNextCard = "next_card"
	workerForwardKindReply    = "reply"
	workerReplyQueryMaxRunes  = 400
	workerReplyBodyMaxRunes   = 1500
)

// workerNextCardSettle is how long after a turn ends its reply is read, so the stored completion is there.
var workerNextCardSettle = 2 * time.Second

// workerNextCardRestoreOverdueDelay gives the server a brief settle window after startup before firing
// any persisted countdown whose due time already passed while the server was down.
var workerNextCardRestoreOverdueDelay = 15 * time.Second

type workerNextCard struct {
	Kind          string // "next_card" (default) or "reply" (plain-text person reply)
	EventID       string // the stored reply
	At            time.Time
	Minutes       int
	Parent        string
	ParentKey     string
	Owner         string
	WorkspacePath string
	Summary       string
	Question      string
	Options       []string
	UserQuery     string // for Kind=="reply": capped person prompt
	ReplyText     string // for Kind=="reply": capped worker reply
	timer         *time.Timer
}

type persistedWorkerNextCard struct {
	Kind          string    `json:"kind,omitempty"`
	EventID       string    `json:"event_id,omitempty"`
	At            time.Time `json:"at"`
	Minutes       int       `json:"minutes"`
	Parent        string    `json:"parent,omitempty"`
	ParentKey     string    `json:"parent_key"`
	Owner         string    `json:"owner,omitempty"`
	WorkspacePath string    `json:"workspace_path,omitempty"`
	Summary       string    `json:"summary,omitempty"`
	Question      string    `json:"question,omitempty"`
	Options       []string  `json:"options,omitempty"`
	UserQuery     string    `json:"user_query,omitempty"`
	ReplyText     string    `json:"reply_text,omitempty"`
}

func truncateWorkerForwardRunes(text string, maxRunes int) string {
	text = strings.TrimSpace(text)
	if maxRunes <= 0 || len(text) <= maxRunes {
		return text
	}
	runes := []rune(text)
	if len(runes) <= maxRunes {
		return text
	}
	return strings.TrimSpace(string(runes[:maxRunes])) + "…"
}

var (
	workerNextCardsMu sync.Mutex
	workerNextCards   = map[string]*workerNextCard{}
)

var workerNextCardsPath = func() (string, error) {
	p, err := nextCardDismissedPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(p), "worker-next-cards.json"), nil
}

func saveWorkerNextCardsLocked() {
	path, err := workerNextCardsPath()
	if err != nil {
		log.Printf("[WORKER_FORWARD] event=countdown_save_failed reason=no_state_root err=%v", err)
		return
	}
	payload := make(map[string]persistedWorkerNextCard, len(workerNextCards))
	for sid, card := range workerNextCards {
		if card == nil || strings.TrimSpace(sid) == "" || strings.TrimSpace(card.ParentKey) == "" || card.At.IsZero() {
			continue
		}
		payload[sid] = persistedWorkerNextCard{
			Kind:          firstNonEmptyTrimmed(card.Kind, workerForwardKindNextCard),
			EventID:       card.EventID,
			At:            card.At.UTC(),
			Minutes:       card.Minutes,
			Parent:        card.Parent,
			ParentKey:     card.ParentKey,
			Owner:         card.Owner,
			WorkspacePath: card.WorkspacePath,
			Summary:       card.Summary,
			Question:      card.Question,
			Options:       append([]string(nil), card.Options...),
			UserQuery:     card.UserQuery,
			ReplyText:     card.ReplyText,
		}
	}
	raw, _ := json.Marshal(payload)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err == nil {
		err = fsutil.WriteFileAtomic(path, raw, 0o600)
	}
	if err != nil {
		log.Printf("[WORKER_FORWARD] event=countdown_save_failed reason=write err=%v", err)
	}
}

func listPendingWorkerCountdownSessions() []pendingNextCardSession {
	workerNextCardsMu.Lock()
	defer workerNextCardsMu.Unlock()
	out := make([]pendingNextCardSession, 0, len(workerNextCards))
	for sid, card := range workerNextCards {
		if card == nil || strings.TrimSpace(sid) == "" {
			continue
		}
		out = append(out, pendingNextCardSession{
			SessionID:     sid,
			Owner:         strings.TrimSpace(card.Owner),
			WorkspacePath: strings.TrimSpace(card.WorkspacePath),
		})
	}
	return out
}

func (api *StreamingAPI) recoverWorkerNextCards() (restored, pruned int) {
	path, err := workerNextCardsPath()
	if err != nil {
		return 0, 0
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return 0, 0
	}
	saved := map[string]persistedWorkerNextCard{}
	if err := json.Unmarshal(raw, &saved); err != nil {
		return 0, 0
	}
	now := time.Now()
	dirty := false
	for sid, rec := range saved {
		sid = strings.TrimSpace(sid)
		kind := firstNonEmptyTrimmed(rec.Kind, workerForwardKindNextCard)
		if sid == "" || strings.TrimSpace(rec.ParentKey) == "" || rec.At.IsZero() {
			dirty = true
			pruned++
			continue
		}
		if kind == workerForwardKindNextCard && rec.EventID != "" && isDismissedNextCard(sid, rec.EventID) {
			dirty = true
			pruned++
			continue
		}
		card := &workerNextCard{
			Kind:          kind,
			EventID:       rec.EventID,
			At:            rec.At.UTC(),
			Minutes:       rec.Minutes,
			Parent:        rec.Parent,
			ParentKey:     rec.ParentKey,
			Owner:         rec.Owner,
			WorkspacePath: rec.WorkspacePath,
			Summary:       rec.Summary,
			Question:      rec.Question,
			Options:       append([]string(nil), rec.Options...),
			UserQuery:     rec.UserQuery,
			ReplyText:     rec.ReplyText,
		}
		delay := card.At.Sub(now)
		if delay < workerNextCardRestoreOverdueDelay {
			delay = workerNextCardRestoreOverdueDelay
		}
		sessionID := sid
		workerNextCardsMu.Lock()
		if old := workerNextCards[sessionID]; old != nil && old.timer != nil {
			old.timer.Stop()
		}
		card.timer = time.AfterFunc(delay, func() { api.forwardNextCardToParent(sessionID, card, "timer") })
		workerNextCards[sessionID] = card
		workerNextCardsMu.Unlock()
		restored++
		log.Printf("[WORKER_FORWARD] event=waiting session=%s prompt=%s parent=%s minutes=%d kind=%s reason=restored", sessionID, workerNextCardPromptID, card.ParentKey, card.Minutes, kind)
	}
	if dirty {
		workerNextCardsMu.Lock()
		saveWorkerNextCardsLocked()
		workerNextCardsMu.Unlock()
	}
	return restored, pruned
}

// parseWorkerNextCard reads a reply's trailing next card into the worker-forwarding representation.
func parseWorkerNextCard(text string) *workerNextCard {
	parsed := parseNextCard(text)
	if parsed == nil {
		return nil
	}
	options := make([]string, 0, len(parsed.Options))
	for _, opt := range parsed.Options {
		options = append(options, opt.Text)
	}
	return &workerNextCard{
		EventID:  parsed.EventID,
		Summary:  parsed.Summary,
		Question: parsed.Question,
		Options:  options,
	}
}

// workerNextCardAfterTurn ensures the session's active next card is populated and starts a worker chat's
// countdown once a turn ends with a next card — or with a plain-text reply to a person-typed turn.
func (api *StreamingAPI) workerNextCardAfterTurn(sessionID, trigger string, personTurn bool) {
	if api == nil || api.eventStore == nil || strings.TrimSpace(sessionID) == "" || api.sessionTurnRunning(sessionID) {
		return
	}
	rows := api.eventStore.LastEventsRaw(sessionID, 120)
	owner, workspacePath := api.nextCardSessionMeta(sessionID, false)
	var card *workerNextCard
	if parsed := api.lastReplyNextCardForSession(sessionID, rows); parsed != nil {
		if setActiveNextCardWithMeta(sessionID, parsed, "turn_end", owner, workspacePath) {
			api.observeRuntimeSnapshot(sessionID)
			api.publishSessionChanged(sessionID)
		}
		// Only start a worker-forward countdown if the just-finished turn itself emitted a card
		// (not an earlier card preserved across a peer agent message) and it hasn't been dismissed.
		if api.activeNextCard(sessionID) != nil && latestTurnNextCard(rows) != nil {
			options := make([]string, 0, len(parsed.Options))
			for _, opt := range parsed.Options {
				options = append(options, opt.Text)
			}
			card = &workerNextCard{
				Kind:     workerForwardKindNextCard,
				EventID:  parsed.EventID,
				Summary:  parsed.Summary,
				Question: parsed.Question,
				Options:  options,
			}
		}
	}
	if card == nil && personTurn {
		// Don't start a plain-reply countdown if a question/plan approval card is already waiting.
		if waiting, _, _, _ := api.deriveSessionUserInputState(sessionID); waiting {
			return
		}
		eventID, replyText, userQuery, ok := latestTurnPlainReply(rows)
		if !ok {
			return
		}
		card = &workerNextCard{
			Kind:      workerForwardKindReply,
			EventID:   eventID,
			UserQuery: truncateWorkerForwardRunes(userQuery, workerReplyQueryMaxRunes),
			ReplyText: truncateWorkerForwardRunes(replyText, workerReplyBodyMaxRunes),
		}
	}
	if card == nil {
		return
	}
	if owner == "" {
		owner = api.eventStore.GetSessionOwner(sessionID)
	}
	if owner == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tab, found := chatContextTabForSession(ctx, owner, sessionID)
	if !found || strings.TrimSpace(tab.Identity.ForkedFrom) == "" {
		return
	}
	if workspacePath == "" {
		workspacePath = strings.TrimSpace(tab.Record.WorkspacePath)
	}
	kind := firstNonEmptyTrimmed(card.Kind, workerForwardKindNextCard)
	parentName := workerParentName(ctx, owner, tab.ProfileID, tab.Identity.ForkedFrom)
	plan := planWorkerForwardFor(tab.Identity, parentName, kind, trigger, false, false, personTurn)
	if plan.Reason != "" {
		if plan.Reason != "not_worker" {
			log.Printf("[WORKER_FORWARD] event=kept session=%s prompt=%s parent=%s reason=%s kind=%s", sessionID, workerNextCardPromptID, plan.ParentKey, plan.Reason, kind)
		}
		return
	}
	card.Minutes, card.Parent, card.ParentKey, card.Owner, card.WorkspacePath = plan.Minutes, plan.Parent, plan.ParentKey, owner, workspacePath
	card.At = time.Now().Add(time.Duration(plan.Minutes) * workerForwardUnit)
	workerNextCardsMu.Lock()
	if old := workerNextCards[sessionID]; old != nil && old.timer != nil {
		old.timer.Stop()
	}
	card.timer = time.AfterFunc(time.Until(card.At), func() { api.forwardNextCardToParent(sessionID, card, "timer") })
	workerNextCards[sessionID] = card
	saveWorkerNextCardsLocked()
	workerNextCardsMu.Unlock()
	log.Printf("[WORKER_FORWARD] event=waiting session=%s prompt=%s parent=%s minutes=%d kind=%s options=%d", sessionID, workerNextCardPromptID, plan.ParentKey, plan.Minutes, kind, len(card.Options))
	api.observeRuntimeSnapshot(sessionID)
	api.publishSessionChanged(sessionID)
}

// workerNextCardDue is when the chat's next card goes to its parent, and the parent's name; nil when none counts down.
func workerNextCardDue(sessionID string) (*time.Time, string) {
	workerNextCardsMu.Lock()
	defer workerNextCardsMu.Unlock()
	card := workerNextCards[sessionID]
	if card == nil {
		return nil, ""
	}
	at := card.At.UTC()
	return &at, card.Parent
}

// dropWorkerNextCard stops a countdown: reason is new_turn, person_message or keep_for_me.
func (api *StreamingAPI) dropWorkerNextCard(sessionID, reason string) bool {
	cleared := reason != "keep_for_me" && setActiveNextCard(sessionID, nil, reason)
	workerNextCardsMu.Lock()
	card := workerNextCards[sessionID]
	if card != nil {
		delete(workerNextCards, sessionID)
		saveWorkerNextCardsLocked()
	}
	workerNextCardsMu.Unlock()
	if card == nil {
		if cleared {
			api.observeRuntimeSnapshot(sessionID)
			api.publishSessionChanged(sessionID)
		}
		return false
	}
	if card.timer != nil {
		card.timer.Stop()
	}
	kind := firstNonEmptyTrimmed(card.Kind, workerForwardKindNextCard)
	log.Printf("[WORKER_FORWARD] event=kept session=%s prompt=%s parent=%s reason=%s kind=%s", sessionID, workerNextCardPromptID, card.ParentKey, reason, kind)
	api.observeRuntimeSnapshot(sessionID)
	api.publishSessionChanged(sessionID)
	return true
}

// forwardNextCardToParent sends the card or plain reply to the parent (via timer or person) unless dropped first.
func (api *StreamingAPI) forwardNextCardToParent(sessionID string, card *workerNextCard, via string) bool {
	if via == "timer" && api != nil && api.sessionTurnRunning(sessionID) {
		workerNextCardsMu.Lock()
		if workerNextCards[sessionID] == card {
			delete(workerNextCards, sessionID)
			saveWorkerNextCardsLocked()
		}
		workerNextCardsMu.Unlock()
		return false
	}
	workerNextCardsMu.Lock()
	if workerNextCards[sessionID] != card || card == nil {
		workerNextCardsMu.Unlock()
		return false
	}
	delete(workerNextCards, sessionID)
	saveWorkerNextCardsLocked()
	workerNextCardsMu.Unlock()
	if card.timer != nil {
		card.timer.Stop()
	}
	kind := firstNonEmptyTrimmed(card.Kind, workerForwardKindNextCard)
	if kind == workerForwardKindReply {
		// Plain-text replies do not store workerForwardsOut: the parent is asked to only message the worker
		// back when action is needed, so the worker must not sit stuck in "Waiting on parent".
		log.Printf("[WORKER_FORWARD] event=forwarded session=%s prompt=%s parent=%s via=%s minutes=%d kind=%s", sessionID, workerNextCardPromptID, card.ParentKey, via, card.Minutes, kind)
		api.observeRuntimeSnapshot(sessionID)
		api.publishSessionChanged(sessionID)
		go api.tellParentFromWorker(context.Background(), card.Owner, sessionID, workerNextCardPromptID, card.ParentKey, func(name, address string) string {
			return workerPlainReplyText(name, address, card, via)
		})
		return true
	}
	if persistDismissedNextCard(sessionID, card.EventID) {
		log.Printf("[NEXT_CARD] event=resolved session=%s reason=forwarded saved=true event_id=%s", sessionID, card.EventID)
	}
	setActiveNextCard(sessionID, nil, "forwarded")
	workerForwardsOut.Store(sessionID, workerForwardOut{PromptID: workerNextCardPromptID, Parent: card.Parent, ParentKey: card.ParentKey, Owner: card.Owner})
	log.Printf("[WORKER_FORWARD] event=forwarded session=%s prompt=%s parent=%s via=%s minutes=%d kind=%s", sessionID, workerNextCardPromptID, card.ParentKey, via, card.Minutes, kind)
	api.observeRuntimeSnapshot(sessionID)
	api.publishSessionChanged(sessionID)
	go api.tellParentFromWorker(context.Background(), card.Owner, sessionID, workerNextCardPromptID, card.ParentKey, func(name, address string) string {
		return workerNextCardText(name, address, card, via)
	})
	return true
}

func workerNextCardText(workerName, address string, card *workerNextCard, via string) string {
	why := fmt.Sprintf("The person didn't pick a next step in %d min, so it comes to you.", card.Minutes)
	if via == "person" {
		why = "The person sent it to you to pick."
	}
	lines := []string{fmt.Sprintf("[Next step from your worker %s] %s", workerName, why)}
	if card.Summary != "" {
		lines = append(lines, "Where it is: "+card.Summary)
	}
	lines = append(lines, card.Question, "Options: "+strings.Join(card.Options, " / "))
	return strings.Join(lines, "\n") + "\n\nPick one, or tell it \"Nothing for now\" when it should stop. " + fmt.Sprintf(workerForwardRules, address)
}

const workerPlainReplyRules = "Review it and acknowledge briefly in your own chat. " +
	"Only message the worker back (messages action=ask target=%s) if there is an unanswered question, a blocker, or a clear next step within your authority (from your brief, your chat, the repo and the decisions log); otherwise do not message the worker back. " +
	"If it needs the person's decision (money, access, sharing or Team membership, logins or secrets, deleting or migrating data, client-server deploys, anything outward-facing, or what they said they decide), send the person a Needs-you card (messages, target=person:<name>, with buttons) with your recommendation. " +
	"Don't pass it further up."

func workerPlainReplyText(workerName, address string, card *workerNextCard, via string) string {
	why := fmt.Sprintf("The person didn't reply in %d min, so it comes to you to review.", card.Minutes)
	if via == "person" {
		why = "The person sent this reply to you to review."
	}
	lines := []string{fmt.Sprintf("[Reply from your worker %s] %s", workerName, why)}
	if card.UserQuery != "" {
		lines = append(lines, "Person asked: "+card.UserQuery)
	}
	if card.ReplyText != "" {
		lines = append(lines, "Worker replied:\n"+card.ReplyText)
	}
	return strings.Join(lines, "\n\n") + "\n\n" + fmt.Sprintf(workerPlainReplyRules, address)
}

// workerNextCardAction runs the card's Send to parent now (now), Keep for me (keep), and Dismiss (dismiss).
func (api *StreamingAPI) workerNextCardAction(sessionID, action string) error {
	if action == "dismiss" {
		api.dismissNextCard(sessionID)
		return nil
	}
	workerNextCardsMu.Lock()
	card := workerNextCards[sessionID]
	workerNextCardsMu.Unlock()
	if card == nil {
		log.Printf("[WORKER_FORWARD] event=refused session=%s prompt=%s action=%s reason=not_counting_down", sessionID, workerNextCardPromptID, action)
		return fmt.Errorf("this next step is no longer waiting to be sent")
	}
	switch action {
	case "keep":
		api.dropWorkerNextCard(sessionID, "keep_for_me")
		return nil
	case "now":
		if !api.forwardNextCardToParent(sessionID, card, "person") {
			return fmt.Errorf("this next step is no longer waiting to be sent")
		}
		return nil
	}
	return fmt.Errorf("action is now, keep, or dismiss")
}
