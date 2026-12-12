package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// Remote Linux machine join + outbound multiplexed WSS tunnel client + Mac relay auto-discovery (#6756).

type remoteMachineRelayState struct {
	Online        bool
	ServerConnID  string
	MachineID     string
	Name          string
	Version       string
	Sandbox       *sshSandboxStatus
	LastCheckedAt time.Time
}

var (
	remoteMachineRelayMu     sync.RWMutex
	remoteMachineRelayStatus = map[string]remoteMachineRelayState{} // Mac local connID -> live relay state
	remoteMachineSyncLastMu  sync.Mutex
	remoteMachineSyncLast    = map[string]time.Time{} // owner -> last poll time
)

func resetRemoteMachineRelayClientForTest() {
	remoteMachineRelayMu.Lock()
	remoteMachineRelayStatus = map[string]remoteMachineRelayState{}
	remoteMachineRelayMu.Unlock()
	remoteMachineSyncLastMu.Lock()
	remoteMachineSyncLast = map[string]time.Time{}
	remoteMachineSyncLastMu.Unlock()
}

// RunRemoteMachineJoin implements `agent-server machine join --server URL [--name NAME]`.
// Mints a fresh per-join machine_id (safe across cloned AMIs), runs browser-approved PKCE join,
// and saves the resulting company server connection (with RemoteTunnel=true) into the machine's sealed store.
func RunRemoteMachineJoin(ctx context.Context, rawServerURL, machineName string, out io.Writer) error {
	if out == nil {
		out = os.Stdout
	}
	serverURL, err := desktopServerURL(rawServerURL)
	if err != nil {
		return err
	}
	machineID, err := mintRemoteMachineID()
	if err != nil {
		return fmt.Errorf("mint machine_id: %w", err)
	}
	deviceID, err := mintDesktopDeviceID()
	if err != nil {
		deviceID = desktopMachineID()
	}
	name := strings.TrimSpace(machineName)
	if name == "" {
		host, _ := os.Hostname()
		name = sanitizeRemoteMachineName(strings.TrimSuffix(host, ".local"))
	} else {
		name = sanitizeRemoteMachineName(name)
	}
	verifier, err := generateDesktopConnectCode()
	if err != nil {
		return fmt.Errorf("generate PKCE verifier: %w", err)
	}
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	startPayload := map[string]any{
		"machine_id": machineID,
		"device_id":  deviceID,
		"name":       name,
		"kind":       currentMachineKind(),
		"arch":       runtime.GOARCH,
		"version":    strings.TrimSpace(os.Getenv("AGENTWORKS_APP_VERSION")),
		"challenge":  challenge,
	}
	rawStart, _ := json.Marshal(startPayload)
	client := &http.Client{Timeout: 20 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, serverURL.String()+"/api/remote-machines/join/start", bytes.NewReader(rawStart))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("contact company server: %w", err)
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("start join failed (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var started struct {
		JoinCode  string `json:"join_code"`
		UserCode  string `json:"user_code"`
		VerifyURL string `json:"verify_url"`
		ExpiresIn int    `json:"expires_in"`
		Interval  int    `json:"interval"`
	}
	if err := json.Unmarshal(body, &started); err != nil || started.JoinCode == "" || started.VerifyURL == "" {
		return fmt.Errorf("invalid join start response from server")
	}
	fmt.Fprintf(out, "\nOpen this link in your browser to approve %s (%s):\n  %s\n\nConfirm the browser shows code: %s\nWaiting for browser approval...\n",
		name, machineID, started.VerifyURL, started.UserCode)

	interval := time.Duration(started.Interval) * time.Second
	if interval < 2*time.Second {
		interval = 3 * time.Second
	}
	deadline := time.Now().Add(time.Duration(started.ExpiresIn) * time.Second)
	if started.ExpiresIn <= 0 {
		deadline = time.Now().Add(remoteMachineJoinTTL)
	}

	pollPayload, _ := json.Marshal(map[string]string{
		"join_code": started.JoinCode,
		"verifier":  verifier,
	})
	for {
		if time.Now().After(deadline) {
			return errors.New("join timed out waiting for browser approval; run machine join again")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
		pReq, err := http.NewRequestWithContext(ctx, http.MethodPost, serverURL.String()+"/api/remote-machines/join/poll", bytes.NewReader(pollPayload))
		if err != nil {
			return err
		}
		pReq.Header.Set("Content-Type", "application/json")
		pResp, err := client.Do(pReq)
		if err != nil {
			continue
		}
		pBody, _ := io.ReadAll(io.LimitReader(pResp.Body, 1<<20))
		pResp.Body.Close()
		if pResp.StatusCode == http.StatusAccepted {
			continue
		}
		if pResp.StatusCode != http.StatusOK {
			return fmt.Errorf("join poll failed (HTTP %d): %s", pResp.StatusCode, strings.TrimSpace(string(pBody)))
		}
		var approved struct {
			Status     string   `json:"status"`
			Token      string   `json:"token"`
			User       UserInfo `json:"user"`
			ServerName string   `json:"server_name"`
		}
		if err := json.Unmarshal(pBody, &approved); err != nil || approved.Token == "" {
			return fmt.Errorf("invalid join approval response")
		}
		if err := saveJoinedRemoteMachineServer(serverURL.String(), approved.ServerName, approved.Token, approved.User, name); err != nil {
			return fmt.Errorf("save server connection: %w", err)
		}
		fmt.Fprintf(out, "Connected %s (%s) to %s as %s.\n", name, machineID, serverURL.String(), firstNonEmptyTrimmed(approved.User.Email, approved.User.Username, approved.User.ID))
		return nil
	}
}

func saveJoinedRemoteMachineServer(serverOrigin, serverName, token string, user UserInfo, machineName string) error {
	owner := GetDefaultUserID()
	desktopConnectionsMu.Lock()
	defer desktopConnectionsMu.Unlock()
	records, err := readDesktopConnections(owner)
	if err != nil {
		records = nil
	}
	trimmed := strings.TrimRight(strings.TrimSpace(serverOrigin), "/")
	updated := false
	for i := range records {
		if records[i].Kind != desktopConnectionKindSSH && strings.TrimRight(strings.TrimSpace(records[i].Server), "/") == trimmed {
			records[i].Token = token
			records[i].User = user
			records[i].RemoteTunnel = true
			if strings.TrimSpace(serverName) != "" {
				records[i].Name = strings.TrimSpace(serverName)
			}
			updated = true
			break
		}
	}
	if !updated {
		id, err := randomHexToken(12)
		if err != nil {
			return err
		}
		records = append(records, desktopConnection{
			ID:           id,
			Name:         friendlyServerName(serverName, trimmed),
			Server:       trimmed,
			Token:        token,
			User:         user,
			RemoteTunnel: true,
		})
	}
	return writeDesktopConnections(owner, records)
}

func clearRemoteTunnelFlag(owner, connID string) {
	desktopConnectionsMu.Lock()
	defer desktopConnectionsMu.Unlock()
	records, err := readDesktopConnections(owner)
	if err != nil {
		return
	}
	changed := false
	for i := range records {
		if records[i].ID == connID && records[i].RemoteTunnel {
			records[i].RemoteTunnel = false
			changed = true
		}
	}
	if changed {
		_ = writeDesktopConnections(owner, records)
	}
}

// startRemoteMachineTunnels keeps one supervised outbound multiplexed WSS tunnel per saved
// company server connection marked RemoteTunnel=true on a local-mode Linux machine (#6756).
func (api *StreamingAPI) startRemoteMachineTunnels(listenUnixPath string) context.CancelFunc {
	ctx, cancel := context.WithCancel(context.Background())
	if !IsLocalMode() || IsMultiUserMode() || strings.TrimSpace(listenUnixPath) == "" {
		return cancel
	}
	go func() {
		workers := map[string]context.CancelFunc{}
		defer func() {
			for _, stop := range workers {
				stop()
			}
		}()
		for {
			owner := GetDefaultUserID()
			conns, _ := teamServerConnections(owner)
			want := map[string]desktopConnection{}
			for _, c := range conns {
				if c.RemoteTunnel && c.Token != "" && c.Server != "" {
					want[c.ID] = c
				}
			}
			for id, c := range want {
				if workers[id] == nil {
					child, stop := context.WithCancel(ctx)
					workers[id] = stop
					go api.runRemoteMachineTunnelLoop(child, owner, c.ID, listenUnixPath)
				}
			}
			for id, stop := range workers {
				if _, ok := want[id]; !ok {
					stop()
					delete(workers, id)
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(10 * time.Second):
			}
		}
	}()
	return cancel
}

func (api *StreamingAPI) runRemoteMachineTunnelLoop(ctx context.Context, owner, connID, listenUnixPath string) {
	backoff := 2 * time.Second
	for ctx.Err() == nil {
		conn, err := desktopConnectionFor(owner, connID)
		if err != nil || !conn.RemoteTunnel || conn.Token == "" || conn.Server == "" {
			return
		}
		status, err := api.runRemoteMachineTunnelOnce(ctx, owner, conn, listenUnixPath)
		if status == http.StatusUnauthorized {
			log.Printf("[REMOTE_MACHINE] event=tunnel_revoked connection=%s reason=unauthorized", connID)
			clearRemoteTunnelFlag(owner, connID)
			return
		}
		if ctx.Err() != nil {
			return
		}
		log.Printf("[REMOTE_MACHINE] event=tunnel_retry connection=%s backoff_s=%d err=%v", connID, int(backoff.Seconds()), err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
			if backoff > 30*time.Second {
				backoff = 30 * time.Second
			}
		}
	}
}

func (api *StreamingAPI) runRemoteMachineTunnelOnce(ctx context.Context, owner string, conn desktopConnection, listenUnixPath string) (int, error) {
	u, err := url.Parse(strings.TrimRight(conn.Server, "/"))
	if err != nil {
		return 0, err
	}
	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	}
	u.Path = "/api/remote-machines/tunnel"
	machineID := remoteMachineID()
	if !validRemoteMachineID(machineID) {
		return 0, errors.New("machine_id unavailable")
	}
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+conn.Token)
	headers.Set("X-AgentWorks-Machine-ID", machineID)
	if devID := desktopMachineID(); devID != "" {
		headers.Set("X-AgentWorks-Device-ID", devID)
	}
	headers.Set("X-AgentWorks-Machine-Name", desktopMachineDisplayName())
	headers.Set("X-AgentWorks-Machine-Kind", currentMachineKind())
	headers.Set("X-AgentWorks-Machine-Arch", runtime.GOARCH)
	if ver := strings.TrimSpace(os.Getenv("AGENTWORKS_APP_VERSION")); ver != "" {
		headers.Set("X-AgentWorks-Machine-Version", ver)
	}
	dialer := websocket.Dialer{HandshakeTimeout: 15 * time.Second}
	ws, resp, err := dialer.DialContext(ctx, u.String(), headers)
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
			if resp.Body != nil {
				resp.Body.Close()
			}
		}
		return status, err
	}
	if resp != nil {
		keepRenewedDesktopToken(owner, conn, resp.Header)
	}
	mux := newWSStreamMux(ws, false)
	defer mux.Close()

	// Forward every accepted mux stream into this machine's own 0600 Unix socket with a local session JWT.
	var tokenMu sync.Mutex
	var localJWT string
	getLocalJWT := func(forceRefresh bool) string {
		tokenMu.Lock()
		defer tokenMu.Unlock()
		if localJWT != "" && !forceRefresh {
			return localJWT
		}
		tCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if tok, _, err := loginOverSSHUnixSocket(tCtx, listenUnixPath); err == nil && tok != "" {
			localJWT = tok
		}
		return localJWT
	}
	unixTransport := &http.Transport{
		DialContext: func(dctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(dctx, "unix", listenUnixPath)
		},
		ResponseHeaderTimeout: 0,
	}
	unixTarget, _ := url.Parse("http://unix")
	proxy := &httputil.ReverseProxy{
		Transport:     unixTransport,
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(unixTarget)
			pr.Out.Host = "unix"
			if tok := getLocalJWT(false); tok != "" {
				pr.Out.Header.Set("Authorization", "Bearer "+tok)
			}
		},
		ModifyResponse: func(r *http.Response) error {
			if r.StatusCode == http.StatusUnauthorized {
				go getLocalJWT(true)
			}
			return nil
		},
	}
	srv := &http.Server{Handler: proxy}
	go func() {
		select {
		case <-ctx.Done():
			_ = mux.Close()
		case <-mux.Done():
		}
		_ = srv.Close()
	}()
	log.Printf("[REMOTE_MACHINE] event=outbound_tunnel_connected device=%s server=%s", machineID, conn.Name)
	_ = srv.Serve(mux.Listener())
	unixTransport.CloseIdleConnections()
	return http.StatusOK, nil
}

