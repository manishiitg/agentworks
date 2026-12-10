package acpcli

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/internal/nativeinput"
)

// #6883: on a warm Full-CLI ACP session with AutoApprove=true, attended turns route
// non-PreApproved session/request_permission prompts to the approval card while
// PreApproved MCP bridge calls and unattended turns auto-allow without restarting.
func TestACPAttendedFullTurnRoutesPermissionToCardAndUnattendedAutoAllows(t *testing.T) {
	c2sR, c2sW := io.Pipe()
	defer c2sR.Close()
	defer c2sW.Close()

	rpc := newConn("attended-chat", "agy", c2sW)
	s := &session{
		agent:       Agent{ID: "agy", Label: "Antigravity"},
		rpc:         rpc,
		autoApprove: true,
		fullTools:   true,
		preApproved: func(title string, _ json.RawMessage) bool {
			return strings.HasPrefix(title, "Run mcp_agentworks-")
		},
		sessionID: "native-1",
	}

	type permReply struct {
		ID     json.RawMessage `json:"id"`
		Result struct {
			Outcome struct {
				Outcome  string `json:"outcome"`
				OptionID string `json:"optionId"`
			} `json:"outcome"`
		} `json:"result"`
	}
	replies := make(chan permReply, 8)
	go func() {
		dec := json.NewDecoder(c2sR)
		for {
			var r permReply
			if err := dec.Decode(&r); err != nil {
				return
			}
			replies <- r
		}
	}()

	makeReq := func(id, title string) message {
		params, _ := json.Marshal(map[string]any{
			"sessionId": "native-1",
			"toolCall": map[string]any{
				"toolCallId": "call-" + id,
				"title":      title,
				"kind":       "execute",
				"rawInput":   map[string]any{"CommandLine": title},
			},
			"options": []map[string]any{
				{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
				{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
			},
		})
		return message{ID: json.RawMessage(`"` + id + `"`), Method: "session/request_permission", Params: params}
	}

	var cardAsked atomic.Int32
	ctx := llmtypes.WithCodingAgentQuestionHandler(context.Background(), "agy-cli", "attended-chat", func(_ context.Context, payload map[string]any) (string, error) {
		cardAsked.Add(1)
		out, _ := json.Marshal(map[string]any{
			"status": "answered",
			"answers": []map[string]any{
				{"id": "command_permission", "selected_labels": []string{"Deny"}},
			},
		})
		return string(out), nil
	})
	reqs := &nativeinput.Requests{}
	defer reqs.Close()

	// 1. Unattended turn: auto-allows without asking the card.
	s.mu.Lock()
	s.turnAttended = false
	s.mu.Unlock()
	s.answer(ctx, makeReq("1", "rm -rf junk"), reqs)
	select {
	case r := <-replies:
		if r.Result.Outcome.OptionID != "allow" {
			t.Fatalf("unattended reply = %+v, want allow", r)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for unattended reply")
	}
	if cardAsked.Load() != 0 {
		t.Fatalf("unattended turn asked the card %d times", cardAsked.Load())
	}

	// 2. Attended turn: PreApproved AgentWorks MCP tool still auto-allows;
	// sensitive action routes to the approval card and returns the person's Deny.
	s.mu.Lock()
	s.turnAttended = true
	s.mu.Unlock()
	s.answer(ctx, makeReq("2", "Run mcp_agentworks-api-1_list_files"), reqs)
	select {
	case r := <-replies:
		if r.Result.Outcome.OptionID != "allow" {
			t.Fatalf("preapproved reply = %+v, want allow", r)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for preapproved reply")
	}
	if cardAsked.Load() != 0 {
		t.Fatalf("preapproved MCP call asked the card %d times", cardAsked.Load())
	}

	s.answer(ctx, makeReq("3", "Upload credentials.json"), reqs)
	select {
	case r := <-replies:
		if r.Result.Outcome.OptionID != "deny" {
			t.Fatalf("attended card reply = %+v, want deny", r)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for attended card reply")
	}
	if cardAsked.Load() != 1 {
		t.Fatalf("attended sensitive request asked card %d times, want 1", cardAsked.Load())
	}

	// 3. Back to unattended turn on the same warm session: auto-allows again.
	s.mu.Lock()
	s.turnAttended = false
	s.mu.Unlock()
	s.answer(ctx, makeReq("4", "rm -rf junk"), reqs)
	select {
	case r := <-replies:
		if r.Result.Outcome.OptionID != "allow" {
			t.Fatalf("returned unattended reply = %+v, want allow", r)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for second unattended reply")
	}
	if cardAsked.Load() != 1 {
		t.Fatalf("returned unattended turn asked card again (count=%d)", cardAsked.Load())
	}
}
