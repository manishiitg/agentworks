package server

import (
	"context"
	"strings"
	"testing"
)

type recordingRCSession struct {
	rcLocalSession
	sent   []string
	update func(rcDelivery)
}

func (s *recordingRCSession) Send(_ context.Context, id, text string, update func(rcDelivery)) error {
	s.sent = append(s.sent, text)
	s.update = update
	update(rcDelivery{State: "received"})
	return nil
}

func TestRCShareReceiptsCannotReadAnotherAnswerOrApprove(t *testing.T) {
	session := new(recordingRCSession)
	r := rcMacRelay{session: session}
	ctx := context.Background()
	call := crewChatCall{Operation: "agent_ask", SubmissionID: "one", Message: "question", SenderName: "Tester"}
	for i := 0; i < 2; i++ {
		if out := r.deliver(ctx, call, "sender", "", 0); out.Status != 200 {
			t.Fatal(out)
		}
	}
	if len(session.sent) != 1 || session.sent[0] != "From Tester: question" {
		t.Fatal(session.sent)
	}
	call.Operation = "agent_answer"
	if r.deliver(ctx, call, "sender", "", 0).Status != 403 {
		t.Fatal("shared asker could approve")
	}
	session.update(rcDelivery{State: "processed", Final: "answer"})
	call.Operation = "agent_read"
	if r.deliver(ctx, call, "other", "one", 0).Status != 403 {
		t.Fatal("wrong sender")
	}
	if out := r.deliver(ctx, call, "sender", "one", 0); out.Status != 200 || !strings.Contains(string(out.Body), `"text":"answer"`) {
		t.Fatal(string(out.Body))
	}
}
