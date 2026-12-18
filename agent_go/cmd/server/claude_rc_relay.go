package server

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"sync"
)

// Bound by the local Claude adapter, never by a field in a remote request.
// Updates are correlated by the adapter's event id, not "the last assistant
// message": a phone or another paired writer can be using the same session.
type rcLocalSession interface {
	Send(context.Context, string, string, func(rcDelivery)) error
	Answer(context.Context, json.RawMessage) error
	Stop(context.Context) error
}

type rcDelivery struct {
	State   string
	Waiting bool
	Final   string
}

type rcSubmission struct {
	pair                       bool
	sender, label, message, id string
	delivery                   rcDelivery
	done                       chan struct{}
	failed                     bool
}

type rcMacRelay struct {
	session     rcLocalSession
	mu          sync.Mutex
	submissions map[string]*rcSubmission
}

func (api *StreamingAPI) rcForTab(owner, project, tab string) *rcMacRelay {
	raw, _ := api.rcMacSessions.Load([3]string{owner, project, tab})
	relay, _ := raw.(*rcMacRelay)
	return relay
}

func (r *rcMacRelay) deliver(ctx context.Context, c crewChatCall, sender, readID string, after int) crewChatResult {
	reply := func(status int, v any) crewChatResult {
		b, _ := json.Marshal(v)
		return crewChatResult{ID: c.ID, Status: status, Body: b}
	}
	fail := func(status int, reason, msg string) crewChatResult {
		log.Printf("[CREW_TEAM] event=rc_delivery_failed tab=%q operation=%q reason=%s", c.Tab, c.Operation, reason)
		return reply(status, map[string]string{"error": msg})
	}
	unavailable := func() crewChatResult {
		return fail(409, "unreachable", "Claude isn't reachable. Check the session on its computer.")
	}
	if sender == "" {
		return fail(403, "missing_sender", "Verified sender required.")
	}
	switch c.Operation {
	case "pair_answer":
		if !json.Valid(c.Answer) || r.session.Answer(ctx, c.Answer) != nil {
			return fail(409, "answer_unavailable", "Check the pending question in Claude.")
		}
		return reply(200, map[string]bool{"success": true})
	case "pair_stop":
		if r.session.Stop(ctx) != nil {
			return unavailable()
		}
		return reply(200, map[string]bool{"stopped": true})
	case "pair_queue":
		r.mu.Lock()
		defer r.mu.Unlock()
		rows := []crewPairQueuedRow{}
		for _, s := range r.submissions {
			if s.pair && !s.failed && s.delivery.State != "processed" {
				rows = append(rows, crewPairQueuedRow{ID: s.id, Message: s.message, SenderLabel: s.label, Started: s.delivery.State == "processing"})
			}
		}
		return reply(200, map[string]any{"messages": rows})
	case "agent_read":
		r.mu.Lock()
		defer r.mu.Unlock()
		s := r.submissions[readID]
		if s == nil || s.pair || s.sender != sender {
			return fail(403, "not_asker", "This answer isn't available.")
		}
		if s.failed {
			return unavailable()
		}
		d := s.delivery
		items := []codeTurnItem{}
		if after < 1 && d.Final != "" {
			items = append(items, codeTurnItem{Seq: 1, Role: "assistant", Text: d.Final, Turn: readID})
			after = 1
		}
		return reply(200, map[string]any{"messages": items, "next_after": after, "turn_cursor": true, "working": d.Final == "", "waiting_approval": d.Waiting, "delivery_state": d.State})
	case "agent_answer":
		return fail(403, "share_only", "Only the owner or a paired teammate can approve this.")
	case "pair_send", "agent_ask":
	default:
		return fail(403, "unsupported_action", "This action isn't available for this chat.")
	}
	if len(c.PairAttachments)+len(c.AgentContextRefs)+len(c.WorkflowContextRefs) > 0 || c.RequestedSkillID != "" {
		return fail(400, "unsupported_attachment", "Send text only to this Claude session.")
	}
	if strings.TrimSpace(c.Message) == "" || len([]rune(c.Message)) > codeChatMessageMaxRune {
		return fail(400, "invalid_message", "Write a message within the chat size limit.")
	}
	id := c.SubmissionID
	if id == "" {
		id = c.ID
	}
	if id == "" {
		return fail(400, "missing_submission", "Send the message again.")
	}
	pair := c.Operation == "pair_send"
	label := strings.Join(strings.Fields(firstNonEmptyTrimmed(c.SenderName, c.Caller)), " ")
	r.mu.Lock()
	if r.submissions == nil {
		r.submissions = make(map[string]*rcSubmission)
	}
	s := r.submissions[id]
	if s != nil {
		r.mu.Unlock()
		if s.sender != sender || s.pair != pair || s.message != c.Message {
			return fail(409, "submission_conflict", "This message reference is already in use.")
		}
		select {
		case <-ctx.Done():
			return unavailable()
		case <-s.done:
			if s.failed {
				return unavailable()
			}
		}
	} else {
		s = &rcSubmission{sender: sender, label: label, id: id, pair: pair, message: c.Message, done: make(chan struct{})}
		r.submissions[id] = s
		r.mu.Unlock()
		text := "From " + label + ": " + c.Message
		if line := strings.TrimSpace(c.SenderLine); pair && line != "" {
			// The pairing person's own When <person> asks line (#9057); never the general rule.
			text += "\n\n[When " + label + " asks: " + line + "]"
		}
		err := r.session.Send(ctx, id, text, func(d rcDelivery) {
			r.mu.Lock()
			defer r.mu.Unlock()
			if s.delivery.Final != "" {
				return
			}
			switch d.State {
			case "received":
				if s.delivery.State != "" {
					return
				}
			case "processing":
				if s.delivery.State == "processed" {
					return
				}
			case "processed":
			case "":
				d.State = s.delivery.State
			default:
				return
			}
			s.delivery = d
		})
		r.mu.Lock()
		s.failed = err != nil && s.delivery.State == "" && s.delivery.Final == ""
		if s.failed {
			delete(r.submissions, id)
		}
		close(s.done)
		r.mu.Unlock()
		if s.failed {
			return unavailable()
		}
	}
	return reply(200, map[string]any{"status": "accepted", "query_id": id})
}