// POST /api/machine/restart — socket-authenticated self-restart on a remote Linux box so
// Restart works over server relay without SSH (#6756).
func (api *StreamingAPI) handleMachineSelfRestart(w http.ResponseWriter, r *http.Request) {
	if !IsLocalMode() || IsMultiUserMode() || !isUnixSocketRequest(r) {
		http.Error(w, `{"error":"Machine self-restart is only available over the machine's private socket."}`, http.StatusForbidden)
		return
	}
	log.Printf("[SSH_MACHINE_RESTART] event=self_restart_requested device=%s", remoteMachineID())
	desktopJSON(w, map[string]any{"ok": true, "restarting": true})
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	go func() {
		time.Sleep(300 * time.Millisecond)
		if _, err := exec.LookPath("systemctl"); err == nil {
			_ = exec.Command("systemctl", "--user", "restart", "agentworks-agent.service").Run()
		}
	}()
}

// syncServerRelayedMachines polls GET /api/remote-machines on every linked company server
// and registers/updates remote machines on the Mac (reusing existing connection_id when
// machine_id matches an SSH machine, or creating a transport="server" entry otherwise, #6756).
func syncServerRelayedMachines(ctx context.Context, owner string, force bool) {
	if !IsLocalMode() || owner == "" {
		return
	}
	remoteMachineSyncLastMu.Lock()
	if !force && time.Since(remoteMachineSyncLast[owner]) < 15*time.Second {
		remoteMachineSyncLastMu.Unlock()
		return
	}
	remoteMachineSyncLast[owner] = time.Now()
	remoteMachineSyncLastMu.Unlock()

	servers, err := teamServerConnections(owner)
	if err != nil || len(servers) == 0 {
		return
	}
	for _, srv := range servers {
		if srv.Server == "" || srv.Token == "" {
			continue
		}
		reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, strings.TrimRight(srv.Server, "/")+"/api/remote-machines", nil)
		if err != nil {
			cancel()
			continue
		}
		resp, err := desktopServerDo(crewTeamHTTPClient(reqCtx), owner, srv, req)
		if err != nil {
			cancel()
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		cancel()
		if resp.StatusCode != http.StatusOK {
			continue
		}
		var list struct {
			Machines []remoteMachineView `json:"machines"`
		}
		if json.Unmarshal(body, &list) != nil {
			continue
		}
		applyDiscoveredRemoteMachines(owner, srv.ID, list.Machines)
	}
}

