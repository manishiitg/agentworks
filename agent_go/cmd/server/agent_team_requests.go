package server

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/livefeed"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// #2853: an agent in a Team can ask one of its people ("person:<name>", with one
// to three buttons): the request pins a Needs-you card in the Team panel and the
// person's click comes back as the reply in the same thread. Tracking work (tasks
// for oneself or for the whole Team) is the project's own issue tracker (owner,
// 19 Nov), so "self" and "team" are not targets.
const agentTeamPersonKind = "team_person"

func agentTeamEndpoint(e agentMessageEndpoint) bool {
	return e.Kind == agentTeamPersonKind || e.Kind == agentSoloPersonKind
}

// agentTeamTarget reads "person:<name>" from a send target.
func agentTeamTarget(raw string) (who string, ok bool) {
	raw = strings.TrimSpace(raw)
	if rest, found := strings.CutPrefix(raw, "person:"); found {
		return strings.TrimSpace(rest), true
	}
	return "", false
}

// agentTeamInbox reports whether a send into inbox goes to a request to a person.
func agentTeamInbox(ctx context.Context, inbox, userID string, caller triggerLinkCaller) bool {
	if inbox = strings.TrimSpace(inbox); inbox == "" {
		return false
	}
	s, err := readAgentMessageSnapshot(ctx)
	if err != nil {
		return false
	}
	for _, c := range s.Conversations {
		if c.ID == inbox {
			return agentTeamEndpoint(c.Endpoints[1])
		}
	}
	return false
}

// agentTeamOfCaller is the calling agent's Team, its row and its message endpoint.
func (api *StreamingAPI) agentTeamOfCaller(ctx context.Context, userID string, caller triggerLinkCaller) (crewTeam, crewTeamRegisteredAgent, agentMessageEndpoint, error) {
	var t crewTeam
	var row crewTeamRegisteredAgent
	found := false
	var err error
	switch {
	case caller.NamedAgentID != "":
		t, row, found, err = terminalCrewForNamed(caller.NamedAgentID)
		if !found && err == nil {
			t, row, found, err = appAgentTeamRow(ctx, userID, caller.NamedAgentID)
		}
	case caller.Stamp.Type == triggerCallerCrew && caller.Chat != nil:
		t, row, found = messageCallerTeam(userID, caller.Stamp.ID, caller.Chat.Key)
	}
	if err != nil {
		return t, row, agentMessageEndpoint{}, err
	}
	if !found || !teamRequestSender(t, row, userID) || ownerOfCrewProjectID(t.ProjectID) != t.OwnerID {
		log.Printf("[TEAM_HANDOVER] event=sender outcome=refused reason=not_current_sender project=%s team=%s user=%s agent=%s", caller.Stamp.ID, t.ProjectID, userID, row.ID)
		return t, row, agentMessageEndpoint{}, admissionRefused("Only an agent in a Team can ask its people. Join this agent to the Team first.")
	}
	log.Printf("[TEAM_HANDOVER] event=sender outcome=resolved reason=registered_chat project=%s team=%s user=%s agent=%s shared=%t", caller.Stamp.ID, t.ProjectID, userID, row.ID, row.InTeam)
	e := callerMessageEndpoint(userID, caller)
	// The Team row travels on the endpoint. A Crew chat's TeamAgentID is also its
	// In-team identity for sending, so it is set only when In team.
	if row.InTeam || e.External {
		e.TeamAgentID = row.ID
		e.TeamProjectID = t.ProjectID
	}
	return t, row, api.agentMessageCallerRole(e), nil
}

// sendAgentTeamRequest creates a request to a person in the Team: their Needs-you card.
func (api *StreamingAPI) sendAgentTeamRequest(ctx context.Context, userID string, caller triggerLinkCaller, rawTarget, message, submission string, args map[string]interface{}) (map[string]interface{}, error) {
	t, row, asker, err := api.agentTeamOfCaller(ctx, userID, caller)
	if err != nil {
		return nil, err
	}
	return api.sendResolvedTeamRequest(ctx, t, row, asker, rawTarget, message, submission, args)
}

