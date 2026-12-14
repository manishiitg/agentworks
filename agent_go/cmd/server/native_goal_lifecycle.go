package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	unifiedevents "github.com/manishiitg/mcpagent/events"
	"github.com/manishiitg/multi-llm-provider-go/llmerrors"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/codexcli"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/musecli"
)

type nativeGoalRestoreRecord struct {
	RecordOwner     string `json:"record_owner"`
	Recovered       bool   `json:"recovered,omitempty"`
	ID              string `json:"id"`
	NativeID        string `json:"native_id"`
	ObjectiveHash   string `json:"objective_hash"`
	Claimed         bool   `json:"claimed"`
	WakeExecutionID string `json:"wake_execution_id,omitempty"`
}
type nativeGoalRestoreContextKey struct{}

// The native RPC is the external boundary; all projection and restore decisions
// below operate on real accepted chat state, not model output or UI hints.
var controlNativeGoal = func(ctx context.Context, sessionID, action string) (*llmtypes.NativeGoalUpdate, error) {
	// A chat on Muse's `muse serve` answers for its own goal; every other goal chat is Codex.
	if update, ok, err := musecli.ControlMuseNativeGoal(ctx, sessionID, action); ok {
		return update, err
	}
	return codexcli.ControlCodexNativeGoal(ctx, sessionID, action)
}

