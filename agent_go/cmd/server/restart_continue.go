package server

import (
	"context"
	"encoding/json"
	"errors"

	"fmt"
	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	mcpagent "github.com/manishiitg/mcpagent/agent"
	unifiedevents "github.com/manishiitg/mcpagent/events"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const restartContinueMessage = "[App restarted] Continue where you left off. The app restarted during your last turn. A command or action you started may have finished, may still be running, or may have been killed. Before repeating anything that changes state (such as a deploy, migration, push, or message), check whether it already took effect or is still running. If you cannot tell, say so instead of repeating it. Any background work killed by the restart will not report back on its own; check its state and resume only the work still needed."

const restartContinueLimit = 3
const restartContinueWindow = 5 * time.Minute

// The last admitted chat's runtime selectors, not its original prompt or a live
// agent pointer. Restart recovery must re-enter normal query admission.
type restartContinueRecord struct {
	NativeGoalRestore *nativeGoalRestoreRecord    `json:"native_goal_restore,omitempty"`
	UsageLimit        *usageLimitRecoveryRecord   `json:"usage_limit,omitempty"`
	SessionID         string                      `json:"session_id"`
	QueryID           string                      `json:"query_id"`
	Request           QueryRequest                `json:"request"`
	Principal         queuedConversationPrincipal `json:"principal"`
	FollowUps         int                         `json:"follow_ups"`
	RecoveredQueryID  string                      `json:"recovered_query_id,omitempty"`
	RestartContinues  []time.Time                 `json:"restart_continues,omitempty"`
	// The chat's last turn was itself a restart continuation, with no person or agent input since (#3801).
	LastTurnRestartWake bool      `json:"last_turn_restart_wake,omitempty"`
	SavedAt             time.Time `json:"saved_at"`
}

type restartContinueDocument struct {
	Chats map[string]restartContinueRecord `json:"chats"`
}

func restartContinuePath(userID string) string {
	return filepath.ToSlash(filepath.Join(chatHistoryRoot(userID), "restart-continue.json"))
}

func restartContinueRequest(ctx context.Context, request QueryRequest) QueryRequest {
	request = sanitizedQueuedConversationRequest(ctx, request)
	// Do not retain the person's prompt, attachments, invocation parameters, or
	// delivery identities for replay. The saved request is only a continuation.
	request.Query, request.Message = restartContinueMessage, ""
	request.PendingAttachments = nil
	request.RequestedSkillID = ""
	request.requestedSkillName = ""
	request.ExecutionOptions = nil
	request.AgentMessageInbox = ""
	request.IsAutoNotification = true
	request.TriggeredBy = "restart_continue"
	request.DisableLiveInputDelivery = true
	request.DeliveryMode = "queue"
	request.RestartCodingCLI = false
	return request
}

func (api *StreamingAPI) readRestartContinueRecords(ctx context.Context, userID string) (restartContinueDocument, error) {
	read := readFileFromWorkspace
	if api.internalTurnQueueRead != nil {
		read = api.internalTurnQueueRead
	}
	raw, exists, err := read(ctx, restartContinuePath(userID))
	document := restartContinueDocument{Chats: map[string]restartContinueRecord{}}
	if err != nil || !exists {
		return document, err
	}
	if err := json.Unmarshal([]byte(raw), &document); err != nil {
		return document, fmt.Errorf("decode restart continuation: %w", err)
	}
	if document.Chats == nil {
		document.Chats = map[string]restartContinueRecord{}
	}
	return document, nil
}

func (api *StreamingAPI) saveRestartContinueRequest(ctx context.Context, userID, sessionID, queryID string, req QueryRequest) error {
	if api == nil || api.eventStore == nil || strings.TrimSpace(userID) == "" || sessionID == "" || req.ParentSessionID != "" {
		return nil
	}
	// Child executions and Python/workflow runs do not become chat continuations.
	if !shouldSerializeInteractiveQueryInput(req) {
		return nil
	}
	storageCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	lock := productConversationRegistryMutex(restartContinuePath(userID))
	lock.Lock()
	defer lock.Unlock()
	document, err := api.readRestartContinueRecords(storageCtx, userID)
	if err != nil {
		return err
	}
	principal := queuedPrincipalFromContext(ctx)
	if GetUserFromContext(ctx) == nil {
		principal = document.Chats[sessionID].Principal
	}
	// Continue in the same admitted caller scope, but never re-present the
	// original incoming message or its Ask/submission correlation as new input.
	principal.DeliveredMessage = nil
	principal.Attachments = nil
	principal.CrewAskInput = nil
	principal.FeedbackOperationID = ""
	previous := document.Chats[sessionID]
	if previous.NativeGoalRestore != nil && !previous.NativeGoalRestore.Claimed && (req.TriggeredBy == "restart_continue" || req.TriggeredBy == usageLimitContinueTrigger) {
		previous.NativeGoalRestore.WakeExecutionID = queryID
		previous.NativeGoalRestore.Recovered = true
	}

	api.usageLimitInputs.Store(sessionID, usageLimitInput{QueryID: queryID, Query: firstNonEmptyTrimmed(req.Query, req.Message), Attachments: req.PendingAttachments})
	document.Chats[sessionID] = restartContinueRecord{NativeGoalRestore: previous.NativeGoalRestore, RestartContinues: previous.RestartContinues, SessionID: sessionID, QueryID: queryID, Request: restartContinueRequest(ctx, req), Principal: principal, SavedAt: time.Now().UTC(), FollowUps: backgroundFollowUps.value(sessionID), LastTurnRestartWake: req.IsAutoNotification && req.TriggeredBy == "restart_continue"}
	raw, err := json.Marshal(document)
	if err != nil {
		return err
	}
	write := writeRawFileToWorkspace
	if api.internalTurnQueueWrite != nil {
		write = api.internalTurnQueueWrite
	}
	return write(storageCtx, restartContinuePath(userID), string(raw))
}

// noteAutomaticFollowUpStarted shares the same counter as Codex/Claude and
// checkpoints it with the last admitted chat config for the next restart.
func (api *StreamingAPI) noteAutomaticFollowUpStarted(sessionID string) {
	backgroundFollowUps.started(sessionID)
	api.lastQueryMu.RLock()
	req, ok := api.lastQueryRequests[sessionID]
	api.lastQueryMu.RUnlock()
	if !ok || req.userID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	lock := productConversationRegistryMutex(restartContinuePath(req.userID))
	lock.Lock()
	defer lock.Unlock()
	document, err := api.readRestartContinueRecords(ctx, req.userID)
	if err != nil {
		log.Printf("[RESTART_CONTINUE] session=%s action=skip reason=count_read_failed", sessionID)
		return
	}
	record, ok := document.Chats[sessionID]
	if !ok {
		return
	}
	record.FollowUps = backgroundFollowUps.value(sessionID)
	document.Chats[sessionID] = record
	if err := api.writeRestartContinueRecords(ctx, req.userID, document); err != nil {
		log.Printf("[RESTART_CONTINUE] session=%s action=skip reason=count_write_failed", sessionID)
	}
}

func (c *backgroundFollowUpChain) value(sessionID string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.count[sessionID]
}

func (c *backgroundFollowUpChain) restore(sessionID string, count int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.count[sessionID] = count
}

func (api *StreamingAPI) writeRestartContinueRecords(ctx context.Context, userID string, document restartContinueDocument) error {
	raw, err := json.Marshal(document)
	if err != nil {
		return err
	}
	write := writeRawFileToWorkspace
	if api.internalTurnQueueWrite != nil {
		write = api.internalTurnQueueWrite
	}
	return write(ctx, restartContinuePath(userID), string(raw))
}

// Keep a separate rolling budget: native background wakes must not spend it,
// and a process restart or person message must not reset it.
func recentRestartContinues(attempts []time.Time, now time.Time) []time.Time {
	recent := make([]time.Time, 0, restartContinueLimit)
	for _, at := range attempts {
		if at.After(now.Add(-restartContinueWindow)) {
			recent = append(recent, at)
		}
	}
	return recent
}

func waitingPersonTurn(turns []queuedConversationTurn, sessionID string) bool {
	for _, turn := range turns {
		if turn.SessionID == sessionID && turn.StartedAt == nil && turn.DeliveryError == "" && personQueuedRequest(turn) {
			return true
		}
	}
	return false
}

// Called while the owner's queue document is locked, before any startup kick.
// Never reset StartedAt and replay an original request that may have acted.
func (api *StreamingAPI) prepareRestartContinues(ctx context.Context, userID string, turns []queuedConversationTurn) ([]queuedConversationTurn, error) {
	lock := productConversationRegistryMutex(restartContinuePath(userID))
	lock.Lock()
	defer lock.Unlock()
	document, err := api.readRestartContinueRecords(ctx, userID)
	if err != nil {
		return nil, err
	}
	kept := make([]queuedConversationTurn, 0, len(turns))
	for _, turn := range turns {
		if record := document.Chats[turn.SessionID]; usageIncomingRetryPending(record, turn.ID) {
			kept = append(kept, usageLimitIncomingTurn(record, turn))
			continue
		}
		if turn.StartedAt == nil && turn.Request.TriggeredBy == "restart_continue" && turn.DeliveryError != "" {
			// A continuation that failed (usually: the app shut down again while it ran) is
			// never dispatched again, so it must not stand in for a fresh one.
			log.Printf("[RESTART_CONTINUE] session=%s turn=%s action=drop reason=failed_continue_replaced", turn.SessionID, turn.ID)
			continue
		}
		if turn.StartedAt == nil && turn.Request.TriggeredBy == "restart_continue" && api.hasRecoveredQuestion(turn.SessionID) {
			log.Printf("[RESTART_CONTINUE] session=%s turn=%s action=drop reason=waiting_for_person", turn.SessionID, turn.ID)
			continue
		}
		if turn.StartedAt == nil {
			kept = append(kept, turn)
			continue
		}
		// First rollout can recover config from an already-admitted queue row.
		if _, ok := document.Chats[turn.SessionID]; !ok {
			principal := turn.Principal
			principal.DeliveredMessage, principal.CrewAskInput = nil, nil
			principal.FeedbackOperationID = ""
			document.Chats[turn.SessionID] = restartContinueRecord{SessionID: turn.SessionID, QueryID: turn.ID, Request: restartContinueRequest(ctx, turn.Request), Principal: principal}
		}
		log.Printf("[RESTART_CONTINUE] session=%s turn=%s action=skip reason=started_original_not_replayed", turn.SessionID, turn.ID)
	}
	kept = api.prepareUsageLimitContinues(&document, userID, kept)
	var backgroundWakes []restartBackgroundWake
	taskChecked, taskQueued, taskSkipped := 0, 0, 0
	quietSkips := map[string]int{}
	liveByProfile := map[string]map[string]bool{}
	for sessionID, record := range document.Chats {
		if restartChatClosed(ctx, userID, sessionID, record, liveByProfile) {
			// A closed tab, or a tab's earlier chat after New chat, is never woken: nobody can see its reply, and
			// an open request it still held would wake it again on every restart.
			delete(document.Chats, sessionID)
			log.Printf("[RESTART_CONTINUE] session=%s turn=%s action=drop reason=chat_closed", sessionID, record.QueryID)
			continue
		}
		backgroundFollowUps.restore(sessionID, record.FollowUps)
		reason := ""
		switch {
		case api.hasRecoveredQuestion(sessionID):
			// The old execution is gone, but the independent question still waits.
			if api.eventStore != nil && api.eventStore.PersistedTurnOpen(sessionID) && !api.sessionTurnRunning(sessionID) {
				api.emitInterruptedTurnEnd(sessionID, "app_restart")
			}
			reason = "waiting_for_person"
		case api.eventStore == nil || (!api.eventStore.PersistedTurnOpen(sessionID) && !api.storedRestartInterruption(sessionID)):
			reason = "turn_not_open"
		case api.isSessionMarkedStopped(sessionID):
			reason = "stopped_by_person"
		case api.sessionTurnRunning(sessionID):
			reason = "runtime_still_running"
		case record.QueryID == "" || record.RecoveredQueryID == record.QueryID:
			reason = "already_considered"
		}
		if reason == "turn_not_open" {
			// Between turns: no turn to continue, but background work that died with the app needs one wake.
			if wake, handled := api.planRestartBackgroundKilledWake(sessionID, record, kept, time.Now()); handled {
				if len(wake.labels) > 0 {
					backgroundWakes = append(backgroundWakes, wake)
				}
				continue
			}
		}
		if reason == "turn_not_open" {
			// Between turns with an active Codex goal: the goal died with the app and resumes with one continuation.
			if resume, handled := api.planRestartGoalResume(ctx, sessionID, record, kept, time.Now()); handled {
				if resume {
					now := time.Now().UTC()
					record.RestartContinues = append(recentRestartContinues(record.RestartContinues, now), now)
					record.Request.Query = restartContinueMessage
					record.FollowUps++
					backgroundFollowUps.restore(sessionID, record.FollowUps)
					kept = append(kept, queuedConversationTurn{ID: "restart-idle:" + record.QueryID, UserID: userID, SessionID: sessionID, Request: record.Request, Principal: record.Principal, CreatedAt: now})
					document.Chats[sessionID] = record
					log.Printf("[RESTART_CONTINUE] session=%s turn=%s action=queued reason=goal_active_between_turns", sessionID, record.QueryID)
				}
				continue
			}
		}
		if reason == "turn_not_open" {
			if message, handled := api.planRestartResume(sessionID, record, kept, time.Now()); handled {
				if message != "" {
					now := time.Now().UTC()
					record.RestartContinues = append(recentRestartContinues(record.RestartContinues, now), now)
					record.Request.Query = message
					record.FollowUps++
					backgroundFollowUps.restore(sessionID, record.FollowUps)
					kept = append(kept, queuedConversationTurn{ID: "restart-idle:" + record.QueryID, UserID: userID, SessionID: sessionID, Request: record.Request, Principal: record.Principal, CreatedAt: now})
					document.Chats[sessionID] = record
					log.Printf("[AGENT_CONTINUE] session=%s action=queued reason=plan_open source=restart", sessionID)
				}
				continue
			}
		}
		if reason == "turn_not_open" {
			taskChecked++
			if message, handled := api.taskRestartResume(userID, sessionID, record, kept, time.Now()); handled {
				if message == "" {
					taskSkipped++
				} else {
					taskQueued++
					now := time.Now().UTC()
					record.RestartContinues = append(recentRestartContinues(record.RestartContinues, now), now)
					record.Request.Query = message
					backgroundFollowUps.restore(sessionID, record.FollowUps)
					kept = append(kept, queuedConversationTurn{ID: "restart-idle:" + record.QueryID, UserID: userID, SessionID: sessionID, Request: record.Request, Principal: record.Principal, CreatedAt: now})
					document.Chats[sessionID] = record
					log.Printf("[AGENT_CONTINUE] reason=restart_resume session=%s outcome=queued", sessionID)
				}
				continue
			}
		}
		if reason != "" {
			if restartSkipCountedOnly(reason) {
				quietSkips[reason]++
			} else {
				log.Printf("[RESTART_CONTINUE] session=%s turn=%s action=skip reason=%s", sessionID, record.QueryID, reason)
			}
			continue
		}
		// Record the old turn's interruption, never a successful completion or Stop.
		api.emitInterruptedTurnEnd(sessionID, "app_restart")
		record.RecoveredQueryID = record.QueryID
		if waitingPersonTurn(kept, sessionID) {
			reason = "person_message_queued"
		} else if len(recentRestartContinues(record.RestartContinues, time.Now())) >= restartContinueLimit {
			reason = "restart_loop_limit"
		}
		for _, turn := range kept {
			if turn.SessionID == sessionID && turn.Request.TriggeredBy == "restart_continue" {
				reason = "continue_already_queued"
			}
		}
		if reason == "" {
			api.reopenGoalPausedByRestart(ctx, sessionID)
			now := time.Now().UTC()
			record.RestartContinues = append(recentRestartContinues(record.RestartContinues, now), now)
			// Refresh the synthetic prompt even for records saved by an older build.
			record.Request.Query = restartContinueMessage
			backgroundFollowUps.restore(sessionID, record.FollowUps)
			kept = append(kept, queuedConversationTurn{ID: "restart:" + record.QueryID, UserID: userID, SessionID: sessionID, Request: record.Request, Principal: record.Principal, CreatedAt: time.Now().UTC()})
			log.Printf("[RESTART_CONTINUE] session=%s turn=%s action=queued reason=interrupted_by_restart", sessionID, record.QueryID)
		} else {
			if reason == "restart_loop_limit" {
				api.eventStore.AddEvent(sessionID, storeevents.Event{
					ID: "restart-limit:" + record.QueryID, Type: "restart_continue_notice",
					Timestamp: time.Now(), SessionID: sessionID,
					Data: unifiedevents.NewAgentEvent(&unifiedevents.GenericEventData{
						BaseEventData: unifiedevents.BaseEventData{Timestamp: time.Now()},
						Data:          map[string]interface{}{"message": "The app restarted several times; send a message to continue."},
					}),
				})
			}
			log.Printf("[RESTART_CONTINUE] session=%s turn=%s action=skip reason=%s", sessionID, record.QueryID, reason)
		}
		document.Chats[sessionID] = record
	}
	log.Print(restartSkipSummaryLine(quietSkips))
	// One line per startup, even when nothing was found, so a silent scan can be told from a scan that never ran.
	log.Printf("[AGENT_CONTINUE] reason=restart_resume summary=true checked=%d queued=%d skipped=%d", taskChecked, taskQueued, taskSkipped)
	kept = queueRestartBackgroundKilledWakes(userID, backgroundWakes, &document, kept, time.Now())
	if err := api.writeRestartContinueRecords(ctx, userID, document); err != nil {
		return nil, err
	}
	return kept, nil
}

// Only our own restart settlement may precede an unstarted continuation.
// A later Stop, failure or completed person turn supersedes that note.
func (api *StreamingAPI) restartContinueSuperseded(sessionID string) bool {
	if api.isSessionMarkedStopped(sessionID) {
		return true
	}
	if api.eventStore == nil {
		return false
	}
	superseded := false
	api.eventStore.VisitLastEventsNoHydrate(sessionID, 300, func(row storeevents.Event) bool {
		switch row.Type {
		case "unified_completion":
			if row.Data != nil {
				// Journal replay restores typed payloads as GenericEventData.
				var payload struct {
					Metadata map[string]interface{} `json:"metadata"`
				}
				raw, err := json.Marshal(row.Data.Data)
				if err == nil && json.Unmarshal(raw, &payload) == nil {
					superseded = payload.Metadata["source"] != "app_restart"
					return false
				}
			}
			superseded = true
			return false
		case "conversation_error", "agent_error", "context_cancelled", "conversation_end":
			superseded = true
			return false
		}
		return true
	})
	return superseded
}

func (api *StreamingAPI) pruneRestartContinues(turns []queuedConversationTurn) ([]queuedConversationTurn, bool) {
	kept := make([]queuedConversationTurn, 0, len(turns))
	for _, turn := range turns {
		if turn.StartedAt == nil && turn.Request.TriggeredBy == "restart_continue" {
			// A background wake or idle resume goes to a chat whose newest event is a normal turn end, so that end never supersedes it.
			superseded := api.restartContinueSuperseded(turn.SessionID)
			if strings.HasPrefix(turn.ID, "restart-bg:") || strings.HasPrefix(turn.ID, "restart-idle:") {
				superseded = api.isSessionMarkedStopped(turn.SessionID)
			}
			if waitingPersonTurn(turns, turn.SessionID) || superseded {
				log.Printf("[RESTART_CONTINUE] session=%s turn=%s action=skip reason=superseded_before_start", turn.SessionID, turn.ID)
				continue
			}
		}
		kept = append(kept, turn)
	}
	return kept, len(kept) != len(turns)
}

// Retained live input bypasses handleQuery's full bootstrap. Accepted person
// input still resets the shared chain and refreshes the restart identity.
func (api *StreamingAPI) noteRestartLivePersonInput(sessionID, messageID string) {
	api.lastQueryMu.RLock()
	req, known := api.lastQueryRequests[sessionID]
	api.lastQueryMu.RUnlock()
	if !known || req.userID == "" {
		return
	}
	api.cancelNativeGoalRestore(sessionID, "person_live_input")
	api.cancelUsageLimitRecovery(sessionID, "person_live_input")
	backgroundFollowUps.personWrote(sessionID)
	if err := api.saveRestartContinueRequest(context.Background(), req.userID, sessionID, messageID, req); err != nil {
		log.Printf("[RESTART_CONTINUE] session=%s turn=%s action=skip reason=live_config_write_failed", sessionID, messageID)
	}
}

// A normal app exit must not be mistaken for a person's Stop or a successful
// finish. This cause is set only by the server's graceful-shutdown path.
var errAppRestart = errors.New("app shutting down for restart")

type restartAwareEventObserver struct{ *storeevents.EventObserver }

func (o *restartAwareEventObserver) HandleEvent(ctx context.Context, event *unifiedevents.AgentEvent) error {
	if errors.Is(context.Cause(ctx), errAppRestart) {
		switch data := event.Data.(type) {
		case *unifiedevents.ContextCancelledEvent:
			if data.Metadata == nil {
				data.Metadata = map[string]interface{}{}
			}
			data.Metadata["source"] = "app_restart"
		case *unifiedevents.UnifiedCompletionEvent:
			// A real successful result remains finished even if shutdown starts
			// while observers are publishing it.
			if data.Status != "completed" {
				if data.Metadata == nil {
					data.Metadata = map[string]interface{}{}
				}
				data.Metadata["source"] = "app_restart"
				data.Metadata[mcpagent.RetainedTurnOutcomeMetadataKey] = "interrupted"
				data.Metadata["stopped"] = false
			}
		}
	}
	return o.EventObserver.HandleEvent(ctx, event)
}

// Read the newest whole-turn marker, including generic JSONL/SQLite replay.
// A later Stop/error/finish/new input supersedes any earlier restart marker.
func (api *StreamingAPI) storedRestartInterruption(sessionID string) bool {
	if api.eventStore == nil {
		return false
	}
	interrupted := false
	api.eventStore.VisitLastEventsNoHydrate(sessionID, 300, func(row storeevents.Event) bool {
		if row.Type == "user_message" {
			return false
		}
		if !storeevents.IsTurnEndType(row.Type) {
			return true
		}
		if row.Data == nil {
			return false
		}
		var payload struct {
			Metadata map[string]interface{} `json:"metadata"`
		}
		raw, err := json.Marshal(row.Data.Data)
		interrupted = err == nil && json.Unmarshal(raw, &payload) == nil && payload.Metadata["source"] == "app_restart"
		return false
	})
	return interrupted
}

// A goal the person left running is "active"; a person's pause or clear is saved as paused or cleared.
// planRestartGoalResume says whether a chat between turns gets the one continuation that resumes its active Codex
// goal. handled is false when the chat has no active goal (it stays idle). It obeys what the interrupted-turn
// continuation obeys: Stop, a waiting person message, a continuation already waiting, the restart loop limit and
// the follow-up chain limit; a skip is always logged.
func (api *StreamingAPI) planRestartGoalResume(ctx context.Context, sessionID string, record restartContinueRecord, kept []queuedConversationTurn, now time.Time) (resume, handled bool) {
	if record.QueryID == "" || api.eventStore == nil {
		return false, false
	}
	goal, err := api.latestNativeGoal(ctx, sessionID)
	if err != nil || goal == nil || goal.Provider != "codex-cli" || goal.Goal == nil || goal.Goal.Status != "active" {
		return false, false
	}
	reason := restartIdleResumeSkip(api, sessionID, record, kept, now)
	if reason != "" {
		log.Printf("[RESTART_CONTINUE] session=%s turn=%s action=skip reason=%s goal_active=true", sessionID, record.QueryID, reason)
		return false, true
	}
	return true, true
}

// Shutting down cancels the running turn, and Codex pauses its goal on any cancel (reason turn_canceled), so a goal
// the person never paused is saved as paused. This runs only for a turn the restart interrupted (a person's Stop ends
// the turn another way and is never queued); the continuation then resumes the goal. A pause the person chose has
// another reason and stays paused.
func (api *StreamingAPI) reopenGoalPausedByRestart(ctx context.Context, sessionID string) {
	goal, err := api.latestNativeGoal(ctx, sessionID)
	if err != nil || goal == nil || goal.Provider != "codex-cli" || goal.Goal == nil || goal.Goal.Status != "paused" || goal.Reason != "turn_canceled" {
		return
	}
	reopened := *goal
	active := *goal.Goal
	active.Status = "active"
	reopened.Goal = &active
	if err := api.projectNativeGoal(sessionID, reopened, "restart_interrupted"); err != nil {
		return
	}
	log.Printf("[AGENT_GOAL] session=%s native=%s action=reopened status=active reason=restart_interrupted", sessionID, goal.NativeSessionID)
}

// restartIdleResumeSkip says why a chat that was between turns at restart does not get its one continuation.
func restartIdleResumeSkip(api *StreamingAPI, sessionID string, record restartContinueRecord, kept []queuedConversationTurn, now time.Time) string {
	for _, turn := range kept {
		if turn.SessionID == sessionID && turn.Request.TriggeredBy == "restart_continue" {
			return "continue_already_queued"
		}
	}
	switch {
	case api.isSessionMarkedStopped(sessionID):
		return "stopped_by_person"
	case waitingPersonTurn(kept, sessionID):
		return "person_message_queued"
	case record.LastTurnRestartWake:
		// An idle chat already had its one restart wake and nothing new arrived since: waking it again after every
		// restart only repeats the same "still waiting" reply over requests nobody closed (#3801).
		return "already_woken_no_new_input"
	case len(recentRestartContinues(record.RestartContinues, now)) >= restartContinueLimit:
		return "restart_loop_limit"
	}
	return ""
}

// planRestartResume is planRestartGoalResume for a chat whose last turn ended normally with plan steps still
// open (the chat was idle before the restart, so no turn end will ever run the open-plan check). Only recent chats.
func (api *StreamingAPI) planRestartResume(sessionID string, record restartContinueRecord, kept []queuedConversationTurn, now time.Time) (message string, handled bool) {
	if record.QueryID == "" || api.eventStore == nil {
		return "", false
	}
	open, ended := api.latestTurnOpenPlan(sessionID)
	if !ended || len(open) == 0 {
		return "", false
	}
	reason := restartIdleResumeSkip(api, sessionID, record, kept, now)
	if last := api.chatLastActivity(sessionID); reason == "" && (last.IsZero() || now.Sub(last) > restartBackgroundRecent) {
		reason = "too_old"
	}
	if reason != "" {
		log.Printf("[AGENT_CONTINUE] session=%s action=skip reason=%s plan_open=true source=restart", sessionID, reason)
		return "", true
	}
	list := openPlanList(open)
	rememberOpenPlanContinued(sessionID, list)
	return fmt.Sprintf(planOpenContinueMessage, list), true
}

const restartOpenTaskMessage = "[App restarted] The app restarted while you still had an open request. Continue it now, and reply in its thread when it is done, blocked or needs your owner."

// openAgentTasks counts the chat's open AgentBridge requests (the same open and in-progress states the turn-end wake uses).
// A saved-network request's checkpoint copy only learns it was closed when the server is asked: when the chat replies,
// and here for each network thread that still looks open. If that fails the request still counts as open.
func (api *StreamingAPI) openAgentTasks(userID, session string) []openAgentTask {
	api.refreshStaleAgentTasks(userID, session, "", "restart_resume")
	open, _ := api.countOpenAgentTasks(userID, session)
	return open
}

// refreshStaleAgentTasks asks the server for the state of the chat's network requests that still look open: those of
// one thread, or of all when thread is empty. It runs when the chat replies (#7086): waiting for the restart's check
// left an answered request open whenever the machine it came from was still connecting then.
func (api *StreamingAPI) refreshStaleAgentTasks(userID, session, thread, reason string) {
	_, stale := api.countOpenAgentTasks(userID, session)
	for id, task := range stale {
		if thread != "" && id != thread || task.TaskProgress.LocalRecord == nil || task.TaskProgress.LocalOwner == "" {
			continue
		}
		if err := api.refreshDesktopThreadStates(task.TaskProgress.LocalOwner, *task.TaskProgress.LocalRecord, session, id); err != nil {
			log.Printf("[AGENT_CONTINUE] reason=%s session=%s thread=%s event=task_state_refresh_failed error=%q", reason, session, id, err.Error())
		}
	}
}

// openAgentTask names one open request for the restart wake prompt and its log line (#6283), with the endpoint that
// asked it.
type openAgentTask struct {
	Inbox, Message string
	Asker          agentMessageEndpoint
}

// withoutRemovedAskers drops requests whose asker was an app chat that has since been removed: no reply can reach it,
// so the request can never close and would wake the chat on every restart (#6283). Only a definite refusal from the
// chat registry counts; a registry read error keeps the request.
func withoutRemovedAskers(ctx context.Context, session string, tasks []openAgentTask) []openAgentTask {
	kept := tasks[:0]
	for _, task := range tasks {
		if task.Asker.Hosted != nil && task.Asker.UserID != "" {
			var refused agentAdmissionRefusal
			if _, err := currentHostedBridgeRecord(ctx, task.Asker.UserID, *task.Asker.Hosted); errors.As(err, &refused) {
				log.Printf("[AGENT_CONTINUE] reason=restart_resume session=%s event=open_task_skipped inbox=%s message=%s skip_reason=asker_removed", session, task.Inbox, task.Message)
				continue
			}
		}
		kept = append(kept, task)
	}
	return kept
}

// openAgentTaskRefs is "inbox/message" for each open request, for the [AGENT_CONTINUE] line.
func openAgentTaskRefs(tasks []openAgentTask) string {
	refs := make([]string, 0, len(tasks))
	for _, task := range tasks {
		refs = append(refs, task.Inbox+"/"+task.Message)
	}
	return strings.Join(refs, ",")
}

// restartOpenTaskPrompt is restartOpenTaskMessage naming each open request, so the chat replies in the right thread.
func restartOpenTaskPrompt(tasks []openAgentTask) string {
	var b strings.Builder
	b.WriteString(restartOpenTaskMessage)
	b.WriteString("\nOpen requests:")
	for _, task := range tasks {
		fmt.Fprintf(&b, "\n- inbox_id=%s message=%s", task.Inbox, task.Message)
	}
	return b.String()
}

// countOpenAgentTasks returns the open requests and, per saved-network thread, one open request whose state was never
// refreshed from the server in this chat's checkpoint.
func (api *StreamingAPI) countOpenAgentTasks(userID, session string) ([]openAgentTask, map[string]agentMessage) {
	agentMessageMu.Lock()
	defer agentMessageMu.Unlock()
	store, err := readAgentMessageStore(context.Background())
	if err != nil {
		return nil, nil
	}
	if IsLocalMode() {
		// Requests from the saved network are kept in the chat's private checkpoint file (network:... threads);
		// api.readContinueTaskStore needs the chat's owner from memory, which a restart has emptied.
		if path, pathErr := desktopTaskPathFor(userID, session); pathErr == nil {
			if raw, readErr := os.ReadFile(path); readErr == nil {
				var checkpoints agentMessageStore
				if json.Unmarshal(raw, &checkpoints) == nil {
					store.Conversations = append(store.Conversations, checkpoints.Conversations...)
				}
			}
		}
	}
	now := time.Now().UTC()
	var open []openAgentTask
	var stale map[string]agentMessage
	for i := range store.Conversations {
		c := store.Conversations[i]
		for _, m := range c.Messages {
			if m.TaskProgress.Session != session {
				continue
			}
			if state, _ := agentTaskState(c, m, now); state == "open" || state == "in_progress" {
				task := openAgentTask{Inbox: c.ID, Message: m.ID}
				if m.From >= 0 && m.From < len(c.Endpoints) {
					task.Asker = c.Endpoints[m.From]
				}
				open = append(open, task)
				if strings.HasPrefix(c.ID, "network:") {
					if stale == nil {
						stale = map[string]agentMessage{}
					}
					if _, seen := stale[c.ID]; !seen {
						stale[c.ID] = m
					}
				}
			}
		}
	}
	return open, stale
}

// taskRestartResume is planRestartGoalResume for a chat between turns that still has an open AgentBridge request: the
// turn-end wake (#2837) cannot run for a chat that is already idle when the app restarts, and cannot name the request
// afterwards (its caller memory is gone), so the restart continuation carries it. Same limits as the other restart
// continuations; every outcome is logged.
func (api *StreamingAPI) taskRestartResume(userID, sessionID string, record restartContinueRecord, kept []queuedConversationTurn, now time.Time) (message string, handled bool) {
	if record.QueryID == "" {
		return "", false
	}
	open := withoutRemovedAskers(context.Background(), sessionID, api.openAgentTasks(userID, sessionID))
	if len(open) == 0 {
		return "", false
	}
	if reason := restartIdleResumeSkip(api, sessionID, record, kept, now); reason != "" {
		log.Printf("[AGENT_CONTINUE] reason=restart_resume session=%s outcome=skipped:%s open=%d tasks=%s", sessionID, reason, len(open), openAgentTaskRefs(open))
		return "", true
	}
	log.Printf("[AGENT_CONTINUE] reason=restart_resume session=%s event=open_tasks open=%d tasks=%s", sessionID, len(open), openAgentTaskRefs(open))
	return restartOpenTaskPrompt(open), true
}

// restartChatClosed reports whether a Crew chat's session no longer sits in any of its person's tabs. Chats outside
// a Crew, and a registry that cannot be read, never count as closed.
func restartChatClosed(ctx context.Context, userID, sessionID string, record restartContinueRecord, liveByProfile map[string]map[string]bool) bool {
	profileID := strings.TrimSpace(record.Request.AgentProfileID)
	if profileID == "" || !strings.HasPrefix(sessionID, "product-") {
		return false
	}
	live, ok := liveByProfile[profileID]
	if !ok {
		var err error
		if live, err = defaultProductConversationRegistryStore().liveSessionIDs(ctx, userID, profileID); err != nil {
			live = nil
		}
		liveByProfile[profileID] = live
	}
	return live != nil && !live[sessionID]
}

// restartSkipCountedOnly: a chat that was simply between turns at restart is the normal case for almost every chat,
// so it is counted into one line per startup instead of one line per chat (2.1 lines/min, PLAT-746-2041). Every
// other skip reason (stopped, still running, already considered, waiting for a person) keeps its own line.
func restartSkipCountedOnly(reason string) bool {
	return reason == "turn_not_open"
}

// restartSkipSummaryLine is the one per-startup line for counted skips, written even when the count is 0.
func restartSkipSummaryLine(counts map[string]int) string {
	return fmt.Sprintf("[RESTART_CONTINUE] event=skipped_summary reason=turn_not_open sessions=%d", counts["turn_not_open"])
}
