package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gorilla/mux"
	events "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/chathistory"
	mcpagent "github.com/manishiitg/mcpagent/agent"
	"github.com/manishiitg/mcpagent/llm"
)

// Drive the durable document and its owner-facing HTTP actions. Claiming a
// steer and claiming a new turn share the same lock, so only one can own it.
func TestChatDeliveryModeDurableQueueActions(t *testing.T) {
	api := newConversationTurnQueueTestAPI(map[string]string{})
	ctx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "owner"})
	enqueue := func(id, text string) queuedConversationTurn {
		t.Helper()
		keyed := context.WithValue(ctx, chatSubmissionContextKey{}, chatSubmissionContext{ComposerInput: true, ID: id})
		turn, _, err := api.enqueueConversationTurn(keyed, "owner", "chat", QueryRequest{Query: text, AgentMode: "multi-agent", DeliveryMode: "queue"})
		if err != nil {
			t.Fatal(err)
		}
		return turn
	}
	first := enqueue("first-client", "first")
	second := enqueue("second-client", "second")
	// No background worker is involved in owner actions in this harness.
	api.conversationTurnQueueOwners = map[string]map[string]bool{}
	request := func(method, id, user string, handler http.HandlerFunc) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "/api/sessions/chat/queued-messages", nil)
		r = r.WithContext(context.WithValue(ctx, UserContextKey, &UserClaims{UserID: user}))
		r = mux.SetURLVars(r, map[string]string{"session_id": "chat", "message_id": id})
		w := httptest.NewRecorder()
		handler(w, r)
		return w
	}
	listed := request(http.MethodGet, "", "owner", api.handleQueuedConversationMessages)
	var response struct {
		Messages []PendingQueuedMessage `json:"messages"`
	}
	if err := json.Unmarshal(listed.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Messages) != 2 || response.Messages[0].MessageID != first.ID || response.Messages[1].Content != "second" {
		t.Fatalf("queue = %+v", response)
	}
	if waiting := request(http.MethodPost, second.ID, "owner", api.handleSteerQueuedConversationMessage); waiting.Code != http.StatusConflict || waiting.Header().Get("X-Queued-Steer-Unavailable") != "true" {
		t.Fatalf("an unavailable steer must tell the browser to refresh its queue: %d %s", waiting.Code, waiting.Body.String())
	}
	if rejected := request(http.MethodDelete, first.ID, "other-owner", api.handleRemoveQueuedConversationMessage); rejected.Code != http.StatusNotFound {
		t.Fatalf("cross-owner removal returned %d", rejected.Code)
	}
	if removed := request(http.MethodDelete, first.ID, "owner", api.handleRemoveQueuedConversationMessage); removed.Code != http.StatusAccepted {
		t.Fatalf("remove: %d %s", removed.Code, removed.Body.String())
	}
	if got := api.mustReadTurnQueueForTest(t, "owner"); len(got) != 1 || got[0].ID != second.ID {
		t.Fatalf("after removal = %+v", got)
	}
	api.runningAgents = map[string]*mcpagent.Agent{"chat": testCodingAgent(llm.ProviderClaudeCode, "claude-sonnet-4-6")}
	api.agentCancelFuncs = map[string]context.CancelFunc{"chat": func() {}}
	api.internalSteerTransportReady = func(_, _ string) bool { return true }
	steered, status, err := api.changeQueuedConversationMessage(ctx, "owner", "chat", second.ID, true)
	if err != nil || status != http.StatusOK || !steered.Steering {
		t.Fatalf("steer reservation: %+v %d %v", steered, status, err)
	}
	if _, ok := api.claimNextConversationTurn(ctx, "owner", "chat"); ok {
		t.Fatal("normal worker also claimed a steered message")
	}
	if _, status, err := api.changeQueuedConversationMessage(ctx, "owner", "chat", second.ID, true); err != nil || status != http.StatusAccepted {
		t.Fatalf("retry must adopt the same steer: %d %v", status, err)
	}
	if _, status, _ := api.changeQueuedConversationMessage(ctx, "owner", "chat", second.ID, false); status != http.StatusConflict {
		t.Fatalf("removing a dispatching message returned %d", status)
	}
	// PLAT-872: a failed steer must retain older accepted-but-unsent inputs.
	api.restoreQueuedSteer(steered, "older first", "older second")
	if got := api.mustReadTurnQueueForTest(t, "owner"); len(got) != 1 || got[0].Steering || got[0].Request.Query != "older first\n\nolder second\n\nsecond" {
		t.Fatalf("lost recovered queued inputs: %+v", got)
	}
	// The durable queue still owns waiting messages after replacement/reload,
	// and an explicit Queue next does not silently expire during a long task.
	old := queuedConversationTurn{ID: "long-task", UserID: "owner", SessionID: "chat", SubmissionID: "waiting-client", Request: QueryRequest{DeliveryMode: "queue", Query: "wait"}, CreatedAt: time.Now().Add(-time.Hour)}
	if got := dropStaleWaitingTurns([]queuedConversationTurn{old}, time.Now()); len(got) != 1 {
		t.Fatal("explicit queued turn expired")
	}
}