func nativeGoalUpdateFromEvent(event *storeevents.Event) (*llmtypes.NativeGoalUpdate, bool) {
	if event == nil || event.Type != "native_goal_updated" || event.Data == nil {
		return nil, false
	}
	raw, err := json.Marshal(event.Data.Data)
	if err != nil {
		return nil, false
	}
	for i := 0; i < 3; i++ {
		var envelope struct {
			Update *llmtypes.NativeGoalUpdate `json:"update"`
			Data   json.RawMessage            `json:"data"`
		}
		if json.Unmarshal(raw, &envelope) != nil {
			return nil, false
		}
		if envelope.Update != nil {
			return envelope.Update, true
		}
		if len(envelope.Data) == 0 {
			return nil, false
		}
		raw = envelope.Data
	}
	return nil, false
}
func (api *StreamingAPI) latestNativeGoal(ctx context.Context, sessionID string) (*llmtypes.NativeGoalUpdate, error) {
	if api.eventStore == nil {
		return nil, nil
	}
	event, err := api.eventStore.LatestNativeGoal(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	update, _ := nativeGoalUpdateFromEvent(event)
	return update, nil
}
func (api *StreamingAPI) projectNativeGoal(sessionID string, update llmtypes.NativeGoalUpdate, reason string) error {
	if api.eventStore == nil {
		return fmt.Errorf("goal history unavailable")
	}
	update.Reason = reason
	event := storeevents.Event{ID: fmt.Sprintf("native-goal-control:%d", time.Now().UnixNano()), Type: "native_goal_updated", SessionID: sessionID, Timestamp: time.Now(), ExecutionKind: "main_agent", ExecutionID: "main:" + sessionID, ParentExecutionID: "session:" + sessionID, Data: unifiedevents.NewAgentEvent(&unifiedevents.NativeGoalEvent{Update: update})}
	if err := api.eventStore.AddEventChecked(sessionID, event); err != nil {
		log.Printf("[AGENT_GOAL] session=%s action=failed reason=projection_write_failed", sessionID)
		return err
	}
	status := "cleared"
	if update.Goal != nil {
		status = update.Goal.Status
	}
	log.Printf("[AGENT_GOAL] session=%s native=%s event=%s action=done received_status=%s reason=projection_saved source_reason=%s", sessionID, update.NativeSessionID, event.ID, status, reason)
	return nil
}

func isPersonGoalClearReason(reason string) bool {
	return reason == "person_clear" || reason == "person_clear_other_program"
}

// Stop/clear are durable intent: late native frames cannot revive a stopped
// goal. An explicitly admitted set/resume releases this guard before launch.
func (api *StreamingAPI) prepareNativeGoalEvent(sessionID string, event *storeevents.Event) {
	if event.Type != "native_goal_updated" || event.Data == nil {
		return
	}
	if (event.ParentExecutionID != "" && event.ParentExecutionID != "session:"+sessionID) || (event.ExecutionKind != "" && event.ExecutionKind != "main_agent") {
		return
	}

	update, ok := nativeGoalUpdateFromEvent(event)
	if !ok {
		return
	}
	if update.Reason == "person_stop" || isPersonGoalClearReason(update.Reason) || update.Reason == "intent_set" || update.Reason == "intent_resume" || update.Reason == "intent_message" {
		return
	}
	previous, err := api.latestNativeGoal(context.Background(), sessionID)
	if err != nil || previous == nil {
		return
	}
	if previous.Reason == "background_wake" && previous.Goal != nil && update.Goal != nil && previous.NativeSessionID == update.NativeSessionID && previous.Goal.Objective == update.Goal.Objective && (update.Goal.Status == "paused" || update.Goal.Status == "active") {
		goal := *update.Goal
		goal.Status = "paused"
		update.Goal = &goal
		update.Reason = "background_wake"
		event.Data = unifiedevents.NewAgentEvent(&unifiedevents.NativeGoalEvent{Update: *update})
		return
	}
	if previous.Reason != "person_stop" && !isPersonGoalClearReason(previous.Reason) {
		return
	}
	// Keep the confirmed counters when they still describe this exact goal.
	if previous.Goal != nil && update.Goal != nil && previous.NativeSessionID == update.NativeSessionID && previous.Goal.Objective == update.Goal.Objective {
		goal := *update.Goal
		goal.Status = previous.Goal.Status
		previous.Goal = &goal
	}
	log.Printf("[AGENT_GOAL] session=%s native=%s event=%s action=skipped reason=late_after_person_control", sessionID, update.NativeSessionID, event.ID)
	event.Data = unifiedevents.NewAgentEvent(&unifiedevents.NativeGoalEvent{Update: *previous})
}

func (api *StreamingAPI) cancelNativeGoalRestore(sessionID, reason string) {
	if api.eventStore == nil {
		return
	}
	owner := api.nativeGoalRecordOwner(sessionID)
	if owner == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	lock := productConversationRegistryMutex(restartContinuePath(owner))
	lock.Lock()
	defer lock.Unlock()
	document, err := api.readRestartContinueRecords(ctx, owner)
	if err != nil {
		log.Printf("[AGENT_GOAL] session=%s action=failed reason=restore_cancel_read", sessionID)
		return
	}
	record := document.Chats[sessionID]
	if record.NativeGoalRestore == nil {
		return
	}
	record.NativeGoalRestore = nil
	document.Chats[sessionID] = record
	if err = api.writeRestartContinueRecords(ctx, owner, document); err != nil {
		log.Printf("[AGENT_GOAL] session=%s action=failed reason=restore_cancel_write", sessionID)
		return
	}
	log.Printf("[AGENT_GOAL] session=%s action=skipped reason=%s", sessionID, reason)
}
func (api *StreamingAPI) pauseNativeGoalForStop(sessionID string) {
	api.cancelNativeGoalRestore(sessionID, "person_stop")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	previous, err := api.latestNativeGoal(ctx, sessionID)
	if err == nil && previous != nil && previous.Goal != nil && turnGoalProvider(previous.Provider) {
		// agy, Claude Code and Cursor have no pause: Stop ends the goal turn and the goal waits for Start again.
		api.stopAgyGoal(sessionID, previous)
		return
	}
	if err != nil || previous == nil || previous.Goal == nil || previous.Provider != "codex-cli" {
		return
	}
	update, err := controlNativeGoal(ctx, sessionID, "pause")
	if err != nil {
		// Stop still cancels the owning turn/process below. Retain pause intent
		// across restart; the next ordinary turn enforces it before any model work.
		update = previous
		if update.Goal.Status == "active" {
			goal := *update.Goal
			goal.Status = "paused"
			update.Goal = &goal
		}
		log.Printf("[AGENT_GOAL] session=%s native=%s action=paused status=%s reason=stop_pending_native_reconnect", sessionID, update.NativeSessionID, update.Goal.Status)
	}
	_ = api.projectNativeGoal(sessionID, *update, "person_stop")
}
func nativeGoalObjectiveHash(objective string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(objective)))
}

