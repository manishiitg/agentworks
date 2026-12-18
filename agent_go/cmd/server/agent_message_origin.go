package server

import (
	"context"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
)

// Who sent an incoming agent message, for the chat card's look (#8880). Display only: routing and access never read it.
const (
	agentMessageOriginWatcher   = "watcher"
	agentMessageOriginOwnAgent  = "own_agent"
	agentMessageOriginTeamAgent = "team_agent"
)

func agentMessageSenderOrigin(source, dest agentMessageEndpoint) string {
	switch {
	case source.ConditionJob != "":
		return agentMessageOriginWatcher
	case source.UserID != "" && dest.UserID != "" && source.UserID != dest.UserID:
		return agentMessageOriginTeamAgent
	}
	return agentMessageOriginOwnAgent
}

// watcherAppHints are the apps a script watcher can be matched to, by its secret names and the API hosts its script
// calls. Slugs are the chat's brand-icon names (frontend connectors/brandMarks.ts).
var watcherAppHints = []struct {
	app     string
	secrets []string
	hosts   []string
}{
	{"slack", []string{"SLACK"}, []string{"slack.com/api"}},
	{"gmail", []string{"GMAIL"}, []string{"gmail.googleapis.com", "googleapis.com/gmail"}},
	{"googlesheets", []string{"GOOGLE_SHEETS", "GSHEETS"}, []string{"sheets.googleapis.com"}},
	{"googledocs", []string{"GOOGLE_DOCS", "GDOCS"}, []string{"docs.googleapis.com"}},
	{"googledrive", []string{"GOOGLE_DRIVE", "GDRIVE"}, []string{"googleapis.com/drive", "googleapis.com/upload/drive"}},
	{"googlecalendar", []string{"GOOGLE_CALENDAR", "GCAL"}, []string{"googleapis.com/calendar"}},
	{"notion", []string{"NOTION"}, []string{"api.notion.com"}},
	{"linear", []string{"LINEAR"}, []string{"api.linear.app"}},
	{"github", []string{"GITHUB", "GH_TOKEN"}, []string{"api.github.com"}},
}

// watcherApp names the app a Watcher watches, read only from its saved setup: a native watch's own source, a personal
// Gmail inbox watch, or the one app a script watcher's secret names and API hosts point to. Unknown, or a script that
// touches several apps, returns "" with the reason, and the card shows a plain watcher icon.
func watcherApp(cfg *conditiontrigger.Config) (app, reason string) {
	if cfg == nil {
		return "", "no_condition"
	}
	if cfg.GitHubPR != nil {
		return "github", "github_pr"
	}
	if w := cfg.EffectiveReplyWait(); w != nil {
		switch w.Source {
		case conditiontrigger.ReplySourceSlack:
			return "slack", "reply_wait"
		case conditiontrigger.ReplySourceGitHubIssue:
			return "github", "reply_wait"
		}
		return "", "reply_wait_unknown_source"
	}
	if cfg.CheckMode == "inbox" {
		if cfg.PersonalGmail() {
			return "gmail", "personal_gmail"
		}
		return "", "project_inbox"
	}
	script := strings.ToLower(cfg.Script)
	found := ""
	for _, hint := range watcherAppHints {
		matched := false
		for _, name := range cfg.Secrets {
			upper := strings.ToUpper(name)
			for _, key := range hint.secrets {
				if strings.Contains(upper, key) {
					matched = true
				}
			}
		}
		for _, host := range hint.hosts {
			if strings.Contains(script, host) {
				matched = true
			}
		}
		if !matched {
			continue
		}
		if found != "" {
			return "", "several_apps"
		}
		found = hint.app
	}
	if found == "" {
		return "", "no_app_hint"
	}
	return found, "script_hint"
}