// A changed workflow policy used to close the running CLI before the final
// queued-steer check. Exercise the real query boundary, without starting a model.
func TestQueuedSteerPolicyMismatchDoesNotCancelCurrentTurn(t *testing.T) {
	const sid = "queued-steer-policy"
	f, _ := newExternalCrewCommandFixture(t)
	api := f.api
	store, err := chathistory.NewFilesystemStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	api.chatStore = store
	canceled := false
	api.runningAgents = map[string]*mcpagent.Agent{sid: testCodingAgent(llm.ProviderClaudeCode, "claude-sonnet-4-6")}
	api.agentCancelFuncs = map[string]context.CancelFunc{sid: func() { canceled = true }}
	api.activeSessions = map[string]*ActiveSessionInfo{sid: {UserID: "owner", WorkspacePath: externalCommandCrewRoot}}
	api.internalSteerTransportReady = func(_, _ string) bool { return true }
	api.lastChatPolicyBySession = map[string]string{sid: "previous-policy"}
	req := QueryRequest{Query: "Use the connected app", AgentMode: "multi-agent", AgentProfileID: crewProfileID, AgentProfileConversationKey: "team", SelectedFolder: externalCommandCrewRoot, AgentProfileContext: agentprofiles.PromptContext{ProjectTitle: "Fixture Crew"}, Provider: "claude-code", ModelID: "claude-sonnet-4-6", DeliveryMode: "steer"}
	r := sharedSecretsRequest(http.MethodPost, "/api/query", "owner", req)
	r.Header.Set("X-Session-ID", sid)
	ctx := context.WithValue(r.Context(), queuedMessageSteerKey{}, true)
	ctx = context.WithValue(ctx, chatSubmissionContextKey{}, chatSubmissionContext{ComposerInput: true, ID: "queued-input", Owner: "owner", Session: sid, Message: req.Query})
	w := httptest.NewRecorder()
	api.handleQuery(w, r.WithContext(ctx))
	if w.Code != http.StatusConflict || w.Header().Get("X-Queued-Steer-Unavailable") != "true" || canceled {
		t.Fatalf("queued steer must defer without cancelling: status=%d canceled=%t body=%s", w.Code, canceled, w.Body.String())
	}
	// Eligibility is not an authorization grant: the real query refusal above
	// proves the workflow-policy guard still blocks delivery without canceling.
}

