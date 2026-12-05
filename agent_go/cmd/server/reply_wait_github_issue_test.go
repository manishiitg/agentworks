package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
)

func TestGitHubIssueReplyTargetAndMCPCallParsing(t *testing.T) {
	repo, num, ok := parseGitHubIssueTarget("acme/app#42")
	if !ok || repo != "acme/app" || num != 42 {
		t.Fatalf("short target = %q %d %t", repo, num, ok)
	}
	repo, num, ok = parseGitHubIssueTarget("https://github.com/acme/app/issues/99#issuecomment-555")
	if !ok || repo != "acme/app" || num != 99 {
		t.Fatalf("url target = %q %d %t", repo, num, ok)
	}
	if _, _, ok := parseGitHubIssueTarget("not-a-repo#42"); ok {
		t.Fatal("invalid repo should fail")
	}
	if _, _, ok := parseGitHubIssueTarget("acme/app#0"); ok {
		t.Fatal("zero issue number should fail")
	}

	// add_issue_comment MCP response (stringified JSON result).
	req := []byte(`{"owner":"acme","repo":"app","issue_number":42,"body":"Checking with @maya"}`)
	resp := []byte(`{"success":true,"result":"{\"id\":2001,\"issue_url\":\"https://api.github.com/repos/acme/app/issues/42\",\"html_url\":\"https://github.com/acme/app/issues/42#issuecomment-2001\"}"}`)
	r, n, cid, link, _ := parseGitHubCommentMCPCall(req, resp)
	if r != "acme/app" || n != 42 || cid != "2001" || !strings.Contains(link, "#issuecomment-2001") {
		t.Fatalf("add_issue_comment parse = %q %d %q %q", r, n, cid, link)
	}

	// create_issue MCP response: id is the issue's DB id, NOT a comment id.
	reqCreate := []byte(`{"owner":"acme","repo":"app","title":"Fix timeout"}`)
	respCreate := []byte(`{"success":true,"result":{"id":999999,"number":77,"title":"Fix timeout","html_url":"https://github.com/acme/app/issues/77"}}`)
	r, n, cid, link, title := parseGitHubCommentMCPCall(reqCreate, respCreate)
	if r != "acme/app" || n != 77 || cid != "" || title != "Fix timeout" || link != "https://github.com/acme/app/issues/77" {
		t.Fatalf("create_issue parse = %q %d %q %q %q", r, n, cid, link, title)
	}

	// Failed MCP call must not start a wait.
	r, n, _, _, _ = parseGitHubCommentMCPCall(req, []byte(`{"success":false,"error":"forbidden"}`))
	if r != "" || n != 0 {
		t.Fatalf("failed MCP call should return empty, got %q %d", r, n)
	}
}

