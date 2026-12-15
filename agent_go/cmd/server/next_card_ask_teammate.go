package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
)

// Asking a teammate in the chat (#8206 step 2, approved 15 Dec): an agent asks a teammate the way it asks its own
// person, with one high-priority ```next card, adding "for":"<name>". The server sends that teammate the question
// (only its text and choices) on the same request record the Team uses, so it reaches them on another Mac too. They
// answer from their Needs you list, or in the chat when it is shared with them, and the answer lands in the chat as
// a message. There is no expiry: the question closes when it is answered, dismissed, or replaced by the agent's
// next reply.

// cardTeammateAsk is one chat's open question to a teammate.
type cardTeammateAsk struct {
	Owner   string `json:"owner"`
	EventID string `json:"event_id"`
	For     string `json:"for"`
	Inbox   string `json:"inbox"`
}

var (
	cardAsksMu sync.Mutex
	cardAsks   map[string]cardTeammateAsk // session -> open ask; persisted next to the next-card state
)

const cardAskSubmissionPrefix = "card-"

var cardAsksPath = func() (string, error) {
	p, err := nextCardDismissedPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(p), "next-card-teammate-asks.json"), nil
}

func loadCardAsksLocked() {
	if cardAsks != nil {
		return
	}
	cardAsks = map[string]cardTeammateAsk{}
	if path, err := cardAsksPath(); err == nil {
		if raw, err := os.ReadFile(path); err == nil {
			_ = json.Unmarshal(raw, &cardAsks)
		}
	}
}

func saveCardAsksLocked() {
	path, err := cardAsksPath()
	if err != nil {
		return
	}
	raw, _ := json.Marshal(cardAsks)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err == nil {
		err = fsutil.WriteFileAtomic(path, raw, 0o600)
	}
	if err != nil {
		log.Printf("[CHAT] event=ask_person_save_failed err=%v", err)
	}
}

func openCardAsk(sessionID string) (cardTeammateAsk, bool) {
	cardAsksMu.Lock()
	defer cardAsksMu.Unlock()
	loadCardAsksLocked()
	a, ok := cardAsks[sessionID]
	return a, ok
}

func setCardAsk(sessionID string, a *cardTeammateAsk) {
	cardAsksMu.Lock()
	defer cardAsksMu.Unlock()
	loadCardAsksLocked()
	if a == nil {
		delete(cardAsks, sessionID)
	} else {
		cardAsks[sessionID] = *a
	}
	saveCardAsksLocked()
}

// inboxCore is the inbox's own ID, so a Mac's network address and the server's plain ID compare equal.
func inboxCore(inbox string) string {
	if i := strings.LastIndex(inbox, "inbox-"); i >= 0 {
		return inbox[i:]
	}
	return strings.TrimSpace(inbox)
}

// cardAskCaller is the chat as the asking agent, as the Team sees it.
func cardAskCaller(ctx context.Context, owner, sessionID string) (triggerLinkCaller, string, bool) {
	tab, ok := chatContextTabForSession(ctx, owner, sessionID)
	if !ok {
		return triggerLinkCaller{}, "", false
	}
	caller := desktopTaskCaller(tab.Record)
	caller.Label = firstNonEmptyTrimmed(tab.Identity.Name, tab.Record.Title, "Agent")
	caller.Chat.OwnerID = owner
	return caller, crewResourceProjectID(tab.Record.ConversationKey), true
}

// clearCardFor turns a card back into a question for the chat's own person (its For named them, or nobody could be
// asked), so it raises their Pick as usual.
func (api *StreamingAPI) clearCardFor(sessionID string, card *apicontract.RuntimeNextCard, reason string) {
	plain := cloneNextCard(card)
	plain.For = ""
	if setActiveNextCard(sessionID, plain, "ask_person_"+reason) {
		api.observeRuntimeSnapshot(sessionID)
		api.publishSessionChanged(sessionID)
	}
}

