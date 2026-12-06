package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAgentDirectoryLocalScopeSkipsRemoteAndRemoteEndpointFetchesIt(t *testing.T) {
	desktopTestEnvironment(t)
	resetDesktopAgentNetworkCacheForTest()
	withMemoryUserDirectory(t, `{"users":[{"id":"default","username":"owner","can_edit":true}]}`)
	ws := httptest.NewServer(&mockWorkspaceAPI{files: map[string]string{}})
	defer ws.Close()
	t.Setenv("WORKSPACE_API_URL", ws.URL)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Cleanup(func() {
		resetDesktopAgentNetworkCacheForTest()
		clearDesktopProxyUnreachable("net-slow")
	})

	var remoteHits atomic.Int32
	remoteGate := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		remoteHits.Add(1)
		<-remoteGate
		time.Sleep(250 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"agents": []map[string]any{
				{
					"id":       "agent:teammate/ops-bot",
					"target":   "agent:teammate/ops-bot",
					"agent_id": "remote-1",
					"kind":     "connected_agent",
					"name":     "Ops Bot",
					"yours":    false,
					"online":   true,
				},
			},
		})
	}))
	defer func() {
		select {
		case <-remoteGate:
		default:
			close(remoteGate)
		}
		srv.Close()
	}()

	owner := "default"
	if err := writeDesktopConnections(owner, []desktopConnection{
		{ID: "net-slow", Server: srv.URL, Token: "test-token", User: UserInfo{ID: "u-remote"}},
	}); err != nil {
		t.Fatal(err)
	}

	api := &StreamingAPI{}
	claims := &UserClaims{UserID: owner, Username: "owner"}

	// 1. scope=local returns without touching the blocked remote server and sets has_remote=true.
	localReq := httptest.NewRequest(http.MethodGet, "/api/agent-directory?view=message&scope=local", nil)
	localReq = localReq.WithContext(context.WithValue(localReq.Context(), UserContextKey, claims))
	localRec := httptest.NewRecorder()
	api.handleAgentDirectory(localRec, localReq)
	if localRec.Code != http.StatusOK {
		t.Fatalf("scope=local status=%d body=%s", localRec.Code, localRec.Body.String())
	}
	if remoteHits.Load() != 0 {
		t.Fatalf("scope=local hit remote server %d times, want 0", remoteHits.Load())
	}
	var localResp struct {
		HasRemote bool             `json:"has_remote"`
		Agents    []map[string]any `json:"agents"`
	}
	if err := json.Unmarshal(localRec.Body.Bytes(), &localResp); err != nil {
		t.Fatalf("decode local response: %v", err)
	}
	if !localResp.HasRemote {
		t.Fatalf("expected has_remote=true when desktop connections exist")
	}

	// Unblock the remote server for /api/agent-directory/remote (still sleeps 250ms to trigger slow log).
	close(remoteGate)

	// 2. /api/agent-directory/remote fetches the remote row and logs the slow fetch.
	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	remoteReq := httptest.NewRequest(http.MethodGet, "/api/agent-directory/remote?view=message", nil)
	remoteReq = remoteReq.WithContext(context.WithValue(remoteReq.Context(), UserContextKey, claims))
	remoteRec := httptest.NewRecorder()
	api.handleAgentDirectoryRemote(remoteRec, remoteReq)
	if remoteRec.Code != http.StatusOK {
		t.Fatalf("/remote status=%d body=%s", remoteRec.Code, remoteRec.Body.String())
	}
	if remoteHits.Load() != 1 {
		t.Fatalf("/remote hits=%d, want 1", remoteHits.Load())
	}
	var remoteResp struct {
		Agents []map[string]any `json:"agents"`
	}
	if err := json.Unmarshal(remoteRec.Body.Bytes(), &remoteResp); err != nil {
		t.Fatalf("decode remote response: %v", err)
	}
	if len(remoteResp.Agents) != 1 || remoteResp.Agents[0]["target"] != "network:net-slow:agent:teammate/ops-bot" {
		t.Fatalf("unexpected remote agents: %+v", remoteResp.Agents)
	}
	logText := logBuf.String()
	if !strings.Contains(logText, "[AGENT_DIRECTORY] event=remote_fetch conn=net-slow ") ||
		!strings.Contains(logText, "rows=1 reason=slow") {
		t.Fatalf("expected slow remote_fetch log, got:\n%s", logText)
	}
	if strings.Contains(logText, srv.URL) || strings.Contains(logText, "test-token") {
		t.Fatalf("remote_fetch log leaked URL or token:\n%s", logText)
	}

	// 3. Unauthorized or unknown crew on /remote fails closed with 404.
	badCrewReq := httptest.NewRequest(http.MethodGet, "/api/agent-directory/remote?view=message&crew=nonexistent-project", nil)
	badCrewReq = badCrewReq.WithContext(context.WithValue(badCrewReq.Context(), UserContextKey, claims))
	badCrewRec := httptest.NewRecorder()
	api.handleAgentDirectoryRemote(badCrewRec, badCrewReq)
	if badCrewRec.Code != http.StatusNotFound {
		t.Fatalf("/remote unknown crew status=%d, want 404", badCrewRec.Code)
	}

	// 4. Default GET /api/agent-directory?view=message (no scope=local) still includes remote rows.
	fullReq := httptest.NewRequest(http.MethodGet, "/api/agent-directory?view=message", nil)
	fullReq = fullReq.WithContext(context.WithValue(fullReq.Context(), UserContextKey, claims))
	fullRec := httptest.NewRecorder()
	api.handleAgentDirectory(fullRec, fullReq)
	if fullRec.Code != http.StatusOK {
		t.Fatalf("default status=%d body=%s", fullRec.Code, fullRec.Body.String())
	}
	if !strings.Contains(fullRec.Body.String(), "network:net-slow:agent:teammate/ops-bot") {
		t.Fatalf("default /api/agent-directory missing remote row: %s", fullRec.Body.String())
	}
}