func TestChatDeliveryQueueReasonAndSteerEligibility(t *testing.T) {
	api := newConversationTurnQueueTestAPI(map[string]string{})
	ctx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "owner"})
	ctx = context.WithValue(ctx, chatSubmissionContextKey{}, chatSubmissionContext{ComposerInput: true, ID: "queue-state-client"})
	turn, _, err := api.enqueueConversationTurn(ctx, "owner", "chat", QueryRequest{Query: "follow up", AgentMode: "multi-agent", DeliveryMode: "queue"})
	if err != nil {
		t.Fatal(err)
	}
	api.conversationTurnQueueOwners = map[string]map[string]bool{}
	release := api.lockSessionInputLane("chat")
	defer release()
	ready := false
	api.internalSteerTransportReady = func(_, _ string) bool { return ready }
	check := func(reason string, canSteer bool) {
		t.Helper()
		messages := api.pendingQueuedMessages(ctx, "owner", "chat")
		if len(messages) != 1 || string(messages[0].QueueReason) != reason || messages[0].CanSteer != canSteer {
			t.Fatalf("queue = %+v, want %s / %t", messages, reason, canSteer)
		}
		if !canSteer {
			if _, status, _ := api.changeQueuedConversationMessage(ctx, "owner", "chat", turn.ID, true); status != http.StatusConflict {
				t.Fatalf("unavailable steer = %d", status)
			}
			got := api.mustReadTurnQueueForTest(t, "owner")
			if len(got) != 1 || got[0].StartedAt != nil || got[0].Steering || got[0].DeliveryError != "" {
				t.Fatalf("rejected steer changed queue: %+v", got)
			}
		}
	}
	check("running", false) // PLAT-746: an occupied lane alone cannot mean startup.
	api.eventStore = events.NewEventStore(100)
	defer api.eventStore.Stop()
	api.eventStore.EnableTurnPhase()
	api.eventStore.AddEvent("chat", events.Event{Type: "user_message"})
	check("starting", false) // confirmed startup phase
	api.eventStore.AddEvent("chat", events.Event{Type: "conversation_end"})
	check("running", false) // completed output can still be releasing its lane
	// The queue names the running watcher, not the queued person message or a
	// newer execution from another chat (PLAT-746-313).
	api.trackConversationTurnStart("watcher-source", "chat", QueryRequest{TriggeredBy: "agent_message", TriggeredByLabel: "From Watcher: PR review", Query: "private watcher prompt"})
	api.trackConversationTurnStart("other-chat-source", "other-chat", QueryRequest{TriggeredBy: "cron", TriggeredByLabel: "Schedule: private other chat"})
	messages := api.pendingQueuedMessages(ctx, "owner", "chat")
	if len(messages) != 1 || messages[0].QueueDetail != "Waiting for Watcher: PR review" {
		t.Fatalf("active source detail = %+v", messages)
	}
	api.trackedWorkflowExecutionsMux.Lock()
	api.trackedWorkflowExecutions["watcher-source"].Status = trackedExecutionStatusCompleted
	api.trackedWorkflowExecutionsMux.Unlock()
	if detail := api.pendingQueuedMessages(ctx, "owner", "chat")[0].QueueDetail; detail != "" {
		t.Fatalf("completed source still shown: %q", detail)
	}

	api.runningAgents = map[string]*mcpagent.Agent{"chat": testCodingAgent(llm.ProviderClaudeCode, "claude-sonnet-4-6")}
	api.agentCancelFuncs = map[string]context.CancelFunc{"chat": func() {}}
	check("running", false) // a missing transport can also mean finishing
	ready = true
	check("running", true)
	if reason, allowed := api.queuedMessageDeliveryState("chat", QueryRequest{Provider: "codex-cli"}); reason != "refreshing" || allowed {
		t.Fatalf("changed provider = %s / %t", reason, allowed)
	}
	if reason, allowed := api.queuedMessageDeliveryState("chat", QueryRequest{DisableLiveInputDelivery: true}); reason != "running" || allowed {
		t.Fatalf("next-turn-only request = %s / %t", reason, allowed)
	}
	api.setConversationTurnRuntimeChange("chat", true)
	check("refreshing", true) // pending setup does not block the current turn
	api.setConversationTurnRuntimeChange("chat", false)
	steered, status, err := api.changeQueuedConversationMessage(ctx, "owner", "chat", turn.ID, true)
	if err != nil || status != http.StatusOK {
		t.Fatalf("claim: %d %v", status, err)
	}
	ready = false // became unavailable after claim; do not dispatch or duplicate
	api.deliverQueuedMessageAsSteer(steered)
	check("running", false)
	release()
	delete(api.agentCancelFuncs, "chat")
	check("waiting", false)
}

func TestChatDeliverySteerCannotFallBackToANewTurn(t *testing.T) {
	api := newConversationTurnQueueTestAPI(map[string]string{})
	ctx := context.WithValue(context.Background(), queuedMessageSteerKey{}, true)
	r := httptest.NewRequest(http.MethodPost, "/api/query", nil).WithContext(ctx)
	w := httptest.NewRecorder()
	if !api.queueConversationTurnResponse(w, r, "owner", "chat", QueryRequest{Query: "keep queued"}) || w.Code != http.StatusConflict || w.Header().Get("X-Queued-Steer-Unavailable") != "true" {
		t.Fatalf("unexpected fallback: %d %s", w.Code, w.Body.String())
	}
	if got := api.mustReadTurnQueueForTest(t, "owner"); len(got) != 0 {
		t.Fatalf("duplicate inserted: %+v", got)
	}
	w = httptest.NewRecorder()
	if !api.tryDeliverQueryAsLiveInput(w, r, "chat", "keep queued", "query", nil) || w.Code != http.StatusConflict || w.Header().Get("X-Queued-Steer-Unavailable") != "true" {
		t.Fatalf("unavailable live delivery was not refused: %d %s", w.Code, w.Body.String())
	}
}

