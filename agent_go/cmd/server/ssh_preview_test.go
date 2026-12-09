package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/gorilla/mux"
)

func TestParseProcNetTCPAndPortFiltering(t *testing.T) {
	// 0100007F:1435 -> 127.0.0.1:5173 (0x1435 = 5173), state 0A (LISTEN), inode 12345
	// 00000000:1F90 -> 0.0.0.0:8080 (0x1F90 = 8080), state 0A (LISTEN), inode 23456
	// 0100007F:46A0 -> 127.0.0.1:18080 (internal AgentWorks port -> blocked)
	// 0100007F:0BB8 -> 127.0.0.1:3000, state 01 (ESTABLISHED -> ignored)
	// 0A00000A:2328 -> 10.0.0.10:9000 (non-loopback specific IP -> ignored)
	tcp4 := strings.Join([]string{
		"  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode",
		"   0: 0100007F:1435 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 12345 1",
		"   1: 00000000:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 23456 1",
		"   2: 0100007F:46A0 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 34567 1",
		"   3: 0100007F:0BB8 0100007F:C350 01 00000000:00000000 00:00000000 00000000  1000        0 45678 1",
		"   4: 0A00000A:2328 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 56789 1",
	}, "\n")
	got4 := parseProcNetTCP(tcp4, false)
	if got4[5173] != "12345" || got4[8080] != "23456" {
		t.Fatalf("parseProcNetTCP(v4) = %+v, want ports 5173 and 8080", got4)
	}
	if _, exists := got4[3000]; exists {
		t.Fatalf("non-LISTEN port 3000 should be ignored: %+v", got4)
	}
	if _, exists := got4[9000]; exists {
		t.Fatalf("non-loopback IP 10.0.0.10:9000 should be ignored: %+v", got4)
	}

	// IPv6 ::1:0BB8 (3000) and :::0FA0 (4000)
	tcp6 := strings.Join([]string{
		"  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode",
		"   0: 00000000000000000000000001000000:0BB8 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 99001 1",
		"   1: 00000000000000000000000000000000:0FA0 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 99002 1",
	}, "\n")
	got6 := parseProcNetTCP(tcp6, true)
	if got6[3000] != "99001" || got6[4000] != "99002" {
		t.Fatalf("parseProcNetTCP(v6) = %+v, want ports 3000 and 4000", got6)
	}

	blocked := sshPreviewInternalPorts()
	if isSSHPreviewPortAllowed(18080, blocked) || isSSHPreviewPortAllowed(18081, blocked) || isSSHPreviewPortAllowed(18082, blocked) || isSSHPreviewPortAllowed(22, blocked) || isSSHPreviewPortAllowed(0, blocked) {
		t.Fatalf("internal/invalid ports must be blocked")
	}
	if !isSSHPreviewPortAllowed(5173, blocked) || !isSSHPreviewPortAllowed(3000, blocked) {
		t.Fatalf("user dev ports 5173 and 3000 must be allowed")
	}
}