// stampAgentMessageOrigin adds sender_origin (and watcher_app for a Watcher) to a delivered message's metadata.
func (api *StreamingAPI) stampAgentMessageOrigin(ctx context.Context, meta map[string]interface{}, c agentConversation, m agentMessage, source, dest agentMessageEndpoint) {
	origin := agentMessageSenderOrigin(source, dest)
	meta["sender_origin"] = origin
	app, reason := "", ""
	if origin == agentMessageOriginWatcher {
		if api == nil || api.projectActions == nil {
			reason = "no_project_actions"
		} else if job, err := api.projectActions.Job(ctx, source.UserID, source.ConditionJob); err != nil {
			reason = "job_lookup_failed"
		} else {
			app, reason = watcherApp(job.Schedule.Condition)
		}
		if app != "" {
			meta["watcher_app"] = app
		}
	}
	relation := ""
	if origin == agentMessageOriginOwnAgent {
		relation, reason = agentMessageChatRelation(ctx, source, dest)
		if relation != "" {
			meta["sender_relation"] = relation
		}
	}
	logOnChange("agent_message_origin|"+c.ID, "[AGENT_MESSAGE] event=sender_origin thread=%s message=%s origin=%s relation=%q watcher_app=%q reason=%s", c.ID, m.ID, origin, relation, app, reason)
}

// agentMessageChatRelation: "parent" when the sending chat is the one the receiving chat sits under, "worker" when the
// sender sits under the receiver (#8880). Read from the person's own chat list; another person's chats never match.
func agentMessageChatRelation(ctx context.Context, source, dest agentMessageEndpoint) (relation, reason string) {
	destTab, ok := chatContextTabForSession(ctx, dest.UserID, dest.Session)
	if !ok {
		return "", "receiver_not_found"
	}
	senderChat := source.ChatKey
	if senderChat == "" && source.Hosted != nil {
		senderChat = source.Hosted.Chat
	}
	if senderChat != "" && strings.TrimSpace(destTab.Identity.ForkedFrom) == senderChat {
		return "parent", "receiver_under_sender"
	}
	srcTab, ok := chatContextTabForSession(ctx, source.UserID, source.Session)
	if !ok {
		return "", "sender_not_found"
	}
	if destKey := destTab.Record.ConversationKey; destKey != "" && strings.TrimSpace(srcTab.Identity.ForkedFrom) == destKey {
		return "worker", "sender_under_receiver"
	}
	return "", "not_related"
}

// Schedule, webhook and worker hand-up turns get their own chat card (#8880). The stamp rides the same server-only
// delivery context as agent and teammate messages; it changes how the turn looks, never how it runs.
const (
	automationOriginSchedule = "schedule"
	automationOriginWebhook  = "webhook"
	automationOriginWorker   = "worker"
)

// withAutomationOrigin stamps the turn's user message with its origin, name and the text to show. A turn that already
// carries an agent or teammate stamp keeps it.
func withAutomationOrigin(ctx context.Context, kind, name, display, detail string) context.Context {
	if strings.TrimSpace(display) == "" || strings.TrimSpace(name) == "" {
		return ctx
	}
	if existing, _ := ctx.Value(deliveredAgentMessageKey{}).(map[string]interface{}); len(existing) > 0 {
		return ctx
	}
	meta := map[string]interface{}{"source": "automation", "automation_kind": kind, "sender_label": strings.TrimSpace(name), "display_content": display}
	if detail != "" {
		meta["automation_detail"] = detail
	}
	return context.WithValue(ctx, deliveredAgentMessageKey{}, meta)
}

// scheduleTurnOrigin: a webhook run is a Webhook card, other runs a Schedule card; a function call ("Called by ...")
// is not stamped and keeps the plain message.
func scheduleTurnOrigin(triggerSource, name string) (kind, detail string, ok bool) {
	if strings.HasPrefix(strings.TrimSpace(name), "Called by ") {
		return "", "", false
	}
	switch triggerSource {
	case "webhook":
		return automationOriginWebhook, "", true
	case "manual":
		return automationOriginSchedule, "Run now", true
	}
	return automationOriginSchedule, "", true
}

// workerForwardDisplay is what the parent's chat shows of a worker hand-up: the text without its "[... from your worker
// X]" tag (the card names the worker) and without the closing instructions for the agent (after the last blank line).
func workerForwardDisplay(text string) string {
	if at := strings.LastIndex(text, "\n\n"); at > 0 {
		text = text[:at]
	}
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "[") {
		if end := strings.Index(text, "] "); end > 0 {
			text = text[end+2:]
		}
	}
	return strings.TrimSpace(text)
}