func TestChatDeliveryQueueKeepsOwnerAndTokenBoundaries(t *testing.T) {
	api := newConversationTurnQueueTestAPI(map[string]string{})
	ctx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "owner"})
	ctx = context.WithValue(ctx, chatSubmissionContextKey{}, chatSubmissionContext{ComposerInput: true, ID: "queue-owner-client"})
	turn, _, err := api.enqueueConversationTurn(ctx, "owner", "chat", QueryRequest{Query: "private", AgentMode: "multi-agent"})
	if err != nil {
		t.Fatal(err)
	}
	api.conversationTurnQueueOwners = map[string]map[string]bool{}
	for _, claims := range []*UserClaims{{UserID: "other"}, {UserID: "owner", AccessToken: &accesstokens.Token{ID: "token"}}, {}} {
		for _, handler := range []http.HandlerFunc{api.handleQueuedConversationMessages, api.handleSteerQueuedConversationMessage, api.handleRemoveQueuedConversationMessage} {
			r := httptest.NewRequest(http.MethodPost, "/api/sessions/chat/queued-messages", nil)
			r = r.WithContext(context.WithValue(context.Background(), UserContextKey, claims))
			r = mux.SetURLVars(r, map[string]string{"session_id": "chat", "message_id": turn.ID})
			w := httptest.NewRecorder()
			handler(w, r)
			if w.Code < 400 && (claims.UserID != "other" || w.Body.String() != "{\"messages\":[]}\n") {
				t.Fatalf("unexpected access: %d %s", w.Code, w.Body.String())
			}
		}
	}
	if got := api.mustReadTurnQueueForTest(t, "owner"); len(got) != 1 || got[0].StartedAt != nil {
		t.Fatalf("foreign request changed queue: %+v", got)
	}
}

// PLAT-746-860: a submission ID alone must not grant incoming messages composer actions.
func TestQueueComposerActionsExcludeEveryNonComposerSource(t *testing.T) {
	cases := []struct {
		name     string
		composer bool
		change   func(*QueryRequest, *UserClaims)
		want     bool
	}{
		{"typed chat", true, nil, true},
		{"unknown ingress", false, nil, false},
		{"slack", false, func(r *QueryRequest, c *UserClaims) { r.BotPlatform = "slack" }, false},
		{"whatsapp", false, func(r *QueryRequest, c *UserClaims) { r.BotPlatform = "whatsapp" }, false},
		{"email", false, func(r *QueryRequest, c *UserClaims) { r.TriggeredBy = "email" }, false},
		{"schedule", false, func(r *QueryRequest, c *UserClaims) { r.TriggeredBy = "cron" }, false},
		{"webhook", false, func(r *QueryRequest, c *UserClaims) { r.TriggeredBy = "webhook" }, false},
		{"background", false, func(r *QueryRequest, c *UserClaims) { r.ParentSessionID = "parent" }, false},
		{"notification", false, func(r *QueryRequest, c *UserClaims) { r.IsAutoNotification = true }, false},
		{"spoofed composer bot", true, func(r *QueryRequest, c *UserClaims) { r.BotPlatform = "slack" }, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			api := newConversationTurnQueueTestAPI(map[string]string{})
			claims := &UserClaims{UserID: "owner"}
			req := QueryRequest{Query: "message", AgentMode: "multi-agent", DeliveryMode: "queue"}
			if tc.change != nil {
				tc.change(&req, claims)
			}
			ctx := context.WithValue(context.Background(), UserContextKey, claims)
			ctx = context.WithValue(ctx, chatSubmissionContextKey{}, chatSubmissionContext{ID: "input", ComposerInput: tc.composer})
			turn, _, err := api.enqueueConversationTurn(ctx, "owner", "chat", req)
			if err != nil {
				t.Fatal(err)
			}
			rows := api.pendingQueuedMessages(ctx, "owner", "chat")
			if len(rows) != 1 || rows[0].CanManage != tc.want {
				t.Fatalf("projected actions: %+v", rows)
			}
			_, status, err := api.changeQueuedConversationMessage(ctx, "owner", "chat", turn.ID, false)
			if tc.want {
				if err != nil || status != http.StatusOK {
					t.Fatalf("typed remove: %d %v", status, err)
				}
			} else {
				if status != http.StatusNotFound {
					t.Fatalf("incoming remove: %d", status)
				}
				if _, status, _ = api.changeQueuedConversationMessage(ctx, "owner", "chat", turn.ID, true); status != http.StatusNotFound {
					t.Fatalf("incoming steer: %d", status)
				}
				if _, status, _ = api.retryQueuedConversationMessage(ctx, "owner", "chat", turn.ID); status != http.StatusNotFound {
					t.Fatalf("incoming retry: %d", status)
				}
			}
		})
	}
}

