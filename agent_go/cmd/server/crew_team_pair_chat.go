package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// Live multiplayer chat ("Chat together", #4863): lets permitted teammates send text messages directly into an owner's
// live chat (running on the owner's Mac via relay, or server workspace for online projects) and cancel their own queued
// message. Owner-only actions (approving commands/hooks, Vault secrets, model/mode/settings, stopping a running turn,
// editing history, archiving/deleting) stay refused on separate owner-only routes.

const crewPairChatMaxBytes = 32 << 10

// crewPairChatPrompt stamps the verified teammate sender onto the model-facing turn without injecting when_others_ask
// limits (owner decision 29 Nov, #4863: limits stay for unattended side asks, not live pairing).
func crewPairChatPrompt(senderName, message string) string {
	senderName = strings.TrimSpace(senderName)
	if senderName == "" {
		senderName = "A teammate"
	}
	return "[Teammate message from " + senderName + " in your shared chat — reply directly in this chat]\n\n" + strings.TrimSpace(message)
}

func crewPairChatOwnerOnlySlash(message string) bool {
	trimmed := strings.TrimSpace(message)
	if !strings.HasPrefix(trimmed, "/") {
		return false
	}
	cmd := strings.ToLower(strings.Fields(trimmed)[0])
	switch cmd {
	case "/compact", "/clear", "/reset", "/model", "/settings", "/limits", "/login", "/logout", "/permissions":
		return true
	}
	return false
}

type crewPairAdmitted struct {
	team       crewTeam
	agent      crewTeamRegisteredAgent
	ownerID    string
	ownerName  string
	senderID   string
	senderName string
}

func admitCrewPairChat(r *http.Request, project, agentID string) (crewPairAdmitted, int, string, string) {
	claims := GetUserFromContext(r.Context())
	if !crewChatWebsiteClaims(claims) {
		return crewPairAdmitted{}, http.StatusForbidden, "chat_signin_required", "Sign in through the app or website to message in this chat."
	}
	caller := claims.UserID
	if !crewTeamAccountActive(caller) {
		return crewPairAdmitted{}, http.StatusForbidden, "account_inactive", "Your account is not active on this server."
	}
	t, err := readCrewTeam(project)
	if err != nil || !t.On || !t.member(caller) {
		return crewPairAdmitted{}, http.StatusForbidden, "team_forbidden", "This Team is not available to you."
	}
	a, ok := t.Agents[agentID]
	if !ok || a.ID == "" {
		return crewPairAdmitted{}, http.StatusNotFound, "agent_not_found", "This agent is no longer available in the Team."
	}
	owner := a.OwnerID
	if maker := crewTeamProjectMaker(owner); maker != "" {
		owner = maker
	}
	if !crewTeamAccountActive(owner) {
		return crewPairAdmitted{}, http.StatusForbidden, "owner_inactive", "This agent's owner is no longer active."
	}
	ownerName := firstNonEmptyTrimmed(crewPersonShortName(owner), owner)
	if caller == owner {
		return crewPairAdmitted{}, http.StatusBadRequest, "own_agent", "Use your own message box for your own agent."
	}
	if a.Kind == "terminal" {
		return crewPairAdmitted{}, http.StatusForbidden, "pair_unsupported", "Chat together is not available for terminal agents. Ask it on the side instead."
	}
	if !a.InTeam || !a.Rule.chosen(caller) {
		return crewPairAdmitted{}, http.StatusForbidden, "chat_not_shared", ownerName + " stopped sharing this chat with you. Ask " + ownerName + " to share it again."
	}
	if !crewChatShareWritable(a.Rule.ChatShare) {
		if crewChatShareReadable(a.Rule.ChatShare) {
			return crewPairAdmitted{}, http.StatusForbidden, "chat_not_writable", ownerName + " changed sharing to Full chat. You can still read live and use Quick answer or Ask on the side."
		}
		return crewPairAdmitted{}, http.StatusForbidden, "chat_private", crewChatPrivateLine(owner)
	}
	senderName := firstNonEmptyTrimmed(crewPersonShortName(caller), claims.Username, caller)
	return crewPairAdmitted{team: t, agent: a, ownerID: owner, ownerName: ownerName, senderID: caller, senderName: senderName}, 0, "", ""
}

