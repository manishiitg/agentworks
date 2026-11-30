package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

// Solo Needs-you cards (#5026): any agent in a non-Team project (live,
// background, or scheduled) can ask the project owner with 1–3 buttons via
// messages target=person:owner (or person:me / owner name). Stored in the same
// agent_messages thread model as Team Needs-you cards, without requiring a Team.
const agentSoloPersonKind = "solo_person"

type soloWorkNeed struct {
	ID          string             `json:"id"`
	InboxID     string             `json:"inbox_id"`
	Line        string             `json:"line"`
	Message     string             `json:"message,omitempty"`
	Link        string             `json:"link,omitempty"`
	Links       []string           `json:"links,omitempty"`
	Files       []crewTeamTaskFile `json:"files,omitempty"`
	For         string             `json:"for"`
	ForMe       bool               `json:"for_me"`
	Buttons     []string           `json:"buttons"`
	Agent       string             `json:"agent"`
	Person      string             `json:"person"`
	Mine        bool               `json:"mine"`
	Solo        bool               `json:"solo"`
	State       string             `json:"state"`
	At          time.Time          `json:"at"`
	ProjectID   string             `json:"project_id,omitempty"`
	SessionID   string             `json:"session_id,omitempty"`
	ChatKey     string             `json:"chat_key,omitempty"`
}

func isLocalOwnerAlias(rawWho string) bool {
	switch strings.ToLower(strings.TrimSpace(rawWho)) {
	case "owner", "me", "user":
		return true
	}
	return false
}

func isSoloOwnerTarget(rawWho, userID string) bool {
	who := strings.ToLower(strings.TrimSpace(rawWho))
	if who == "" {
		return false
	}
	if isLocalOwnerAlias(who) {
		return true
	}
	if who == strings.ToLower(strings.TrimSpace(userID)) {
		return true
	}
	if label := strings.ToLower(strings.TrimSpace(shareOwnerLabel(userID))); label != "" && who == label {
		return true
	}
	if short := strings.ToLower(strings.TrimSpace(crewPersonShortName(userID))); short != "" && who == short {
		return true
	}
	return false
}

// sendAgentSoloRequest creates an async Needs-you button card addressed to the
// project owner when the calling agent's project has no Team.
func (api *StreamingAPI) sendAgentSoloRequest(ctx context.Context, userID string, caller triggerLinkCaller, rawTarget, message, submission string, args map[string]interface{}) (map[string]interface{}, error) {
	who, _ := agentTeamTarget(rawTarget)
	if !isSoloOwnerTarget(who, userID) {
		log.Printf("[NEEDS_YOU] event=solo_refused reason=not_owner target=%q user=%s", who, userID)
		return nil, admissionRefused("This project isn't in a Team, so you can only ask its owner (target=person:owner).")
	}
	if stringToolArg(args, "status") != "" {
		return nil, fmt.Errorf("A request to a person starts open; leave status out")
	}
	fields, err := agentTaskFieldsFromArgs(args)
	if err != nil {
		return nil, err
	}
	buttons, err := crewWorkNeedButtons(stringSliceFromToolArg(args["buttons"]))
	if err != nil {
		return nil, err
	}
	message = strings.TrimSpace(message)
	if message == "" || len([]rune(message)) > codeChatMessageMaxRune {
		return nil, fmt.Errorf("message must contain 1 to %d characters", codeChatMessageMaxRune)
	}
	files, err := prepareMessageFiles(args)
	if err != nil {
		return nil, err
	}

	asker := api.agentMessageCallerRole(callerMessageEndpoint(userID, caller))
	projectID := agentCallerCrewProject(caller)
	ownerLabel := firstNonEmptyTrimmed(shareOwnerLabel(userID), "Owner")
	dest := agentMessageEndpoint{Kind: agentSoloPersonKind, UserID: userID, ID: projectID, Label: ownerLabel}

	m := agentMessage{
		ID:          "msg-" + uuid.NewString(),
		Sequence:    1,
		From:        0,
		SentAt:      time.Now().UTC(),
		Submission:  submission,
		MessageType: "request",
		Delivery:    "delivered",
		TeamRequest: true,
		Buttons:     buttons,
	}
	m.DeliveredAt = m.SentAt
	m.Text = agentTaskMessageText(fields, message)
	m.Title, m.Ref, m.Files = agentTaskTitle(fields, message), agentTaskRef(fields, message), fields.Files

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
	log.Printf("[NEEDS_YOU] event=created mode=solo inbox=%s request=%s project=%s person=%s agent=%q buttons=%d", c.ID, m.ID, projectID, userID, asker.Label, len(m.Buttons))
	if projectID != "" {
		publishCrewPanelChanged(projectID)
	}
	go notifyTeamNeedCreated(userID, projectID, firstNonEmptyTrimmed(asker.Label, "An agent"))
	out := agentMessageReceipt(c.ID, m)
	out["next"] = "This is pinned in Needs you at the top of the app with your buttons. Their answer comes back to you in this inbox as a reply; carry on with other work until then."
	return out, nil
}