func (api *StreamingAPI) sendResolvedTeamRequest(ctx context.Context, t crewTeam, row crewTeamRegisteredAgent, asker agentMessageEndpoint, rawTarget, message, submission string, args map[string]interface{}) (map[string]interface{}, error) {
	userID := asker.UserID
	who, _ := agentTeamTarget(rawTarget)
	fields, err := agentTaskFieldsFromArgs(args)
	if err != nil {
		return nil, err
	}
	m := agentMessage{ID: "msg-" + uuid.NewString(), Sequence: 1, From: 0, SentAt: time.Now().UTC(), Submission: submission, MessageType: "request", Delivery: "delivered", TeamRequest: true}
	m.DeliveredAt = m.SentAt
	labels := crewTeamPersonLabels(t)
	forID, err := crewWorkNeedFor(t, who)
	if err != nil {
		return nil, err
	}
	if !row.InTeam && forID != userID {
		log.Printf("[TEAM_HANDOVER] event=send outcome=refused reason=private_agent team=%s user=%s agent=%s", t.ProjectID, userID, row.ID)
		return nil, admissionRefused("This agent isn't shared with the Team, so it can only ask its own person. Share it with the Team first.")
	}
	if stringToolArg(args, "status") != "" {
		return nil, fmt.Errorf("A request to a person starts open; leave status out")
	}
	if m.Buttons, err = crewWorkNeedButtons(stringSliceFromToolArg(args["buttons"])); err != nil {
		return nil, err
	}
	ttl, err := parsePersonNeedTTL(stringToolArg(args, "expires_in"))
	if err != nil {
		return nil, err
	}
	m.ExpiresAt = m.SentAt.Add(ttl)
	if crewWorkHandover(m.Buttons) {
		m.Handover = newAgentHandover(m.SentAt)
	}
	dest := agentMessageEndpoint{Kind: agentTeamPersonKind, UserID: forID, ID: t.ProjectID, Label: labels[forID]}
	message = strings.TrimSpace(message)
	if message == "" || len([]rune(message)) > codeChatMessageMaxRune {
		return nil, fmt.Errorf("message must contain 1 to %d characters", codeChatMessageMaxRune)
	}
	m.Text = agentTaskMessageText(fields, message)
	m.Title, m.Ref, m.Files = agentTaskTitle(fields, message), agentTaskRef(fields, message), fields.Files
	// A file sent with the request (file_path in a coding chat) is kept with it and shown on the card.
	files, err := prepareMessageFiles(args)
	if err != nil {
		return nil, err
	}
	agentMessageMu.Lock()
	s, err := readAgentMessageStore(ctx)
	if err != nil {
		agentMessageMu.Unlock()
		return nil, err
	}
	if submission != "" {
		for _, c := range s.Conversations {
			if len(c.Messages) > 0 && c.Messages[0].Submission == submission && sameAgentMessageSender(c.Endpoints[0], asker) {
				agentMessageMu.Unlock()
				if !submissionMessageMatches(c.Messages[0], m.Text, files) {
					return nil, fmt.Errorf("submission_id already used for a different message")
				}
				return agentMessageReceipt(c.ID, c.Messages[0]), nil
			}
		}
	}
	pruneAgentConversations(&s, time.Now().UTC(), userID)
	if len(s.Conversations) >= agentConversationKeep {
		agentMessageMu.Unlock()
		return nil, fmt.Errorf("conversation capacity reached")
	}
	if len(files) > 0 {
		if m.Attachments, err = storeMessageFiles(ctx, userID, files); err != nil {
			agentMessageMu.Unlock()
			return nil, err
		}
		m.Text = agentMessageFilesText(m.Text, m.Attachments)
	}
	c := agentConversation{ID: "inbox-" + uuid.NewString(), Endpoints: [2]agentMessageEndpoint{asker, dest}, Messages: []agentMessage{m}, Next: 1}
	s.Conversations = append(s.Conversations, c)
	err = saveAgentMessageStore(ctx, s)
	agentMessageMu.Unlock()
	if err != nil {
		return nil, err
	}
	log.Printf("[AGENT_TASK] inbox=%s request=%s reply= state=new->open to=%s team=%s asker_agent_id=%s", c.ID, m.ID, dest.Kind, t.ProjectID, row.ID)
	agentTeamRequestChanged(t)
	go notifyTeamNeedCreated(forID, t.ProjectID, m.ID, firstNonEmptyTrimmed(row.Name, asker.Label, "An agent"))
	out := agentMessageReceipt(c.ID, m)
	out["expires_at"] = m.ExpiresAt.Format(time.RFC3339)
	out["next"] = fmt.Sprintf("%s sees this pinned in the Team panel with your buttons (auto-dismisses after %s if unanswered). Their answer comes back to you in this inbox as a reply; carry on with other work until then. If they answer directly in chat or this becomes moot, withdraw the card with send inbox_id=%s status=done.", firstNonEmptyTrimmed(dest.Label, "They"), formatPersonNeedTTL(ttl), c.ID)
	if m.Handover != nil {
		// The sender's chat shows this send as the handover's card, read live from the Team (#7449).
		out["handover"], out["team_project"] = true, t.ProjectID
		out["next"] = fmt.Sprintf("%s gets it with Start with my agent / Not now. The card in this chat follows it (waiting, working, blocked, done) with Reply and, once done, Looks good / Still broken. You are told when they say not now, and when it is blocked or done; work_brief lists your handovers.", firstNonEmptyTrimmed(dest.Label, "They"))
		log.Printf("[TEAM_HANDOVER] event=sent project=%s handover=%s sender=%s receiver=%s ref=%t", t.ProjectID, m.ID, userID, forID, m.Ref != "")
	}
	return out, nil
}

