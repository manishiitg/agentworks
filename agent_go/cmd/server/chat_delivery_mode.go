package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	mcpagent "github.com/manishiitg/mcpagent/agent"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/agycli"
)

// This is presentation and dispatch eligibility, never an authorization grant.
// handleQuery still revalidates the stored principal, project and provider.
func (api *StreamingAPI) queuedMessageDeliveryState(sessionID string, req QueryRequest) (apicontract.QueueReason, bool) {
	api.conversationTurnQueueMu.Lock()
	refreshing := api.conversationTurnQueueRuntimeChange[sessionID]
	api.conversationTurnQueueMu.Unlock()
	if sessionSecretsChanged(sessionID) || api.retainedCLIProviderDiffers(sessionID, queuedRequestProvider(req)) {
		return apicontract.QueueReasonRefreshing, false
	}
	refreshing = refreshing || req.RestartCodingCLI || api.launchedAgentProfileDiffers(sessionID)
	state := func(allowed bool) (apicontract.QueueReason, bool) {
		if refreshing {
			return apicontract.QueueReasonRefreshing, allowed
		}
		return apicontract.QueueReasonRunning, allowed
	}
	api.runningAgentsMux.RLock()
	agent := api.runningAgents[sessionID]
	api.runningAgentsMux.RUnlock()
	occupied := api.conversationTurnOccupied(sessionID)
	if agent == nil {
		// A retained native turn survives the foreground running-agent entry.
		// Use its accepted turn ownership plus the live transport, not merely
		// a retained pane or a coding-provider capability flag.
		if api.hasRetainedQueuedSteerTurn(sessionID) {
			if snapshot, live := api.liveMainCodingTmuxSnapshot(sessionID); live {
				provider := retainedCodingAgentProvider(snapshot)
				contract, coding := codingAgentProviderContract(provider, "")
				if coding && contract.SupportsLiveInput {
					if !api.liveSteerProviderTransportReady(sessionID, provider) {
						return api.blockedQueuedTurnReason(sessionID), false
					}
					return state(!req.DisableLiveInputDelivery)
				}
			}
		}
		if occupied {
			return api.blockedQueuedTurnReason(sessionID), false
		}
		return "waiting", false
	}
	if agentSupportsLiveInputDelivery(agent) && occupied && !api.liveSteerTransportReady(sessionID, agent) {
		return api.blockedQueuedTurnReason(sessionID), false
	}
	if !occupied {
		return "waiting", false
	}
	return state(!req.DisableLiveInputDelivery && agentSupportsLiveInputDelivery(agent) && api.canSteerSession(sessionID))
}

// PLAT-746: a busy lane or missing live-input transport is not startup evidence.
// Keep dispatch eligibility unchanged; use the existing turn phase for its label.
func (api *StreamingAPI) blockedQueuedTurnReason(sessionID string) apicontract.QueueReason {
	if api.eventStore != nil {
		phase, _, _ := api.eventStore.TurnPhaseSnapshot(sessionID)
		if phase == "starting" {
			return apicontract.QueueReasonStarting
		}
	}
	return apicontract.QueueReasonRunning
}

func (api *StreamingAPI) hasRetainedQueuedSteerTurn(sessionID string) bool {
	if session, ok := mcpagent.LookupSession(sessionID); ok && session.ActiveTurnID() != "" {
		return true
	}
	api.retainedMainTurnsMu.Lock()
	_, accepted := api.retainedMainTurns[sessionID]
	api.retainedMainTurnsMu.Unlock()
	return accepted
}

func queuedRequestProvider(req QueryRequest) string {
	if req.LLMConfig != nil && req.LLMConfig.Primary.Provider != "" {
		return req.LLMConfig.Primary.Provider
	}
	return req.Provider
}

