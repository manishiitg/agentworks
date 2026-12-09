package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/gorilla/websocket"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
)

func TestWSStreamMuxConcurrentStreams(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srvDone := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		m := newWSStreamMux(ws, true)
		defer m.Close()
		defer close(srvDone)
		for {
			s, err := m.AcceptStream()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}(s)
		}
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	ws, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	clientMux := newWSStreamMux(ws, false)
	defer clientMux.Close()

	// Exercise 4 concurrent streams exceeding the 256 KiB flow-control window.
	payload := bytes.Repeat([]byte("agentworks-relay-stream-"), 15000) // ~360 KiB
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := clientMux.OpenStream(context.Background())
			if err != nil {
				errs <- err
				return
			}
			defer c.Close()
			go func() {
				_, _ = c.Write(payload)
				_ = c.(*wsMuxStream).CloseWrite()
			}()
			got, err := io.ReadAll(c)
			if err != nil {
				errs <- err
				return
			}
			if !bytes.Equal(got, payload) {
				errs <- io.ErrUnexpectedEOF
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("stream error: %v", err)
	}
	_ = clientMux.Close()
	select {
	case <-srvDone:
	case <-time.After(3 * time.Second):
		t.Fatal("server mux did not exit after close")
	}
}

func TestRemoteMachineHeadlessJoinTunnelProxyAndSecurity(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AUTH_SECRET", "test-secret-key-for-remote-machine-tunnel-tests-0123456789")
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AGENTWORKS_APP_NAME", "Example Corp")
	resetRemoteMachineHubForTest()
	resetRemoteMachineIDCacheForTest()
	resetRemoteMachineRelayClientForTest()
	t.Cleanup(func() {
		resetRemoteMachineHubForTest()
		resetRemoteMachineIDCacheForTest()
		resetRemoteMachineRelayClientForTest()
	})
	withMemoryUserDirectory(t, `{"users":[
		{"id":"u-owner","username":"alex","email":"alex@example.com","admin":false,"can_edit":true},
		{"id":"u-other","username":"sam","email":"sam@example.com","admin":true,"can_edit":true}
	]}`)

	ownerJWT, err := GenerateJWTWithProvider("u-owner", "alex", "alex@example.com", "google")
	if err != nil {
		t.Fatalf("owner jwt: %v", err)
	}
	otherJWT, err := GenerateJWTWithProvider("u-other", "sam", "sam@example.com", "google")
	if err != nil {
		t.Fatalf("other jwt: %v", err)
	}

	// Build company server router with real JWT auth middleware for protected routes.
	api := &StreamingAPI{}
	r := mux.NewRouter()
	withAuth := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, req *http.Request) {
			auth := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")
			if auth == "pat-token" {
				c := &UserClaims{UserID: "u-owner", Username: "alex", AccessToken: &accesstokens.Token{ID: "pat-1"}}
				h(w, req.WithContext(context.WithValue(req.Context(), UserContextKey, c)))
				return
			}
			claims := &UserClaims{}
			tok, err := parseDirectSessionJWT(auth, claims)
			if err != nil || tok == nil || !tok.Valid || sessionRevoked(sessionRevocationID(claims, auth)) {
				writeUsersError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			h(w, req.WithContext(context.WithValue(req.Context(), UserContextKey, claims)))
		}
	}
	r.HandleFunc("/api/remote-machine/install.sh", api.handleRemoteMachineInstallScript).Methods("GET")
	r.HandleFunc("/api/remote-machines/join/start", api.handleRemoteMachineJoinStart).Methods("POST")
	r.HandleFunc("/api/remote-machines/join/approve", withAuth(api.handleRemoteMachineJoinApprove)).Methods("POST")
	r.HandleFunc("/api/remote-machines/join/poll", api.handleRemoteMachineJoinPoll).Methods("POST")
	r.HandleFunc("/remote-machines/approve", api.handleRemoteMachineApprovePage).Methods("GET")
	r.HandleFunc("/api/remote-machines/tunnel", withAuth(api.handleRemoteMachineTunnel)).Methods("GET")
	r.HandleFunc("/api/remote-machines", withAuth(api.handleListRemoteMachines)).Methods("GET")
	r.HandleFunc("/api/remote-machines/{machine_id}", withAuth(api.handleRevokeRemoteMachine)).Methods("DELETE")
	r.PathPrefix("/api/remote-machines/{machine_id}/proxy/{path:.*}").HandlerFunc(withAuth(api.handleRemoteMachineProxy))

	companySrv := httptest.NewServer(r)
	defer companySrv.Close()

	// 1. Pinned install.sh checks version tag, SHA256SUMS, and `agent-server machine join`.
	resp, err := http.Get(companySrv.URL + "/api/remote-machine/install.sh?version=1.25.181")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("install.sh failed: err=%v status=%v", err, resp)
	}
	scriptBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	script := string(scriptBytes)
	if !strings.Contains(script, `PINNED_TAG="v1.25.181"`) || !strings.Contains(script, "SHA256SUMS") || !strings.Contains(script, "machine join") {
		t.Fatalf("install.sh missing pinned tag / SHA256SUMS / machine join: %s", script)
	}

	// 2. PKCE headless join lifecycle: start -> approve (refuses PAT, succeeds for owner) -> poll (refuses wrong verifier, one-time token).
	machineID, err := mintRemoteMachineID()
	if err != nil {
		t.Fatalf("mintRemoteMachineID: %v", err)
	}
	verifier := "remote-machine-pkce-verifier-0123456789abcdef"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	startBody, _ := json.Marshal(map[string]any{
		"machine_id": machineID,
		"name":       "aws-devbox",
		"kind":       "linux",
		"arch":       "amd64",
		"version":    "1.25.181",
		"sandbox":    map[string]any{"level": "full", "reason": "not_restricted"},
		"challenge":  challenge,
	})
	resp, err = http.Post(companySrv.URL+"/api/remote-machines/join/start", "application/json", bytes.NewReader(startBody))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("join/start failed: err=%v", err)
	}
	var started struct {
		JoinCode  string `json:"join_code"`
		UserCode  string `json:"user_code"`
		VerifyURL string `json:"verify_url"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&started)
	resp.Body.Close()
	if started.JoinCode == "" || started.UserCode == "" {
		t.Fatalf("join/start missing codes: %+v", started)
	}

	// Browser confirmation page shows machine name and code.
	pageResp, err := http.Get(started.VerifyURL)
	if err != nil || pageResp.StatusCode != http.StatusOK {
		t.Fatalf("approve page failed: err=%v", err)
	}
	pageBytes, _ := io.ReadAll(pageResp.Body)
	pageResp.Body.Close()
	if !strings.Contains(string(pageBytes), "aws-devbox") || !strings.Contains(string(pageBytes), started.UserCode) {
		t.Fatalf("approve page missing machine details")
	}

	// Non-website PAT token is refused from approving a remote machine.
	approveBody, _ := json.Marshal(map[string]string{"user_code": started.UserCode})
	patReq, _ := http.NewRequest(http.MethodPost, companySrv.URL+"/api/remote-machines/join/approve", bytes.NewReader(approveBody))
	patReq.Header.Set("Authorization", "Bearer pat-token")
	patResp, err := http.DefaultClient.Do(patReq)
	if err != nil || patResp.StatusCode != http.StatusForbidden {
		t.Fatalf("PAT approve expected 403, got err=%v status=%v", err, patResp)
	}
	patResp.Body.Close()

	// Owner approves via website JWT.
	ownReq, _ := http.NewRequest(http.MethodPost, companySrv.URL+"/api/remote-machines/join/approve", bytes.NewReader(approveBody))
	ownReq.Header.Set("Authorization", "Bearer "+ownerJWT)
	ownResp, err := http.DefaultClient.Do(ownReq)
	if err != nil || ownResp.StatusCode != http.StatusOK {
		t.Fatalf("owner approve failed: err=%v status=%v", err, ownResp)
	}
	ownResp.Body.Close()

	// Wrong PKCE verifier is refused (401).
	badPoll, _ := json.Marshal(map[string]string{"join_code": started.JoinCode, "verifier": "wrong-verifier"})
	badResp, err := http.Post(companySrv.URL+"/api/remote-machines/join/poll", "application/json", bytes.NewReader(badPoll))
	if err != nil || badResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong verifier expected 401, got err=%v status=%v", err, badResp)
	}
	badResp.Body.Close()

	// Right PKCE verifier returns machine JWT once; second poll gets 410 Gone.
	goodPoll, _ := json.Marshal(map[string]string{"join_code": started.JoinCode, "verifier": verifier})
	goodResp, err := http.Post(companySrv.URL+"/api/remote-machines/join/poll", "application/json", bytes.NewReader(goodPoll))
	if err != nil || goodResp.StatusCode != http.StatusOK {
		t.Fatalf("poll failed: err=%v status=%v", err, goodResp)
	}
	var approved struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(goodResp.Body).Decode(&approved)
	goodResp.Body.Close()
	if approved.Token == "" {
		t.Fatal("expected machine JWT from poll")
	}
	replayResp, err := http.Post(companySrv.URL+"/api/remote-machines/join/poll", "application/json", bytes.NewReader(goodPoll))
	if err != nil || replayResp.StatusCode != http.StatusGone {
		t.Fatalf("replay poll expected 410, got err=%v status=%v", err, replayResp)
	}
	replayResp.Body.Close()

	// 3. Spin up a fake remote Linux machine's 0600 Unix socket and connect outbound tunnel client.
	sockPath := filepath.Join(t.TempDir(), "remote-agent.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer ln.Close()

	wsUpgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	unixMux := http.NewServeMux()
	unixMux.HandleFunc("/api/auth/login", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"token": "local-unix-jwt"})
	})
	unixMux.HandleFunc("/api/machine/health", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer local-unix-jwt" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"machine_id": machineID, "cpu_percent": 14})
	})
	unixMux.HandleFunc("/api/test-html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Set-Cookie", "evil=1; Path=/")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<html><script>alert(1)</script></html>")
	})
	unixMux.HandleFunc("/api/ssh-preview/proxy/3000/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "preview-ok")
	})
	unixMux.HandleFunc("/api/agent-profiles/work/projects/p1/shell/stream", func(w http.ResponseWriter, r *http.Request) {
		ws, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		mt, msg, err := ws.ReadMessage()
		if err == nil {
			_ = ws.WriteMessage(mt, append([]byte("echo:"), msg...))
		}
	})
	unixSrv := &http.Server{Handler: unixMux}
	go func() { _ = unixSrv.Serve(ln) }()
	defer unixSrv.Close()

	tunnelCtx, tunnelCancel := context.WithCancel(context.Background())
	defer tunnelCancel()
	tunnelDone := make(chan int, 1)
	go func() {
		st, _ := api.runRemoteMachineTunnelOnce(tunnelCtx, "default", desktopConnection{
			ID:           "srv-1",
			Name:         "Example Corp",
			Server:       companySrv.URL,
			Token:        approved.Token,
			RemoteTunnel: true,
		}, sockPath)
		tunnelDone <- st
	}()

	// Wait for tunnel to register online.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if getLiveRemoteMachineTunnel("u-owner", machineID) != nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if getLiveRemoteMachineTunnel("u-owner", machineID) == nil {
		t.Fatal("outbound remote machine tunnel did not come online")
	}

	// 4. GET /api/remote-machines reports online=true.
	listReq, _ := http.NewRequest(http.MethodGet, companySrv.URL+"/api/remote-machines", nil)
	listReq.Header.Set("Authorization", "Bearer "+ownerJWT)
	listResp, err := http.DefaultClient.Do(listReq)
	if err != nil || listResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/remote-machines failed: err=%v status=%v", err, listResp)
	}
	var listPayload struct {
		Machines []remoteMachineView `json:"machines"`
	}
	_ = json.NewDecoder(listResp.Body).Decode(&listPayload)
	listResp.Body.Close()
	if len(listPayload.Machines) != 1 || !listPayload.Machines[0].Online || listPayload.Machines[0].MachineID != machineID {
		t.Fatalf("unexpected machines list: %+v", listPayload.Machines)
	}

	// 5. Proxy security & functionality checks:
	// (a) Owner gets 200 OK from /api/machine/health through the multiplexed WSS tunnel.
	hReq, _ := http.NewRequest(http.MethodGet, companySrv.URL+"/api/remote-machines/"+machineID+"/proxy/api/machine/health", nil)
	hReq.Header.Set("Authorization", "Bearer "+ownerJWT)
	hResp, err := http.DefaultClient.Do(hReq)
	if err != nil || hResp.StatusCode != http.StatusOK {
		t.Fatalf("owner proxy health failed: err=%v status=%v", err, hResp)
	}
	hBody, _ := io.ReadAll(hResp.Body)
	hResp.Body.Close()
	if !strings.Contains(string(hBody), `"cpu_percent":14`) {
		t.Fatalf("unexpected health body: %s", string(hBody))
	}

	// (b) Another user (even an admin!) gets 403 Forbidden.
	otherReq, _ := http.NewRequest(http.MethodGet, companySrv.URL+"/api/remote-machines/"+machineID+"/proxy/api/machine/health", nil)
	otherReq.Header.Set("Authorization", "Bearer "+otherJWT)
	otherResp, err := http.DefaultClient.Do(otherReq)
	if err != nil || otherResp.StatusCode != http.StatusForbidden {
		t.Fatalf("other admin user expected 403, got err=%v status=%v", err, otherResp)
	}
	otherResp.Body.Close()

	// (c) HTML response has Set-Cookie stripped, X-Content-Type-Options: nosniff, and sandbox CSP.
	htmlReq, _ := http.NewRequest(http.MethodGet, companySrv.URL+"/api/remote-machines/"+machineID+"/proxy/api/test-html", nil)
	htmlReq.Header.Set("Authorization", "Bearer "+ownerJWT)
	htmlResp, err := http.DefaultClient.Do(htmlReq)
	if err != nil || htmlResp.StatusCode != http.StatusOK {
		t.Fatalf("owner html proxy failed: err=%v status=%v", err, htmlResp)
	}
	htmlResp.Body.Close()
	if htmlResp.Header.Get("Set-Cookie") != "" {
		t.Fatalf("expected Set-Cookie stripped, got %q", htmlResp.Header.Get("Set-Cookie"))
	}
	if htmlResp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("expected nosniff, got %q", htmlResp.Header.Get("X-Content-Type-Options"))
	}
	if !strings.Contains(htmlResp.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("expected sandbox CSP, got %q", htmlResp.Header.Get("Content-Security-Policy"))
	}

	// (d) Preview proxy refused from browser Origin; allowed from Mac loopback forwarder header without Origin.
	prevBrowserReq, _ := http.NewRequest(http.MethodGet, companySrv.URL+"/api/remote-machines/"+machineID+"/proxy/api/ssh-preview/proxy/3000/", nil)
	prevBrowserReq.Header.Set("Authorization", "Bearer "+ownerJWT)
	prevBrowserReq.Header.Set("Origin", companySrv.URL)
	prevBrowserResp, err := http.DefaultClient.Do(prevBrowserReq)
	if err != nil || prevBrowserResp.StatusCode != http.StatusForbidden {
		t.Fatalf("browser preview expected 403, got err=%v status=%v", err, prevBrowserResp)
	}
	prevBrowserResp.Body.Close()

	prevMacReq, _ := http.NewRequest(http.MethodGet, companySrv.URL+"/api/remote-machines/"+machineID+"/proxy/api/ssh-preview/proxy/3000/", nil)
	prevMacReq.Header.Set("Authorization", "Bearer "+ownerJWT)
	prevMacReq.Header.Set(remoteMachineProxyHeaderFlag, "1")
	prevMacResp, err := http.DefaultClient.Do(prevMacReq)
	if err != nil || prevMacResp.StatusCode != http.StatusOK {
		t.Fatalf("Mac loopback preview expected 200, got err=%v status=%v", err, prevMacResp)
	}
	prevMacResp.Body.Close()

	// (e) WebSocket terminal stream works end-to-end through the multiplexed WSS tunnel.
	termWSURL := "ws" + strings.TrimPrefix(companySrv.URL, "http") + "/api/remote-machines/" + machineID + "/proxy/api/agent-profiles/work/projects/p1/shell/stream"
	termHdr := http.Header{"Authorization": {"Bearer " + ownerJWT}}
	termWS, _, err := websocket.DefaultDialer.Dial(termWSURL, termHdr)
	if err != nil {
		t.Fatalf("terminal WS dial over tunnel failed: %v", err)
	}
	if err := termWS.WriteMessage(websocket.TextMessage, []byte("ls -la")); err != nil {
		t.Fatalf("terminal WS write: %v", err)
	}
	_, echoMsg, err := termWS.ReadMessage()
	termWS.Close()
	if err != nil || string(echoMsg) != "echo:ls -la" {
		t.Fatalf("terminal WS echo = %q err=%v, want echo:ls -la", string(echoMsg), err)
	}

	// 6. Mac auto-discovery + desktopServerDo relay routing.
	if err := writeDesktopConnections("default", []desktopConnection{
		{ID: "srv-company", Name: "Example Corp", Server: companySrv.URL, Token: ownerJWT, User: UserInfo{ID: "u-owner", Username: "alex"}},
	}); err != nil {
		t.Fatalf("writeDesktopConnections: %v", err)
	}
	applyDiscoveredRemoteMachines("default", "srv-company", listPayload.Machines)
	macConns, _ := readDesktopConnections("default")
	idx := findDesktopConnectionByMachineID(macConns, machineID)
	if idx < 0 || macConns[idx].Kind != desktopConnectionKindSSH || macConns[idx].Transport != remoteMachineTransportServer || macConns[idx].RelayServerID != "srv-company" {
		t.Fatalf("Mac auto-discovery failed: records=%+v", macConns)
	}
	macReq, _ := http.NewRequest(http.MethodGet, sshTunnelOrigin(macConns[idx].ID)+"/api/machine/health", nil)
	macResp, err := desktopServerDo(http.DefaultClient, "default", macConns[idx], macReq)
	if err != nil || macResp.StatusCode != http.StatusOK {
		t.Fatalf("desktopServerDo over server relay failed: err=%v status=%v", err, macResp)
	}
	macResp.Body.Close()

	// 7. Instant revocation: DELETE /api/remote-machines/{machine_id} drops live tunnel and refuses reconnect with 401.
	revReq, _ := http.NewRequest(http.MethodDelete, companySrv.URL+"/api/remote-machines/"+machineID, nil)
	revReq.Header.Set("Authorization", "Bearer "+ownerJWT)
	revResp, err := http.DefaultClient.Do(revReq)
	if err != nil || revResp.StatusCode != http.StatusOK {
		t.Fatalf("revoke failed: err=%v status=%v", err, revResp)
	}
	revResp.Body.Close()

	select {
	case <-tunnelDone:
	case <-time.After(3 * time.Second):
		t.Fatal("revoked remote machine tunnel did not close immediately")
	}

	reconnCtx, reconnCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer reconnCancel()
	reconnStatus, _ := api.runRemoteMachineTunnelOnce(reconnCtx, "default", desktopConnection{
		ID:           "srv-1",
		Name:         "Example Corp",
		Server:       companySrv.URL,
		Token:        approved.Token,
		RemoteTunnel: true,
	}, sockPath)
	if reconnStatus != http.StatusUnauthorized {
		t.Fatalf("revoked reconnect status = %d, want 401", reconnStatus)
	}
}
