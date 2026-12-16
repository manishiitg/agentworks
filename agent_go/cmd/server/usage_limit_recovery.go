package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	unifiedevents "github.com/manishiitg/mcpagent/events"
)

const usageLimitContinueTrigger = "usage_limit_continue"
const usageLimitContinueMessage = "Continue where you left off."
const usageLimitMaxOverdue = 24 * time.Hour

type usageLimitRecoveryRecord struct {
	IncomingTurnIDs []string  `json:"incoming_turn_ids,omitempty"`
	EventID         string    `json:"event_id"`
	FailedAt        time.Time `json:"failed_at"`
	ResetAt         time.Time `json:"reset_at"`
	Canceled        bool      `json:"canceled,omitempty"`
	Consumed        bool      `json:"consumed"`
}

func usageLimitRecoveryID(record restartContinueRecord) string {
	return "usage-limit:" + record.QueryID + ":" + record.UsageLimit.EventID
}

func usageLimitResetReason(recovery usageLimitRecoveryRecord, now time.Time) string {
	if !recovery.ResetAt.After(recovery.FailedAt) {
		return "reset_not_after_failure"
	}
	if now.Sub(recovery.ResetAt) > usageLimitMaxOverdue {
		return "reset_overdue"
	}
	return ""
}

// Only structured main-turn failures can arm recovery. Tool/child errors and
// diagnostic prose cannot supply a reset time or a new execution authority.
func (api *StreamingAPI) observeUsageLimitFailure(sessionID string, event storeevents.Event) {
	if event.Type != "unified_completion" || event.Data == nil || event.ID == "" {
		return
	}
	var payload struct {
		Status   string `json:"status"`
		Metadata struct {
			Code    string `json:"error_code"`
			RetryAt string `json:"retry_at"`
			Source  string `json:"source"`
			NotSent bool   `json:"not_sent"`
		} `json:"metadata"`
	}
	raw, err := json.Marshal(event.Data.Data)
	if err != nil || json.Unmarshal(raw, &payload) != nil || payload.Metadata.Code != "quota_exhausted" || payload.Status == "completed" {
		return
	}
	reset, err := time.Parse(time.RFC3339, payload.Metadata.RetryAt)
	if err != nil {
		log.Printf("[USAGE_LIMIT_RECOVERY] session=%s event=%s action=skipped reason=reset_missing", sessionID, event.ID)
		return
	}
	userID := api.eventStore.GetSessionOwner(sessionID)
	if userID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	// Queue -> restart is the same lock order used at startup and claim.
	queueLock := productConversationRegistryMutex(conversationTurnQueuePath(userID))
	queueLock.Lock()
	restartLock := productConversationRegistryMutex(restartContinuePath(userID))
	restartLock.Lock()
	document, err := api.readRestartContinueRecords(ctx, userID)
	var turns []queuedConversationTurn
	armed, resent := false, false
	if err == nil {
		record, known := document.Chats[sessionID]
		reason := ""
		api.retainedMainTurnsMu.Lock()
		expected, tracked := api.retainedMainTurnCanonicalIDs[api.retainedMainTurnExecutionIDs[sessionID]]
		api.retainedMainTurnsMu.Unlock()
		// Foreground Session.Run is observed under its admitted host query. Its own failed completion is also marked
		// source=mcpagent_session (mcpagent Session.Run), so that mark alone does not make it a follow-up: only while a
		// retained native follow-up is tracked must the completion match that follow-up's accepted native ID (#8185).
		foregroundOwned := event.ObserverQueryID == record.QueryID && completionMetadataFlag(event, "canonical_turn_completion") &&
			(payload.Metadata.Source != "mcpagent_session" || !tracked)
		queryOwned := event.ExecutionID == record.QueryID || foregroundOwned
		switch {
		case !known || record.QueryID == "":
			reason = "runtime_config_missing"
		case event.Timestamp.IsZero() || event.Timestamp.Before(record.SavedAt):
			reason = "older_failure"
		// Stored main events have a structural session/main parent. A parent
		// alone does not mean a child agent (#3071); retain exact native/query
		// matching below and refuse every non-root execution parent/kind.
		case (event.ParentExecutionID != "" && event.ParentExecutionID != "session:"+sessionID && event.ParentExecutionID != "main:"+sessionID) || (event.ExecutionKind != "" && event.ExecutionKind != "main_agent"):
			reason = "not_main_turn"
		case !queryOwned && payload.Metadata.Source != "mcpagent_session":
			reason = "different_turn"
		case api.isSessionMarkedStopped(sessionID):
			reason = "stopped"
		case record.UsageLimit != nil && record.UsageLimit.EventID == event.ID:
			reason = "already_considered"
		}
		// An older native completion cannot arm the newer accepted retained input.
		if reason == "" && !queryOwned && !tracked {
			reason = "native_turn_not_owned"
		}
		if reason == "" && tracked && !expected.matchesCompletion(event) {
			reason = "different_native_turn"
		}
		recovery := usageLimitRecoveryRecord{EventID: event.ID, FailedAt: event.Timestamp, ResetAt: reset}
		if reason == "" {
			reason = usageLimitResetReason(recovery, time.Now())
		}
		if reason == "" {
			turns, err = api.readConversationTurnQueue(ctx, userID)
			if err == nil && waitingPersonTurn(turns, sessionID) {
				reason = "person_message_queued"
			}
		}
		if reason == "" && err == nil {
			for _, turn := range turns {
				if turn.SessionID == sessionID && turn.StartedAt != nil && queuedTurnDisplayAttribution(sessionID, turn)["source"] == "agent_message" {
					if turn.UsageLimitRecoveryID != "" {
						reason = "incoming_retry_already_attempted"
						break
					}
					recovery.IncomingTurnIDs = append(recovery.IncomingTurnIDs, turn.ID)
				}
			}
		}
		if reason == "" && err == nil {
			record.UsageLimit = &recovery
			document.Chats[sessionID] = record
			err = api.writeRestartContinueRecords(ctx, userID, document)
			if err == nil {
				if len(recovery.IncomingTurnIDs) > 0 {
					for i := range turns {
						if slices.Contains(recovery.IncomingTurnIDs, turns[i].ID) {
							turns[i] = usageLimitIncomingTurn(record, turns[i])
						}
					}
				} else {
					queued := usageLimitQueuedTurn(userID, record)
					if payload.Metadata.NotSent {
						resent = api.usageLimitResendInput(&queued, record.QueryID)
					}
					turns = append(turns, queued)
				}
				err = api.writeConversationTurnQueue(ctx, userID, turns)
				armed = err == nil
			}
		} else if reason != "" {
			log.Printf("[USAGE_LIMIT_RECOVERY] session=%s turn=%s event=%s action=skipped reason=%s execution=%s kind=%s parent=%s observer_query=%s source=%s retained_tracked=%t", sessionID, record.QueryID, event.ID, reason, event.ExecutionID, event.ExecutionKind, event.ParentExecutionID, event.ObserverQueryID, payload.Metadata.Source, tracked)
		}
	}
	restartLock.Unlock()
	queueLock.Unlock()
	if err != nil {
		log.Printf("[USAGE_LIMIT_RECOVERY] session=%s event=%s action=failed reason=arm_storage_failed", sessionID, event.ID)
		return
	}
	if !armed {
		return
	}
	api.markNativeGoalRestoreUsageLimited(sessionID)
	api.conversationTurnQueueMu.Lock()
	api.registerConversationQueueOwnerLocked(userID, sessionID)
	api.conversationTurnQueueMu.Unlock()
	api.eventStore.AddEvent(sessionID, storeevents.Event{
		ID: "usage-limit-notice:" + event.ID, Type: "usage_limit_notice", SessionID: sessionID, Timestamp: time.Now(),
		Data: unifiedevents.NewAgentEvent(&unifiedevents.GenericEventData{
			BaseEventData: unifiedevents.BaseEventData{Timestamp: time.Now()},
			Data:          map[string]interface{}{"retry_at": reset.UTC().Format(time.RFC3339)},
		}),
	})
	log.Printf("[USAGE_LIMIT_RECOVERY] session=%s event=%s action=armed reset_at=%s input_not_sent=%t resend_input=%t", sessionID, event.ID, reset.UTC().Format(time.RFC3339), payload.Metadata.NotSent, resent)
	api.kickConversationTurnQueue(sessionID)
}