// PLAT-746-860: an inbound caller cannot acquire composer controls by sending its header.
func TestComposerMarkerRequiresWebsitePerson(t *testing.T) {
	for _, tc := range []struct {
		name   string
		claims *UserClaims
		want   bool
	}{
		{"website", &UserClaims{UserID: "owner"}, true},
		{"anonymous", nil, false},
		{"MCP", &UserClaims{UserID: "owner", AccessToken: &accesstokens.Token{ID: "token"}}, false},
		{"Slack route", &UserClaims{UserID: "owner", Provider: "bot_route"}, false},
		{"Slack DM", &UserClaims{UserID: "owner", Provider: slackDMProvider}, false},
		{"WhatsApp", &UserClaims{UserID: "owner", Provider: "bot_owner"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/api/query", nil)
			if tc.claims != nil {
				r = r.WithContext(context.WithValue(r.Context(), UserContextKey, tc.claims))
			}
			if isComposerChatRequest(r) {
				t.Fatal("unmarked request accepted")
			}
			r.Header.Set("X-Chat-Input", "composer")
			if isComposerChatRequest(r) != tc.want {
				t.Fatalf("composer header admission, want %v", tc.want)
			}
		})
	}
}

// GitHub #2845 follow-up: a Not-sent answer or incoming message gets Remove and Send again (never edit or steer), only
// from its own person; a Not-sent row clears itself after a day, and an answer row once the chat took a newer message.
func TestFailedIncomingDismissRequiresOwnPerson(t *testing.T) {
	api := newConversationTurnQueueTestAPI(map[string]string{})
	ctx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "owner"})
	turn := queuedConversationTurn{ID: "incoming", UserID: "owner", SessionID: "chat", DeliveryError: "failed",
		Principal: queuedConversationPrincipal{DeliveredMessageUser: "owner", DeliveredMessageSession: "chat", DeliveredMessage: map[string]interface{}{"source": "agent_message"}}}
	if err := api.writeConversationTurnQueue(ctx, "owner", []queuedConversationTurn{turn}); err != nil {
		t.Fatal(err)
	}
	rows := api.pendingQueuedMessages(ctx, "owner", "chat")
	if len(rows) != 1 || !rows[0].CanDismiss || rows[0].CanManage {
		t.Fatalf("capabilities: %+v", rows)
	}
	if _, status, _ := api.changeQueuedConversationMessage(ctx, "owner", "chat", turn.ID, true); status != http.StatusNotFound {
		t.Fatal("incoming steer allowed")
	}
	bot := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "owner", Provider: "bot_owner"})
	if _, status, _ := api.retryQueuedConversationMessage(bot, "owner", "chat", turn.ID); status != http.StatusNotFound {
		t.Fatal("bot resend allowed")
	}
	if _, status, _ := api.changeQueuedConversationMessage(bot, "owner", "chat", turn.ID, false); status != http.StatusNotFound {
		t.Fatal("bot dismissal allowed")
	}
	if _, status, _ := api.changeQueuedConversationMessage(ctx, "other", "chat", turn.ID, false); status != http.StatusNotFound {
		t.Fatal("other queue allowed")
	}
	if _, status, err := api.changeQueuedConversationMessage(ctx, "owner", "chat", turn.ID, false); err != nil || status != http.StatusOK {
		t.Fatalf("own dismissal: %d %v", status, err)
	}
	turn.DeliveryError = ""
	if dismissibleIncomingTurn(turn) {
		t.Fatal("waiting message is dismissible")
	}

	// Send again re-queues the same row as a waiting turn under a fresh identity.
	turn.DeliveryError = "failed"
	if err := api.writeConversationTurnQueue(ctx, "owner", []queuedConversationTurn{turn}); err != nil {
		t.Fatal(err)
	}
	resent, status, err := api.retryQueuedConversationMessage(ctx, "owner", "chat", turn.ID)
	if err != nil || status != http.StatusOK || resent.ID == turn.ID || resent.DeliveryError != "" {
		t.Fatalf("resend: %d %v %+v", status, err, resent)
	}

	// Age: a Not-sent row of any kind is gone after a day. Answered: a non-typed answer row is gone once a newer
	// user message reached the chat; the person's own typed message and incoming agent messages stay until they age out.
	now := time.Now()
	failedAt := now.Add(-time.Hour)
	answer := queuedConversationTurn{ID: "answer", UserID: "owner", SessionID: "chat", DeliveryError: "failed", DeliveryFailedAt: &failedAt, CreatedAt: now.Add(-2 * time.Hour)}
	if reason := api.expiredFailedQueuedRow(answer, now); reason != "" {
		t.Fatalf("fresh row expired: %s", reason)
	}
	old := answer
	old.CreatedAt = now.Add(-25 * time.Hour)
	if reason := api.expiredFailedQueuedRow(old, now); reason != "age" {
		t.Fatalf("old row: %q", reason)
	}
	api.eventStore = events.NewEventStore(100)
	defer api.eventStore.Stop()
	api.eventStore.AddEvent("chat", events.Event{ID: "later", Type: "user_message", Timestamp: now, SessionID: "chat"})
	if reason := api.expiredFailedQueuedRow(answer, now); reason != "answered" {
		t.Fatalf("answered row: %q", reason)
	}
	typed := answer
	typed.ComposerInput, typed.SubmissionID = true, "typed"
	if reason := api.expiredFailedQueuedRow(typed, now); reason != "" {
		t.Fatalf("typed row cleared by a later message: %s", reason)
	}
}