// soloNeedsForUser returns all open solo Needs-you cards addressed to viewer, newest first.
func soloNeedsForUser(ctx context.Context, viewer string) []soloWorkNeed {
	out := []soloWorkNeed{}
	if strings.TrimSpace(viewer) == "" {
		return out
	}
	s, err := readAgentMessageSnapshot(ctx)
	if err != nil {
		return out
	}
	now := time.Now().UTC()
	for _, c := range s.Conversations {
		dest := c.Endpoints[1]
		if dest.Kind != agentSoloPersonKind || dest.UserID != viewer || len(c.Messages) == 0 {
			continue
		}
		m := c.Messages[0]
		state, _ := agentTaskState(c, m, now)
		if state != "open" {
			continue
		}
		asker := c.Endpoints[0]
		links, files := agentTaskLinksAndFiles(c, m)
		ownerLabel := firstNonEmptyTrimmed(dest.Label, shareOwnerLabel(viewer), "Owner")
		out = append(out, soloWorkNeed{
			ID:        m.ID,
			InboxID:   c.ID,
			Line:      m.Title,
			Message:   needMessage(m.Title, m.Text),
			Link:      m.Ref,
			Links:     links,
			Files:     files,
			For:       ownerLabel,
			ForMe:     true,
			Buttons:   m.Buttons,
			Agent:     firstNonEmptyTrimmed(asker.Label, "Agent"),
			Person:    ownerLabel,
			Mine:      true,
			Solo:      true,
			State:     "waiting",
			At:        m.SentAt,
			ProjectID: dest.ID,
			SessionID: asker.Session,
			ChatKey:   asker.ChatKey,
		})
	}
	slices.SortFunc(out, func(a, b soloWorkNeed) int { return b.At.Compare(a.At) })
	return out
}

// answerAgentSoloRequest records the owner's button click / note on a solo Needs-you card
// and wakes the asking agent with the reply.
func (api *StreamingAPI) answerAgentSoloRequest(ctx context.Context, person, messageID, button, comment string) (map[string]any, error) {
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
		return len(c.Messages) > 0 && c.Messages[0].ID == messageID && c.Endpoints[1].Kind == agentSoloPersonKind
	})
	if index < 0 {
		agentMessageMu.Unlock()
		return nil, fmt.Errorf("No request %s found", messageID)
	}
	c := &s.Conversations[index]
	request := c.Messages[0]
	now := time.Now().UTC()
	before, _ := agentTaskState(*c, request, now)
	if c.Endpoints[1].UserID != person {
		agentMessageMu.Unlock()
		log.Printf("[NEEDS_YOU] event=answer_refused mode=solo reason=not_for_you request=%s person=%s", messageID, person)
		return nil, crewWorkRefusal{"not_for_you", "This request is for someone else, so only they can answer it"}
	}
	if before != "open" {
		agentMessageMu.Unlock()
		log.Printf("[NEEDS_YOU] event=answer_refused mode=solo reason=not_waiting request=%s person=%s", messageID, person)
		return nil, crewWorkRefusal{"not_waiting", "That request was already answered"}
	}
	choice := ""
	if strings.TrimSpace(button) != "" || comment == "" {
		at := slices.IndexFunc(request.Buttons, func(b string) bool { return strings.EqualFold(b, strings.TrimSpace(button)) })
		if at < 0 {
			agentMessageMu.Unlock()
			return nil, fmt.Errorf("Answer with one of its buttons, or write a note: %s", strings.Join(request.Buttons, ", "))
		}
		choice = request.Buttons[at]
	}
	name := firstNonEmptyTrimmed(c.Endpoints[1].Label, shareOwnerLabel(person), "Owner")
	text := fmt.Sprintf("%s answered %q: %s. Carry on with that answer.", name, request.Title, choice)
	switch {
	case choice == "":
		text = fmt.Sprintf("%s replied to %q:\n\n%s\n\nCarry on with that answer.", name, request.Title, comment)
	case comment != "":
		text = fmt.Sprintf("%s answered %q: %s.\n\nTheir note:\n%s\n\nCarry on with that answer.", name, request.Title, choice, comment)
	}
	c.Next++
	reply := agentMessage{
		ID:          "msg-" + uuid.NewString(),
		Sequence:    c.Next,
		From:        1,
		SentAt:      now,
		Submission:  "answer-" + request.ID,
		MessageType: "notification",
		ReplyStatus: "done",
		TaskReplyTo: request.ID,
		Text:        text,
	}
	agentTeamDeliveryFor(&s, c, &reply)
	c.Messages = append(c.Messages, reply)
	conversation := *c
	projectID := c.Endpoints[1].ID
	err = saveAgentMessageStore(ctx, s)
	agentMessageMu.Unlock()
	if err != nil {
		return nil, err
	}
	after, _ := agentTaskState(conversation, request, now)
	logAgentTask(conversation, request, before, after, reply)
	log.Printf("[NEEDS_YOU] event=answered mode=solo inbox=%s request=%s button=%q note_chars=%d person=%s", conversation.ID, request.ID, choice, len([]rune(comment)), person)
	if projectID != "" {
		publishCrewPanelChanged(projectID)
	}
	api.kickAgentMessages(conversation.ID)
	return map[string]any{
		"answer":    firstNonEmptyTrimmed(choice, "note"),
		"delivered": true,
		"note":      "Your answer is on its way to " + firstNonEmptyTrimmed(conversation.Endpoints[0].Label, "the agent") + ".",
	}, nil
}

