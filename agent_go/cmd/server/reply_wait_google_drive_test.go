package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
)

func TestGoogleDriveReplyArgsAndParsers(t *testing.T) {
	got, ok := parseDriveCommentWriteArgs([]string{"drive", "comments", "create", "1AbCdEfGhIjKlMnOp", "Please review", "--quoted", "Q4 pricing", "--json"})
	if !ok || got.Kind != "create" || got.FileID != "1AbCdEfGhIjKlMnOp" || got.CommentID != "" {
		t.Fatalf("create args = %+v ok=%t", got, ok)
	}
	got, ok = parseDriveCommentWriteArgs([]string{"drv", "comments", "reply", "1AbCdEfGhIjKlMnOp", "AAAB1234", "Updated the tier", "--json"})
	if !ok || got.Kind != "reply" || got.FileID != "1AbCdEfGhIjKlMnOp" || got.CommentID != "AAAB1234" {
		t.Fatalf("reply args = %+v ok=%t", got, ok)
	}
	if _, ok := parseDriveCommentWriteArgs([]string{"drive", "comments", "reply", "1AbCdEfGhIjKlMnOp", "AAAB1234", "Done", "--action=resolve"}); ok {
		t.Fatal("resolve-on-reply must not auto-start a wait")
	}
	if _, ok := parseDriveCommentWriteArgs([]string{"drive", "comments", "create", "1AbCdEfGhIjKlMnOp", "Dry run", "--dry-run"}); ok {
		t.Fatal("dry-run must not start a wait")
	}
	if _, ok := parseDriveCommentWriteArgs([]string{"drive", "comments", "list", "1AbCdEfGhIjKlMnOp", "--json"}); ok {
		t.Fatal("comments list must not start a wait")
	}

	if id := parseDriveWriteID(`{"comment":{"id":"AAAB9876"}}`); id != "AAAB9876" {
		t.Fatalf("nested comment id = %q", id)
	}
	if id := parseDriveWriteID(`{"id":"AAAB9876r1"}`); id != "AAAB9876r1" {
		t.Fatalf("top-level reply id = %q", id)
	}
	if id := parseDriveWriteID("comment_id\tAAAB5555\n"); id != "AAAB5555" {
		t.Fatalf("plain id = %q", id)
	}

	name, link := parseDriveFileMetaJSON(`{"file":{"id":"1AbCd","name":"Q4 Pricing Spec","webViewLink":"https://docs.google.com/document/d/1AbCd/edit?usp=drivesdk"}}`)
	if name != "Q4 Pricing Spec" || !strings.Contains(link, "docs.google.com/document/d/1AbCd/edit") {
		t.Fatalf("meta = %q %q", name, link)
	}
	anchored := driveFileCommentLink(link, "1AbCd", "AAAB1234")
	if !strings.Contains(anchored, "disco=AAAB1234") || !strings.Contains(anchored, "usp=drivesdk") {
		t.Fatalf("anchored link = %q", anchored)
	}
	fallbackLink := driveFileCommentLink("", "1AbCd", "AAAB1234")
	if fallbackLink != "https://drive.google.com/file/d/1AbCd/view?disco=AAAB1234" {
		t.Fatalf("fallback link = %q", fallbackLink)
	}
}

