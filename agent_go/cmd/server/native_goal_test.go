package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	unifiedevents "github.com/manishiitg/mcpagent/events"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// PLAT-746-988: an over-limit objective must never reach native control; the
// limit is Unicode characters, not bytes. Quoted text/prefixes are not controls.
func TestNativeGoalCommandOwnSessionAndUnicodeBoundary(t *testing.T) {
	for _, query := range []string{"Please use /goal later", "/goalish task"} {
		if _, known, _ := parseNativeGoalCommand(query, "chat"); known {
			t.Fatal("ordinary text became a goal command")
		}
	}
	for _, tc := range []struct {
		query, action string
		bad           bool
	}{{"/goal", "show", false}, {"/goal clear", "clear", false}, {"/goal pause", "pause", false}, {"/goal resume", "resume", false}, {"/goal\nresume", "resume", false}, {"/goal " + strings.Repeat("界", 4000), "set", false}, {"/goal " + strings.Repeat("界", 4001), "set", true}} {
		command, known, err := parseNativeGoalCommand(tc.query, "chat")
		if !known || command.SessionID != "chat" || command.Action != tc.action || (err != nil) != tc.bad {
			t.Fatalf("goal dispatch changed: action=%s known=%t err=%v", command.Action, known, err)
		}
	}
}

// PLAT-746-1037: the goal tool sends the person's own slash command, and only the chat's owner may use it: a teammate's
// or another person's agent is refused before anything is sent.
func TestNativeGoalToolCommandsAndOwnerOnly(t *testing.T) {
	for _, tc := range []struct{ goal, objective, want string }{
		{"set", "  ship the release  ", "/goal ship the release"}, {"show", "", "/goal"}, {"pause", "", "/goal pause"}, {"resume", "", "/goal resume"}, {"clear", "", "/goal clear"},
		{"set", "", ""}, {"set", "clear", ""}, {"stop", "", ""}, {"set", strings.Repeat("a", 4001), ""},
	} {
		if got, refusal := nativeGoalToolQuery(tc.goal, tc.objective); got != tc.want || (tc.want == "") != (refusal != "") {
			t.Fatalf("%s %q: got %q refusal %q", tc.goal, tc.objective, got, refusal)
		}
	}
	chats := []externalCrewChat{{ChatID: "main", OwnerID: "teammate", CanWrite: false, key: "k"}, {ChatID: "mine", OwnerID: "me", CanWrite: true, key: "k2"}}
	for _, chat := range []string{"main", "missing"} {
		req := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "me"}))
		rec := httptest.NewRecorder()
		(&StreamingAPI{}).externalCrewChatGoal(rec, req, map[string]any{"chat_id": chat, "goal": "clear"}, chats, map[string]string{"id": "work"}, "crew")
		if want := map[string]int{"main": http.StatusForbidden, "missing": http.StatusNotFound}[chat]; rec.Code != want {
			t.Fatalf("%s: %d %s", chat, rec.Code, rec.Body.String())
		}
	}
	if nativeGoalOrigin(context.Background(), "set") != "person_set" || nativeGoalOrigin(context.WithValue(context.Background(), nativeGoalToolContextKey{}, "me"), "set") != "tool_set" {
		t.Fatal("a tool-set goal must be logged as tool_set and a typed one as person_set")
	}
}

type countingNativeGoalJournal struct {
	reads  atomic.Int32
	latest *storeevents.Event
}

func (c *countingNativeGoalJournal) Append(_ string, event storeevents.Event) (storeevents.Event, bool, error) {
	return event, true, nil
}
func (c *countingNativeGoalJournal) LoadTail(_ string, _ int) ([]storeevents.Event, error) {
	return nil, nil
}
func (c *countingNativeGoalJournal) Close() error { return nil }
func (c *countingNativeGoalJournal) LatestNativeGoal(_ context.Context, _ string) (*storeevents.Event, error) {
	c.reads.Add(1)
	return c.latest, nil
}

