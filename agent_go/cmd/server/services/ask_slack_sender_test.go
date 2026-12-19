package services

import (
	"context"
	"testing"
)

func TestSlackAskFollowupUsesAdmittedSenderNotCachedOpener(t *testing.T) {
	previous := slackAskThreadsEnabled
	slackAskThreadsEnabled = func() bool { return true }
	t.Cleanup(func() { slackAskThreadsEnabled = previous })
	thread := ThreadID{Platform: "slack", ConnectionID: "app", ChannelID: "channel", ThreadTS: "root"}
	opener := BotIncomingMessage{Platform: "slack", UserID: "first", UserEmail: "first@example.com", ChannelID: "channel"}
	active := &activeBotSession{SessionID: "same", profileTurn: true, Metadata: botMetaFromMsg(opener, thread)}
	next := BotIncomingMessage{Platform: "slack", ConnectionID: "app", ChannelID: "channel", UserID: "second", UserEmail: "second@example.com", MessageTS: "reply"}
	m := BotConversationManager{profileTurn: func(_ context.Context, _ string, msg BotIncomingMessage, got ThreadID) (map[string]interface{}, string, bool, error) {
		if got.Key() != thread.Key() || msg.ResumeSessionID != "same" || msg.UserID != next.UserID || msg.MessageTS != next.MessageTS || msg.ConnectionID != "app" {
			t.Fatal("lost per-event identity or thread")
		}
		return map[string]interface{}{}, "same", true, nil
	}}
	req := m.turnRequestForActive(active, "question", "owner", "slack", thread, next)
	if req["bot_user_id"] != next.UserID || req["bot_user_email"] != next.UserEmail || active.Metadata.UserID != opener.UserID {
		t.Fatal("shared mutable sender metadata")
	}
}