func TestGoogleDriveReplyPollSingleCommentAndResolve(t *testing.T) {
	singleJSON := `{
		"comment": {
			"id": "AAABc1",
			"createdTime": "2026-12-05T06:00:00Z",
			"modifiedTime": "2026-12-05T06:08:00Z",
			"content": "Can @maya@example.com confirm the enterprise discount?",
			"resolved": true,
			"quotedFileContent": {"value": "Enterprise tier: 15%"},
			"author": {"displayName": "Owner Person", "me": true},
			"replies": [
				{
					"id": "AAABr1",
					"createdTime": "2026-12-05T06:02:00Z",
					"content": "Confirmed — 15% works for annual.",
					"author": {"displayName": "Maya Lin", "emailAddress": "maya@example.com", "me": false}
				},
				{
					"id": "AAABr2",
					"createdTime": "2026-12-05T06:03:00Z",
					"content": "Chat follow-up",
					"author": {"displayName": "Owner Person", "me": true}
				},
				{
					"id": "AAABr3",
					"createdTime": "2026-12-05T06:04:00Z",
					"content": "Also looping in legal.",
					"author": {"displayName": "Sam Patel", "emailAddress": "sam@example.com", "me": false}
				},
				{
					"id": "AAABr4",
					"createdTime": "2026-12-05T06:05:00Z",
					"content": "",
					"action": "resolve",
					"author": {"displayName": "Owner Person", "me": true}
				},
				{
					"id": "AAABr5",
					"createdTime": "2026-12-05T06:06:00Z",
					"content": "deleted note",
					"deleted": true,
					"author": {"displayName": "Maya Lin", "emailAddress": "maya@example.com"}
				}
			]
		}
	}`
	comments, err := parseDriveCommentsJSON(singleJSON)
	if err != nil || len(comments) != 1 {
		t.Fatalf("parseDriveCommentsJSON = %d err=%v", len(comments), err)
	}

	now := time.Date(2026, 12, 5, 6, 10, 0, 0, time.UTC)
	noteReplyChatSent(conditiontrigger.ReplySourceGoogleDrive, "AAABr2", now)
	w := &conditiontrigger.ReplyWait{
		Source:    conditiontrigger.ReplySourceGoogleDrive,
		TargetID:  "file-123",
		ThreadID:  "AAABc1",
		SentID:    "AAABc1",
		Link:      "https://docs.google.com/document/d/file-123/edit?disco=AAABc1",
		Label:     "Q4 Pricing Spec",
		ExpiresAt: now.Add(time.Hour).Unix(),
	}

	res, err := driveWaitPoll("cond-d1", "rev-d1", w, nil, "owner@example.com", comments, now.Add(-15*time.Minute), now)
	if err != nil {
		t.Fatal(err)
	}
	// Expect 3 delivered: AAABr1 (recipient), AAABr3 (other), AAABr4 (you, resolve); AAABr2 skipped (chat sent), AAABr5 deleted, no synthetic :resolved since AAABr4 has action=resolve.
	if res.Delivered != 3 || res.SkippedSent != 1 || len(res.Out.Events) != 1 || res.Out.Done {
		t.Fatalf("poll result = %+v", res)
	}
	payload := res.Out.Events[0].Payload
	replies := payload["replies"].([]map[string]interface{})
	if replies[0]["role"] != "recipient" || replies[0]["author_id"] != "maya@example.com" {
		t.Fatalf("reply[0] = %+v", replies[0])
	}
	if replies[1]["role"] != "other" || replies[1]["author_id"] != "sam@example.com" {
		t.Fatalf("reply[1] = %+v", replies[1])
	}
	if replies[2]["role"] != "you" || replies[2]["action"] != "resolve" || replies[2]["untrusted_text"] != "Marked comment as resolved" {
		t.Fatalf("reply[2] = %+v", replies[2])
	}
	if payload["source"] != conditiontrigger.ReplySourceGoogleDrive || payload["file_id"] != "file-123" || payload["comment_id"] != "AAABc1" {
		t.Fatalf("payload = %+v", payload)
	}

	// Second poll delivers nothing.
	again, err := driveWaitPoll("cond-d1", "rev-d1", w, res.Out.State, "owner@example.com", comments, now.Add(-15*time.Minute), now)
	if err != nil || again.Delivered != 0 || len(again.Out.Events) != 0 {
		t.Fatalf("second poll = %+v err=%v", again, err)
	}

	// Expiry ends the wait cleanly.
	w.ExpiresAt = now.Add(-time.Minute).Unix()
	exp, err := driveWaitPoll("cond-d1", "rev-d1", w, res.Out.State, "owner@example.com", comments, now.Add(-15*time.Minute), now)
	if err != nil || !exp.Expired || !exp.Out.Done || len(exp.Out.Events) != 1 || exp.Out.Events[0].Payload["kind"] != "wait_expired" {
		t.Fatalf("expiry = %+v err=%v", exp, err)
	}
	var st replyWaitState
	_ = json.Unmarshal(exp.Out.State, &st)
	if st.Delivered != 3 {
		t.Fatalf("delivered count = %d, want 3", st.Delivered)
	}
}

