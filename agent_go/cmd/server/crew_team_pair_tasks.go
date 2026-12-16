package server

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

// Running background work in a paired chat (#6280): the sub-agents and background commands the chat's owner sees
// above the message box, sent to a teammate pairing on it. Anyone pairing may stop one (owner decision, 7 Dec: anyone
// pairing may answer the chat's cards and stop its turn); the Stop runs as the chat's own background-work Stop.
// Removing a line from the list stays with the owner, and a sub-agent's own conversation is not part of what pairing
// reads (the subagent route is the owner's only), so the reply says both are off for the teammate.

const crewPairTaskIDMaxBytes = 256

type crewPairTasksReply struct {
	Items []SessionBackgroundWorkItem `json:"items"`
	// CanDismiss: the teammate may remove a line from the list (×). The owner keeps that.
	CanDismiss bool `json:"can_dismiss"`
	// CanOpenConversation: the teammate may open a sub-agent's own conversation. Pairing does not read it.
	CanOpenConversation bool `json:"can_open_conversation"`
}

// crewPairTaskItems is what a pairing teammate is shown of the chat's running work: every item, with the chat's own
// can_stop. Inspect opens an owner-only route, so its target is left out.
func crewPairTaskItems(items []SessionBackgroundWorkItem) []SessionBackgroundWorkItem {
	out := make([]SessionBackgroundWorkItem, 0, len(items))
	for _, item := range items {
		item.Inspection = nil
		out = append(out, item)
	}
	return out
}

// handleCrewTeamPairTasks is GET /api/crew-teams/{project}/pair-tasks?agent_id=<id>: the chat's running background
// work for a teammate pairing on it, on the server or from the owner's Mac. Admission is the same as Pair send.
func (api *StreamingAPI) handleCrewTeamPairTasks(w http.ResponseWriter, r *http.Request) {
	empty := crewPairTasksReply{Items: []SessionBackgroundWorkItem{}}
	if IsLocalMode() {
		externalJSON(w, empty)
		return
	}
	project := strings.TrimSpace(mux.Vars(r)["project"])
	agentID := strings.TrimSpace(r.URL.Query().Get("agent_id"))
	viewer := GetUserIDFromContext(r.Context())
	logKey := "pair_tasks|" + project + "|" + agentID + "|" + viewer
	started := time.Now()
	admitted, status, code, reason := admitCrewPairChat(r, project, agentID)
	if status != 0 {
		logOnChange(logKey, "[CREW_PAIR] event=pair_tasks_refused project=%s agent=%s teammate=%s reason=%s", project, agentID, logUsernameForUserID(viewer), code)
		externalError(w, status, code, reason)
		return
	}
	admitDone := time.Now()
	shown := func(items []SessionBackgroundWorkItem, source string) {
		defer func() {
			recordCrewPairTiming("pair_tasks", project, agentID, admitted.agent.Place, source, admitDone.Sub(started), time.Since(admitDone), time.Since(started))
		}()
		reply := crewPairTasksReply{Items: crewPairTaskItems(items)}
		stoppable := 0
		for _, item := range reply.Items {
			if item.CanStop {
				stoppable++
			}
		}
		logOnChange(logKey, "[CREW_PAIR] event=pair_tasks project=%s agent=%s teammate=%s owner=%s place=%s source=%s shown=%d stoppable=%d", project, admitted.agent.ID, logUsernameForUserID(admitted.senderID), logUsernameForUserID(admitted.ownerID), admitted.agent.Place, source, len(reply.Items), stoppable)
		externalJSON(w, reply)
	}
	if admitted.agent.Place == "mac" {
		sock := crewPairMacSocket(admitted.team, project, admitted.ownerID)
		if sock == nil {
			shown(nil, "mac_offline")
			return
		}
		tab := admitted.agent.Tab
		if tab == macDefaultTab {
			tab = ""
		}
		ctx, cancel := context.WithTimeout(r.Context(), crewPairMacPollWait)
		defer cancel()
		res, _, err := sock.command(ctx, project, crewChatCall{ID: uuid.NewString(), Operation: "pair_tasks", Tab: tab, Caller: admitted.senderID})
		if err != nil {
			shown(nil, "mac_timeout")
			return
		}
		var payload struct {
			Items []SessionBackgroundWorkItem `json:"items"`
		}
		// An older Mac app does not know pair_tasks; the teammate sees no lines until it updates.
		if res.Status != http.StatusOK || json.Unmarshal(res.Body, &payload) != nil {
			shown(nil, "mac_unsupported")
			return
		}
		shown(payload.Items, "mac")
		return
	}
	doc, err := defaultProductConversationRegistryStore().loadDocument(r.Context(), productConversationRegistryPath(admitted.ownerID))
	if err != nil {
		shown(nil, "chat_unavailable")
		return
	}
	rec, ok := doc.Entries[productConversationRegistryEntryKey(crewProfileID, admitted.agent.ChatKey)]
	if !ok || strings.TrimSpace(rec.SessionID) == "" {
		shown(nil, "chat_not_started")
		return
	}
	shown(api.sessionBackgroundWork(rec.SessionID), "server")
}

