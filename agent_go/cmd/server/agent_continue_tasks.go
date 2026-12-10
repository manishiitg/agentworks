package server

import (
	"context"
	"strings"
	"time"
)

// AgentBridge task state belongs to the admitted message, not to a model plan.
// A reply is a later send from the receiving side of that same conversation.
type agentTaskProgress struct {
	WakeTimes      []time.Time                `json:"wake_times,omitempty"`
	PendingAttempt int                        `json:"pending_attempt,omitempty"`
	NoProgress     int                        `json:"no_progress,omitempty"`
	Status         string                     `json:"status,omitempty"`
	Attempts       int                        `json:"attempts,omitempty"`
	NextWake       time.Time                  `json:"next_wake,omitempty"`
	RemoteState    string                     `json:"remote_state,omitempty"`
	RemoteDue      time.Time                  `json:"remote_due,omitempty"`
	LocalOwner     string                     `json:"local_owner,omitempty"`
	LocalRecord    *ProductConversationRecord `json:"local_record,omitempty"`
	Session        string                     `json:"session,omitempty"`
}

func validAgentReplyStatus(status string) bool {
	switch agentReplyStatus(status) {
	case "", "done", "in_progress", "blocked", "needs_you":
		return true
	}
	return false
}

// #2965: needs_owner was renamed needs_you. Older Mac apps and older servers
// still send the old name for one release; remove this with the work log.
func agentReplyStatus(status string) string {
	if status = strings.TrimSpace(status); status == "needs_owner" {
		return "needs_you"
	}
	return status
}

// agentTaskLatestReply is the latest later send from the other side that answers this task: one tagged with it
// (TaskReplyTo), or an untagged plain reply or progress line. A reply tagged with another task, or a fresh ask or
// counter-question back (a request), does not answer this one, so one reply never closes several tasks.
// Once a reply has closed the task as done, later untagged sends no longer count for it: an untagged progress line is
// sent when no request is open, so it must not reopen finished tasks and wake the chat after a restart (#6283). This
// is read from the stored messages, so mailboxes that already hold such lines are corrected too.
func agentTaskLatestReply(c agentConversation, task agentMessage) (agentMessage, bool) {
	var latest agentMessage
	found := false
	closedAt := 0
	for _, m := range c.Messages {
		if !agentTaskReplyCandidate(c, task, m) {
			continue
		}
		if agentTaskReplyCloses(m) && (closedAt == 0 || m.Sequence < closedAt) {
			closedAt = m.Sequence
		}
	}
	for _, m := range c.Messages {
		if !agentTaskReplyCandidate(c, task, m) {
			continue
		}
		if m.TaskReplyTo == "" && closedAt != 0 && m.Sequence > closedAt {
			continue
		}
		if !found || m.Sequence > latest.Sequence {
			latest, found = m, true
		}
	}
	return latest, found
}

// agentTaskReplyCandidate: m is a later send from the other side (or the asker's own tagged withdraw) that may answer task.
func agentTaskReplyCandidate(c agentConversation, task, m agentMessage) bool {
	if m.TaskReplyTo != "" && m.TaskReplyTo != task.ID || m.TaskReplyTo == "" && m.MessageType == "request" {
		return false
	}
	isAskerWithdraw := m.From == task.From && agentTeamEndpoint(c.Endpoints[1]) && m.TaskReplyTo == task.ID && agentReplyStatus(m.ReplyStatus) == "done"
	return m.Sequence > task.Sequence && (m.From != task.From || isAskerWithdraw) && m.Kind == "" && !m.QueuedRequest
}

// agentTaskReplyCloses: the reply leaves the task done (the default branch of agentTaskState).
func agentTaskReplyCloses(m agentMessage) bool {
	if m.WorkerQuestion {
		return false
	}
	switch agentReplyStatus(m.ReplyStatus) {
	case "blocked", "needs_you", agentTaskStalledStatus, "in_progress":
		return false
	}
	return true
}

// agentTaskAwaitingParent is a task whose worker asked its parent a question the parent has not answered yet.
const agentTaskAwaitingParent = "awaiting_parent"

// agentTaskAnsweredAfter: side sent a message after sequence.
func agentTaskAnsweredAfter(c agentConversation, side, sequence int) bool {
	for _, m := range c.Messages {
		if m.From == side && m.Sequence > sequence && m.Kind == "" {
			return true
		}
	}
	return false
}

// Derive closure from durable sends, never final chat text or tool stdout.
func agentTaskState(c agentConversation, task agentMessage, now time.Time) (string, time.Time) {
	if task.MessageType != "request" || task.Kind != "" || task.Delivery != "delivered" {
		return "", time.Time{}
	}
	if task.TaskProgress.LocalRecord != nil {
		switch remote := agentReplyStatus(task.TaskProgress.RemoteState); remote {
		case "done", "blocked", "needs_you":
			return remote, time.Time{}
		}
	}
	state := "open"
	due := task.TaskProgress.NextWake
	if task.TaskProgress.RemoteDue.After(due) {
		due = task.TaskProgress.RemoteDue
	}
	if reply, ok := agentTaskLatestReply(c, task); ok {
		// A worker's question to its parent waits on the parent, not the person: no wakes, no Needs-you alert,
		// until the parent writes back (worker_chats.go).
		if reply.WorkerQuestion && !agentTaskAnsweredAfter(c, task.From, reply.Sequence) {
			return agentTaskAwaitingParent, time.Time{}
		}
		switch status := agentReplyStatus(reply.ReplyStatus); status {
		case "blocked", "needs_you":
			return status, time.Time{}
		case agentTaskStalledStatus:
			return "stalled", time.Time{}
		case "in_progress":
			state = "in_progress"
			pause := reply.SentAt.Add(2 * time.Minute)
			if pause.After(due) {
				due = pause
			}
		default:
			return "done", time.Time{}
		}
	}
	if personNeedExpired(c, task, now) {
		return "done", time.Time{}
	}
	if task.TaskProgress.NoProgress >= 2 {
		return "stalled", time.Time{}
	}
	if task.TaskProgress.PendingAttempt != 0 {
		return state, now.Add(time.Second)
	}
	recent := agentTaskRecentWakes(task.TaskProgress.WakeTimes, now)
	if len(recent) >= 12 && recent[0].Add(time.Hour).After(due) {
		due = recent[0].Add(time.Hour)
	}
	return state, due
}

