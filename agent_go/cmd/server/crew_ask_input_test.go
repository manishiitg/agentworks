package server

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	unifiedevents "github.com/manishiitg/mcpagent/events"
)

func TestCrewAskInputIsPrivateTurnAndConnectionScoped(t *testing.T) {
	api := &StreamingAPI{eventStore: events.NewEventStore(100), sessionBusy: map[string]bool{"chat-session": true}, trackedWorkflowExecutions: map[string]*TrackedWorkflowExecution{
		"query": {ExecutionID: "query", SessionID: "chat-session", Source: trackedExecutionSourceConversationTurn, Status: trackedExecutionStatusRunning, StartedAt: time.Now()},
	}}
	scope := &crewAskInputScope{User: "person", Connection: "family", Workspace: "work:project", Chat: "my-tab", Session: "chat-session", Query: "query"}
	ctx, cancel := context.WithTimeout(context.WithValue(context.Background(), crewAskInputKey{}, scope), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := api.waitForCodingAgentClarification(ctx, scope.Session, "codex-cli", clarificationTestArgs())
		done <- err
	}()
	p := pendingClarificationForTest(t, api, scope.Session)
	caller := func(user, family string) *UserClaims {
		return &UserClaims{UserID: user, AccessToken: &accesstokens.Token{ID: family}}
	}
	req := httptest.NewRequest("POST", "/api/external/v1/call", nil)
	req = req.WithContext(context.WithValue(req.Context(), UserContextKey, caller(scope.User, scope.Connection)))
	if got := api.externalCrewAskPending(req, scope.Workspace, scope.Chat, scope.Session, scope.Query); len(got) != 1 {
		t.Fatal("own question missing", got)
	}
	if len(api.eventStore.GetAllEventsRaw(scope.Session)) != 0 {
		t.Fatal("private Ask broadcast a shared question card")
	}
	answers := []codingAgentQuestionAnswerInput{{ID: "scope", SelectedLabels: []string{"Gmail"}}, {ID: "purpose", SelectedLabels: []string{"Read"}}}
	args := map[string]any{"request_id": p.promptID, "answers": answers}
	for _, tc := range []struct{ user, family, workspace, chat, session, query string }{
		{"colleague", "family", scope.Workspace, scope.Chat, scope.Session, scope.Query},
		{"person", "another-family", scope.Workspace, scope.Chat, scope.Session, scope.Query},
		{"person", "family", "work:other", scope.Chat, scope.Session, scope.Query},
		{"person", "family", scope.Workspace, "owner-tab", scope.Session, scope.Query},
		{"person", "family", scope.Workspace, scope.Chat, "other-session", scope.Query},
		{"person", "family", scope.Workspace, scope.Chat, scope.Session, "old-query"},
	} {
		other := req.WithContext(context.WithValue(req.Context(), UserContextKey, caller(tc.user, tc.family)))
		if got := api.externalCrewAskPending(other, tc.workspace, tc.chat, tc.session, tc.query); len(got) != 0 {
			t.Fatal("foreign question exposed", tc)
		}
		rec := httptest.NewRecorder()
		api.replyCrewAskInput(rec, other, args, tc.workspace, tc.chat, tc.session, tc.query)
		if rec.Code != 409 {
			t.Fatalf("foreign answer accepted: %+v %d %s", tc, rec.Code, rec.Body.String())
		}
	}
	if err := api.submitCodingAgentClarification(scope.Session, "codex-cli", p.promptID, false, answers); err == nil {
		t.Fatal("website family answered external prompt")
	}
	args["request_id"] = "old-question"
	rec := httptest.NewRecorder()
	api.replyCrewAskInput(rec, req, args, scope.Workspace, scope.Chat, scope.Session, scope.Query)
	if rec.Code != 409 {
		t.Fatal("stale question answered")
	}
	args["request_id"] = p.promptID
	api.trackedWorkflowExecutions["query"].Status = trackedExecutionStatusCompleted
	rec = httptest.NewRecorder()
	api.replyCrewAskInput(rec, req, args, scope.Workspace, scope.Chat, scope.Session, scope.Query)
	if rec.Code != 409 {
		t.Fatal("ended turn answered")
	}
	api.trackedWorkflowExecutions["query"].Status = trackedExecutionStatusRunning
	rec = httptest.NewRecorder()
	api.replyCrewAskInput(rec, req, args, scope.Workspace, scope.Chat, scope.Session, scope.Query)
	if rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	api.replyCrewAskInput(rec, req, args, scope.Workspace, scope.Chat, scope.Session, scope.Query)
	if rec.Code != 409 {
		t.Fatal("replay answered twice")
	}
	if len(api.eventStore.GetAllEventsRaw(scope.Session)) != 0 {
		t.Fatal("answer broadcast to shared chat")
	}
	for _, text := range []string{"Enter your password", "Choose an access token"} {
		secret := clarificationTestArgs()
		secret["questions"].([]map[string]interface{})[0]["question"] = text
		if err := validateCrewAskQuestions(secret); err == nil || !strings.Contains(err.Error(), "Vault from chat") {
			t.Fatal("secret form admitted", err)
		}
	}
}

