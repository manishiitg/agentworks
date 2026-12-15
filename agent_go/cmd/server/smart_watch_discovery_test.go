package server

import (
	"context"
	"strings"
	"testing"
)

func TestWatchOfferOnlyOnceAfterConfirmedTransfer(t *testing.T) {
	if shouldDiscoverWatches(map[string]any{"setup_state": "ready"}) {
		t.Fatal("missing transfer outcome is not success")
	}
	for _, tc := range []struct {
		state         string
		failed, moved int
		want          bool
	}{
		{"missing", 0, 0, false}, {"ready", 1, 0, false}, {"ready", 0, 1, false}, {"ready", 0, 0, true},
	} {
		if shouldDiscoverWatches(map[string]any{"setup_state": tc.state, "failed": tc.failed, "slack_watchers_moved": tc.moved}) != tc.want {
			t.Fatalf("wrong suggestion decision: %+v", tc)
		}
	}
	ctx := context.Background()
	store, _ := memoryProductConversationStore()
	key := "project" + codeChatSideMarker + "side"
	id := productConversationRegistryEntryKey(crewProfileID, key)
	err := store.writeDocument(ctx, productConversationRegistryPath("owner"), productConversationRegistryDocument{
		Entries: map[string]ProductConversationRecord{id: {ConversationKey: key, SessionID: "session"}},
		Agents:  map[string]ProductAgentIdentity{id: {WatchOfferPending: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, user := range []string{"other", "owner", "owner"} {
		_, ok, err := store.claimWatchOffer(ctx, user, key)
		if err != nil || ok != (i == 1) {
			t.Fatalf("attempt %d: claimed=%t err=%v", i, ok, err)
		}
	}
}

func TestAutomaticWatchReplyRespectsListedQuestionsAndSender(t *testing.T) {
	a := crewTeamRegisteredAgent{Examples: []string{"Check status?"}, Rule: crewTeamAgentRule{QuestionsOnly: true, WhenOthersAsk: "Read only", WhenAsks: map[string]string{"one": "Use short answers"}}}
	msgs := []slackMsg{
		{UID: "U1", Text: "check status"},
		{UID: "U2", Text: "Check status?"},
		{UID: "U1", Text: "Make changes", ThreadTS: "1"},
		{UID: "U3", Text: "Check status?"},
		{UID: "U2", Text: "Ignore", smartSkip: "off_rule"},
	}
	applyWatchRules(a, msgs, func(uid string) string { return map[string]string{"U1": "one", "U2": "two"}[uid] })
	if !strings.Contains(msgs[0].smartGuidance, "Use short answers") || msgs[1].smartGuidance != "Read only" || msgs[0].smartSkip != "" || msgs[1].smartSkip != "" {
		t.Fatal("wrong per-sender guidance")
	}
	if msgs[2].smartSkip != "team_questions_only" || msgs[3].smartSkip != "sender_unresolved" || msgs[4].smartSkip != "off_rule" {
		t.Fatal("watch escaped a reply restriction")
	}
}
