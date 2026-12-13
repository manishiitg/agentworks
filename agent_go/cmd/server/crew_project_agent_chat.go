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
	if !websiteDeviceClaims(claims) || !crewTeamClaims(claims, project, write) || !slices.Contains(projectAgentAudience(project), claims.UserID) {
		log.Printf("[PROJECT_AGENT] event=refused project=%q reason=project_access", project)
		externalError(w, 403, "project_access", "Open a project you have access to.")
		return
	}
	tab := r.URL.Query().Get("tab")
	if tab == "" && !write {
		rows, err := readProjectAgents(project)
		if err != nil {
			externalError(w, 503, "unavailable", "Could not load project agents.")
			return
		}
		agents := map[string]string{}
		for k, a := range rows {
			if projectAgentBindingCurrent(ctx, project, k, a) {
				agents[crewAgentKeyTab(k)] = a.Title
			} else {
				logOnChange("project_agent_binding|"+project+"|"+k, "[PROJECT_AGENT] event=list_skipped project=%q chat=%q reason=stale_binding", project, k)
			}
		}
		externalJSON(w, map[string]any{"agents": agents, "manage": crewServerProjectBuilder(project, claims.UserID)})
		return
	}
	key := project + codeChatSideMarker + tab
	a, ok := projectAgentForViewer(ctx, project, claims.UserID, key)
	if !ok {
		log.Printf("[PROJECT_AGENT] event=refused project=%q user=%q reason=binding_unavailable", project, claims.UserID)
		externalError(w, 403, "agent_unavailable", "Refresh Project agents to see available chats.")
		return
	}
	root := crewProjectRootByID(project)
	if !write {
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
					log.Printf("[PROJECT_AGENT] event=refused project=%q reason=access_changed", project)
					externalError(w, 403, "agent_unavailable", "Refresh Project agents to see available chats.")
					return
				}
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
		lines := projectChatLines(saved.History, saved.Events, claims.UserID)
		working := api.sessionTurnRunning(a.Session)
		partial := ""
		if working && api.eventStore != nil {
			rows := api.eventStore.GetEvents(a.Session, storeEvents.GetEventsOptions{SinceIndex: max(-1, cursor-200), IncludeStreaming: true}).Events
			preview := teamVisibleReply(rows, redaction.Text)
			if preview.Typing {
				partial = preview.LastMessage
			}
		}
		logOnChange("project_agent_history|"+a.Session, "[PROJECT_AGENT] event=history project=%q session=%q lines=%d working=%t", project, a.Session, len(lines), working)
		rev := appDigest(lines)
		out := map[string]any{"working": working, "partial": partial, "revision": rev, "cursor": cursor}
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
	if err != nil || !found || rec.SessionID != a.Session || !crewServerProjectBuilder(project, a.StorageUser) {
		log.Printf("[PROJECT_AGENT] event=refused project=%q user=%q reason=runtime_unavailable", project, claims.UserID)
		externalError(w, 409, "runtime_unavailable", "The original chat is unavailable. Ask a project owner to check setup.")
		return
	}
	sender := claims.UserID
	name := firstNonEmptyTrimmed(crewPersonShortName(sender), sender)
	id := "project-" + uuid.NewString()
	if parsed, err := uuid.Parse(strings.TrimPrefix(in.SubmissionID, "pair-")); err == nil {
		id = "project-" + sender + "-" + parsed.String()
	}
	ctx = context.WithValue(ctx, UserContextKey, &UserClaims{UserID: a.StorageUser, Username: a.StorageUser})
	ctx = context.WithValue(ctx, crewMacSharedAskKey{}, &crewMacSharedAsk{Sender: sender, SenderName: name, Owner: rec})
	log.Printf("[PROJECT_AGENT] event=send project=%q user=%q chat=%q", project, sender, key)
	api.dispatchSharedChat(w, ctx, a.Session, sender, name, in.Message, id, nil, AgentProfileChatRequest{ConversationKey: key, DeliveryMode: apicontract.ChatDeliveryMode(in.DeliveryMode)})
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
	if first, body, ok := strings.Cut(text, "\n\n"); ok && strings.HasPrefix(first, "[Teammate message from ") && strings.HasSuffix(first, " in your shared chat — reply directly in this chat]") {
		name := strings.TrimSuffix(strings.TrimPrefix(first, "[Teammate message from "), " in your shared chat — reply directly in this chat]")
		return body, name
	}
	return text, ""
}

// Only allow display text and viewer-relative attribution across the project boundary.
type projectChatLine struct {
	Role   string `json:"role"`
	Text   string `json:"text"`
	Sender string `json:"sender,omitempty"`
	Mine   bool   `json:"mine,omitempty"`
	At     string `json:"at,omitempty"`
}

func projectChatLines(history []llmtypes.MessageContent, events []codeChatEventRecord, viewer string) []projectChatLine {
	visible := []projectChatLine{}
	for _, e := range events {
		item, ok := codeTurnItemFromEvent(e, strings.TrimSpace)
		if !ok || item.Role == "tool" || e.Data.HierarchyLevel != 0 {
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
			row.Mine = viewer != "" && item.SenderID == viewer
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
	receipts := map[matchKey][]projectChatLine{}
	for _, row := range visible {
		k := matchKey{row.Role, row.Text}
		receipts[k] = append(receipts[k], row)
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
	for i := len(lines) - 1; i >= 0; i-- {
		k := matchKey{lines[i].Role, lines[i].Text}
		matches := receipts[k]
		if n := len(matches); n > 0 {
			match := matches[n-1]
			receipts[k] = matches[:n-1]
			if match.Sender == "" {
				match.Sender = lines[i].Sender
			}
			lines[i] = match
		}
	}
	return lines
}