// agentTeamThreadRefusal answers a send into a request to a person: the person
// answers from the Team panel, and nobody else writes in that thread (except the
// asking agent withdrawing its own open card with status=done).
func agentTeamThreadRefusal(ctx context.Context, userID string, caller triggerLinkCaller, inbox string) error {
	s, err := readAgentMessageSnapshot(ctx)
	if err != nil {
		return err
	}
	for _, c := range s.Conversations {
		if c.ID == inbox && messageEndpointMatches(c.Endpoints[0], userID, caller) {
			return fmt.Errorf("%s answers this from the Team panel; their answer comes back here (or send status=done to withdraw your card)", firstNonEmptyTrimmed(c.Endpoints[1].Label, "The person"))
		}
	}
	return fmt.Errorf("conversation unavailable or access denied")
}

// withdrawAgentPersonRequest lets the asking agent withdraw/dismiss its own
// open Needs-you card (solo or Team) by sending status=done into the card's inbox.
func (api *StreamingAPI) withdrawAgentPersonRequest(ctx context.Context, userID string, caller triggerLinkCaller, inbox, message string) (map[string]interface{}, error) {
	agentMessageMu.Lock()
	s, err := readAgentMessageStore(ctx)
	if err != nil {
		agentMessageMu.Unlock()
		return nil, err
	}
	index := slices.IndexFunc(s.Conversations, func(c agentConversation) bool {
		return c.ID == inbox && len(c.Messages) > 0 && agentTeamEndpoint(c.Endpoints[1])
	})
	if index < 0 {
		agentMessageMu.Unlock()
		log.Printf("[NEEDS_YOU] event=withdraw_refused reason=not_found inbox=%s user=%s", inbox, userID)
		return nil, fmt.Errorf("conversation unavailable or access denied")
	}
	c := &s.Conversations[index]
	if !messageEndpointMatches(c.Endpoints[0], userID, caller) {
		agentMessageMu.Unlock()
		log.Printf("[NEEDS_YOU] event=withdraw_refused reason=not_asker inbox=%s user=%s", inbox, userID)
		return nil, fmt.Errorf("conversation unavailable or access denied")
	}
	request := c.Messages[0]
	now := time.Now().UTC()
	before, _ := agentTaskState(*c, request, now)
	if before != "open" {
		agentMessageMu.Unlock()
		log.Printf("[NEEDS_YOU] event=withdraw_refused reason=not_waiting inbox=%s request=%s state=%s", inbox, request.ID, before)
		return nil, fmt.Errorf("That request is already closed")
	}
	note := strings.TrimSpace(message)
	if note == "" {
		note = "Withdrawn by asking agent."
	}
	c.Next++
	reply := agentMessage{
		ID:          "msg-" + uuid.NewString(),
		Sequence:    c.Next,
		From:        0,
		SentAt:      now,
		Submission:  "withdraw-" + request.ID,
		MessageType: "notification",
		ReplyStatus: "done",
		TaskReplyTo: request.ID,
		Delivery:    "delivered",
		DeliveredAt: now,
		Text:        note,
	}
	c.Messages = append(c.Messages, reply)
	conversation := *c
	dest := c.Endpoints[1]
	err = saveAgentMessageStore(ctx, s)
	agentMessageMu.Unlock()
	if err != nil {
		return nil, err
	}
	after, _ := agentTaskState(conversation, request, now)
	logAgentTask(conversation, request, before, after, reply)
	notifyCancelPhoneFallback(dest.UserID, notifyTeamNeedSession(dest.ID, request.ID), "withdrawn")
	mode := "team"
	if dest.Kind == agentSoloPersonKind {
		mode = "solo"
	}
	log.Printf("[NEEDS_YOU] event=withdrawn mode=%s inbox=%s request=%s project=%s agent=%q", mode, conversation.ID, request.ID, dest.ID, conversation.Endpoints[0].Label)
	if dest.Kind == agentTeamPersonKind && dest.ID != "" {
		if t, readErr := readCrewTeam(dest.ID); readErr == nil {
			agentTeamRequestChanged(t)
		}
	} else {
		if dest.ID != "" {
			publishCrewPanelChanged(dest.ID)
		}
		if dest.Kind == agentSoloPersonKind && dest.UserID != "" {
			livefeed.Default.PublishToUser(livefeed.NeedsYou, dest.UserID, "")
		}
	}
	out := agentMessageReceipt(conversation.ID, reply)
	out["withdrawn"] = true
	out["next"] = "Withdrawn. The Needs-you card has been removed."
	return out, nil
}

