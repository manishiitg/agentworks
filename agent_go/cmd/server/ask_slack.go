package server

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/manishiitg/coding-agent-loop/agent_go/cmd/server/services"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Keep connector resume and delivery authoritative. Index only fresh,
// verified channel sessions addressed to a published online teammate.
type slackAskLink struct {
	Key, Session, Caller, Preview string
	Created                       time.Time
}

func slackAskCandidate(msg services.BotIncomingMessage, thread services.ThreadID) bool {
	return msg.Platform == "slack" && msg.PresetProfile != nil && !msg.DirectMessage && msg.ResumeSessionID == "" && msg.UserID != "" && msg.UserEmail != "" && thread.ChannelID != "" && thread.ThreadTS != "" && msg.ChannelID == thread.ChannelID
}
func slackAskRoot(owner string, main ProductConversationRecord) (string, error) {
	p, e := askSyncPath(owner, main)
	return p + ".slack", e
}
func indexSlackAsk(ctx context.Context, owner string, profile agentprofiles.Profile, side ProductConversationRecord, msg services.BotIncomingMessage, thread services.ThreadID) {
	if !slackAskCandidate(msg, thread) || profile.ID != crewProfileID {
		return
	}
	caller, ok := slackDMUserForEmail(msg.UserEmail)
	if !ok || caller == owner {
		return
	}
	route := msg.PresetProfile.ConversationKey
	if side.ConversationKey != slackThreadConversationKey(route, thread) {
		return
	}
	store := defaultProductConversationRegistryStore()
	binding, e := resolveProductConversationBinding(ctx, owner, profile, route)
	if e != nil {
		return
	}
	binding, e = store.resolveProjectMainAddress(ctx, owner, profile, binding)
	if e != nil {
		return
	}
	main, _, ok, e := store.lookupEntryWithIdentity(ctx, owner, crewProfileID, binding.ConversationKey)
	if e != nil || !ok || main.SessionID == side.SessionID || main.SessionID == "" {
		return
	}
	for _, row := range listOrgSharedBots(ctx, caller) {
		if row.MakerID != owner || row.ChatKey != main.ConversationKey || row.CanMaintain || row.ProjectID != crewResourceProjectID(route) {
			continue
		}
		dir, e := slackAskRoot(owner, main)
		if e != nil || os.MkdirAll(dir, 0700) != nil {
			log.Print("[ASK_THREAD] event=refused source=slack reason=index_storage")
			return
		}
		b := askBackground{Owner: owner, Key: side.ConversationKey, Session: side.SessionID, Source: "slack", Asker: caller, Inbox: side.ConversationKey}
		n, e := ensureAskBackground(b, main, nil)
		if e != nil {
			log.Print("[ASK_THREAD] event=refused source=slack reason=background_storage")
			return
		}
		link := slackAskLink{side.ConversationKey, side.SessionID, firstNonEmptyTrimmed(safeAskProse(crewPersonShortName(caller)), "Teammate"), firstNonEmptyTrimmed(safeAskProse(msg.Text), "Question omitted"), time.Now().UTC()}
		data, _ := json.Marshal(link)
		path, _ := askBackgroundPath(owner, side.ConversationKey, side.SessionID)
		if os.WriteFile(filepath.Join(dir, filepath.Base(path)), data, 0600) != nil {
			log.Print("[ASK_THREAD] event=refused source=slack reason=index_write")
			return
		}
		log.Printf("[ASK_THREAD] event=created source=slack thread_id=%s tail_turns=%d", side.ConversationKey, n)
		return
	}
}
func slackAskPrompt(ctx context.Context, owner, key, session string, req *QueryRequest) string {
	if req.BotPlatform != "slack" || req.BotThreadTS == "" || req.BotChannelID == "" || !askThreadsEnabled() || IsLocalMode() {
		return ""
	}
	if slackThreadConversationKey(key, services.ThreadID{ConnectionID: req.BotConnectionID, ChannelID: req.BotChannelID, ThreadTS: req.BotThreadTS}) != key {
		return ""
	}
	b, e := readAskBackground(owner, key, session)
	if e != nil || b.Source != "slack" || b.Inbox != key {
		return ""
	}
	main, _, ok, e := defaultProductConversationRegistryStore().lookupEntryWithIdentity(ctx, owner, crewProfileID, b.MainKey)
	if e != nil || !ok || main.SessionID != b.MainSession {
		return ""
	}
	admitted := false
	for _, row := range listOrgSharedBots(ctx, b.Asker) {
		if row.MakerID == owner && row.ChatKey == b.MainKey && !row.CanMaintain && row.ProjectID == crewResourceProjectID(key) {
			admitted = true
			break
		}
	}
	if !admitted {
		logOnChange("ask_slack|"+session, "[ASK_THREAD] event=refused source=slack reason=audience_changed session=%s", session)
		return ""
	}
	p, e := askSyncPath(owner, main)
	if e != nil {
		return ""
	}
	st, e := readAskSync(p)
	if e != nil {
		return ""
	}
	if st.Checkpoint[key] > b.Checkpoint {
		b.Checkpoint = st.Checkpoint[key]
		b.Tail = nil
		if _, e = ensureAskBackground(b, main, nil); e != nil {
			return ""
		}
		b, e = readAskBackground(owner, key, session)
		if e != nil {
			return ""
		}
	}
	return renderAskBackground(b)
}

