package server

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
)

func TestGmailSendArgsAndResultParsing(t *testing.T) {
	ok, subj, to := gmailSendArgs([]string{"gmail", "send", "--to", "maya@example.com", "--subject", "Q4 pricing", "--json"})
	if !ok || subj != "Q4 pricing" || to != "maya@example.com" {
		t.Fatalf("gmail send args = %t %q %q", ok, subj, to)
	}
	if ok, _, _ := gmailSendArgs([]string{"gmail", "send", "--to=maya@example.com", "--dry-run"}); ok {
		t.Fatal("dry-run must not start a wait")
	}
	if ok, _, _ := gmailSendArgs([]string{"gmail", "search", "from:maya"}); ok {
		t.Fatal("gmail search must not start a wait")
	}

	msgID, threadID := parseGmailSendResult(`{"messageId":"193a4bc567890def","threadId":"193a4bc567890aaa"}`)
	if msgID != "193a4bc567890def" || threadID != "193a4bc567890aaa" {
		t.Fatalf("json send result = %q %q", msgID, threadID)
	}
	msgID, threadID = parseGmailSendResult("message_id\t193a4bc567890def\nthread_id\t193a4bc567890aaa\n")
	if msgID != "193a4bc567890def" || threadID != "193a4bc567890aaa" {
		t.Fatalf("plain send result = %q %q", msgID, threadID)
	}
	msgID, threadID = parseGmailSendResult(`{"id":"193a4bc567890def","threadId":"193a4bc567890aaa"}`)
	if msgID != "193a4bc567890def" || threadID != "193a4bc567890aaa" {
		t.Fatalf("alt json send result = %q %q", msgID, threadID)
	}
}