func crewPairMacSocket(t crewTeam, project, ownerID string) *crewMacSocket {
	if ownerID == t.OwnerID {
		b, err := crewroot.ReadSync(project)
		if err != nil || b == nil || b.Side != "server" || b.Editing != "local" || b.PendingAction != "" {
			return nil
		}
		return crewMacSocketFor(ownerID, project, b.PairID)
	}
	if pair, ok := t.memberMac(ownerID); ok {
		return crewMacSocketFor(ownerID, project, pair)
	}
	return nil
}

// handleCrewTeamPairSend is POST /api/crew-teams/{project}/pair-send.
// Accepts {agent_id, message, submission_id} ONLY — never model, mode, approval or setting overrides.
func (api *StreamingAPI) handleCrewTeamPairSend(w http.ResponseWriter, r *http.Request) {
	if IsLocalMode() {
		externalError(w, http.StatusConflict, "server_only", "Chat together runs through your company server.")
		return
	}
	project := strings.TrimSpace(mux.Vars(r)["project"])
	var in struct {
		AgentID      string `json:"agent_id"`
		Message      string `json:"message"`
		SubmissionID string `json:"submission_id,omitempty"`
	}
	decoder := json.NewDecoder(io.LimitReader(r.Body, crewPairChatMaxBytes+4096))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&in); err != nil {
		externalError(w, http.StatusBadRequest, "invalid_request", "Write a message to send in this chat.")
		return
	}
	msg := strings.TrimSpace(in.Message)
	if msg == "" {
		externalError(w, http.StatusBadRequest, "empty_message", "Write a message first.")
		return
	}
	if len(msg) > crewPairChatMaxBytes {
		externalError(w, http.StatusBadRequest, "message_too_long", "Keep your message shorter.")
		return
	}
	admitted, status, code, reason := admitCrewPairChat(r, project, strings.TrimSpace(in.AgentID))
	if status != 0 {
		externalError(w, status, code, reason)
		return
	}
	if crewPairChatOwnerOnlySlash(msg) {
		externalError(w, http.StatusForbidden, "owner_only_action", "Only "+admitted.ownerName+" can run that command or change settings in this chat. Send a normal message or ask "+admitted.ownerName+" here.")
		return
	}
	submissionID := strings.TrimSpace(in.SubmissionID)
	if submissionID == "" {
		submissionID = "pair-" + uuid.NewString()
	}
	log.Printf("[CREW_PAIR] project=%s agent=%s sender=%s owner=%s place=%s event=send", project, admitted.agent.ID, logUsernameForUserID(admitted.senderID), logUsernameForUserID(admitted.ownerID), admitted.agent.Place)

	if admitted.agent.Place == "mac" {
		sock := crewPairMacSocket(admitted.team, project, admitted.ownerID)
		if sock == nil {
			externalError(w, http.StatusServiceUnavailable, "mac_offline", admitted.ownerName+"'s Mac is offline. You can read the saved copy or use Quick answer; messaging here resumes when "+admitted.ownerName+"'s Mac is back online.")
			return
		}
		tab := admitted.agent.Tab
		if tab == macDefaultTab {
			tab = ""
		}
		ctx, cancel := context.WithTimeout(r.Context(), 55*time.Second)
		defer cancel()
		res, _, err := sock.command(ctx, project, crewChatCall{
			ID:           uuid.NewString(),
			Operation:    "pair_send",
			Tab:          tab,
			Message:      msg,
			SubmissionID: submissionID,
			Caller:       admitted.senderID,
			SenderName:   admitted.senderName,
		})
		if err != nil {
			externalError(w, http.StatusGatewayTimeout, "mac_timeout", admitted.ownerName+"'s Mac did not respond. Check the chat before sending again.")
			return
		}
		writeCrewChatResult(w, res)
		return
	}

	// Online (server) project: dispatch against the owner's existing conversation record, stamped with verified sender.
	doc, err := defaultProductConversationRegistryStore().loadDocument(r.Context(), productConversationRegistryPath(admitted.ownerID))
	if err != nil {
		externalError(w, http.StatusConflict, "chat_unavailable", "This chat is unavailable right now.")
		return
	}
	rec, ok := doc.Entries[productConversationRegistryEntryKey(crewProfileID, admitted.agent.ChatKey)]
	if !ok || strings.TrimSpace(rec.SessionID) == "" {
		externalError(w, http.StatusConflict, "chat_not_started", "Ask "+admitted.ownerName+" to open this chat first.")
		return
	}
	attribution := map[string]interface{}{
		"source":          "team_pair",
		"sender_label":    admitted.senderName,
		"sender_kind":     "teammate",
		"sender_user_id":  admitted.senderID,
		"display_content": msg,
	}
	payload, _ := json.Marshal(AgentProfileChatRequest{
		Message:         crewPairChatPrompt(admitted.senderName, msg),
		DeliveryMode:    "queue",
		ConversationKey: admitted.agent.ChatKey,
	})
	ownerClaims := &UserClaims{UserID: admitted.ownerID, Username: admitted.ownerID}
	ctx := context.WithValue(r.Context(), UserContextKey, ownerClaims)
	ctx = context.WithValue(ctx, deliveredAgentMessageKey{}, attribution)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "/api/agent-profiles/work/query", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Session-ID", rec.SessionID)
	req.Header.Set("Idempotency-Key", submissionID)
	req = mux.SetURLVars(req, map[string]string{"id": crewProfileID})
	api.handleAgentProfileChatQuery(w, req)
}