// agentTeamDeliveryFor sets a reply's delivery the way sendAgentMessage does
// for its receiver: the Team side receives nothing, a named agent gets it in
// its mailbox, a Crew chat through the delivery worker.
func agentTeamDeliveryFor(s *agentMessageStore, c *agentConversation, m *agentMessage) {
	dest := c.Endpoints[1-m.From]
	m.Delivery = "pending"
	if agentTeamEndpoint(dest) {
		m.Delivery, m.DeliveredAt = "delivered", m.SentAt
		return
	}
	if dest.External && dest.Hosted == nil || quietAgentAttachedMessage(*m, namedMessageAgent{}) {
		m.Delivery = "stored"
	}
	if dest.NamedAgentID != "" {
		a, _ := s.destAgentOf(dest)
		m.InboxAtSend = a == nil || a.Hosted == nil && !namedAgentOnline(*a)
		s.NextAgentSequence++
		m.AgentSequence = s.NextAgentSequence
	}
}

func agentTeamRequestChanged(t crewTeam) {
	if t.ProjectID == "" {
		return
	}
	publishCrewPanelChanged(t.ProjectID)
	go pushCrewTeamActivityChanged(t)
}

// agentTeamRequest is one open request to a person, as the Team panel and agents see it.
type agentTeamRequest struct {
	InboxID   string    `json:"inbox_id"`
	MessageID string    `json:"message_id"`
	Title     string    `json:"title"`
	Ref       string    `json:"ref,omitempty"`
	Files     []string  `json:"files,omitempty"`
	Text      string    `json:"message"`
	Buttons   []string  `json:"buttons,omitempty"`
	For       string    `json:"for"` // the person's name
	ForMe     bool      `json:"for_me,omitempty"`
	Agent     string    `json:"agent"`
	Person    string    `json:"person"`
	State     string    `json:"state"`
	At        time.Time `json:"at"`
	links     []string
	files     []crewTeamTaskFile
	agentID   string
	forID     string
	personID  string // who owns the asking agent
	replies   []string
}

// agentTeamRequests lists the Team's open requests to its people whose asker is still one of its agents.
func agentTeamRequests(ctx context.Context, t crewTeam, viewer string) []agentTeamRequest {
	// Read-only: the shared committed snapshot, with no mailbox lock and no copy (#2965 speed).
	s, err := readAgentMessageSnapshotScoped(ctx)
	out := []agentTeamRequest{}
	if err != nil || !t.member(viewer) {
		return out
	}
	labels := crewTeamPersonLabels(t)
	now := time.Now().UTC()
	visit := func(c agentConversation) {
		dest := c.Endpoints[1]
		if !agentTeamEndpoint(dest) || dest.ID != t.ProjectID || len(c.Messages) == 0 {
			return
		}
		asker, ok := agentTeamAskerRow(t, c.Endpoints[0])
		if !ok {
			return
		}
		m := c.Messages[0]
		state, _ := agentTaskState(c, m, now)
		if state != "open" {
			return
		}
		r := agentTeamRequest{InboxID: c.ID, MessageID: m.ID, Title: m.Title, Ref: m.Ref, Files: m.Files, Text: m.Text, Buttons: m.Buttons, For: labels[dest.UserID], ForMe: dest.UserID == viewer, Agent: firstNonEmptyTrimmed(asker.Name, asker.Tab), Person: labels[c.Endpoints[0].UserID], State: state, At: m.SentAt, agentID: asker.ID, forID: dest.UserID, personID: c.Endpoints[0].UserID}
		r.links, r.files = agentTaskLinksAndFiles(c, m)
		r.replies = handoverReplies(c, viewer, labels)
		out = append(out, r)
	}
	if scope := crewTeamRequestScopeFrom(ctx, ""); scope != nil {
		if indices, ok := scope.teamRequestConversationIndices(ctx, t.ProjectID); ok {
			for _, ci := range indices {
				visit(s.Conversations[ci])
			}
			slices.SortFunc(out, func(a, b agentTeamRequest) int { return b.At.Compare(a.At) })
			return out
		}
	}
	for _, c := range s.Conversations {
		visit(c)
	}
	slices.SortFunc(out, func(a, b agentTeamRequest) int { return b.At.Compare(a.At) })
	return out
}

