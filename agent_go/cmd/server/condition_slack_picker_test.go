package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productschedule"
)

func TestSlackWaitOngoingAndManualValidation(t *testing.T) {
	// Manual ongoing DM watch (no SentID, no ThreadID, Ongoing=true, ExpiresAt=0).
	manualDM := conditiontrigger.Config{
		ReplyWait: &conditiontrigger.ReplyWait{
			Source:       conditiontrigger.ReplySourceSlack,
			ConnectionID: "vault_c-test",
			TargetID:     "D0DIRECT01",
			SinceTS:      "1796284443.679519",
			Label:        "Teammate One",
			Ongoing:      true,
		},
		Target: conditiontrigger.Target{Kind: "agent", ChatID: "abc", Message: "carry on"},
	}
	if err := manualDM.Validate(); err != nil {
		t.Fatalf("valid manual ongoing DM watch refused: %v", err)
	}

	// Ongoing with non-zero ExpiresAt must fail validation.
	badOngoing := manualDM
	rwBad := *manualDM.ReplyWait
	rwBad.ExpiresAt = time.Now().Add(time.Hour).Unix()
	badOngoing.ReplyWait = &rwBad
	if err := badOngoing.Validate(); err == nil {
		t.Fatal("ongoing watch with expires_at set must be rejected")
	}

	// Non-ongoing with zero ExpiresAt must fail validation.
	badTimed := manualDM
	rwTimed := *manualDM.ReplyWait
	rwTimed.Ongoing = false
	rwTimed.ExpiresAt = 0
	badTimed.ReplyWait = &rwTimed
	if err := badTimed.Validate(); err == nil {
		t.Fatal("non-ongoing watch without expires_at must be rejected")
	}

	// Manual thread watch (no SentID, ThreadID set, timed).
	manualThread := conditiontrigger.Config{
		ReplyWait: &conditiontrigger.ReplyWait{
			Source:       conditiontrigger.ReplySourceSlack,
			ConnectionID: "vault_c-test",
			TargetID:     "C0CHAN0001",
			ThreadID:     "1796284443.679519",
			SinceTS:      "1796284900.000000",
			Label:        "#incidents",
			ExpiresAt:    time.Now().Add(3 * time.Hour).Unix(),
		},
		Target: conditiontrigger.Target{Kind: "agent", ChatID: "abc", Message: "carry on"},
	}
	if err := manualThread.Validate(); err != nil {
		t.Fatalf("valid manual thread watch refused: %v", err)
	}
}

func TestSlackWaitOngoingNeverExpiresAndManualDMSeedsCursor(t *testing.T) {
	dm := &conditiontrigger.ReplyWait{
		Source:       conditiontrigger.ReplySourceSlack,
		ConnectionID: "vault_c-test",
		TargetID:     "D0DIRECT01",
		SinceTS:      "1796284450.000000",
		Label:        "Teammate Two",
		Link:         "https://example.slack.com/archives/D0DIRECT01",
		Ongoing:      true,
	}
	src := &slackWaitFakeSource{msgs: map[string][]slackMsg{
		"history:D0DIRECT01": {
			{Name: "Teammate Two", UID: "U0PERSON01", TS: "1796284400.000000", Text: "older message before watch started"},
			{Name: "Teammate Two", UID: "U0PERSON01", TS: "1796284500.000001", Text: "new message after watch started"},
		},
	}}
	msgs, channel, err := slackWaitReadReplies(context.Background(), dm, slackWaitState{}, src)
	if err != nil || channel != "D0DIRECT01" || len(msgs) != 2 {
		t.Fatalf("read manual DM = %s %d %v", channel, len(msgs), err)
	}
	if len(src.calls) != 1 || src.calls[0] != "history:D0DIRECT01:1796284450.000000" {
		t.Fatalf("manual DM must call History(since=SinceTS) without Replies, got %v", src.calls)
	}

	// Far future timestamp must NOT expire an ongoing watch, and only messages > SinceTS are delivered.
	farFuture := time.Now().Add(365 * 24 * time.Hour)
	res, err := slackWaitPoll("cond-ongoing", "rev-1", dm, nil, "U0OWNER01", msgs, farFuture)
	if err != nil {
		t.Fatal(err)
	}
	if res.Expired || res.Out.Done {
		t.Fatalf("ongoing watch must never expire: %+v", res)
	}
	if res.Delivered != 1 || len(res.Out.Events) != 1 {
		t.Fatalf("expected exactly 1 new message after SinceTS, got %+v", res)
	}
	payload := res.Out.Events[0].Payload
	if payload["wait_ends"] != "ongoing" || payload["ongoing"] != true {
		t.Fatalf("ongoing payload fields = wait_ends:%v ongoing:%v", payload["wait_ends"], payload["ongoing"])
	}
	if _, hasThread := payload["thread_ts"]; hasThread {
		t.Fatalf("DM watch payload must not set empty thread_ts: %+v", payload)
	}
	replies := payload["replies"].([]map[string]interface{})
	if replies[0]["ts"] != "1796284500.000001" || replies[0]["role"] != "recipient" {
		t.Fatalf("delivered reply = %+v", replies[0])
	}
	if link := fmt.Sprint(replies[0]["link"]); strings.Contains(link, "thread_ts=") {
		t.Fatalf("DM reply link should not append empty thread_ts: %s", link)
	}
}

