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

func TestSlackAskBindingSharedThreadDistinctEvents(t *testing.T) {
	thread := services.ThreadID{ConnectionID: "app", ChannelID: "channel", ThreadTS: "root"}
	agent := agentMessageEndpoint{UserID: "owner", PublishedAgent: "project:chat:one"}
	key := slackThreadConversationKey(agent.PublishedAgent, thread)
	var in slackAskInput
	in.owner = agent.UserID
	in.profile.ID = crewProfileID
	in.thread = thread
	in.binding.ConversationKey = key
	for _, person := range []string{"first", "second"} {
		in.caller = person
		in.msg = services.BotIncomingMessage{Platform: "slack", ConnectionID: "app", ChannelID: "channel", MessageTS: "event-" + person, UserID: person, UserEmail: person + "@example.com", PresetProfile: &services.ProfileRoute{ConversationKey: agent.PublishedAgent}}
		if !in.matches(agent, key, person, in.msg.MessageTS) {
			t.Fatal("authorized sender binding lost")
		}
		if in.matches(agent, key, "other", in.msg.MessageTS) || in.matches(agent, key, person, "root") || in.matches(agent, key+"x", person, in.msg.MessageTS) {
			t.Fatal("accepted unrelated sender, event or thread")
		}
		in.msg.ConnectionID = "another"
		if in.matches(agent, key, person, in.msg.MessageTS) {
			t.Fatal("wrong connector")
		}
	}
}
