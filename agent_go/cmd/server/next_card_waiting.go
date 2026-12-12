package server

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
)

// Any chat whose last reply ends with a next card nobody picked shows a "Pick" badge in the left menu (owner 8 Dec:
// "use for next actions even when there is no parent or worker"). Set at turn end, cleared when a new turn starts or
// the person dismisses the card.
//
// The stored chat is the source of truth: after a restart the flag is rebuilt from the chat's last reply the first
// time the chat is asked about (it was memory-only, so a restart cleared every Pick). A dismissal is saved under the
// server state root as chat -> the dismissed reply, so it survives a restart and applies on every device.
var (
	nextCardsWaitingMu sync.Mutex
	nextCardsWaiting   = map[string]bool{} // present = known in this process
	nextCardDismissed  map[string]string   // chat -> dismissed reply event id; loaded on first use
)

var nextCardDismissedPath = func() (string, error) {
	root, err := workflowCLIStateRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "next-card-dismissed.json"), nil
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

// nextCardWaiting reports the chat's Pick flag, rebuilding it once from the stored last reply when this process
// has not seen the chat yet.
func (api *StreamingAPI) nextCardWaiting(sessionID string) bool {
	nextCardsWaitingMu.Lock()
	waiting, known := nextCardsWaiting[sessionID]
	nextCardsWaitingMu.Unlock()
	if known || api == nil || api.eventStore == nil || strings.TrimSpace(sessionID) == "" {
		return waiting
	}
	card := lastReplyNextCard(api.eventStore.LastEventsRaw(sessionID, 80))
	nextCardsWaitingMu.Lock()
	if waiting, known := nextCardsWaiting[sessionID]; known {
		nextCardsWaitingMu.Unlock()
		return waiting
	}
	reason := "no_card"
	if card != nil {
		loadNextCardDismissedLocked()
		if nextCardDismissed[sessionID] == card.EventID {
			reason = "dismissed"
		} else {
			waiting, reason = true, "card"
		}
	}
	nextCardsWaiting[sessionID] = waiting
	nextCardsWaitingMu.Unlock()
	if card != nil {
		log.Printf("[NEXT_CARD] event=rebuilt session=%s waiting=%t reason=%s", sessionID, waiting, reason)
	}
	return waiting
}

// setNextCardWaiting records the change and logs it; it reports whether the state changed. A new turn makes any
// saved dismissal obsolete, so it is dropped then.
func setNextCardWaiting(sessionID string, waiting bool, reason string) bool {
	nextCardsWaitingMu.Lock()
	changed := nextCardsWaiting[sessionID] != waiting
	nextCardsWaiting[sessionID] = waiting
	if reason == "new_turn" || reason == "person_message" {
		loadNextCardDismissedLocked()
		if _, ok := nextCardDismissed[sessionID]; ok {
			delete(nextCardDismissed, sessionID)
			saveNextCardDismissedLocked()
		}
	}
	nextCardsWaitingMu.Unlock()
	if changed {
		log.Printf("[NEXT_CARD] event=waiting session=%s waiting=%t reason=%s", sessionID, waiting, reason)
	}
	return changed
}

// dismissNextCard is the card's ×: it saves which reply's card was dismissed, then clears the Pick flag and any
// worker countdown.
func (api *StreamingAPI) dismissNextCard(sessionID string) {
	eventID := ""
	if api != nil && api.eventStore != nil {
		if card := lastReplyNextCard(api.eventStore.LastEventsRaw(sessionID, 80)); card != nil {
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
	log.Printf("[NEXT_CARD] event=dismissed session=%s saved=%t", sessionID, eventID != "")
	api.dropWorkerNextCard(sessionID, "dismissed")
}