func TestReplyWaitOngoingCadenceStepDown(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	makeJob := func(ongoing bool, age time.Duration, sinceLastRun time.Duration) productScheduleJob {
		j := productScheduleJob{
			ProjectID: "proj-1",
			Schedule: productschedule.Schedule{
				ID:        "cond-step",
				CreatedAt: now.Add(-age).Format(time.RFC3339),
				Condition: &conditiontrigger.Config{
					ReplyWait: &conditiontrigger.ReplyWait{
						Source:  conditiontrigger.ReplySourceSlack,
						Ongoing: ongoing,
					},
				},
			},
		}
		if sinceLastRun >= 0 {
			j.State.LastRunAt = now.Add(-sinceLastRun).Format(time.RFC3339)
		}
		return j
	}

	if replyWaitShouldStepDownSkip(makeJob(false, 48*time.Hour, time.Minute), "cron", now) {
		t.Fatal("non-ongoing wait must never step down")
	}
	if replyWaitShouldStepDownSkip(makeJob(true, 48*time.Hour, time.Minute), "manual", now) {
		t.Fatal("manual checks must never be skipped")
	}
	if replyWaitShouldStepDownSkip(makeJob(true, 12*time.Hour, time.Minute), "cron", now) {
		t.Fatal("ongoing wait under 24h must poll every minute")
	}
	if !replyWaitShouldStepDownSkip(makeJob(true, 25*time.Hour, 2*time.Minute), "cron", now) {
		t.Fatal("ongoing wait over 24h must skip within 5-minute window")
	}
	if replyWaitShouldStepDownSkip(makeJob(true, 25*time.Hour, 5*time.Minute), "cron", now) {
		t.Fatal("ongoing wait over 24h must run once 5 minutes elapsed")
	}
	if replyWaitShouldStepDownSkip(makeJob(true, 25*time.Hour, -1), "cron", now) {
		t.Fatal("ongoing wait with no LastRunAt must run immediately")
	}
}

func TestSlackPickerLinkParsingAndResolve(t *testing.T) {
	// Channel message link -> thread watch on that message.
	ch, msgTS, threadTS, _, ok := slackPickerLinkTarget("https://example.slack.com/archives/C0CHAN0001/p1796284443679519")
	if !ok || ch != "C0CHAN0001" || msgTS != "1796284443.679519" || threadTS != "1796284443.679519" {
		t.Fatalf("channel message link = %s %s %s %t", ch, msgTS, threadTS, ok)
	}
	// Threaded reply link -> thread watch on thread_ts.
	ch, msgTS, threadTS, _, ok = slackPickerLinkTarget("https://example.slack.com/archives/C0CHAN0001/p1796284800000100?thread_ts=1796284443.679519&cid=C0CHAN0001")
	if !ok || ch != "C0CHAN0001" || msgTS != "1796284800.000100" || threadTS != "1796284443.679519" {
		t.Fatalf("thread reply link = %s %s %s %t", ch, msgTS, threadTS, ok)
	}
	// DM message link without thread_ts -> watch the whole DM (empty threadTS).
	ch, msgTS, threadTS, _, ok = slackPickerLinkTarget("https://example.slack.com/archives/D0DIRECT01/p1796284443679519")
	if !ok || ch != "D0DIRECT01" || msgTS != "1796284443.679519" || threadTS != "" {
		t.Fatalf("DM message link = %s %s %s %t", ch, msgTS, threadTS, ok)
	}
	// Channel/DM bare archive URL.
	ch, msgTS, threadTS, _, ok = slackPickerLinkTarget("https://example.slack.com/archives/D0DIRECT01")
	if !ok || ch != "D0DIRECT01" || msgTS != "" || threadTS != "" {
		t.Fatalf("bare archive link = %s %s %s %t", ch, msgTS, threadTS, ok)
	}
	// Non-Slack host must be rejected.
	if _, _, _, _, ok := slackPickerLinkTarget("https://evil.example.com/archives/C0CHAN0001/p1796284443679519"); ok {
		t.Fatal("non-Slack host must be rejected")
	}
	// Group DM name formatter.
	if got := formatSlackMpimName("mpdm-alice--bob--carol-1"); got != "alice, bob, carol" {
		t.Fatalf("mpim name = %q", got)
	}
}

