package server

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
)

const slackWaitThreadText = `=== THREAD PARENT MESSAGE ===
From: Owner Person <owner@example.com> (U0OWNER01)
Time: 2026-12-03 13:24:03 IST
Message TS: 1796284443.679519
> Can you check the report?

=== THREAD REPLIES (3 total) ===
--- Reply 1 of 3 ---
From: Teammate One <one@example.com> (U0TEAM001)
Time: 2026-12-03 13:30:00 IST
Message TS: 1796284800.000100
> Looks good to me
> Files: image.png (ID: F1, image/png, 236.6 KB)
--- Reply 2 of 3 ---
From: Owner Person <owner@example.com> (U0OWNER01)
Time: 2026-12-03 13:31:00 IST
Message TS: 1796284860.000200
> thanks
--- Reply 3 of 3 ---
From: Deploy Bot (B0DEPLOY1)
Time: 2026-12-03 13:32:00 IST
Message TS: 1796284920.000300
> Build passed`

func slackWaitTestThread(expires time.Time) *conditiontrigger.SlackThread {
	return &conditiontrigger.SlackThread{Server: "slack", Tool: "slack_send_message", ChannelID: "C0CHAN0001", ThreadTS: "1796284443.679519", SentTS: "1796284443.679519", Link: "https://example.slack.com/archives/C0CHAN0001/p1796284443679519", Label: "#general", ExpiresAt: expires.Unix()}
}

func TestSlackWaitParsesThreadAndChannelText(t *testing.T) {
	wrapped, _ := json.Marshal(map[string]string{"messages": slackWaitThreadText, "pagination_info": ""})
	msgs := parseSlackMessages(string(wrapped))
	if len(msgs) != 4 {
		t.Fatalf("messages = %d, want 4: %+v", len(msgs), msgs)
	}
	if msgs[1].Name != "Teammate One" || msgs[1].UID != "U0TEAM001" || msgs[1].TS != "1796284800.000100" || !strings.Contains(msgs[1].Text, "Looks good") || !strings.Contains(msgs[1].Text, "Files: image.png") {
		t.Fatalf("reply = %+v", msgs[1])
	}
	if !msgs[3].Bot() || msgs[1].Bot() {
		t.Fatalf("bot detection wrong: %+v / %+v", msgs[3], msgs[1])
	}
	channel := "=== Message from Teammate Two <two@example.com> (U0TEAM002) at 2026-12-03 14:00:00 IST ===\nMessage TS: 1796290000.000001\n> got it\n> Thread: 2 replies (latest 1796290100.000001)\n> Reactions: +1"
	cm := parseSlackMessages(channel)
	if len(cm) != 1 || cm[0].UID != "U0TEAM002" || cm[0].Text != "got it" || cm[0].Name != "Teammate Two" {
		t.Fatalf("channel message = %+v", cm)
	}
}