type crewPairQueuedRow struct {
	ID          string `json:"id"`
	Message     string `json:"message"`
	SenderLabel string `json:"sender_label"`
	CanCancel   bool   `json:"can_cancel"`
	Started     bool   `json:"started,omitempty"`
}

func (api *StreamingAPI) crewPairQueuedMessages(ctx context.Context, ownerID, sessionID, viewerID string) []crewPairQueuedRow {
	turns, err := api.readConversationTurnQueue(ctx, ownerID)
	if err != nil {
		return []crewPairQueuedRow{}
	}
	out := []crewPairQueuedRow{}
	for _, turn := range turns {
		if turn.UserID != ownerID || turn.SessionID != sessionID {
			continue
		}
		meta := queuedTurnDisplayAttribution(sessionID, turn)
		src, _ := meta["source"].(string)
		senderLabel, _ := meta["sender_label"].(string)
		senderID, _ := meta["sender_user_id"].(string)
		text, _ := meta["display_content"].(string)
		if strings.TrimSpace(text) == "" {
			text = turn.Request.Query
		}
		if strings.TrimSpace(senderLabel) == "" {
			senderLabel = firstNonEmptyTrimmed(crewPersonShortName(ownerID), "Owner")
		}
		canCancel := src == "team_pair" && senderID != "" && senderID == viewerID && turn.StartedAt == nil && !turn.Steering
		out = append(out, crewPairQueuedRow{
			ID:          turn.ID,
			Message:     strings.TrimSpace(text),
			SenderLabel: senderLabel,
			CanCancel:   canCancel,
			Started:     turn.StartedAt != nil,
		})
	}
	return out
}

func (api *StreamingAPI) cancelOwnPairQueuedMessage(ctx context.Context, ownerID, sessionID, callerID, messageID string) (int, error) {
	if strings.TrimSpace(callerID) == "" || strings.TrimSpace(messageID) == "" {
		return http.StatusBadRequest, fmt.Errorf("choose a queued message to cancel")
	}
	lock := productConversationRegistryMutex(conversationTurnQueuePath(ownerID))
	lock.Lock()
	defer lock.Unlock()
	turns, err := api.readConversationTurnQueue(ctx, ownerID)
	if err != nil {
		return http.StatusServiceUnavailable, fmt.Errorf("cannot read queued messages")
	}
	for i, turn := range turns {
		if turn.ID != messageID || turn.UserID != ownerID || turn.SessionID != sessionID {
			continue
		}
		meta := queuedTurnDisplayAttribution(sessionID, turn)
		if meta["source"] != "team_pair" || meta["sender_user_id"] != callerID {
			return http.StatusForbidden, fmt.Errorf("you can only cancel your own queued messages")
		}
		if turn.StartedAt != nil {
			return http.StatusConflict, fmt.Errorf("this message has already started; only the owner can stop a running turn")
		}
		turns = append(turns[:i], turns[i+1:]...)
		if err := api.writeConversationTurnQueue(ctx, ownerID, turns); err != nil {
			return http.StatusServiceUnavailable, fmt.Errorf("could not cancel queued message")
		}
		log.Printf("[CREW_PAIR] event=queued_cancelled session=%s sender=%s message=%s", sessionID, logUsernameForUserID(callerID), messageID)
		return http.StatusOK, nil
	}
	return http.StatusNotFound, fmt.Errorf("queued message not found")
}

