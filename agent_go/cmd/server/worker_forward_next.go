package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"regexp"
	"strings"
	"sync"
	"time"

	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
)

// Worker forward for next cards (#6139, owner 7 Dec: "what about if there next cards to select?"): a worker chat's
// unattended or parent/agent-started reply that ends with a next card (the ```next block, chat_reply_style.go) counts
// down like a question card. Next cards from a turn the person typed directly stay with the person so casual forks
// never wake their parent (owner, 8 Dec). When the person picks nothing in time on a non-person turn, the card's
// summary, question and answers go to the parent, which picks one (or "nothing for now") and messages the worker. The
// same wait setting, card line, left-menu badge and Send now / Keep for me apply. A new turn in the worker, or the
// person writing, stops it.

// workerNextCardPromptID is the next card's id on the forward route (a chat has one next card at a time).
const workerNextCardPromptID = "next-card"

// workerNextCardSettle is how long after a turn ends its reply is read, so the stored completion is there.
var workerNextCardSettle = 2 * time.Second

type workerNextCard struct {
	At        time.Time
	Minutes   int
	Parent    string
	ParentKey string
	Owner     string
	Summary   string
	Question  string
	Options   []string
	timer     *time.Timer
}

var (
	workerNextCardsMu sync.Mutex
	workerNextCards   = map[string]*workerNextCard{}
)

// Any chat whose last reply ends with a next card nobody picked shows a "Pick" badge in the left menu (owner 8 Dec:
// "use for next actions even when there is no parent or worker"). Set at turn end, cleared when a new turn starts.
var (
	nextCardsWaitingMu sync.Mutex
	nextCardsWaiting   = map[string]bool{}
)

func nextCardWaiting(sessionID string) bool {
	nextCardsWaitingMu.Lock()
	defer nextCardsWaitingMu.Unlock()
	return nextCardsWaiting[sessionID]
}

// setNextCardWaiting records the change and logs it; it reports whether the state changed.
func setNextCardWaiting(sessionID string, waiting bool, reason string) bool {
	nextCardsWaitingMu.Lock()
	changed := nextCardsWaiting[sessionID] != waiting
	if waiting {
		nextCardsWaiting[sessionID] = true
	} else {
		delete(nextCardsWaiting, sessionID)
	}
	nextCardsWaitingMu.Unlock()
	if changed {
		log.Printf("[NEXT_CARD] event=waiting session=%s waiting=%t reason=%s", sessionID, waiting, reason)
	}
	return changed
}

var trailingNextBlock = regexp.MustCompile("(?s)```next[ \\t]*\\r?\\n(.*?)\\r?\\n?```\\s*$")