// appAgentTeamRow is a Mac app chat's Team row: the app reports its Team
// project and tab, and the row must be that same person's Mac agent there.
func appAgentTeamRow(ctx context.Context, userID, named string) (crewTeam, crewTeamRegisteredAgent, bool, error) {
	a, err := namedAgentByID(ctx, userID, named)
	if err != nil || a.UserID != userID || a.Attachment == nil || a.Attachment.DeliveryRoute != appAgentDeliveryRoute || a.Attachment.RuntimeInfo == nil || a.Attachment.RuntimeInfo.TeamProject == "" {
		return crewTeam{}, crewTeamRegisteredAgent{}, false, nil
	}
	info := a.Attachment.RuntimeInfo
	t, err := readCrewTeam(info.TeamProject)
	if err != nil {
		return t, crewTeamRegisteredAgent{}, false, err
	}
	for _, row := range t.Agents {
		if row.OwnerID == userID && row.Place == "mac" && row.Tab == info.TeamTab {
			return t, row, true, nil
		}
	}
	return t, crewTeamRegisteredAgent{}, false, nil
}

// A project can own a registry row, but only a current Team person can
// send a person request. The project's own identity has no chat maker.
func teamRequestSender(t crewTeam, row crewTeamRegisteredAgent, user string) bool {
	return t.On && t.member(user) && (row.OwnerID == user || crewTeamProjectOwnedBy(t, row.OwnerID, user)) && crewTeamMemberCurrent(t, row.OwnerID)
}

// Resolve the stored endpoint within this Team. Never substitute a different
// chat for a missing stable ID or match a chat key from another project.
func agentTeamAskerRow(t crewTeam, e agentMessageEndpoint) (crewTeamRegisteredAgent, bool) {
	if e.TeamProjectID != "" && e.TeamProjectID != t.ProjectID {
		return crewTeamRegisteredAgent{}, false
	}
	matches := func(row crewTeamRegisteredAgent) bool {
		if e.Kind == triggerCallerCrew && crewTeamRowProject(t, row.OwnerID) != e.ID {
			return false
		}
		return teamRequestSender(t, row, e.UserID)
	}
	if e.TeamAgentID != "" {
		row, ok := t.Agents[e.TeamAgentID]
		if ok && matches(row) {
			return row, true
		}
		return crewTeamRegisteredAgent{}, false
	}
	for _, row := range t.Agents {
		if e.NamedAgentID != "" && row.Terminal != nil && row.Terminal.NamedAgentID == e.NamedAgentID || e.NamedAgentID == "" && e.Kind == triggerCallerCrew && e.ChatKey != "" && e.ChatKey == row.ChatKey {
			if matches(row) {
				return row, true
			}
		}
	}
	return crewTeamRegisteredAgent{}, false
}

// answerAgentPersonRequest is the person's button click on a request addressed to them.
// The answer is a reply in the thread, which reaches and wakes the asker. "Ask my agent"
// also hands the request to one of the person's own agents, which answers the asker itself.
const agentPersonCommentMax = 4000