// usageLimitInput is a turn's own input, kept in memory for a refused-before-sending turn.
type usageLimitInput struct {
	QueryID     string
	Query       string
	Attachments []pendingChatAttachment
}

const usageLimitResendPrefix = "[Your usage limit has reset. The message below was sent while the limit was reached and never reached you. Answer it now.]\n\n"

// usageLimitResendInput puts the refused turn's own message back into the continuation: the usage check refused it
// before the model saw it, so "Continue where you left off." alone left the person's message unanswered.
func (api *StreamingAPI) usageLimitResendInput(turn *queuedConversationTurn, queryID string) bool {
	value, ok := api.usageLimitInputs.Load(turn.SessionID)
	input, _ := value.(usageLimitInput)
	if !ok || input.QueryID != queryID || strings.TrimSpace(input.Query) == "" {
		log.Printf("[USAGE_LIMIT_RECOVERY] session=%s turn=%s action=resend_skipped reason=input_unknown", turn.SessionID, queryID)
		return false
	}
	turn.Request.Query = usageLimitResendPrefix + input.Query
	turn.Request.PendingAttachments = input.Attachments
	return true
}

func usageLimitQueuedTurn(userID string, record restartContinueRecord) queuedConversationTurn {
	req := record.Request
	req.Query, req.Message = usageLimitContinueMessage, ""
	req.TriggeredBy = usageLimitContinueTrigger
	at := record.UsageLimit.ResetAt
	return queuedConversationTurn{UsageLimitRecoveryID: usageLimitRecoveryID(record), ID: usageLimitRecoveryID(record), UserID: userID, SessionID: record.SessionID, Request: req, Principal: record.Principal, RetryAt: &at, CreatedAt: record.UsageLimit.FailedAt}
}