// crewPairStopTask stops one running sub-agent or background command of the paired chat for an admitted teammate,
// as the chat's own background-work Stop. Every call writes one pair_bg_stop line with its outcome.
func (api *StreamingAPI) crewPairStopTask(w http.ResponseWriter, r *http.Request, project string, admitted crewPairAdmitted, task string) {
	done := func(status int, outcome, code, message string) {
		log.Printf("[CREW_PAIR] event=pair_bg_stop project=%s agent=%s teammate=%s owner=%s place=%s task=%s outcome=%s reason=%s", project, admitted.agent.ID, logUsernameForUserID(admitted.senderID), logUsernameForUserID(admitted.ownerID), admitted.agent.Place, task, outcome, code)
		if status != http.StatusOK {
			externalError(w, status, code, message)
			return
		}
		externalJSON(w, map[string]any{"stopped": true, "id": task})
	}
	if admitted.agent.Place == "mac" {
		sock := crewPairMacSocket(admitted.team, project, admitted.ownerID)
		if sock == nil {
			done(http.StatusServiceUnavailable, "refused", "mac_offline", admitted.ownerName+"'s Mac is offline. This works again when "+admitted.ownerName+"'s Mac is back online.")
			return
		}
		tab := admitted.agent.Tab
		if tab == macDefaultTab {
			tab = ""
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		res, _, err := sock.command(ctx, project, crewChatCall{ID: uuid.NewString(), Operation: "pair_stop_task", Tab: tab, Caller: admitted.senderID, SenderName: admitted.senderName, Message: task})
		if err != nil {
			done(http.StatusGatewayTimeout, "refused", "mac_timeout", admitted.ownerName+"'s Mac did not respond. Check the chat before trying again.")
			return
		}
		if res.Status != http.StatusOK {
			log.Printf("[CREW_PAIR] event=pair_bg_stop project=%s agent=%s teammate=%s owner=%s place=mac task=%s outcome=refused reason=mac_status_%d", project, admitted.agent.ID, logUsernameForUserID(admitted.senderID), logUsernameForUserID(admitted.ownerID), task, res.Status)
			writeCrewChatResult(w, res)
			return
		}
		done(http.StatusOK, "stopped", "none", "")
		return
	}
	doc, err := defaultProductConversationRegistryStore().loadDocument(r.Context(), productConversationRegistryPath(admitted.ownerID))
	if err != nil {
		done(http.StatusConflict, "refused", "chat_unavailable", "This chat is unavailable right now.")
		return
	}
	rec, ok := doc.Entries[productConversationRegistryEntryKey(crewProfileID, admitted.agent.ChatKey)]
	if !ok || strings.TrimSpace(rec.SessionID) == "" {
		done(http.StatusConflict, "refused", "chat_not_started", "Ask "+admitted.ownerName+" to open this chat first.")
		return
	}
	if !api.stopSessionBackgroundWorkItem(rec.SessionID, task) {
		done(http.StatusNotFound, "refused", "not_running", "This task has already finished.")
		return
	}
	done(http.StatusOK, "stopped", "none", "")
}
