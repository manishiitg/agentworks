package server

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/filesnapshots"
	agentevents "github.com/manishiitg/mcpagent/events"
)

func stubReviewOutcome(t *testing.T, fn func(reviewOutcomeInput) ([]reviewOutcomeVerdict, error)) *[]reviewOutcomeInput {
	t.Helper()
	var calls []reviewOutcomeInput
	previous := reviewOutcomeClassify
	reviewOutcomeClassify = func(_ context.Context, _ *StreamingAPI, _ *crewTurnSnapshot, input reviewOutcomeInput) ([]reviewOutcomeVerdict, error) {
		calls = append(calls, input)
		return fn(input)
	}
	t.Cleanup(func() { reviewOutcomeClassify = previous })
	return &calls
}

func reviewOutcomeTurn(t *testing.T, api *StreamingAPI, store *storeevents.EventStore, execution, reply string, files []string, during func()) *crewTurnSnapshot {
	t.Helper()
	start := api.crewSnapshotSequence("chat-r")
	store.AddEvent("chat-r", storeevents.Event{ID: execution + "-msg", Type: "user_message", ExecutionKind: "main_agent", Timestamp: time.Now(), Data: agentevents.NewAgentEvent(storeevents.NewGenericEventData("user_message", map[string]any{"content": "Do the review"}))})
	if during != nil {
		during()
	}
	store.AddEvent("chat-r", storeevents.Event{ID: execution + "-done", Type: "unified_completion", ExecutionID: execution, ExecutionKind: "main_agent", Timestamp: time.Now(), Data: agentevents.NewAgentEvent(storeevents.NewGenericEventData("unified_completion", map[string]any{"final_result": reply}))})
	changes := []map[string]any{}
	for _, file := range files {
		changes = append(changes, map[string]any{"path": file, "status": "modified"})
	}
	record := filesnapshots.Record{ID: "snap-" + execution}
	store.AddEvent("chat-r", storeevents.Event{ID: "file-snapshot:" + record.ID, Type: "reply_file_changes", ExecutionID: execution, ExecutionKind: "main_agent", Timestamp: time.Now(), Data: agentevents.NewAgentEvent(storeevents.NewGenericEventData("reply_file_changes", map[string]any{"snapshot_id": record.ID, "summary": map[string]any{"groups": []map[string]any{{"kind": "repo", "root": "repo", "files": changes}}}}))})
	snapshot := &crewTurnSnapshot{sessionID: "chat-r", executionID: execution, startSequence: start, record: record}
	snapshot.completedSequence.Store(api.crewSnapshotSequence("chat-r"))
	return snapshot
}

func reviewOutcomeEvent(t *testing.T, store *storeevents.EventStore, execution string) (map[string]any, bool) {
	t.Helper()
	for _, event := range store.LastEventsRaw("chat-r", 500) {
		if event.ID == "review-outcome:"+execution && event.Data != nil {
			raw, _ := json.Marshal(event.Data.Data)
			var out map[string]any
			_ = json.Unmarshal(raw, &out)
			return out, true
		}
	}
	return nil, false
}