// askTeammateFromCard sends a high card's question to the teammate it names. It runs once per card (the submission ID
// is the card's reply event), off the turn's path.
func (api *StreamingAPI) askTeammateFromCard(sessionID, owner string, card *apicontract.RuntimeNextCard) {
	if card == nil || card.For == "" || card.EventID == "" || owner == "" {
		return
	}
	if a, ok := openCardAsk(sessionID); ok && a.EventID == card.EventID {
		return
	}
	if _, worker := workerTurnOf(sessionID); worker || isSoloOwnerTarget(card.For, owner) {
		reason := "own_person"
		if worker {
			reason = "worker"
		}
		log.Printf("[CHAT] event=ask_person session=%s for=%q outcome=own_person reason=%s", sessionID, card.For, reason)
		api.clearCardFor(sessionID, card, reason)
		return
	}
	ctx, cancel := context.WithTimeout(context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: owner, Username: owner}), 30*time.Second)
	defer cancel()
	caller, project, ok := cardAskCaller(ctx, owner, sessionID)
	if !ok {
		log.Printf("[CHAT] event=ask_person session=%s for=%q outcome=refused reason=no_chat", sessionID, card.For)
		api.clearCardFor(sessionID, card, "no_chat")
		return
	}
	// The teammate sees only the question and its choices. A choice longer than a button is listed in the text, and
	// they answer with a note.
	message, buttons := card.Question, []any{}
	for _, opt := range card.Options {
		if len([]rune(opt.Text)) > 24 {
			buttons = nil
			break
		}
		buttons = append(buttons, opt.Text)
	}
	if buttons == nil {
		lines := []string{card.Question, ""}
		for i, opt := range card.Options {
			lines = append(lines, fmt.Sprintf("%d. %s", i+1, opt.Text))
		}
		message = strings.Join(lines, "\n")
	}
	args := map[string]any{"target": "person:" + card.For, "message": message, "title": agentTaskOneLine(card.Question), "submission_id": cardAskSubmissionPrefix + card.EventID, "expires_in": personNeedNever}
	if len(buttons) > 0 {
		args["buttons"] = buttons
	}
	if len([]rune(card.Question)) > agentTaskTitleMax {
		delete(args, "title")
	}
	out, handled, err := api.agentTeamToolSend(ctx, owner, caller, args)
	inbox, _ := out["inbox_id"].(string)
	if !handled || err != nil || inbox == "" {
		reason := "not_sent"
		if err != nil {
			reason = err.Error()
		}
		log.Printf("[CHAT] event=ask_person project=%s session=%s for=%q outcome=refused reason=%q", project, sessionID, card.For, reason)
		api.clearCardFor(sessionID, card, "refused")
		return
	}
	setCardAsk(sessionID, &cardTeammateAsk{Owner: owner, EventID: card.EventID, For: card.For, Inbox: inbox})
	log.Printf("[CHAT] event=ask_person project=%s session=%s for=%q high=true alert=needs_you outcome=sent inbox=%s event_id=%s buttons=%d", project, sessionID, card.For, inboxCore(inbox), card.EventID, len(buttons))
}

// closeCardAsk withdraws the chat's open question to a teammate (replaced by the agent's next reply, or dismissed).
func (api *StreamingAPI) closeCardAsk(sessionID, keepEventID, reason string) {
	a, ok := openCardAsk(sessionID)
	if !ok || (keepEventID != "" && a.EventID == keepEventID) {
		return
	}
	setCardAsk(sessionID, nil)
	go func() {
		ctx, cancel := context.WithTimeout(context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: a.Owner, Username: a.Owner}), 30*time.Second)
		defer cancel()
		caller, _, found := cardAskCaller(ctx, a.Owner, sessionID)
		if !found {
			log.Printf("[NEEDS_YOU] event=closed session=%s for=%q reason=%s outcome=no_chat", sessionID, a.For, reason)
			return
		}
		note := "No longer needed: the agent moved on in its chat."
		if reason == "dismissed" {
			note = "No longer needed: dismissed in the chat."
		}
		var err error
		if strings.HasPrefix(a.Inbox, "network:") {
			_, err = api.desktopAgentNetworkMessage(ctx, a.Owner, caller, a.Inbox, desktopAgentNetworkRequest{Message: note, Status: "done", SubmissionID: "card-done-" + a.EventID})
		} else {
			_, _, err = api.agentTeamToolSend(ctx, a.Owner, caller, map[string]any{"inbox_id": a.Inbox, "status": "done", "message": note})
		}
		log.Printf("[NEEDS_YOU] event=closed session=%s for=%q inbox=%s reason=%s ok=%t", sessionID, a.For, inboxCore(a.Inbox), reason, err == nil)
	}()
}

// cardAskAnswered clears the chat's card when the teammate's answer arrives as a message from that request.
func (api *StreamingAPI) cardAskAnswered(sessionID string, meta map[string]interface{}) bool {
	a, ok := openCardAsk(sessionID)
	if !ok {
		return false
	}
	inbox, _ := meta["agent_message_inbox"].(string)
	if inbox == "" || inboxCore(inbox) != inboxCore(a.Inbox) {
		return false
	}
	setCardAsk(sessionID, nil)
	api.resolveNextCard(sessionID, a.EventID, "answered")
	if setActiveNextCard(sessionID, nil, "answered") {
		go func() {
			api.observeRuntimeSnapshot(sessionID)
			api.publishSessionChanged(sessionID)
		}()
	}
	log.Printf("[NEEDS_YOU] event=answered via=list session=%s for=%q inbox=%s", sessionID, a.For, inboxCore(a.Inbox))
	return true
}

// logCardAskAnswer records a teammate answering a question asked in a chat from their list, and whether that chat is
// shared with them (in_audience; unknown when the chat lives on another machine).
func (api *StreamingAPI) logCardAskAnswer(ctx context.Context, c agentConversation, person, choice string) {
	asker := c.Endpoints[0]
	inAudience := "unknown"
	if asker.Session != "" {
		if chat := api.notifyChatFor(ctx, notifyJob{session: asker.Session, owner: asker.UserID}); chat.found {
			inAudience = fmt.Sprintf("%t", api.notifyCanSee(ctx, person, chat, asker.Session))
		}
	}
	log.Printf("[NEEDS_YOU] event=answered via=list inbox=%s session=%s person=%s in_audience=%s dismissed=%t", inboxCore(c.ID), asker.Session, person, inAudience, choice == crewWorkDismissButton)
}