func TestGmailThreadJSONParsingAndPoll(t *testing.T) {
	body := base64.RawURLEncoding.EncodeToString([]byte("Looks good — approved once we update the discount."))
	threadJSON := fmt.Sprintf(`{
		"thread": {
			"id": "193a4bc567890aaa",
			"messages": [
				{
					"id": "193a4bc567890001",
					"threadId": "193a4bc567890aaa",
					"internalDate": "1796440000000",
					"snippet": "Can you sign off?",
					"payload": {
						"mimeType": "text/plain",
						"headers": [
							{"name": "From", "value": "Owner Person <owner@example.com>"},
							{"name": "To", "value": "Maya Lin <maya@example.com>"},
							{"name": "Cc", "value": "Sam Patel <sam@example.com>"},
							{"name": "Subject", "value": "Q4 pricing sign-off"}
						]
					}
				},
				{
					"id": "193a4bc567890002",
					"threadId": "193a4bc567890aaa",
					"internalDate": "1796441000000",
					"snippet": "fallback",
					"payload": {
						"mimeType": "multipart/alternative",
						"headers": [
							{"name": "From", "value": "Maya Lin <maya@example.com>"},
							{"name": "To", "value": "owner@example.com"}
						],
						"parts": [
							{"mimeType": "text/plain", "body": {"data": %q}}
						]
					}
				},
				{
					"id": "193a4bc567890003",
					"threadId": "193a4bc567890aaa",
					"internalDate": "1796442000000",
					"snippet": "Auto-reply: out of office",
					"payload": {
						"mimeType": "text/plain",
						"headers": [
							{"name": "From", "value": "no-reply@example.com"}
						]
					}
				},
				{
					"id": "193a4bc567890004",
					"threadId": "193a4bc567890aaa",
					"internalDate": "1796443000000",
					"snippet": "Follow-up sent by this chat",
					"payload": {
						"mimeType": "text/plain",
						"headers": [
							{"name": "From", "value": "owner@example.com"}
						]
					}
				}
			]
		}
	}`, body)

	msgs, subj, err := parseGmailThreadJSON(threadJSON)
	if err != nil {
		t.Fatal(err)
	}
	if subj != "Q4 pricing sign-off" || len(msgs) != 4 {
		t.Fatalf("parsed subject=%q len=%d", subj, len(msgs))
	}
	if msgs[1].Text != "Looks good — approved once we update the discount." || msgs[1].Email != "maya@example.com" {
		t.Fatalf("decoded message = %+v", msgs[1])
	}

	now := time.Now()
	noteReplyChatSent(conditiontrigger.ReplySourceGmail, "193a4bc567890004", now)
	w := &conditiontrigger.ReplyWait{
		Source:    conditiontrigger.ReplySourceGmail,
		TargetID:  "193a4bc567890aaa",
		ThreadID:  "193a4bc567890aaa",
		SentID:    "193a4bc567890001",
		Link:      gmailThreadLink("193a4bc567890aaa"),
		Label:     "Q4 pricing sign-off",
		ExpiresAt: now.Add(time.Hour).Unix(),
	}
	res, err := gmailWaitPoll("cond-g1", "rev-g1", w, nil, "owner@example.com", msgs, now)
	if err != nil {
		t.Fatal(err)
	}
	if res.Delivered != 2 || res.SkippedSent != 1 || len(res.Out.Events) != 1 || res.Out.Done {
		t.Fatalf("poll result = %+v", res)
	}
	payload := res.Out.Events[0].Payload
	replies := payload["replies"].([]map[string]interface{})
	if replies[0]["role"] != "recipient" || replies[0]["author_id"] != "maya@example.com" || replies[1]["role"] != "bot" {
		t.Fatalf("roles wrong: %+v", replies)
	}
	if payload["source"] != conditiontrigger.ReplySourceGmail || !strings.HasPrefix(fmt.Sprint(payload["reply_rule"]), "Off:") {
		t.Fatalf("payload = %+v", payload)
	}
	// Second poll delivers nothing.
	again, err := gmailWaitPoll("cond-g1", "rev-g1", w, res.Out.State, "owner@example.com", msgs, now)
	if err != nil || again.Delivered != 0 || len(again.Out.Events) != 0 {
		t.Fatalf("second poll = %+v err=%v", again, err)
	}
	// Auto-reply on mentions thread-id.
	w.AutoReply = true
	if rule := gmailWaitReplyRule(w); !strings.HasPrefix(rule, "On:") || !strings.Contains(rule, w.TargetID) {
		t.Fatalf("auto reply rule = %s", rule)
	}
	// Expiry ends the wait.
	w.ExpiresAt = now.Add(-time.Minute).Unix()
	exp, err := gmailWaitPoll("cond-g1", "rev-g1", w, res.Out.State, "owner@example.com", msgs, now)
	if err != nil || !exp.Expired || !exp.Out.Done || len(exp.Out.Events) != 1 || exp.Out.Events[0].Payload["kind"] != "wait_expired" {
		t.Fatalf("expiry = %+v err=%v", exp, err)
	}
	var state replyWaitState
	_ = json.Unmarshal(exp.Out.State, &state)
	if state.Delivered != 2 {
		t.Fatalf("delivered count = %d", state.Delivered)
	}

	// Replying inside an existing thread skips messages before SentID.
	wMid := &conditiontrigger.ReplyWait{
		Source:    conditiontrigger.ReplySourceGmail,
		TargetID:  "193a4bc567890aaa",
		ThreadID:  "193a4bc567890aaa",
		SentID:    "193a4bc567890002",
		Link:      gmailThreadLink("193a4bc567890aaa"),
		Label:     "Q4 pricing sign-off",
		ExpiresAt: now.Add(time.Hour).Unix(),
	}
	midRes, err := gmailWaitPoll("cond-g2", "rev-g2", wMid, nil, "owner@example.com", msgs, now)
	if err != nil || midRes.Delivered != 1 || midRes.SkippedSent != 1 {
		t.Fatalf("mid-thread poll = %+v err=%v", midRes, err)
	}
}
