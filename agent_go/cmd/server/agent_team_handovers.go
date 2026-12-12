package server

import (
	"context"
	"fmt"
	"log"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// Handover status (#7449 phase 2, owner approved 12 Dec). A handover is a request to a person (agent_team_requests.go)
// sent with Start with my agent / Not now. Its request message carries one record whose status the server decides:
//
//	waiting -> working (the receiver pressed Start with my agent) -> blocked / done (the receiver's agent posts its
//	progress in its own thread) ; not_now (the receiver's reason) ; done -> working (the sender sent it back as still
//	broken) ; closed (the sender pressed Looks good, or took it back).
//
// Replies from either side are steps on the same record, shown on both sides' cards. There is no separate task list:
// tracking stays in the project's issue tracker (owner, 19 Nov).
const (
	handoverWaiting = "waiting"
	handoverWorking = "working"
	handoverBlocked = "blocked"
	handoverDone    = "done"
	handoverNotNow  = "not_now"
	handoverClosed  = "closed"
)

// The handover's own buttons, beyond the card's Start with my agent / Not now. The same names work from chat and MCP
// (work_answer button=...).
const (
	handoverReplyButton       = "Reply"
	handoverLooksGoodButton   = "Looks good"
	handoverStillBrokenButton = "Still broken"
	handoverTakeBackButton    = "Take it back"
	handoverHandOnButton      = "Hand to someone else" // opens the Hand off window on the sender's side; never sent here
)

const (
	handoverNoteMax   = 600
	handoverStepsKeep = 24
	handoverListMax   = 10
)

type agentHandover struct {
	Status        string              `json:"status"`
	Note          string              `json:"note,omitempty"`
	Helper        string              `json:"helper,omitempty"`
	HelperID      string              `json:"helper_id,omitempty"`
	HelperAddress string              `json:"helper_address,omitempty"`
	SuggestID     string              `json:"suggest_id,omitempty"`
	Rounds        int                 `json:"rounds,omitempty"`
	UpdatedAt     time.Time           `json:"updated_at"`
	Steps         []agentHandoverStep `json:"steps,omitempty"`
}

type agentHandoverStep struct {
	At   time.Time `json:"at"`
	Who  string    `json:"who"`  // sender, receiver or agent (the receiver's agent)
	Kind string    `json:"kind"` // sent, started, reply, not_now, working, blocked, done, sent_back, closed, taken_back
	Note string    `json:"note,omitempty"`
}

func handoverClip(text string) string {
	text = strings.TrimSpace(text)
	if r := []rune(text); len(r) > handoverNoteMax {
		text = strings.TrimSpace(string(r[:handoverNoteMax-1])) + "…"
	}
	return text
}

// next returns a copy with one more step: a stored message shares its record with the committed snapshot, so it is
// never changed in place.
func (h agentHandover) next(now time.Time, who, kind, note string) *agentHandover {
	h.Steps = append(slices.Clone(h.Steps), agentHandoverStep{At: now, Who: who, Kind: kind, Note: handoverClip(note)})
	if len(h.Steps) > handoverStepsKeep {
		h.Steps = append([]agentHandoverStep{h.Steps[0]}, h.Steps[len(h.Steps)-handoverStepsKeep+1:]...)
	}
	h.UpdatedAt = now
	return &h
}

func newAgentHandover(now time.Time) *agentHandover {
	return agentHandover{Status: handoverWaiting}.next(now, "sender", "sent", "")
}

// handoverAction names a press: reply, looks_good, still_broken, take_back; "" for any other button.
func handoverAction(button string) string {
	b := strings.ToLower(strings.TrimRight(strings.TrimSpace(button), ".…"))
	switch b {
	case "reply":
		return "reply"
	case "looks good":
		return "looks_good"
	case "still broken", "send back", "send it back":
		return "still_broken"
	case "take it back", "take back":
		return "take_back"
	}
	return ""
}

// handoverMove is the one rule for who may do what from which status, and where it goes. role is sender or receiver
// (a person handing work to themself is both); the receiver's agent posts progress with role agent.
func handoverMove(status, role, action string) (string, bool) {
	switch role + "/" + action {
	case "receiver/start":
		return handoverWorking, status == handoverWaiting
	case "receiver/not_now":
		return handoverNotNow, status == handoverWaiting
	case "receiver/reply", "sender/reply":
		return status, status != handoverClosed
	case "sender/looks_good":
		return handoverClosed, status == handoverDone
	case "sender/still_broken":
		return handoverWorking, status == handoverDone
	case "sender/take_back":
		return handoverClosed, status != handoverClosed && status != handoverDone
	case "agent/" + handoverWorking, "agent/" + handoverBlocked, "agent/" + handoverDone:
		return action, status == handoverWorking || status == handoverBlocked || status == handoverDone
	}
	return status, false
}

// handoverRoles: what this person is to the handover thread (the sender owns the asking agent).
func handoverRoles(c agentConversation, person string) (sender, receiver bool) {
	return c.Endpoints[0].UserID == person, c.Endpoints[1].UserID == person
}

var handoverTryRe = regexp.MustCompile(`(?i)not mine[,.;:]?\s*try\s+([^\n.;,!?]+)`)

// handoverSuggest reads "Not mine, try <name>" from a Not now reason: the teammate the sender can hand it to instead.
func handoverSuggest(t crewTeam, reason, receiver string) string {
	m := handoverTryRe.FindStringSubmatch(reason)
	if m == nil {
		return ""
	}
	id, err := crewWorkNeedFor(t, strings.TrimSpace(m[1]))
	if err != nil || id == receiver {
		return ""
	}
	return id
}

func logHandoverStatus(project, id, by, from, to string) {
	if from != to {
		log.Printf("[TEAM_HANDOVER] event=status project=%s handover=%s by=%s from=%s to=%s", project, id, by, from, to)
	}
}

// handoverThread finds a Team's handover by its id (its request message) in a store being changed.
func handoverThread(s *agentMessageStore, project, id string) *agentConversation {
	for i := range s.Conversations {
		c := &s.Conversations[i]
		if len(c.Messages) > 0 && c.Messages[0].ID == id && c.Messages[0].Handover != nil && c.Endpoints[1].Kind == agentTeamPersonKind && c.Endpoints[1].ID == project {
			return c
		}
	}
	return nil
}

// isAgentHandover reports whether id is a handover in this Team.
func isAgentHandover(ctx context.Context, project, id string) bool {
	s, err := readAgentMessageSnapshot(ctx)
	if err != nil || strings.TrimSpace(id) == "" {
		return false
	}
	return handoverThread(&s, project, strings.TrimSpace(id)) != nil
}

// tellAsker adds a notice from the person's side to a closed request thread; it reaches and wakes the asking agent.
// Untagged notices after the answer never reopen the request (agentTaskLatestReply).
func tellAsker(s *agentMessageStore, c *agentConversation, now time.Time, submission, text string) {
	c.Next++
	m := agentMessage{ID: "msg-" + uuid.NewString(), Sequence: c.Next, From: 1, SentAt: now, Submission: submission, MessageType: "notification", Text: text}
	agentTeamDeliveryFor(s, c, &m)
	c.Messages = append(c.Messages, m)
}

// handoverAct is a person's press on a handover: Reply, Looks good, Still broken or Take it back, from the card, chat or
// MCP (work_answer). Start with my agent and Not now are answers to the request (answerAgentPersonRequest).
func (api *StreamingAPI) handoverAct(ctx context.Context, t crewTeam, person, id, button, comment string) (map[string]any, error) {
	action := handoverAction(button)
	if action == "" && strings.TrimSpace(button) == "" && strings.TrimSpace(comment) != "" {
		action = "reply"
	}
	comment = strings.TrimSpace(comment)
	refuse := func(reason string, err error) (map[string]any, error) {
		log.Printf("[TEAM_HANDOVER] event=%s outcome=refused reason=%s project=%s handover=%s person=%s", firstNonEmptyTrimmed(action, "press"), reason, t.ProjectID, id, person)
		return nil, err
	}
	if len([]rune(comment)) > agentPersonCommentMax {
		return refuse("note_too_long", fmt.Errorf("Keep the note under %d characters", agentPersonCommentMax))
	}
	if (action == "reply" || action == "still_broken") && comment == "" {
		return refuse("no_note", fmt.Errorf("Write the note to send with %s", button))
	}
	agentMessageMu.Lock()
	s, err := readAgentMessageStore(ctx)
	if err != nil {
		agentMessageMu.Unlock()
		return nil, err
	}
	c := handoverThread(&s, t.ProjectID, id)
	if c == nil {
		agentMessageMu.Unlock()
		return refuse("not_found", fmt.Errorf("No handover %s here. Your handovers are listed by work_brief", id))
	}
	request := c.Messages[0]
	before := request.Handover.Status
	sender, receiver := handoverRoles(*c, person)
	role := ""
	to, ok := "", false
	for _, r := range []struct {
		name string
		is   bool
	}{{"sender", sender}, {"receiver", receiver}} {
		if r.is && !ok {
			if to, ok = handoverMove(before, r.name, action); ok {
				role = r.name
			}
		}
	}
	if !ok {
		agentMessageMu.Unlock()
		switch {
		case !sender && !receiver:
			return refuse("not_yours", crewWorkRefusal{"not_for_you", "This handover is between other people, so only they can answer it"})
		case action != "reply" && !sender:
			return refuse("not_sender", crewWorkRefusal{"not_for_you", "Only the person who handed this over can do that"})
		}
		return refuse("status_"+before, crewWorkRefusal{"not_waiting", handoverStatusRefusal(before, action)})
	}
	now := time.Now().UTC()
	kind := map[string]string{"reply": "reply", "looks_good": "closed", "still_broken": "sent_back", "take_back": "taken_back"}[action]
	h := request.Handover.next(now, role, kind, comment)
	h.Status = to
	switch action {
	case "looks_good":
		h.Note = "Looks good"
	case "still_broken":
		h.Note, h.Rounds = handoverClip(comment), h.Rounds+1
	case "take_back":
		h.Note = "Taken back"
	}
	c.Messages[0].Handover = h
	labels := crewTeamPersonLabels(t)
	senderName, receiverName := labels[c.Endpoints[0].UserID], labels[c.Endpoints[1].UserID]
	withdrawn := false
	if action == "take_back" && before == handoverWaiting {
		// The receiver's Needs-you card goes away, as when the asking agent withdraws it.
		if state, _ := agentTaskState(*c, request, now); state == "open" {
			c.Next++
			c.Messages = append(c.Messages, agentMessage{ID: "msg-" + uuid.NewString(), Sequence: c.Next, From: 0, SentAt: now, Submission: "withdraw-" + request.ID, MessageType: "notification", ReplyStatus: "done", TaskReplyTo: request.ID, Delivery: "delivered", DeliveredAt: now, Text: "Taken back by " + firstNonEmptyTrimmed(senderName, "the sender") + "."})
			withdrawn = true
		}
	}
	if action == "looks_good" && strings.TrimSpace(request.Ref) != "" {
		tellAsker(&s, c, now, fmt.Sprintf("looks-good-%s-%d", request.ID, now.UnixNano()), fmt.Sprintf("Your person checked %q: looks good, and the handover is closed. Close its tracker issue (%s) now if it is still open, with a one-line note.", request.Title, request.Ref))
	}
	conversation := *c
	err = saveAgentMessageStore(ctx, s)
	agentMessageMu.Unlock()
	if err != nil {
		return nil, err
	}
	logHandoverStatus(t.ProjectID, request.ID, role, before, to)
	if withdrawn {
		notifyCancelPhoneFallback(conversation.Endpoints[1].UserID, notifyTeamNeedSession(t.ProjectID, request.ID), "withdrawn")
	}
	out := map[string]any{"answer": firstNonEmptyTrimmed(button, handoverReplyButton), "delivered": true, "status": to}
	forwarded, forwardErr := false, error(nil)
	switch {
	case action == "still_broken":
		forwarded, forwardErr = true, api.handoverToHelper(ctx, t, conversation, h, fmt.Sprintf("%s checked it and sent it back as still broken:\n\n%s\n\nPick it up again from this note. Post your progress here as before: status=in_progress, status=blocked (what you need), status=done (with the proof).", senderName, comment), true)
		out["note"] = "Sent back to " + receiverName + "."
	case action == "reply" && role == "sender" && (before == handoverWorking || before == handoverBlocked || before == handoverDone) && h.HelperAddress != "":
		forwarded, forwardErr = true, api.handoverToHelper(ctx, t, conversation, h, fmt.Sprintf("%s replied about this handover:\n\n%s\n\nCarry on from it, and post your progress here as before.", senderName, comment), true)
		out["note"] = "Sent to " + receiverName + " and their agent. It shows on the card for both of you."
	case action == "take_back" && (before == handoverWorking || before == handoverBlocked) && h.HelperAddress != "":
		forwarded, forwardErr = true, api.handoverToHelper(ctx, t, conversation, h, fmt.Sprintf("%s took this handover back (%q). Stop working on it; nothing more is needed.", senderName, request.Title), false)
		out["note"] = "Taken back. " + receiverName + "'s agent is told to stop."
	case action == "take_back":
		out["note"] = "Taken back."
	case action == "looks_good":
		out["note"] = "Closed."
		if request.Ref != "" {
			out["note"] = "Closed. Your agent closes the tracker issue."
		}
	default:
		out["note"] = "Sent. It shows on the card for both of you."
	}
	if forwardErr != nil {
		out["delivered"] = false
		out["note"] = "Saved on the card, but " + firstNonEmptyTrimmed(h.Helper, receiverName+"'s agent") + " can't be reached right now."
	}
	event := map[string]string{"reply": "reply", "looks_good": "looks_good", "still_broken": "sent_back", "take_back": "taken_back"}[action]
	log.Printf("[TEAM_HANDOVER] event=%s project=%s handover=%s sender=%s receiver=%s by=%s from=%s to=%s note_chars=%d forwarded=%t outcome=%s", event, t.ProjectID, request.ID, conversation.Endpoints[0].UserID, conversation.Endpoints[1].UserID, role, before, to, len([]rune(comment)), forwarded, func() string {
		if forwardErr != nil {
			return "forward_failed"
		}
		return "ok"
	}())
	agentTeamRequestChanged(t)
	api.kickAgentMessages(conversation.ID)
	return out, nil
}

func handoverStatusRefusal(status, action string) string {
	switch {
	case status == handoverClosed:
		return "That handover is already closed"
	case action == "looks_good" || action == "still_broken":
		return "That works once it is done; it is " + strings.ReplaceAll(status, "_", " ") + " now"
	case action == "take_back" && status == handoverDone:
		return "It is done: press Looks good, or Still broken with what's wrong"
	}
	return "That handover is " + strings.ReplaceAll(status, "_", " ") + " now"
}

// handoverToHelper passes the sender's note to the receiver's agent working on it, in the thread it started in, as
// the receiver's own Team panel did at the start (the receiver chose that agent with Start with my agent).
func (api *StreamingAPI) handoverToHelper(ctx context.Context, t crewTeam, c agentConversation, h *agentHandover, text string, expectsReply bool) error {
	request := c.Messages[0]
	receiver := c.Endpoints[1].UserID
	name := firstNonEmptyTrimmed(c.Endpoints[1].Label, shareOwnerLabel(receiver))
	ctx = context.WithValue(context.WithoutCancel(ctx), UserContextKey, &UserClaims{UserID: receiver})
	target, err := crewTeamBridgeTarget(ctx, receiver, h.HelperAddress)
	if err != nil {
		log.Printf("[TEAM_HANDOVER] event=forwarded outcome=refused reason=helper_unreachable project=%s handover=%s person=%s helper=%s", t.ProjectID, request.ID, receiver, h.HelperID)
		return err
	}
	caller := triggerLinkCaller{Stamp: triggerCaller{Type: triggerCallerUser, ID: receiver}, Label: name + " (Needs you)", TeamPanel: true}
	taskCtx := agentTaskSendContext(ctx, "", expectsReply)
	send, _ := taskCtx.Value(agentTaskSendKey{}).(agentTaskSend)
	send.Fields = agentTaskFields{Title: request.Title, Ref: request.Ref}
	_, err = api.sendAgentMessage(context.WithValue(taskCtx, agentTaskSendKey{}, send), receiver, caller, target, text, "", "hand-"+request.ID+"/"+strconv.FormatInt(time.Now().UnixNano(), 36))
	outcome := "sent"
	if err != nil {
		outcome = "failed reason=send_failed"
	}
	log.Printf("[TEAM_HANDOVER] event=forwarded outcome=%s project=%s handover=%s person=%s helper=%s request=%t", outcome, t.ProjectID, request.ID, receiver, h.HelperID, expectsReply)
	return err
}

// handoverIDFromSubmission reads the handover's id from the receiver's thread with its agent ("hand-<id>" at the start,
// "hand-<id>/<n>" for what followed).
func handoverIDFromSubmission(submission string) (string, bool) {
	rest, ok := strings.CutPrefix(submission, "hand-")
	if !ok {
		return "", false
	}
	id, _, _ := strings.Cut(rest, "/")
	return id, id != ""
}

// handoverHelperPost: the receiver's agent posted in the thread its person started it in. Its status moves the
// handover (in_progress -> working, blocked -> blocked, done -> done) and blocked or done is passed to the sender's agent.
func (api *StreamingAPI) handoverHelperPost(ctx context.Context, c agentConversation, m agentMessage) {
	if m.Kind != "" || m.MessageType == "request" {
		return
	}
	person := c.Endpoints[1-m.From]
	if !person.TeamPanel || person.Kind != triggerCallerUser {
		return
	}
	id := ""
	for i := len(c.Messages) - 1; i >= 0; i-- {
		r := c.Messages[i]
		if r.From != m.From && r.MessageType == "request" && r.Sequence < m.Sequence {
			if found, ok := handoverIDFromSubmission(r.Submission); ok {
				id = found
				break
			}
		}
	}
	if id == "" {
		return
	}
	status := handoverDone
	switch agentReplyStatus(m.ReplyStatus) {
	case "in_progress":
		status = handoverWorking
	case "blocked", "needs_you":
		status = handoverBlocked
	}
	ctx = context.WithoutCancel(ctx)
	agentMessageMu.Lock()
	s, err := readAgentMessageStore(ctx)
	if err != nil {
		agentMessageMu.Unlock()
		return
	}
	var thread *agentConversation
	for i := range s.Conversations {
		if t := &s.Conversations[i]; len(t.Messages) > 0 && t.Messages[0].ID == id && t.Messages[0].Handover != nil && t.Endpoints[1].Kind == agentTeamPersonKind && t.Endpoints[1].UserID == person.UserID {
			thread = t
			break
		}
	}
	if thread == nil {
		agentMessageMu.Unlock()
		return
	}
	request := thread.Messages[0]
	before := request.Handover.Status
	if _, ok := handoverMove(before, "agent", status); !ok {
		agentMessageMu.Unlock()
		log.Printf("[TEAM_HANDOVER] event=status outcome=refused reason=status_%s project=%s handover=%s by=agent to=%s", before, thread.Endpoints[1].ID, id, status)
		return
	}
	now := time.Now().UTC()
	h := request.Handover.next(now, "agent", status, m.Text)
	h.Status, h.Note = status, handoverClip(m.Text)
	thread.Messages[0].Handover = h
	project := thread.Endpoints[1].ID
	name := firstNonEmptyTrimmed(thread.Endpoints[1].Label, shareOwnerLabel(person.UserID))
	agent := firstNonEmptyTrimmed(h.Helper, "Their agent")
	told := false
	switch {
	case status == handoverBlocked && before != handoverBlocked:
		tellAsker(&s, thread, now, fmt.Sprintf("handover-%s-%d", id, now.UnixNano()), fmt.Sprintf("%s's agent %s is blocked on your handover %q:\n\n%s\n\nTell your person what it needs. Their answer goes back with work_answer need=%s button=\"Reply\" comment=<their answer>; the card in your chat has Reply too.", name, agent, request.Title, h.Note, id))
		told = true
	case status == handoverDone:
		tellAsker(&s, thread, now, fmt.Sprintf("handover-%s-%d", id, now.UnixNano()), fmt.Sprintf("%s's agent %s finished your handover %q:\n\n%s\n\nAsk your person to check it: Looks good closes it, Still broken (with what's wrong) sends it back. The card in your chat has both; from chat use work_answer need=%s button=\"Looks good\" or button=\"Still broken\" comment=<what's wrong>.", name, agent, request.Title, h.Note, id))
		told = true
	}
	inbox := thread.ID
	err = saveAgentMessageStore(ctx, s)
	agentMessageMu.Unlock()
	if err != nil {
		return
	}
	logHandoverStatus(project, id, "agent", before, status)
	log.Printf("[TEAM_HANDOVER] event=progress project=%s handover=%s person=%s from=%s to=%s told_sender=%t note_chars=%d", project, id, person.UserID, before, status, told, len([]rune(m.Text)))
	if t, err := readCrewTeam(project); err == nil {
		agentTeamRequestChanged(t)
	}
	if told {
		api.kickAgentMessages(inbox)
	}
}

// handoverAnswered records Start with my agent and Not now on the handover, inside the answer's own write, and
// returns its status before and after.
func handoverAnswered(t crewTeam, c *agentConversation, now time.Time, helper *crewTeamReachableAgent, notNow bool, comment string) (string, string) {
	h := c.Messages[0].Handover
	if h == nil {
		return "", ""
	}
	before := h.Status
	switch {
	case helper != nil:
		next := h.next(now, "receiver", "started", helper.Name)
		next.Status, next.Note = handoverWorking, "Started with "+helper.Name
		next.Helper, next.HelperID, next.HelperAddress = helper.Name, helper.ID, helper.Address
		c.Messages[0].Handover = next
	case notNow:
		next := h.next(now, "receiver", "not_now", comment)
		next.Status, next.Note = handoverNotNow, firstNonEmptyTrimmed(handoverClip(comment), "Not now")
		next.SuggestID = handoverSuggest(t, comment, c.Endpoints[1].UserID)
		c.Messages[0].Handover = next
	default:
		return before, before
	}
	return before, c.Messages[0].Handover.Status
}

// agentTeamHandovers lists the viewer's handovers in this Team, sent or handed to them, newest change first. Closed
// ones are left out. needMe counts the ones waiting on the viewer: handed to them and not started, or sent and done
// (to check), blocked or not now.
func agentTeamHandovers(ctx context.Context, t crewTeam, viewer string) (list []apicontract.TeamHandover, needMe int) {
	list = []apicontract.TeamHandover{}
	s, err := readAgentMessageSnapshotScoped(ctx)
	if err != nil || !t.member(viewer) {
		return list, 0
	}
	labels := crewTeamPersonLabels(t)
	now := time.Now().UTC()
	for _, c := range s.Conversations {
		v, ok := handoverView(c, t, viewer, labels, now, false)
		if !ok || v.Status == handoverClosed {
			continue
		}
		if v.NeedsMe {
			needMe++
		}
		list = append(list, v)
	}
	slices.SortFunc(list, func(a, b apicontract.TeamHandover) int { return strings.Compare(b.UpdatedAt, a.UpdatedAt) })
	return list, needMe
}

// agentTeamHandoverView is one handover in full for its sender or receiver: the timeline and the buttons they have now.
func agentTeamHandoverView(ctx context.Context, t crewTeam, viewer, id string) (apicontract.TeamHandover, bool) {
	s, err := readAgentMessageSnapshot(ctx)
	if err != nil || !t.member(viewer) {
		return apicontract.TeamHandover{}, false
	}
	c := handoverThread(&s, t.ProjectID, strings.TrimSpace(id))
	if c == nil {
		return apicontract.TeamHandover{}, false
	}
	return handoverView(*c, t, viewer, crewTeamPersonLabels(t), time.Now().UTC(), true)
}

func handoverView(c agentConversation, t crewTeam, viewer string, labels map[string]string, now time.Time, full bool) (apicontract.TeamHandover, bool) {
	dest := c.Endpoints[1]
	if !agentTeamEndpoint(dest) || dest.ID != t.ProjectID || len(c.Messages) == 0 || c.Messages[0].Handover == nil {
		return apicontract.TeamHandover{}, false
	}
	request, h := c.Messages[0], *c.Messages[0].Handover
	sender, receiver := handoverRoles(c, viewer)
	if !sender && !receiver {
		return apicontract.TeamHandover{}, false
	}
	open := false
	if state, _ := agentTaskState(c, request, now); state == "open" {
		open = true
	}
	v := apicontract.TeamHandover{ID: request.ID, Title: request.Title, Direction: "sent", PersonID: dest.UserID, Status: h.Status, StatusNote: h.Note, UpdatedAt: h.UpdatedAt.Format(time.RFC3339)}
	if !sender {
		v.Direction, v.PersonID = "received", c.Endpoints[0].UserID
	}
	v.PersonName = firstNonEmptyTrimmed(labels[v.PersonID], shareOwnerLabel(v.PersonID))
	switch {
	case sender && (h.Status == handoverDone || h.Status == handoverBlocked || h.Status == handoverNotNow):
		v.NeedsMe = true
	case receiver && h.Status == handoverWaiting && open:
		v.NeedsMe = true
	}
	if !full {
		return v, true
	}
	v.Ref, v.Helper = request.Ref, h.Helper
	if h.SuggestID != "" && t.member(h.SuggestID) {
		v.SuggestID, v.SuggestName = h.SuggestID, firstNonEmptyTrimmed(labels[h.SuggestID], shareOwnerLabel(h.SuggestID))
	}
	name := func(id string) string {
		if id == viewer {
			return "You"
		}
		return firstNonEmptyTrimmed(labels[id], shareOwnerLabel(id))
	}
	for _, step := range h.Steps {
		if line := handoverStepLine(step, name(c.Endpoints[0].UserID), name(dest.UserID)); line != "" {
			v.Steps = append(v.Steps, apicontract.TeamHandoverStep{At: step.At.Format(time.RFC3339), Line: line})
		}
	}
	v.Buttons = handoverButtons(h.Status, sender, receiver && h.Status != handoverWaiting)
	return v, true
}

// handoverStepLine words one step for the card's timeline.
func handoverStepLine(step agentHandoverStep, sender, receiver string) string {
	who := map[string]string{"sender": sender, "receiver": receiver, "agent": receiver + "'s agent"}[step.Who]
	if receiver == "You" {
		who = map[string]string{"sender": sender, "receiver": "You", "agent": "Your agent"}[step.Who]
	}
	note := step.Note
	switch step.Kind {
	case "sent":
		if receiver == "You" {
			return sender + " handed it to you"
		}
		return sender + " handed it to " + receiver
	case "started":
		return receiver + " started it with " + note
	case "reply":
		return who + ": " + note
	case "not_now":
		return receiver + ": not now" + handoverSuffix(" · ", note)
	case handoverWorking:
		return who + handoverSuffix(": ", note)
	case handoverBlocked:
		return "Blocked" + handoverSuffix(": ", note)
	case handoverDone:
		return "Done" + handoverSuffix(": ", note)
	case "sent_back":
		return sender + ": still broken" + handoverSuffix(" · ", note) + ". Sent back."
	case "closed":
		return sender + ": looks good. Closed."
	case "taken_back":
		return sender + " took it back."
	}
	return ""
}

func handoverSuffix(sep, note string) string {
	if note = strings.TrimSpace(note); note == "" {
		return ""
	}
	return sep + note
}

// handoverButtons: what the viewer can press now. The receiver answers a waiting handover on its Needs-you card
// (Start with my agent, Reply, Not now); after that they can still reply.
func handoverButtons(status string, sender, receiverReply bool) []string {
	if sender {
		switch status {
		case handoverDone:
			return []string{handoverLooksGoodButton, handoverStillBrokenButton, handoverReplyButton}
		case handoverBlocked:
			return []string{handoverReplyButton, handoverHandOnButton}
		case handoverNotNow:
			return []string{handoverHandOnButton, handoverTakeBackButton}
		case handoverWaiting, handoverWorking:
			return []string{handoverReplyButton, handoverTakeBackButton}
		}
		return nil
	}
	if receiverReply && status != handoverClosed {
		return []string{handoverReplyButton}
	}
	return nil
}

// handoverReplies are the replies on a waiting handover, for the receiver's Needs-you card.
func handoverReplies(c agentConversation, viewer string, labels map[string]string) []string {
	h := c.Messages[0].Handover
	if h == nil {
		return nil
	}
	name := func(id string) string {
		if id == viewer {
			return "You"
		}
		return firstNonEmptyTrimmed(labels[id], shareOwnerLabel(id))
	}
	var out []string
	for _, step := range h.Steps {
		if step.Kind == "reply" {
			out = append(out, handoverStepLine(step, name(c.Endpoints[0].UserID), name(c.Endpoints[1].UserID)))
		}
	}
	return out
}

// handoverPersonLines puts one line on a teammate's row in the Team panel while a handover between them and the viewer
// is open: the newest one with that person.
func handoverPersonLines(list []apicontract.TeamHandover, people []crewTeamTabPerson) {
	for i := range people {
		p := &people[i]
		if p.You {
			continue
		}
		for _, h := range list {
			if h.PersonID != p.UserID {
				continue
			}
			if line := handoverPersonLine(h); line != "" {
				p.HandoverLine, p.HandoverID = line, h.ID
				break
			}
		}
	}
}

func handoverPersonLine(h apicontract.TeamHandover) string {
	if h.Direction == "received" {
		if h.Status == handoverWaiting {
			return "Handed you work: " + h.Title
		}
		return ""
	}
	switch h.Status {
	case handoverWaiting:
		return "Waiting on your handover: " + h.Title
	case handoverWorking:
		return "Working on your handover: " + h.Title
	case handoverBlocked:
		return "Blocked on your handover: " + h.Title
	case handoverDone:
		return "Finished your handover: check it"
	case handoverNotNow:
		return "Said not now to your handover: " + h.Title
	}
	return ""
}