func TestCrewAskInputRefusesApprovalsAndIsolatesMacRelayProvenance(t *testing.T) {
	api := &StreamingAPI{
		eventStore:  events.NewEventStore(100),
		sessionBusy: map[string]bool{"chat-session": true},
		trackedWorkflowExecutions: map[string]*TrackedWorkflowExecution{
			"query": {ExecutionID: "query", SessionID: "chat-session", Source: trackedExecutionSourceConversationTurn, Status: trackedExecutionStatusRunning, StartedAt: time.Now()},
		},
	}
	scope := &crewAskInputScope{User: "default", Connection: "conn-a", Workspace: "work:project", Chat: "my-tab", Session: "chat-session", Query: "query"}

	// 1. waitForCodingAgentClarification immediately refuses command_approval,
	// plan_approval, and server-settled approvals under crewAskInputKey{}.
	for _, tc := range []struct {
		name      string
		kind      string
		onSettled bool
	}{
		{"command_approval", "command_approval", false},
		{"plan_approval", "plan_approval", false},
		{"server_settled", "question", true},
	} {
		t.Run("waiter_"+tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			log.SetOutput(&logs)
			t.Cleanup(func() { log.SetOutput(os.Stderr) })

			ctx := context.WithValue(context.Background(), crewAskInputKey{}, scope)
			if tc.onSettled {
				ctx = withClarificationSettled(ctx, func(bool, []unifiedevents.CodingAgentQuestionAnswer) {})
			}
			args := clarificationTestArgs()
			args["native_request_kind"] = tc.kind
			if _, err := api.waitForCodingAgentClarification(ctx, scope.Session, "codex-cli", args); err == nil {
				t.Fatalf("external Ask admitted %s", tc.name)
			}
			if !strings.Contains(logs.String(), "[APPROVAL] event=refused reason=agent_caller") {
				t.Fatalf("expected [APPROVAL] refused log, got: %s", logs.String())
			}
		})
	}

	// 2. Defense-in-depth: even if an approval prompt were present with matching
	// Ask scope, externalCrewAskPending hides it and replyCrewAskInput refuses 403.
	questions, err := parseCodingAgentClarification(clarificationTestArgs())
	if err != nil {
		t.Fatal(err)
	}
	answers := []codingAgentQuestionAnswerInput{{ID: "scope", SelectedLabels: []string{"Gmail"}}, {ID: "purpose", SelectedLabels: []string{"Read"}}}
	relayedReq := func(conn string, ext bool) *http.Request {
		ctx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "default"})
		ctx = context.WithValue(ctx, crewMacWorkspaceProvenanceKey{}, &crewMacWorkspaceProvenance{Connection: conn, ExternalToken: ext})
		return httptest.NewRequest("POST", "/api/external/v1/call", nil).WithContext(ctx)
	}
	for _, tc := range []struct {
		name      string
		kind      string
		onSettled bool
	}{
		{"command_approval", "command_approval", false},
		{"plan_approval", "plan_approval", false},
		{"server_settled", "question", true},
	} {
		t.Run("reply_input_"+tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			log.SetOutput(&logs)
			t.Cleanup(func() { log.SetOutput(os.Stderr) })

			settledCalled := false
			p := &pendingCodingAgentClarification{
				sessionID: scope.Session, provider: "codex-cli", promptID: "clarification:" + tc.name,
				questions: questions, answers: make(chan []unifiedevents.CodingAgentQuestionAnswer, 1),
				ctx: context.Background(), ask: scope, askedTurn: api.clarificationTurnToken(scope.Session),
				requestKind: tc.kind,
			}
			if tc.onSettled {
				p.onSettled = func(bool, []unifiedevents.CodingAgentQuestionAnswer) { settledCalled = true }
			}
			api.codingAgentClarificationsMu.Lock()
			if api.codingAgentClarifications == nil {
				api.codingAgentClarifications = map[string]*pendingCodingAgentClarification{}
			}
			api.codingAgentClarifications[scope.Session] = p
			api.codingAgentClarificationsMu.Unlock()
			t.Cleanup(func() {
				api.codingAgentClarificationsMu.Lock()
				delete(api.codingAgentClarifications, scope.Session)
				api.codingAgentClarificationsMu.Unlock()
			})

			req := relayedReq("conn-a", false)
			if got := api.externalCrewAskPending(req, scope.Workspace, scope.Chat, scope.Session, scope.Query); len(got) != 0 {
				t.Fatalf("externalCrewAskPending exposed %s: %+v", tc.name, got)
			}
			rec := httptest.NewRecorder()
			api.replyCrewAskInput(rec, req, map[string]any{"request_id": p.promptID, "answers": answers}, scope.Workspace, scope.Chat, scope.Session, scope.Query)
			if rec.Code != 403 || !strings.Contains(rec.Body.String(), "approval_owner_only") {
				t.Fatalf("expected 403 approval_owner_only, got %d %s", rec.Code, rec.Body.String())
			}
			if settledCalled {
				t.Fatalf("onSettled executed for refused %s", tc.name)
			}
			if !strings.Contains(logs.String(), "[APPROVAL] event=refused reason=agent_caller") {
				t.Fatalf("expected [APPROVAL] refused log, got: %s", logs.String())
			}
		})
	}

	// 3. Mac relay provenance isolates separate external connections on local claims.
	p := &pendingCodingAgentClarification{
		sessionID: scope.Session, provider: "codex-cli", promptID: "clarification:ordinary",
		questions: questions, answers: make(chan []unifiedevents.CodingAgentQuestionAnswer, 1),
		ctx: context.Background(), ask: scope, askedTurn: api.clarificationTurnToken(scope.Session),
		requestKind: "question",
	}
	api.codingAgentClarificationsMu.Lock()
	api.codingAgentClarifications[scope.Session] = p
	api.codingAgentClarificationsMu.Unlock()

	if got := api.externalCrewAskPending(relayedReq("conn-b", true), scope.Workspace, scope.Chat, scope.Session, scope.Query); len(got) != 0 {
		t.Fatalf("second Mac-relayed connection read conn-a's Ask input: %+v", got)
	}
	rec := httptest.NewRecorder()
	api.replyCrewAskInput(rec, relayedReq("conn-b", true), map[string]any{"request_id": p.promptID, "answers": answers}, scope.Workspace, scope.Chat, scope.Session, scope.Query)
	if rec.Code != 409 {
		t.Fatalf("second Mac-relayed connection settled conn-a's Ask input: %d %s", rec.Code, rec.Body.String())
	}
	if got := api.externalCrewAskPending(relayedReq("conn-a", false), scope.Workspace, scope.Chat, scope.Session, scope.Query); len(got) != 1 {
		t.Fatalf("owning relayed connection could not read its own Ask input: %+v", got)
	}
	api.codingAgentClarificationsMu.Lock()
	delete(api.codingAgentClarifications, scope.Session)
	api.codingAgentClarificationsMu.Unlock()

	// 4. codingAgentTurnAttendedContext treats relayed external-token turns as non-attended.
	localClaims := &UserClaims{UserID: "default"}
	localCtx := context.WithValue(context.Background(), UserContextKey, localClaims)
	req := &QueryRequest{}
	if !codingAgentTurnAttendedContext(localCtx, req, scope.Session) {
		t.Fatal("plain local turn should be attended")
	}
	extProvCtx := context.WithValue(localCtx, crewMacWorkspaceProvenanceKey{}, &crewMacWorkspaceProvenance{Connection: "conn-a", ExternalToken: true})
	if codingAgentTurnAttendedContext(extProvCtx, req, scope.Session) {
		t.Fatal("Mac-relayed external-token turn must not be attended")
	}
	extScopeCtx := context.WithValue(localCtx, crewAskInputKey{}, &crewAskInputScope{User: "default", Connection: "conn-a", ExternalToken: true})
	if codingAgentTurnAttendedContext(extScopeCtx, req, scope.Session) {
		t.Fatal("queued external-token Ask turn must not be attended")
	}
}