func TestGoogleDriveReplyPollSkipsPriorHistoryOnReplyAndFileWatch(t *testing.T) {
	listJSON := `{
		"comments": [
			{
				"id": "C_OLD",
				"createdTime": "2026-12-01T10:00:00Z",
				"content": "Old comment from last week",
				"author": {"displayName": "Maya Lin", "emailAddress": "maya@example.com"},
				"replies": [
					{"id": "R_OLD1", "createdTime": "2026-12-01T11:00:00Z", "content": "Earlier reply", "author": {"displayName": "Sam Patel", "emailAddress": "sam@example.com"}},
					{"id": "R_SENT", "createdTime": "2026-12-05T06:00:00Z", "content": "Our chat reply", "author": {"displayName": "Owner Person", "me": true}},
					{"id": "R_NEW", "createdTime": "2026-12-05T06:02:00Z", "content": "Thanks, approved!", "author": {"displayName": "Maya Lin", "emailAddress": "maya@example.com"}}
				]
			},
			{
				"id": "C_FRESH",
				"createdTime": "2026-12-05T06:03:00Z",
				"modifiedTime": "2026-12-05T06:04:00Z",
				"content": "New question on slide 4",
				"resolved": true,
				"author": {"displayName": "Sam Patel", "emailAddress": "sam@example.com"}
			}
		]
	}`
	comments, err := parseDriveCommentsJSON(listJSON)
	if err != nil || len(comments) != 2 {
		t.Fatalf("parseDriveCommentsJSON = %d err=%v", len(comments), err)
	}
	now := time.Date(2026, 12, 5, 6, 5, 0, 0, time.UTC)

	// 1. Reply-scoped watch (ThreadID=C_OLD, SentID=R_SENT): must skip C_OLD, R_OLD1, R_SENT and deliver ONLY R_NEW (tagged recipient because Maya authored C_OLD).
	wReply := &conditiontrigger.ReplyWait{
		Source:    conditiontrigger.ReplySourceGoogleDrive,
		TargetID:  "file-999",
		ThreadID:  "C_OLD",
		SentID:    "R_SENT",
		Label:     "Launch Deck",
		ExpiresAt: now.Add(time.Hour).Unix(),
	}
	res, err := driveWaitPoll("cond-d2", "rev-d2", wReply, nil, "owner@example.com", comments, now.Add(-5*time.Minute), now)
	if err != nil || res.Delivered != 1 {
		t.Fatalf("reply-scoped poll = %+v err=%v", res, err)
	}
	replies := res.Out.Events[0].Payload["replies"].([]map[string]interface{})
	if replies[0]["id"] != "R_NEW" || replies[0]["role"] != "recipient" {
		t.Fatalf("reply-scoped item = %+v", replies[0])
	}

	// 2. Whole-file manual watch started at 06:01: must baseline C_OLD/R_OLD1/R_SENT and deliver R_NEW + C_FRESH + C_FRESH:resolved.
	wFile := &conditiontrigger.ReplyWait{
		Source:    conditiontrigger.ReplySourceGoogleDrive,
		TargetID:  "file-999",
		Label:     "Launch Deck",
		ExpiresAt: now.Add(time.Hour).Unix(),
	}
	watchCreated := time.Date(2026, 12, 5, 6, 1, 0, 0, time.UTC)
	fileRes, err := driveWaitPoll("cond-d3", "rev-d3", wFile, nil, "owner@example.com", comments, watchCreated, now)
	if err != nil || fileRes.Delivered != 3 {
		t.Fatalf("file-scoped poll = %+v err=%v", fileRes, err)
	}
	fileReplies := fileRes.Out.Events[0].Payload["replies"].([]map[string]interface{})
	ids := []string{fileReplies[0]["id"].(string), fileReplies[1]["id"].(string), fileReplies[2]["id"].(string)}
	if strings.Join(ids, ",") != "R_NEW,C_FRESH,C_FRESH:resolved" {
		t.Fatalf("file-scoped ids = %v", ids)
	}
}
