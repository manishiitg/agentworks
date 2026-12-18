package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestExternalBridgeRefusalReasonLogs(t *testing.T) {
	env := newTriggerLinkEnv(t)
	env.api.agentProfiles = env.svc.registry
	const testOrigin = "http://127.0.0.1:18080"
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AUTH_SECRET", "bridge-refusal-log-test-secret")
	t.Setenv("PUBLIC_URL", testOrigin)

	store, err := openMCPOAuthStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	device, verification, err := store.CreateCLIDevice(context.Background(), "crews:run", "workflows:read", "runs:execute")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.DecideCLIDevice(context.Background(), verification, &UserClaims{UserID: "owner", Username: "owner"}, true); err != nil {
		t.Fatal(err)
	}
	grant, _, _, err := store.PollCLIDevice(context.Background(), device, testOrigin+"/api/external/v1")
	if err != nil {
		t.Fatal(err)
	}
	connID := mcpOAuthTokenForGrant(grant).ID

	// Seed named agent + conversations covering [AGENT_REPLY] refusal reasons.
	now := time.Now().UTC()
	agentMessageMu.Lock()
	msgStore, err := readAgentMessageStore(context.Background())
	if err != nil {
		agentMessageMu.Unlock()
		t.Fatal(err)
	}
	msgStore.Agents = append(msgStore.Agents, namedMessageAgent{
		ID:          "agent-refusal-test",
		UserID:      "owner",
		Name:        "refusal-test",
		Connections: []string{connID},
		CreatedAt:   now,
	})
	msgStore.Conversations = append(msgStore.Conversations,
		agentConversation{
			ID: "inbox-non-bridge",
			Endpoints: [2]agentMessageEndpoint{
				{Kind: triggerCallerCrew, UserID: "owner", ID: "crew-a"},
				{Kind: triggerCallerCrew, UserID: "owner", ID: "crew-b"},
			},
		},
		agentConversation{
			ID: "inbox-other-caller",
			Endpoints: [2]agentMessageEndpoint{
				{Kind: triggerCallerUser, UserID: "owner", External: true, NamedAgentID: "agent-other"},
				{Kind: triggerCallerCrew, UserID: "owner", ID: "crew-a", NamedAgentID: "agent-peer"},
			},
		},
	)
	msgStore.Expired = append(msgStore.Expired, expiredAgentConversation{
		ID:        "inbox-expired-old",
		ExpiredAt: now.Add(-agentConversationIdleKeep - time.Hour),
		Endpoints: [2]agentMessageEndpoint{
			{Kind: triggerCallerUser, UserID: "owner", External: true, NamedAgentID: "agent-refusal-test"},
			{Kind: triggerCallerCrew, UserID: "owner", ID: "crew-a"},
		},
	})
	err = saveAgentMessageStore(context.Background(), msgStore)
	agentMessageMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}

	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	claims := &UserClaims{
		UserID:   "owner",
		Username: "owner",
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        "login-refusal-1",
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	}
	caller := triggerLinkCaller{
		Stamp:        triggerCaller{Type: triggerCallerUser, ID: "owner"},
		NamedAgentID: "agent-refusal-test",
		Label:        "refusal-test",
	}

	// 1. [AGENT_REPLY] bounded reason codes on thread_identity refusals.
	replyCases := []struct {
		inboxID    string
		wantReason string
	}{
		{inboxID: "inbox-missing", wantReason: "reason=inbox_not_found"},
		{inboxID: "inbox-non-bridge", wantReason: "reason=not_bridge_conversation"},
		{inboxID: "inbox-other-caller", wantReason: "reason=caller_mismatch"},
		{inboxID: "inbox-expired-old", wantReason: "reason=inbox_expired"},
	}
	for _, tc := range replyCases {
		logBuf.Reset()
		_, err := env.api.externalMessagePeerForCaller(context.Background(), claims, caller, tc.inboxID, true)
		if err == nil {
			t.Fatalf("inbox=%s: expected refusal error, got nil", tc.inboxID)
		}
		got := logBuf.String()
		if !strings.Contains(got, "[AGENT_REPLY] check=thread_identity status=refused "+tc.wantReason+" inbox="+tc.inboxID+" agent=agent-refusal-test") {
			t.Fatalf("inbox=%s: unexpected log line:\n%s", tc.inboxID, got)
		}
		if strings.Contains(got, "conversation unavailable or access denied") {
			t.Fatalf("inbox=%s: raw error text leaked into log:\n%s", tc.inboxID, got)
		}
	}

	// 2. [AGENT_APP] team send refused bounded reason codes via handleAppAgentRegistration.
	postApp := func(body map[string]any) *httptest.ResponseRecorder {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/external/v1/agents/app", bytes.NewReader(raw))
		req = req.WithContext(context.WithValue(req.Context(), UserContextKey, claims))
		rec := httptest.NewRecorder()
		env.api.handleAppAgentRegistration(rec, req)
		return rec
	}

	rec := postApp(map[string]any{
		"action":          "register",
		"agent_name":      "refusal-app-test",
		"device_id":       "device-refusal-1",
		"conversation_id": "chat-refusal-1",
		"label":           "Refusal Test",
		"purpose":         "Test refusal logs",
		"chat_open":       true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("register status=%d body=%s", rec.Code, rec.Body.String())
	}
	var attachResp struct {
		AttachmentID string `json:"attachment_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &attachResp); err != nil {
		t.Fatal(err)
	}

	// 2a. public_only=true -> visitor_turn
	logBuf.Reset()
	rec = postApp(map[string]any{
		"action":        "send",
		"agent_name":    "refusal-app-test",
		"attachment_id": attachResp.AttachmentID,
		"target":        "person:teammate",
		"message":       "please review",
		"public_only":   true,
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on visitor_turn team send, got %d body=%s", rec.Code, rec.Body.String())
	}
	if got := logBuf.String(); !strings.Contains(got, "[AGENT_APP] team send refused caller=owner agent=refusal-app-test reason=visitor_turn") {
		t.Fatalf("expected visitor_turn reason in [AGENT_APP] log, got:\n%s", got)
	} else if strings.Contains(got, "Another person's request") {
		t.Fatalf("raw error text leaked into [AGENT_APP] log:\n%s", got)
	}

	// 2b. Solo project targeting non-owner teammate -> not_in_team
	logBuf.Reset()
	rec = postApp(map[string]any{
		"action":        "send",
		"agent_name":    "refusal-app-test",
		"attachment_id": attachResp.AttachmentID,
		"target":        "person:teammate",
		"message":       "please review",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on solo non-owner team send, got %d body=%s", rec.Code, rec.Body.String())
	}
	if got := logBuf.String(); !strings.Contains(got, "[AGENT_APP] team send refused caller=owner agent=refusal-app-test reason=not_in_team") {
		t.Fatalf("expected not_in_team reason in [AGENT_APP] log, got:\n%s", got)
	} else if strings.Contains(got, "isn't in a Team") {
		t.Fatalf("raw error text leaked into [AGENT_APP] log:\n%s", got)
	}
}

func TestAgentAppTeamSendRefusalReasonBounded(t *testing.T) {
	cases := []struct {
		name string
		args map[string]any
		err  error
		want string
	}{
		{name: "withdraw", args: map[string]any{"inbox_id": "inbox-1", "status": "done"}, err: errors.New("conversation unavailable"), want: "withdraw_refused"},
		{name: "thread_reply", args: map[string]any{"inbox_id": "inbox-1"}, err: errors.New("answers this from the Team panel"), want: "thread_reply_refused"},
		{name: "visitor_turn", args: map[string]any{"public_only": true}, err: admissionRefused("Another person's request can't ask your teammates."), want: "visitor_turn"},
		{name: "private_agent", args: map[string]any{}, err: admissionRefused("This agent isn't shared with the Team"), want: "private_agent"},
		{name: "not_in_team", args: map[string]any{}, err: admissionRefused("This project isn't in a Team"), want: "not_in_team"},
		{name: "non_owner_turn", args: map[string]any{}, err: admissionRefused("Another person's request can't ask your teammates."), want: "non_owner_turn"},
		{name: "ask_in_chat", args: map[string]any{}, err: admissionRefused("Ask them in this chat instead"), want: "ask_in_chat"},
		{name: "generic_admission", args: map[string]any{}, err: admissionRefused("some internal detail"), want: "admission_refused"},
		{name: "missing_identity", args: map[string]any{}, err: errors.New("Use your registered AgentBridge identity (agent_name)"), want: "missing_agent_identity"},
		{name: "missing_target", args: map[string]any{}, err: errors.New("Say which person you need"), want: "missing_target"},
		{name: "target_not_found", args: map[string]any{}, err: errors.New("Nobody called alex is in this Team"), want: "target_not_found"},
		{name: "ambiguous_target", args: map[string]any{}, err: errors.New("More than one person matches alex"), want: "ambiguous_target"},
		{name: "capacity_reached", args: map[string]any{}, err: errors.New("conversation capacity reached"), want: "capacity_reached"},
		{name: "invalid_request", args: map[string]any{}, err: errors.New("message must contain 1 to 10000 characters"), want: "invalid_request"},
		{name: "canceled", args: map[string]any{}, err: context.Canceled, want: "canceled"},
		{name: "deadline", args: map[string]any{}, err: context.DeadlineExceeded, want: "deadline"},
		{name: "raw_fallback", args: map[string]any{}, err: errors.New("unexpected sensitive error detail"), want: "request_refused"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := agentAppTeamSendRefusalReason(tc.args, tc.err); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
