package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
)

func TestReplyWaitConfigValidation(t *testing.T) {
	base := func(source string) conditiontrigger.Config {
		return conditiontrigger.Config{
			ReplyWait: &conditiontrigger.ReplyWait{
				Source:       source,
				ChatKey:      "proj:chat:abc",
				SessionID:    "sess-1",
				ConnectionID: "conn-1",
				TargetID:     "thread-123",
				SentID:       "msg-1",
				Label:        "Re: Q4 plan",
				ExpiresAt:    time.Now().Add(time.Hour).Unix(),
			},
			Target: conditiontrigger.Target{Kind: "agent", ChatID: "abc", Message: "carry on"},
		}
	}
	for _, src := range []string{
		conditiontrigger.ReplySourceSlack,
		conditiontrigger.ReplySourceGmail,
		conditiontrigger.ReplySourceGoogleDrive,
		conditiontrigger.ReplySourceGoogleCalendar,
		conditiontrigger.ReplySourceGitHubIssue,
	} {
		cfg := base(src)
		if err := cfg.Validate(); err != nil {
			t.Fatalf("source %s refused: %v", src, err)
		}
		if !cfg.Native() {
			t.Fatalf("source %s must be native", src)
		}
		if key, sess, ok := cfg.BoundChat(); !ok || key != "proj:chat:abc" || sess != "sess-1" {
			t.Fatalf("BoundChat = %q %q %t", key, sess, ok)
		}
	}

	bad := base("unknown_app")
	if bad.Validate() == nil {
		t.Fatal("unsupported source must be refused")
	}
	bad = base(conditiontrigger.ReplySourceGmail)
	bad.SlackThread = slackWaitTestThread(time.Now().Add(time.Hour))
	if bad.Validate() == nil {
		t.Fatal("ReplyWait and SlackThread cannot coexist")
	}
	bad = base(conditiontrigger.ReplySourceGmail)
	bad.GitHubPR = &conditiontrigger.GitHubPR{Repository: "acme/app", Number: 1, Mode: "checks"}
	if bad.Validate() == nil {
		t.Fatal("ReplyWait and GitHubPR cannot coexist")
	}
	bad = base(conditiontrigger.ReplySourceGmail)
	bad.ReplyWait.TargetID = ""
	if bad.Validate() == nil {
		t.Fatal("empty target_id must be refused")
	}
	bad = base(conditiontrigger.ReplySourceGmail)
	bad.Script = "watchers/x.py"
	if bad.Validate() == nil {
		t.Fatal("reply_wait runs no script")
	}
}

