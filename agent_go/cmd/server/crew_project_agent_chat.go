package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/redaction"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// Project chat is not a Pair: membership comes from current project seats,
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
			agents[crewAgentKeyTab(k)] = a.Title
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
		// Read only human/assistant text. Never expose system prompts, tool arguments,
		// personal runtime metadata or another tab occupying the old address.
		raw, found := api.readServerChatJSONForTeamSearch(a.StorageUser, a.Session, root)
		var saved struct {
			History []llmtypes.MessageContent `json:"conversation_history"`
			Events  []codeChatEventRecord     `json:"ui_events"`
		}
		if !found || json.Unmarshal(raw, &saved) != nil {
			externalError(w, 409, "history_pending", "Waiting for the conversation to be saved.")
			return
		}
		lines := []chatHistoryLine{}
		for _, m := range saved.History {
			role := strings.ToLower(string(m.Role))
			text := crewTeamMessageText(m)
			switch role {
			case "human", "user":
				role = "user"
				text = projectAgentUserText(text)
			case "assistant", "ai":
				role = "assistant"
			default:
				continue
			}
			if text != "" {
				lines = append(lines, chatHistoryLine{Line: len(lines) + 1, Role: role, Text: redaction.Text(text)})
			}
		}
		// Some app chats persist only UI events. Prefer full model history
		// when available: replaying both would duplicate every exchange.
		if len(lines) == 0 {
			for _, event := range saved.Events {
				item, ok := codeTurnItemFromEvent(event, strings.TrimSpace)
				if !ok || item.Role == "tool" {
					continue
				}
				if item.Role == "you" {
					item.Role = "user"
					meta := event.Data.Data.Metadata
					if meta.Source == "team_pair" {
						item.Sender = meta.SenderLabel
						item.Text = meta.DisplayContent
					}
					item.Text = projectAgentUserText(item.Text)
					if item.Sender != "" && item.Text != "" {
						item.Text = item.Sender + ": " + item.Text
					}
				}
				if item.Text != "" {
					lines = append(lines, chatHistoryLine{Line: len(lines) + 1, Role: item.Role, Text: redaction.Text(item.Text)})
				}
			}
			if len(saved.Events) > 0 {
				logOnChange("project_agent_history|"+a.Session, "[PROJECT_AGENT] event=history project=%q session=%q source=ui_events lines=%d", project, a.Session, len(lines))
			}
		}
		externalJSON(w, map[string]any{"lines": lines})
		return
	}
	var in struct {
		Message string `json:"message"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in) != nil || strings.TrimSpace(in.Message) == "" || crewPairChatOwnerOnlySlash(in.Message) {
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
	id := uuid.NewString()
	ctx = context.WithValue(ctx, UserContextKey, &UserClaims{UserID: a.StorageUser, Username: a.StorageUser})
	ctx = context.WithValue(ctx, crewMacSharedAskKey{}, &crewMacSharedAsk{Sender: sender, SenderName: name, Owner: rec})
	ctx = context.WithValue(ctx, deliveredAgentMessageKey{}, crewPairAttribution(sender, name, in.Message, id))
	body, _ := json.Marshal(AgentProfileChatRequest{ConversationKey: key, Message: crewPairChatPrompt(name, in.Message)})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "/api/agent-profiles/work/query", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Session-ID", a.Session)
	req.Header.Set("Idempotency-Key", id)
	log.Printf("[PROJECT_AGENT] event=send project=%q user=%q chat=%q", project, sender, key)
	api.handleAgentProfileChatQuery(w, mux.SetURLVars(req, map[string]string{"id": crewProfileID}))
}

// Strip only generated envelopes on the shared read path, including transcripts
// saved before sharing. Do not flatten the person's paragraphs or rewrite storage.
func projectAgentUserText(raw string) string {
	text := strings.TrimSpace(raw)
	for {
		before := text
		text = cleanChatHistoryQuery(text)
		if strings.HasPrefix(text, continuityNoticeOpen) {
			if _, rest, ok := strings.Cut(text, continuityNoticeClose+sessionModeSplit); ok {
				text = strings.TrimSpace(rest)
			} else if strings.HasSuffix(text, continuityNoticeClose) {
				return ""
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
		return name + ": " + body
	}
	return text
}
