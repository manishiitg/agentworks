package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

func TestRCBrowserSeedAndProjectionAndCursorPersistence(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "false")

	credsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(credsDir, ".credentials.json"), []byte(`{"claudeAiOauth":{"accessToken":"secret-oauth-token"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", credsDir)

	var seenAuth, seenPlatform string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		seenPlatform = r.Header.Get("anthropic-client-platform")
		if r.URL.Path != "/v1/code/sessions/cse_test123/events" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"data":[
			{"event_id":"ev-1","sequence_num":"10","created_at":"2026-12-15T05:00:00Z","payload":{"type":"user","message":{"role":"user","content":"Check tests"}}},
			{"event_id":"ev-2","sequence_num":11,"created_at":"2026-12-15T05:00:02Z","payload":{"type":"assistant","message":{"model":"claude-sonnet-5-5","content":[{"type":"tool_use","id":"tu-1","name":"Bash","input":{"command":"ls"}},{"type":"text","text":"All good."}]}}},
			{"event_id":"ev-3","sequence_num":"12","created_at":"2026-12-15T05:00:03Z","payload":{"type":"result","is_error":false,"result":"All good."}}
		]}`))
	}))
	defer srv.Close()
	origBase := claudeAILinkBaseURL
	claudeAILinkBaseURL = srv.URL
	defer func() { claudeAILinkBaseURL = origBase }()

	store := storeevents.NewEventStore(200)
	api := &StreamingAPI{eventStore: store}
	sess := newRCBrowserSession(api, "default", "global:claude-code", "cse_test123", "aw-rc-1")

	if err := sess.seedFromREST(context.Background()); err != nil {
		t.Fatalf("seedFromREST: %v", err)
	}
	if seenAuth != "Bearer secret-oauth-token" || seenPlatform != "agentworks" {
		t.Fatalf("unexpected headers auth=%q platform=%q", seenAuth, seenPlatform)
	}
	evs := store.GetAllEventsRaw("aw-rc-1")
	if len(evs) != 4 { // user_message, tool_call_start, streaming_chunk, unified_completion
		t.Fatalf("expected 4 projected events, got %d", len(evs))
	}
	// Reloading a second session should restore sequence cursor 12 from disk.
	reloaded := newRCBrowserSession(api, "default", "global:claude-code", "cse_test123", "aw-rc-1")
	if reloaded.lastSeq != 12 {
		t.Fatalf("expected persisted sequence_num 12, got %d", reloaded.lastSeq)
	}
	// Cursor file must never contain OAuth tokens.
	rawCursor, err := os.ReadFile(sess.statePath)
	if err != nil || strings.Contains(string(rawCursor), "secret-oauth-token") {
		t.Fatalf("cursor file invalid or leaked token: err=%v body=%s", err, string(rawCursor))
	}
}

func TestRCBrowserDeliveryUpdatesAndPermissionLifecycle(t *testing.T) {
	store := storeevents.NewEventStore(200)
	api := &StreamingAPI{eventStore: store}
	sess := newRCBrowserSession(api, "default", "global:claude-code", "cse_live", "aw-rc-2")
	r := &rcMacRelay{session: sess}

	// Simulate an active stdio stdin pipe so Answer/sendPermissionDecision can write JSON.
	pr, pw := io.Pipe()
	defer pr.Close()
	defer pw.Close()
	sess.mu.Lock()
	sess.running = true
	sess.stdin = pw
	sess.mu.Unlock()

	written := make(chan string, 4)
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := pr.Read(buf)
			if n > 0 {
				written <- string(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()

	// Simulate Send registered -> durable echo -> delivery_update -> permission_request -> pair_answer -> result.
	var updates []rcDelivery
	sendObj := &rcBrowserSend{
		id:         "sub-1",
		uuid:       "uuid-1",
		receivedCh: make(chan struct{}),
		update: func(d rcDelivery) {
			updates = append(updates, d)
		},
	}
	sess.mu.Lock()
	sess.sendByUUID["uuid-1"] = sendObj
	sess.mu.Unlock()

	// Delivery update arrives before echo (out of order) and gets buffered cleanly.
	sess.handleDeliveryUpdate("ccr-ev-1", "DELIVERY_STATUS_RECEIVED")
	sess.applyEnvelope(1, "ccr-ev-1", "client", "2026-12-15T05:01:00Z", json.RawMessage(`{"type":"user","uuid":"uuid-1","message":{"role":"user","content":"From Priya: hi"}}`))
	sess.handleDeliveryUpdate("ccr-ev-1", "DELIVERY_STATUS_PROCESSING")

	if len(updates) < 2 || updates[len(updates)-1].State != "processing" {
		t.Fatalf("expected processing delivery update, got %+v", updates)
	}

	// Permission request sets Waiting=true and emits coding_agent_question.
	sess.handlePermissionRequest("req-99", "Bash", "tu-99", json.RawMessage(`{"command":"git status"}`))
	if _, _, waiting := api.pendingCodingAgentQuestion("aw-rc-2"); !waiting {
		t.Fatal("expected pending coding_agent_question on Needs you")
	}

	// Answer via rcMacRelay.deliver("pair_answer") with CodingAgentQuestionAnswerRequest.
	ansBody, _ := json.Marshal(apicontract.CodingAgentQuestionAnswerRequest{
		Provider: "claude-code",
		PromptID: clarificationPromptPrefix + "rc-req-99",
		Answers:  []codingAgentQuestionAnswerInput{{ID: "command_permission", SelectedLabel: "Allow"}},
	})
	res := r.deliver(context.Background(), crewChatCall{Operation: "pair_answer", Tab: "rc-1", Answer: ansBody}, "priya", "", 0)
	if res.Status != http.StatusOK {
		t.Fatalf("pair_answer failed: %d %s", res.Status, string(res.Body))
	}
	line := <-written
	if !strings.Contains(line, `"type":"permission_response"`) || !strings.Contains(line, `"behavior":"allow"`) {
		t.Fatalf("expected allow permission_response written to helper, got %s", line)
	}
	if _, _, waiting := api.pendingCodingAgentQuestion("aw-rc-2"); waiting {
		t.Fatal("expected pending question cleared after answer")
	}

	// Result message finalizes the active turn.
	sess.applyEnvelope(2, "ccr-ev-2", "worker", "2026-12-15T05:01:05Z", json.RawMessage(`{"type":"assistant","message":{"content":[{"type":"text","text":"Done!"}]}}`))
	sess.applyEnvelope(3, "ccr-ev-3", "worker", "2026-12-15T05:01:06Z", json.RawMessage(`{"type":"result","is_error":false,"result":"Done!"}`))
	if len(updates) == 0 || updates[len(updates)-1].State != "processed" || updates[len(updates)-1].Final != "Done!" {
		t.Fatalf("expected processed final Done!, got %+v", updates)
	}
}
