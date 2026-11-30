package server

import (
	"errors"
	"log"
	"time"
)

// markChatTurnDoneBeforeSave shows a person's finished chat turn as completed once its history is in memory,
// before the transcript is written to disk. A large chat's save can take a minute (an 18,000-message Antigravity
// chat took 13-57s whenever the save rewrote the whole file), and the chat kept spinning after its answer was
// on screen. The in-memory history a next turn reads is already current here, and saves still run one at a time.
// The usual checks at the end of the turn run again after the save and keep a stop or failure as before.
// Scheduled and webhook runs keep waiting for the save: a completed run starts the next scheduled message.
func (api *StreamingAPI) markChatTurnDoneBeforeSave(sessionID string, ctxErr error, since time.Time) bool {
	info, exists := api.getActiveSession(sessionID)
	if !exists {
		return false
	}
	// A turn Stop cancelled (the person's Stop or the limit for each message, #4914) also stops spinning now; a
	// stopped session, an inactive turn (a failure) and scheduled runs keep the checks after the save.
	if ctxErr != nil {
		if errors.Is(ctxErr, errTurnInactive) || api.isSessionMarkedStopped(sessionID) || liveFeedScheduledSession(sessionID, info.TriggeredBy) {
			return false
		}
		log.Printf("[COMPLETION] Session %s stopped; marking canceled before the transcript save", sessionID)
		api.updateSessionStatus(sessionID, "canceled")
		return true
	}
	failure := ""
	if !api.isSessionMarkedStopped(sessionID) {
		failure = scheduledTurnFailure(api.eventStore, sessionID, since)
	}
	if !chatTurnDoneBeforeSave(ctxErr, api.isSessionMarkedStopped(sessionID), info.Status, liveFeedScheduledSession(sessionID, info.TriggeredBy), failure) {
		return false
	}
	log.Printf("[COMPLETION] Session %s answered; marking completed before the transcript save", sessionID)
	api.updateSessionStatus(sessionID, "completed")
	return true
}

func chatTurnDoneBeforeSave(ctxErr error, stopped bool, status string, scheduled bool, failure string) bool {
	if ctxErr != nil || stopped || scheduled || failure != "" {
		return false
	}
	switch normalizeSessionLifecycleStatus(status) {
	case sessionLifecycleFailed, sessionLifecycleStopped:
		return false
	}
	return true
}