// Owner, 4 Dec (#5652): every reply reaches the chat, the owner's and bots' marked; only a message a chat sent
// itself is left out, so a chat's own follow-up never wakes it.
func TestSlackWaitDeliversAllRepliesButTheChatsOwnSendsOnce(t *testing.T) {
	thread := slackWaitTestThread(time.Now().Add(time.Hour))
	msgs := parseSlackMessages(slackWaitThreadText)
	msgs = append(msgs, slackMsg{Name: "Owner Person", UID: "U0OWNER01", TS: "1796284980.000400", Text: "follow-up the chat sent"})
	noteSlackChatSent("1796284980.000400", time.Now())
	res, err := slackWaitPoll("cond-1", "rev-cond-1", thread, nil, msgs, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if res.Delivered != 3 || res.SkippedSent != 1 || res.Out.Done || len(res.Out.Events) != 1 {
		t.Fatalf("result = %+v", res)
	}
	payload := res.Out.Events[0].Payload
	replies := payload["replies"].([]map[string]interface{})
	if replies[0]["from"] != "Teammate One" || replies[0]["role"] != "other" || replies[0]["user_id"] != "U0TEAM001" || payload["kind"] != "slack_replies" || !strings.Contains(fmt.Sprint(payload["stop_with"]), "automations action=update scope=watcher id=cond-1 expected_revision=rev-cond-1") {
		t.Fatalf("payload = %+v", payload)
	}
	// #5660: off by default the chat only suggests a reply; on, it may answer in the thread itself.
	if payload["auto_reply"] != false || !strings.HasPrefix(fmt.Sprint(payload["reply_on_slack"]), "Off:") {
		t.Fatalf("auto reply off by default: %v / %v", payload["auto_reply"], payload["reply_on_slack"])
	}
	thread.AutoReply = true
	if rule := slackWaitReplyRule(thread); !strings.HasPrefix(rule, "On:") || !strings.Contains(rule, "thread_ts") || !strings.Contains(rule, "slack_add_reaction") {
		t.Fatalf("auto reply on: %s", rule)
	}
	thread.AutoReply = false
	if replies[1]["role"] != "you" || replies[2]["role"] != "bot" || res.Roles["other"] != 1 || res.Roles["you"] != 1 || res.Roles["bot"] != 1 {
		t.Fatalf("owner and bot replies must be marked: %+v roles=%v", replies, res.Roles)
	}
	if !strings.HasPrefix(fmt.Sprint(replies[0]["link"]), "https://example.slack.com/archives/C0CHAN0001/p1796284800000100?thread_ts=") {
		t.Fatalf("reply link = %v", replies[0]["link"])
	}
	// The next check sees the same thread: nothing new reaches the chat.
	again, err := slackWaitPoll("cond-1", "rev-cond-1", thread, res.Out.State, msgs, time.Now())
	if err != nil || len(again.Out.Events) != 0 || again.SkippedSent != 0 {
		t.Fatalf("second check = %+v err=%v", again, err)
	}
}

func TestSlackWaitBatchesRepliesAndBoundsPayload(t *testing.T) {
	thread := slackWaitTestThread(time.Now().Add(time.Hour))
	msgs := []slackMsg{{Name: "Owner", UID: "U0OWNER01", TS: thread.SentTS, Text: "question"}}
	for i := 0; i < 13; i++ {
		msgs = append(msgs, slackMsg{Name: "Teammate", UID: "U0TEAM001", TS: fmt.Sprintf("17962848%02d.000000", 50+i), Text: strings.Repeat("é", 400)})
	}
	var state json.RawMessage
	total, events := 0, 0
	for i := 0; i < 10 && total < 13; i++ {
		res, err := slackWaitPoll("cond-2", "rev-cond-2", thread, state, msgs, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range res.Out.Events {
			data, _ := json.Marshal(ev.Payload)
			if len(data) > slackWaitPayloadBytes {
				t.Fatalf("payload %d bytes", len(data))
			}
			n := len(ev.Payload["replies"].([]map[string]interface{}))
			if n > slackWaitMaxReplies {
				t.Fatalf("event carries %d replies", n)
			}
			total += n
			events++
		}
		state = res.Out.State
	}
	if total != 13 || events < 2 {
		t.Fatalf("delivered %d replies in %d events", total, events)
	}
	short := append([]slackMsg{}, msgs[0])
	for i := 0; i < 12; i++ {
		short = append(short, slackMsg{Name: "Teammate", UID: "U0TEAM001", TS: fmt.Sprintf("17962849%02d.000000", 10+i), Text: "ok"})
	}
	res, _ := slackWaitPoll("cond-3", "rev-cond-3", thread, nil, short, time.Now())
	if res.Delivered != slackWaitMaxReplies {
		t.Fatalf("first event carries %d replies, want %d", res.Delivered, slackWaitMaxReplies)
	}
}

func TestSlackWaitExpirySendsOneFinalEvent(t *testing.T) {
	thread := slackWaitTestThread(time.Now().Add(-time.Minute))
	res, err := slackWaitPoll("cond-4", "rev-cond-4", thread, nil, parseSlackMessages(slackWaitThreadText), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !res.Out.Done || !res.Expired || len(res.Out.Events) != 2 || res.Out.Events[1].ID != "expired" || res.Out.Events[1].Payload["kind"] != "wait_expired" {
		t.Fatalf("expiry = %+v", res)
	}
}

func TestSlackWaitSendTarget(t *testing.T) {
	channel, thread, sent, link, _, ok := slackSendTarget(map[string]interface{}{"channel_id": "C0CHAN0001", "message": "hi"}, "Message sent: https://example.slack.com/archives/C0CHAN0001/p1796284443679519")
	if !ok || channel != "C0CHAN0001" || thread != "1796284443.679519" || sent != thread || !strings.HasSuffix(link, "p1796284443679519") {
		t.Fatalf("top-level send = %s %s %s %s %t", channel, thread, sent, link, ok)
	}
	channel, thread, sent, _, _, ok = slackSendTarget(map[string]interface{}{"channel_id": "C0CHAN0001", "thread_ts": "1796284443.679519"}, `{"link":"https://example.slack.com/archives/C0CHAN0001/p1796284800000100?thread_ts=1796284443.679519&cid=C0CHAN0001"}`)
	if !ok || channel != "C0CHAN0001" || thread != "1796284443.679519" || sent != "1796284800.000100" {
		t.Fatalf("thread reply = %s %s %s %t", channel, thread, sent, ok)
	}
	channel, _, sent, _, name, ok := slackSendTarget(map[string]interface{}{"channel_id": "D0DIRECT01"}, `{"ok":true,"ts":"1796284443.679519","channel_name":"general"}`)
	if !ok || channel != "D0DIRECT01" || sent != "1796284443.679519" || name != "general" {
		t.Fatalf("ts-only send = %s %s %s %t", channel, sent, name, ok)
	}
	// #5650: Slack's real answer escapes its slashes; a DM sent to a user id must still save the D channel and link.
	channel, _, sent, link, _, ok = slackSendTarget(map[string]interface{}{"channel_id": "U0PERSON01"}, `{"message_link":"https:\/\/example.slack.com\/archives\/D0DIRECT01\/p1796365456536259","message_context":{"message_ts":"1796365456.536259","channel_id":"D0DIRECT01"}}`)
	if !ok || channel != "D0DIRECT01" || sent != "1796365456.536259" || link != "https://example.slack.com/archives/D0DIRECT01/p1796365456536259" {
		t.Fatalf("escaped DM send = %s %s %s %t", channel, sent, link, ok)
	}
	if _, _, _, _, _, ok := slackSendTarget(map[string]interface{}{"channel_id": "C0CHAN0001"}, "sent"); ok {
		t.Fatal("a send without a message time must not start a wait")
	}
	if !isSlackSendTool("slack_c-abc__slack_send_message") || isSlackSendTool("slack_send_message_draft") || isSlackSendTool("slack_read_thread") {
		t.Fatal("send tool detection wrong")
	}
}

func TestSlackWaitConfigValidation(t *testing.T) {
	cfg := conditiontrigger.Config{SlackThread: slackWaitTestThread(time.Now().Add(time.Hour)), Target: conditiontrigger.Target{Kind: "agent", ChatID: "abc", Message: "carry on"}}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid wait refused: %v", err)
	}
	if !cfg.Native() {
		t.Fatal("a Slack wait is a native watch")
	}
	bad := cfg
	bad.Script = "watchers/x.py"
	if bad.Validate() == nil {
		t.Fatal("a Slack wait runs no script")
	}
	bad = cfg
	thread := *cfg.SlackThread
	thread.Server = "../x"
	bad.SlackThread = &thread
	if bad.Validate() == nil {
		t.Fatal("server names cannot carry a path")
	}
	bad = cfg
	bad.GitHubPR = &conditiontrigger.GitHubPR{}
	if bad.Validate() == nil {
		t.Fatal("one source per watch")
	}
}

// #5643: a DM sent to a user id. slack_read_thread refuses the user id with "Error: ... not a channel ID" as a
// successful result, which the wait read as "no replies" for its whole life. It must read the DM channel that
// slack_read_channel names, and a refused read must be an error.
func TestSlackWaitDirectMessageSentToUserID(t *testing.T) {
	thread := slackWaitTestThread(time.Now().Add(time.Hour))
	thread.ChannelID, thread.Link = "U0PERSON01", ""
	reply := "=== Message from Teammate Two <two@example.com> (U0PERSON01) at 2026-12-04 11:40:00 IST ===\nMessage TS: 1796284500.000001\n> done, sending the proof"
	var calls []string
	read := func(tool string, args map[string]interface{}) (string, error) {
		calls = append(calls, tool+":"+args["channel_id"].(string))
		if args["channel_id"] != "D0DIRECT01" && tool == slackReadThreadTool {
			return "Error: initialization_failed: Validation for parameter `channel_id` failed: value is not a channel ID", nil
		}
		if tool == slackReadChanTool {
			return `{"messages":"Channel: DM (D0DIRECT01)\n\n` + strings.ReplaceAll(reply, "\n", `\n`) + `"}`, nil
		}
		return `{"messages":""}`, nil
	}
	msgs, channel, err := slackWaitReadReplies(thread, slackWaitState{}, read)
	if err != nil || channel != "D0DIRECT01" || len(msgs) != 1 || msgs[0].TS != "1796284500.000001" {
		t.Fatalf("user-id DM: channel=%s msgs=%+v err=%v calls=%v", channel, msgs, err, calls)
	}
	if !reflect.DeepEqual(calls, []string{"slack_read_channel:U0PERSON01", "slack_read_thread:D0DIRECT01"}) {
		t.Fatalf("calls = %v", calls)
	}

	thread.ChannelID = "C0CHAN0001"
	if _, _, err := slackWaitReadReplies(thread, slackWaitState{}, read); err == nil || !strings.Contains(err.Error(), "not a channel ID") {
		t.Fatalf("a refused read must fail, got %v", err)
	}
}

// Owner, 4 Dec: each reply says who wrote it relative to the sent message, so the chat judges what to share.
func TestSlackWaitReplyRole(t *testing.T) {
	channel := slackWaitTestThread(time.Now().Add(time.Hour))
	dm := slackWaitTestThread(time.Now().Add(time.Hour))
	dm.ChannelID = "D0DIRECT01"
	byID := slackWaitTestThread(time.Now().Add(time.Hour))
	byID.ChannelID = "U0PERSON01"
	person := slackMsg{Name: "Teammate One", UID: "U0TEAM001"}
	mention := func(text string) []string {
		return slackAddressed(channel, "U0OWNER01", []slackMsg{{UID: "U0OWNER01", TS: channel.SentTS, Text: text}})
	}
	cases := []struct {
		name      string
		thread    *conditiontrigger.SlackThread
		addressed []string
		msg       slackMsg
		want      string
	}{
		{"owner", channel, nil, slackMsg{Name: "Owner Person", UID: "U0OWNER01"}, "you"},
		{"bot", dm, nil, slackMsg{Name: "Deploy Bot", UID: "B0DEPLOY1"}, "bot"},
		{"dm", dm, nil, person, "recipient"},
		{"dm by user id", byID, nil, person, "recipient"},
		{"channel mention", channel, mention("<@U0TEAM001|Teammate One> can you check?"), person, "recipient"},
		{"channel bystander", channel, mention("<@U0TEAM002> can you check?"), person, "other"},
	}
	for _, c := range cases {
		if got := slackReplyRole(c.thread, "U0OWNER01", c.addressed, c.msg); got != c.want {
			t.Errorf("%s: role = %s, want %s", c.name, got, c.want)
		}
	}

	// A reply in someone's thread: its author is a recipient, and stays one on later checks, whose reads start
	// after the sent message (the live case: the reporter counted as other).
	reply := slackWaitTestThread(time.Now().Add(time.Hour))
	reply.ThreadTS, reply.SentTS = "1796284443.679519", "1796284500.000001"
	first := []slackMsg{
		{Name: "Teammate One", UID: "U0TEAM001", TS: reply.ThreadTS, Text: "the app can't write files"},
		{Name: "Owner Person", UID: "U0OWNER01", TS: reply.SentTS, Text: "<@U0TEAM001> please try this"},
	}
	res, err := slackWaitPoll("cond-1", "rev", reply, nil, first, time.Now())
	if err != nil || len(res.Out.Events) != 0 {
		t.Fatalf("first check: %+v %v", res, err)
	}
	later := []slackMsg{
		{Name: "Teammate One", UID: "U0TEAM001", TS: "1796284600.000001", Text: "updating the app"},
		{Name: "Teammate Two", UID: "U0TEAM002", TS: "1796284700.000001", Text: "same here"},
	}
	res, err = slackWaitPoll("cond-1", "rev", reply, res.Out.State, later, time.Now())
	if err != nil || len(res.Out.Events) != 1 {
		t.Fatalf("later check: %+v %v", res, err)
	}
	replies := res.Out.Events[0].Payload["replies"].([]map[string]interface{})
	if replies[0]["role"] != "recipient" || replies[1]["role"] != "other" {
		t.Fatalf("roles = %v / %v", replies[0]["role"], replies[1]["role"])
	}
	// The rule the chat follows names the roles when it may answer itself.
	channel.AutoReply = true
	if rule := slackWaitReplyRule(channel); !strings.Contains(rule, "other (someone else in the channel") {
		t.Fatalf("rule must explain roles: %s", rule)
	}
}

// Slack's send answers with only the channel id; the wait's label comes from the channel read's header.
func TestSlackChannelNameFromRead(t *testing.T) {
	read := `{"messages":"Channel: #bug-reports (C0CHAN0001)\n\n=== Message from Teammate One (U0TEAM001) at 2026-12-04 16:12:35 IST ===\nMessage TS: 1796380955.908089\n> hi"}`
	if got := slackChannelNameFromRead(read, "C0CHAN0001"); got != "bug-reports" {
		t.Fatalf("name = %q", got)
	}
	if got := slackChannelNameFromRead(read, "C0OTHER001"); got != "" {
		t.Fatalf("another channel's header must not name this one: %q", got)
	}
	if got := slackWaitLabel("C0CHAN0001", "bug-reports"); got != "#bug-reports" {
		t.Fatalf("label = %q", got)
	}
}