func TestReplyWaitPollSeenIDsModeAndBounds(t *testing.T) {
	now := time.Now()
	spec := replyWaitSpec{
		Source:          conditiontrigger.ReplySourceGoogleDrive,
		WatchID:         "cond-drive-1",
		Revision:        "rev-1",
		TargetKey:       "file-abc",
		SentID:          "comment-0",
		Label:           "Onboarding brief",
		Link:            "https://docs.google.com/document/d/file-abc/edit",
		ExpiresAt:       now.Add(time.Hour).Unix(),
		OrderedByCursor: false,
		EventKind:       "reply_wait_updates",
		ReplyRuleField:  "reply_rule",
		ReplyRule:       "Off: tell the person what came in.",
		ExtraPayload:    map[string]interface{}{"source": conditiontrigger.ReplySourceGoogleDrive, "target_id": "file-abc"},
	}
	noteReplyChatSent(conditiontrigger.ReplySourceGoogleDrive, "comment-self", now)
	// Same ID in another source must not suppress this source.
	noteReplyChatSent(conditiontrigger.ReplySourceGmail, "comment-2", now)

	items := []replyItem{
		{ID: "comment-0", AuthorName: "Owner", AuthorID: "owner@example.com", Text: "please check"},
		{ID: "comment-self", AuthorName: "Owner", AuthorID: "owner@example.com", Text: "follow-up sent by chat"},
		{ID: "comment-2", AuthorName: "Priya", AuthorID: "priya@example.com", Time: "2026-12-05T10:00:00Z", Text: "Updated section 3"},
	}
	roleFn := func(owner string, _ []string, it replyItem) string {
		if owner != "" && it.AuthorID == owner {
			return "you"
		}
		return "recipient"
	}
	res, err := replyWaitPoll(spec, nil, "owner@example.com", items, roleFn, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if res.Delivered != 1 || res.SkippedSent != 1 || len(res.Out.Events) != 1 || res.Out.Done {
		t.Fatalf("first poll = %+v", res)
	}
	payload := res.Out.Events[0].Payload
	replies := payload["replies"].([]map[string]interface{})
	if replies[0]["id"] != "comment-2" || replies[0]["author_id"] != "priya@example.com" || replies[0]["role"] != "recipient" || payload["source"] != conditiontrigger.ReplySourceGoogleDrive {
		t.Fatalf("payload = %+v", payload)
	}

	// Second check with same items delivers nothing.
	again, err := replyWaitPoll(spec, res.Out.State, "owner@example.com", items, roleFn, nil, now)
	if err != nil || again.Delivered != 0 || len(again.Out.Events) != 0 {
		t.Fatalf("second poll = %+v err=%v", again, err)
	}

	// SeenIDs stays bounded at replyWaitMaxSeenIDs.
	seed := replyWaitState{OwnerUID: "owner@example.com"}
	for i := 0; i < replyWaitMaxSeenIDs; i++ {
		seed.SeenIDs = append(seed.SeenIDs, fmt.Sprintf("old-%d", i))
	}
	rawSeed, _ := json.Marshal(seed)
	extra := []replyItem{{ID: "brand-new", AuthorName: "Sam", AuthorID: "sam@example.com", Text: "looks good"}}
	bounded, err := replyWaitPoll(spec, rawSeed, "owner@example.com", extra, roleFn, nil, now)
	if err != nil || bounded.Delivered != 1 {
		t.Fatalf("bounded poll = %+v err=%v", bounded, err)
	}
	var saved replyWaitState
	if err := json.Unmarshal(bounded.Out.State, &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved.SeenIDs) != replyWaitMaxSeenIDs || saved.SeenIDs[len(saved.SeenIDs)-1] != "brand-new" {
		t.Fatalf("SeenIDs cap wrong: len=%d last=%q", len(saved.SeenIDs), saved.SeenIDs[len(saved.SeenIDs)-1])
	}

	// Expiry produces wait_expired with source and marks Done.
	spec.ExpiresAt = now.Add(-time.Minute).Unix()
	exp, err := replyWaitPoll(spec, bounded.Out.State, "owner@example.com", extra, roleFn, nil, now)
	if err != nil || !exp.Expired || !exp.Out.Done || len(exp.Out.Events) != 1 || exp.Out.Events[0].Payload["kind"] != "wait_expired" || exp.Out.Events[0].Payload["source"] != conditiontrigger.ReplySourceGoogleDrive {
		t.Fatalf("expiry = %+v err=%v", exp, err)
	}
}

func TestReplyWaitLegacySlackStateCompatibility(t *testing.T) {
	// Saved state JSON written before the shared replyWaitState extraction must load unchanged.
	legacy := json.RawMessage(`{"cursor":"1796284800.000100","owner_uid":"U0OWNER01","delivered":1,"addressed":["U0TEAM001"]}`)
	thread := slackWaitTestThread(time.Now().Add(time.Hour))
	msgs := []slackMsg{
		{Name: "Teammate One", UID: "U0TEAM001", TS: "1796284800.000100", Text: "already delivered"},
		{Name: "Teammate One", UID: "U0TEAM001", TS: "1796284900.000200", Text: "new reply"},
	}
	res, err := slackWaitPoll("cond-legacy", "rev-legacy", thread, legacy, "U0OWNER01", msgs, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if res.Delivered != 1 || len(res.Out.Events) != 1 {
		t.Fatalf("legacy state poll = %+v", res)
	}
	replies := res.Out.Events[0].Payload["replies"].([]map[string]interface{})
	if replies[0]["role"] != "recipient" || !strings.Contains(fmt.Sprint(replies[0]["untrusted_text"]), "new reply") || res.Out.Events[0].Payload["replies_so_far"] != 2 {
		t.Fatalf("legacy payload = %+v", res.Out.Events[0].Payload)
	}
}