// A person answers with a button, a written note, or both (a review: "Changes needed" and why).
func (api *StreamingAPI) answerAgentPersonRequest(ctx context.Context, t crewTeam, person, messageID, button, comment string, helper *crewTeamReachableAgent) (map[string]any, error) {
	comment = strings.TrimSpace(comment)
	if len([]rune(comment)) > agentPersonCommentMax {
		return nil, fmt.Errorf("Keep the note under %d characters", agentPersonCommentMax)
	}
	agentMessageMu.Lock()
	s, err := readAgentMessageStore(ctx)
	if err != nil {
		agentMessageMu.Unlock()
		return nil, err
	}
	index := slices.IndexFunc(s.Conversations, func(c agentConversation) bool {
		return len(c.Messages) > 0 && c.Messages[0].ID == messageID && c.Endpoints[1].Kind == agentTeamPersonKind && c.Endpoints[1].ID == t.ProjectID
	})
	if index < 0 {
		agentMessageMu.Unlock()
		return nil, fmt.Errorf("No request %s. The Team panel shows the waiting ones", messageID)
	}
	c := &s.Conversations[index]
	request := c.Messages[0]
	now := time.Now().UTC()
	before, _ := agentTaskState(*c, request, now)
	if c.Endpoints[1].UserID != person {
		agentMessageMu.Unlock()
		if request.Handover != nil {
			log.Printf("[TEAM_HANDOVER] event=answer outcome=refused reason=not_receiver project=%s handover=%s person=%s button=%q", t.ProjectID, request.ID, person, button)
			return nil, crewWorkRefusal{"not_for_you", "Only the person it was handed to can start it or say not now"}
		}
		return nil, crewWorkRefusal{"not_for_you", "This request is for someone else, so only they can answer it"}
	}
	if before != "open" {
		agentMessageMu.Unlock()
		if _, hasReply := agentTaskLatestReply(*c, request); !hasReply && personNeedExpired(*c, request, now) {
			return nil, crewWorkRefusal{"not_waiting", "That request expired"}
		}
		return nil, crewWorkRefusal{"not_waiting", "That request was already answered"}
	}
	choice, dismissed := "", crewWorkDismissing(button, request.Buttons)
	if dismissed {
		choice = crewWorkDismissButton
	} else if strings.TrimSpace(button) != "" || comment == "" {
		at := slices.IndexFunc(request.Buttons, func(b string) bool { return strings.EqualFold(b, strings.TrimSpace(button)) })
		if at < 0 {
			agentMessageMu.Unlock()
			return nil, fmt.Errorf("Answer with one of its buttons, or write a note: %s", strings.Join(request.Buttons, ", "))
		}
		choice = request.Buttons[at]
	}
	handover := crewWorkHandover(request.Buttons)
	notNow := handover && (choice == crewWorkNotNowButton || dismissed)
	if crewWorkHandsToAgent(choice) && helper == nil {
		agentMessageMu.Unlock()
		if handover {
			log.Printf("[TEAM_HANDOVER] event=start outcome=refused reason=no_helper inbox=%s request=%s person=%s", c.ID, request.ID, person)
		}
		return nil, fmt.Errorf("Choose one of your agents to hand this to")
	}
	name := firstNonEmptyTrimmed(c.Endpoints[1].Label, shareOwnerLabel(person))
	text := fmt.Sprintf("%s answered %q: %s. Carry on with that answer.", name, request.Title, choice)
	switch {
	case helper != nil && handover:
		text = fmt.Sprintf("%s started it with %s (%q). That agent messages you its progress: when it starts, if it is blocked, and when it is done.", name, helper.Name, request.Title)
	case notNow:
		text = crewWorkNotNowText(name, request.Title, comment)
	case helper != nil:
		text = fmt.Sprintf("%s handed %q to their agent %s, which will message you with the answer.", name, request.Title, helper.Name)
	case choice == "":
		text = fmt.Sprintf("%s replied to %q:\n\n%s\n\nCarry on with that answer.", name, request.Title, comment)
	case comment != "":
		text = fmt.Sprintf("%s answered %q: %s.\n\nTheir note:\n%s\n\nCarry on with that answer.", name, request.Title, choice, comment)
	}
	if dismissed {
		text = crewWorkDismissText(name, request.Title)
	}
	statusBefore, statusAfter := handoverAnswered(t, c, now, helper, notNow, comment)
	c.Next++
	reply := agentMessage{ID: "msg-" + uuid.NewString(), Sequence: c.Next, From: 1, SentAt: now, Submission: "answer-" + request.ID, MessageType: "notification", ReplyStatus: "done", TaskReplyTo: request.ID, Text: text}
	agentTeamDeliveryFor(&s, c, &reply)
	c.Messages = append(c.Messages, reply)
	conversation := *c
	err = saveAgentMessageStore(ctx, s)
	agentMessageMu.Unlock()
	if err != nil {
		return nil, err
	}
	after, _ := agentTaskState(conversation, request, now)
	logAgentTask(conversation, request, before, after, reply)
	logHandoverStatus(t.ProjectID, request.ID, "receiver", statusBefore, statusAfter)
	notifyCancelPhoneFallback(person, notifyTeamNeedSession(t.ProjectID, request.ID), "answered")
	action, outcome := "answer", "queued"
	out := map[string]any{"answer": firstNonEmptyTrimmed(choice, "note"), "delivered": true, "note": "Your answer is on its way to " + c.Endpoints[0].Label + "."}
	if helper != nil {
		action = "ask_agent"
		out["helper"] = helper.Name
		out["note"] = "On its way to " + helper.Name + ". It will handle the request and message the agent that asked."
		if handover {
			out["note"] = "Started with " + helper.Name + ". It tells " + c.Endpoints[0].Label + " how it goes."
		}
		if err := api.handAgentPersonRequest(ctx, t, person, name, conversation, helper, comment, handover); err != nil {
			outcome = "failed"
			out["delivered"] = false
			out["note"] = "Your choice is saved, but " + helper.Name + " can't be reached right now."
		}
	}
	if handover {
		event := "answer"
		switch {
		case helper != nil:
			event = "start"
		case notNow:
			event = "not_now"
		}
		suggest := ""
		if h := conversation.Messages[0].Handover; h != nil {
			suggest = h.SuggestID
		}
		log.Printf("[TEAM_HANDOVER] event=%s inbox=%s request=%s project=%s person=%s helper=%s note_chars=%d suggest=%s outcome=%s", event, conversation.ID, request.ID, t.ProjectID, person, func() string {
			if helper != nil {
				return helper.ID
			}
			return ""
		}(), len([]rune(comment)), suggest, outcome)
	}
	log.Printf("[AGENT_TASK] inbox=%s request=%s event=person_answer action=%s button=%q note_chars=%d person=%s helper=%s outcome=%s", conversation.ID, request.ID, action, choice, len([]rune(comment)), person, func() string {
		if helper != nil {
			return helper.ID
		}
		return ""
	}(), outcome)
	agentTeamRequestChanged(t)
	api.kickAgentMessages(conversation.ID)
	return out, nil
}

