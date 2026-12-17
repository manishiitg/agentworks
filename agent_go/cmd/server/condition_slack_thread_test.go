package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
	"github.com/slack-go/slack"
)

// slackWaitFakeSlack answers the Slack Web API methods a wait calls with Slack's own JSON (#5704). The thread
// comes back over two pages, so paging is exercised too.
func slackWaitFakeSlack(t *testing.T) slackWaitReader {
	t.Helper()
	users := map[string]string{
		"U0OWNER01":  `{"id":"U0OWNER01","name":"owner","real_name":"Owner Person","profile":{"display_name":"Owner Person"}}`,
		"U0TEAM001":  `{"id":"U0TEAM001","name":"one","real_name":"Teammate One","profile":{"display_name":""}}`,
		"U0PERSON01": `{"id":"U0PERSON01","name":"two","real_name":"Teammate Two","profile":{"display_name":"Teammate Two"}}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		w.Header().Set("Content-Type", "application/json")
		switch strings.TrimPrefix(r.URL.Path, "/") {
		case "auth.test":
			fmt.Fprint(w, `{"ok":true,"user_id":"U0OWNER01","team":"Example"}`)
		case "users.info":
			if u, ok := users[r.FormValue("user")]; ok {
				fmt.Fprintf(w, `{"ok":true,"user":%s}`, u)
				return
			}
			fmt.Fprint(w, `{"ok":false,"error":"user_not_found"}`)
		case "conversations.replies":
			if r.FormValue("channel") != "C0CHAN0001" && r.FormValue("channel") != "D0DIRECT01" {
				fmt.Fprint(w, `{"ok":false,"error":"channel_not_found"}`)
				return
			}
			if r.FormValue("channel") == "D0DIRECT01" {
				fmt.Fprint(w, `{"ok":true,"messages":[{"type":"message","user":"U0OWNER01","text":"are you free?","ts":"1796284443.679519"}],"has_more":false}`)
				return
			}
			if r.FormValue("cursor") == "" {
				fmt.Fprint(w, `{"ok":true,"messages":[`+
					`{"type":"message","user":"U0OWNER01","text":"Can you check the report?","ts":"1796284443.679519","thread_ts":"1796284443.679519"},`+
					`{"type":"message","user":"U0TEAM001","text":"Looks good to me","ts":"1796284800.000100","thread_ts":"1796284443.679519","files":[{"id":"F1","name":"image.png","mimetype":"image/png"}]}`+
					`],"has_more":true,"response_metadata":{"next_cursor":"page2"}}`)
				return
			}
			fmt.Fprint(w, `{"ok":true,"messages":[`+
				`{"type":"message","user":"U0OWNER01","text":"thanks","ts":"1796284860.000200","thread_ts":"1796284443.679519"},`+
				`{"type":"message","subtype":"channel_join","user":"U0TEAM002","text":"joined","ts":"1796284890.000000"},`+
				`{"type":"message","subtype":"bot_message","bot_id":"B0DEPLOY1","username":"Deploy Bot","text":"Build passed","ts":"1796284920.000300","thread_ts":"1796284443.679519"}`+
				`],"has_more":false}`)
		case "conversations.history":
			fmt.Fprint(w, `{"ok":true,"messages":[{"type":"message","user":"U0PERSON01","text":"done, sending the proof","ts":"1796284500.000001"}],"has_more":false}`)
		case "conversations.open":
			fmt.Fprint(w, `{"ok":true,"channel":{"id":"D0DIRECT01","is_im":true}}`)
		case "conversations.info":
			if r.FormValue("channel") == "D0DIRECT01" {
				fmt.Fprint(w, `{"ok":true,"channel":{"id":"D0DIRECT01","is_im":true,"user":"U0PERSON01"}}`)
				return
			}
			fmt.Fprintf(w, `{"ok":true,"channel":{"id":%q,"name":"bug-reports","is_channel":true}}`, r.FormValue("channel"))
		default:
			fmt.Fprint(w, `{"ok":false,"error":"unknown_method"}`)
		}
	}))
	t.Cleanup(srv.Close)
	oldURL, oldHTTP := slackWaitAPIURL, slackWaitHTTP
	slackWaitAPIURL, slackWaitHTTP = srv.URL+"/", srv.Client
	t.Cleanup(func() { slackWaitAPIURL, slackWaitHTTP = oldURL, oldHTTP })
	return slackWaitReader{client: slackWaitClient("xoxp-test"), conn: "c-test" + strings.ToLower(strings.ReplaceAll(t.Name(), "/", "-"))}
}

func slackWaitTestMessages(t *testing.T) []slackMsg {
	t.Helper()
	msgs, err := slackWaitFakeSlack(t).Replies(context.Background(), "C0CHAN0001", "1796284443.679519", "")
	if err != nil {
		t.Fatal(err)
	}
	return msgs
}

func slackWaitTestThread(expires time.Time) *conditiontrigger.ReplyWait {
	return &conditiontrigger.ReplyWait{
		Source:       conditiontrigger.ReplySourceSlack,
		ConnectionID: "slack",
		TargetID:     "C0CHAN0001",
		ThreadID:     "1796284443.679519",
		SentID:       "1796284443.679519",
		Link:         "https://example.slack.com/archives/C0CHAN0001/p1796284443679519",
		Label:        "#general",
		ExpiresAt:    expires.Unix(),
	}
}

// #5704: the wait reads Slack's JSON: names from users.info, bots from bot_id/subtype, files by name, notices
// skipped, every page followed, and the account's own user from auth.test.
func TestSlackWaitReadsSlackJSON(t *testing.T) {
	reader := slackWaitFakeSlack(t)
	ctx := context.Background()
	msgs, err := reader.Replies(ctx, "C0CHAN0001", "1796284443.679519", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 4 {
		t.Fatalf("messages = %d, want 4 (both pages, no join notice): %+v", len(msgs), msgs)
	}
	if msgs[1].Name != "Teammate One" || msgs[1].UID != "U0TEAM001" || msgs[1].TS != "1796284800.000100" || msgs[1].Text != "[file: image.png, image/png, file_id F1]\nLooks good to me" || msgs[1].Time != "2026-12-03T08:00:00Z" {
		t.Fatalf("reply = %+v", msgs[1])
	}
	if !msgs[3].Bot() || msgs[3].Name != "Deploy Bot" || msgs[3].UID != "B0DEPLOY1" || msgs[1].Bot() || msgs[0].Bot() {
		t.Fatalf("bot detection wrong: %+v / %+v", msgs[3], msgs[1])
	}
	if uid, err := reader.SelfUID(ctx); err != nil || uid != "U0OWNER01" {
		t.Fatalf("own account = %q %v", uid, err)
	}
	if name, err := reader.ChannelName(ctx, "C0CHAN0001"); err != nil || name != "bug-reports" {
		t.Fatalf("channel name = %q %v", name, err)
	}
	if name, err := reader.TargetName(ctx, "U0PERSON01"); err != nil || name != "Teammate Two" {
		t.Fatalf("user target name = %q %v", name, err)
	}
	if name, err := reader.TargetName(ctx, "D0DIRECT01"); err != nil || name != "Teammate Two" {
		t.Fatalf("DM target name = %q %v", name, err)
	}
	if got := slackWaitLabel("U0PERSON01", "Teammate Two"); got != "Teammate Two" {
		t.Fatalf("user DM label = %q, want Teammate Two", got)
	}
	if got := slackWaitLabel("D0DIRECT01", "Teammate Two"); got != "Teammate Two" {
		t.Fatalf("DM channel label = %q, want Teammate Two", got)
	}
	if !isRawSlackID("U0PERSON01") || !isRawSlackID("D0DIRECT01") || !isRawSlackID("<@U0PERSON01>") || isRawSlackID("Teammate Two") || isRawSlackID("#bug-reports") {
		t.Fatal("isRawSlackID classification mismatch")
	}
	if _, err := reader.Replies(ctx, "C0NOPE0001", "1796284443.679519", ""); err == nil || slackWaitAPIError(err) != "channel_not_found" {
		t.Fatalf("a refused read must fail with Slack's reason, got %v", err)
	}
}

// Owner, 4 Dec (#5652): every reply reaches the chat, the owner's and bots' marked; only a message a chat sent
// itself is left out, so a chat's own follow-up never wakes it.
func TestSlackWaitDeliversAllRepliesButTheChatsOwnSendsOnce(t *testing.T) {
	thread := slackWaitTestThread(time.Now().Add(time.Hour))
	msgs := slackWaitTestMessages(t)
	msgs = append(msgs, slackMsg{Name: "Owner Person", UID: "U0OWNER01", TS: "1796284980.000400", Text: "follow-up the chat sent"})
	noteSlackChatSent("1796284980.000400", time.Now())
	res, err := slackWaitPoll("cond-1", "rev-cond-1", thread, nil, "U0OWNER01", msgs, time.Now())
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
	again, err := slackWaitPoll("cond-1", "rev-cond-1", thread, res.Out.State, "U0OWNER01", msgs, time.Now())
	if err != nil || len(again.Out.Events) != 0 || again.SkippedSent != 0 {
		t.Fatalf("second check = %+v err=%v", again, err)
	}
}

func TestSlackWaitBatchesRepliesAndBoundsPayload(t *testing.T) {
	thread := slackWaitTestThread(time.Now().Add(time.Hour))
	msgs := []slackMsg{{Name: "Owner", UID: "U0OWNER01", TS: thread.SentID, Text: "question"}}
	for i := 0; i < 13; i++ {
		msgs = append(msgs, slackMsg{Name: "Teammate", UID: "U0TEAM001", TS: fmt.Sprintf("17962848%02d.000000", 50+i), Text: strings.Repeat("é", 400)})
	}
	var state json.RawMessage
	total, events := 0, 0
	for i := 0; i < 10 && total < 13; i++ {
		res, err := slackWaitPoll("cond-2", "rev-cond-2", thread, state, "", msgs, time.Now())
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
	res, _ := slackWaitPoll("cond-3", "rev-cond-3", thread, nil, "", short, time.Now())
	if res.Delivered != slackWaitMaxReplies {
		t.Fatalf("first event carries %d replies, want %d", res.Delivered, slackWaitMaxReplies)
	}
}

func TestSlackWaitExpirySendsOneFinalEvent(t *testing.T) {
	thread := slackWaitTestThread(time.Now().Add(-time.Minute))
	res, err := slackWaitPoll("cond-4", "rev-cond-4", thread, nil, "U0OWNER01", slackWaitTestMessages(t), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !res.Out.Done || !res.Expired || len(res.Out.Events) != 2 || res.Out.Events[1].ID != "expired" || res.Out.Events[1].Payload["kind"] != "wait_expired" {
		t.Fatalf("expiry = %+v", res)
	}
}

func TestSlackWaitSendTarget(t *testing.T) {
	channel, thread, sent, link, _, ok := slackSendTarget(map[string]interface{}{"channel_id": "C0CHAN0001", "message": "hi"}, `{"message_link":"https://example.slack.com/archives/C0CHAN0001/p1796284443679519"}`)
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
	if _, _, _, _, _, ok := slackSendTarget(map[string]interface{}{"channel_id": "C0CHAN0001"}, `{"message_link":"https://evil.example.com/archives/C0CHAN0001/p1796284443679519"}`); ok {
		t.Fatal("only a slack.com link names the sent message")
	}
	if !isSlackSendTool("slack_c-abc__slack_send_message") || !isSlackSendTool("slack_post_message") || !isSlackSendTool("slack_c-abc__slack_schedule_message") || isSlackSendTool("slack_send_message_draft") || isSlackSendTool("slack_read_thread") {
		t.Fatal("send tool detection wrong")
	}
}

func TestSlackWaitConfigValidation(t *testing.T) {
	cfg := conditiontrigger.Config{ReplyWait: slackWaitTestThread(time.Now().Add(time.Hour)), Target: conditiontrigger.Target{Kind: "agent", ChatID: "abc", Message: "carry on"}}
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
	thread := *cfg.ReplyWait
	thread.ConnectionID = "../x"
	bad.ReplyWait = &thread
	if bad.Validate() == nil {
		t.Fatal("server names cannot carry a path")
	}
	bad = cfg
	bad.GitHubPR = &conditiontrigger.GitHubPR{}
	if bad.Validate() == nil {
		t.Fatal("one source per watch")
	}
}

type slackWaitFakeSource struct {
	calls       []string
	threadCalls []string
	fail        error
	repliesFail error
	msgs        map[string][]slackMsg
}

func (f *slackWaitFakeSource) Replies(_ context.Context, channel, thread, oldest string) ([]slackMsg, error) {
	f.calls = append(f.calls, "replies:"+channel+":"+oldest)
	f.threadCalls = append(f.threadCalls, "replies:"+channel+":"+thread+":"+oldest)
	if f.fail != nil {
		return nil, f.fail
	}
	if f.repliesFail != nil {
		return nil, f.repliesFail
	}
	if perThread, ok := f.msgs["replies:"+channel+":"+thread]; ok {
		return perThread, nil
	}
	return f.msgs["replies:"+channel], nil
}

func (f *slackWaitFakeSource) History(_ context.Context, channel, oldest string) ([]slackMsg, error) {
	f.calls = append(f.calls, "history:"+channel+":"+oldest)
	if f.fail != nil {
		return nil, f.fail
	}
	return f.msgs["history:"+channel], nil
}

func (f *slackWaitFakeSource) RecentHistory(_ context.Context, channel, since string) ([]slackMsg, error) {
	f.calls = append(f.calls, "recent:"+channel+":"+since)
	if f.fail != nil {
		return nil, f.fail
	}
	return f.msgs["history:"+channel], nil
}

func (f *slackWaitFakeSource) DirectChannel(_ context.Context, user string) (string, error) {
	f.calls = append(f.calls, "open:"+user)
	return "D0DIRECT01", nil
}

// #5643: a DM sent to a user id reads the D… conversation (conversations.open), its thread and its new
// messages; a refused read is an error, never "no replies".
func TestSlackWaitDirectMessageSentToUserID(t *testing.T) {
	thread := slackWaitTestThread(time.Now().Add(time.Hour))
	thread.TargetID, thread.Link = "U0PERSON01", ""
	src := &slackWaitFakeSource{msgs: map[string][]slackMsg{
		"replies:D0DIRECT01": {{Name: "Owner Person", UID: "U0OWNER01", TS: thread.SentID, Text: "are you free?"}},
		"history:D0DIRECT01": {{Name: "Teammate Two", UID: "U0PERSON01", TS: "1796284500.000001", Text: "done, sending the proof"}},
	}}
	msgs, channel, err := slackWaitReadReplies(context.Background(), thread, slackWaitState{}, src)
	if err != nil || channel != "D0DIRECT01" || len(msgs) != 2 || msgs[1].TS != "1796284500.000001" {
		t.Fatalf("user-id DM: channel=%s msgs=%+v err=%v calls=%v", channel, msgs, err, src.calls)
	}
	if !reflect.DeepEqual(src.calls, []string{"open:U0PERSON01", "replies:D0DIRECT01:", "history:D0DIRECT01:" + thread.SentID}) {
		t.Fatalf("calls = %v", src.calls)
	}
	// Later checks read only what came after the cursor.
	src.calls = nil
	if _, _, err := slackWaitReadReplies(context.Background(), thread, slackWaitState{Cursor: "1796284500.000001", OwnerUID: "U0OWNER01"}, src); err != nil || src.calls[1] != "replies:D0DIRECT01:1796284500.000001" {
		t.Fatalf("later read: %v %v", src.calls, err)
	}

	thread.TargetID = "C0CHAN0001"
	src = &slackWaitFakeSource{fail: errors.New("channel_not_found")}
	if _, _, err := slackWaitReadReplies(context.Background(), thread, slackWaitState{}, src); err == nil {
		t.Fatal("a refused read must fail")
	}
	if len(src.calls) != 1 {
		t.Fatalf("a channel thread reads only the thread: %v", src.calls)
	}
}

// Owner, 4 Dec: each reply says who wrote it relative to the sent message, so the chat judges what to share.
func TestSlackWaitReplyRole(t *testing.T) {
	channel := slackWaitTestThread(time.Now().Add(time.Hour))
	dm := slackWaitTestThread(time.Now().Add(time.Hour))
	dm.TargetID = "D0DIRECT01"
	byID := slackWaitTestThread(time.Now().Add(time.Hour))
	byID.TargetID = "U0PERSON01"
	person := slackMsg{Name: "Teammate One", UID: "U0TEAM001"}
	mention := func(text string) []string {
		return slackAddressed(channel, "U0OWNER01", []slackMsg{{UID: "U0OWNER01", TS: channel.SentID, Text: text}})
	}
	cases := []struct {
		name      string
		thread    *conditiontrigger.ReplyWait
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
	reply.ThreadID, reply.SentID = "1796284443.679519", "1796284500.000001"
	first := []slackMsg{
		{Name: "Teammate One", UID: "U0TEAM001", TS: reply.ThreadID, Text: "the app can't write files"},
		{Name: "Owner Person", UID: "U0OWNER01", TS: reply.SentID, Text: "<@U0TEAM001> please try this"},
	}
	res, err := slackWaitPoll("cond-1", "rev", reply, nil, "U0OWNER01", first, time.Now())
	if err != nil || len(res.Out.Events) != 0 {
		t.Fatalf("first check: %+v %v", res, err)
	}
	later := []slackMsg{
		{Name: "Teammate One", UID: "U0TEAM001", TS: "1796284600.000001", Text: "updating the app"},
		{Name: "Teammate Two", UID: "U0TEAM002", TS: "1796284700.000001", Text: "same here"},
	}
	res, err = slackWaitPoll("cond-1", "rev", reply, res.Out.State, "U0OWNER01", later, time.Now())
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

// The wait's label names the channel (conversations.info gives the name; a DM has none).
func TestSlackWaitLabel(t *testing.T) {
	if got := slackWaitLabel("C0CHAN0001", "bug-reports"); got != "#bug-reports" {
		t.Fatalf("label = %q", got)
	}
	if got := slackWaitLabel("U0PERSON01", ""); got != "a direct message" {
		t.Fatalf("label = %q", got)
	}
	if c, ts, thread, ok := slackLinkTarget("https://example.slack.com/archives/C0CHAN0001/p1796284800000100?thread_ts=1796284443.679519&cid=C0CHAN0001"); !ok || c != "C0CHAN0001" || ts != "1796284800.000100" || thread != "1796284443.679519" {
		t.Fatalf("link = %s %s %s %t", c, ts, thread, ok)
	}
}

func TestSlackWaitPreview(t *testing.T) {
	got := slackWaitPreview(map[string]interface{}{
		"message": "<@U0TEAM001> Can you check `preview-4` on <https://example.com/releases|the release page>?",
	})
	if got != "Can you check preview-4 on the release page?" {
		t.Fatalf("preview = %q", got)
	}
	fallback := slackWaitPreview(map[string]interface{}{
		"text": "*Heads up*\nSecond line of a much longer message that should be truncated cleanly at a word boundary without cutting mid-word",
	})
	if !strings.HasPrefix(fallback, "Heads up Second line") || !strings.HasSuffix(fallback, "…") || len([]rune(fallback)) > slackWaitPreviewMaxRunes {
		t.Fatalf("truncated preview = %q (runes=%d)", fallback, len([]rune(fallback)))
	}
	if empty := slackWaitPreview(map[string]interface{}{"message": "<@U0TEAM001>   "}); empty != "" {
		t.Fatalf("mention-only preview = %q, want empty", empty)
	}
}

// #8370: a teammate's screenshot reached the watching chat only as its name, so the agent never saw it. A watch now
// saves a shared image into the project folder once and names that path; other files keep only their name and ID.
func TestSlackWaitSavesSharedImageForTheAgent(t *testing.T) {
	t.Setenv("WORKSPACE_DOCS_PATH", t.TempDir())
	downloads := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downloads++
		_, _ = w.Write([]byte("PNGDATA"))
	}))
	t.Cleanup(srv.Close)
	oldHTTP := slackWaitHTTP
	slackWaitHTTP = srv.Client
	t.Cleanup(func() { slackWaitHTTP = oldHTTP })
	reader := slackWaitReader{client: slackWaitClient("xoxp-test"), conn: "c-image-test", imageDir: "Crew/example-project"}
	img := slack.File{ID: "F1", Name: "image.png", Mimetype: "image/png", Size: 7, URLPrivateDownload: srv.URL + "/files/F1"}
	doc := slack.File{ID: "F2", Name: "notes.pdf", Mimetype: "application/pdf", Size: 7, URLPrivateDownload: srv.URL + "/files/F2"}
	for i := 0; i < 2; i++ {
		text := withSlackFiles("maybe this is better", []slack.File{img, doc}, reader.saveImage(context.Background()))
		lines := strings.Split(text, "\n")
		if len(lines) != 3 || !strings.HasPrefix(lines[0], "[image: image.png, image/png, file_id F1; saved at ") || lines[1] != "[file: notes.pdf, application/pdf, file_id F2]" || lines[2] != "maybe this is better" {
			t.Fatalf("event text = %q", text)
		}
		saved := strings.SplitN(strings.TrimPrefix(lines[0], "[image: image.png, image/png, file_id F1; saved at "), ". Open", 2)[0]
		if data, err := os.ReadFile(saved); err != nil || string(data) != "PNGDATA" {
			t.Fatalf("saved image %q = %q, %v", saved, data, err)
		}
	}
	if downloads != 1 {
		t.Fatalf("downloads = %d, want 1 (a saved image is not fetched again)", downloads)
	}
}

// #8849: multi-paragraph Slack posts up to 6,000 bytes arrive whole; longer posts or heavily
// JSON-escaped posts truncate cleanly within replyWaitPayloadBytes and set truncated=true.
func TestSlackWaitPreservesLongMessagesAndFlagsTruncation(t *testing.T) {
	thread := slackWaitTestThread(time.Now().Add(time.Hour))

	// 1. A 3,500-byte post arrives whole with no truncated flag.
	medium := strings.Repeat("a", 3490) + " TAIL_WORD"
	msgs := []slackMsg{
		{Name: "Owner", UID: "U0OWNER01", TS: thread.SentID, Text: "question"},
		{Name: "Teammate", UID: "U0TEAM001", TS: "1796284850.000001", Text: medium},
	}
	res, err := slackWaitPoll("cond-long-1", "rev-1", thread, nil, "U0OWNER01", msgs, time.Now())
	if err != nil || res.Delivered != 1 || res.Truncated != 0 {
		t.Fatalf("medium poll = %+v err=%v", res, err)
	}
	replies := res.Out.Events[0].Payload["replies"].([]map[string]interface{})
	if replies[0]["untrusted_text"] != medium {
		t.Fatalf("medium message was altered: len=%d want=%d", len(fmt.Sprint(replies[0]["untrusted_text"])), len(medium))
	}
	if _, hasTrunc := replies[0]["truncated"]; hasTrunc {
		t.Fatalf("untruncated reply must not set truncated: %+v", replies[0])
	}

	// 2. A 7,500-byte post is cut at replyWaitReplyBytes and marked truncated=true.
	over := strings.Repeat("b", 7500)
	resOver, err := slackWaitPoll("cond-long-2", "rev-2", thread, nil, "U0OWNER01", []slackMsg{
		msgs[0],
		{Name: "Teammate", UID: "U0TEAM001", TS: "1796284850.000002", Text: over},
	}, time.Now())
	if err != nil || resOver.Delivered != 1 || resOver.Truncated != 1 {
		t.Fatalf("over-cap poll = %+v err=%v", resOver, err)
	}
	overReplies := resOver.Out.Events[0].Payload["replies"].([]map[string]interface{})
	gotOver := fmt.Sprint(overReplies[0]["untrusted_text"])
	if !strings.HasSuffix(gotOver, "…") || len(strings.TrimSuffix(gotOver, "…")) != replyWaitReplyBytes {
		t.Fatalf("over-cap text len=%d (trimmed=%d), want %d + ellipsis", len(gotOver), len(strings.TrimSuffix(gotOver, "…")), replyWaitReplyBytes)
	}
	if overReplies[0]["truncated"] != true {
		t.Fatalf("over-cap reply missing truncated=true: %+v", overReplies[0])
	}

	// 3. Three 5,500-byte posts batch across checks so none is truncated.
	batchMsgs := []slackMsg{msgs[0]}
	for i := 0; i < 3; i++ {
		batchMsgs = append(batchMsgs, slackMsg{
			Name: "Teammate", UID: "U0TEAM001",
			TS:   fmt.Sprintf("179628486%d.000000", i),
			Text: strings.Repeat(fmt.Sprintf("%d", i), 5500),
		})
	}
	var state json.RawMessage
	delivered, events := 0, 0
	for i := 0; i < 5 && delivered < 3; i++ {
		r, err := slackWaitPoll("cond-long-3", "rev-3", thread, state, "U0OWNER01", batchMsgs, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if r.Truncated != 0 {
			t.Fatalf("batch poll truncated %d replies, want 0", r.Truncated)
		}
		for _, ev := range r.Out.Events {
			data, _ := json.Marshal(ev.Payload)
			if len(data) > replyWaitPayloadBytes {
				t.Fatalf("batch payload %d bytes > %d", len(data), replyWaitPayloadBytes)
			}
			delivered += len(ev.Payload["replies"].([]map[string]interface{}))
			events++
		}
		state = r.Out.State
	}
	if delivered != 3 || events < 2 {
		t.Fatalf("batch delivered %d in %d events, want 3 across >=2 events", delivered, events)
	}

	// 4. Heavy JSON escaping (< expands 6x to \u003c) steps down cleanly within replyWaitPayloadBytes.
	escaped := strings.Repeat("<", 5000)
	resEsc, err := slackWaitPoll("cond-long-4", "rev-4", thread, nil, "U0OWNER01", []slackMsg{
		msgs[0],
		{Name: "Teammate", UID: "U0TEAM001", TS: "1796284870.000000", Text: escaped},
	}, time.Now())
	if err != nil || resEsc.Delivered != 1 || resEsc.Truncated != 1 {
		t.Fatalf("escaped poll = %+v err=%v", resEsc, err)
	}
	escData, _ := json.Marshal(resEsc.Out.Events[0].Payload)
	if len(escData) > replyWaitPayloadBytes {
		t.Fatalf("escaped payload %d bytes > %d", len(escData), replyWaitPayloadBytes)
	}
	escReplies := resEsc.Out.Events[0].Payload["replies"].([]map[string]interface{})
	if escReplies[0]["truncated"] != true {
		t.Fatalf("escaped reply missing truncated=true: %+v", escReplies[0])
	}
}