// A wake first pauses the current goal, before waiting for the full-turn lane.
// Its one restore receipt contains identities/hash, never another prompt copy.
func (api *StreamingAPI) nativeGoalRecordOwner(sessionID string) string {
	api.lastQueryMu.RLock()
	poster := api.lastQueryRequests[sessionID].userID
	api.lastQueryMu.RUnlock()
	if poster != "" {
		return poster
	}
	if api.eventStore != nil {
		return api.eventStore.GetSessionOwner(sessionID)
	}
	return ""
}

func (api *StreamingAPI) pauseNativeGoalForWake(sessionID string) *nativeGoalRestoreRecord {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	previous, err := api.latestNativeGoal(ctx, sessionID)
	if err != nil {
		log.Printf("[AGENT_GOAL] session=%s action=failed reason=wake_goal_read", sessionID)
		return nil // bookkeeping never rejects delivery of the wake
	}
	if previous == nil || previous.Provider != "codex-cli" || previous.Goal == nil {
		return nil
	}
	if previous.Goal.Status == "paused" && previous.Reason == "background_wake" {
		receipt := api.pendingNativeGoalRestore(ctx, sessionID)
		if receipt != nil && receipt.NativeID == previous.NativeSessionID && receipt.ObjectiveHash == nativeGoalObjectiveHash(previous.Goal.Objective) {
			return receipt
		}
	}
	if previous.Goal.Status != "active" {
		return nil
	}
	// A saved goal is not evidence of a live process. After restart/crash or
	// a program switch, preserve its row as paused and deliver the wake normally.
	_, err = controlNativeGoal(ctx, sessionID, "show")
	if err != nil {
		api.projectUnavailableGoalForWake(sessionID, previous, err)
		return nil
	}
	owner := api.nativeGoalRecordOwner(sessionID)
	if owner == "" {
		return nil
	}
	lock := productConversationRegistryMutex(restartContinuePath(owner))
	lock.Lock()
	document, err := api.readRestartContinueRecords(ctx, owner)
	record, known := document.Chats[sessionID]
	if err != nil || !known || api.isSessionMarkedStopped(sessionID) {
		lock.Unlock()
		log.Printf("[AGENT_GOAL] session=%s action=skipped reason=wake_restore_record_unavailable", sessionID)
		return nil // do not pause a live goal unless its restore can be recorded
	}
	receipt := &nativeGoalRestoreRecord{RecordOwner: owner, ID: fmt.Sprintf("goal-wake:%d", time.Now().UnixNano()), NativeID: previous.NativeSessionID, ObjectiveHash: nativeGoalObjectiveHash(previous.Goal.Objective)}
	record.NativeGoalRestore = receipt
	document.Chats[sessionID] = record
	err = api.writeRestartContinueRecords(ctx, owner, document)
	lock.Unlock()
	if err != nil {
		log.Printf("[AGENT_GOAL] session=%s action=failed reason=restore_arm_write", sessionID)
		return nil
	}
	log.Printf("[AGENT_GOAL] session=%s native=%s restore=%s action=started reason=background_wake_pause", sessionID, receipt.NativeID, receipt.ID)
	update, err := controlNativeGoal(ctx, sessionID, "wake_pause")
	if err != nil {
		api.cancelNativeGoalRestore(sessionID, "wake_pause_failed")
		api.projectUnavailableGoalForWake(sessionID, previous, err)
		return nil
	}
	if err = api.projectNativeGoal(sessionID, *update, "background_wake"); err != nil {
		return receipt
	}
	current, currentErr := api.latestNativeGoal(ctx, sessionID)
	if update.Goal == nil || update.Goal.Status != "paused" || update.NativeSessionID != previous.NativeSessionID || update.Goal.Objective != previous.Goal.Objective || currentErr != nil || current == nil || current.Reason != "background_wake" || api.isSessionMarkedStopped(sessionID) {
		api.cancelNativeGoalRestore(sessionID, "wake_pause_superseded")
		return nil
	}
	log.Printf("[AGENT_GOAL] session=%s native=%s restore=%s action=paused status=paused reason=background_wake", sessionID, receipt.NativeID, receipt.ID)
	return receipt
}
func (api *StreamingAPI) projectUnavailableGoalForWake(sessionID string, previous *llmtypes.NativeGoalUpdate, err error) {
	reason := "native_pause_failed"
	var unavailable *llmtypes.NativeGoalUnavailableError
	if errors.As(err, &unavailable) {
		reason = "no_live_process"
	}
	goal := *previous.Goal
	goal.Status = "paused"
	update := *previous
	update.Goal = &goal
	_ = api.projectNativeGoal(sessionID, update, reason)
	log.Printf("[AGENT_GOAL] session=%s native=%s action=paused status=paused reason=%s wake=continue", sessionID, update.NativeSessionID, reason)
}
func (api *StreamingAPI) nativeGoalRestoreCurrent(ctx context.Context, sessionID, receiptID string) bool {
	if api.eventStore == nil || api.isSessionMarkedStopped(sessionID) {
		return false
	}
	owner := api.nativeGoalRecordOwner(sessionID)
	if owner == "" {
		return false
	}
	lock := productConversationRegistryMutex(restartContinuePath(owner))
	lock.Lock()
	defer lock.Unlock()
	document, err := api.readRestartContinueRecords(ctx, owner)
	if err != nil {
		return false
	}
	receipt := document.Chats[sessionID].NativeGoalRestore
	return receipt != nil && receipt.Claimed && receipt.ID == receiptID
}
func (api *StreamingAPI) restoreNativeGoalAfterWake(sessionID string, receipt *nativeGoalRestoreRecord, turnErr error) {
	if receipt == nil {
		return
	}
	if turnErr != nil {
		api.markNativeGoalWakeFailed(sessionID, receipt)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	owner := receipt.RecordOwner
	lock := productConversationRegistryMutex(restartContinuePath(owner))
	lock.Lock()
	document, err := api.readRestartContinueRecords(ctx, owner)
	record := document.Chats[sessionID]
	current := record.NativeGoalRestore
	update, readErr := api.latestNativeGoal(ctx, sessionID)
	allowed := err == nil && readErr == nil && current != nil && current.ID == receipt.ID && current.WakeExecutionID != "" && current.WakeExecutionID == receipt.WakeExecutionID && !current.Claimed && !api.isSessionMarkedStopped(sessionID) && update != nil && update.Goal != nil && update.Goal.Status == "paused" && update.Reason == "background_wake" && update.NativeSessionID == receipt.NativeID && nativeGoalObjectiveHash(update.Goal.Objective) == receipt.ObjectiveHash
	if !allowed {
		lock.Unlock()
		log.Printf("[AGENT_GOAL] session=%s restore=%s action=skipped reason=restore_superseded", sessionID, receipt.ID)
		return
	}
	current.Claimed = true
	record.NativeGoalRestore = current
	document.Chats[sessionID] = record
	err = api.writeRestartContinueRecords(ctx, owner, document)
	lock.Unlock()
	if err != nil {
		log.Printf("[AGENT_GOAL] session=%s restore=%s action=failed reason=restore_claim_write", sessionID, receipt.ID)
		return
	}
	// This starts exactly one native resume through normal project/account
	// admission and the existing lane. Native Codex owns any later turns.
	req := record.Request
	req.Query = "Resume the current native goal after the background wake."
	req.Message = ""
	req.TriggeredBy = "native_goal_restore"
	req.IsAutoNotification = true
	req.DisableLiveInputDelivery = true
	reqMap, err := queryRequestToMap(req)
	if err != nil {
		return
	}
	attachTrustedResumeTarget(reqMap, req)
	turn := queuedConversationTurn{ID: receipt.ID, UserID: owner, SessionID: sessionID, Request: req, Principal: record.Principal}
	resumeCtx, err := api.queuedConversationTurnContext(turn, reqMap)
	if err != nil {
		log.Printf("[AGENT_GOAL] session=%s action=failed reason=restore_principal", sessionID)
		return
	}
	resumeCtx = context.WithValue(resumeCtx, nativeGoalRestoreContextKey{}, receipt.ID)
	resumeCtx = llmtypes.WithNativeGoalCommand(resumeCtx, llmtypes.NativeGoalCommand{SessionID: sessionID, Action: "resume", Objective: update.Goal.Objective})
	log.Printf("[AGENT_GOAL] session=%s native=%s restore=%s action=started status=paused reason=wake_restore", sessionID, receipt.NativeID, receipt.ID)
	if api.internalNativeGoalResume != nil {
		err = api.internalNativeGoalResume(resumeCtx, reqMap, sessionID, owner)
	} else {
		_, err = api.startSessionInternalWithResult(resumeCtx, reqMap, sessionID, owner, nil)
	}
	if err != nil {
		if llmerrors.KindOf(err) == llmerrors.KindQuotaExhausted {
			api.markNativeGoalRestoreUsageLimited(sessionID)
		}
		log.Printf("[AGENT_GOAL] session=%s restore=%s action=failed reason=restore_turn_failed", sessionID, receipt.ID)
	} else {
		log.Printf("[AGENT_GOAL] session=%s restore=%s action=done reason=restore_turn_finished", sessionID, receipt.ID)
	}
}

func (api *StreamingAPI) markNativeGoalWakeStarted(sessionID string, receipt *nativeGoalRestoreRecord, executionID string) bool {
	if receipt == nil || api.eventStore == nil {
		return false
	}
	owner := receipt.RecordOwner
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	lock := productConversationRegistryMutex(restartContinuePath(owner))
	lock.Lock()
	defer lock.Unlock()
	document, err := api.readRestartContinueRecords(ctx, owner)
	if err != nil {
		return false
	}
	record := document.Chats[sessionID]
	current := record.NativeGoalRestore
	if current == nil || current.ID != receipt.ID || current.Claimed || api.isSessionMarkedStopped(sessionID) {
		return false
	}
	current.WakeExecutionID = executionID
	current.Recovered = false
	record.NativeGoalRestore = current
	document.Chats[sessionID] = record
	if err = api.writeRestartContinueRecords(ctx, owner, document); err != nil {
		log.Printf("[AGENT_GOAL] session=%s action=failed reason=wake_identity_write", sessionID)
		return false
	}
	receipt.WakeExecutionID = executionID
	return true
}

// Recovered wake turns also restore through their own accepted completion.
// An older parent/child completion cannot claim a newly armed wake receipt.
//
// The event-added callback runs on the goroutine that appended the event, and
// some of those callers hold the restart-continue registry lock (for example
// prepareRestartContinues -> emitInterruptedTurnEnd at startup). This observer
// takes the same lock, so it must never run inline: doing so deadlocked the
// backend at startup whenever an interrupted turn was being recovered.
func (api *StreamingAPI) observeNativeGoalWakeCompletion(sessionID string, event storeevents.Event) {
	if event.Type != "unified_completion" || event.Data == nil || (event.ParentExecutionID != "" && event.ParentExecutionID != "session:"+sessionID) || (event.ExecutionKind != "" && event.ExecutionKind != "main_agent") {
		return
	}
	go api.observeNativeGoalWakeCompletionAsync(sessionID, event)
}

func (api *StreamingAPI) observeNativeGoalWakeCompletionAsync(sessionID string, event storeevents.Event) {
	owner := api.nativeGoalRecordOwner(sessionID)
	if owner == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	lock := productConversationRegistryMutex(restartContinuePath(owner))
	lock.Lock()
	document, err := api.readRestartContinueRecords(ctx, owner)
	lock.Unlock()
	if err != nil {
		return
	}
	record := document.Chats[sessionID]
	receipt := record.NativeGoalRestore
	if receipt == nil || !receipt.Recovered || receipt.Claimed || receipt.WakeExecutionID == "" || receipt.WakeExecutionID != record.QueryID || event.Timestamp.Before(record.SavedAt) {
		return
	}
	var payload struct {
		Status   string `json:"status"`
		Metadata struct {
			Source string `json:"source"`
		} `json:"metadata"`
	}
	raw, _ := json.Marshal(event.Data.Data)
	if json.Unmarshal(raw, &payload) != nil {
		return
	}
	owned := event.ExecutionID == record.QueryID
	if !owned && payload.Metadata.Source == "mcpagent_session" {
		api.retainedMainTurnsMu.Lock()
		expected, tracked := api.retainedMainTurnCanonicalIDs[api.retainedMainTurnExecutionIDs[sessionID]]
		api.retainedMainTurnsMu.Unlock()
		owned = tracked && expected.matchesCompletion(event)
	}
	if !owned {
		return
	}
	if payload.Status != "completed" {
		api.markNativeGoalWakeFailed(sessionID, receipt)
		return
	}
	go api.restoreNativeGoalAfterWake(sessionID, receipt, nil)
}

func (api *StreamingAPI) pendingNativeGoalRestore(ctx context.Context, sessionID string) *nativeGoalRestoreRecord {
	if api.eventStore == nil || api.isSessionMarkedStopped(sessionID) {
		return nil
	}
	owner := api.nativeGoalRecordOwner(sessionID)
	if owner == "" {
		return nil
	}
	lock := productConversationRegistryMutex(restartContinuePath(owner))
	lock.Lock()
	defer lock.Unlock()
	document, err := api.readRestartContinueRecords(ctx, owner)
	if err != nil {
		return nil
	}
	receipt := document.Chats[sessionID].NativeGoalRestore
	if receipt == nil || receipt.Claimed {
		return nil
	}
	return receipt
}
func (api *StreamingAPI) markNativeGoalWakeFailed(sessionID string, receipt *nativeGoalRestoreRecord) {
	if api.eventStore == nil || receipt == nil {
		return
	}
	owner := receipt.RecordOwner
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	lock := productConversationRegistryMutex(restartContinuePath(owner))
	lock.Lock()
	defer lock.Unlock()
	document, err := api.readRestartContinueRecords(ctx, owner)
	if err != nil {
		return
	}
	record := document.Chats[sessionID]
	current := record.NativeGoalRestore
	if current == nil || current.ID != receipt.ID || current.Claimed || current.WakeExecutionID != receipt.WakeExecutionID {
		return
	}
	current.WakeExecutionID = ""
	current.Recovered = false
	record.NativeGoalRestore = current
	document.Chats[sessionID] = record
	if err = api.writeRestartContinueRecords(ctx, owner, document); err != nil {
		log.Printf("[AGENT_GOAL] session=%s action=failed reason=wake_failure_write", sessionID)
		return
	}
	log.Printf("[AGENT_GOAL] session=%s restore=%s action=failed status=paused reason=wake_failed_receipt_retained", sessionID, receipt.ID)
}

// Called only for a typed quota result or after the owned canonical failure
// armed normal usage recovery. A consumed restore can then resume at reset.
func (api *StreamingAPI) markNativeGoalRestoreUsageLimited(sessionID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	owner := api.nativeGoalRecordOwner(sessionID)
	lock := productConversationRegistryMutex(restartContinuePath(owner))
	lock.Lock()
	document, err := api.readRestartContinueRecords(ctx, owner)
	lock.Unlock()
	receipt := document.Chats[sessionID].NativeGoalRestore
	if err != nil || receipt == nil || !receipt.Claimed || api.isSessionMarkedStopped(sessionID) {
		return
	}
	update, err := api.latestNativeGoal(ctx, sessionID)
	if err != nil || update == nil || update.Goal == nil || update.Goal.Status != "paused" || update.Reason == "person_stop" || update.Reason == "person_clear" || update.NativeSessionID != receipt.NativeID || nativeGoalObjectiveHash(update.Goal.Objective) != receipt.ObjectiveHash {
		return
	}
	goal := *update.Goal
	goal.Status = "usage_limited"
	update.Goal = &goal
	_ = api.projectNativeGoal(sessionID, *update, "restore_usage_limited")
	log.Printf("[AGENT_GOAL] session=%s native=%s restore=%s action=paused status=usage_limited reason=restore_quota_exhausted", sessionID, update.NativeSessionID, receipt.ID)
}
