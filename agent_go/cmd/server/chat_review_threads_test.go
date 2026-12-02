package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/filesnapshots"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

func reviewThreadCall(t *testing.T, api *StreamingAPI, claims *UserClaims, method, op string, body any) (int, reviewThreadsResponse, string) {
	t.Helper()
	var reader *strings.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = strings.NewReader(string(raw))
	} else {
		reader = strings.NewReader("")
	}
	req := httptest.NewRequest(method, "/?op="+op+"&session_id=chat-r", reader)
	req = req.WithContext(context.WithValue(req.Context(), UserContextKey, claims))
	w := httptest.NewRecorder()
	api.serveChatFileReview(w, req, crewroot.Roots{}, "", op, "", "", filesnapshots.Store{}, func(string) bool { return true })
	var out reviewThreadsResponse
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out, w.Body.String()
}

func reviewThreadByID(threads []reviewThread, id string) (reviewThread, bool) {
	for _, thread := range threads {
		if thread.ID == id {
			return thread, true
		}
	}
	return reviewThread{}, false
}

// #5302: review comments are saved in the chat's journal, survive a reload
// and only move through the person's allowed transitions.
func TestReviewThreadLifecycleAndRefusals(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "true")
	api, _ := newDurableChatAPI(t, "chat-r", "alice")
	alice := &UserClaims{UserID: "alice"}
	post := func(body map[string]any) (int, reviewThreadsResponse, string) {
		return reviewThreadCall(t, api, alice, "POST", "review_thread", body)
	}
	create := map[string]any{"action": "create", "id": "thread-one", "file": "src/main.go", "repo_root": "repo", "side": "after", "start_line": 12, "end_line": 14, "body": "Rename this", "snippet": "func a() {}", "snapshot_params": map[string]string{"snapshot_id": "s1"}}
	code, out, raw := post(create)
	if code != 200 || len(out.Threads) != 1 || out.Threads[0].State != reviewThreadDraft {
		t.Fatalf("create = %d %s", code, raw)
	}
	if code, _, _ := post(create); code != 409 {
		t.Fatalf("duplicate create = %d, want 409", code)
	}
	for name, bad := range map[string]map[string]any{
		"no body":   {"action": "create", "file": "a.go", "side": "after", "start_line": 1, "body": " "},
		"bad side":  {"action": "create", "file": "a.go", "side": "middle", "start_line": 1, "body": "x"},
		"bad lines": {"action": "create", "file": "a.go", "side": "after", "start_line": 5, "end_line": 2, "body": "x"},
		"no file":   {"action": "create", "side": "after", "start_line": 1, "body": "x"},
		"long body": {"action": "create", "file": "a.go", "side": "after", "start_line": 1, "body": strings.Repeat("x", reviewThreadMaxBody+1)},
		"bad id":    {"action": "create", "id": "../x", "file": "a.go", "side": "after", "start_line": 1, "body": "x"},
	} {
		if code, _, _ := post(bad); code != 400 {
			t.Fatalf("%s = %d, want 400", name, code)
		}
	}
	if code, out, _ = post(map[string]any{"action": "edit", "id": "thread-one", "body": "Rename this function"}); code != 200 || out.Threads[0].Body != "Rename this function" {
		t.Fatalf("edit draft = %d %+v", code, out.Threads)
	}
	if code, _, _ := post(map[string]any{"action": "resolve", "id": "thread-one"}); code != 409 {
		t.Fatalf("resolve draft = %d, want 409", code)
	}
	if code, out, _ = post(map[string]any{"action": "send", "ids": []string{"thread-one"}}); code != 200 || out.Threads[0].State != reviewThreadSent || out.Threads[0].SentSequence == 0 {
		t.Fatalf("send = %d %+v", code, out.Threads)
	}
	sentAt := out.Threads[0].SentSequence
	for _, action := range []string{"edit", "delete", "send", "reopen"} {
		if code, _, _ := post(map[string]any{"action": action, "id": "thread-one", "body": "x"}); code != 409 {
			t.Fatalf("%s on sent = %d, want 409", action, code)
		}
	}
	// The agent's turn marks it addressed (PR2 writes this the same way); the
	// sent sequence stays the one that sent it.
	thread, _ := reviewThreadByID(out.Threads, "thread-one")
	thread.State = reviewThreadAddressed
	thread.Replies = append(thread.Replies, reviewThreadReply{Who: "agent", Text: "Renamed.", Status: reviewThreadAddressed})
	if err := api.appendReviewThread("chat-r", thread); err != nil {
		t.Fatal(err)
	}
	code, out, _ = reviewThreadCall(t, api, alice, "GET", "review_threads", nil)
	if code != 200 || out.Threads[0].State != reviewThreadAddressed || out.Threads[0].SentSequence != sentAt || !out.CanReview {
		t.Fatalf("reload after agent = %d %+v can_review=%t", code, out.Threads, out.CanReview)
	}
	if code, out, _ = post(map[string]any{"action": "resolve", "ids": []string{"thread-one"}}); code != 200 || out.Threads[0].State != reviewThreadResolved {
		t.Fatalf("resolve = %d %+v", code, out.Threads)
	}
	if code, out, _ = post(map[string]any{"action": "reopen", "id": "thread-one"}); code != 200 || out.Threads[0].State != reviewThreadSent || out.Threads[0].SentSequence <= sentAt {
		t.Fatalf("reopen = %d %+v", code, out.Threads)
	}
	if code, out, _ = post(map[string]any{"action": "reply", "id": "thread-one", "text": "Also the caller"}); code != 200 || len(out.Threads[0].Replies) != 2 || out.Threads[0].Replies[1].Who != "person" {
		t.Fatalf("reply = %d %+v", code, out.Threads)
	}
	// A removed draft disappears; unknown ids and actions are refused.
	post(map[string]any{"action": "create", "id": "thread-two", "file": "b.go", "side": "before", "start_line": 3, "body": "Why?"})
	if code, out, _ = post(map[string]any{"action": "delete", "id": "thread-two"}); code != 200 || len(out.Threads) != 1 {
		t.Fatalf("delete draft = %d %+v", code, out.Threads)
	}
	if code, _, _ := post(map[string]any{"action": "send", "id": "thread-two"}); code != 404 {
		t.Fatalf("send deleted = %d, want 404", code)
	}
	if code, _, _ := post(map[string]any{"action": "approve", "id": "thread-one"}); code != 400 {
		t.Fatalf("unknown action = %d, want 400", code)
	}
	if code, _, _ := reviewThreadCall(t, api, alice, "GET", "review_thread", nil); code != 405 {
		t.Fatalf("GET write op = %d, want 405", code)
	}
}

