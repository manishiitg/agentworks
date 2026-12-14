package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// #4604: an Antigravity chat's /goal uses agy's own /goal. AgentWorks answers show, pause and clear itself (agy has
// no pause, resume or goal read) and sends set and Start again (resume, with the stored objective) to agy. The
// chat's Stop records a working goal as stopped.
func TestAgyGoalCommandsAnsweredByAgentWorks(t *testing.T) {
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","can_create":true,"products":["work"]}]}`)
	sid := "agy-goal-commands"
	api, store := newDurableChatAPI(t, sid, "owner")
	store.SetEventPreparer(api.prepareNativeGoalEvent)
	if !nativeGoalSupported("agy-cli") || !nativeGoalSupported("codex-cli") || !nativeGoalSupported("claude-code") || !nativeGoalSupported("muse-cli") || !nativeGoalSupported("cursor-cli") || nativeGoalSupported("pi-cli") {
		t.Fatal("goal programs changed")
	}
	run := func(action string) (bool, string, llmtypes.NativeGoalCommand) {
		t.Helper()
		command := llmtypes.NativeGoalCommand{SessionID: sid, Action: action}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/", nil)
		handled := api.prepareAgyGoalCommand(rec, req, sid, agyGoalProvider, &command, true)
		var body struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return handled, body.Message, command
	}
	latest := func() *llmtypes.NativeGoalUpdate {
		t.Helper()
		update, err := api.latestNativeGoal(context.Background(), sid)
		if err != nil {
			t.Fatal(err)
		}
		return update
	}

	if handled, message, _ := run("show"); !handled || !strings.Contains(message, "No goal is set") {
		t.Fatalf("show with no goal: %t %q", handled, message)
	}
	if handled, message, _ := run("resume"); !handled || !strings.Contains(message, "no goal to start again") {
		t.Fatalf("resume with no goal: %t %q", handled, message)
	}
	if handled, _, _ := run("set"); handled {
		t.Fatal("set did not go to agy")
	}

	working := llmtypes.NativeGoalUpdate{Provider: "agy-cli", NativeSessionID: "agy_sess", Goal: &llmtypes.NativeGoal{Objective: "make the tests pass", Status: "active"}}
	if err := api.projectNativeGoal(sid, working, "intent_set"); err != nil {
		t.Fatal(err)
	}
	if handled, message, _ := run("pause"); !handled || !strings.Contains(message, "can't pause") {
		t.Fatalf("pause with no running turn: %t %q", handled, message)
	}
	api.pauseNativeGoalForStop(sid)
	if update := latest(); update == nil || update.Goal == nil || update.Goal.Status != "paused" || update.Reason != "person_stop" {
		t.Fatalf("after Stop = %+v", update)
	}
	if handled, message, _ := run("show"); !handled || !strings.Contains(message, "stopped") || !strings.Contains(message, "make the tests pass") {
		t.Fatalf("show: %t %q", handled, message)
	}
	if handled, _, command := run("resume"); handled || command.Objective != "make the tests pass" {
		t.Fatalf("Start again: handled=%t objective=%q", handled, command.Objective)
	}

	done := working
	done.Goal = &llmtypes.NativeGoal{Objective: "make the tests pass", Status: "complete"}
	if err := api.projectNativeGoal(sid, done, "intent_set"); err != nil {
		t.Fatal(err)
	}
	if handled, message, _ := run("resume"); !handled || !strings.Contains(message, "already done") {
		t.Fatalf("resume a done goal: %t %q", handled, message)
	}
	if handled, message, _ := run("clear"); !handled || message != "Goal cleared." {
		t.Fatalf("clear: %t %q", handled, message)
	}
	if update := latest(); update == nil || update.Goal != nil {
		t.Fatalf("after clear = %+v", update)
	}
}

// #4626: a Claude Code chat's goal is kept here the same way: Stop records it stopped, and pause is answered.
func TestClaudeGoalCommandsAnsweredByAgentWorks(t *testing.T) {
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","can_create":true,"products":["work"]}]}`)
	sid := "claude-goal-commands"
	api, store := newDurableChatAPI(t, sid, "owner")
	store.SetEventPreparer(api.prepareNativeGoalEvent)
	run := func(action string) (bool, string, llmtypes.NativeGoalCommand) {
		t.Helper()
		command := llmtypes.NativeGoalCommand{SessionID: sid, Action: action}
		rec := httptest.NewRecorder()
		handled := api.prepareAgyGoalCommand(rec, httptest.NewRequest(http.MethodPost, "/", nil), sid, claudeGoalProvider, &command, true)
		var body struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return handled, body.Message, command
	}
	working := llmtypes.NativeGoalUpdate{Provider: claudeGoalProvider, NativeSessionID: "claude-native", Goal: &llmtypes.NativeGoal{Objective: "ship the fix", Status: "active"}}
	if err := api.projectNativeGoal(sid, working, "intent_set"); err != nil {
		t.Fatal(err)
	}
	if handled, message, _ := run("pause"); !handled || message != "Claude Code can't pause a goal. Stop ends it; Start again picks it up later." {
		t.Fatalf("pause: %t %q", handled, message)
	}
	api.pauseNativeGoalForStop(sid)
	update, err := api.latestNativeGoal(context.Background(), sid)
	if err != nil || update == nil || update.Goal == nil || update.Goal.Status != "paused" || update.Provider != claudeGoalProvider {
		t.Fatalf("after Stop = %+v %v", update, err)
	}
	if handled, _, command := run("resume"); handled || command.Objective != "ship the fix" {
		t.Fatalf("Start again: handled=%t objective=%q", handled, command.Objective)
	}
}