// A provider cooldown must not trap the person's follow-up behind incoming deliveries.
func TestQuotaWaitingHeadLetsOnlyComposerMessagesPass(t *testing.T) {
	now := time.Now()
	reset := now.Add(time.Hour)
	waiting := queuedConversationTurn{ID: "waiting", UserID: "owner", SessionID: "chat", RetryAt: &reset}
	incoming := queuedConversationTurn{ID: "incoming", UserID: "owner", SessionID: "chat"}
	person := queuedConversationTurn{ID: "person", UserID: "owner", SessionID: "chat", ComposerInput: true, SubmissionID: "typed"}
	if head := conversationQueueHead([]queuedConversationTurn{waiting, incoming, person}, "owner", "chat", now); head.ID != "person" {
		t.Fatalf("head=%s", head.ID)
	}
	if head := conversationQueueHead([]queuedConversationTurn{waiting, incoming}, "owner", "chat", now); head.ID != "waiting" {
		t.Fatalf("incoming passed wait: %s", head.ID)
	}
	if head := conversationQueueHead([]queuedConversationTurn{waiting, incoming, person}, "owner", "chat", reset.Add(time.Second)); head.ID != "waiting" {
		t.Fatalf("due retry skipped: %s", head.ID)
	}
}

// PLAT-746-941: a trigger/inbox string is not proof that mail came from the
// owner. Only recorded desktop/network delivery provenance allows live-first.
func TestAgentMessageLiveFirstRequiresRecordedOwnSender(t *testing.T) {
	base := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "owner"})
	request := QueryRequest{TriggeredBy: "agent_message", AgentMessageInbox: "claimed-inbox"}
	if shouldTryRetainedDeliveryBeforeQueue(base, request, "chat") {
		t.Fatal("request JSON granted own-agent live delivery")
	}
	for _, sender := range []string{"owner", "visitor"} {
		ctx := context.WithValue(base, deliveredAgentMessageKey{}, map[string]interface{}{"sender_user_id": sender})
		if got := shouldTryRetainedDeliveryBeforeQueue(ctx, request, "chat"); got != (sender == "owner") {
			t.Fatalf("sender=%s admitted=%t", sender, got)
		}
	}
	own := context.WithValue(base, desktopAppOwnDeliveryKey{}, true)
	request.AgentMessageFromOtherPerson = true
	if shouldTryRetainedDeliveryBeforeQueue(own, request, "chat") {
		t.Fatal("recorded external caller acquired owner live delivery")
	}
}