func (api *StreamingAPI) projectQueuedMessageDelivery(sessionID string, turns []queuedConversationTurn, messages []PendingQueuedMessage) {
	byID := make(map[string]queuedConversationTurn, len(turns))
	for _, turn := range turns {
		byID[turn.ID] = turn
	}
	for i := range messages {
		message := &messages[i]
		turn, ok := byID[message.MessageID]
		if !ok {
			continue
		}
		if turn.RetryAt != nil {
			message.QueueReason, message.QueueDetail = "provider_limit", "Waiting for Claude's limit to reset"
			message.CanSteer = false
			continue
		}
		message.QueueReason, message.CanSteer = api.queuedMessageDeliveryState(sessionID, turn.Request)
		message.Refreshing = message.QueueReason == "refreshing"
		message.QueueDetail = api.queuedMessageWaitDetail(sessionID, message.QueueReason)
		// #3920: the person sent it to go in now, but the chat's Antigravity is older than 1.5 and has no way in until
		// its reply ends (1.5+ takes it into the running reply). Say so on the message instead of a bare clock.
		if waitsOnOldAgy(sessionID, *message, turn.Request) {
			message.QueueDetail, message.ShowDetail = queuedNoSteerDetail, true
		}
		// Steer now is only for a message the person queued on purpose (queue mode). In steer mode the server hands the
		// message in by itself as soon as it can, so offering the button there only adds a choice.
		if !message.CanManage || message.Started || message.Steering || message.DeliveryError != "" || turn.Request.DeliveryMode != "queue" {
			message.CanSteer = false
		}
	}
}

// Describe the actual running root, never the waiting request or its raw prompt.
// Queue access is already checked by pendingQueuedMessages (PLAT-746-313).
func (api *StreamingAPI) queuedMessageWaitDetail(sessionID string, reason apicontract.QueueReason) string {
	if reason == apicontract.QueueReasonRefreshing {
		return "Updated setup applies next turn. You can steer into the current reply."
	}
	if idleCompacts.running(sessionID) != nil {
		return "Waiting for this chat to finish tidying its context"
	}
	var active *TrackedWorkflowExecution
	for _, exec := range api.trackedExecutionsForSession(sessionID) {
		if exec.Source == trackedExecutionSourceConversationTurn && exec.Status == trackedExecutionStatusRunning &&
			(active == nil || exec.StartedAt.After(active.StartedAt)) {
			active = exec
		}
	}
	if active == nil {
		return ""
	}
	label := strings.TrimPrefix(strings.TrimSpace(active.Metadata["turn_source_label"]), "From ")
	if label == "" {
		switch active.TriggeredBy {
		case "agent_message", "external":
			label = "another agent’s message"
		case "cron", "schedule":
			label = "a scheduled run"
		case "webhook":
			label = "a webhook task"
		case "auto_notification":
			label = "a background update"
		default:
			return ""
		}
	}
	// Labels are plain text and bounded, matching the source already shown in chat.
	label = strings.Join(strings.Fields(label), " ")
	runes := []rune(label)
	if len(runes) > 100 {
		label = string(runes[:100]) + "…"
	}
	if reason == "starting" {
		return "Starting " + label
	}
	return "Waiting for " + label
}

// queuedNoSteerDetail says why a message waits behind an Antigravity reply that cannot take it.
const queuedNoSteerDetail = "This version of Antigravity can't take a message during a reply (agy 1.5 or later can). This sends when the reply ends, or press Stop to send it now."

// waitsOnOldAgy: a message sent to go in now waits behind a running reply of an agy too old to take it.
func waitsOnOldAgy(sessionID string, message PendingQueuedMessage, req QueryRequest) bool {
	return message.QueueReason == "running" && !message.CanSteer && message.QueueDetail == "" && message.DeliveryError == "" &&
		req.DeliveryMode != "queue" && strings.EqualFold(strings.TrimSpace(queuedRequestProvider(req)), "agy-cli") && agyTooOldToSteer(sessionID)
}

// agyTooOldToSteer: the chat runs an agy older than 1.5, which queues a mid-reply message (tests replace it).
var agyTooOldToSteer = agycli.AgyACPSessionTooOldToSteer

type queuedMessageSteerKey struct{}
type queuedMessageRecoveredInputKey struct{}

var errQueuedSteerUnavailable = errors.New("Steer is not available; the message remains queued")

func isQueuedMessageSteer(ctx context.Context) bool {
	value, _ := ctx.Value(queuedMessageSteerKey{}).(bool)
	return value
}

func rejectUnavailableQueuedSteer(w http.ResponseWriter) {
	w.Header().Set("X-Queued-Steer-Unavailable", "true")
	http.Error(w, errQueuedSteerUnavailable.Error(), http.StatusConflict)
}