// #4623: a Cursor chat's goal runs like agy's: AgentWorks answers show, pause and clear, sends set and Start again
// as a goal turn, and Stop records the goal as stopped. The next ordinary message after a Stop or Clear asks
// Cursor to end its own still-active goal first (a goal pause on that turn); a goal that is done asks nothing.
func TestCursorGoalStopAndClearEndCursorsGoalOnTheNextMessage(t *testing.T) {
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","can_create":true,"products":["work"]}]}`)
	sid := "cursor-goal-commands"
	api, store := newDurableChatAPI(t, sid, "owner")
	store.SetEventPreparer(api.prepareNativeGoalEvent)
	if !nativeGoalSupported("cursor-cli") || !nativeGoalProgramCapabilities()["cursor-cli"] {
		t.Fatal("Cursor chats do not offer goals")
	}
	command := func(action string) (bool, string, llmtypes.NativeGoalCommand) {
		t.Helper()
		command := llmtypes.NativeGoalCommand{SessionID: sid, Action: action}
		rec := httptest.NewRecorder()
		handled := api.prepareAgyGoalCommand(rec, httptest.NewRequest(http.MethodPost, "/", nil), sid, "cursor-cli", &command, true)
		var body struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return handled, body.Message, command
	}
	nextMessageEndsGoal := func() bool {
		t.Helper()
		r := sharedSecretsRequest(http.MethodPost, "/api/query", "owner", nil)
		req := QueryRequest{Query: "what changed?", AgentMode: "multi-agent"}
		r, handled := api.prepareNativeGoalQuery(httptest.NewRecorder(), r, &req, sid, "cursor-cli", true, true)
		if handled {
			t.Fatal("an ordinary message was answered as a goal command")
		}
		_, pause := llmtypes.NativeGoalTurnPauseForSession(r.Context(), sid)
		return pause
	}
	if nextMessageEndsGoal() {
		t.Fatal("a chat that never had a goal asked Cursor to end one")
	}
	if handled, _, _ := command("set"); handled {
		t.Fatal("set did not go to Cursor")
	}
	working := llmtypes.NativeGoalUpdate{Provider: "cursor-cli", NativeSessionID: "agent-1", Goal: &llmtypes.NativeGoal{Objective: "make the tests pass", Status: "active"}}
	if err := api.projectNativeGoal(sid, working, "intent_set"); err != nil {
		t.Fatal(err)
	}
	if handled, message, _ := command("pause"); !handled || !strings.Contains(message, "Cursor can't pause") {
		t.Fatalf("pause with no running turn: %t %q", handled, message)
	}
	api.pauseNativeGoalForStop(sid)
	if update, _ := api.latestNativeGoal(context.Background(), sid); update == nil || update.Goal == nil || update.Goal.Status != "paused" {
		t.Fatalf("after Stop = %+v", update)
	}
	if !nextMessageEndsGoal() {
		t.Fatal("the message after Stop did not ask Cursor to end its goal")
	}
	if handled, _, start := command("resume"); handled || start.Objective != "make the tests pass" {
		t.Fatalf("Start again: handled=%t objective=%q", handled, start.Objective)
	}
	// Start again's turn records its intent first (releasing the Stop guard), then Cursor's own state.
	if err := api.projectNativeGoal(sid, working, "intent_resume"); err != nil {
		t.Fatal(err)
	}
	done := working
	done.Goal = &llmtypes.NativeGoal{Objective: "make the tests pass", Status: "complete"}
	if err := api.projectNativeGoal(sid, done, "native_turn_finished"); err != nil {
		t.Fatal(err)
	}
	if update, _ := api.latestNativeGoal(context.Background(), sid); update == nil || update.Goal == nil || update.Goal.Status != "complete" {
		t.Fatalf("after Start again finished = %+v", update)
	}
	if nextMessageEndsGoal() {
		t.Fatal("a done goal asked Cursor to end it")
	}
	if handled, message, _ := command("clear"); !handled || message != "Goal cleared." {
		t.Fatalf("clear: %t %q", handled, message)
	}
	if !nextMessageEndsGoal() {
		t.Fatal("the message after Clear did not ask Cursor to end its goal")
	}
}

