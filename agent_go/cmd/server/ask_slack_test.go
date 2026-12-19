package server

import (
	"github.com/manishiitg/coding-agent-loop/agent_go/cmd/server/services"
	"testing"
)

func TestAskSlackKeepExistingAndDirectRoutes(t *testing.T) {
	thread := services.ThreadID{ChannelID: "channel", ThreadTS: "root"}
	msg := services.BotIncomingMessage{Platform: "slack", ChannelID: "channel", UserID: "caller", UserEmail: "caller@example.com", PresetProfile: &services.ProfileRoute{ProfileID: "work", ConversationKey: "project"}}
	if !slackAskCandidate(msg, thread) {
		t.Fatal("new thread missed")
	}
	msg.ResumeSessionID = "existing"
	if slackAskCandidate(msg, thread) {
		t.Fatal("changed existing thread")
	}
	msg.ResumeSessionID = ""
	msg.DirectMessage = true
	if slackAskCandidate(msg, thread) {
		t.Fatal("changed direct message")
	}
	msg.DirectMessage = false
	msg.UserEmail = ""
	if slackAskCandidate(msg, thread) {
		t.Fatal("unverified caller")
	}
}
func TestSlackAskLaterReplyAfterSync(t *testing.T) {
	link := slackAskLink{Key: "test:slack-1", Caller: "sender"}
	var q, a codeChatEventRecord
	q.Type = "user_message"
	q.Sequence = 1
	q.Data.Data.Content = "first"
	a.Type = "unified_completion"
	a.Sequence = 2
	a.Data.Data.FinalResult = "done"
	events := []codeChatEventRecord{q, a}
	if got := slackAskItem(link, events, 2); !got.Row.Synced || len(got.Exchanges) != 0 {
		t.Fatal("checkpoint ignored")
	}
	q.Sequence = 3
	q.Data.Data.Content = "next"
	a.Sequence = 4
	events = append(events, q)
	if got := slackAskItem(link, events, 2); got.Row.Status != "running" || got.Row.Synced {
		t.Fatal("reply not reopened")
	}
	got := slackAskItem(link, append(events, a), 2)
	if got.Row.ThreadID != link.Key || got.Revision != 4 || len(got.Exchanges) != 1 || got.Exchanges[0].Question != "next" {
		t.Fatal("replayed older exchange")
	}
}