func validChatDeliveryMode(mode string) bool {
	return mode == "" || mode == "steer" || mode == "queue"
}

// The owner-scoped durable queue is authoritative, including after a reload.
// Return only presentation fields, never the stored request or principal.
func (api *StreamingAPI) handleQueuedConversationMessages(w http.ResponseWriter, r *http.Request) {
	userID := GetUserIDFromContext(r.Context())
	if claims := GetUserFromContext(r.Context()); userID == "" || (claims != nil && claims.AccessToken != nil) {
		http.Error(w, "Authentication required", http.StatusUnauthorized)
		return
	}
	sessionID := mux.Vars(r)["session_id"]
	api.clearExpiredFailedQueuedRows(r.Context(), userID, sessionID)
	// Read errors must not look like an empty queue and hide waiting messages.
	turns, err := api.readConversationTurnQueue(r.Context(), userID)
	if err != nil {
		http.Error(w, "Cannot read queued messages", http.StatusServiceUnavailable)
		return
	}
	messages := pendingQueuedMessagesFromTurns(turns, userID, sessionID)
	if !websiteDeviceClaims(GetUserFromContext(r.Context())) {
		for i := range messages {
			messages[i].CanDismiss = false
		}
	}

	if messages == nil {
		messages = []PendingQueuedMessage{}
	}
	api.projectQueuedMessageDelivery(sessionID, turns, messages)
	w.Header().Set("Content-Type", "application/json")
	includeFallbacks := r.URL.Query().Get("fallbacks") == "1"
	recovery := api.usageLimitQueueStatusWithFallbacks(r.Context(), userID, sessionID, turns, includeFallbacks, strings.TrimSpace(r.URL.Query().Get("reason")))
	_ = json.NewEncoder(w).Encode(apicontract.ChatQueueState{
		Messages:           messages,
		UsageLimitRecovery: &recovery,
	})
}

func (api *StreamingAPI) changeQueuedConversationMessage(ctx context.Context, userID, sessionID, messageID string, steer bool) (queuedConversationTurn, int, error) {
	lock := productConversationRegistryMutex(conversationTurnQueuePath(userID))
	lock.Lock()
	defer lock.Unlock()
	turns, err := api.readConversationTurnQueue(ctx, userID)
	if err != nil {
		return queuedConversationTurn{}, http.StatusServiceUnavailable, err
	}
	for i, turn := range turns {
		if !steer && turn.ID == messageID && turn.UserID == userID && turn.SessionID == sessionID && turn.UsageLimitRecoveryID != "" {
			status := api.usageLimitQueueStatus(ctx, userID, sessionID, turns)
			if !status.CanCancel || status.MessageID != messageID {
				return turn, http.StatusForbidden, fmt.Errorf("Automatic continuation cannot be cancelled here")
			}
			if err := api.cancelUsageLimitRecovery(sessionID, "person_cancelled_recovery"); err != nil {
				return turn, http.StatusServiceUnavailable, err
			}
			if _, err := api.pruneUsageLimitContinues(ctx, userID, turns); err != nil {
				return turn, http.StatusServiceUnavailable, err
			}
			return turn, http.StatusOK, nil
		}
		if turn.ID != messageID || turn.UserID != userID || turn.SessionID != sessionID || (!personTypedQueuedTurn(turn) && (steer || !websiteDeviceClaims(GetUserFromContext(ctx)) || !dismissibleIncomingTurn(turn))) {
			continue
		}
		if turn.StartedAt != nil {
			// A retry of Steer now adopts the same dispatch; it never injects twice.
			if steer && turn.Steering {
				return turn, http.StatusAccepted, nil
			}
			return turn, http.StatusConflict, fmt.Errorf("This message has already started")
		}
		if steer {
			if turn.DeliveryError != "" {
				return turn, http.StatusConflict, fmt.Errorf("Delivery is unconfirmed. Check the chat before resending")
			}
			if _, canSteer := api.queuedMessageDeliveryState(sessionID, turn.Request); !canSteer {
				return turn, http.StatusConflict, errQueuedSteerUnavailable
			}
			now := time.Now().UTC()
			turns[i].StartedAt = &now
			turns[i].Steering = true
			turn = turns[i]
		} else {
			turns = append(turns[:i], turns[i+1:]...)
		}
		if err := api.writeConversationTurnQueue(ctx, userID, turns); err != nil {
			return turn, http.StatusServiceUnavailable, err
		}
		if !steer {
			log.Printf("[CHAT_QUEUE] event=removed session=%s message=%s failed=%t", sessionID, turn.ID, turn.DeliveryError != "")
		}
		return turn, http.StatusOK, nil
	}
	return queuedConversationTurn{}, http.StatusNotFound, fmt.Errorf("Queued message not found")
}

