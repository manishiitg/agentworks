package server

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Remote Control chats in a Team (#8241, owner 15 Dec, D1–D5). A Remote Control session is an ordinary chat row on
// its person's Mac: the Mac lists it with its other tabs and relays Pair typing, Stop, approvals and Team asks onto it
// through the same calls as any Mac chat. The server never holds the claude.ai login (D1) and shows no separate
// "Remote Control" concept. What the server adds here: one log line per link and status change, so a report can be
// explained from the log, the Pair hold while the Mac is off, and the asker's "waiting to approve" line (D4).

// crewRCLink is what the Mac said about one row that carries a Remote Control session.
type crewRCLink struct {
	Session   string
	MatchedBy string
}

// crewRCConversations maps owner/project/conversation to its Remote Control link, from the Mac's last tab list.
var crewRCConversations sync.Map

// noteCrewRCLinks reads the two Remote Control fields from a Mac's tab list (server log only, never shown) and logs
// each link once.
func noteCrewRCLinks(person, project string, body []byte) {
	var rows []struct {
		IsDefaultAgent  bool   `json:"is_default_agent"`
		ConversationID  string `json:"conversation_id"`
		ConversationKey string `json:"conversation_key"`
		ClaudeSession   string `json:"claude_session"`
		MatchedBy       string `json:"matched_by"`
	}
	if json.Unmarshal(body, &rows) != nil {
		return
	}
	for _, row := range rows {
		session := strings.TrimSpace(row.ClaudeSession)
		if session == "" || row.ConversationID == "" {
			continue
		}
		tab := macDefaultTab
		if !row.IsDefaultAgent {
			_, id, ok := strings.Cut(row.ConversationKey, codeChatSideMarker)
			if !ok {
				continue
			}
			tab = id
		}
		matched := firstNonEmptyTrimmed(row.MatchedBy, "new")
		crewRCConversations.Store(person+"/"+project+"/"+row.ConversationID, crewRCLink{Session: session, MatchedBy: matched})
		logOnChange("rc_link|"+project+"|"+person+"|"+tab, "[CREW_TEAM] event=rc_session_linked project=%s person=%s tab=%s session=%s matched_by=%s",
			project, logUsernameForUserID(person), tab, session, matched)
	}
}

// logCrewRCStatus logs a Remote Control row's status when it changes (running, waiting or idle).
func logCrewRCStatus(owner, project, conversation, state string) {
	v, ok := crewRCConversations.Load(owner + "/" + project + "/" + conversation)
	if !ok {
		return
	}
	link := v.(crewRCLink)
	logOnChange("rc_status|"+owner+"|"+project+"|"+conversation, "[CREW_TEAM] event=rc_status project=%s person=%s conversation=%s session=%s state=%s",
		project, logUsernameForUserID(owner), conversation, link.Session, state)
}

const crewPairHeldOperation = "pair_send"

// crewPairHeldPerson is whose Mac holds the chat, as the held-message queue keys it: "" for the Crew owner's Mac.
func crewPairHeldPerson(admitted crewPairAdmitted) string {
	if admitted.ownerID == admitted.team.OwnerID {
		return ""
	}
	return admitted.ownerID
}

// holdCrewPairSend keeps a paired teammate's message while the chat owner's Mac is off (#8241, D1: messages queue,
// no server-side login). It is delivered as the same pair_send, with the same submission id, when the Mac is back.
func holdCrewPairSend(project string, admitted crewPairAdmitted, call crewChatCall) error {
	raw, err := json.Marshal(call)
	if err != nil {
		return err
	}
	args, _ := json.Marshal(map[string]string{"sender_id": admitted.senderID})
	full := false
	_, err = updateCrewMacWaiting(project, func(s *crewMacWaitingState) {
		if slices.ContainsFunc(s.Waiting, func(w crewMacWaitingMessage) bool {
			return w.Operation == crewPairHeldOperation && w.SubmissionID == call.SubmissionID && w.AgentID == admitted.agent.ID
		}) {
			return
		}
		count := 0
		for _, w := range s.Waiting {
			if heldSender(w.Args) == admitted.senderID {
				count++
			}
		}
		if count >= crewMacHeldPerSender {
			full = true
			return
		}
		s.Waiting = append(s.Waiting, crewMacWaitingMessage{ID: uuid.NewString(), Operation: crewPairHeldOperation, AgentID: admitted.agent.ID, Tab: call.Tab,
			Caller: admitted.senderID, Message: call.Message, SubmissionID: call.SubmissionID, Args: args, Call: raw,
			At: time.Now().UTC().Format(time.RFC3339Nano), Person: crewPairHeldPerson(admitted)})
	})
	if full {
		log.Printf("[CREW_PAIR] event=pair_held project=%s agent=%s sender=%s outcome=refused reason=held_cap", project, admitted.agent.ID, logUsernameForUserID(admitted.senderID))
		return errCrewMacHeldFull
	}
	if err != nil {
		log.Printf("[CREW_PAIR] event=pair_held project=%s agent=%s sender=%s outcome=refused reason=save_failed", project, admitted.agent.ID, logUsernameForUserID(admitted.senderID))
		return err
	}
	log.Printf("[CREW_PAIR] event=pair_held project=%s agent=%s sender=%s owner=%s submission=%s reason=mac_off", project, admitted.agent.ID,
		logUsernameForUserID(admitted.senderID), logUsernameForUserID(admitted.ownerID), call.SubmissionID)
	return nil
}

// heldPairSendAllowed rechecks a held Pair message: the sender must still be paired with that chat.
func heldPairSendAllowed(project string, held crewMacWaitingMessage, sender string) (allowed, permanent bool) {
	t, err := readCrewTeam(project)
	if err != nil {
		return false, false
	}
	if _, ok := t.Agents[held.AgentID]; !ok {
		return false, true
	}
	if t.pairAllows(held.AgentID, sender, time.Now().UTC()) {
		return true, false
	}
	return false, true
}

// crewPairHeldRows are the Pair messages waiting for this chat's Mac, as its Queue shows them.
func crewPairHeldRows(project, agentID, viewer string) []crewPairQueuedRow {
	out := []crewPairQueuedRow{}
	s, err := readCrewMacWaiting(project)
	if err != nil {
		return out
	}
	for _, w := range s.Waiting {
		if w.Operation != crewPairHeldOperation || w.AgentID != agentID {
			continue
		}
		out = append(out, crewPairQueuedRow{ID: w.ID, Message: sanitizeCrewPairQueuedMessage(w.Message),
			SenderLabel: firstNonEmptyTrimmed(crewPersonShortName(w.Caller), w.Caller), CanCancel: w.Caller == viewer})
	}
	return out
}

// cancelCrewPairHeld removes the caller's own held Pair message.
func cancelCrewPairHeld(project, agentID, caller, id string) (int, error) {
	found, own := false, false
	_, err := updateCrewMacWaiting(project, func(s *crewMacWaitingState) {
		s.Waiting = slices.DeleteFunc(s.Waiting, func(w crewMacWaitingMessage) bool {
			if w.ID != id || w.Operation != crewPairHeldOperation || w.AgentID != agentID {
				return false
			}
			found, own = true, w.Caller == caller
			return own
		})
	})
	switch {
	case err != nil:
		return http.StatusServiceUnavailable, fmt.Errorf("could not cancel queued message")
	case !found:
		return http.StatusNotFound, fmt.Errorf("queued message not found")
	case !own:
		log.Printf("[CREW_PAIR] event=queued_cancel project=%s agent=%s sender=%s outcome=refused reason=not_own", project, agentID, logUsernameForUserID(caller))
		return http.StatusForbidden, fmt.Errorf("you can only cancel your own queued messages")
	}
	log.Printf("[CREW_PAIR] event=queued_cancelled project=%s agent=%s sender=%s message=%s held=true", project, agentID, logUsernameForUserID(caller), id)
	return http.StatusOK, nil
}

// crewAskWaitingApprovalLine is what a Team asker sees while the chat waits for a tool approval: only its person or
// a paired person may approve (D4), never the asker.
func crewAskWaitingApprovalLine(person string) string {
	return "Waiting for " + shareOwnerLabel(person) + " to approve."
}
