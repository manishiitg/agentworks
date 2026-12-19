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
	return msg.Platform == "slack" && msg.PresetProfile != nil && !msg.DirectMessage && msg.ResumeSessionID == "" && msg.UserID != "" && thread.ChannelID != "" && thread.ThreadTS != "" && msg.ChannelID == thread.ChannelID
}
func slackAskRoot(owner string, main ProductConversationRecord) (string, error) {
	p, e := askSyncPath(owner, main)
	return p + ".slack", e
}

// Only botProfileTurn constructs this binding. A caller-provided mailbox or
// a chat key alone must never be enough to read a Slack background.
type slackAskContextKey struct{}
type slackAskInput struct {
	msg           services.BotIncomingMessage
	thread        services.ThreadID
	profile       agentprofiles.Profile
	binding       productConversationBinding
	owner, caller string
	connectorOnly bool
}

func (in slackAskInput) matches(agent agentMessageEndpoint, key, caller, event string) bool {
	m, t := in.msg, in.thread
	return in.owner != "" && agent.UserID == in.owner && in.caller == caller && caller != "" && caller != in.owner &&
		m.Platform == "slack" && !m.DirectMessage && m.PresetProfile != nil && m.PresetProfile.ConversationKey == agent.PublishedAgent &&
		m.UserID != "" && ((in.connectorOnly && caller == slackOnlySender(m)) || (!in.connectorOnly && m.UserEmail != "")) && m.ChannelID == t.ChannelID && t.ChannelID != "" && t.ThreadTS != "" &&
		m.ConnectionID == t.ConnectionID && event != "" && m.MessageTS == event && in.profile.ID == crewProfileID &&
		key == slackThreadConversationKey(agent.PublishedAgent, t) && key == in.binding.ConversationKey
}

// A connector identity is not a directory account. It is never used as
// an authorization principal, nor is a display name used for matching.
func slackOnlySender(m services.BotIncomingMessage) string {
	return "slack:" + m.ConnectionID + ":" + m.UserID
}

func uniqueSlackTeammate(t crewTeam, owner, key string) bool {
	found := false
	for _, a := range t.Agents {
		if a.ChatKey != key || a.OwnerID != owner {
			continue
		}
		if found || a.ID == "" || !a.hasOrgAsk() || a.Kind == "terminal" || strings.EqualFold(a.Place, "mac") || hiddenFromTabStrip(key) || crewFunctionTabKey(key) {
			return false
		}
		found = true
	}
	return found
}

func slackAskLabel(ctx context.Context, in slackAskInput, project, key string) string {
	if in.connectorOnly {
		t, ok := readCrewServerTeamCached(project)
		if !ok || !uniqueSlackTeammate(t, in.owner, key) {
			logOnChange("ask_slack_route|"+project+"|"+key, "[ASK_THREAD] event=connector_route source=slack project=%s reason=no_unique_teammate", project)
			return ""
		}
		return firstNonEmptyTrimmed(safeAskProse(in.msg.UserName), "Slack user")
	}
	label := ""
	for _, row := range listOrgSharedBots(ctx, in.caller) {
		if row.MakerID != in.owner || row.ChatKey != key || row.ProjectID != project {
			continue
		}
		if row.CanMaintain || label != "" {
			return ""
		}
		label = firstNonEmptyTrimmed(safeAskProse(crewPersonShortName(in.caller)), "Teammate")
	}
	return label
}

