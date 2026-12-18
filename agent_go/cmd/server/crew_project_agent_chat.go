package server

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	storeEvents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/redaction"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// Project admission comes from current project seats, not a Pair invitation,
// including direct Users when there is no linked Team.
func (api *StreamingAPI) handleProjectAgents(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	project := mux.Vars(r)["project"]
	ctx := r.Context()
	claims := GetUserFromContext(ctx)
	write := r.Method == http.MethodPost
	user := ""
	if claims != nil {
		user = claims.UserID
	}
	// A Mac project's online copy, or any project not on this server, has no online agents to share (steady refusal).
	if !crewLivesOnServer(project) {
		logOnChange("project_agent_refused|"+project+"|"+user, "[PROJECT_AGENT] event=refused project=%q user=%q reason=not_online_project", project, user)
		externalError(w, 403, "not_online_project", "This project runs on a Mac; its agents are shared from there.")
		return
	}
	if !websiteDeviceClaims(claims) || !crewTeamClaims(claims, project, write) || !crewServerProjectHasPerson(project, user) {
		logOnChange("project_agent_refused|"+project+"|"+user, "[PROJECT_AGENT] event=refused project=%q user=%q reason=project_access", project, user)
		externalError(w, 403, "project_access", "Open a project you have access to.")
		return
	}
	tab := r.URL.Query().Get("tab")
	if tab == "" && !write {
		// The project's Team agents (crew_shared_server_agent.go). Its maker already has it in their own agent
		// list, so the menu lists it once.
		agents := map[string]string{}
		origins := map[string]string{}
		mine := []string{}
		for k, a := range projectTeamAgentsFor(ctx, project, claims.UserID) {
			agents[crewAgentKeyTab(k)] = a.Title
			if a.ContinuedFromMac {
				origins[crewAgentKeyTab(k)] = crewPersonShortName(a.StorageUser)
				logOnChange("continued_project_row|"+claims.UserID+"|"+k, "[CONTINUE_ONLINE] event=project_row project=%s chat=%s viewer=%s own=%t nested=false", project, k, claims.UserID, a.StorageUser == claims.UserID)
			}
			if a.StorageUser == claims.UserID {
				mine = append(mine, crewAgentKeyTab(k))
			}
		}
		slices.Sort(mine)
		noteProjectActivity(project, claims.UserID, clientWhere(r.UserAgent()))
		logOnChange("project_agent_list|"+project+"|"+claims.UserID, "[PROJECT_AGENT] event=list_shown project=%q viewer=%q shared=%d in_own_list=%d", project, claims.UserID, len(agents), len(mine))
		externalJSON(w, map[string]any{"agents": agents, "mine": mine, "continued_from_mac": origins})
		return
	}
	key := project + codeChatSideMarker + tab
	a, ok := projectAgentForViewer(ctx, project, claims.UserID, key)
	if !ok {
		if t, hasTeam := readCrewServerTeamCached(project); hasTeam {
			now := crewPairNow()
			for _, reg := range t.Agents {
				if reg.ChatKey == key && reg.hadTimedPairExpiredAt(now) {
					logTeamShareDecision("refused", project, reg.ID, claims.UserID, crewTeamAudienceOnlyMe, "none", reg.PairExpiresAt, "pair_expired")
					externalError(w, 403, "pair_expired", "This shared session ended.")
					return
				}
			}
		}
		log.Printf("[PROJECT_AGENT] event=refused project=%q user=%q chat=%q reason=not_team_agent", project, claims.UserID, key)
		externalError(w, 403, "agent_unavailable", "This agent is no longer shared with the Team. Refresh to see the project's agents.")
		return
	}
	root := crewProjectRootByID(project)
	if !write {
		noteProjectActivity(project, claims.UserID, clientWhere(r.UserAgent()))
		// The event subscription is a wake-up, not a grant to read the raw event stream.
		cursor := -1
		if api.eventStore != nil {
			sub := api.eventStore.Subscribe(a.Session)
			defer api.eventStore.Unsubscribe(a.Session, sub)
			cursor, _ = api.eventStore.GetLatestEventIndex(a.Session)
			if r.URL.Query().Get("after") == strconv.Itoa(cursor) {
				wait := 5 * time.Second
				if api.sessionTurnRunning(a.Session) {
					wait = time.Second
				}
				select {
				case <-ctx.Done():
					return
				case <-sub.Ch:
				case <-time.After(wait):
				}
				if current, valid := projectAgentForViewer(ctx, project, claims.UserID, key); !valid || current != a || !crewTeamClaims(claims, project, false) {
					if t, hasTeam := readCrewServerTeamCached(project); hasTeam {
						now := crewPairNow()
						for _, reg := range t.Agents {
							if reg.ChatKey == key && reg.hadTimedPairExpiredAt(now) {
								logTeamShareDecision("refused", project, reg.ID, claims.UserID, crewTeamAudienceOnlyMe, "none", reg.PairExpiresAt, "pair_expired")
								externalError(w, 403, "pair_expired", "This shared session ended.")
								return
							}
						}
					}
					log.Printf("[PROJECT_AGENT] event=refused project=%q reason=access_changed", project)
					externalError(w, 403, "agent_unavailable", "This agent is no longer shared with the Team. Refresh to see the project's agents.")
					return
				}
				noteProjectActivity(project, claims.UserID, clientWhere(r.UserAgent()))
				cursor, _ = api.eventStore.GetLatestEventIndex(a.Session)
			}
		}
		raw, found := api.readServerChatJSONForTeamSearch(a.StorageUser, a.Session, root)
		var saved struct {
			History []llmtypes.MessageContent `json:"conversation_history"`
			Events  []codeChatEventRecord     `json:"ui_events"`
		}
		if !found || json.Unmarshal(raw, &saved) != nil {
			externalError(w, 409, "history_pending", "Waiting for the conversation to be saved.")
			return
		}
		// Only the runtime bound to this project conversation is relevant. Do
		// not serialize the full record or any account/connection settings.
		record, identity, exists, err := defaultProductConversationRegistryStore().lookupEntryWithIdentity(ctx, a.StorageUser, crewProfileID, key)
		if err != nil || !exists || record.SessionID != a.Session {
			log.Printf("[PROJECT_AGENT] event=refused project=%q reason=binding_changed", project)
			externalError(w, 403, "agent_unavailable", "This agent is no longer shared with the Team. Refresh to see the project's agents.")
			return
		}
		runtime := api.runtimeInfoForRecord(ctx, a.StorageUser, record, identity)
		model := firstNonEmptyTrimmed(record.ModelID, runtime.ModelID)
		lines := projectChatLines(saved.History, saved.Events, claims.UserID)
		working := api.sessionTurnRunning(a.Session)
		partial := ""
		var tail []codeChatEventRecord
		if api.eventStore != nil {
			rows := api.eventStore.GetEvents(a.Session, storeEvents.GetEventsOptions{SinceIndex: max(-1, cursor-storeEvents.MaxPollingLimit), IncludeStreaming: true}).Events
			tail = projectLiveEvents(saved.Events, rows)
			if len(tail) > 0 {
				lines = joinProjectLiveLines(lines, projectChatLines(nil, tail, claims.UserID))
			}
			if preview := teamVisibleReply(rows, redaction.Text, a.Session); working && preview.Typing {
				partial = preview.LastMessage
			}
		}
		activity := attachProjectActivity(lines, saved.Events, tail)
		// Whole transcript blocks are already durable updates, never echo them
		// as a second streaming bubble. Only deltas need a transient preview.
		if working && api.eventStore != nil && len(lines) > 0 {
			last := &lines[len(lines)-1]
			if n := len(last.Activity); n > 0 && last.Activity[n-1].Data["content"] == partial {
				partial = ""
			}
			if phase, label, at := api.eventStore.TurnPhaseSnapshot(a.Session); phase != "" && last.submission != "" {
				since := at.UTC().Format(time.RFC3339Nano)
				last.Activity = append(last.Activity, projectChatActivity{Type: "turn_phase", At: since, Data: map[string]any{"phase": phase, "text": redaction.Text(label), "since": since}})
			}
		}
		receipts := 0
		represented := make(map[string]bool)
		for _, line := range lines {
			if line.submission != "" {
				represented[line.submission] = true
			}
			if line.ClientID != "" {
				receipts++
			}
		}
		queue := api.projectChatQueue(ctx, a.StorageUser, a.Session, claims.UserID, represented)
		logOnChange("project_agent_history|"+a.Session+"|"+claims.UserID, "[PROJECT_AGENT] event=history project=%q session=%q viewer=%q lines=%d working=%t model=%q activity=%d receipts=%d saved_events=%d live_events=%d queued=%d", project, a.Session, claims.UserID, len(lines), working, model, activity, receipts, len(saved.Events), len(tail), len(queue))
		// The composer follows the same check a send gets (#8602): Can type on this chat, or its maker.
		canType, typeReason := projectAgentCanType(ctx, project, key, a.Session, a.StorageUser, claims.UserID)
		logOnChange("project_agent_can_type|"+a.Session+"|"+claims.UserID, "[PROJECT_AGENT] event=can_pair_write project=%q session=%q viewer=%q allowed=%t reason=%s", project, a.Session, claims.UserID, canType, typeReason)
		rev := appDigest(lines)
		out := map[string]any{"model_id": model, "cli": runtime.CLI, "engine": runtime.Engine, "reasoning_effort": runtime.ReasoningEffort,
			"purpose": redaction.Text(identity.Purpose), "queue": queue, "working": working, "partial": partial, "revision": rev, "cursor": cursor, "can_pair_write": canType}
		if t, hasTeam := readCrewServerTeamCached(project); hasTeam {
			if reg, found := t.registeredAgent(a.StorageUser, key); found {
				if exp := reg.activePairExpiresAt(crewPairNow()); exp != "" {
					out["pair_expires_at"] = exp
				}
			}
		}
		if r.URL.Query().Get("revision") != rev {
			out["lines"] = lines
		}
		externalJSON(w, out)
		return
	}
	var in struct {
		Message      string `json:"message"`
		SubmissionID string `json:"submission_id"`
		DeliveryMode string `json:"delivery_mode"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in) != nil || strings.TrimSpace(in.Message) == "" || !validChatDeliveryMode(in.DeliveryMode) || crewPairChatOwnerOnlySlash(in.Message) {
		externalError(w, 400, "invalid_message", "Type a message, not a setup command.")
		return
	}
	rec, _, found, err := defaultProductConversationRegistryStore().lookupEntryWithIdentity(ctx, a.StorageUser, crewProfileID, key)
	if err != nil || !found || rec.SessionID != a.Session || !crewServerProjectMaker(project, a.StorageUser) {
		log.Printf("[PROJECT_AGENT] event=refused project=%q user=%q reason=runtime_unavailable", project, claims.UserID)
		externalError(w, 409, "runtime_unavailable", "This agent's chat is unavailable. Ask its maker to check it.")
		return
	}
	sender := claims.UserID
	if ok, why := projectAgentCanType(ctx, project, key, a.Session, a.StorageUser, sender); !ok {
		log.Printf("[PROJECT_AGENT] event=refused project=%q user=%q chat=%q reason=%s", project, sender, key, why)
		status, code, msg := projectAgentTypeRefusal(why)
		externalError(w, status, code, msg)
		return
	}
	name := firstNonEmptyTrimmed(crewPersonShortName(sender), sender)
	id := "project-" + uuid.NewString()
	if parsed, err := uuid.Parse(strings.TrimPrefix(in.SubmissionID, "pair-")); err == nil {
		id = "project-" + sender + "-" + parsed.String()
	}
	ctx = context.WithValue(ctx, UserContextKey, &UserClaims{UserID: a.StorageUser, Username: a.StorageUser})
	ctx = context.WithValue(ctx, crewMacSharedAskKey{}, &crewMacSharedAsk{Sender: sender, SenderName: name, Owner: rec, Typed: true})
	log.Printf("[PROJECT_AGENT] event=send project=%q user=%q chat=%q submission=%q mode=%q", project, sender, key, id, in.DeliveryMode)
	api.dispatchSharedChat(w, ctx, a.Session, sender, name, in.Message, "", id, nil, AgentProfileChatRequest{ConversationKey: key, DeliveryMode: apicontract.ChatDeliveryMode(in.DeliveryMode)})
}

// Project viewers see only admitted project messages. The storage user's
// other queued work and private Pair inputs are not project activity.
func (api *StreamingAPI) projectChatQueue(ctx context.Context, owner, session, viewer string, represented map[string]bool) []crewPairQueuedRow {
	turns, err := api.readConversationTurnQueue(ctx, owner)
	if err != nil {
		logOnChange("project_queue|"+session, "[PROJECT_AGENT] event=queue_unavailable session=%q reason=read_failed", session)
		return nil
	}
	rows := []crewPairQueuedRow{}
	for _, turn := range turns {
		if turn.UserID != owner || turn.SessionID != session {
			continue
		}
		meta := queuedTurnDisplayAttribution(session, turn)
		id, _ := meta["client_message_id"].(string)
		sender, _ := meta["sender_user_id"].(string)
		text, _ := meta["display_content"].(string)
		label, _ := meta["sender_label"].(string)
		if represented[id] || meta["source"] != "team_pair" || projectInputID(id, sender) == "" || text == "" {
			continue
		}
		key := appDigest(id)
		if sender == viewer {
			key = "pair-" + strings.TrimPrefix(id, "project-"+viewer+"-")
			label = "You"
		}
		rows = append(rows, crewPairQueuedRow{ID: key, Message: redaction.Text(text), SenderLabel: redaction.Text(label), Started: turn.StartedAt != nil})
	}
	return rows
}

// Strip only generated envelopes on the shared read path, including transcripts
// saved before sharing. Do not flatten the person's paragraphs or rewrite storage.
func projectAgentUserText(raw string) (string, string) {
	text := strings.TrimSpace(raw)
	for {
		before := text
		text = cleanChatHistoryQuery(text)
		if strings.HasPrefix(text, continuityNoticeOpen) {
			if _, rest, ok := strings.Cut(text, continuityNoticeClose+sessionModeSplit); ok {
				text = strings.TrimSpace(rest)
			} else if strings.HasSuffix(text, continuityNoticeClose) {
				return "", ""
			}
		}
		if text == before {
			break
		}
	}
	for _, marker := range []string{chatRepliesMarker, turnContextMarker} {
		if i := strings.LastIndex(text, "\n\n"+marker); i >= 0 {
			tail := strings.TrimSpace(text[i+2+len(marker):])
			if strings.HasPrefix(tail, "Reminder:") || strings.HasPrefix(tail, "Plan turn:") || strings.HasPrefix(tail, "This message is not from") || strings.HasPrefix(tail, "Worker:") || strings.HasPrefix(tail, "Current local time:") || strings.HasPrefix(tail, dictatedTurnContextNote) || strings.Contains(tail, "\nCurrent local time:") {
				text = strings.TrimSpace(text[:i])
			}
		}
	}
	// The first turn from another person can prepend whenOthersAskNote.
	// Only drop that envelope when followed by the matching Pair header.
	if first, rest, ok := strings.Cut(text, "\n\n"); ok {
		note, _, _ := strings.Cut(first, "\n")
		asker, owner, found := strings.Cut(strings.TrimPrefix(note, "["), " is asking, not ")
		if found && strings.HasPrefix(note, "[") && strings.HasSuffix(owner, ".]") &&
			strings.HasPrefix(rest, crewPairChatPrompt(asker, "")+"\n\n") {
			text = rest
		}
	}
	if first, body, ok := strings.Cut(text, "\n\n"); ok && strings.HasPrefix(first, "[Teammate message from ") && strings.HasSuffix(first, " in your shared chat — reply directly in this chat]") {
		name := strings.TrimSuffix(strings.TrimPrefix(first, "[Teammate message from "), " in your shared chat — reply directly in this chat]")
		return body, name
	}
	return text, ""
}

// Saved history lags the chat stream, especially while several sends are
// queued. Only project-attributed main execution inputs, activity and final responses
// may extend it. A pasted user envelope cannot create a receipt.
func projectLiveEvents(saved []codeChatEventRecord, live []storeEvents.Event) []codeChatEventRecord {
	var last time.Time
	seen := make(map[string]bool)
	active := false
	for _, row := range saved {
		if !row.mainChat() {
			continue
		}
		switch row.Type {
		case "user_message":
			active = projectSubmission(row) != ""
		case "unified_completion":
			active = false
		}
		if row.Type != "user_message" && row.Type != "unified_completion" && !projectActivityKind(row.Type) {
			continue
		}
		if at, err := time.Parse(time.RFC3339Nano, row.Timestamp); err == nil && at.After(last) {
			last = at
		}
		if id := row.Data.Data.Metadata.ClientMessageID; id != "" {
			seen[id] = true
		}
	}
	var tail []codeChatEventRecord
	for _, event := range live {
		if event.Data == nil || !mainChatEvent(event.SessionID, event.ExecutionID, event.ExecutionKind, event.Data.HierarchyLevel) || (event.Type != "user_message" && event.Type != "unified_completion" && !projectActivityKind(event.Type)) {
			continue
		}
		if !event.Timestamp.After(last) {
			continue
		}
		if event.Type == "user_message" {
			active = false
		} else if !active {
			continue
		}
		var row codeChatEventRecord
		data, err := json.Marshal(event.Data.Data)
		if err != nil || json.Unmarshal(data, &row.Data.Data) != nil {
			continue
		}
		row.SessionID, row.ExecutionID, row.ExecutionKind = event.SessionID, event.ExecutionID, event.ExecutionKind
		row.Data.HierarchyLevel = event.Data.HierarchyLevel
		row.Type = event.Type
		row.Timestamp = event.Timestamp.UTC().Format(time.RFC3339Nano)
		if event.Type == "user_message" {
			id := projectSubmission(row)
			if id == "" {
				continue
			}
			active = true
			if seen[id] {
				continue
			}
			seen[id] = true
		} else if event.Type == "unified_completion" {
			active = false
		}
		tail = append(tail, row)
	}
	return tail
}

// A model-only snapshot may already include the newest live messages. Replace
// that overlap with receipts rather than duplicating the turn. Use only a
// contiguous boundary, never a search for a matching prompt elsewhere.
func joinProjectLiveLines(lines, tail []projectChatLine) []projectChatLine {
	for n := min(len(lines), len(tail)); n > 0; n-- {
		if slices.EqualFunc(lines[len(lines)-n:], tail[:n], func(a, b projectChatLine) bool {
			if a.ClientID != "" && b.ClientID != "" {
				return a.ClientID == b.ClientID
			}
			return a.At == "" && a.Role == b.Role && a.Text == b.Text
		}) {
			return append(lines[:len(lines)-n], tail...)
		}
	}
	return append(lines, tail...)
}

// Only allow display text and viewer-relative attribution across the project boundary.
type projectChatLine struct {
	Role       string `json:"role"`
	Text       string `json:"text"`
	Sender     string `json:"sender,omitempty"`
	Mine       bool   `json:"mine,omitempty"`
	ClientID   string `json:"client_id,omitempty"`
	At         string `json:"at,omitempty"`
	submission string
	Activity   []projectChatActivity `json:"activity,omitempty"`
}

func projectChatLines(history []llmtypes.MessageContent, events []codeChatEventRecord, viewer string) []projectChatLine {
	visible := []projectChatLine{}
	for _, e := range events {
		item, ok := codeTurnItemFromEvent(e, strings.TrimSpace)
		if !ok || item.Role == "tool" || !e.mainChat() {
			continue
		}
		row := projectChatLine{Role: item.Role, At: item.At, Text: item.Text}
		if row.Role == "you" {
			row.Role = "user"
			meta := e.Data.Data.Metadata
			if meta.Source == "team_pair" {
				row.Text = meta.DisplayContent
				row.Sender = meta.SenderLabel
			} else {
				row.Sender = item.Sender
			}
			body, label := projectAgentUserText(row.Text)
			row.Text = body
			if row.Sender == "" {
				row.Sender = label
			}
			row.submission = projectSubmission(e)
			row.Mine = viewer != "" && item.SenderID == viewer
			if row.Mine && row.submission != "" {
				row.ClientID = "pair-" + strings.TrimPrefix(row.submission, "project-"+viewer+"-")
			}
		}
		row.Text = redaction.Text(row.Text)
		row.Sender = redaction.Text(row.Sender)
		if row.Text != "" {
			visible = append(visible, row)
		}
	}
	if len(history) == 0 {
		return visible
	}
	// Match saved model turns to their UI receipts from the newest end. An
	// incomplete event window must not drop pre-promotion history or duplicate it.
	type matchKey struct{ role, text string }
	receipts := map[matchKey][]int{}
	for i, row := range visible {
		k := matchKey{row.Role, row.Text}
		receipts[k] = append(receipts[k], i)
	}
	lines := []projectChatLine{}
	for _, m := range history {
		row := projectChatLine{Text: crewTeamMessageText(m)}
		switch strings.ToLower(string(m.Role)) {
		case "human", "user":
			row.Role = "user"
			row.Text, row.Sender = projectAgentUserText(row.Text)
			row.Sender = redaction.Text(row.Sender)
		case "assistant", "ai":
			row.Role = "assistant"
		default:
			continue
		}
		row.Text = redaction.Text(row.Text)
		if row.Text != "" {
			lines = append(lines, row)
		}
	}
	if len(lines) == 0 {
		return visible
	}
	// First match from the oldest end when UI has a complete prefix:
	// a just-sent repeat ("ok", "ok") must not consume the old receipt.
	if len(visible) >= len(lines) && slices.EqualFunc(lines, visible[:len(lines)], func(a, b projectChatLine) bool { return a.Role == b.Role && a.Text == b.Text }) {
		return visible
	}
	tail := len(visible)
	for i := len(lines) - 1; i >= 0; i-- {
		k := matchKey{lines[i].Role, lines[i].Text}
		matches := receipts[k]
		if n := len(matches); n > 0 {
			at := matches[n-1]
			if i == len(lines)-1 {
				tail = at + 1
			}
			match := visible[at]
			receipts[k] = matches[:n-1]
			if match.Sender == "" {
				match.Sender = lines[i].Sender
			}
			lines[i] = match
		}
	}
	// Retain older pre-promotion messages; append a verified UI tail that
	// has not made its way into model history yet.
	if tail < len(visible) && (visible[tail].Role == "user" || lines[len(lines)-1].Role == "user") {
		return append(lines, visible[tail:]...)
	}
	return lines
}