// handAgentPersonRequest sends the request to the person's own agent as a new request from them.
// A handover asks that agent to do the work and to post its progress to the asking agent.
func (api *StreamingAPI) handAgentPersonRequest(ctx context.Context, t crewTeam, person, name string, c agentConversation, helper *crewTeamReachableAgent, comment string, handover bool) error {
	request := c.Messages[0]
	askerRow, _ := agentTeamAskerRow(t, c.Endpoints[0])
	reach := ""
	for _, row := range append(crewTeamReachableIn(ctx, t, person), crewTeamOwnSourceRows(ctx, t, person)...) {
		if row.ID == askerRow.ID && askerRow.ID != "" {
			reach = row.Address
		}
	}
	replyTo := "Message them the answer with messages action=send to " + reach + "."
	if reach == "" {
		replyTo = "They can't be messaged from here now; tell me the answer instead."
	}
	note := ""
	if comment != "" {
		note = "\n\nMy note: " + comment
	}
	text := fmt.Sprintf("%s asked me for something, and I'm handing it to you:\n\n%s%s\n\nHandle it for me now with your own tools and judgement, the way I would. %s Ask me only if you truly can't decide.", c.Endpoints[0].Label, request.Text, note, replyTo)
	if handover {
		// Progress goes in this thread, not to the sender directly: the server moves the handover's status from each post
		// and passes blocked and done to the sender's agent (#7449 phase 2), so it works even when they can't be reached.
		text = fmt.Sprintf("%s handed me this work, and I'm starting it with you:\n\n%s%s\n\nWork on it now with your own tools and judgement, the way I would. Post your progress here, in this thread (messages action=send with this inbox_id): status=in_progress when you start, status=blocked when you are stuck (say exactly what you need), and status=done when it is done, with the proof (the PR, a link, what changed). Each post updates the handover card they see, and blocked or done is passed on to them. If they reply or send it back as still broken, it comes here: pick it up from their note. Ask me only if you truly can't decide.", c.Endpoints[0].Label, request.Text, note)
	}
	target, err := crewTeamBridgeTarget(ctx, person, helper.Address)
	if err != nil {
		if handover {
			log.Printf("[TEAM_HANDOVER] event=forwarded outcome=refused reason=helper_unreachable inbox=%s request=%s person=%s helper=%s", c.ID, request.ID, person, helper.ID)
		}
		return err
	}
	caller := triggerLinkCaller{Stamp: triggerCaller{Type: triggerCallerUser, ID: person}, Label: name + " (Needs you)", TeamPanel: true}
	taskCtx := agentTaskSendContext(context.WithoutCancel(ctx), "", true)
	send, _ := taskCtx.Value(agentTaskSendKey{}).(agentTaskSend)
	send.Fields = agentTaskFields{Title: request.Title, Ref: request.Ref, Files: request.Files}
	_, err = api.sendAgentMessage(context.WithValue(taskCtx, agentTaskSendKey{}, send), person, caller, target, text, "", "hand-"+request.ID)
	if handover {
		outcome, reason := "sent", ""
		if err != nil {
			outcome, reason = "failed", " reason=send_failed"
		}
		log.Printf("[TEAM_HANDOVER] event=forwarded outcome=%s%s inbox=%s request=%s person=%s helper=%s reply_to_asker=%t", outcome, reason, c.ID, request.ID, person, helper.ID, reach != "")
	}
	return err
}

