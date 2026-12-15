// Session lifecycle HTTP handlers: cancel current turn, stop session, clear
// session, plus the coding-CLI tmux close helpers and browser-session
// listing/cleanup they use. Relocated verbatim from server.go.
package server

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/browser"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspace"

	llmproviders "github.com/manishiitg/multi-llm-provider-go"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/agycli"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/musecli"

	mcpagent "github.com/manishiitg/mcpagent/agent"
	unifiedevents "github.com/manishiitg/mcpagent/events"
)

var closeAllCodingCLISessionsForRuntimeCancel = closeAllCodingCLIInteractiveSessionsForOwner
var closeCodingAgentTmuxForRuntimeCancel = closeCodingAgentTmuxSessionByName
var deliverCLITurnInterrupt = func(ctx context.Context, agent *mcpagent.Agent, sessionID string) error {
	_, err := mcpagent.DeliverAgentControlKey(ctx, agent, mcpagent.ControlKeyDeliveryRequest{SessionID: sessionID, Key: "Escape"})
	return err
}

// deliverCLIPaneInterrupt sends Escape to a chat's live provider pane when no Go agent is running: a turn typed into
// a retained terminal (live input) has no foreground turn to cancel, but the pane is still working on it.
var deliverCLIPaneInterrupt = func(ctx context.Context, provider llmproviders.Provider, sessionID string) error {
	return llmproviders.SendCodingAgentControlKey(ctx, provider, "", sessionID, "Escape")
}

// museMSPSessionActiveCheck reports whether sessionID has a live `muse serve`
// MSP session (overridable in tests).
var museMSPSessionActiveCheck = musecli.MuseMSPSessionActive

// agyACPSessionActiveCheck reports whether sessionID has a live `agy acp`
// session (overridable in tests).
var agyACPSessionActiveCheck = agycli.AgyACPSessionActive