// Startup runs under both document locks. Rebuild a missing queue row from its
// recovery receipt, never from the failed person's prompt.
func (api *StreamingAPI) prepareUsageLimitContinues(document *restartContinueDocument, userID string, turns []queuedConversationTurn) []queuedConversationTurn {
	for sid, record := range document.Chats {
		if record.UsageLimit == nil || record.UsageLimit.Consumed {
			continue
		}
		reason := usageLimitResetReason(*record.UsageLimit, time.Now())
		if api.isSessionMarkedStopped(sid) || waitingPersonTurn(turns, sid) {
			reason = "person_superseded"
		}
		if reason != "" {
			record.UsageLimit.Consumed = true
			document.Chats[sid] = record
			log.Printf("[USAGE_LIMIT_RECOVERY] session=%s turn=%s action=skipped reason=%s", sid, record.QueryID, reason)
			continue
		}
		found := false
		for _, turn := range turns {
			if turn.ID == usageLimitRecoveryID(record) {
				found = true
				break
			}
		}
		if len(record.UsageLimit.IncomingTurnIDs) > 0 {
			for i := range turns {
				if slices.Contains(record.UsageLimit.IncomingTurnIDs, turns[i].ID) {
					turns[i] = usageLimitIncomingTurn(record, turns[i])
				}
			}
		} else if !found {
			turns = append(turns, usageLimitQueuedTurn(userID, record))
		}
		log.Printf("[USAGE_LIMIT_RECOVERY] session=%s turn=%s action=restored reset_at=%s", sid, record.QueryID, record.UsageLimit.ResetAt.UTC().Format(time.RFC3339))
	}
	return turns
}

// Call after admitted person input or Stop. A stopped receipt survives restart;
// the existing queue timer may fire later but will find nothing claimable.
func (api *StreamingAPI) cancelUsageLimitRecovery(sessionID, reason string) error {
	if api.eventStore == nil {
		return nil
	}
	userID := api.eventStore.GetSessionOwner(sessionID)
	if userID == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	lock := productConversationRegistryMutex(restartContinuePath(userID))
	lock.Lock()
	defer lock.Unlock()
	document, err := api.readRestartContinueRecords(ctx, userID)
	if err == nil {
		record := document.Chats[sessionID]
		if record.UsageLimit == nil || record.UsageLimit.Canceled {
			return nil
		}
		record.UsageLimit.Consumed = true
		record.UsageLimit.Canceled = true
		document.Chats[sessionID] = record
		err = api.writeRestartContinueRecords(ctx, userID, document)
	}
	if err != nil {
		log.Printf("[USAGE_LIMIT_RECOVERY] session=%s action=failed reason=cancel_storage_failed", sessionID)
		return err
	}
	log.Printf("[USAGE_LIMIT_RECOVERY] session=%s action=skipped reason=%s", sessionID, reason)
	return nil
}