// agentTeamToolSend routes a send tool call to the request path when its target
// is "person:<name>", or its inbox is a request to a person.
func (api *StreamingAPI) agentTeamToolSend(ctx context.Context, userID string, caller triggerLinkCaller, args map[string]interface{}) (map[string]interface{}, bool, error) {
	inbox, target := stringToolArg(args, "inbox_id"), stringToolArg(args, "target")
	who, teamTarget := agentTeamTarget(target)
	if inbox == "" && !teamTarget || inbox != "" && !agentTeamInbox(ctx, inbox, userID, caller) {
		return nil, false, nil
	}
	if caller.Chat != nil {
		if w, worker := workerTurnOf(caller.Chat.SessionID); worker {
			// A worker turn's questions go to its parent chat, which asks the person when needed (worker_chats.go).
			log.Printf("[WORKER] event=refused session=%s tool=send route=send reason=worker_ask_parent", caller.Chat.SessionID)
			return nil, true, admissionRefused(workerRefusal(w))
		}
	}
	message, submission := stringToolArg(args, "message"), stringToolArg(args, "submission_id")
	// Someone else's request running in this chat may answer in its own thread, never ask this person's Team.
	if inbox == "" && caller.BridgeOrigin != nil && !caller.OwnerAuthority {
		return nil, true, admissionRefused("Another person's request can't ask your teammates. Ask in your own chat.")
	}
	// Explicit local-owner aliases (person:owner / person:me / person:user) always create a private
	// local Needs-you card on this machine/server, even when the project is joined to a Team (#5060).
	if inbox == "" && isLocalOwnerAlias(who) {
		out, err := api.sendAgentSoloRequest(ctx, userID, caller, target, message, submission, args)
		return out, true, err
	}
	if IsLocalMode() && inbox == "" {
		// A Mac app chat asks through its Crew's Team server, as its own app agent there.
		// (A send into such a thread already goes there: its inbox is a network address.)
		project := agentCallerCrewProject(caller)
		b, err := crewroot.ReadSync(project)
		joined := project != "" && err == nil && b != nil && b.Side == "local" && b.ConnectionID != ""
		if joined {
			out, err := api.desktopAgentNetworkMessage(ctx, userID, caller, "network:"+b.ConnectionID+":"+target, desktopAgentNetworkRequest{Message: message, SubmissionID: submission, Status: stringToolArg(args, "status"), ExpectsReply: true, TaskArgs: agentTaskArgs(args)})
			return out, true, err
		}
		// Solo Mac project (no Team): allow asking the owner directly with a Needs-you button card (#5026).
		out, err := api.sendAgentSoloRequest(ctx, userID, caller, target, message, submission, args)
		return out, true, err
	}
	if inbox == "" {
		t, row, asker, teamErr := api.agentTeamOfCaller(ctx, userID, caller)
		if teamErr != nil {
			out, err := api.sendAgentSoloRequest(ctx, userID, caller, target, message, submission, args)
			return out, true, err
		}
		out, err := api.sendResolvedTeamRequest(ctx, t, row, asker, target, message, submission, args)
		return out, true, err
	}
	if strings.EqualFold(strings.TrimSpace(stringToolArg(args, "status")), "done") {
		out, err := api.withdrawAgentPersonRequest(ctx, userID, caller, inbox, message)
		return out, true, err
	}
	return nil, true, agentTeamThreadRefusal(ctx, userID, caller, inbox)
}

// externalAgentTeamSend is agentTeamToolSend for an AgentBridge agent over MCP or the CLI.
func (api *StreamingAPI) externalAgentTeamSend(r *http.Request, claims *UserClaims, args map[string]any) (map[string]any, bool, error) {
	inbox, target := strings.TrimSpace(externalArg(args, "inbox_id")), externalArg(args, "target")
	if _, teamTarget := agentTeamTarget(target); inbox == "" && !teamTarget {
		return nil, false, nil
	}
	caller, err := api.externalMessageCaller(r.Context(), claims, args)
	if err != nil {
		if inbox != "" {
			return nil, false, nil
		}
		return nil, true, err
	}
	if caller.NamedAgentID == "" {
		if inbox != "" {
			return nil, false, nil
		}
		return nil, true, fmt.Errorf("Use your registered AgentBridge identity (agent_name) to ask a person")
	}
	// A Mac app chat running someone else's request is limited to public targets; that excludes its Team.
	if restricted, _ := args["public_only"].(bool); restricted && inbox == "" {
		return nil, true, admissionRefused("Another person's request can't ask your teammates. Ask in your own chat.")
	}
	return api.agentTeamToolSend(context.WithoutCancel(r.Context()), claims.UserID, caller, args)
}

// agentCallerCrewProject is the Crew the calling chat belongs to. A Mac app chat that
// runs as a hosted AgentBridge agent sends as that agent, so its Crew is on its origin.
func agentCallerCrewProject(caller triggerLinkCaller) string {
	if caller.Stamp.Type == triggerCallerCrew {
		return caller.Stamp.ID
	}
	if o := caller.BridgeOrigin; o != nil && caller.OwnerAuthority && o.Kind == triggerCallerCrew && !o.External {
		return o.ID
	}
	return ""
}

// teamPersonPeerAllowed: a person asked in a Team request answers in that thread, and the asking agent hears the
// answer (and may read the thread) while both are still in the Team.
func teamPersonPeerAllowed(user string, peer agentMessageEndpoint) bool {
	if peer.Kind == agentSoloPersonKind {
		return peer.UserID == user
	}
	if peer.Kind != agentTeamPersonKind {
		return false
	}
	t, err := readCrewTeam(peer.ID)
	return err == nil && t.On && t.member(user) && t.member(peer.UserID)
}
