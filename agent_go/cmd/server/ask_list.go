package server

import (
	"context"
	"log"
	"net/http"
	"sort"
	"time"

	"github.com/gorilla/mux"
)

type askThreadRow struct {
	Time            time.Time `json:"time"`
	ThreadID        string    `json:"thread_id"`
	Source          string    `json:"source"`
	Caller          string    `json:"caller"`
	QuestionPreview string    `json:"question_preview"`
	Status          string    `json:"status"`
	Synced          bool      `json:"synced"`
}

// A display projection, not a conversation export. Never read the seed,
// tool events, files or internal notices into these fields.
type askDetailExchange struct {
	Question string    `json:"question"`
	Answer   string    `json:"answer"`
	SentAt   time.Time `json:"sent_at"`
}

type askThreadItem struct {
	Details   []askDetailExchange
	Row       askThreadRow
	Revision  int
	Exchanges []askExcerpt
}

func askMaintainedAgent(ctx context.Context, viewer, project, id string) (orgSharedBotRow, bool) {
	if viewer == "" || project == "" || id == "" || !crewTeamAccountActive(viewer) {
		return orgSharedBotRow{}, false
	}
	for _, row := range listOrgSharedBots(ctx, viewer) {
		if row.ID == id && row.ProjectID == project && row.CanMaintain && row.MakerID != "" && row.ChatKey != "" {
			return row, true
		}
	}
	return orgSharedBotRow{}, false
}

func askMailboxItem(c agentConversation, d int, main ProductConversationRecord, maker string, after int) (askThreadItem, bool) {
	receiver, source := c.Endpoints[d], c.Endpoints[1-d]
	if receiver.UserID != maker || receiver.PublishedAgent != main.ConversationKey || receiver.AskMainSession != main.SessionID || receiver.PublishedAsker != publishedAsker(source) || receiver.ReplyInbox != c.ID || !boundAskThread(receiver) {
		return askThreadItem{}, false
	}
	var item askThreadItem
	unfinished := false
	for _, m := range c.Messages {
		if m.From == d || m.Kind != "" || m.MessageType != "request" {
			continue
		}
		preview := safeAskProse(m.Text)
		if preview == "" || len(m.Attachments) > 0 || len(m.Files) > 0 {
			preview = "Question omitted"
		}
		row := askThreadRow{Time: m.SentAt, Source: askThreadSource(source), Caller: crewTeamClip(firstNonEmptyTrimmed(safeAskProse(source.Label), "Teammate"), 90), ThreadID: receiver.ChatKey, QuestionPreview: crewTeamClip(preview, 160), Status: "running"}
		reply, replied := agentTaskLatestReply(c, m)
		detail := askDetailExchange{Question: preview, SentAt: m.SentAt}
		if replied && reply.From == d && reply.Kind == "" && len(reply.Files) == 0 && len(reply.Attachments) == 0 {
			detail.Answer = safeAskProse(reply.Text)
		}
		item.Details = append(item.Details, detail)
		state, _ := agentTaskState(c, m, time.Now())
		switch {
		case m.Delivery == "failed" || state == "stalled":
			row.Status = "failed"
		case m.Delivery == "pending" || m.Delivery == "dispatching":
			row.Status = "queued"
		case state == "blocked" || state == "needs_you" || state == agentTaskAwaitingParent:
			row.Status = "waiting"
		case state == "done" && replied && agentTaskReplyCloses(reply):
			row.Status = "finished"
			if reply.Sequence > item.Revision {
				item.Revision = reply.Sequence
			}
			if reply.Sequence > after {
				item.Exchanges = append(item.Exchanges, askExcerpt{Question: preview, Answer: detail.Answer})
			}
		}
		if row.Status != "finished" && row.Status != "failed" {
			unfinished = true
		}
		item.Row = row
	}
	if item.Row.ThreadID == "" {
		return askThreadItem{}, false
	}
	if item.Row.Status == "finished" {
		if unfinished {
			item.Row.Status = "waiting"
		} else if item.Revision <= after {
			item.Row.Status = "synced"
			item.Row.Synced = true
		}
	}
	return item, true
}
func askItems(ctx context.Context, agent orgSharedBotRow, main ProductConversationRecord, checkpoint map[string]int) ([]askThreadItem, error) {
	s, err := readAgentMessageSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	items, err := slackAskItems(ctx, agent.MakerID, main, checkpoint)
	if err != nil {
		return nil, err
	}
	for _, c := range s.Conversations {
		for i, d := range c.Endpoints {
			if d.PublishedAgent != agent.ChatKey {
				continue
			}
			if item, ok := askMailboxItem(c, i, main, agent.MakerID, checkpoint[d.ChatKey]); ok {
				items = append(items, item)
			}
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Row.Time.Equal(items[j].Row.Time) {
			return items[i].Row.ThreadID < items[j].Row.ThreadID
		}
		return items[i].Row.Time.After(items[j].Row.Time)
	})
	return items, nil
}

func (api *StreamingAPI) handleAskThreads(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	refuse := func(code int, reason string) {
		log.Printf("[ASK_THREAD] event=refused reason=%s", reason)
		externalError(w, code, reason, "Asks are unavailable for this agent.")
	}
	if (!askThreadsEnabled() && r.Method != http.MethodGet) || IsLocalMode() {
		refuse(404, "feature_off")
		return
	}
	claims := GetUserFromContext(r.Context())
	if claims == nil || claims.UserID == "" {
		refuse(401, "sign_in")
		return
	}
	if claims.AccessToken != nil || claims.ExecutionPrincipal != nil || claims.Scope != "" || claims.BotRouteGrant != "" {
		refuse(403, "person_required")
		return
	}
	vars := mux.Vars(r)
	agent, allowed := askMaintainedAgent(r.Context(), claims.UserID, vars["project"], vars["agent"])
	if !allowed {
		refuse(403, "maintainer_required")
		return
	}
	main, _, ok, err := defaultProductConversationRegistryStore().lookupEntryWithIdentity(r.Context(), agent.MakerID, crewProfileID, agent.ChatKey)
	if err != nil || !ok || main.SessionID == "" {
		refuse(409, "agent_missing")
		return
	}
	path, err := askSyncPath(agent.MakerID, main)
	if err != nil {
		refuse(503, "checkpoint_unavailable")
		return
	}
	if r.Method == http.MethodPost {
		api.handleAskSync(w, r, agent, main, path)
		return
	}
	st, err := readAskSync(path)
	if err != nil {
		refuse(503, "checkpoint_unavailable")
		return
	}
	items, err := askItems(r.Context(), agent, main, st.Checkpoint)
	if err != nil {
		refuse(503, "mailbox_unavailable")
		return
	}
	canConfigure := agent.CanMaintain && api.projectActions != nil && askThreadsEnabled()
	if ids, present := r.URL.Query()["thread_id"]; present {
		if len(ids) != 1 || ids[0] == "" {
			refuse(400, "invalid_thread")
			return
		}
		// Search only this agent's authorized projection, never a supplied session.
		for _, item := range items {
			if item.Row.ThreadID == ids[0] {
				externalJSON(w, map[string]any{"ask": item.Row, "exchanges": item.Details, "can_configure": canConfigure})
				return
			}
		}
		refuse(404, "thread_unavailable")
		return
	}
	rows := make([]askThreadRow, 0, len(items))
	for _, item := range items {
		rows = append(rows, item.Row)
	}
	externalJSON(w, map[string]any{"asks": rows, "trigger": st.Trigger, "cron": st.Cron, "can_configure": canConfigure})
}