// Called while the owner's queue is locked, before claim. Both claim paths use
// the same receipt; consuming it BEFORE dispatch prevents a crash from replaying.
func (api *StreamingAPI) consumeUsageLimitContinue(ctx context.Context, userID string, turn queuedConversationTurn) (bool, error) {
	if turn.UsageLimitRecoveryID == "" {
		return true, nil
	}
	lock := productConversationRegistryMutex(restartContinuePath(userID))
	lock.Lock()
	defer lock.Unlock()
	document, err := api.readRestartContinueRecords(ctx, userID)
	if err != nil {
		return false, err
	}
	record := document.Chats[turn.SessionID]
	if record.UsageLimit == nil || record.UsageLimit.Consumed || usageLimitRecoveryID(record) != turn.UsageLimitRecoveryID || api.isSessionMarkedStopped(turn.SessionID) {
		return false, nil
	}
	if reason := usageLimitResetReason(*record.UsageLimit, time.Now()); reason != "" {
		return false, fmt.Errorf("usage recovery %s", reason)
	}
	record.UsageLimit.Consumed = true
	document.Chats[turn.SessionID] = record
	if err := api.writeRestartContinueRecords(ctx, userID, document); err != nil {
		return false, err
	}
	log.Printf("[USAGE_LIMIT_RECOVERY] session=%s turn=%s action=started reason=reset_due", turn.SessionID, turn.ID)
	return true, nil
}

func (api *StreamingAPI) pruneUsageLimitContinues(ctx context.Context, userID string, turns []queuedConversationTurn) ([]queuedConversationTurn, error) {
	has := false
	for _, turn := range turns {
		if turn.StartedAt == nil && turn.UsageLimitRecoveryID != "" {
			has = true
			break
		}
	}
	if !has {
		return turns, nil
	}
	lock := productConversationRegistryMutex(restartContinuePath(userID))
	lock.Lock()
	defer lock.Unlock()
	document, err := api.readRestartContinueRecords(ctx, userID)
	if err != nil {
		return nil, err
	}
	kept := make([]queuedConversationTurn, 0, len(turns))
	changed := false
	queueChanged := false
	for _, turn := range turns {
		if turn.StartedAt == nil && turn.UsageLimitRecoveryID != "" {
			record := document.Chats[turn.SessionID]
			reason := ""
			switch {
			case record.UsageLimit == nil || record.UsageLimit.Consumed || usageLimitRecoveryID(record) != turn.UsageLimitRecoveryID:
				reason = "superseded"
			case api.isSessionMarkedStopped(turn.SessionID) || waitingPersonTurn(turns, turn.SessionID):
				reason = "person_superseded"
			default:
				reason = usageLimitResetReason(*record.UsageLimit, time.Now())
			}
			if reason != "" {
				queueChanged = true
				if record.UsageLimit != nil && !record.UsageLimit.Consumed {
					record.UsageLimit.Consumed = true
					document.Chats[turn.SessionID] = record
					changed = true
				}
				log.Printf("[USAGE_LIMIT_RECOVERY] session=%s turn=%s action=skipped reason=%s", turn.SessionID, turn.ID, reason)
				if turn.Request.TriggeredBy != usageLimitContinueTrigger {
					turn.UsageLimitRecoveryID = ""
					turn.RetryAt = nil
					turn.markDeliveryFailed(queuedTurnFailureMessage)
					kept = append(kept, turn)
				}
				continue
			}
		}
		kept = append(kept, turn)
	}
	if changed {
		if err := api.writeRestartContinueRecords(ctx, userID, document); err != nil {
			return nil, err
		}
	}
	if queueChanged {
		if err := api.writeConversationTurnQueue(ctx, userID, kept); err != nil {
			return nil, err
		}
	}
	return kept, nil
}

