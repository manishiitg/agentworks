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
	"time"
)

func TestAgentAttachmentLoggingQuietRefreshesAndPreservesTransitions(t *testing.T) {
	env := newTriggerLinkEnv(t)
	env.api.agentProfiles = env.svc.registry
	const testOrigin = "http://127.0.0.1:18080"
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AUTH_SECRET", "attachment-log-test-secret")
	t.Setenv("PUBLIC_URL", testOrigin)
	t.Setenv("API_SLOW_REQUEST_MS", "25")
	t.Setenv("API_REQUEST_LOG", "true")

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
	grant, token, _, err := store.PollCLIDevice(context.Background(), device, testOrigin+"/api/external/v1")
	if err != nil {
		t.Fatal(err)
	}

	// Seed a named agent directly in the mailbox store for this CLI connection.
	connID := mcpOAuthTokenForGrant(grant).ID
	agentMessageMu.Lock()
	msgStore, err := readAgentMessageStore(context.Background())
	if err != nil {
		agentMessageMu.Unlock()
		t.Fatal(err)
	}
	msgStore.Agents = append(msgStore.Agents, namedMessageAgent{
		ID:          "agent-quiet-test",
		UserID:      "owner",
		Name:        "quiet-test",
		Connections: []string{connID},
		CreatedAt:   time.Now().UTC(),
	})
	err = saveAgentMessageStore(context.Background(), msgStore)
	agentMessageMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}

	// Wrap handleAgentAttachment with apiRequestLogMiddleware + AuthMiddleware.
	mux := http.NewServeMux()
	mux.HandleFunc("/api/external/v1/agents/attachment", env.api.handleAgentAttachment)
	handler := env.api.apiRequestLogMiddleware(AuthMiddleware(mux))

	post := func(body string, auth string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/external/v1/agents/attachment", strings.NewReader(body))
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	// 1. Actual attach: quiet in [API] (fast 200), but preserves [AGENT_ATTACH].
	rec := post(`{"action":"attach","agent_name":"quiet-test","provider":"codex","native_session_id":"sess-1"}`, "Bearer "+token)
	if rec.Code != http.StatusOK {
		t.Fatalf("attach status=%d body=%s", rec.Code, rec.Body.String())
	}
	var attachResp struct {
		AgentID      string `json:"agent_id"`
		AttachmentID string `json:"attachment_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &attachResp); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { logOnChangeLast.Delete("agent_label|" + attachResp.AgentID) })
	logOnChangeLast.Delete("agent_label|" + attachResp.AgentID)

	if strings.Contains(logBuf.String(), "[API] -->") || strings.Contains(logBuf.String(), "[API] <--") {
		t.Fatalf("expected fast 200 attachment call to be quiet in [API], got:\n%s", logBuf.String())
	}
	if !strings.Contains(logBuf.String(), "[AGENT_ATTACH]") {
		t.Fatalf("expected [AGENT_ATTACH] to be preserved, got:\n%s", logBuf.String())
	}

	// 2. First label refresh logs [AGENT_LABEL]; identical second refresh is quiet (even with newer activity_at).
	logBuf.Reset()
	t1 := time.Now().UTC().Add(-2 * time.Second).Format(time.RFC3339Nano)
	rec = post(`{"action":"label","agent_name":"quiet-test","attachment_id":"`+attachResp.AttachmentID+`","delivery_route":"codex_desktop","activity":"idle","activity_at":"`+t1+`","label":"Quiet Test","client_build":"v1"}`, "Bearer "+token)
	if rec.Code != http.StatusOK {
		t.Fatalf("label 1 status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(logBuf.String(), "[AGENT_LABEL]") {
		t.Fatalf("expected first [AGENT_LABEL] to log, got:\n%s", logBuf.String())
	}

	logBuf.Reset()
	t2 := time.Now().UTC().Add(-1 * time.Second).Format(time.RFC3339Nano)
	rec = post(`{"action":"label","agent_name":"quiet-test","attachment_id":"`+attachResp.AttachmentID+`","delivery_route":"codex_desktop","activity":"idle","activity_at":"`+t2+`","label":"Quiet Test","client_build":"v1"}`, "Bearer "+token)
	if rec.Code != http.StatusOK {
		t.Fatalf("label 2 status=%d body=%s", rec.Code, rec.Body.String())
	}
	if logBuf.Len() != 0 {
		t.Fatalf("expected identical label refresh to stay quiet, got:\n%s", logBuf.String())
	}

	// 3. Label state transition (idle -> busy) logs [AGENT_LABEL] again.
	logBuf.Reset()
	t3 := time.Now().UTC().Format(time.RFC3339Nano)
	rec = post(`{"action":"label","agent_name":"quiet-test","attachment_id":"`+attachResp.AttachmentID+`","delivery_route":"codex_desktop","activity":"busy","activity_at":"`+t3+`","label":"Quiet Test","client_build":"v1"}`, "Bearer "+token)
	if rec.Code != http.StatusOK {
		t.Fatalf("label 3 status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(logBuf.String(), "[AGENT_LABEL]") || !strings.Contains(logBuf.String(), "activity=busy") {
		t.Fatalf("expected state transition to log [AGENT_LABEL] with activity=busy, got:\n%s", logBuf.String())
	}

	// 4. Non-2xx (409 attachment_changed) preserves both [AGENT_ATTACHMENT] reason= and [API] <-- status=409.
	logBuf.Reset()
	rec = post(`{"action":"label","agent_name":"quiet-test","attachment_id":"attach-stale"}`, "Bearer "+token)
	if rec.Code != http.StatusConflict {
		t.Fatalf("stale label status=%d, want 409", rec.Code)
	}
	if !strings.Contains(logBuf.String(), "[AGENT_ATTACHMENT] event=refused action=label") || !strings.Contains(logBuf.String(), "reason=attachment_changed") {
		t.Fatalf("expected [AGENT_ATTACHMENT] refusal reason, got:\n%s", logBuf.String())
	}
	if !strings.Contains(logBuf.String(), "[API] <-- POST /api/external/v1/agents/attachment") || !strings.Contains(logBuf.String(), "status=409") {
		t.Fatalf("expected non-2xx [API] <-- status=409 to be preserved, got:\n%s", logBuf.String())
	}

	// 5. Actual detach preserves [AGENT_DETACH].
	logBuf.Reset()
	rec = post(`{"action":"detach","agent_name":"quiet-test","attachment_id":"`+attachResp.AttachmentID+`"}`, "Bearer "+token)
	if rec.Code != http.StatusOK {
		t.Fatalf("detach status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(logBuf.String(), "[AGENT_DETACH]") || !strings.Contains(logBuf.String(), attachResp.AttachmentID) {
		t.Fatalf("expected [AGENT_DETACH] to be preserved, got:\n%s", logBuf.String())
	}

	// 6. Slow quiet request preserves [API] slow line.
	logBuf.Reset()
	slowHandler := env.api.apiRequestLogMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(35 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	slowReq := httptest.NewRequest(http.MethodPost, "/api/external/v1/agents/attachment", nil)
	slowRec := httptest.NewRecorder()
	slowHandler.ServeHTTP(slowRec, slowReq)
	if !strings.Contains(logBuf.String(), "[API] slow POST /api/external/v1/agents/attachment") {
		t.Fatalf("expected slow quiet request to log [API] slow, got:\n%s", logBuf.String())
	}
}