// #5302: after a turn, the comments sent before it started are checked; the
// model's verdicts become addressed / replied threads and a reply outcome. A
// review sent while the turn ran waits for the next turn, and a failed check
// falls back to the turn's changed files.
func TestReviewOutcomeMarksHandledCommentsAndFallsBackToFiles(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "true")
	api, store := newDurableChatAPI(t, "chat-r", "alice")
	alice := &UserClaims{UserID: "alice"}
	comment := func(id, file string) {
		t.Helper()
		if code, _, raw := reviewThreadCall(t, api, alice, "POST", "review_thread", map[string]any{"action": "create", "id": id, "file": file, "side": "after", "start_line": 3, "body": "Fix " + id}); code != 200 {
			t.Fatalf("create %s = %d %s", id, code, raw)
		}
		if code, _, raw := reviewThreadCall(t, api, alice, "POST", "review_thread", map[string]any{"action": "send", "id": id}); code != 200 {
			t.Fatalf("send %s = %d %s", id, code, raw)
		}
	}
	for _, id := range []string{"thread-a", "thread-b", "thread-c"} {
		comment(id, "repo/"+strings.TrimPrefix(id, "thread-")+".go")
	}
	calls := stubReviewOutcome(t, func(input reviewOutcomeInput) ([]reviewOutcomeVerdict, error) {
		return []reviewOutcomeVerdict{{ID: "thread-a", Status: "addressed", Note: "Renamed it."}, {ID: "thread-b", Status: "asked", Note: "Which name?"}, {ID: "thread-c", Status: "untouched"}, {ID: "not-a-thread", Status: "addressed"}}, nil
	})
	first := reviewOutcomeTurn(t, api, store, "exec-1", "Renamed a; which name for b?", []string{"repo/a.go"}, func() { comment("thread-d", "repo/d.go") })
	api.reviewTurnOutcome(first)
	if len(*calls) != 1 {
		t.Fatalf("classifier calls = %d", len(*calls))
	}
	input := (*calls)[0]
	var ids []string
	for _, thread := range input.Threads {
		ids = append(ids, thread.ID)
	}
	if !slices.Equal(ids, []string{"thread-a", "thread-b", "thread-c"}) || !slices.Contains(input.Files, "repo/a.go") || !strings.Contains(input.Reply, "which name") {
		t.Fatalf("classifier input = ids %v files %v reply %q", ids, input.Files, input.Reply)
	}
	threads, err := api.chatReviewThreads(context.Background(), "chat-r")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"thread-a": reviewThreadAddressed, "thread-b": reviewThreadReplied, "thread-c": reviewThreadSent, "thread-d": reviewThreadSent}
	for _, thread := range threads {
		if thread.State != want[thread.ID] {
			t.Fatalf("%s state = %s, want %s", thread.ID, thread.State, want[thread.ID])
		}
	}
	a, _ := reviewThreadByID(threads, "thread-a")
	if n := len(a.Replies); n != 1 || a.Replies[0].Who != "agent" || a.Replies[0].Text != "Renamed it." || a.Replies[0].SnapshotID != "snap-exec-1" || a.Replies[0].EndSequence == 0 {
		t.Fatalf("agent reply = %+v", a.Replies)
	}
	outcome, ok := reviewOutcomeEvent(t, store, "exec-1")
	if !ok || outcome["decided_by"] != "model" || len(outcome["threads"].([]any)) != 2 {
		t.Fatalf("reply outcome = %+v", outcome)
	}

	// Next turn: the check fails, so the changed files decide. thread-c's
	// file changed; thread-d's did not.
	reviewOutcomeClassify = func(context.Context, *StreamingAPI, *crewTurnSnapshot, reviewOutcomeInput) ([]reviewOutcomeVerdict, error) {
		return nil, errors.New("provider down")
	}
	second := reviewOutcomeTurn(t, api, store, "exec-2", "Done", []string{"Files/repo/c.go"}, nil)
	api.reviewTurnOutcome(second)
	threads, _ = api.chatReviewThreads(context.Background(), "chat-r")
	c, _ := reviewThreadByID(threads, "thread-c")
	d, _ := reviewThreadByID(threads, "thread-d")
	if c.State != reviewThreadAddressed || c.Replies[len(c.Replies)-1].Text != reviewOutcomeNoteChanged || d.State != reviewThreadSent {
		t.Fatalf("fallback states c=%s d=%s", c.State, d.State)
	}
	if outcome, ok := reviewOutcomeEvent(t, store, "exec-2"); !ok || outcome["decided_by"] != "files" {
		t.Fatalf("fallback outcome = %+v", outcome)
	}
}

// A chat without sent comments makes no AI call and records nothing.
func TestReviewOutcomeSkipsChatsWithoutSentComments(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "true")
	api, store := newDurableChatAPI(t, "chat-r", "alice")
	if code, _, raw := reviewThreadCall(t, api, &UserClaims{UserID: "alice"}, "POST", "review_thread", map[string]any{"action": "create", "id": "draft-only", "file": "a.go", "side": "after", "start_line": 1, "body": "Not sent"}); code != 200 {
		t.Fatalf("create = %d %s", code, raw)
	}
	calls := stubReviewOutcome(t, func(reviewOutcomeInput) ([]reviewOutcomeVerdict, error) { return nil, nil })
	api.reviewTurnOutcome(reviewOutcomeTurn(t, api, store, "exec-1", "Hi", []string{"a.go"}, nil))
	if len(*calls) != 0 {
		t.Fatalf("classifier called %d times for a chat with only drafts", len(*calls))
	}
	if _, ok := reviewOutcomeEvent(t, store, "exec-1"); ok {
		t.Fatal("outcome recorded without sent comments")
	}
}

func TestReviewOutcomeParsingAndFileMatch(t *testing.T) {
	verdicts, err := parseReviewOutcomeVerdicts("Here:\n```json\n[{\"id\":\"t1\",\"status\":\"Addressed\",\"note\":\"ok\"}]\n```")
	if err != nil || len(verdicts) != 1 {
		t.Fatalf("parse = %+v %v", verdicts, err)
	}
	valid, err := validReviewOutcomeVerdicts(append(verdicts, reviewOutcomeVerdict{ID: "t1", Status: "asked"}, reviewOutcomeVerdict{ID: "t2", Status: "maybe"}), []reviewThread{{ID: "t1"}, {ID: "t2"}})
	if err != nil || len(valid) != 1 || valid[0].Status != "addressed" {
		t.Fatalf("valid = %+v %v", valid, err)
	}
	if _, err := validReviewOutcomeVerdicts([]reviewOutcomeVerdict{{ID: "other", Status: "addressed"}}, []reviewThread{{ID: "t1"}}); !errors.Is(err, errReviewOutcomeUnusable) {
		t.Fatalf("unknown-only answer err = %v", err)
	}
	if _, err := parseReviewOutcomeVerdicts("I could not decide"); !errors.Is(err, errReviewOutcomeUnusable) {
		t.Fatalf("prose answer err = %v", err)
	}
	for _, pair := range [][2]string{{"repo/a.go", "repo/a.go"}, {"Files/repo/a.go", "repo/a.go"}, {"./repo/a.go", "repo/a.go"}} {
		if !reviewOutcomeSameFile(pair[0], pair[1]) {
			t.Fatalf("%q should match %q", pair[0], pair[1])
		}
	}
	if reviewOutcomeSameFile("repo/ba.go", "a.go") || reviewOutcomeSameFile("", "a.go") {
		t.Fatal("partial file names matched")
	}
}