func applyDiscoveredRemoteMachines(owner, serverConnID string, machines []remoteMachineView) {
	desktopConnectionsMu.Lock()
	records, err := readDesktopConnections(owner)
	if err != nil {
		desktopConnectionsMu.Unlock()
		return
	}
	changed := false
	seen := map[string]bool{}
	liveUpdates := map[string]remoteMachineRelayState{}
	for _, m := range machines {
		if !validRemoteMachineID(m.MachineID) {
			continue
		}
		idx := findDesktopConnectionByMachineID(records, m.MachineID)
		var connID string
		if idx >= 0 {
			connID = records[idx].ID
			if records[idx].RelayServerID != serverConnID {
				records[idx].RelayServerID = serverConnID
				changed = true
			}
			if devID := strings.TrimSpace(m.DeviceID); devID != "" && records[idx].RelayDeviceID != devID {
				records[idx].RelayDeviceID = devID
				changed = true
			}
			if m.Sandbox != nil && records[idx].Sandbox == nil {
				records[idx].Sandbox = m.Sandbox
				changed = true
			}
			if strings.TrimSpace(records[idx].Name) == "" && strings.TrimSpace(m.Name) != "" {
				records[idx].Name = strings.TrimSpace(m.Name)
				changed = true
			}
		} else {
			newID, err := randomHexToken(12)
			if err != nil {
				continue
			}
			connID = newID
			records = append(records, desktopConnection{
				ID:            connID,
				Name:          sanitizeRemoteMachineName(m.Name),
				Server:        sshTunnelOrigin(connID),
				Kind:          desktopConnectionKindSSH,
				MachineID:     m.MachineID,
				RelayDeviceID: strings.TrimSpace(m.DeviceID),
				Transport:     remoteMachineTransportServer,
				RelayServerID: serverConnID,
				Sandbox:       m.Sandbox,
			})
			changed = true
			log.Printf("[REMOTE_MACHINE] event=mac_discovered connection=%s machine=%s relay_server=%s", connID, m.MachineID, serverConnID)
		}
		seen[connID] = true
		liveUpdates[connID] = remoteMachineRelayState{
			Online:        m.Online,
			ServerConnID:  serverConnID,
			MachineID:     m.MachineID,
			Name:          m.Name,
			Version:       m.Version,
			Sandbox:       m.Sandbox,
			LastCheckedAt: time.Now(),
		}
	}
	if changed {
		_ = writeDesktopConnections(owner, records)
	}
	desktopConnectionsMu.Unlock()

	remoteMachineRelayMu.Lock()
	for id, st := range remoteMachineRelayStatus {
		if st.ServerConnID == serverConnID && !seen[id] {
			delete(remoteMachineRelayStatus, id)
		}
	}
	for id, st := range liveUpdates {
		remoteMachineRelayStatus[id] = st
	}
	remoteMachineRelayMu.Unlock()
}