// An empty execution without a refusal leaves a non-Ask (including pre-flag
// threads and maintainers) on the connector's original route.
func resolveSlackAsk(ctx context.Context, agent agentMessageEndpoint, key, caller, event string) (askExecution, string) {
	in, ok := ctx.Value(slackAskContextKey{}).(slackAskInput)
	var empty askExecution
	if !ok || !askThreadsEnabled() || IsLocalMode() || !in.matches(agent, key, caller, event) {
		return empty, "slack_binding"
	}
	owner, profile, msg := in.owner, in.profile, in.msg
	lane := lockAgentMessageLane("slack-ask:" + owner + ":" + key)
	defer lane.Unlock()
	store := defaultProductConversationRegistryStore()
	side, _, exists, e := store.lookupEntryWithIdentity(ctx, owner, profile.ID, key)
	if e != nil {
		return empty, "slack_registry"
	}
	var bg askBackground
	if exists {
		bg, e = readAskBackground(owner, key, side.SessionID)
		if os.IsNotExist(e) {
			return empty, ""
		}
		if e != nil || bg.Source != "slack" || bg.Inbox != key || (msg.ResumeSessionID != "" && msg.ResumeSessionID != side.SessionID) {
			return empty, "slack_resume"
		}
	} else if !slackAskCandidate(msg, in.thread) {
		return empty, ""
	}
	route := agent.PublishedAgent
	binding, e := resolveProductConversationBinding(ctx, owner, profile, route)
	if e != nil {
		if !exists {
			return empty, ""
		}
		return empty, "slack_route"
	}
	binding, e = store.resolveProjectMainAddress(ctx, owner, profile, binding)
	if e != nil {
		if !exists {
			return empty, ""
		}
		return empty, "slack_main"
	}
	main, _, ok, e := store.lookupEntryWithIdentity(ctx, owner, crewProfileID, binding.ConversationKey)
	if e != nil || !ok || main.SessionID == "" || main.ConversationKey == key {
		if exists {
			return empty, "slack_target_changed"
		}
		return empty, ""
	}
	if exists && (bg.MainSession != main.SessionID || bg.MainKey != main.ConversationKey || side.SessionID == main.SessionID) {
		return empty, "slack_target_changed"
	}
	label := slackAskLabel(ctx, in, crewResourceProjectID(route), main.ConversationKey)
	if label != "" {
		if exists {
			log.Printf("[ASK_THREAD] event=reused source=slack thread_id=%s", key)
			return askExecution{side, main, false, len(bg.Tail)}, ""
		}
		side, e = store.resolveOrCreate(ctx, owner, profile, in.binding, "")
		if e != nil || side.SessionID == "" || side.SessionID == main.SessionID || side.ConversationKey != key {
			return empty, "slack_session"
		}
		dir, e := slackAskRoot(owner, main)
		if e != nil || os.MkdirAll(dir, 0700) != nil {
			return empty, "index_storage"
		}
		bg = askBackground{Owner: owner, Key: key, Session: side.SessionID, Source: "slack", Asker: caller, Inbox: key, SlackOnly: in.connectorOnly}
		n, e := ensureAskBackground(bg, main, nil)
		if e != nil {
			return empty, "background_storage"
		}
		link := slackAskLink{side.ConversationKey, side.SessionID, label, firstNonEmptyTrimmed(safeAskProse(msg.Text), "Question omitted"), time.Now().UTC()}
		data, _ := json.Marshal(link)
		path, _ := askBackgroundPath(owner, side.ConversationKey, side.SessionID)
		if os.WriteFile(filepath.Join(dir, filepath.Base(path)), data, 0600) != nil {
			return empty, "index_write"
		}
		log.Printf("[ASK_THREAD] event=created source=slack thread_id=%s tail_turns=%d connector_only=%t", side.ConversationKey, n, in.connectorOnly)
		return askExecution{side, main, true, n}, ""
	}
	return empty, ""
}
func slackAskPrompt(ctx context.Context, owner, key, session string, req *QueryRequest) string {
	if req.BotPlatform != "slack" || req.BotThreadTS == "" || req.BotChannelID == "" || !askThreadsEnabled() || IsLocalMode() {
		return ""
	}
	if slackThreadConversationKey(key, services.ThreadID{ConnectionID: req.BotConnectionID, ChannelID: req.BotChannelID, ThreadTS: req.BotThreadTS}) != key {
		return ""
	}
	b, e := readAskBackground(owner, key, session)
	if e != nil || b.Source != "slack" || b.SlackOnly || b.Inbox != key {
		return ""
	}
	main, _, ok, e := defaultProductConversationRegistryStore().lookupEntryWithIdentity(ctx, owner, crewProfileID, b.MainKey)
	if e != nil || !ok || main.SessionID != b.MainSession {
		return ""
	}
	// The opener owns the snapshot, not the right to speak for later senders.
	claims := GetUserFromContext(ctx)
	if claims == nil || claims.Provider != "bot_route" || req.BotUserID == "" {
		return ""
	}
	caller, known := slackDMUserForEmail(req.BotUserEmail)
	if !known || caller == owner {
		return ""
	}
	admitted := false
	for _, row := range listOrgSharedBots(ctx, caller) {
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
			item.Details = append(item.Details, askDetailExchange{Question: q, SentAt: item.Row.Time})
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
			if len(item.Details) > 0 {
				item.Details[len(item.Details)-1].Answer = safeAskProse(ev.Data.Data.FinalResult)
			}
			if ev.Sequence > after {
				item.Exchanges = append(item.Exchanges, askExcerpt{firstNonEmptyTrimmed(q, link.Preview), safeAskProse(ev.Data.Data.FinalResult)})
			}
		}
	}
	if len(item.Details) == 0 {
		item.Details = []askDetailExchange{{Question: firstNonEmptyTrimmed(safeAskProse(link.Preview), "Question omitted"), SentAt: link.Created}}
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
		if raw, e := readStoredChatHistoryConversation(owner, l.Session, side.WorkspacePath, readConversationFileHeaderDirect); e == nil {
			_ = json.Unmarshal(raw, &doc)
		}
		out = append(out, slackAskItem(l, doc.Events, checkpoint[l.Key]))
	}
	return out, nil
}