func slackAskItem(link slackAskLink, events []codeChatEventRecord, after int) askThreadItem {
	item := askThreadItem{Row: askThreadRow{Time: link.Created, Source: "slack", Caller: link.Caller, ThreadID: link.Key, QuestionPreview: link.Preview, Status: "running"}}
	var q string
	for _, ev := range events {
		if ev.Data.HierarchyLevel != 0 {
			continue
		}
		switch ev.Type {
		case "user_message":
			q = firstNonEmptyTrimmed(safeAskProse(ev.Data.Data.Content), "Question omitted")
			if at, e := time.Parse(time.RFC3339Nano, ev.Timestamp); e == nil {
				item.Row.Time = at
			}
			item.Row.QuestionPreview = q
			item.Row.Status = "running"
		case "conversation_error":
			item.Row.Status = "failed"
		case "unified_completion":
			if ev.Sequence <= item.Revision || strings.TrimSpace(ev.Data.Data.FinalResult) == "" {
				continue
			}
			item.Revision = ev.Sequence
			item.Row.Status = "finished"
			if ev.Sequence > after {
				item.Exchanges = append(item.Exchanges, askExcerpt{firstNonEmptyTrimmed(q, link.Preview), safeAskProse(ev.Data.Data.FinalResult)})
			}
		}
	}
	if item.Row.Status == "finished" && item.Revision <= after {
		item.Row.Status = "synced"
		item.Row.Synced = true
	}
	return item
}
func slackAskItems(ctx context.Context, owner string, main ProductConversationRecord, checkpoint map[string]int) ([]askThreadItem, error) {
	dir, e := slackAskRoot(owner, main)
	if e != nil {
		return nil, e
	}
	entries, e := os.ReadDir(dir)
	if errors.Is(e, os.ErrNotExist) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	var out []askThreadItem
	for _, f := range entries {
		if !f.Type().IsRegular() || !strings.HasSuffix(f.Name(), ".json") {
			continue
		}
		data, e := os.ReadFile(filepath.Join(dir, f.Name()))
		var l slackAskLink
		if e != nil || json.Unmarshal(data, &l) != nil {
			continue
		}
		b, e := readAskBackground(owner, l.Key, l.Session)
		if e != nil || b.Source != "slack" || b.MainKey != main.ConversationKey || b.MainSession != main.SessionID {
			continue
		}
		side, _, ok, e := defaultProductConversationRegistryStore().lookupEntryWithIdentity(ctx, owner, crewProfileID, l.Key)
		if e != nil || !ok || side.SessionID != l.Session {
			continue
		}
		var doc struct {
			Events []codeChatEventRecord `json:"ui_events"`
		}
		if raw, e := ReadChatHistoryConversationHeader(owner, l.Session, side.WorkspacePath); e == nil {
			_ = json.Unmarshal(raw, &doc)
		}
		out = append(out, slackAskItem(l, doc.Events, checkpoint[l.Key]))
	}
	return out, nil
}