func TestGitHubIssueReplyPollRolesSkipAndClose(t *testing.T) {
	now := time.Date(2026, 12, 5, 13, 0, 0, 0, time.UTC)
	issue := githubIssueDetail{
		Number:    42,
		Title:     "Fix timeout on retry",
		State:     "open",
		HTMLURL:   "https://github.com/acme/app/issues/42",
		UpdatedAt: "2026-12-05T12:55:00Z",
		User:      githubIssueUser{Login: "maya-dev", Type: "User"},
		Assignees: []githubIssueUser{{Login: "sam-ops", Type: "User"}},
	}
	comments := []githubIssueCommentItem{
		{ID: 1001, Body: "Prior context before chat commented", CreatedAt: "2026-12-04T10:00:00Z", User: githubIssueUser{Login: "maya-dev", Type: "User"}},
		{ID: 1002, Body: "Posted fix, @alex-qa can you verify?", CreatedAt: "2026-12-05T12:50:00Z", User: githubIssueUser{Login: "owner-dev", Type: "User"}},
		{ID: 1003, Body: "Verified on staging — looks good!", HTMLURL: "https://github.com/acme/app/issues/42#issuecomment-1003", CreatedAt: "2026-12-05T12:52:00Z", User: githubIssueUser{Login: "alex-qa", Type: "User"}},
		{ID: 1004, Body: "Chat follow-up", CreatedAt: "2026-12-05T12:53:00Z", User: githubIssueUser{Login: "owner-dev", Type: "User"}},
		{ID: 1005, Body: "CI status bot report", CreatedAt: "2026-12-05T12:54:00Z", User: githubIssueUser{Login: "ci-helper[bot]", Type: "Bot"}},
		{ID: 1006, Body: "Thanks everyone!", CreatedAt: "2026-12-05T12:55:00Z", User: githubIssueUser{Login: "owner-dev", Type: "User"}},
		{ID: 1007, Body: "Drive-by comment", CreatedAt: "2026-12-05T12:56:00Z", User: githubIssueUser{Login: "other-user", Type: "User"}},
	}
	noteReplyChatSent(conditiontrigger.ReplySourceGitHubIssue, "1004", now)

	w := &conditiontrigger.ReplyWait{
		Source:    conditiontrigger.ReplySourceGitHubIssue,
		TargetID:  "acme/app#42",
		SentID:    "1002",
		Link:      "https://github.com/acme/app/issues/42",
		Label:     "#42: Fix timeout on retry",
		ExpiresAt: now.Add(time.Hour).Unix(),
	}

	res, err := githubIssueWaitPoll("cond-gh1", "rev-gh1", w, nil, "owner-dev", "acme/app", 42, issue, comments, now.Add(-15*time.Minute), now)
	if err != nil {
		t.Fatal(err)
	}
	// Expect 4 delivered: 1003 (recipient via @mention), 1005 (bot), 1006 (you), 1007 (other); 1001+1002 prior, 1004 skipped chat-sent.
	if res.Delivered != 4 || res.SkippedSent != 1 || len(res.Out.Events) != 1 || res.Out.Done {
		t.Fatalf("poll 1 = %+v", res)
	}
	payload := res.Out.Events[0].Payload
	replies := payload["replies"].([]map[string]interface{})
	if replies[0]["role"] != "recipient" || replies[0]["author_id"] != "alex-qa" {
		t.Fatalf("reply[0] = %+v", replies[0])
	}
	if replies[1]["role"] != "bot" || replies[2]["role"] != "you" || replies[3]["role"] != "other" {
		t.Fatalf("roles = %v %v %v", replies[1]["role"], replies[2]["role"], replies[3]["role"])
	}
	if payload["source"] != conditiontrigger.ReplySourceGitHubIssue || payload["repository"] != "acme/app" || payload["issue_number"] != 42 {
		t.Fatalf("payload = %+v", payload)
	}

	// Second poll delivers nothing.
	again, err := githubIssueWaitPoll("cond-gh1", "rev-gh1", w, res.Out.State, "owner-dev", "acme/app", 42, issue, comments, now.Add(-15*time.Minute), now)
	if err != nil || again.Delivered != 0 || len(again.Out.Events) != 0 {
		t.Fatalf("poll 2 = %+v err=%v", again, err)
	}

	// Issue closes -> delivers closed notification once.
	closedIssue := issue
	closedIssue.State = "closed"
	closedIssue.StateReason = "completed"
	rClosed, err := githubIssueWaitPoll("cond-gh1", "rev-gh1", w, res.Out.State, "owner-dev", "acme/app", 42, closedIssue, comments, now.Add(-15*time.Minute), now.Add(time.Minute))
	if err != nil || rClosed.Delivered != 1 {
		t.Fatalf("closed poll = %+v err=%v", rClosed, err)
	}
	closedReplies := rClosed.Out.Events[0].Payload["replies"].([]map[string]interface{})
	if closedReplies[0]["untrusted_text"] != "Issue closed (completed)" {
		t.Fatalf("closed reply = %+v", closedReplies[0])
	}

	// Expiry ends the wait.
	w.ExpiresAt = now.Unix()
	exp, err := githubIssueWaitPoll("cond-gh1", "rev-gh1", w, rClosed.Out.State, "owner-dev", "acme/app", 42, closedIssue, comments, now.Add(-15*time.Minute), now.Add(2*time.Minute))
	if err != nil || !exp.Expired || !exp.Out.Done || len(exp.Out.Events) != 1 || exp.Out.Events[0].Payload["kind"] != "wait_expired" {
		t.Fatalf("expiry = %+v err=%v", exp, err)
	}
	var st replyWaitState
	_ = json.Unmarshal(exp.Out.State, &st)
	if st.Delivered != 5 {
		t.Fatalf("delivered count = %d, want 5", st.Delivered)
	}
}

func TestGitHubIssueManualWatchBaselinesOldComments(t *testing.T) {
	now := time.Date(2026, 12, 5, 13, 0, 0, 0, time.UTC)
	watchCreated := time.Date(2026, 12, 5, 12, 55, 0, 0, time.UTC)
	issue := githubIssueDetail{Number: 10, Title: "Manual watch", State: "open", User: githubIssueUser{Login: "maya-dev"}}
	comments := []githubIssueCommentItem{
		{ID: 501, Body: "Old comment", CreatedAt: "2026-12-01T10:00:00Z", User: githubIssueUser{Login: "maya-dev"}},
		{ID: 502, Body: "New comment after watch", CreatedAt: "2026-12-05T12:56:00Z", User: githubIssueUser{Login: "maya-dev"}},
	}
	w := &conditiontrigger.ReplyWait{
		Source:    conditiontrigger.ReplySourceGitHubIssue,
		TargetID:  "acme/app#10",
		Label:     "acme/app#10",
		ExpiresAt: now.Add(time.Hour).Unix(),
	}
	res, err := githubIssueWaitPoll("cond-gh2", "rev-gh2", w, nil, "owner-dev", "acme/app", 10, issue, comments, watchCreated, now)
	if err != nil || res.Delivered != 1 {
		t.Fatalf("manual poll = %+v err=%v", res, err)
	}
	replies := res.Out.Events[0].Payload["replies"].([]map[string]interface{})
	if replies[0]["id"] != "502" || replies[0]["role"] != "recipient" {
		t.Fatalf("manual reply = %+v", replies[0])
	}
}
