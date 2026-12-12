package server

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

func TestDirectRemoteServerRelayScopeCoversMacAndSSH(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AUTH_SECRET", "test-direct-remote-scope-secret-0123456789")
	t.Setenv("AGENTWORKS_DISABLE_DIRECT_REMOTE", "")

	prevManager := directRemote
	mgr := newDirectRemoteManager()
	directRemote = mgr
	t.Cleanup(func() {
		mgr.Stop()
		directRemote = prevManager
	})

	// Capture logs to verify [REMOTE_CONTROL] event=scope and ssh_relay_skipped lines.
	var logBuf bytes.Buffer
	var logMu sync.Mutex
	prevOut := log.Writer()
	log.SetOutput(&lockedTestWriter{mu: &logMu, buf: &logBuf})
	t.Cleanup(func() { log.SetOutput(prevOut) })

	// 1. Mock company server supporting /api/crew-sync-capabilities and /api/crew-sync/*.
	var srvMu sync.Mutex
	serverCreatedSources := []string{}
	serverUnpaired := []string{}
	companyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/crew-sync-capabilities" {
			_, _ = w.Write([]byte(`{"relay":true,"shared_agents":true}`))
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/crew-sync/") {
			var req crewSyncRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			srvMu.Lock()
			if req.Action == "create" {
				serverCreatedSources = append(serverCreatedSources, req.SourceID)
				srvMu.Unlock()
				_ = json.NewEncoder(w).Encode(crewSyncReply{
					ProjectID: "srv-" + req.SourceID,
					Binding: &crewroot.SyncBinding{
						Mode:   "relay",
						PairID: req.PairID,
					},
				})
				return
			}
			if req.Action == "unpair" {
				serverUnpaired = append(serverUnpaired, strings.TrimPrefix(r.URL.Path, "/api/crew-sync/"))
				srvMu.Unlock()
				_, _ = w.Write([]byte(`{"ok":true}`))
				return
			}
			srvMu.Unlock()
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(companyServer.Close)

	// 2. Mock online SSH machine signed in to companyServer, with 2 projects.
	var sshMu sync.Mutex
	sshRelayActions := map[string][]string{}
	sshSignedIn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/agent-profiles/work/own-shared-projects":
			_, _ = w.Write([]byte(`{"projects":[{"id":"ssh-proj-1","title":"Backend API"},{"id":"ssh-proj-2","title":"Worker Queue"}]}`))
			return
		case "/api/desktop-connections":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"connections": []map[string]any{
					{"id": "ssh-srv-conn", "name": "Company", "server": companyServer.URL, "kind": "server"},
				},
			})
			return
		default:
			if strings.HasPrefix(r.URL.Path, "/api/desktop-connections/ssh-srv-conn/crew-sync/") {
				projID := strings.TrimPrefix(r.URL.Path, "/api/desktop-connections/ssh-srv-conn/crew-sync/")
				var body struct {
					Action string `json:"action"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				sshMu.Lock()
				sshRelayActions[body.Action] = append(sshRelayActions[body.Action], projID)
				sshMu.Unlock()
				_, _ = w.Write([]byte(`{"project_id":"` + projID + `"}`))
				return
			}
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(sshSignedIn.Close)

	// 3. Mock online SSH machine NOT signed in to companyServer, with 1 project.
	sshNoSignIn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/agent-profiles/work/own-shared-projects":
			_, _ = w.Write([]byte(`{"projects":[{"id":"ssh-proj-3","title":"Eval Runner"}]}`))
			return
		case "/api/desktop-connections":
			_, _ = w.Write([]byte(`{"connections":[]}`))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(sshNoSignIn.Close)

	owner := "owner"
	if err := writeDesktopConnections(owner, []desktopConnection{
		{ID: "srv-1", Name: "Company", Server: companyServer.URL, Token: "srv-token"},
		{ID: "ssh-build", Name: "build-box-linux", Kind: desktopConnectionKindSSH, Server: sshSignedIn.URL, Token: "ssh-tok-1"},
		{ID: "ssh-gpu", Name: "ml-gpu-node", Kind: desktopConnectionKindSSH, Server: sshNoSignIn.URL, Token: "ssh-tok-2"},
	}); err != nil {
		t.Fatalf("writeDesktopConnections: %v", err)
	}

	router := mux.NewRouter()
	router.Use(AuthMiddleware)
	apiRouter := router.PathPrefix("/api").Subrouter()
	apiRouter.HandleFunc("/direct-remote/status", f.api.handleDirectRemoteStatus).Methods("GET")
	apiRouter.HandleFunc("/direct-remote/server-relay", f.api.handleDirectRemoteServerRelay).Methods("POST")
	tunnelHandler := mgr.wrapTunnelHandler(router)

	localToken, err := GenerateJWT(owner, "owner", "")
	if err != nil {
		t.Fatalf("GenerateJWT: %v", err)
	}

	// 4. Direct tunnel callers must never mutate Mac-level server relay.
	tunnelReq := httptest.NewRequest(http.MethodPost, "/api/direct-remote/server-relay", strings.NewReader(`{"enabled":true,"connection_id":"srv-1"}`))
	tunnelReq.Header.Set("Authorization", "Bearer "+localToken)
	tunnelRec := httptest.NewRecorder()
	tunnelHandler.ServeHTTP(tunnelRec, tunnelReq)
	if tunnelRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 mutating server-relay over direct tunnel, got %d: %s", tunnelRec.Code, tunnelRec.Body.String())
	}

	// 5. Turn on Mac-level Via server Remote Control locally.
	onReq := httptest.NewRequest(http.MethodPost, "/api/direct-remote/server-relay", strings.NewReader(`{"enabled":true,"connection_id":"srv-1"}`))
	onReq.Header.Set("Authorization", "Bearer "+localToken)
	onRec := httptest.NewRecorder()
	router.ServeHTTP(onRec, onReq)
	if onRec.Code != http.StatusOK {
		t.Fatalf("expected 200 enabling server-relay, got %d: %s", onRec.Code, onRec.Body.String())
	}
	var st directRemoteStatusResponse
	if err := json.Unmarshal(onRec.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if !st.ServerRelayEnabled || st.ServerConnectionID != "srv-1" {
		t.Fatalf("expected server_relay_enabled=true connection=srv-1, got enabled=%t conn=%q", st.ServerRelayEnabled, st.ServerConnectionID)
	}
	if len(st.Places) != 3 {
		t.Fatalf("expected 3 places (local + 2 ssh), got %+v", st.Places)
	}
	byPlace := map[string]directRemotePlace{}
	for _, p := range st.Places {
		byPlace[p.ID] = p
	}
	if byPlace["local"].ProjectCount < 1 || byPlace["local"].RelayedCount < 1 {
		t.Fatalf("expected local Mac project relayed, got %+v", byPlace["local"])
	}
	if !byPlace["ssh-build"].Online || byPlace["ssh-build"].ProjectCount != 2 || byPlace["ssh-build"].RelayedCount != 2 || byPlace["ssh-build"].ServerSignedIn == nil || !*byPlace["ssh-build"].ServerSignedIn {
		t.Fatalf("expected ssh-build online with 2/2 relayed and signed in, got %+v", byPlace["ssh-build"])
	}
	if !byPlace["ssh-gpu"].Online || byPlace["ssh-gpu"].ProjectCount != 1 || byPlace["ssh-gpu"].ServerSignedIn == nil || *byPlace["ssh-gpu"].ServerSignedIn {
		t.Fatalf("expected ssh-gpu online with 1 project and server_signed_in=false, got %+v", byPlace["ssh-gpu"])
	}

	srvMu.Lock()
	gotMacSources := append([]string(nil), serverCreatedSources...)
	srvMu.Unlock()
	if len(gotMacSources) == 0 {
		t.Fatalf("expected Mac project relay twin created on company server")
	}
	sshMu.Lock()
	gotSSHRelays := append([]string(nil), sshRelayActions["relay"]...)
	sshMu.Unlock()
	if len(gotSSHRelays) != 2 {
		t.Fatalf("expected 2 SSH projects relayed on ssh-build, got %+v", gotSSHRelays)
	}

	// Verify structured decision logs.
	logMu.Lock()
	logs := logBuf.String()
	logMu.Unlock()
	if !strings.Contains(logs, "[REMOTE_CONTROL] event=scope mode=server on=true connection=srv-1 machines=3 projects=") {
		t.Fatalf("expected [REMOTE_CONTROL] event=scope log, got:\n%s", logs)
	}
	if !strings.Contains(logs, "[REMOTE_CONTROL] event=ssh_relay_skipped machine=ssh-gpu connection=srv-1 reason=not_signed_in_to_server") {
		t.Fatalf("expected ssh_relay_skipped log for unsigned machine, got:\n%s", logs)
	}

	// 6. Persisted server_relay_enabled survives a fresh manager reload.
	reloaded := newDirectRemoteManager()
	enabledAfterReload, connAfterReload := reloaded.ServerRelayConfig()
	if !enabledAfterReload || connAfterReload != "srv-1" {
		t.Fatalf("expected reloaded manager to preserve server_relay_enabled=true conn=srv-1, got enabled=%t conn=%q", enabledAfterReload, connAfterReload)
	}

	// 7. A new SSH machine added later is automatically covered on periodic sync without manual clicks.
	var lateRelayed []string
	var lateMu sync.Mutex
	sshAddedLater := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/agent-profiles/work/own-shared-projects":
			_, _ = w.Write([]byte(`{"projects":[{"id":"ssh-proj-late","title":"Staging Runner"}]}`))
			return
		case "/api/desktop-connections":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"connections": []map[string]any{
					{"id": "late-srv-conn", "name": "Company", "server": companyServer.URL, "kind": "server"},
				},
			})
			return
		default:
			if strings.HasPrefix(r.URL.Path, "/api/desktop-connections/late-srv-conn/crew-sync/") {
				lateMu.Lock()
				lateRelayed = append(lateRelayed, strings.TrimPrefix(r.URL.Path, "/api/desktop-connections/late-srv-conn/crew-sync/"))
				lateMu.Unlock()
				_, _ = w.Write([]byte(`{"project_id":"ssh-proj-late"}`))
				return
			}
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(sshAddedLater.Close)

	if err := writeDesktopConnections(owner, []desktopConnection{
		{ID: "srv-1", Name: "Company", Server: companyServer.URL, Token: "srv-token"},
		{ID: "ssh-build", Name: "build-box-linux", Kind: desktopConnectionKindSSH, Server: sshSignedIn.URL, Token: "ssh-tok-1"},
		{ID: "ssh-gpu", Name: "ml-gpu-node", Kind: desktopConnectionKindSSH, Server: sshNoSignIn.URL, Token: "ssh-tok-2"},
		{ID: "ssh-late", Name: "staging-runner", Kind: desktopConnectionKindSSH, Server: sshAddedLater.URL, Token: "ssh-tok-3"},
	}); err != nil {
		t.Fatalf("writeDesktopConnections with new SSH machine: %v", err)
	}
	mgr.mu.Lock()
	mgr.lastServerSyncAt = time.Time{}
	mgr.mu.Unlock()
	f.api.syncMacRemoteServerRelayPeriodic(t.Context(), owner)

	lateMu.Lock()
	gotLate := append([]string(nil), lateRelayed...)
	lateMu.Unlock()
	if len(gotLate) != 1 || gotLate[0] != "ssh-proj-late" {
		t.Fatalf("expected newly added SSH machine project ssh-proj-late to auto-relay, got %+v", gotLate)
	}

	// 8. Turning Mac-level Via server Remote Control OFF unpairs local non-Team projects and calls offline on SSH machines.
	offReq := httptest.NewRequest(http.MethodPost, "/api/direct-remote/server-relay", strings.NewReader(`{"enabled":false}`))
	offReq.Header.Set("Authorization", "Bearer "+localToken)
	offRec := httptest.NewRecorder()
	router.ServeHTTP(offRec, offReq)
	if offRec.Code != http.StatusOK {
		t.Fatalf("expected 200 disabling server-relay, got %d: %s", offRec.Code, offRec.Body.String())
	}
	var offSt directRemoteStatusResponse
	if err := json.Unmarshal(offRec.Body.Bytes(), &offSt); err != nil {
		t.Fatalf("decode off status: %v", err)
	}
	if offSt.ServerRelayEnabled {
		t.Fatalf("expected server_relay_enabled=false after turning off")
	}
	srvMu.Lock()
	gotUnpaired := append([]string(nil), serverUnpaired...)
	srvMu.Unlock()
	if len(gotUnpaired) == 0 {
		t.Fatalf("expected local relay twin unpaired on server when turning off")
	}
	sshMu.Lock()
	gotSSHOffline := append([]string(nil), sshRelayActions["offline"]...)
	sshMu.Unlock()
	if len(gotSSHOffline) != 2 {
		t.Fatalf("expected offline called for both ssh-build projects, got %+v", gotSSHOffline)
	}
}

func TestDirectTunnelPlaceChatPathAllowsSSHNeedsAndHeaderSummary(t *testing.T) {
	cases := []struct {
		method string
		path   string
		want   bool
	}{
		{http.MethodGet, "/api/connections/ssh1/api/header-summary", true},
		{http.MethodGet, "/api/connections/ssh1/api/needs-you", true},
		{http.MethodPost, "/api/connections/ssh1/api/needs-you/req-1/answer", true},
		{http.MethodGet, "/api/connections/ssh1/api/agent-profiles/work/own-shared-projects", true},
		{http.MethodPost, "/api/connections/ssh1/api/header-summary", false},
		{http.MethodGet, "/api/connections/ssh1/api/desktop-connections", false},
		{http.MethodGet, "/api/connections/ssh1/api/secrets", false},
		{http.MethodPost, "/api/connections/ssh1/api/crew-teams/p1/share", false},
		{http.MethodGet, "/api/desktop-connections", false},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		if got := directTunnelPlaceChatPath(req); got != tc.want {
			t.Fatalf("directTunnelPlaceChatPath(%s %s) = %t, want %t", tc.method, tc.path, got, tc.want)
		}
	}
}

type lockedTestWriter struct {
	mu  *sync.Mutex
	buf *bytes.Buffer
}

func (w *lockedTestWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}