func (api *StreamingAPI) queuedMessageAction(w http.ResponseWriter, r *http.Request, steer bool) {
	userID := GetUserIDFromContext(r.Context())
	claims := GetUserFromContext(r.Context())
	if userID == "" || (claims != nil && claims.AccessToken != nil) {
		http.Error(w, "A signed-in chat owner is required", http.StatusForbidden)
		return
	}
	vars := mux.Vars(r)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 15*time.Second)
	defer cancel()
	turn, status, err := api.changeQueuedConversationMessage(ctx, userID, vars["session_id"], vars["message_id"], steer)
	if err != nil {
		logTurnQueue("session %s: queued action message=%s steer=%t status=%d reason=%v", vars["session_id"], vars["message_id"], steer, status, err)
		if errors.Is(err, errQueuedSteerUnavailable) {
			rejectUnavailableQueuedSteer(w)
			return
		}
		http.Error(w, err.Error(), status)
		return
	}
	if steer && status == http.StatusOK {
		go api.deliverQueuedMessageAsSteer(turn)
	} else if !steer {
		api.kickConversationTurnQueue(turn.SessionID)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]any{"message_id": turn.ID, "accepted": true})
}

func (api *StreamingAPI) handleRemoveQueuedConversationMessage(w http.ResponseWriter, r *http.Request) {
	api.queuedMessageAction(w, r, false)
}

func (api *StreamingAPI) handleSteerQueuedConversationMessage(w http.ResponseWriter, r *http.Request) {
	api.queuedMessageAction(w, r, true)
}

// Retry is explicit because a failed execution may already have done some work.
// Keep the submission identity, but use a fresh dispatch/receipt identity.
func (api *StreamingAPI) retryQueuedConversationMessage(ctx context.Context, userID, sessionID, messageID string) (queuedConversationTurn, int, error) {
	lock := productConversationRegistryMutex(conversationTurnQueuePath(userID))
	lock.Lock()
	defer lock.Unlock()
	turns, err := api.readConversationTurnQueue(ctx, userID)
	if err != nil {
		return queuedConversationTurn{}, http.StatusServiceUnavailable, err
	}
	for i, turn := range turns {
		if turn.ID != messageID || turn.UserID != userID || turn.SessionID != sessionID || (!personTypedQueuedTurn(turn) && (!websiteDeviceClaims(GetUserFromContext(ctx)) || !dismissibleIncomingTurn(turn))) {
			continue
		}
		if turn.StartedAt != nil || turn.Steering || turn.DeliveryError == "" {
			return turn, http.StatusConflict, fmt.Errorf("Only a failed queued message can be retried")
		}
		oldID := turn.ID
		turn.ID, turn.DeliveryError, turn.DeliveryFailedAt = uuid.NewString(), "", nil
		if ask := turn.Principal.CrewAskInput; ask != nil {
			moved := *ask
			moved.Query = turn.ID // the Ask identity check ties the answer to its turn id
			turn.Principal.CrewAskInput = &moved
		}
		turns[i] = turn
		if err := api.writeConversationTurnQueue(ctx, userID, turns); err != nil {
			return turn, http.StatusServiceUnavailable, err
		}
		log.Printf("[CHAT_QUEUE] event=resent session=%s message=%s new_message=%s", sessionID, oldID, turn.ID)
		return turn, http.StatusOK, nil
	}
	return queuedConversationTurn{}, http.StatusNotFound, fmt.Errorf("Queued message not found")
}