// Regression: when live steer hits foreground_tool_busy, the message is queued
// with DisableLiveInputDelivery=true so the 2s watcher never re-steers it into
// the same busy tool, and drains cleanly as the next turn when the running turn
// ends. Even if a queued steer retry hits DeliveryErrorKindQueueRequired, it
// reports X-Queued-Steer-Unavailable so the row is restored instead of marked
// "Delivery unconfirmed".
func TestForegroundToolBusySteerQueuesAndDrainsWithoutUnconfirmed(t *testing.T) {
	api := newConversationTurnQueueTestAPI(map[string]string{})
	api.eventStore = events.NewEventStore(32)
	t.Cleanup(api.eventStore.Stop)

	// Hold the input lane to simulate a running turn with a busy foreground tool.
	release, err := api.acquireSessionInputLane(context.Background(), "chat")
	if err != nil {
		t.Fatal(err)
	}

	busyErr := &mcpagent.CodingAgentDeliveryError{
		Kind:     mcpagent.DeliveryErrorKindQueueRequired,
		Provider: llm.ProviderClaudeCode,
		Reason:   "foreground_tool_busy",
	}
	baseCtx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "owner"})
	baseCtx = context.WithValue(baseCtx, chatSubmissionContextKey{}, chatSubmissionContext{ComposerInput: true, ID: "sub-busy-1"})
	origReq := QueryRequest{Query: "follow up while tool runs", AgentMode: "multi-agent", DeliveryMode: "steer"}
	ctx := context.WithValue(baseCtx, retainedQueueInputKey{}, retainedQueueInput{Request: origReq})
	r := httptest.NewRequest(http.MethodPost, "/api/query", nil).WithContext(ctx)
	w := httptest.NewRecorder()
	if !api.queueDeferredChatImage(w, r, "chat", busyErr) {
		t.Fatal("foreground_tool_busy was not queued")
	}
	if w.Code != http.StatusOK {
		t.Fatalf("queue response = %d %s", w.Code, w.Body.String())
	}

	turns := api.mustReadTurnQueueForTest(t, "owner")
	if len(turns) != 1 {
		t.Fatalf("expected 1 queued turn, got %d", len(turns))
	}
	if !turns[0].Request.DisableLiveInputDelivery {
		t.Fatal("foreground_tool_busy fallback must disable live auto-steer so the 2s watcher waits for turn end")
	}
	if autoSteerablePersonTurn(turns[0]) {
		t.Fatal("foreground_tool_busy queued turn must not be eligible for autoSteerQueuedConversationTurn")
	}
	if turns[0].DeliveryError != "" {
		t.Fatalf("unexpected delivery error on queued fallback: %q", turns[0].DeliveryError)
	}

	// If a queued steer retry still hits DeliveryErrorKindQueueRequired (e.g. manual Steer now on a busy tool),
	// queueDeferredChatImage must signal X-Queued-Steer-Unavailable so deliverQueuedMessageAsSteer restores it
	// rather than marking it "Delivery unconfirmed".
	steerCtx := context.WithValue(baseCtx, queuedMessageSteerKey{}, true)
	steerReq := httptest.NewRequest(http.MethodPost, "/api/query", nil).WithContext(steerCtx)
	steerRec := httptest.NewRecorder()
	if !api.queueDeferredChatImage(steerRec, steerReq, "chat", busyErr) {
		t.Fatal("queued steer foreground_tool_busy was not handled")
	}
	if steerRec.Code != http.StatusConflict || steerRec.Header().Get("X-Queued-Steer-Unavailable") != "true" || steerRec.Header().Get("X-Queued-Steer-Reason") != "foreground_tool_busy" {
		t.Fatalf("queued steer refusal headers/status wrong: code=%d unavailable=%q reason=%q", steerRec.Code, steerRec.Header().Get("X-Queued-Steer-Unavailable"), steerRec.Header().Get("X-Queued-Steer-Reason"))
	}

	// Once the running turn releases the input lane, the queued message drains automatically as the next turn.
	drained := make(chan queuedConversationTurn, 1)
	api.queuedTurnRunner = func(turn queuedConversationTurn) {
		drained <- turn
	}
	release()
	select {
	case claimed := <-drained:
		if claimed.ID != turns[0].ID {
			t.Fatalf("expected queued turn %s to drain after turn end, got %q", turns[0].ID, claimed.ID)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("queued turn %s did not drain after input lane release", turns[0].ID)
	}
}