// handleCrewTeamPairQueue is GET /api/crew-teams/{project}/pair-queue?agent_id=<id>.
func (api *StreamingAPI) handleCrewTeamPairQueue(w http.ResponseWriter, r *http.Request) {
	if IsLocalMode() {
		externalJSON(w, map[string]any{"messages": []crewPairQueuedRow{}})
		return
	}
	project := strings.TrimSpace(mux.Vars(r)["project"])
	agentID := strings.TrimSpace(r.URL.Query().Get("agent_id"))
	admitted, status, code, reason := admitCrewPairChat(r, project, agentID)
	if status != 0 {
		externalError(w, status, code, reason)
		return
	}
	if admitted.agent.Place == "mac" {
		sock := crewPairMacSocket(admitted.team, project, admitted.ownerID)
		if sock == nil {
			externalJSON(w, map[string]any{"messages": []crewPairQueuedRow{}})
			return
		}
		tab := admitted.agent.Tab
		if tab == macDefaultTab {
			tab = ""
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		res, _, err := sock.command(ctx, project, crewChatCall{ID: uuid.NewString(), Operation: "pair_queue", Tab: tab, Caller: admitted.senderID})
		if err != nil {
			externalJSON(w, map[string]any{"messages": []crewPairQueuedRow{}})
			return
		}
		writeCrewChatResult(w, res)
		return
	}
	doc, err := defaultProductConversationRegistryStore().loadDocument(r.Context(), productConversationRegistryPath(admitted.ownerID))
	if err != nil {
		externalJSON(w, map[string]any{"messages": []crewPairQueuedRow{}})
		return
	}
	rec, ok := doc.Entries[productConversationRegistryEntryKey(crewProfileID, admitted.agent.ChatKey)]
	if !ok || strings.TrimSpace(rec.SessionID) == "" {
		externalJSON(w, map[string]any{"messages": []crewPairQueuedRow{}})
		return
	}
	externalJSON(w, map[string]any{"messages": api.crewPairQueuedMessages(r.Context(), admitted.ownerID, rec.SessionID, admitted.senderID)})
}

// handleCrewTeamPairCancelQueued is DELETE /api/crew-teams/{project}/pair-queue/{message_id}?agent_id=<id>.
func (api *StreamingAPI) handleCrewTeamPairCancelQueued(w http.ResponseWriter, r *http.Request) {
	if IsLocalMode() {
		externalError(w, http.StatusConflict, "server_only", "Chat together runs through your company server.")
		return
	}
	project := strings.TrimSpace(mux.Vars(r)["project"])
	messageID := strings.TrimSpace(mux.Vars(r)["message_id"])
	agentID := strings.TrimSpace(r.URL.Query().Get("agent_id"))
	admitted, status, code, reason := admitCrewPairChat(r, project, agentID)
	if status != 0 {
		externalError(w, status, code, reason)
		return
	}
	if admitted.agent.Place == "mac" {
		sock := crewPairMacSocket(admitted.team, project, admitted.ownerID)
		if sock == nil {
			externalError(w, http.StatusServiceUnavailable, "mac_offline", admitted.ownerName+"'s Mac is offline.")
			return
		}
		tab := admitted.agent.Tab
		if tab == macDefaultTab {
			tab = ""
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		res, _, err := sock.command(ctx, project, crewChatCall{ID: uuid.NewString(), Operation: "pair_cancel_queued", Tab: tab, Caller: admitted.senderID, Message: messageID})
		if err != nil {
			externalError(w, http.StatusGatewayTimeout, "mac_timeout", admitted.ownerName+"'s Mac did not respond.")
			return
		}
		writeCrewChatResult(w, res)
		return
	}
	doc, err := defaultProductConversationRegistryStore().loadDocument(r.Context(), productConversationRegistryPath(admitted.ownerID))
	if err != nil {
		externalError(w, http.StatusNotFound, "not_found", "Queued message not found.")
		return
	}
	rec, ok := doc.Entries[productConversationRegistryEntryKey(crewProfileID, admitted.agent.ChatKey)]
	if !ok || strings.TrimSpace(rec.SessionID) == "" {
		externalError(w, http.StatusNotFound, "not_found", "Queued message not found.")
		return
	}
	codeStatus, err := api.cancelOwnPairQueuedMessage(r.Context(), admitted.ownerID, rec.SessionID, admitted.senderID, messageID)
	if err != nil {
		externalError(w, codeStatus, "cancel_refused", err.Error())
		return
	}
	externalJSON(w, map[string]any{"cancelled": true, "message_id": messageID})
}