func (api *StreamingAPI) handleRetryQueuedConversationMessage(w http.ResponseWriter, r *http.Request) {
	userID := GetUserIDFromContext(r.Context())
	claims := GetUserFromContext(r.Context())
	if userID == "" || (claims != nil && claims.AccessToken != nil) {
		http.Error(w, "A signed-in chat owner is required", http.StatusForbidden)
		return
	}
	vars := mux.Vars(r)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 15*time.Second)
	defer cancel()
	turn, status, err := api.retryQueuedConversationMessage(ctx, userID, vars["session_id"], vars["message_id"])
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	api.conversationTurnQueueMu.Lock()
	api.registerConversationQueueOwnerLocked(userID, turn.SessionID)
	api.conversationTurnQueueMu.Unlock()
	api.kickConversationTurnQueue(turn.SessionID)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]any{"message_id": turn.ID, "accepted": true})
}

// Claim first under the same lock the normal worker uses, then submit through
// handleQuery again. Its authorization and runtime checks remain authoritative;
// a runtime change may still need a new turn instead of live input.
func (api *StreamingAPI) deliverQueuedMessageAsSteer(turn queuedConversationTurn) {
	// The target can finish or change between the HTTP claim and this goroutine.
	// No delivery has been attempted: release the claim without an ambiguous error.
	if _, canSteer := api.queuedMessageDeliveryState(turn.SessionID, turn.Request); !canSteer {
		api.restoreQueuedSteer(turn)
		return
	}
	nativeBinding := queuedSteerNativeBinding(turn)
	endedUnconfirmed := false
	httpStatus := 0
	req := turn.Request
	req.DeliveryMode = "steer"
	reqMap, err := queryRequestToMap(req)
	if err == nil {
		var ctx context.Context
		ctx, err = api.queuedConversationTurnContext(turn, reqMap)
		if err == nil {
			ctx = context.WithValue(ctx, queuedMessageSteerKey{}, true)
			if req.resolvedResumeTarget != nil {
				ctx = context.WithValue(ctx, resolvedResumeTargetContextKey{}, req.resolvedResumeTarget)
			}
			var recovered []string
			ctx = context.WithValue(ctx, queuedMessageRecoveredInputKey{}, &recovered)
			body, marshalErr := json.Marshal(req)
			err = marshalErr
			if err == nil {
				request, requestErr := http.NewRequestWithContext(ctx, http.MethodPost, "/api/query", bytes.NewReader(body))
				err = requestErr
				if err == nil {
					request.Header.Set("X-Session-ID", turn.SessionID)
					recorded := &internalResponseCapture{header: http.Header{}}
					api.handleQuery(recorded, request)
					endedUnconfirmed = recorded.header.Get("X-Live-Input-Ended-Unconfirmed") == "true"
					if recorded.header.Get("X-Queued-Steer-Unavailable") == "true" {
						reason := firstNonEmptyTrimmed(recorded.header.Get("X-Queued-Steer-Reason"), "steer_unavailable")
						log.Printf("[TURN_QUEUE] event=steer_deferred session=%s turn=%s reason=%s", turn.SessionID, turn.ID, reason)
						disableLiveSteer := reason == "foreground_tool_busy" || reason == "native_turn_not_ready"
						api.restoreQueuedSteerWithOptions(turn, disableLiveSteer, recovered...)
						return
					}
					status := recorded.status
					if status == 0 {
						status = http.StatusOK
					}
					httpStatus = status
					var response QueryResponse
					if decodeErr := json.Unmarshal(recorded.body.Bytes(), &response); decodeErr != nil || status >= 400 || strings.TrimSpace(response.Status) == "" {
						err = fmt.Errorf("Delivery was not confirmed. Check the chat before resending")
					}
				}
			}
		}
	}
	storageCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err == nil {
		log.Printf("[TURN_QUEUE] event=steered session=%s turn=%s", turn.SessionID, turn.ID)
		if removeErr := api.removeConversationTurn(storageCtx, turn); removeErr != nil {
			logTurnQueue("cannot remove steered message %s: %v", turn.ID, removeErr)
		}
	} else {
		dropReason := "steer_unconfirmed"
		if endedUnconfirmed {
			dropReason = "ended_unconfirmed"
		}
		log.Printf("[TURN_QUEUE] event=dropped session=%s turn=%s reason=%s status=%d", turn.SessionID, turn.ID, dropReason, httpStatus)
		// Keep an ambiguous failure visible, but never auto-dispatch it again.
		lock := productConversationRegistryMutex(conversationTurnQueuePath(turn.UserID))
		lock.Lock()
		turns, readErr := api.readConversationTurnQueue(storageCtx, turn.UserID)
		if readErr == nil {
			for i := range turns {
				if turns[i].ID == turn.ID {
					if endedUnconfirmed {
						turns[i].UnconfirmedSteerAt = turn.StartedAt
						turns[i].SteerNativeBinding = nativeBinding
					}
					turns[i].StartedAt = nil
					turns[i].Steering = false
					turns[i].markDeliveryFailed("Delivery unconfirmed. Check the chat before resending.")
				}
			}
			if writeErr := api.writeConversationTurnQueue(storageCtx, turn.UserID, turns); writeErr != nil {
				logTurnQueue("cannot record failed steer %s: %v", turn.ID, writeErr)
			}
		}
		lock.Unlock()
		logTurnQueue("steer of queued message %s failed: %v", turn.ID, err)
	}
	api.kickConversationTurnQueue(turn.SessionID)
}