// Regression: clearing a paused/stopped goal left over from another AI program (for example Codex -> Claude Code,
// or Claude Code -> Codex) must remove the saved goal snapshot on the server, protect against late native frames,
// and log event=goal_cleared (or event=goal_clear_refused with reason= when refused).
func TestNativeGoalClearAcrossProgramsAndLogs(t *testing.T) {
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","can_create":true,"products":["work"]}]}`)
	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	clearReq := func(api *StreamingAPI, sid, provider string, builder bool) (*httptest.ResponseRecorder, bool) {
		t.Helper()
		r := sharedSecretsRequest(http.MethodPost, "/api/query", "owner", nil)
		req := QueryRequest{Query: "/goal clear", AgentMode: "multi-agent"}
		rec := httptest.NewRecorder()
		_, handled := api.prepareNativeGoalQuery(rec, r, &req, sid, provider, true, builder)
		return rec, handled
	}

	t.Run("claude-code clears paused codex goal after person_stop and blocks late revival", func(t *testing.T) {
		logBuf.Reset()
		sid := "claude-clears-codex-goal"
		api, store := newDurableChatAPI(t, sid, "owner")
		store.SetEventPreparer(api.prepareNativeGoalEvent)

		codexStopped := llmtypes.NativeGoalUpdate{
			Provider:        "codex-cli",
			NativeSessionID: "codex-thread-1",
			Goal:            &llmtypes.NativeGoal{Objective: "finish migration", Status: "paused"},
		}
		if err := api.projectNativeGoal(sid, codexStopped, "person_stop"); err != nil {
			t.Fatal(err)
		}

		// Non-builder refusal logs event=goal_clear_refused reason=goal_owner_required.
		denied, handled := clearReq(api, sid, claudeGoalProvider, false)
		if !handled || denied.Code != http.StatusForbidden {
			t.Fatalf("non-builder clear = handled:%t code:%d", handled, denied.Code)
		}
		if !strings.Contains(logBuf.String(), "event=goal_clear_refused reason=goal_owner_required") {
			t.Fatalf("missing refusal log: %s", logBuf.String())
		}

		// Builder clear removes the saved Codex goal snapshot without launching a Claude turn.
		logBuf.Reset()
		rec, handled := clearReq(api, sid, claudeGoalProvider, true)
		if !handled || rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Goal cleared.") {
			t.Fatalf("cross-program clear failed: handled=%t code=%d body=%s", handled, rec.Code, rec.Body.String())
		}
		if !strings.Contains(logBuf.String(), "provider=claude-code goal_provider=codex-cli event=goal_cleared reason=person_clear_other_program") {
			t.Fatalf("missing goal_cleared log: %s", logBuf.String())
		}
		state, err := api.latestNativeGoal(context.Background(), sid)
		if err != nil || state == nil || state.Goal != nil || state.Reason != "person_clear_other_program" {
			t.Fatalf("saved goal not cleared: %+v err=%v", state, err)
		}

		// Late native update cannot revive a goal cleared via person_clear_other_program.
		if err := api.projectNativeGoal(sid, codexStopped, "native_update"); err != nil {
			t.Fatal(err)
		}
		stateAfterLate, err := api.latestNativeGoal(context.Background(), sid)
		if err != nil || stateAfterLate == nil || stateAfterLate.Goal != nil {
			t.Fatalf("late frame resurrected cleared cross-program goal: %+v err=%v", stateAfterLate, err)
		}

		// Second clear reports no_goal and logs event=goal_clear_refused reason=no_goal.
		logBuf.Reset()
		again, handled := clearReq(api, sid, claudeGoalProvider, true)
		if !handled || again.Code != http.StatusOK || !strings.Contains(again.Body.String(), "There is no goal to clear.") {
			t.Fatalf("second clear = handled:%t code:%d body=%s", handled, again.Code, again.Body.String())
		}
		if !strings.Contains(logBuf.String(), "provider=claude-code event=goal_clear_refused reason=no_goal") {
			t.Fatalf("missing no_goal refusal log: %s", logBuf.String())
		}
	})

	t.Run("codex-cli clears paused claude-code goal on the server without running a turn", func(t *testing.T) {
		logBuf.Reset()
		sid := "codex-clears-claude-goal"
		api, store := newDurableChatAPI(t, sid, "owner")
		store.SetEventPreparer(api.prepareNativeGoalEvent)

		claudeStopped := llmtypes.NativeGoalUpdate{
			Provider:        claudeGoalProvider,
			NativeSessionID: "claude-native-1",
			Goal:            &llmtypes.NativeGoal{Objective: "ship fix", Status: "paused"},
		}
		if err := api.projectNativeGoal(sid, claudeStopped, "person_stop"); err != nil {
			t.Fatal(err)
		}

		rec, handled := clearReq(api, sid, "codex-cli", true)
		if !handled || rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Goal cleared.") {
			t.Fatalf("codex cross-program clear failed: handled=%t code=%d body=%s", handled, rec.Code, rec.Body.String())
		}
		if !strings.Contains(logBuf.String(), "provider=codex-cli goal_provider=claude-code event=goal_cleared reason=person_clear_other_program") {
			t.Fatalf("missing goal_cleared log: %s", logBuf.String())
		}
		state, err := api.latestNativeGoal(context.Background(), sid)
		if err != nil || state == nil || state.Goal != nil {
			t.Fatalf("saved claude goal not cleared from codex: %+v err=%v", state, err)
		}
	})
}