func TestAgentDirectoryRemoteFetchErrorLogsReason(t *testing.T) {
	desktopTestEnvironment(t)
	resetDesktopAgentNetworkCacheForTest()
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Cleanup(func() {
		resetDesktopAgentNetworkCacheForTest()
		clearDesktopProxyUnreachable("net-err")
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream failure", http.StatusBadGateway)
	}))
	defer srv.Close()

	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	_, err := fetchDesktopAgentNetworkRowsForConnection(context.Background(), "owner", desktopConnection{
		ID: "net-err", Server: srv.URL, Token: "secret-token", User: UserInfo{ID: "u1"},
	})
	if err == nil {
		t.Fatal("expected error from 502 server")
	}
	logText := logBuf.String()
	if !strings.Contains(logText, "[AGENT_DIRECTORY] event=remote_fetch conn=net-err ") ||
		!strings.Contains(logText, "rows=0 reason=request_failed") {
		t.Fatalf("expected error remote_fetch log, got:\n%s", logText)
	}
	if strings.Contains(logText, srv.URL) || strings.Contains(logText, "secret-token") {
		t.Fatalf("remote_fetch error log leaked URL or token:\n%s", logText)
	}
}

func TestExcludeLocalOwnAppChatRowsDropsOnlyOwnDeviceMatches(t *testing.T) {
	device := "test-device-1"
	record := ProductConversationRecord{
		ProfileID:       crewProfileID,
		ResourceID:      "crew-1",
		ConversationKey: "chat-1",
		ConversationID:  "conv-1",
	}
	entries := map[string]ProductConversationRecord{
		productConversationRegistryEntryKey(crewProfileID, record.ConversationKey): record,
	}
	appName := desktopAppAgentName(device, record.ConversationID)
	rows := []map[string]any{
		{"id": "network:c1:agent:owner/" + appName, "agent_name": appName, "provider": "agentworks", "yours": true},
		{"id": "network:c1:agent:other/" + appName, "agent_name": appName, "provider": "agentworks", "yours": false},
		{"id": "network:c1:agent:owner/other-device", "agent_name": "app-other", "provider": "agentworks", "yours": true},
	}
	kept := excludeLocalOwnAppChatRows(rows, entries, device)
	if len(kept) != 2 {
		t.Fatalf("kept %d rows, want 2: %+v", len(kept), kept)
	}
	if kept[0]["id"] != "network:c1:agent:other/"+appName || kept[1]["id"] != "network:c1:agent:owner/other-device" {
		t.Fatalf("unexpected kept rows: %+v", kept)
	}
}