func remoteMachineRelayStatusFor(connID string) (remoteMachineRelayState, bool) {
	remoteMachineRelayMu.RLock()
	st, ok := remoteMachineRelayStatus[connID]
	remoteMachineRelayMu.RUnlock()
	return st, ok
}

// resolveRemoteMachineRelay decides whether a Mac's request to a remote machine should route
// through the company server's outbound tunnel proxy instead of Direct SSH (#6756).
// Prefers Direct SSH whenever active; uses Server Relay for relay-only machines (SSH==nil)
// or as automatic fallback when Direct SSH is offline and the server relay is online.
func resolveRemoteMachineRelay(owner string, c desktopConnection) (desktopConnection, string, bool) {
	if c.Kind != desktopConnectionKindSSH || !validRemoteMachineID(c.MachineID) || strings.TrimSpace(c.RelayServerID) == "" {
		return desktopConnection{}, "", false
	}
	if c.SSH != nil && sshTunnels.ActiveSocket(c.ID) != "" {
		return desktopConnection{}, "", false
	}
	if c.SSH != nil {
		// Dual-transport machine: fall back to server relay only when server relay is known online.
		if st, ok := remoteMachineRelayStatusFor(c.ID); !ok || !st.Online {
			return desktopConnection{}, "", false
		}
	}
	srvConn, err := desktopConnectionFor(owner, c.RelayServerID)
	if err != nil || srvConn.Kind == desktopConnectionKindSSH || srvConn.Server == "" || srvConn.Token == "" {
		return desktopConnection{}, "", false
	}
	return srvConn, c.MachineID, true
}