type projectTaskNeedGroup struct {
	ProjectID   string                 `json:"project_id"`
	ProjectName string                 `json:"project_name"`
	Lead        string                 `json:"lead,omitempty"`
	NeedsCount  int                    `json:"needs_count"`
	Tasks       []crewPanelProjectTask `json:"tasks"`
}

func (api *StreamingAPI) projectTaskNeedsForUser(ctx context.Context, viewer string) []projectTaskNeedGroup {
	out := []projectTaskNeedGroup{}
	if api == nil || api.projectActions == nil || strings.TrimSpace(viewer) == "" {
		return out
	}
	projects, err := listAccessibleCrewProjects(ctx, viewer, "")
	if err != nil || len(projects) == 0 {
		return out
	}
	svc := api.projectActions.conditionService()
	seen := make(map[string]struct{}, len(projects))
	for _, item := range projects {
		projectID := strings.TrimSpace(fmt.Sprint(item["id"]))
		if projectID == "" {
			continue
		}
		if _, dup := seen[projectID]; dup {
			continue
		}
		seen[projectID] = struct{}{}
		projectName := strings.TrimSpace(fmt.Sprint(item["name"]))
		if projectName == "" {
			projectName = projectID
		}
		row, ok, err := svc.projectTasksRow(ctx, viewer, projectID)
		if err != nil || !ok || len(row.Tasks) == 0 {
			continue
		}
		var needing []crewPanelProjectTask
		for _, t := range row.Tasks {
			if !t.Done && strings.TrimSpace(t.NeedsYou) != "" {
				needing = append(needing, t)
			}
		}
		if len(needing) == 0 {
			continue
		}
		out = append(out, projectTaskNeedGroup{
			ProjectID:   projectID,
			ProjectName: projectName,
			Lead:        row.Lead,
			NeedsCount:  len(needing),
			Tasks:       needing,
		})
	}
	slices.SortFunc(out, func(a, b projectTaskNeedGroup) int {
		aAt, bAt := int64(0), int64(0)
		if len(a.Tasks) > 0 {
			aAt = a.Tasks[0].At
		}
		if len(b.Tasks) > 0 {
			bAt = b.Tasks[0].At
		}
		if bAt != aAt {
			if bAt > aAt {
				return 1
			}
			return -1
		}
		return strings.Compare(strings.ToLower(a.ProjectName), strings.ToLower(b.ProjectName))
	})
	return out
}

func (api *StreamingAPI) handleNeedsYouList(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	if !crewTeamClaims(claims, "", false) || claims.AccessToken != nil || claims.Scope != "" {
		log.Printf("[NEEDS_YOU] event=http_refused endpoint=list reason=forbidden")
		externalError(w, http.StatusForbidden, "needs_you_forbidden", "Sign in to your own AgentWorks account to view Needs you.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"needs":         soloNeedsForUser(r.Context(), claims.UserID),
		"project_tasks": api.projectTaskNeedsForUser(r.Context(), claims.UserID),
	})
}

func (api *StreamingAPI) handleNeedsYouAnswer(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	if !crewTeamClaims(claims, "", false) || claims.AccessToken != nil || claims.Scope != "" {
		log.Printf("[NEEDS_YOU] event=http_refused endpoint=answer reason=forbidden")
		externalError(w, http.StatusForbidden, "needs_you_forbidden", "Sign in to your own AgentWorks account to answer Needs you.")
		return
	}
	needID := strings.TrimSpace(mux.Vars(r)["id"])
	if needID == "" {
		externalError(w, http.StatusBadRequest, "missing_id", "Missing Needs-you card id.")
		return
	}
	var body struct {
		Button string `json:"button"`
		Note   string `json:"note"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&body); err != nil {
		externalError(w, http.StatusBadRequest, "invalid_body", "Invalid answer payload.")
		return
	}
	out, err := api.answerAgentSoloRequest(r.Context(), claims.UserID, needID, body.Button, body.Note)
	if err != nil {
		var refusal crewWorkRefusal
		if errors.As(err, &refusal) {
			status := http.StatusConflict
			if refusal.code == "not_for_you" {
				status = http.StatusForbidden
			}
			externalError(w, status, refusal.code, refusal.text)
			return
		}
		externalError(w, http.StatusBadRequest, "answer_failed", err.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}