func (api *StreamingAPI) restoreQueuedSteer(turn queuedConversationTurn, recovered ...string) {
	api.restoreQueuedSteerWithOptions(turn, false, recovered...)
}

func (api *StreamingAPI) restoreQueuedSteerWithOptions(turn queuedConversationTurn, disableLiveSteer bool, recovered ...string) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	lock := productConversationRegistryMutex(conversationTurnQueuePath(turn.UserID))
	lock.Lock()
	turns, err := api.readConversationTurnQueue(ctx, turn.UserID)
	if err == nil {
		for i := range turns {
			if turns[i].ID == turn.ID && turns[i].UserID == turn.UserID && turns[i].SessionID == turn.SessionID && turns[i].Steering {
				turns[i].StartedAt, turns[i].Steering = nil, false
				if disableLiveSteer && turns[i].Request.DeliveryMode != "queue" {
					turns[i].Request.DisableLiveInputDelivery = true
				}
				if len(recovered) > 0 {
					turns[i].Request.Query = strings.Join(append(recovered, turns[i].Request.Query), "\n\n")
				}
			}
		}
		err = api.writeConversationTurnQueue(ctx, turn.UserID, turns)
	}
	lock.Unlock()
	if err != nil {
		logTurnQueue("cannot release unavailable steer %s: %v", turn.ID, err)
	}
	api.kickConversationTurnQueue(turn.SessionID)
}

// launchedAgentProfileDiffers reports that the product's setup changed since its CLI was launched (a function,
// skill or instruction edit): the next message relaunches the CLI after the current reply instead of going in live,
// so it waits as "updating this chat", not as an ordinary queue.
func (api *StreamingAPI) launchedAgentProfileDiffers(sessionID string) bool {
	api.conversationMux.RLock()
	defer api.conversationMux.RUnlock()
	current, known := api.lastAgentProfileKeyBySession[sessionID]
	launched, launchKnown := api.launchedAgentProfileKeyBySession[sessionID]
	return known && launchKnown && current != "" && launched != current
}

// Only the server-recorded delivery identity, never a model-supplied inbox or
// trigger string, makes an agent message eligible for owner live input.
func ownAgentDeliveryForSteering(ctx context.Context, req QueryRequest) bool {
	if req.AgentMessageFromOtherPerson || req.SharedAgentSender != "" || req.PinRunMode || req.CrewGuestCaller != "" {
		return false
	}
	if own, _ := ctx.Value(desktopAppOwnDeliveryKey{}).(bool); own {
		return true
	}
	claims := GetUserFromContext(ctx)
	stamp, _ := ctx.Value(deliveredAgentMessageKey{}).(map[string]interface{})
	sender, _ := stamp["sender_user_id"].(string)
	return claims != nil && sender != "" && sender == claims.UserID
}

func (api *StreamingAPI) deferPendingSetupForLiveInput(ctx context.Context, req QueryRequest, sessionID string, otherRole bool) bool {
	return !otherRole && api.conversationTurnOccupied(sessionID) && shouldTryRetainedDeliveryBeforeQueue(ctx, req, sessionID)
}
