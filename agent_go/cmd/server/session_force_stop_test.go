package server

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	llmproviders "github.com/manishiitg/multi-llm-provider-go"
)

// #3188: when an agent ignores Stop, Force stop must end the turn so the chat is not left "working",
// while the conversation stays usable (it is not a full session stop).
func TestForceStopEndsTheTurnTheAgentIgnored(t *testing.T) {
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","can_create":true,"products":["work"]}]}`)
	sid := "force-stop-chat"
	api, store := newDurableChatAPI(t, sid, "owner")
	store.EnableTurnPhase()
	store.AddEvent(sid, events.Event{ID: "msg-2", Type: "user_message", Timestamp: time.Now()})
	if !store.TurnInProgress(sid) {
		t.Fatal("setup: no running turn")
	}
	api.activeSessions = map[string]*ActiveSessionInfo{sid: {SessionID: sid, UserID: "owner"}}
	canceled := false
	api.agentCancelFuncs = map[string]context.CancelFunc{sid: func() { canceled = true }}
	r := sharedSecretsRequest(http.MethodPost, "/api/session/cancel-turn?force=true", "owner", nil)
	r.Header.Set("X-Session-ID", sid)
	w := httptest.NewRecorder()
	api.handleCancelCurrentTurn(w, r)
	if w.Code != http.StatusNoContent || !canceled {
		t.Fatal("force stop did not cancel the turn", w.Code)
	}
	if store.TurnInProgress(sid) {
		t.Fatal("force stop left the chat working")
	}
	api.stoppedSessionsMu.Lock()
	stopped := api.stoppedSessions[sid]
	api.stoppedSessionsMu.Unlock()
	if stopped {
		t.Fatal("force stop ended the whole conversation")
	}
}

// #6331: on Windows (no tmux) or whenever runningAgents has no agent entry for
// an active `muse serve` (MSP) session, Stop must still deliver turn/interrupt
// to ProviderMuseCLI and emit a structured [CHAT_STOP] log line with reason=.
func TestStopCurrentTurnLogsChatStopAndInterruptsActiveMuseMSPWithoutAgent(t *testing.T) {
	origOS, origMuseActive, origPaneInterrupt := cliHostOS, museMSPSessionActiveCheck, deliverCLIPaneInterrupt
	t.Cleanup(func() {
		cliHostOS, museMSPSessionActiveCheck, deliverCLIPaneInterrupt = origOS, origMuseActive, origPaneInterrupt
	})
	cliHostOS = "windows"

	var logs bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(origOut) })

	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","can_create":true,"products":["work"]}]}`)
	sid := "win-muse-stop-chat"
	api, store := newDurableChatAPI(t, sid, "owner")
	store.EnableTurnPhase()
	store.AddEvent(sid, events.Event{ID: "msg-1", Type: "user_message", Timestamp: time.Now()})
	api.activeSessions = map[string]*ActiveSessionInfo{sid: {SessionID: sid, UserID: "owner"}}

	canceled := false
	api.agentCancelFuncs = map[string]context.CancelFunc{sid: func() { canceled = true }}

	var gotProvider llmproviders.Provider
	var gotSession string
	museMSPSessionActiveCheck = func(owner string) bool { return owner == sid }
	deliverCLIPaneInterrupt = func(_ context.Context, provider llmproviders.Provider, sessionID string) error {
		gotProvider, gotSession = provider, sessionID
		return nil
	}

	r := sharedSecretsRequest(http.MethodPost, "/api/session/cancel-turn", "owner", nil)
	r.Header.Set("X-Session-ID", sid)
	w := httptest.NewRecorder()
	api.handleCancelCurrentTurn(w, r)

	if w.Code != http.StatusNoContent {
		t.Fatalf("cancel-turn HTTP %d: %s", w.Code, w.Body.String())
	}
	if !canceled {
		t.Fatal("expected cancelFunc to be called")
	}
	if gotProvider != llmproviders.ProviderMuseCLI || gotSession != sid {
		t.Fatalf("deliverCLIPaneInterrupt got (%q, %q), want (%q, %q)", gotProvider, gotSession, llmproviders.ProviderMuseCLI, sid)
	}
	want := "[CHAT_STOP] event=turn_stop session=" + sid + " os=windows force=false has_go_turn=true provider=muse-cli method=msp interrupt=\"sent\" cancel_called=true held_pending=false reason=ok"
	if !strings.Contains(logs.String(), want) {
		t.Fatalf("expected %q in logs, got:\n%s", want, logs.String())
	}
}

func TestStopCurrentTurnLogsChatStopAndInterruptsActiveAgyACPWithoutAgent(t *testing.T) {
	origOS, origAgyActive, origPaneInterrupt := cliHostOS, agyACPSessionActiveCheck, deliverCLIPaneInterrupt
	t.Cleanup(func() {
		cliHostOS, agyACPSessionActiveCheck, deliverCLIPaneInterrupt = origOS, origAgyActive, origPaneInterrupt
	})
	cliHostOS = "darwin"

	var logs bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(origOut) })

	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","can_create":true,"products":["work"]}]}`)
	sid := "darwin-agy-acp-stop-chat"
	api, store := newDurableChatAPI(t, sid, "owner")
	store.EnableTurnPhase()
	store.AddEvent(sid, events.Event{ID: "msg-1", Type: "user_message", Timestamp: time.Now()})
	api.activeSessions = map[string]*ActiveSessionInfo{sid: {SessionID: sid, UserID: "owner"}}

	canceled := false
	api.agentCancelFuncs = map[string]context.CancelFunc{sid: func() { canceled = true }}

	var gotProvider llmproviders.Provider
	var gotSession string
	agyACPSessionActiveCheck = func(owner string) bool { return owner == sid }
	deliverCLIPaneInterrupt = func(_ context.Context, provider llmproviders.Provider, sessionID string) error {
		gotProvider, gotSession = provider, sessionID
		return nil
	}

	r := sharedSecretsRequest(http.MethodPost, "/api/session/cancel-turn", "owner", nil)
	r.Header.Set("X-Session-ID", sid)
	w := httptest.NewRecorder()
	api.handleCancelCurrentTurn(w, r)

	if w.Code != http.StatusNoContent {
		t.Fatalf("cancel-turn HTTP %d: %s", w.Code, w.Body.String())
	}
	if !canceled {
		t.Fatal("expected cancelFunc to be called")
	}
	if gotProvider != llmproviders.ProviderAgyCLI || gotSession != sid {
		t.Fatalf("deliverCLIPaneInterrupt got (%q, %q), want (%q, %q)", gotProvider, gotSession, llmproviders.ProviderAgyCLI, sid)
	}
	want := "[CHAT_STOP] event=turn_stop session=" + sid + " os=darwin force=false has_go_turn=true provider=agy-cli method=acp interrupt=\"sent\" cancel_called=true held_pending=false reason=ok"
	if !strings.Contains(logs.String(), want) {
		t.Fatalf("expected %q in logs, got:\n%s", want, logs.String())
	}
}