// Someone else cannot read a private chat's comments, and a connection
// without crews:run sees them read-only and cannot change them.
func TestReviewThreadAccess(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "true")
	api, _ := newDurableChatAPI(t, "chat-r", "alice")
	create := map[string]any{"action": "create", "id": "thread-one", "file": "a.go", "side": "after", "start_line": 1, "body": "x"}
	if code, _, raw := reviewThreadCall(t, api, &UserClaims{UserID: "alice"}, "POST", "review_thread", create); code != 200 {
		t.Fatalf("owner create = %d %s", code, raw)
	}
	if code, _, _ := reviewThreadCall(t, api, &UserClaims{UserID: "bob"}, "GET", "review_threads", nil); code == 200 {
		t.Fatal("another person read a private chat's review comments")
	}
	if code, _, _ := reviewThreadCall(t, api, &UserClaims{UserID: "bob"}, "POST", "review_thread", map[string]any{"action": "send", "id": "thread-one"}); code == 200 {
		t.Fatal("another person changed a private chat's review comments")
	}
	readOnly := &UserClaims{UserID: "alice", AccessToken: &accesstokens.Token{Scopes: []string{"crews:read"}, AllCrews: true}}
	code, out, _ := reviewThreadCall(t, api, readOnly, "GET", "review_threads", nil)
	if code != 200 || out.CanReview || len(out.Threads) != 1 {
		t.Fatalf("read-only list = %d can_review=%t threads=%d", code, out.CanReview, len(out.Threads))
	}
	if code, _, _ := reviewThreadCall(t, api, readOnly, "POST", "review_thread", map[string]any{"action": "send", "id": "thread-one"}); code != 403 {
		t.Fatalf("read-only send = %d, want 403", code)
	}
}