func TestSSHPreviewForwardEndToEndOverUnixTunnel(t *testing.T) {
	desktopTestEnvironment(t)
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Cleanup(func() { stopAllSSHPreviewForwarders() })

	// 1. Simulated user dev server running on the SSH machine's loopback.
	var devServerSawAuth string
	devServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		devServerSawAuth = r.Header.Get("Authorization")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("dev-ok:" + r.URL.Path + "?" + r.URL.RawQuery))
	}))
	defer devServer.Close()
	devURL, _ := url.Parse(devServer.URL)
	devPort, err := strconv.Atoi(devURL.Port())
	if err != nil {
		t.Fatalf("parse dev server port: %v", err)
	}

	// 2. Simulated SSH machine Unix-socket backend hosting handleSSHPreviewProxy.
	api := &StreamingAPI{}
	remoteRouter := mux.NewRouter()
	remoteRouter.HandleFunc("/api/ssh-preview/proxy/{port}", api.handleSSHPreviewProxy)
	remoteRouter.HandleFunc("/api/ssh-preview/proxy/{port}/{path:.*}", api.handleSSHPreviewProxy)
	var tunnelSawAuth string
	remoteSock := startFakeSSHUnixServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tunnelSawAuth = r.Header.Get("Authorization")
		remoteRouter.ServeHTTP(w, r)
	}))

	connID := "abcdef0123456789abcdef0123456789"
	readyCh := make(chan struct{})
	close(readyCh)
	sshTunnels.mu.Lock()
	sshTunnels.entries[connID] = &sshTunnelEntry{
		id:           connID,
		owner:        "owner",
		cfg:          desktopSSHConfig{Target: "dev@box.example.com"},
		localSock:    remoteSock,
		sessionToken: "ssh-tunnel-jwt",
		state:        "online",
		readyCh:      readyCh,
	}
	sshTunnels.mu.Unlock()
	t.Cleanup(func() {
		sshTunnels.mu.Lock()
		delete(sshTunnels.entries, connID)
		sshTunnels.mu.Unlock()
	})

	if err := writeDesktopConnections("owner", []desktopConnection{{
		ID:     connID,
		Name:   "devbox",
		Kind:   desktopConnectionKindSSH,
		Server: sshTunnelOrigin(connID),
		SSH:    &desktopSSHConfig{Target: "dev@box.example.com"},
	}}); err != nil {
		t.Fatalf("writeDesktopConnections: %v", err)
	}

	// 3. Unauthenticated request is refused by desktopConnectionGate (403).
	unauth := httptest.NewRequest(http.MethodPost, "/api/desktop-connections/ssh/connections/"+connID+"/preview-forward", strings.NewReader(`{"port":5173}`))
	unauth = mux.SetURLVars(unauth, map[string]string{"id": connID})
	unauthRec := httptest.NewRecorder()
	api.handleSSHPreviewForward(unauthRec, unauth)
	if unauthRec.Code != http.StatusForbidden {
		t.Fatalf("unauthenticated forward status = %d, want 403", unauthRec.Code)
	}

	// 4. Internal AgentWorks port (18080) is refused (403).
	blockedReq := desktopTestRequest(http.MethodPost, "/api/desktop-connections/ssh/connections/"+connID+"/preview-forward", `{"port":18080}`, "owner")
	blockedReq = mux.SetURLVars(blockedReq, map[string]string{"id": connID})
	blockedRec := httptest.NewRecorder()
	api.handleSSHPreviewForward(blockedRec, blockedReq)
	if blockedRec.Code != http.StatusForbidden {
		t.Fatalf("blocked port forward status = %d, want 403", blockedRec.Code)
	}

	// 5. Valid forward opens Mac loopback listener and proxies end-to-end over the Unix SSH tunnel.
	fwdReq := desktopTestRequest(http.MethodPost, "/api/desktop-connections/ssh/connections/"+connID+"/preview-forward", `{"port":`+strconv.Itoa(devPort)+`}`, "owner")
	fwdReq = mux.SetURLVars(fwdReq, map[string]string{"id": connID})
	fwdRec := httptest.NewRecorder()
	api.handleSSHPreviewForward(fwdRec, fwdReq)
	if fwdRec.Code != http.StatusOK {
		t.Fatalf("forward status = %d body = %s", fwdRec.Code, fwdRec.Body.String())
	}
	var out struct {
		URL        string `json:"url"`
		LocalPort  int    `json:"local_port"`
		RemotePort int    `json:"remote_port"`
	}
	if err := json.Unmarshal(fwdRec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode forward reply: %v", err)
	}
	if out.LocalPort <= 0 || out.RemotePort != devPort || !strings.HasPrefix(out.URL, "http://127.0.0.1:") {
		t.Fatalf("unexpected forward reply: %+v", out)
	}

	// Fetch an absolute asset path directly from the Mac loopback preview URL (no Authorization header, like an iframe/browser).
	resp, err := http.Get(strings.TrimRight(out.URL, "/") + "/assets/app.js?v=1")
	if err != nil {
		t.Fatalf("GET forwarded preview: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || string(body) != "dev-ok:/assets/app.js?v=1" {
		t.Fatalf("forwarded reply = %d %q, want 200 dev-ok:/assets/app.js?v=1", resp.StatusCode, string(body))
	}
	if tunnelSawAuth != "Bearer ssh-tunnel-jwt" {
		t.Fatalf("tunnel auth = %q, want Bearer ssh-tunnel-jwt", tunnelSawAuth)
	}
	// AgentWorks session credentials must NEVER leak to the user's dev server.
	if devServerSawAuth != "" {
		t.Fatalf("dev server received Authorization header %q, must be stripped", devServerSawAuth)
	}
	if resp.Header.Get("X-Frame-Options") != "" {
		t.Fatalf("X-Frame-Options must be stripped for Preview iframe embedding")
	}

	// Second request for the same port reuses the existing local listener.
	fwdReq2 := desktopTestRequest(http.MethodPost, "/api/desktop-connections/ssh/connections/"+connID+"/preview-forward", `{"port":`+strconv.Itoa(devPort)+`}`, "owner")
	fwdReq2 = mux.SetURLVars(fwdReq2, map[string]string{"id": connID})
	fwdRec2 := httptest.NewRecorder()
	api.handleSSHPreviewForward(fwdRec2, fwdReq2)
	var out2 struct {
		LocalPort int `json:"local_port"`
	}
	_ = json.Unmarshal(fwdRec2.Body.Bytes(), &out2)
	if out2.LocalPort != out.LocalPort {
		t.Fatalf("second forward allocated new port %d, want reused %d", out2.LocalPort, out.LocalPort)
	}

	// Cleanup stops the listener.
	stopSSHPreviewForwarders(connID)
	reqCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := http.NewRequestWithContext(reqCtx, http.MethodGet, out.URL, nil); err != nil {
		t.Fatalf("sanity check: %v", err)
	}
}
