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

func TestRCBrowserSeedDescendingPagesOrdersChronologicallyAndStopsAtCursor(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "false")

	credsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(credsDir, ".credentials.json"), []byte(`{"claudeAiOauth":{"accessToken":"secret-oauth-token"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", credsDir)

	var phase int
	var reqCount int
	var seenLimit string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqCount++
		seenLimit = r.URL.Query().Get("limit")
		cursor := r.URL.Query().Get("cursor")
		// Real Anthropic /v1/code/sessions/{id}/events returns descending sequence_num
		// (newest first) and ignores from_sequence_num.
		if phase == 0 {
			switch cursor {
			case "":
				_, _ = w.Write([]byte(`{"data":[
					{"event_id":"ev-104","sequence_num":104,"created_at":"2026-12-19T03:00:04Z","payload":{"type":"result","is_error":false,"result":"Latest answer"}},
					{"event_id":"ev-103","sequence_num":103,"created_at":"2026-12-19T03:00:03Z","payload":{"type":"assistant","message":{"model":"claude-opus-5-5","content":[{"type":"text","text":"Latest answer"}]}}},
					{"event_id":"ev-102","sequence_num":102,"created_at":"2026-12-19T03:00:02Z","payload":{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu-1","content":"ok"}]}}},
					{"event_id":"ev-101","sequence_num":101,"created_at":"2026-12-19T03:00:01Z","payload":{"type":"assistant","message":{"model":"claude-opus-5-5","content":[{"type":"tool_use","id":"tu-1","name":"Bash","input":{"command":"ls"}}]}}}
				],"next_cursor":"101"}`))
			case "101":
				_, _ = w.Write([]byte(`{"data":[
					{"event_id":"ev-100","sequence_num":100,"created_at":"2026-12-19T03:00:00Z","payload":{"type":"user","message":{"role":"user","content":"Oldest prompt"}}}
				],"next_cursor":""}`))
			default:
				t.Errorf("unexpected cursor %q", cursor)
			}
			return
		}
		// Phase 1: incremental catch-up with one new event (seq 105) ahead of 104,103.
		if cursor != "" {
			t.Errorf("incremental re-seed should stop on page 0 once crossing afterSeq, got cursor=%q", cursor)
		}
		_, _ = w.Write([]byte(`{"data":[
			{"event_id":"ev-105","sequence_num":105,"created_at":"2026-12-19T03:00:05Z","payload":{"type":"user","message":{"role":"user","content":"Newest follow-up"}}},
			{"event_id":"ev-104","sequence_num":104,"created_at":"2026-12-19T03:00:04Z","payload":{"type":"result","is_error":false,"result":"Latest answer"}},
			{"event_id":"ev-103","sequence_num":103,"created_at":"2026-12-19T03:00:03Z","payload":{"type":"assistant","message":{"model":"claude-opus-5-5","content":[{"type":"text","text":"Latest answer"}]}}}
		],"next_cursor":"103"}`))
	}))
	defer srv.Close()
	origBase := claudeAILinkBaseURL
	claudeAILinkBaseURL = srv.URL
	defer func() { claudeAILinkBaseURL = origBase }()

	store := storeevents.NewEventStore(200)
	api := &StreamingAPI{eventStore: store}
	sess := newRCBrowserSession(api, "default", "global:claude-code", "cse_desc_long", "aw-rc-desc")

	if err := sess.seedFromREST(context.Background()); err != nil {
		t.Fatalf("seedFromREST: %v", err)
	}
	if seenLimit != "200" {
		t.Fatalf("expected limit=200, got %q", seenLimit)
	}
	evs := store.GetAllEventsRaw("aw-rc-desc")
	wantTypes := []string{"user_message", "tool_call_start", "tool_call_end", "streaming_chunk", "unified_completion"}
	if len(evs) != len(wantTypes) {
		t.Fatalf("expected %d events, got %d", len(wantTypes), len(evs))
	}
	for i, want := range wantTypes {
		if evs[i].Type != want {
			t.Fatalf("event[%d].Type = %q, want %q (events not projected oldest->newest)", i, evs[i].Type, want)
		}
	}
	if sess.lastSeq != 104 {
		t.Fatalf("lastSeq = %d, want 104", sess.lastSeq)
	}

	// Incremental re-seed: must stop after 1 request and append only seq 105 at the bottom.
	phase = 1
	reqCount = 0
	if err := sess.seedFromREST(context.Background()); err != nil {
		t.Fatalf("incremental seedFromREST: %v", err)
	}
	if reqCount != 1 {
		t.Fatalf("expected 1 REST page on incremental catch-up, got %d", reqCount)
	}
	evs = store.GetAllEventsRaw("aw-rc-desc")
	if len(evs) != 6 || evs[5].ID != "rc-user:ev-105" {
		t.Fatalf("expected newest event ev-105 at bottom, got len=%d last=%q", len(evs), evs[len(evs)-1].ID)
	}

	// Tight EventStore retention cap: oldest events drop, newest survive at the bottom.
	phase = 0
	tightStore := storeevents.NewEventStore(2)
	tightAPI := &StreamingAPI{eventStore: tightStore}
	tightSess := newRCBrowserSession(tightAPI, "default", "global:claude-code", "cse_desc_long", "aw-rc-tight")
	if err := tightSess.seedFromREST(context.Background()); err != nil {
		t.Fatalf("tight seedFromREST (empty EventStore with persisted cursor): %v", err)
	}
	tightEvs := tightStore.GetAllEventsRaw("aw-rc-tight")
	if len(tightEvs) != 2 || tightEvs[0].Type != "streaming_chunk" || tightEvs[1].Type != "unified_completion" {
		t.Fatalf("expected newest 2 events retained when EventStore caps retention, got %+v", tightEvs)
	}
}