// parseWorkerNextCard reads a reply's trailing next card; nil without one (the same rules as the app's card).
func parseWorkerNextCard(text string) *workerNextCard {
	match := trailingNextBlock.FindStringSubmatch(strings.TrimSpace(text))
	if match == nil {
		return nil
	}
	var raw struct {
		Summary  string            `json:"summary"`
		Question string            `json:"question"`
		Options  []json.RawMessage `json:"options"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(match[1])), &raw) != nil {
		return nil
	}
	card := &workerNextCard{Summary: strings.TrimSpace(raw.Summary), Question: strings.TrimSpace(raw.Question)}
	for _, item := range raw.Options {
		var text string
		if json.Unmarshal(item, &text) != nil {
			var object struct{ Label, Goal, Plan string }
			if json.Unmarshal(item, &object) != nil {
				continue
			}
			text = firstNonEmptyTrimmed(object.Label, object.Goal, object.Plan)
		}
		if text = strings.TrimSpace(text); text != "" && len(card.Options) < 3 {
			card.Options = append(card.Options, text)
		}
	}
	if card.Question == "" || len(card.Options) == 0 {
		return nil
	}
	return card
}

// lastReplyNextCard is the next card on the chat's last reply, when that reply came after the last message to it.
func lastReplyNextCard(rows []storeevents.Event) *workerNextCard {
	for i := len(rows) - 1; i >= 0; i-- {
		switch rows[i].Type {
		case "user_message":
			return nil
		case "unified_completion":
			return parseWorkerNextCard(chatRulesReplyText(rows[i]))
		}
	}
	return nil
}

// workerNextCardAfterTurn starts a worker chat's next-card countdown once a turn ends with one.
func (api *StreamingAPI) workerNextCardAfterTurn(sessionID, trigger string, personTurn bool) {
	if api == nil || api.eventStore == nil || strings.TrimSpace(sessionID) == "" || api.sessionTurnRunning(sessionID) {
		return
	}
	card := lastReplyNextCard(api.eventStore.LastEventsRaw(sessionID, 80))
	if card == nil {
		return
	}
	if setNextCardWaiting(sessionID, true, "turn_end") {
		api.observeRuntimeSnapshot(sessionID)
		api.publishSessionChanged(sessionID)
	}
	owner := api.eventStore.GetSessionOwner(sessionID)
	if owner == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tab, found := chatContextTabForSession(ctx, owner, sessionID)
	if !found || strings.TrimSpace(tab.Identity.ForkedFrom) == "" {
		return
	}
	parentName := workerParentName(ctx, owner, tab.ProfileID, tab.Identity.ForkedFrom)
	plan := planWorkerForwardFor(tab.Identity, parentName, "next_card", trigger, false, false, personTurn)
	if plan.Reason != "" {
		if plan.Reason != "not_worker" {
			log.Printf("[WORKER_FORWARD] event=kept session=%s prompt=%s parent=%s reason=%s", sessionID, workerNextCardPromptID, plan.ParentKey, plan.Reason)
		}
		return
	}
	card.Minutes, card.Parent, card.ParentKey, card.Owner = plan.Minutes, plan.Parent, plan.ParentKey, owner
	card.At = time.Now().Add(time.Duration(plan.Minutes) * workerForwardUnit)
	workerNextCardsMu.Lock()
	if old := workerNextCards[sessionID]; old != nil && old.timer != nil {
		old.timer.Stop()
	}
	card.timer = time.AfterFunc(time.Until(card.At), func() { api.forwardNextCardToParent(sessionID, card, "timer") })
	workerNextCards[sessionID] = card
	workerNextCardsMu.Unlock()
	log.Printf("[WORKER_FORWARD] event=waiting session=%s prompt=%s parent=%s minutes=%d kind=next_card options=%d", sessionID, workerNextCardPromptID, plan.ParentKey, plan.Minutes, len(card.Options))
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
	cleared := reason != "keep_for_me" && setNextCardWaiting(sessionID, false, reason)
	workerNextCardsMu.Lock()
	card := workerNextCards[sessionID]
	delete(workerNextCards, sessionID)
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
	log.Printf("[WORKER_FORWARD] event=kept session=%s prompt=%s parent=%s reason=%s kind=next_card", sessionID, workerNextCardPromptID, card.ParentKey, reason)
	api.observeRuntimeSnapshot(sessionID)
	api.publishSessionChanged(sessionID)
	return true
}

// forwardNextCardToParent sends the card to the parent (via timer or person) unless it was dropped first.
func (api *StreamingAPI) forwardNextCardToParent(sessionID string, card *workerNextCard, via string) bool {
	workerNextCardsMu.Lock()
	if workerNextCards[sessionID] != card || card == nil {
		workerNextCardsMu.Unlock()
		return false
	}
	delete(workerNextCards, sessionID)
	workerNextCardsMu.Unlock()
	if card.timer != nil {
		card.timer.Stop()
	}
	setNextCardWaiting(sessionID, false, "forwarded")
	workerForwardsOut.Store(sessionID, workerForwardOut{PromptID: workerNextCardPromptID, Parent: card.Parent, ParentKey: card.ParentKey, Owner: card.Owner})
	log.Printf("[WORKER_FORWARD] event=forwarded session=%s prompt=%s parent=%s via=%s minutes=%d kind=next_card", sessionID, workerNextCardPromptID, card.ParentKey, via, card.Minutes)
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

// workerNextCardAction runs the card's Send to parent now (now), Keep for me (keep), and Dismiss (dismiss).
func (api *StreamingAPI) workerNextCardAction(sessionID, action string) error {
	if action == "dismiss" {
		api.dropWorkerNextCard(sessionID, "dismissed")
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
