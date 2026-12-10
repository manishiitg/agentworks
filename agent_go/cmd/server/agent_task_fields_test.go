package server

import (
	"testing"
	"time"
)

// A task shown under its issue number must not repeat it in its title ("#3018 #3018 Fix…").
func TestAgentTaskTitleDropsItsOwnIssueNumber(t *testing.T) {
	for _, c := range []struct{ ref, message, want string }{
		{"", "#3018 Remove the duplicate name beside the tab.", "Remove the duplicate name beside the tab."},
		{"", "#3018: Remove the duplicate name", "Remove the duplicate name"},
		{"", "Fix #3018 in the Team tab", "Fix #3018 in the Team tab"},
		{"#3018", "#30180 is a different issue", "#30180 is a different issue"},
	} {
		if got := agentTaskTitle(agentTaskFields{Ref: c.ref}, c.message); got != c.want {
			t.Errorf("%q: got %q, want %q", c.message, got, c.want)
		}
	}
}

// #6828: a newer undeliverable request has empty task state ("") and must not shadow
// older open/in_progress requests when selecting which request a status="done" reply closes.
func TestAgentTaskOpenRequestSkipsEmptyUndeliverableState(t *testing.T) {
	now := time.Now().UTC()
	reqInProgress := agentMessage{ID: "req-1", MessageType: "request", Sequence: 1, From: 0, Delivery: "delivered", SentAt: now.Add(-10 * time.Minute)}
	progress := agentMessage{ID: "prog-1", MessageType: "notification", Sequence: 2, From: 1, ReplyStatus: "in_progress", TaskReplyTo: "req-1", SentAt: now.Add(-9 * time.Minute)}
	reqOpen := agentMessage{ID: "req-2", MessageType: "request", Sequence: 3, From: 0, Delivery: "delivered", SentAt: now.Add(-5 * time.Minute)}
	reqUndeliverable := agentMessage{ID: "req-3", MessageType: "request", Sequence: 4, From: 0, Delivery: "undeliverable", SentAt: now.Add(-1 * time.Minute)}

	c := agentConversation{
		ID:       "inbox-test",
		Messages: []agentMessage{reqInProgress, progress, reqOpen, reqUndeliverable},
	}

	if state, _ := agentTaskState(c, reqUndeliverable, now); state != "" {
		t.Fatalf("expected empty state for undeliverable request, got %q", state)
	}

	// First done reply must target req-2 (skipping undeliverable req-3).
	got, ok := agentTaskOpenRequest(c, 1, now)
	if !ok || got.ID != reqOpen.ID {
		t.Fatalf("first open request = (%q, %v), want (%q, true)", got.ID, ok, reqOpen.ID)
	}
	c.Messages = append(c.Messages, agentMessage{
		ID: "done-2", MessageType: "notification", Sequence: 5, From: 1,
		ReplyStatus: "done", TaskReplyTo: got.ID, SentAt: now,
	})
	if state, _ := agentTaskState(c, reqOpen, now); state != "done" {
		t.Fatalf("req-2 state after done reply = %q, want done", state)
	}

	// Second done reply must target req-1 (still skipping undeliverable req-3).
	got, ok = agentTaskOpenRequest(c, 1, now)
	if !ok || got.ID != reqInProgress.ID {
		t.Fatalf("second open request = (%q, %v), want (%q, true)", got.ID, ok, reqInProgress.ID)
	}
	c.Messages = append(c.Messages, agentMessage{
		ID: "done-1", MessageType: "notification", Sequence: 6, From: 1,
		ReplyStatus: "done", TaskReplyTo: got.ID, SentAt: now.Add(time.Second),
	})
	if state, _ := agentTaskState(c, reqInProgress, now); state != "done" {
		t.Fatalf("req-1 state after done reply = %q, want done", state)
	}

	// No open requests remain (req-3 is still ignored).
	if got, ok := agentTaskOpenRequest(c, 1, now); ok {
		t.Fatalf("expected no remaining open request, got %q", got.ID)
	}
}