// A conversational Stop is a CLI interrupt, not a terminal teardown, for every terminal coding CLI (Pi, Codex,
// Claude, Cursor, Muse, Agy): Escape goes to the provider's pane. Deliver it before canceling the Go turn: after
// cancellation the provider's tmux command would inherit a dead context and never reach the running TUI. A turn
// that was typed into the retained pane has no Go turn at all, so the pane is found through the chat's live
// terminal. Stop on a Pi live turn logged "No active LLM turn to cancel" and the command ran on.
func (api *StreamingAPI) interruptInteractiveCLITurn(sessionID string, hasGoTurn bool) (provider, method, result, reason string) {
	api.activeSessionsMux.RLock()
	session := api.activeSessions[sessionID]
	interactive := session != nil && !isScheduledSessionIdentity(sessionID, session.TriggeredBy) && strings.TrimSpace(session.BotPlatform) == ""
	api.activeSessionsMux.RUnlock()
	if !interactive {
		return "", "none", "skipped", "not_interactive"
	}
	api.runningAgentsMux.RLock()
	agent := api.runningAgents[sessionID]
	api.runningAgentsMux.RUnlock()
	// Escape on an idle prompt is not harmless in every CLI (Claude Code and Codex open a rewind/back-track menu on
	// a second Esc), so it goes only to a turn that is running: a Go turn, or one the server's turn state still shows.
	if !hasGoTurn && !(api.eventStore != nil && api.eventStore.TurnInProgress(sessionID)) {
		log.Printf("[SESSION STOP] interrupt provider= method=esc result=skipped reason=idle session=%s", sessionID)
		return "", "esc", "skipped", "idle"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var err error
	switch {
	case agent != nil && mcpagent.AgentSupportsSteering(agent):
		provider = string(mcpagent.ReadAgentRuntimeInfo(agent).Provider)
		method = "esc"
		if provider == string(llmproviders.ProviderMuseCLI) && museMSPSessionActiveCheck(sessionID) {
			method = "msp"
		} else if provider == string(llmproviders.ProviderAgyCLI) && agyACPSessionActiveCheck(sessionID) {
			method = "acp"
		}
		err = deliverCLITurnInterrupt(ctx, agent, sessionID)
	case museMSPSessionActiveCheck(sessionID):
		// A live `muse serve` (MSP) session has no tmux pane (and Windows has
		// no tmux at all). Deliver turn/interrupt even when runningAgents has
		// not registered or already cleared the agent wrapper (#6331).
		provider = string(llmproviders.ProviderMuseCLI)
		method = "msp"
		err = deliverCLIPaneInterrupt(ctx, llmproviders.ProviderMuseCLI, sessionID)
	case agyACPSessionActiveCheck(sessionID):
		// A live `agy acp` session has no tmux pane. Deliver ACP session/cancel
		// even when runningAgents has not registered or already cleared the wrapper.
		provider = string(llmproviders.ProviderAgyCLI)
		method = "acp"
		err = deliverCLIPaneInterrupt(ctx, llmproviders.ProviderAgyCLI, sessionID)
	default:
		snapshot, live := api.liveMainCodingTmuxSnapshot(sessionID)
		if !live {
			return "", "none", "skipped", "no_live_target"
		}
		provider = retainedCodingAgentProvider(snapshot)
		if provider == "" {
			return "", "none", "skipped", "no_provider"
		}
		method = "esc"
		err = deliverCLIPaneInterrupt(ctx, llmproviders.Provider(provider), sessionID)
	}
	result = "sent"
	reason = "ok"
	if err != nil {
		result = "failed: " + err.Error()
		reason = "interrupt_failed"
	}
	log.Printf("[SESSION STOP] interrupt provider=%s method=%s result=%s session=%s", provider, method, result, sessionID)
	return provider, method, result, reason
}

// handleCancelCurrentTurn cancels only the currently running LLM turn for a session.
// It must not mark the session stopped or tear down workshop/background state.
func (api *StreamingAPI) handleCancelCurrentTurn(w http.ResponseWriter, r *http.Request) {
	sessionID := r.Header.Get("X-Session-ID")
	if sessionID == "" {
		http.Error(w, "Session ID required", http.StatusBadRequest)
		return
	}

	if api.rcHandleCancelTurn(w, r, sessionID) {
		return
	}
	if err := api.verifySessionAccess(r, sessionID); err != nil {
		// After a restart the live session table is empty while the chat's stored events still show a turn running.
		// The stored owner of the chat decides who may end it; nobody else can.
		if api.settleStoredTurnForOwner(r, sessionID) {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		log.Printf("[SESSION STOP] cancel-turn refused session=%s reason=%v %s", sessionID, err, api.cancelTurnRefusalDetail(r, sessionID))
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	// Force stop (#3188): offered when Stop has not ended the turn. It closes this chat's coding-agent program
	// (its background work stops with it) and ends the turn; the next message starts the program again and
	// resumes the conversation.
	api.stopCurrentTurn(sessionID, r.URL.Query().Get("force") == "true")
	w.WriteHeader(http.StatusNoContent)
}

// stopCurrentTurn ends the session's running turn as Stop does, without stopping the session: the person's Stop
// button and a message reaching its limit (message_limit.go) both use it. force also closes the coding-agent program.
func (api *StreamingAPI) stopCurrentTurn(sessionID string, force bool) {
	api.cancelUsageLimitRecovery(sessionID, "stopped")
	// Preserve the user's intent even if the foreground cancel function has just
	// completed and disappeared. A scheduled sequencer may be between turns at
	// that exact moment; its waiter must still abort before sending the next one.
	if isScheduledSession(sessionID) {
		api.markSessionTurnInterrupted(sessionID)
	}

	api.agentCancelMux.Lock()
	_, hasGoTurn := api.agentCancelFuncs[sessionID]
	api.agentCancelMux.Unlock()
	provider, method, interruptResult, interruptReason := api.interruptInteractiveCLITurn(sessionID, hasGoTurn || api.retainedMainTurnTracked(sessionID))
	api.agentCancelMux.Lock()
	cancelFunc, exists := api.agentCancelFuncs[sessionID]
	if exists {
		cancelFunc()
		delete(api.agentCancelFuncs, sessionID)
		log.Printf("[SESSION DEBUG] Canceled current LLM turn for session %s", sessionID)
	}
	api.agentCancelMux.Unlock()
	api.pauseNativeGoalForStop(sessionID)

	if force {
		log.Printf("[CHAT_STOP] event=turn_stop session=%s os=%s force=true has_go_turn=%t provider=%s method=%s interrupt=%q cancel_called=%t held_pending=false reason=force_stop",
			sessionID, cliHostOS, hasGoTurn, provider, method, interruptResult, exists)
		api.forceStopCodingAgentTurn(sessionID)
		return
	}

	heldPending := false
	stopReason := interruptReason
	if !exists {
		if api.isSessionBusy(sessionID) && !api.retainedMainTurnTracked(sessionID) {
			// The turn was accepted but is still starting (Stop pressed 6 times at 09:17 on server B, each dropped as
			// "idle"). Hold the Stop; the turn applies it as soon as it can be cancelled.
			api.holdPendingTurnStop(sessionID)
			heldPending = true
			stopReason = "held_until_started"
			log.Printf("[SESSION STOP] holding Stop until the starting turn can be cancelled session=%s", sessionID)
		} else {
			if stopReason == "" || stopReason == "ok" {
				stopReason = "no_active_go_turn"
			}
			log.Printf("[SESSION DEBUG] No active LLM turn to cancel for session %s", sessionID)
			go api.settleStoppedTurnWithNoOwner(sessionID)
		}
	} else if stopReason == "" {
		stopReason = "ok"
	}
	log.Printf("[CHAT_STOP] event=turn_stop session=%s os=%s force=false has_go_turn=%t provider=%s method=%s interrupt=%q cancel_called=%t held_pending=%t reason=%s",
		sessionID, cliHostOS, hasGoTurn, provider, method, interruptResult, exists, heldPending, stopReason)

}

// forceStopCodingAgentTurn closes the chat's coding-agent program and ends its turn, for a Stop the agent did not
// honour (#3188). Unlike a full session stop it keeps the conversation, so the next message continues it.
func (api *StreamingAPI) forceStopCodingAgentTurn(sessionID string) {
	turnOpen := api.eventStore != nil && api.eventStore.TurnInProgress(sessionID)
	closeCodingCLIAndReleaseTurnMarkers(sessionID, "force stop")
	api.endNativeBackground(sessionID, "", "")
	if turnOpen {
		api.emitInterruptedTurnEnd(sessionID, "force_stop")
	}
	api.setSessionBusy(sessionID, false)
	api.updateSessionStatus(sessionID, "completed")
	log.Printf("[SESSION STOP] force session=%s program_closed=true turn_was_open=%v", sessionID, turnOpen)
}

// cancelSessionRuntimeWork stops all runtime work owned by a session. The
// stopped guard prevents in-flight goroutines from spawning more work after
// cancellation; callers remain responsible for recording whether the terminal
// lifecycle is stopped, failed, or another final state.
func (api *StreamingAPI) cancelSessionRuntimeWork(sessionID, closeReason string, terminalPhase RuntimePhase) {
	if api == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	log.Printf("[STOP] session=%s begin runtime cancel (reason=%q phase=%s)", sessionID, closeReason, terminalPhase)
	api.markSessionStoppedAs(sessionID, terminalPhase, closeReason)

	api.agentCancelMux.Lock()
	turnCanceled := false
	if cancelFunc, exists := api.agentCancelFuncs[sessionID]; exists {
		cancelFunc()
		delete(api.agentCancelFuncs, sessionID)
		turnCanceled = true
	}
	api.agentCancelMux.Unlock()
	api.pauseNativeGoalForStop(sessionID)
	log.Printf("[STOP] session=%s active turn context canceled=%v", sessionID, turnCanceled)

	api.sessionQueryIDMux.Lock()
	queryIDs := api.sessionQueryIDs[sessionID]
	delete(api.sessionQueryIDs, sessionID)
	api.sessionQueryIDMux.Unlock()

	orchestratorCanceled := 0
	if len(queryIDs) > 0 {
		api.workflowOrchestratorContextMux.Lock()
		for _, queryID := range queryIDs {
			if cancelFunc, exists := api.workflowOrchestratorContexts[queryID]; exists {
				cancelFunc()
				delete(api.workflowOrchestratorContexts, queryID)
				orchestratorCanceled++
			}
		}
		api.workflowOrchestratorContextMux.Unlock()
	}
	// This is the context the workflow step loop and the agent queue
	// actually run under, so zero here with a live run means Stop reached
	// nothing that matters.
	log.Printf("[STOP] session=%s orchestrator contexts: queries=%d canceled=%d", sessionID, len(queryIDs), orchestratorCanceled)

	api.cancelBackgroundAgents(sessionID)
	api.cancelTrackedExecutionsForSession(sessionID)
	api.setSyntheticTurn(sessionID, false)
	api.setSessionBusy(sessionID, false)

	api.pendingMu.Lock()
	// Finished background results remain queued across Stop; only delivery pauses.
	delete(api.completionRetryScheduled, sessionID)
	delete(api.completionRetryBusyAttempts, sessionID)
	api.pendingMu.Unlock()
	api.pendingStartMu.Lock()
	delete(api.pendingStartNotifications, sessionID)
	delete(api.startNotificationRetryScheduled, sessionID)
	api.pendingStartMu.Unlock()
	api.lastQueryMu.Lock()
	delete(api.lastQueryRequests, sessionID)
	api.lastQueryMu.Unlock()

	// Capture provider identity before closing its registration.
	codexRuntime := false
	if session, ok := mcpagent.LookupSession(sessionID); ok {
		if handle := session.Snapshot(); handle != nil {
			codexRuntime = handle.Provider.Provider == "codex-cli"
		}
	}
	closeAllCodingCLISessionsForRuntimeCancel(sessionID, closeReason)
	if codexRuntime && api.eventStore != nil {
		api.eventStore.EndNativeCommandsWithoutResult(sessionID)
	}
	// Stop closes the coding CLI, so nothing can finish the turn it was running: release every
	// marker that says the session is busy, or the next message queues behind a dead turn forever
	// (server B, 2026-09-30: every message after a Stop stayed "queued_for_turn").
	api.endNativeBackground(sessionID, "", "")
	api.releaseStoppedSessionTurnMarkers(sessionID)
	if api.terminalStore == nil {
		return
	}
	closedTmux := make(map[string]struct{})
	for _, snapshot := range api.terminalStore.ListRaw(sessionID) {
		tmuxSession := strings.TrimSpace(snapshot.TmuxSession)
		if tmuxSession == "" {
			continue
		}
		if _, seen := closedTmux[tmuxSession]; !seen {
			if !closeCodingAgentTmuxForRuntimeCancel(tmuxSession, closeReason) {
				log.Printf("[SESSION CANCEL] failed to close tmux %q (owner %s)", tmuxSession, strings.TrimSpace(snapshot.OwnerID))
				continue
			}
			closedTmux[tmuxSession] = struct{}{}
			if registry := api.ensureTerminalLeaseRegistry(); registry != nil {
				registry.MarkClosed(tmuxSession, closeReason, time.Now())
			}
		}
		if snapshot.Active {
			api.terminalStore.MarkFailed(snapshot.TerminalID)
		}
		api.terminalStore.MarkProcessClosed(snapshot.TerminalID, closeReason)
	}
}

// closeAllCodingCLIInteractiveSessionsForOwner tears down the persistent
// tmux-backed coding-CLI session registered under the given owner key, across
// every tmux provider. Each adapter's CloseXxxInteractiveSessionForOwner runs
// its own graceful-then-force shutdown (send an exit sequence, then tmux
// kill-session) and is a no-op when no session is registered for the
// owner, so calling all tmux providers is safe and provider-agnostic.
func closeAllCodingCLIInteractiveSessionsForOwner(owner, reason string) {
	common.RevokeProcessBridgeCredential(owner, "process_disposed")
	llmproviders.CloseCursorCLIInteractiveSessionForOwner(owner, reason)
	llmproviders.CloseCodexCLIInteractiveSessionForOwner(owner, reason)
	llmproviders.CloseClaudeCodeInteractiveSessionForOwner(owner, reason)
	llmproviders.ClosePiCLIInteractiveSessionForOwner(owner, reason)
	llmproviders.CloseMuseCLIInteractiveSessionForOwner(owner, reason)
	llmproviders.CloseAgyCLIInteractiveSessionForOwner(owner, reason)
}

// gracefulCloseCodingCLITmuxByName runs the provider-specific graceful shutdown
// (e.g. claude: "C-u /exit C-m"; codex/cursor/gemini: C-c; muse: tmux
// kill-session -- it has no in-app exit keystroke) plus the adapter's
// file/MCP-lease cleanup for the tmux-backed
// coding CLI identified by its tmux session name. The provider is detected from
// the session-name prefix (set by each adapter's new<Provider>TmuxSessionName).
// This tears the session down by tmux name rather than owner key, so it works
// for workflow sub-agents that registered under a step-execution owner the
// caller can't reconstruct. Returns false when the prefix matches no known
// provider (caller should fall back to a raw kill-session).
func gracefulCloseCodingCLITmuxByName(tmuxName, reason string) bool {
	name := strings.TrimSpace(tmuxName)
	if name == "" {
		return false
	}
	switch {
	case strings.HasPrefix(name, "mlp-claude-code"):
		llmproviders.CloseClaudeCodeInteractiveSessionByTmux(name, reason)
	case strings.HasPrefix(name, "mlp-cursor-cli"):
		llmproviders.CloseCursorCLIInteractiveSessionByTmux(name, reason)
	case strings.HasPrefix(name, "mlp-codex-cli"):
		llmproviders.CloseCodexCLIInteractiveSessionByTmux(name, reason)
	case strings.HasPrefix(name, "mlp-muse-"):
		llmproviders.CloseMuseCLIInteractiveSessionByTmux(name, reason)
	case strings.HasPrefix(name, "agy-int-"):
		llmproviders.CloseAgyCLIInteractiveSessionByTmux(name, reason)
	default:
		return false
	}
	return true
}

// Add endpoint to stop/clear a session
func (api *StreamingAPI) handleStopSession(w http.ResponseWriter, r *http.Request) {
	sessionID := r.Header.Get("X-Session-ID")
	if sessionID == "" {
		http.Error(w, "Session ID required", http.StatusBadRequest)
		return
	}

	if err := api.verifySessionAccess(r, sessionID); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	// An interactive chat can stop its current work without losing the request
	// template needed by /live-input to start the next user turn. Scheduled,
	// triggered, and bot sessions remain terminal even if a caller supplies this
	// option; their stop must not make an internal continuation resumable.
	preserveConversation := r.URL.Query().Get("preserveConversation") == "true"
	if preserveConversation {
		api.activeSessionsMux.RLock()
		session := api.activeSessions[sessionID]
		preserveConversation = session != nil &&
			!isScheduledSessionIdentity(sessionID, session.TriggeredBy) &&
			strings.TrimSpace(session.BotPlatform) == ""
		api.activeSessionsMux.RUnlock()
	}

	// Mark session as stopped FIRST, before any cancellation, so that in-flight
	// goroutines that race with this stop handler will see the flag and bail out
	// instead of re-creating workshop sessions or spawning new CLI processes.
	// See stoppedSessions field comment for the full race condition description.
	api.markSessionStopped(sessionID)
	if isScheduledSession(sessionID) {
		api.markSessionTurnInterrupted(sessionID)
	}

	// Cancel agent execution context if it exists
	api.agentCancelMux.Lock()
	if cancelFunc, exists := api.agentCancelFuncs[sessionID]; exists {
		cancelFunc() // Cancel the agent execution
		delete(api.agentCancelFuncs, sessionID)
		log.Printf("[SESSION DEBUG] Canceled agent execution context for session %s", sessionID)
	}
	api.agentCancelMux.Unlock()
	api.pauseNativeGoalForStop(sessionID)

	// Update active session status to stopped
	api.updateSessionStatus(sessionID, "stopped")
	api.setSessionBusy(sessionID, false)
	api.setSyntheticTurn(sessionID, false)

	// A terminal stop (including closing a streaming tab) discards the registry,
	// so cancel its work first. Preserved interactive conversations can retain
	// work only when the caller has not explicitly requested cancellation.
	if !preserveConversation || r.URL.Query().Get("cancelAgents") == "true" {
		api.cancelBackgroundAgents(sessionID)
		log.Printf("[SESSION DEBUG] Canceled all background agents for session %s", sessionID)
	}

	// Prevent stopped sessions from being revived by queued background completions or
	// synthetic auto-notification turns that reuse the stored agent after stop.
	api.pendingMu.Lock()
	// Finished background results remain queued across Stop; only delivery pauses.
	delete(api.completionRetryScheduled, sessionID)
	delete(api.completionRetryBusyAttempts, sessionID)
	api.pendingMu.Unlock()

	// Clear pending start notifications so they don't leak across stop/restart
	// (pending-start-notifications-leak fix).
	api.pendingStartMu.Lock()
	delete(api.pendingStartNotifications, sessionID)
	delete(api.startNotificationRetryScheduled, sessionID)
	api.pendingStartMu.Unlock()

	if !preserveConversation {
		api.lastQueryMu.Lock()
		delete(api.lastQueryRequests, sessionID)
		api.lastQueryMu.Unlock()

		api.sessionWorkspaceMu.Lock()
		delete(api.sessionWorkspaceFolders, sessionID)
		api.sessionWorkspaceMu.Unlock()
	}

	common.RevokeProcessBridgeCredential(sessionID, "stop")
	api.removeSessionAgent(sessionID)

	api.completionLoopStartedMu.Lock()
	delete(api.completionLoopStarted, sessionID)
	api.completionLoopStartedMu.Unlock()

	if !preserveConversation || r.URL.Query().Get("cancelAgents") == "true" {
		api.bgAgentRegistry.Cleanup(sessionID)
	}
	log.Printf("[SESSION DEBUG] Cleared synthetic-turn state for stopped session %s", sessionID)

	// Close workshop chat sessions for this session — cancels all running step executions.
	// Workshop sessions use context.Background() so they survive agent context cancellation above;
	// we must explicitly call Close() to cancel their step goroutines.
	//
	// Close() → cancelFunc() cascades to all execCtx (step goroutines) → kills Codex CLI
	// processes via exec.CommandContext. It also calls CloseWorkshopGroupSessions() which
	// closes MCP connections for group sessions (session-group-*) and isolated sub-sessions.
	//
	// IMPORTANT: The markSessionStopped() call above prevents in-flight goroutines from
	// re-creating the workshop after we close it here. Without that guard, a racing
	// goroutine could call NewWorkshopChatSession() with a fresh context.Background(),
	// creating orphaned CLI processes that are never canceled. See stoppedSessions comment.
	//
	// Historically we keyed this map by sessionID / "eval-"+sessionID, but some workflow
	// execution paths can drift from those exact keys. So first try direct keys, then scan
	// for any workshop session whose owning mainSessionID matches this session.
	closedWorkshopKeys := map[string]struct{}{}
	workshopKeys := []string{sessionID, "eval-" + sessionID}
	for _, wsKey := range workshopKeys {
		if cached, ok := api.workshopChatSessions.Load(wsKey); ok {
			if ws, ok := cached.(interface{ Close() }); ok {
				ws.Close()
				log.Printf("[SESSION DEBUG] Closed workshop session %q (all step executions canceled)", wsKey)
			}
			api.workshopChatSessions.Delete(wsKey)
			closedWorkshopKeys[wsKey] = struct{}{}
		}
	}
	api.workshopChatSessions.Range(func(key, value interface{}) bool {
		wsKey, ok := key.(string)
		if !ok {
			return true
		}
		if _, alreadyClosed := closedWorkshopKeys[wsKey]; alreadyClosed {
			return true
		}
		ws, ok := value.(interface {
			Close()
			MainSessionID() string
		})
		if !ok || ws.MainSessionID() != sessionID {
			return true
		}
		ws.Close()
		api.workshopChatSessions.Delete(wsKey)
		log.Printf("[SESSION DEBUG] Closed workshop session %q via mainSessionID match for session %s", wsKey, sessionID)
		return true
	})

	// Cancel all workflow orchestrator contexts for this session
	// Since we now use queryID as the key, we need to look up all queryIDs for this session
	api.sessionQueryIDMux.Lock()
	queryIDs := api.sessionQueryIDs[sessionID]
	delete(api.sessionQueryIDs, sessionID) // Clear the mapping
	api.sessionQueryIDMux.Unlock()

	if len(queryIDs) > 0 {
		// Cancel all background agents BEFORE canceling workflow contexts.
		// When workflow contexts are canceled, sub-agent goroutines will eventually
		// fail with "context canceled" and call OnExecutionComplete. Without marking
		// them as canceled first, they'd fire stale AUTO-NOTIFICATION synthetic turns.
		api.cancelBackgroundAgents(sessionID)
		log.Printf("[SESSION DEBUG] Canceled all background agents for session %s (workflow stop)", sessionID)

		api.workflowOrchestratorContextMux.Lock()
		for _, qid := range queryIDs {
			if cancelFunc, exists := api.workflowOrchestratorContexts[qid]; exists {
				cancelFunc() // Cancel this workflow execution
				delete(api.workflowOrchestratorContexts, qid)
				log.Printf("[SESSION DEBUG] Canceled workflow execution %s for session %s", qid, sessionID)
			}
		}
		api.workflowOrchestratorContextMux.Unlock()

		// Remove from active executions registry
		api.activeWorkflowExecutionsMux.Lock()
		for _, qid := range queryIDs {
			delete(api.activeWorkflowExecutions, qid)
		}
		api.activeWorkflowExecutionsMux.Unlock()
		log.Printf("[SESSION DEBUG] Canceled %d workflow execution(s) for session %s", len(queryIDs), sessionID)
	}
	// Whether or not the session still had a query-ID mapping (a Builder chat whose
	// turn was lost does not), the tracker must stop listing it as running: a run
	// left "running" blocks every new Builder chat on the workflow (409
	// workflow_busy) and the workflow tab keeps re-adopting it as the live chat.
	api.cancelTrackedExecutionsForSession(sessionID)

	// Clear workflow objective
	api.workflowObjectiveMux.Lock()
	if _, exists := api.workflowObjectives[sessionID]; exists {
		delete(api.workflowObjectives, sessionID)
		log.Printf("[SESSION DEBUG] Cleared workflow objective for session %s", sessionID)
	}
	api.workflowObjectiveMux.Unlock()

	// Close all MCP sessions (browsers, etc.) associated with this HTTP session immediately.
	// This is safe to call even if the defers in the workflow goroutines haven't fired yet —
	// CloseSession is idempotent, so those defers will be no-ops when they eventually run.
	log.Printf("[SESSION DEBUG] Closing MCP sessions for stopped session %s", sessionID)
	mcpagent.CloseHTTPSession(sessionID)

	// Kill headless browser processes for this session
	api.cleanupBrowserSessions(sessionID)

	// Close any tmux-backed coding-CLI session for this chat. Without this,
	// canceling the Go context above tears down the streaming connection
	// server-side but the CLI process inside the tmux pane keeps running
	// its current turn (LLM calls, shell commands) until it finishes
	// naturally — the user pressed stop but codex/cursor/etc. ran for
	// another 30-60 seconds.
	//
	// Each adapter's CloseXxxInteractiveSessionForOwner implements that
	// CLI's graceful-then-force shutdown sequence (codex/cursor/gemini/
	// claude-code: adapter-specific exit → tmux kill-session). All are
	// no-ops when no session is registered for the owner, so calling all
	// four is safe and provider-agnostic.
	closeReason := "user pressed stop"
	closeAllCodingCLIInteractiveSessionsForOwner(sessionID, closeReason)
	log.Printf("[SESSION DEBUG] Closed any tmux-backed coding-CLI session for stopped session %s", sessionID)
	// The Stop button closes the coding CLI, so nothing can finish the turn it was running:
	// release every marker that says the conversation is busy, or the next message is refused
	// (409) or queued behind a dead turn forever (server B, 2026-09-30: a Muse Code chat).
	// The runtime-cancel path has the same call; this is the one the Stop button takes.
	api.releaseStoppedSessionTurnMarkers(sessionID)

	// The calls above are keyed by the chat / main-agent session ID. Workflow-step
	// sub-agents, however, register their interactive CLI session under the STEP
	// execution-owner ID (e.g. "workflow-step:exec-...:step-name") — not this
	// chat sessionID — so the owner-keyed close above never matches them and
	// their tmux panes orphan: the CLI process keeps running (and keeps holding
	// the workflow's single-session slot, which blocks "new chat" and workflow
	// model changes) long after the user stopped the run. This is provider-wide.
	//
	// When the caller explicitly asked to cancel agents (cancelAgents=true — e.g.
	// the workflow "kill & start new chat" popup, which calls stopSession(sid,
	// true)), enumerate this session's live terminals and tear each sub-agent
	// down by its OWN owner key (graceful, provider-agnostic), plus a guaranteed
	// tmux kill-session backstop for active panes in case the adapter's registry
	// bookkeeping drifted from the terminal store's owner ID.
	if r.URL.Query().Get("cancelAgents") == "true" && api.terminalStore != nil {
		mainOwner := "main:" + sessionID
		for _, snap := range api.terminalStore.ListRaw(sessionID) {
			owner := strings.TrimSpace(snap.OwnerID)
			if owner == "" || owner == sessionID || owner == mainOwner {
				continue // chat / main-agent session already handled above
			}
			tmux := strings.TrimSpace(snap.TmuxSession)
			if tmux == "" {
				continue // non-tmux pane; context cancel above handles it
			}
			// Primary: run the provider's own graceful exit + cleanup, resolved
			// by tmux name so it works even though the sub-agent registered its
			// CLI session under a step-execution owner (not this chat sessionID).
			// The adapter kills the tmux session itself as the final step of that
			// sequence, so a separate kill-session is only needed when no adapter
			// claimed it (e.g. the registry was lost across a server restart).
			if handled := gracefulCloseCodingCLITmuxByName(tmux, closeReason); !handled {
				killCtx, killCancel := context.WithTimeout(context.Background(), terminalTmuxActionTimeout)
				if err := runTerminalTmuxCommand(killCtx, "", "kill-session", "-t", tmux); err != nil {
					log.Printf("[SESSION DEBUG] kill-session %q (owner %s) failed (may already be gone): %v", tmux, owner, err)
				}
				killCancel()
			}
			if snap.Active {
				// Only relabel panes that were still live; leave already completed
				// terminals in their terminal state.
				api.terminalStore.MarkFailed(snap.TerminalID)
			}
			if registry := api.ensureTerminalLeaseRegistry(); registry != nil {
				registry.MarkClosed(tmux, closeReason, time.Now())
			}
			api.terminalStore.MarkProcessClosed(snap.TerminalID, closeReason)
			log.Printf("[SESSION DEBUG] Tore down workflow sub-agent terminal owner=%s tmux=%s active=%v for stopped session %s", owner, tmux, snap.Active, sessionID)
		}
	}

	// Permission state is scoped to the lifetime of the chat session. Keeping it
	// after stop can leak stale workspace roots, secrets, or browser grants into a
	// later session that reuses the same ID.
	workspace.ClearSessionShellConfig(sessionID)

	// Note: Conversation history and orchestrator state are preserved to allow resuming the conversation
	// Use /api/session/clear if you want to clear conversation history

	w.WriteHeader(http.StatusOK)
	w.Write([]byte("Session stopped (conversation history and orchestrator state preserved)"))
}

func (api *StreamingAPI) cancelBackgroundAgents(sessionID string) {
	if api == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	if api.bgAgentRegistry != nil {
		canceled, missingCancel, alreadyDone := api.bgAgentRegistry.CancelAll(sessionID)
		log.Printf("[STOP] session=%s background agents: canceled=%d no_cancel_func=%d already_done=%d",
			sessionID, canceled, missingCancel, alreadyDone)
		if missingCancel > 0 {
			log.Printf("[STOP] session=%s WARNING %d background agent(s) had no cancel func — marked canceled but never told to stop (PLAT-130 shape)",
				sessionID, missingCancel)
		}
	}
}

// cleanupBrowserSessions closes all headless browser processes for a session.
// Must be called whenever a session ends (stop, clear, workflow completion).
func (api *StreamingAPI) cleanupBrowserSessions(sessionID string) {
	tracker := browser.GetSessionTracker()
	workspaceAPIURL := os.Getenv("WORKSPACE_API_URL")
	if workspaceAPIURL == "" {
		workspaceAPIURL = "http://127.0.0.1:8081"
	}
	client := browser.NewClient(workspaceAPIURL)
	// Give back this conversation's tab in a shared Crew/workflow browser even
	// when another conversation opened (and is tracked for) that browser.
	browser.ReleaseSessionTabOwner(sessionID, client)
	cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 15*time.Second)
	browser.ReleaseExtensionConversation(cleanupCtx, sessionID)
	cleanupCancel()
	// Also end helpers this chat (or any other ended chat) left behind (PLAT-662).
	defer browser.ReapLeftoverHelpersAsync()
	if tracker.CountForChat(sessionID) == 0 {
		return
	}
	tracker.CloseAllForChat(sessionID, client)
}

// Add endpoint to clear conversation history for a session
func (api *StreamingAPI) handleClearSession(w http.ResponseWriter, r *http.Request) {
	sessionID := r.Header.Get("X-Session-ID")
	if sessionID == "" {
		http.Error(w, "Session ID required", http.StatusBadRequest)
		return
	}

	// Verify session ownership via the in-memory active sessions map.
	if err := api.verifySessionAccess(r, sessionID); err != nil {
		http.Error(w, "Session not found or access denied", http.StatusNotFound)
		return
	}

	// Clearing a live session would remove its shell permission contract while
	// the agent can still issue tool calls. Stop the session first so cancellation
	// and tmux teardown complete before its guard is discarded.
	if api.sessionHasActiveWork(sessionID) {
		http.Error(w, "Session is still active; stop it before clearing conversation history", http.StatusConflict)
		return
	}

	if err := deleteSessionInstructions(GetUserIDFromContext(r.Context()), sessionID); err != nil {
		http.Error(w, "failed to clear prompt snapshot", http.StatusInternalServerError)
		return
	}

	// Clear conversation and coding-agent resume state guarded by the same
	// mutex used by query/resume paths.
	api.conversationMux.Lock()
	if _, exists := api.conversationHistory[sessionID]; exists {
		delete(api.conversationHistory, sessionID)
		delete(api.resumeHistorySources, sessionID)
		log.Printf("[SESSION DEBUG] Cleared conversation history for session %s", sessionID)
	}
	delete(api.lastWorkshopModeBySession, sessionID)
	delete(api.lastChatPolicyBySession, sessionID)
	delete(api.lastChatPolicyRoleBySession, sessionID)
	delete(api.lastAgentProfileKeyBySession, sessionID)
	delete(api.lastAgentToolsModeBySession, sessionID)
	delete(api.lastWorkflowToolsModeBySession, sessionID)
	delete(api.launchedAgentProfileKeyBySession, sessionID)
	api.conversationMux.Unlock()

	api.restoredConversationPersistMux.Lock()
	delete(api.restoredConversationPersistTargets, sessionID)
	api.restoredConversationPersistMux.Unlock()

	api.removeSessionAgent(sessionID)

	api.workflowOrchestratorsMux.Lock()
	delete(api.workflowOrchestrators, sessionID)
	api.workflowOrchestratorsMux.Unlock()

	api.lastQueryMu.Lock()
	delete(api.lastQueryRequests, sessionID)
	api.lastQueryMu.Unlock()

	api.promptParts.Delete(sessionID)
	retainedLastSidecarFinal.Delete(sessionID)

	// Clear orchestrator state (removed - now stateless)

	// Clear orchestrator instance (legacy removed)

	// Clear workflow objective
	api.workflowObjectiveMux.Lock()
	if _, exists := api.workflowObjectives[sessionID]; exists {
		delete(api.workflowObjectives, sessionID)
		log.Printf("[SESSION DEBUG] Cleared workflow objective for session %s", sessionID)
	}
	api.workflowObjectiveMux.Unlock()

	// Kill headless browser processes for this session
	api.cleanupBrowserSessions(sessionID)
	workspace.ClearSessionShellConfig(sessionID)

	w.WriteHeader(http.StatusOK)
	w.Write([]byte("Session cleared (conversation history and orchestrator state removed)"))
}

func (api *StreamingAPI) sessionHasActiveWork(sessionID string) bool {
	if api == nil || strings.TrimSpace(sessionID) == "" {
		return false
	}
	return api.sessionHasLiveCodingTmux(sessionID) || api.sessionRunsATurn(sessionID)
}

// sessionRunsATurn reports whether a turn is really in flight in the session: an active turn, a tracked execution, a
// busy or synthetic turn, or a running background agent. sessionHasActiveWork also counts a coding CLI pane that is
// merely alive between turns; this does not.
func (api *StreamingAPI) sessionRunsATurn(sessionID string) bool {
	if api == nil || strings.TrimSpace(sessionID) == "" {
		return false
	}
	if api.hasActiveTurnCancel(sessionID) || api.hasRunningTrackedExecutionForSession(sessionID) ||
		api.sessionTurnRunning(sessionID) || api.isSyntheticTurn(sessionID) {
		return true
	}
	return api.bgAgentRegistry != nil && api.bgAgentRegistry.HasRunningAgents(sessionID)
}

// sessionRunsATurnHoldingLane is like sessionRunsATurn for callers that already
// hold sessionInputLaneFor(sessionID) and must not count their own lane lock.
func (api *StreamingAPI) sessionRunsATurnHoldingLane(sessionID string) bool {
	if api == nil || strings.TrimSpace(sessionID) == "" {
		return false
	}
	if api.hasActiveTurnCancel(sessionID) || api.hasRunningTrackedExecutionForSession(sessionID) ||
		api.conversationTurnDispatchPending(sessionID) || api.storedAgentTurnInProgress(sessionID) ||
		api.isSessionBusy(sessionID) || api.isSyntheticTurn(sessionID) {
		return true
	}
	if retained, ok := mcpagent.LookupSession(sessionID); ok && retained.ActiveTurnID() != "" {
		return true
	}
	api.retainedMainTurnsMu.Lock()
	_, retainedRunning := api.retainedMainTurns[sessionID]
	api.retainedMainTurnsMu.Unlock()
	if retainedRunning {
		return true
	}
	return api.bgAgentRegistry != nil && api.bgAgentRegistry.HasRunningAgents(sessionID)
}

// sessionStillWorkingAfterIdleRelease reports whether a session still has active work once an idle one has been let
// go. A chat keeps its coding CLI pane alive between turns, which counts as active work; with no turn in flight that
// pane is closed here (what the app's stop does before it closes or deletes) and a pane tmux no longer has is retired.
// Closing a tab and deleting a project use it, so neither is refused for an idle chat (PLAT-819, PLAT-837).
func (api *StreamingAPI) sessionStillWorkingAfterIdleRelease(sessionID string) bool {
	if !api.sessionHasActiveWork(sessionID) {
		return false
	}
	api.retireMissingTerminalPanes(sessionID)
	if api.sessionHasActiveWork(sessionID) && !api.sessionRunsATurn(sessionID) {
		closeCodingCLIAndReleaseTurnMarkers(sessionID, "chat closed")
		api.retireMissingTerminalPanes(sessionID)
	}
	return api.sessionHasActiveWork(sessionID)
}

// releaseStoppedSessionTurnMarkers clears what still marks a stopped session as running a turn:
// the retained coding-agent session's active turn (its CLI was just closed), the retained-main-turn
// record, and the durable queue entry of the turn that was running (claimed, never finished). Turns
// still waiting in the queue are kept: they run, in order, when the person sends their next message.
func (api *StreamingAPI) releaseStoppedSessionTurnMarkers(sessionID string) {
	if api == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	api.retainedMainTurnsMu.Lock()
	_, retainedTurn := api.retainedMainTurns[sessionID]
	watchCancel := api.retainedMainTurnWatchCancels[sessionID]
	executionIDs := append([]string{api.retainedMainTurnExecutionIDs[sessionID]}, api.retainedMainTurnPendingExecutionIDs[sessionID]...)
	for _, id := range executionIDs {
		delete(api.retainedMainTurnCanonicalIDs, id)
	}
	delete(api.retainedMainTurns, sessionID)
	delete(api.retainedMainTurnExecutionIDs, sessionID)
	delete(api.retainedMainTurnPendingExecutionIDs, sessionID)
	delete(api.retainedMainTurnWatchCancels, sessionID)
	delete(api.retainedMainTurnCompletionEmitted, sessionID)
	api.retainedMainTurnsMu.Unlock()
	if watchCancel != nil {
		watchCancel()
	}
	for _, id := range executionIDs {
		api.completeTrackedExecution(id, trackedExecutionStatusCanceled, "coding-agent session stopped", nil)
	}
	if retained, ok := mcpagent.LookupSession(sessionID); ok && retained != nil && retained.ActiveTurnID() != "" {
		if err := retained.Close(); err != nil {
			log.Printf("[STOP] session=%s could not close the retained session: %v", sessionID, err)
		} else {
			log.Printf("[STOP] session=%s released the retained session's active turn", sessionID)
		}
	}
	if retainedTurn {
		api.setSessionBusy(sessionID, false)
		log.Printf("[STOP] session=%s released the retained main turn record", sessionID)
	}
	if dropped := api.dropStartedConversationTurns(sessionID); dropped > 0 {
		log.Printf("[STOP] session=%s dropped %d claimed queue entr%s of the stopped turn", sessionID, dropped, map[bool]string{true: "y", false: "ies"}[dropped == 1])
	}
}

// runningServerAPI is the server's API, set when it starts. Code that has no API handle (the access
// and runtime-configuration changes below) uses it to release busy markers; nil (tests, CLI tools)
// means only the CLI is closed.
var runningServerAPI *StreamingAPI

// closeCodingCLIAndReleaseTurnMarkers closes a chat's coding CLI on purpose (its access or runtime
// configuration changed) and clears what marks the conversation busy. A turn that was running in
// that CLI can no longer finish, so leaving its markers made every later message queue behind it.
func closeCodingCLIAndReleaseTurnMarkers(sessionID, reason string) {
	closeAllCodingCLIInteractiveSessionsForOwner(sessionID, reason)
	// The next turn may start a new native conversation (fresh chat, program or account change): it gets the
	// When-others-ask line again, because that line names the asker and holds the owner's rule.
	forgetWhenOthersAskSent(sessionID)
	// The new CLI's prompt takes the Team's shared agents afresh.
	forgetSharedAgentsSession(sessionID)
	if runningServerAPI != nil {
		runningServerAPI.releaseStoppedSessionTurnMarkers(sessionID)
	}
}

// stoppedTurnSettleWait gives the provider's own end-of-turn reader time to settle a stopped turn first.
var stoppedTurnSettleWait = 4 * time.Second

// settleStoppedTurnWithNoOwner ends a turn the chat still shows as running after Stop when nothing is left to end it:
// no Go turn, no watched retained turn, yet the server's turn state is still open (a Muse chat showed "Braiding" for
// hours after Stop). It records an interrupted end with no reply, as the retained settle does, so every screen
// returns to Ready; the browser only shows it.
func (api *StreamingAPI) settleStoppedTurnWithNoOwner(sessionID string) {
	time.Sleep(stoppedTurnSettleWait)
	if api == nil || api.eventStore == nil {
		return
	}
	api.agentCancelMux.Lock()
	_, hasGoTurn := api.agentCancelFuncs[sessionID]
	api.agentCancelMux.Unlock()
	if hasGoTurn {
		return
	}
	// A retained turn still open after the provider had its chance to end it has no one left to end it (a Codex
	// follow-up turn nothing watched kept the chat "working" through 15 Stops). Stop releases it.
	if api.retainedMainTurnTracked(sessionID) {
		api.releaseStoppedSessionTurnMarkers(sessionID)
		api.emitInterruptedTurnEnd(sessionID, "stop_retained_turn")
		api.setSessionBusy(sessionID, false)
		api.updateSessionStatus(sessionID, "completed")
		log.Printf("[SESSION STOP] settled session=%s outcome=interrupted reason=retained_turn_unfinished_after_stop", sessionID)
		return
	}
	if !api.eventStore.TurnInProgress(sessionID) {
		return
	}
	api.emitInterruptedTurnEnd(sessionID, "stop_no_owner")
	api.setSessionBusy(sessionID, false)
	api.updateSessionStatus(sessionID, "completed")
	log.Printf("[SESSION STOP] settled session=%s outcome=interrupted reason=no_turn_owner_after_stop", sessionID)
}

// emitInterruptedTurnEnd preserves received partial prose and records Stop, never a successful final answer.
func (api *StreamingAPI) emitInterruptedTurnEnd(sessionID, source string) {
	now := time.Now()
	completion := unifiedevents.NewUnifiedCompletionEvent("coding_agent", "retained", "", "", "completed", 0, 1)
	completion.SessionID = sessionID
	completion.Metadata["source"] = source
	completion.Metadata["execution_kind"] = "main_agent"
	completion.Metadata["scope"] = "main_agent"
	completion.Metadata[mcpagent.RetainedTurnOutcomeMetadataKey] = "interrupted"
	completion.Metadata["final_response_missing"] = true
	completion.Metadata["stopped"] = source != "app_restart"
	// Preserve only the platform's current main-chat stream, never CLI transcript
	// recovery or terminal screenshots. Incomplete/pruned prefixes stay unavailable.
	prefix, _ := api.eventStore.StreamingPrefix(sessionID)
	if partial := events.StreamingPrefixText(prefix); partial != "" {
		completion.Metadata["partial_response"] = partial
	}
	api.eventStore.AddEvent(sessionID, events.Event{
		ID:            fmt.Sprintf("stop-no-owner-completion-%d", now.UnixNano()),
		Type:          "unified_completion",
		Timestamp:     now,
		SessionID:     sessionID,
		ExecutionID:   "main:" + sessionID,
		ExecutionKind: "main_agent",
		Data:          &unifiedevents.AgentEvent{Type: unifiedevents.EventType("unified_completion"), Timestamp: now, SessionID: sessionID, Data: completion},
	})
	end := &unifiedevents.StreamingEndEvent{
		BaseEventData: unifiedevents.BaseEventData{Timestamp: now, Metadata: map[string]interface{}{"kind": "terminal", "source": source}},
		FinishReason:  "interrupted",
	}
	api.eventStore.AddEvent(sessionID, events.Event{
		ID:            fmt.Sprintf("stop-no-owner-stream-end-%d", now.UnixNano()),
		Type:          "streaming_end",
		Timestamp:     now,
		SessionID:     sessionID,
		ExecutionID:   "main:" + sessionID,
		ExecutionKind: "main_agent",
		Data:          &unifiedevents.AgentEvent{Type: unifiedevents.StreamingEnd, Timestamp: now, SessionID: sessionID, Data: end},
	})
}

// settleStoredTurnForOwner ends a turn that only the chat's stored events still show (the live session table is empty
// after a restart). It acts only for the chat's recorded owner, and only when the stored events show a turn open.
func (api *StreamingAPI) settleStoredTurnForOwner(r *http.Request, sessionID string) bool {
	if api == nil || api.eventStore == nil {
		return false
	}
	caller := strings.TrimSpace(GetUserIDFromContext(r.Context()))
	owner, err := api.eventStore.DurableChatOwner(sessionID)
	if err != nil || strings.TrimSpace(owner) == "" || caller == "" || owner != caller {
		return false
	}
	api.pauseNativeGoalForStop(sessionID)
	api.cancelUsageLimitRecovery(sessionID, "stopped_after_restart")
	if !api.eventStore.PersistedTurnOpen(sessionID) {
		log.Printf("[SESSION STOP] cancel-turn session=%s: no live session and the stored events show no open turn", sessionID)
		return true
	}
	api.emitInterruptedTurnEnd(sessionID, "stop_after_restart")
	log.Printf("[SESSION STOP] settled session=%s outcome=interrupted reason=stored_turn_after_restart", sessionID)
	return true
}

const pendingTurnStopTTL = 2 * time.Minute

func (api *StreamingAPI) holdPendingTurnStop(sessionID string) {
	api.pendingTurnStopsMu.Lock()
	defer api.pendingTurnStopsMu.Unlock()
	if api.pendingTurnStops == nil {
		api.pendingTurnStops = map[string]time.Time{}
	}
	api.pendingTurnStops[sessionID] = time.Now()
}

// takePendingTurnStop reports (and clears) a Stop held for this session's starting turn.
func (api *StreamingAPI) takePendingTurnStop(sessionID string) bool {
	api.pendingTurnStopsMu.Lock()
	defer api.pendingTurnStopsMu.Unlock()
	at, ok := api.pendingTurnStops[sessionID]
	delete(api.pendingTurnStops, sessionID)
	return ok && time.Since(at) <= pendingTurnStopTTL
}

func (api *StreamingAPI) clearPendingTurnStop(sessionID string) {
	api.pendingTurnStopsMu.Lock()
	delete(api.pendingTurnStops, sessionID)
	api.pendingTurnStopsMu.Unlock()
}

// cancelTurnRefusalDetail says which check refused a Stop (a Windows report could not tell a chat missing from the
// live list from one live under another user, or one with no stored owner): IDs and booleans only.
func (api *StreamingAPI) cancelTurnRefusalDetail(r *http.Request, sessionID string) string {
	caller := strings.TrimSpace(GetUserIDFromContext(r.Context()))
	live, liveUser := false, ""
	api.activeSessionsMux.RLock()
	if session, ok := api.activeSessions[sessionID]; ok && session != nil {
		live, liveUser = true, session.UserID
	}
	api.activeSessionsMux.RUnlock()
	owner, ownerErr := "", ""
	if api.eventStore != nil {
		stored, err := api.eventStore.DurableChatOwner(sessionID)
		owner = strings.TrimSpace(stored)
		if err != nil {
			ownerErr = err.Error()
		}
	}
	check := "not_live"
	switch {
	case !api.crewSessionCanControl(r, sessionID):
		check = "not_tab_owner"
	case live:
		check = "user_mismatch"
	}
	return fmt.Sprintf("check=%s caller=%s live=%t live_user=%s stored_owner=%s owner_error=%q", check, caller, live, liveUser, owner, ownerErr)
}