func TestSlackPickerListAndResolveAPI(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		w.Header().Set("Content-Type", "application/json")
		switch strings.TrimPrefix(r.URL.Path, "/") {
		case "auth.test":
			fmt.Fprint(w, `{"ok":true,"user_id":"U0OWNER01","team":"Example Co","url":"https://example.slack.com/"}`)
		case "users.conversations":
			fmt.Fprint(w, `{"ok":true,"channels":[`+
				`{"id":"D0DIRECT01","is_im":true,"user":"U0TEAM001","priority":0.9},`+
				`{"id":"G0GROUP001","is_mpim":true,"name":"mpdm-alice--bob-1","priority":0.5},`+
				`{"id":"C0CHAN0001","is_channel":true,"name":"incidents","topic":{"value":"Production alerts"},"priority":0.2}`+
				`]}`)
		case "users.info":
			if r.FormValue("user") == "U0TEAM001" {
				fmt.Fprint(w, `{"ok":true,"user":{"id":"U0TEAM001","real_name":"Alex Rivera","profile":{"display_name":"Alex Rivera"}}}`)
				return
			}
			fmt.Fprint(w, `{"ok":false,"error":"user_not_found"}`)
		case "conversations.info":
			if r.FormValue("channel") == "C0CHAN0001" {
				fmt.Fprint(w, `{"ok":true,"channel":{"id":"C0CHAN0001","name":"incidents","is_channel":true}}`)
				return
			}
			fmt.Fprint(w, `{"ok":true,"channel":{"id":"D0DIRECT01","is_im":true,"user":"U0TEAM001"}}`)
		case "conversations.history":
			fmt.Fprint(w, `{"ok":true,"messages":[{"type":"message","user":"U0TEAM001","text":"Deploy looks slow on eu-west","ts":"1796284443.679519"}]}`)
		default:
			fmt.Fprint(w, `{"ok":false,"error":"unknown_method"}`)
		}
	}))
	t.Cleanup(srv.Close)
	oldURL, oldHTTP := slackWaitAPIURL, slackWaitHTTP
	slackWaitAPIURL, slackWaitHTTP = srv.URL+"/", srv.Client
	t.Cleanup(func() { slackWaitAPIURL, slackWaitHTTP = oldURL, oldHTTP })

	reader := slackWaitReader{client: slackWaitClient("xoxp-test"), conn: "c-picker-test"}
	ctx := context.Background()

	targets, teamName, dms, chans, err := slackPickerListTargets(ctx, reader, "")
	if err != nil {
		t.Fatal(err)
	}
	if teamName != "Example Co" || dms != 2 || chans != 1 || len(targets) != 3 {
		t.Fatalf("list = team:%q dms:%d chans:%d targets:%+v", teamName, dms, chans, targets)
	}
	if targets[0].Kind != "dm" || targets[0].Label != "Alex Rivera" || targets[0].Link != "https://example.slack.com/archives/D0DIRECT01" {
		t.Fatalf("first target = %+v", targets[0])
	}
	if targets[1].Kind != "group_dm" || targets[1].Label != "alice, bob" {
		t.Fatalf("second target = %+v", targets[1])
	}
	if targets[2].Kind != "channel" || targets[2].Label != "#incidents" || targets[2].Preview != "Production alerts" {
		t.Fatalf("third target = %+v", targets[2])
	}

	// Filtered list matches substring.
	filtered, _, _, _, err := slackPickerListTargets(ctx, reader, "alex")
	if err != nil || len(filtered) != 1 || filtered[0].ChannelID != "D0DIRECT01" {
		t.Fatalf("filtered = %+v err=%v", filtered, err)
	}

	// Resolving a pasted channel thread link returns thread kind + channel label + message preview.
	resolved, ok := slackPickerResolveURL(ctx, reader, "https://example.slack.com/archives/C0CHAN0001/p1796284443679519")
	if !ok || resolved.Kind != "thread" || resolved.Label != "#incidents" || resolved.ThreadTS != "1796284443.679519" || resolved.Preview != "Deploy looks slow on eu-west" {
		t.Fatalf("resolved thread = %+v ok=%t", resolved, ok)
	}
}