// Recheck the consumed receipt immediately before entering ordinary admission:
// Stop or a new person message may have arrived after the queue claim.
func (api *StreamingAPI) usageLimitContinuationCurrent(ctx context.Context, turn queuedConversationTurn) bool {
	if turn.UsageLimitRecoveryID == "" {
		return true
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	lock := productConversationRegistryMutex(restartContinuePath(turn.UserID))
	lock.Lock()
	defer lock.Unlock()
	document, err := api.readRestartContinueRecords(ctx, turn.UserID)
	if err != nil {
		log.Printf("[USAGE_LIMIT_RECOVERY] session=%s turn=%s action=failed reason=admission_storage_failed", turn.SessionID, turn.ID)
		return false
	}
	record := document.Chats[turn.SessionID]
	return record.UsageLimit != nil && record.UsageLimit.Consumed && !record.UsageLimit.Canceled && usageLimitRecoveryID(record) == turn.UsageLimitRecoveryID && !api.isSessionMarkedStopped(turn.SessionID)
}

func usageLimitIncomingTurn(record restartContinueRecord, turn queuedConversationTurn) queuedConversationTurn {
	at := record.UsageLimit.ResetAt
	turn.StartedAt = nil
	turn.RetryAt = &at
	turn.Steering = false
	turn.DeliveryError = ""
	turn.UsageLimitRecoveryID = usageLimitRecoveryID(record)
	return turn
}

func usageIncomingRetryPending(record restartContinueRecord, turnID string) bool {
	return record.UsageLimit != nil && !record.UsageLimit.Consumed && slices.Contains(record.UsageLimit.IncomingTurnIDs, turnID)
}

func (api *StreamingAPI) usageIncomingRetryArmed(ctx context.Context, turn queuedConversationTurn) bool {
	lock := productConversationRegistryMutex(restartContinuePath(turn.UserID))
	lock.Lock()
	defer lock.Unlock()
	document, err := api.readRestartContinueRecords(ctx, turn.UserID)
	return err == nil && usageIncomingRetryPending(document.Chats[turn.SessionID], turn.ID)
}

// A projection of the existing durable queue, not a new timer or recovery policy.
// An empty queue explicitly means no automatic continuation is scheduled.
type usageLimitRecoveryStatus = apicontract.UsageLimitRecoveryStatus

func (api *StreamingAPI) usageLimitQueueStatus(ctx context.Context, userID, sessionID string, turns []queuedConversationTurn) usageLimitRecoveryStatus {
	return api.usageLimitQueueStatusWithFallbacks(ctx, userID, sessionID, turns, false, "")
}

func (api *StreamingAPI) usageLimitQueueStatusWithFallbacks(ctx context.Context, userID, sessionID string, turns []queuedConversationTurn, includeFallbacks bool, reason string) usageLimitRecoveryStatus {
	if includeFallbacks && reason == capacityFallbackReason {
		// A capacity card has no auto-resume to project: only the choices (#6125).
		status := usageLimitRecoveryStatus{State: "not_scheduled"}
		status.CanSwitch, status.FallbackAccounts = api.chatFallbackAccounts(ctx, userID, sessionID, reason)
		logCapacityHandoff(sessionID, userID, status.CanSwitch, status.FallbackAccounts)
		return status
	}
	status := usageLimitRecoveryStatus{State: "not_scheduled"}
	for _, turn := range turns {
		if turn.UserID != userID || turn.SessionID != sessionID || turn.UsageLimitRecoveryID == "" {
			continue
		}
		lock := productConversationRegistryMutex(restartContinuePath(userID))
		lock.Lock()
		document, err := api.readRestartContinueRecords(ctx, userID)
		lock.Unlock()
		if err != nil {
			return usageLimitRecoveryStatus{State: "unavailable"}
		}
		record := document.Chats[sessionID]
		if record.UsageLimit == nil || record.UsageLimit.Canceled || usageLimitRecoveryID(record) != turn.UsageLimitRecoveryID {
			continue
		}
		status.EventID, status.RetryAt = record.UsageLimit.EventID, &record.UsageLimit.ResetAt
		if turn.StartedAt != nil {
			status.State = "started"
			return status
		}
		if record.UsageLimit.Consumed || api.isSessionMarkedStopped(sessionID) || usageLimitResetReason(*record.UsageLimit, time.Now()) != "" {
			continue
		}
		status.State, status.MessageID = "scheduled", turn.ID
		status.CanCancel = websiteDeviceClaims(GetUserFromContext(ctx)) && api.eventStore != nil && api.eventStore.GetSessionOwner(sessionID) == userID
		status.CanSwitch, status.FallbackAccounts = api.usageLimitFallbackAccounts(ctx, userID, sessionID)
		return status
	}
	if includeFallbacks {
		status.CanSwitch, status.FallbackAccounts = api.usageLimitFallbackAccounts(ctx, userID, sessionID)
	}
	return status
}