func agentTaskRecentWakes(times []time.Time, now time.Time) []time.Time {
	var recent []time.Time
	for _, at := range times {
		if at.After(now.Add(-time.Hour)) {
			recent = append(recent, at)
		}
	}
	return recent
}

func agentTaskWakeDelay(int) time.Duration { return time.Second }

type agentTaskSendKey struct{}
type agentTaskSend struct {
	AutomaticFor string
	Status       string
	ExpectsReply bool
	Queue        bool
	Fields       agentTaskFields
}

func agentTaskSendContext(ctx context.Context, status string, request bool, queue ...bool) context.Context {
	auto, _ := ctx.Value(agentTaskAutoKey{}).(string)
	return context.WithValue(ctx, agentTaskSendKey{}, agentTaskSend{Status: agentReplyStatus(status), ExpectsReply: request || len(queue) > 0 && queue[0], Queue: len(queue) > 0 && queue[0], AutomaticFor: auto})
}

// agentTaskArgsContext is agentTaskSendContext plus the task fields a person or agent typed.
func agentTaskArgsContext(ctx context.Context, args map[string]interface{}) (context.Context, error) {
	ctx = agentTaskSendContext(ctx, stringToolArg(args, "status"), agentMessageRequestArgs(args), agentMessageQueueArgs(args))
	fields, err := agentTaskFieldsFromArgs(args)
	if err != nil {
		return ctx, err
	}
	send, _ := ctx.Value(agentTaskSendKey{}).(agentTaskSend)
	send.Fields = fields
	return context.WithValue(ctx, agentTaskSendKey{}, send), nil
}
func agentMessageRequestArgs(args map[string]interface{}) bool {
	request, _ := args["expects_reply"].(bool)
	ask, _ := args["ask"].(bool)
	action, _ := args["action"].(string)
	return request || ask || action == "ask" || args["message_kind"] == "ask" || agentMessageQueueArgs(args)
}
func agentMessagePurpose(m agentMessage) string {
	if m.MessageType == "request" || m.WorkerQuestion {
		return "Reply expected"
	}
	if m.MessageType == "notification" {
		return "For your information, no reply needed"
	}
	return ""
}
func agentMessageDeliveryInstructions(inbox string, m agentMessage) string {
	label := agentMessagePurpose(m)
	if label == "" {
		return agentMessageInstructions(inbox)
	}
	return label + ". " + agentMessageInstructions(inbox)
}

func agentReplyStatusSchema() map[string]interface{} {
	return map[string]interface{}{"type": "string", "enum": []string{"done", "in_progress", "blocked", "needs_you"}, "description": "Reply in the original thread: done (default; also withdraws your own open Needs-you card when sent to its inbox_id), in_progress (you took it; pauses reminders about 2 minutes), blocked or needs_you (waiting on a person; stops reminders)."}
}

func agentMessageLabeledBody(m agentMessage) string {
	if label := agentMessagePurpose(m); label != "" {
		return label + ".\n\n" + m.Text
	}
	return m.Text
}

// agentFYIMessage is a plain FYI: not a reply, a progress update or a task. It starts the
// recipient's turn like any message (owner, 18 Nov), but never steers a running one and opens no task.
func agentFYIMessage(m agentMessage) bool {
	return m.MessageType == "notification" && m.TaskReplyTo == "" && m.ReplyStatus != "in_progress" && m.Kind == ""
}

// workerQuestionOpenFor: the other side's worker question is still unanswered by side, so side's next message is
// its answer and must reach the worker, even when sent as a progress update (#5592).
func workerQuestionOpenFor(c agentConversation, side int) bool {
	for i := len(c.Messages) - 1; i >= 0; i-- {
		m := c.Messages[i]
		if m.From == side {
			return false
		}
		if m.WorkerQuestion {
			return true
		}
	}
	return false
}

// Delivery is independent of starting a turn. Automatic progress remains quiet.
func quietAgentAttachedMessage(m agentMessage, _ namedMessageAgent) bool {
	return m.Kind == agentTaskUpdateKind || m.ReplyStatus == "in_progress" && m.MessageType != "request"
}

func agentRequestTaskStates(c agentConversation, side int) map[string]map[string]interface{} {
	out := map[string]map[string]interface{}{}
	for _, m := range c.Messages {
		if m.From == side || m.MessageType != "request" || m.Kind != "" {
			continue
		}
		state, due := agentTaskState(c, m, time.Now())
		out[m.ID] = map[string]interface{}{"state": state, "due": due}
	}
	return out
}

type agentTaskAutoKey struct{}

func agentMessageQueueArgs(args map[string]interface{}) bool {
	queue, _ := args["queue"].(bool)
	action, _ := args["action"].(string)
	return queue || action == "queue" || args["message_kind"] == "queue"
}