func makeNativeGoalJournalEvent(provider string, goal *llmtypes.NativeGoal, reason string) *storeevents.Event {
	return &storeevents.Event{
		ID:        "goal-evt",
		Type:      "native_goal_updated",
		Timestamp: time.Now(),
		Data: unifiedevents.NewAgentEvent(&unifiedevents.NativeGoalEvent{
			Update: llmtypes.NativeGoalUpdate{
				Provider:        provider,
				NativeSessionID: "native-1",
				Goal:            goal,
				Reason:          reason,
			},
		}),
	}
}

func TestPrepareNativeGoalQueryProviderGatePreservesPauseStopAndContinuation(t *testing.T) {
	newAPI := func(latest *storeevents.Event) (*StreamingAPI, *countingNativeGoalJournal) {
		j := &countingNativeGoalJournal{latest: latest}
		store := storeevents.NewEventStore(16)
		t.Cleanup(store.Stop)
		store.SetDurableJournal(j)
		store.SetSessionOwner("chat-1", "owner")
		return &StreamingAPI{eventStore: store}, j
	}
	ownerReq := func() *http.Request {
		return httptest.NewRequest(http.MethodPost, "/api/query", nil).WithContext(
			context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "owner"}),
		)
	}

	t.Run("non-codex ordinary message skips latestNativeGoal lookup", func(t *testing.T) {
		api, j := newAPI(makeNativeGoalJournalEvent("codex-cli", &llmtypes.NativeGoal{Objective: "ship", Status: "active"}, "native_update"))
		req := QueryRequest{Query: "hello world", AgentMode: "multi-agent"}
		rec := httptest.NewRecorder()
		outReq, handled := api.prepareNativeGoalQuery(rec, ownerReq(), &req, "chat-1", "claude-code", true, true)
		if handled {
			t.Fatal("ordinary message should not be handled as goal command")
		}
		if got := j.reads.Load(); got != 0 {
			t.Fatalf("claude-code ordinary message read LatestNativeGoal %d times, want 0", got)
		}
		if _, paused := llmtypes.NativeGoalTurnPauseForSession(outReq.Context(), "chat-1"); paused {
			t.Fatal("unexpected turn pause on claude-code")
		}
	})

	t.Run("explicit /goal clear on unsupported provider still clears pinned codex goal", func(t *testing.T) {
		api, j := newAPI(makeNativeGoalJournalEvent("codex-cli", &llmtypes.NativeGoal{Objective: "ship", Status: "active"}, "native_update"))
		req := QueryRequest{Query: "/goal clear", AgentMode: "multi-agent"}
		rec := httptest.NewRecorder()
		_, handled := api.prepareNativeGoalQuery(rec, ownerReq(), &req, "chat-1", "openrouter", true, true)
		if !handled || rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Goal cleared.") {
			t.Fatalf("expected /goal clear on unsupported provider to succeed: handled=%t code=%d body=%s", handled, rec.Code, rec.Body.String())
		}
		if j.reads.Load() != 1 {
			t.Fatalf("expected 1 LatestNativeGoal read for /goal clear, got %d", j.reads.Load())
		}
	})

	t.Run("codex normal message pauses paused or cold active goal", func(t *testing.T) {
		for _, status := range []string{"paused", "active"} {
			api, j := newAPI(makeNativeGoalJournalEvent("codex-cli", &llmtypes.NativeGoal{Objective: "ship", Status: status}, "user_stop"))
			req := QueryRequest{Query: "change of plans", AgentMode: "multi-agent"}
			rec := httptest.NewRecorder()
			outReq, handled := api.prepareNativeGoalQuery(rec, ownerReq(), &req, "chat-1", "codex-cli", true, true)
			if handled {
				t.Fatalf("status=%s: normal message must proceed to turn", status)
			}
			if j.reads.Load() != 1 {
				t.Fatalf("status=%s: expected 1 LatestNativeGoal read, got %d", status, j.reads.Load())
			}
			pause, ok := llmtypes.NativeGoalTurnPauseForSession(outReq.Context(), "chat-1")
			if !ok || pause.Reason != "person_message" {
				t.Fatalf("status=%s: got pause=(%v,%+v), want reason=person_message", status, ok, pause)
			}
		}
	})

	t.Run("codex auto-notification keeps stopped pause reason", func(t *testing.T) {
		api, _ := newAPI(makeNativeGoalJournalEvent("codex-cli", &llmtypes.NativeGoal{Objective: "ship", Status: "paused"}, "user_stop"))
		req := QueryRequest{Query: "schedule wake", AgentMode: "multi-agent", IsAutoNotification: true}
		rec := httptest.NewRecorder()
		outReq, handled := api.prepareNativeGoalQuery(rec, ownerReq(), &req, "chat-1", "codex-cli", true, true)
		if handled {
			t.Fatal("auto notification must proceed to turn")
		}
		pause, ok := llmtypes.NativeGoalTurnPauseForSession(outReq.Context(), "chat-1")
		if !ok || pause.Reason != "user_stop" {
			t.Fatalf("got pause=(%v,%+v), want reason=user_stop", ok, pause)
		}
	})

	t.Run("codex restart and quota continuations still resume", func(t *testing.T) {
		cases := []struct {
			status      string
			triggeredBy string
			wantPause   string
		}{
			{status: "active", triggeredBy: "restart_continue", wantPause: "app_restarted"},
			{status: "usage_limited", triggeredBy: usageLimitContinueTrigger, wantPause: ""},
		}
		for _, tc := range cases {
			api, _ := newAPI(makeNativeGoalJournalEvent("codex-cli", &llmtypes.NativeGoal{Objective: "finish", Status: tc.status}, "native_update"))
			req := QueryRequest{Query: "continue", AgentMode: "multi-agent", IsAutoNotification: true, TriggeredBy: tc.triggeredBy}
			rec := httptest.NewRecorder()
			outReq, handled := api.prepareNativeGoalQuery(rec, ownerReq(), &req, "chat-1", "codex-cli", true, true)
			if handled {
				t.Fatalf("%s: continuation should attach command and proceed", tc.triggeredBy)
			}
			cmd, ok := llmtypes.NativeGoalCommandForSession(outReq.Context(), "chat-1")
			if !ok || cmd.Action != "resume" || cmd.Objective != "finish" {
				t.Fatalf("%s: got cmd=(%v,%+v), want resume finish", tc.triggeredBy, ok, cmd)
			}
			pause, hasPause := llmtypes.NativeGoalTurnPauseForSession(outReq.Context(), "chat-1")
			if tc.wantPause != "" && (!hasPause || pause.Reason != tc.wantPause) {
				t.Fatalf("%s: got pause=(%v,%+v), want %s", tc.triggeredBy, hasPause, pause, tc.wantPause)
			}
		}
	})

	t.Run("cursor normal message after stop still attaches goal_stopped pause", func(t *testing.T) {
		api, j := newAPI(makeNativeGoalJournalEvent(cursorGoalProvider, nil, "person_clear"))
		req := QueryRequest{Query: "do something else", AgentMode: "multi-agent"}
		rec := httptest.NewRecorder()
		outReq, handled := api.prepareNativeGoalQuery(rec, ownerReq(), &req, "chat-1", cursorGoalProvider, true, true)
		if handled {
			t.Fatal("cursor normal message should proceed")
		}
		if j.reads.Load() != 1 {
			t.Fatalf("cursor normal message read LatestNativeGoal %d times, want 1", j.reads.Load())
		}
		pause, ok := llmtypes.NativeGoalTurnPauseForSession(outReq.Context(), "chat-1")
		if !ok || pause.Reason != "goal_stopped" {
			t.Fatalf("got pause=(%v,%+v), want goal_stopped", ok, pause)
		}
	})
}
