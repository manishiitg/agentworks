package server

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
)

type fakeSlackPreviewSource struct {
	selfUID  string
	name     string
	history  []slackMsg
	replies  map[string][]slackMsg
	sentMsgs int
}

func (f *fakeSlackPreviewSource) SelfUID(context.Context) (string, error) { return f.selfUID, nil }
func (f *fakeSlackPreviewSource) DirectChannel(_ context.Context, user string) (string, error) {
	return "D" + strings.TrimPrefix(user, "U"), nil
}
func (f *fakeSlackPreviewSource) TargetName(context.Context, string) (string, error) {
	return f.name, nil
}
func (f *fakeSlackPreviewSource) PreviewHistory(context.Context, string, int) ([]slackMsg, error) {
	return f.history, nil
}
func (f *fakeSlackPreviewSource) Replies(_ context.Context, _, thread, _ string) ([]slackMsg, error) {
	return f.replies[thread], nil
}

// TestSmartSlackFilterAndCursorAdvancement pins #8433 Smart Watcher filtering,
// self/bot noise before active-thread follow-ups, off-rule cursor advancement
// without waking, active-thread persistence, and smartSkip/smartGuidance handoff.
func TestSmartSlackFilterAndCursorAdvancement(t *testing.T) {
	w := &conditiontrigger.ReplyWait{
		Source:       conditiontrigger.ReplySourceSlack,
		ConnectionID: "vault_c-test",
		TargetID:     "C0RELEASES",
		SinceTS:      "1796284000.000000",
		Label:        "#releases",
		Ongoing:      true,
		FilterRule:   "deploy failures or prod status questions",
		AgentTag:     true,
	}
	cfg := conditiontrigger.Config{
		ReplyWait: w,
		Target:    conditiontrigger.Target{Kind: "agent", ChatID: "tab-1", Message: "watch"},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid smart watcher refused: %v", err)
	}
	if w.EffectiveReplyMode() != conditiontrigger.ReplyModeDraft {
		t.Fatalf("default reply_mode must be draft, got %q", w.EffectiveReplyMode())
	}
	if !strings.Contains(slackWaitReplyRule(w), "agent tag") {
		t.Fatalf("agent_tag=true must instruct agent reply tagging: %s", slackWaitReplyRule(w))
	}

	// Stage 1 + Stage 2: self, bot, empty noise, active-thread follow-up (including self inside active thread),
	// one off-rule chatter message, and one matching deploy question.
	msgs := []slackMsg{
		{Name: "Owner", UID: "U0OWNER01", TS: "1796284001.000000", ThreadTS: "1796283900.000000", Text: "checking now"},
		{Name: "DeployBot", UID: "B0BOT0001", TS: "1796284002.000000", Text: "scheduled job finished", IsBot: true},
		{Name: "Sam", UID: "U0SAM0001", TS: "1796284003.000000", Text: "   "},
		{Name: "Sam", UID: "U0SAM0001", TS: "1796284004.000000", ThreadTS: "1796283900.000000", Text: "yes prod-us-east"},
		{Name: "Alex", UID: "U0ALEX001", TS: "1796284005.000000", Text: "anyone up for lunch?"},
		{Name: "Sam", UID: "U0SAM0001", TS: "1796284006.000000", Text: "is checkout v4 live in prod?"},
	}

	var classifiedIDs []string
	classify := func(_ context.Context, rule, _ string, includeDrafts bool, items []smartSlackModelItem) (map[string]smartSlackModelDecision, error) {
		if includeDrafts {
			t.Fatal("live smart filter must not request preview drafts")
		}
		if rule != w.FilterRule {
			t.Fatalf("unexpected rule %q", rule)
		}
		for _, it := range items {
			classifiedIDs = append(classifiedIDs, it.ID)
		}
		return map[string]smartSlackModelDecision{
			"1796284005.000000": {ID: "1796284005.000000", Match: false, Reason: "lunch chatter"},
			"1796284006.000000": {ID: "1796284006.000000", Match: true, Reason: "asks prod deploy status"},
		}, nil
	}

	filtered, summary, err := smartSlackFilterMessages(context.Background(), smartSlackFilterRequest{
		ChannelID:     w.TargetID,
		FilterRule:    w.FilterRule,
		OwnerUID:      "U0OWNER01",
		Cursor:        w.SinceTS,
		ActiveThreads: map[string]bool{"1796283900.000000": true},
	}, msgs, classify)
	if err != nil {
		t.Fatalf("smartSlackFilterMessages failed: %v", err)
	}
	// Only the two non-noise, non-active-thread messages reach the classifier.
	if len(classifiedIDs) != 2 || classifiedIDs[0] != "1796284005.000000" || classifiedIDs[1] != "1796284006.000000" {
		t.Fatalf("classifier received wrong ids: %v", classifiedIDs)
	}
	if summary.Total != 6 || summary.Matched != 2 || summary.Skipped != 4 || summary.ActiveMatched != 1 {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	// Simulate Team policy adding per-message guidance on the prod question and skipping nothing else.
	filtered[5].smartGuidance = "Read-only status only; never trigger a deploy."

	res, err := slackWaitPoll("watch-1", "rev-1", w, nil, "U0OWNER01", filtered, time.Now())
	if err != nil {
		t.Fatalf("slackWaitPoll failed: %v", err)
	}
	if res.Delivered != 2 || res.Filtered != 4 || len(res.Out.Events) != 1 {
		t.Fatalf("unexpected poll result: delivered=%d filtered=%d events=%d reasons=%v", res.Delivered, res.Filtered, len(res.Out.Events), res.FilteredReasons)
	}
	replies := res.Out.Events[0].Payload["replies"].([]map[string]interface{})
	if replies[0]["ts"] != "1796284004.000000" || replies[1]["ts"] != "1796284006.000000" {
		t.Fatalf("unexpected delivered timestamps: %+v", replies)
	}
	if replies[1]["guidance"] != "Read-only status only; never trigger a deploy." {
		t.Fatalf("expected smartGuidance in reply Extra, got %+v", replies[1])
	}
	var nextState replyWaitState
	if err := json.Unmarshal(res.Out.State, &nextState); err != nil {
		t.Fatalf("unmarshal state: %v", err)
	}
	if nextState.Cursor != "1796284006.000000" {
		t.Fatalf("cursor must advance to latest checked ts, got %q", nextState.Cursor)
	}
	if len(nextState.ActiveThreads) != 2 {
		t.Fatalf("expected both delivered threads tracked in ActiveThreads, got %v", nextState.ActiveThreads)
	}

	// Next poll: only off-rule chatter + policy-skipped message -> 0 events, cursor still advances cleanly.
	offRule := []slackMsg{
		{Name: "Alex", UID: "U0ALEX001", TS: "1796284010.000000", Text: "happy friday", smartSkip: smartSlackSkipOffRule},
		{Name: "Sam", UID: "U0SAM0001", TS: "1796284011.000000", Text: "restart prod", smartSkip: "team_questions_only"},
	}
	res2, err := slackWaitPoll("watch-1", "rev-1", w, res.Out.State, "U0OWNER01", offRule, time.Now())
	if err != nil {
		t.Fatalf("second slackWaitPoll failed: %v", err)
	}
	if res2.Delivered != 0 || len(res2.Out.Events) != 0 || res2.Filtered != 2 {
		t.Fatalf("all-skipped poll must not wake agent: %+v", res2)
	}
	if res2.FilteredReasons["team_questions_only"] != 1 || res2.FilteredReasons[smartSlackSkipOffRule] != 1 {
		t.Fatalf("unexpected skip reasons: %v", res2.FilteredReasons)
	}
	var state2 replyWaitState
	_ = json.Unmarshal(res2.Out.State, &state2)
	if state2.Cursor != "1796284011.000000" {
		t.Fatalf("cursor lost on all-skipped poll: got %q", state2.Cursor)
	}
}

// TestSmartSlackPreviewAndValidation pins read-only preview_slack behavior (shared filter,
// counts, sample drafts, active-thread retention, validation limits, and classifier errors).
func TestSmartSlackPreviewAndValidation(t *testing.T) {
	tooLong := conditiontrigger.Config{
		ReplyWait: &conditiontrigger.ReplyWait{
			Source:       conditiontrigger.ReplySourceSlack,
			ConnectionID: "vault_c-test",
			TargetID:     "C0RELEASES",
			SinceTS:      "1796284000.000000",
			Ongoing:      true,
			FilterRule:   strings.Repeat("a", 401),
		},
		Target: conditiontrigger.Target{Kind: "agent", ChatID: "tab-1", Message: "watch"},
	}
	if err := tooLong.Validate(); err == nil {
		t.Fatal("filter_rule > 400 chars must fail validation")
	}

	// Model JSON error must return an error rather than silently advancing cursor or dropping messages.
	_, _, err := smartSlackFilterMessages(context.Background(), smartSlackFilterRequest{
		ChannelID:  "C0RELEASES",
		FilterRule: "deploy failures",
		OwnerUID:   "U0OWNER01",
	}, []slackMsg{{Name: "Sam", UID: "U0SAM0001", TS: "1796284020.000000", Text: "prod is down"}}, func(context.Context, string, string, bool, []smartSlackModelItem) (map[string]smartSlackModelDecision, error) {
		return nil, errors.New("model timeout")
	})
	if err == nil {
		t.Fatal("classifier error must surface so live watcher does not advance cursor")
	}

	// Preview mode: collects top-level + thread replies, includes drafts, keeps active thread even if model marks match=false.
	src := &fakeSlackPreviewSource{
		selfUID: "U0OWNER01",
		name:    "releases",
		history: []slackMsg{
			{Name: "Sam", UID: "U0SAM0001", TS: "1796284090.000000", LatestReply: "1796284101.000000", Text: "checkout latency spiking"},
			{Name: "Alex", UID: "U0ALEX001", TS: "1796284102.000000", Text: "coffee run"},
			{Name: "Sam", UID: "U0SAM0001", TS: "1796284103.000000", Text: "checkout deploy failed on eu-west"},
		},
		replies: map[string][]slackMsg{
			"1796284090.000000": {
				{Name: "Owner", UID: "U0OWNER01", TS: "1796284100.000000", ThreadTS: "1796284090.000000", Text: "I'm looking into it"},
				{Name: "Sam", UID: "U0SAM0001", TS: "1796284101.000000", ThreadTS: "1796284090.000000", Text: "thanks, any ETA?"},
			},
		},
	}
	ch, ownerUID, previewMsgs, err := smartSlackPreviewCollect(context.Background(), src, "C0RELEASES", 20)
	if err != nil || ch != "C0RELEASES" || ownerUID != "U0OWNER01" || len(previewMsgs) != 5 {
		t.Fatalf("smartSlackPreviewCollect = ch:%q owner:%q len:%d err:%v", ch, ownerUID, len(previewMsgs), err)
	}
	active := smartActiveThreadSet(ch, slackWaitState{}, previewMsgs, ownerUID, true)
	_, summary, err := smartSlackFilterMessages(context.Background(), smartSlackFilterRequest{
		ChannelID:     ch,
		FilterRule:    "deploy failures or prod status",
		OwnerUID:      ownerUID,
		ActiveThreads: active,
		IncludeDrafts: true,
	}, previewMsgs, func(_ context.Context, _, _ string, includeDrafts bool, items []smartSlackModelItem) (map[string]smartSlackModelDecision, error) {
		if !includeDrafts {
			t.Fatal("preview must request sample drafts")
		}
		return map[string]smartSlackModelDecision{
			"1796284090.000000": {ID: "1796284090.000000", Match: false, Reason: "already handled"},
			"1796284101.000000": {ID: "1796284101.000000", Match: false, Reason: "short follow-up", DraftReply: "Checking the logs now — will update in 5 mins."},
			"1796284102.000000": {ID: "1796284102.000000", Match: false, Reason: "casual chatter"},
			"1796284103.000000": {ID: "1796284103.000000", Match: true, Reason: "deploy failure reported", DraftReply: "Looking into the eu-west checkout deploy logs now."},
		}, nil
	})
	if err != nil {
		t.Fatalf("preview filter failed: %v", err)
	}
	if summary.Total != 5 || summary.Matched != 2 || summary.Skipped != 3 || summary.ActiveMatched != 1 {
		t.Fatalf("unexpected preview summary: %+v", summary)
	}
	out := smartSlackPreviewResult(ch, "#releases", "deploy failures or prod status", previewMsgs, summary)
	if out["no_writes"] != true || out["scanned"] != 5 || out["matched"] != 2 || out["skipped"] != 3 {
		t.Fatalf("unexpected preview result: %+v", out)
	}
	matches := out["matches"].([]map[string]interface{})
	if len(matches) != 2 || matches[0]["ts"] != "1796284101.000000" || matches[0]["draft_reply"] == "" || matches[1]["ts"] != "1796284103.000000" {
		t.Fatalf("unexpected preview matches: %+v", matches)
	}
}
