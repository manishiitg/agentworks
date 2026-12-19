package server

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestBuildSSHTunnelArgsAndID(t *testing.T) {
	id := sshConnectionID("owner", "devbox", 0)
	if !regexp.MustCompile(`^[a-f0-9]{32}$`).MatchString(id) {
		t.Fatalf("sshConnectionID = %q, must be 32 lowercase hex chars", id)
	}

	localSock := "/tmp/aw-ssh-tunnels/t-1234.sock"
	args := buildSSHTunnelArgs(desktopSSHConfig{
		Target:     "devbox",
		Port:       2299,
		RemoteUser: "agentworks",
		RemoteHome: "/home/agentworks",
	}, localSock, "/tmp/ctrl.sock")

	mustContainPairs := [][2]string{
		{"-o", "ExitOnForwardFailure=yes"},
		{"-o", "ServerAliveInterval=10"},
		{"-o", "ServerAliveCountMax=2"},
		{"-o", "BatchMode=yes"},
		{"-o", "StrictHostKeyChecking=yes"},
		{"-o", "ControlPath=/tmp/ctrl.sock"},
		{"-p", "2299"},
		{"-l", "agentworks"},
		{"-L", localSock + ":/home/agentworks/.local/share/agentworks/run/agent.sock"},
		{"--", "devbox"},
	}
	for _, pair := range mustContainPairs {
		found := false
		for i := 0; i < len(args)-1; i++ {
			if args[i] == pair[0] && args[i+1] == pair[1] {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("args %v missing pair %v", args, pair)
		}
	}
	// S2: never forward to a loopback TCP port on the Mac.
	for _, a := range args {
		if strings.Contains(a, "127.0.0.1:") {
			t.Fatalf("buildSSHTunnelArgs must forward to a local Unix socket, not loopback TCP: %v", args)
		}
	}

	// When target already has user@host, do not pass duplicate -l flag.
	argsWithUser := buildSSHTunnelArgs(desktopSSHConfig{
		Target:     "ubuntu@example.com",
		RemoteUser: "ubuntu",
		RemoteSock: "/home/ubuntu/.local/share/agentworks/run/agent.sock",
	}, localSock, "")
	if slices.Contains(argsWithUser, "-l") {
		t.Errorf("argsWithUser %v should not contain -l when target already specifies user@", argsWithUser)
	}
	if slices.Contains(argsWithUser, "-i") {
		t.Errorf("without a chosen key file ssh uses the Mac's usual keys: %v", argsWithUser)
	}
	if !slices.Contains(argsWithUser, "ControlPath=none") || !slices.Contains(argsWithUser, "ControlMaster=no") {
		t.Errorf("without explicit ControlMaster socket, tunnel args must force ControlPath=none and ControlMaster=no: %v", argsWithUser)
	}

	// #6304: a machine saved with a key file reconnects with exactly that key, before the target.
	withKey := buildSSHTunnelArgs(desktopSSHConfig{Target: "ubuntu@example.com", IdentityFile: "/Users/owner/keys/server.pem"}, localSock, "")
	keyAt, targetAt := slices.Index(withKey, "-i"), slices.Index(withKey, "--")
	if keyAt < 0 || withKey[keyAt+1] != "/Users/owner/keys/server.pem" || !slices.Contains(withKey, "IdentitiesOnly=yes") || keyAt > targetAt {
		t.Fatalf("tunnel must use the saved key file: %v", withKey)
	}
}

func TestSSHControlSocketPathIncludesUser(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_DIR", t.TempDir())

	// Root -> non-root handoff on an SSH config alias must not share a ControlMaster.
	rootAlias := sshControlSocketPath("my-vps", 22, "")
	handoffAlias := sshControlSocketPath("my-vps", 22, "agentworks")
	if rootAlias == handoffAlias {
		t.Fatalf("ControlMaster path collided across users on alias: %q == %q", rootAlias, handoffAlias)
	}

	// Explicit user@host targets must also stay distinct.
	rootExplicit := sshControlSocketPath("root@example.com", 22, "")
	userExplicit := sshControlSocketPath("agentworks@example.com", 22, "")
	if rootExplicit == userExplicit {
		t.Fatalf("ControlMaster path collided across explicit users: %q == %q", rootExplicit, userExplicit)
	}

	// ControlMaster directory must be 0700.
	info, err := os.Stat(filepath.Dir(rootAlias))
	if err != nil {
		t.Fatalf("stat control dir: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0700 {
		t.Fatalf("control dir perm = %o, want 0700", perm)
	}
}

func TestSummarizeSSHStderr(t *testing.T) {
	cases := []struct {
		stderr string
		want   string
	}{
		{"REMOTE HOST IDENTIFICATION HAS CHANGED!", "Host key changed"},
		{"Host key verification failed.", "not in your known_hosts"},
		{"Permission denied (publickey,password).", "SSH authentication was refused"},
		{"ssh: Could not resolve hostname nope.example: nodename", "Could not resolve"},
		// Owner 8 Dec: a timeout must say what to check, not only that it timed out.
		{"ssh: connect to host 203.0.113.10 port 22: Operation timed out", "Check the address and port"},
		{"ssh: connect to host 203.0.113.10 port 22: Can't assign requested address", "network address changed"},
		{"channel 2: open failed: connect failed: No such file or directory", "not listening on its Unix socket"},
		// Live setup failure: systemctl's progress line came first and was shown instead of the reason.
		{"Created symlink /home/u/.config/systemd/user/default.target.wants/x.service → /home/u/x.service.\nAgentWorks did not start within 60 seconds.", "did not start within 60 seconds"},
	}
	for _, tc := range cases {
		got := summarizeSSHStderr(tc.stderr, nil)
		if !strings.Contains(got, tc.want) {
			t.Errorf("summarizeSSHStderr(%q) = %q, want substring %q", tc.stderr, got, tc.want)
		}
	}
}

func TestLoginAndDialOverSSHUnixSocket(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "aw-ssh-test-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatalf("Chmod dir: %v", err)
	}
	sockPath := filepath.Join(dir, "t.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("Listen unix: %v", err)
	}
	defer ln.Close()
	if err := os.Chmod(sockPath, 0600); err != nil {
		t.Fatalf("Chmod sock: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/auth/login", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"token": "ssh-session-jwt-123",
			"user":  map[string]string{"id": "default", "username": "devuser"},
		})
	})
	mux.HandleFunc("/api/ping", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ssh-session-jwt-123" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte("pong"))
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	// 1. Direct login over the 0600 Mac Unix socket.
	token, user, err := loginOverSSHUnixSocket(context.Background(), sockPath)
	if err != nil {
		t.Fatalf("loginOverSSHUnixSocket: %v", err)
	}
	if token != "ssh-session-jwt-123" || user.Username != "devuser" {
		t.Fatalf("got token=%q user=%+v", token, user)
	}

	// 2. Virtual-host DialContext routes ssh-<id>.agentworks.invalid to the Unix socket
	//    and resolveSSHConnection supplies the in-memory token without persisting it on disk.
	connID := "aabbccdd11223344aabbccdd11223344"
	entry := &sshTunnelEntry{
		id:           connID,
		localSock:    sockPath,
		sessionToken: token,
		state:        "online",
		readyCh:      make(chan struct{}),
	}
	sshTunnels.mu.Lock()
	sshTunnels.entries[connID] = entry
	sshTunnels.mu.Unlock()
	t.Cleanup(func() {
		sshTunnels.mu.Lock()
		delete(sshTunnels.entries, connID)
		sshTunnels.mu.Unlock()
	})

	resolved := resolveSSHConnection("default", desktopConnection{
		ID:   connID,
		Kind: desktopConnectionKindSSH,
		SSH:  &desktopSSHConfig{Target: "dev@example.com"},
		// Persisted Token intentionally empty (S2).
	})
	if resolved.Server != sshTunnelOrigin(connID) {
		t.Fatalf("resolved.Server = %q, want %q", resolved.Server, sshTunnelOrigin(connID))
	}
	if resolved.Token != "ssh-session-jwt-123" {
		t.Fatalf("resolved.Token = %q, want in-memory jwt", resolved.Token)
	}

	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			DialContext: sshAwareDialContext(nil),
		},
	}
	req, _ := http.NewRequest(http.MethodGet, resolved.Server+"/api/ping", nil)
	req.Header.Set("Authorization", "Bearer "+resolved.Token)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET over sshAwareDialContext: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ping status = %d, want 200", resp.StatusCode)
	}

	// 3. Offline SSH tunnel must fail closed without touching DNS.
	offlineReq, _ := http.NewRequest(http.MethodGet, sshTunnelOrigin("00000000000000000000000000000000")+"/api/ping", nil)
	if _, err := client.Do(offlineReq); err == nil || !strings.Contains(err.Error(), "SSH tunnel is offline") {
		t.Fatalf("offline SSH dial err = %v, want 'SSH tunnel is offline'", err)
	}
}

// Regression test for #6360: background helpers (agent directory, notification
// relay) read persisted desktopConnection records where SSH Token == "". They
// must resolve the in-memory SSH token, keep renewed tokens in memory only,
// clear the in-memory token on 401, and never send empty "Bearer ".
func TestSSHBackgroundHelpersUseInMemoryToken(t *testing.T) {
	dir := t.TempDir()
	sockPath := filepath.Join(dir, "s.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("net.Listen(unix): %v", err)
	}
	defer ln.Close()
	_ = os.Chmod(sockPath, 0600)

	mux := http.NewServeMux()
	mux.HandleFunc("/api/ok", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ssh-jwt-1" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set(renewedTokenHeader, "ssh-jwt-2")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	mux.HandleFunc("/api/expire", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"expired"}`, http.StatusUnauthorized)
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	connID := "11223344aabbccdd11223344aabbccdd"
	sshTunnels.mu.Lock()
	sshTunnels.entries[connID] = &sshTunnelEntry{
		id:           connID,
		localSock:    sockPath,
		sessionToken: "ssh-jwt-1",
		state:        "online",
		readyCh:      make(chan struct{}),
	}
	sshTunnels.mu.Unlock()
	t.Cleanup(func() {
		sshTunnels.mu.Lock()
		delete(sshTunnels.entries, connID)
		sshTunnels.mu.Unlock()
	})

	// Persisted SSH record has empty Token on disk (S2).
	persisted := desktopConnection{
		ID:   connID,
		Kind: desktopConnectionKindSSH,
		SSH:  &desktopSSHConfig{Target: "dev@example.com"},
	}

	resp, err := crewTeamRemoteDo(context.Background(), "default", persisted, http.MethodGet, "/api/ok", "application/json", nil)
	if err != nil {
		t.Fatalf("crewTeamRemoteDo(/api/ok): %v", err)
	}
	resp.Body.Close()
	if got := sshTunnels.SessionToken(connID); got != "ssh-jwt-2" {
		t.Fatalf("renewed SSH token in memory = %q, want ssh-jwt-2", got)
	}

	// On 401, clear the stale in-memory SSH token so the next call refreshes it.
	if _, err := crewTeamRemoteDo(context.Background(), "default", persisted, http.MethodGet, "/api/expire", "application/json", nil); err == nil {
		t.Fatal("expected 401 error from /api/expire")
	}
	if got := sshTunnels.SessionToken(connID); got != "" {
		t.Fatalf("after 401, SSH token in memory = %q, want empty", got)
	}

	// saveRenewedDesktopToken must keep SSH tokens in memory only and never fail.
	if err := saveRenewedDesktopToken("default", persisted, "ssh-jwt-3"); err != nil {
		t.Fatalf("saveRenewedDesktopToken(ssh): %v", err)
	}
	if got := sshTunnels.SessionToken(connID); got != "ssh-jwt-3" {
		t.Fatalf("saveRenewedDesktopToken in-memory token = %q, want ssh-jwt-3", got)
	}

	// When an SSH tunnel is offline with no token, crewTeamRemoteDo returns a transport error instead of sending "Bearer ".
	offline := desktopConnection{
		ID:   "ffffffff00000000ffffffff00000000",
		Kind: desktopConnectionKindSSH,
		SSH:  &desktopSSHConfig{Target: "dev@example.com"},
	}
	sshTunnels.mu.Lock()
	sshTunnels.entries[offline.ID] = &sshTunnelEntry{id: offline.ID, state: "reconnecting", readyCh: make(chan struct{})}
	sshTunnels.mu.Unlock()
	t.Cleanup(func() {
		sshTunnels.mu.Lock()
		delete(sshTunnels.entries, offline.ID)
		sshTunnels.mu.Unlock()
	})
	if _, err := crewTeamRemoteDo(context.Background(), "default", offline, http.MethodGet, "/api/ok", "application/json", nil); err == nil {
		t.Fatal("expected error for offline SSH tunnel with empty token")
	}
}

func TestDesktopConnectionForResolvesSSHOutsideLockAndTeamServerConnectionsSkipsSSH(t *testing.T) {
	desktopTestEnvironment(t)
	owner := "default"
	sshID := "aabbccdd11223344aabbccdd11223344"
	serverID := "55667788112233445566778811223344"
	if err := writeDesktopConnections(owner, []desktopConnection{
		{ID: serverID, Name: "Company", Server: "https://team.example.com", Token: "srv-jwt"},
		{ID: sshID, Name: "devbox", Kind: desktopConnectionKindSSH, SSH: &desktopSSHConfig{Target: "dev@example.com"}},
	}); err != nil {
		t.Fatal(err)
	}

	// B6: teamServerConnections skips single-user SSH machines.
	teamConns, err := teamServerConnections(owner)
	if err != nil {
		t.Fatalf("teamServerConnections: %v", err)
	}
	if len(teamConns) != 1 || teamConns[0].ID != serverID {
		t.Fatalf("teamServerConnections = %+v, want only %s", teamConns, serverID)
	}

	// S4: a slow SSH connection refreshing its token over Unix socket inside resolveSSHConnection
	// must NOT hold desktopConnectionsMu while waiting (up to 5s).
	sockDir, err := os.MkdirTemp("/tmp", "aw-ssh-s4-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "t.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	_ = os.Chmod(sockPath, 0600)

	inRefresh := make(chan struct{}, 1)
	releaseRefresh := make(chan struct{})
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case inRefresh <- struct{}{}:
		default:
		}
		<-releaseRefresh
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"token":"ssh-live-jwt","user":{"id":"default","username":"default"}}`))
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	sshTunnels.mu.Lock()
	sshTunnels.entries[sshID] = &sshTunnelEntry{
		id:           sshID,
		localSock:    sockPath,
		sessionToken: "",
		state:        "online",
		readyCh:      make(chan struct{}),
	}
	sshTunnels.mu.Unlock()
	t.Cleanup(func() {
		sshTunnels.mu.Lock()
		delete(sshTunnels.entries, sshID)
		sshTunnels.mu.Unlock()
	})

	done := make(chan desktopConnection, 1)
	go func() {
		c, _ := desktopConnectionFor(owner, sshID)
		done <- c
	}()

	select {
	case <-inRefresh:
	case <-time.After(2 * time.Second):
		close(releaseRefresh)
		t.Fatal("resolveSSHConnection did not reach RefreshToken over Unix socket")
	}

	// Another caller must be able to read the server connection immediately without waiting on sshID.
	lookupDone := make(chan error, 1)
	go func() {
		_, err := desktopConnectionFor(owner, serverID)
		lookupDone <- err
	}()
	select {
	case err := <-lookupDone:
		if err != nil {
			close(releaseRefresh)
			t.Fatalf("concurrent desktopConnectionFor(server) failed: %v", err)
		}
	case <-time.After(1 * time.Second):
		close(releaseRefresh)
		t.Fatal("desktopConnectionFor(server) stalled on desktopConnectionsMu while SSH tunnel refreshed token")
	}

	close(releaseRefresh)
	select {
	case c := <-done:
		if c.Token != "ssh-live-jwt" {
			t.Fatalf("resolved SSH token = %q, want ssh-live-jwt", c.Token)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("desktopConnectionFor(ssh) did not return after releaseRefresh closed")
	}
}

func TestSSHTunnelReadinessRejectsHungForwardAndFixesWakeProbeLeak(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_DIR", t.TempDir())

	origProbeTimeout := sshHealthProbeTimeout
	origWaitBudget := sshHealthWaitBudget
	origRetry := sshHealthRetryInterval
	origLoginTimeout := sshLoginAttemptTimeout
	origCompanyDo := sshCompanySetupDo
	sshHealthProbeTimeout = 150 * time.Millisecond
	sshHealthWaitBudget = 350 * time.Millisecond
	sshHealthRetryInterval = 40 * time.Millisecond
	sshLoginAttemptTimeout = 300 * time.Millisecond
	sshCompanySetupDo = func(context.Context, string, desktopConnection, string, string, string, io.Reader) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	}
	t.Cleanup(func() {
		sshHealthProbeTimeout = origProbeTimeout
		sshHealthWaitBudget = origWaitBudget
		sshHealthRetryInterval = origRetry
		sshLoginAttemptTimeout = origLoginTimeout
		sshCompanySetupDo = origCompanyDo
	})

	// Part 1: Hung/half-open forwarded Unix socket (accepts TCP/Unix dials, never sends HTTP bytes).
	// Must fail health check quickly, NEVER call markReady, keep ActiveSocket empty, and log reason=health_timeout.
	hungDir, err := os.MkdirTemp("/tmp", "aw-ssh-hung-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(hungDir) })
	hungSock := filepath.Join(hungDir, "hung.sock")
	hungLn, err := net.Listen("unix", hungSock)
	if err != nil {
		t.Fatalf("Listen hung unix: %v", err)
	}
	hungClose := make(chan struct{})
	go func() {
		for {
			conn, aerr := hungLn.Accept()
			if aerr != nil {
				return
			}
			go func(c net.Conn) {
				<-hungClose
				_ = c.Close()
			}(conn)
		}
	}()
	t.Cleanup(func() {
		close(hungClose)
		_ = hungLn.Close()
	})

	spawnFile := filepath.Join(t.TempDir(), "spawns.log")
	fakeSSH := filepath.Join(t.TempDir(), "fake-ssh.sh")
	script := `#!/bin/sh
echo "spawn" >> "$TEST_SPAWN_LOG"
LOCAL_SOCK=""
while [ $# -gt 0 ]; do
  if [ "$1" = "-L" ]; then
    shift
    LOCAL_SOCK="${1%%:*}"
  fi
  shift
done
if [ -n "$LOCAL_SOCK" ] && [ -n "$TEST_REAL_SOCK" ]; then
  ln -sf "$TEST_REAL_SOCK" "$LOCAL_SOCK"
fi
trap 'exit 0' TERM INT
while true; do sleep 1; done
`
	if err := os.WriteFile(fakeSSH, []byte(script), 0700); err != nil {
		t.Fatalf("write fake ssh: %v", err)
	}
	t.Setenv("TEST_SPAWN_LOG", spawnFile)
	t.Setenv("TEST_REAL_SOCK", hungSock)

	var buf sshPerfLogBuffer
	prevOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prevOut) })

	hungID := "aa11bb22cc33dd44ee55ff6677889900"
	sshVersionChecked.Store(hungID, "test")
	sshSandboxProbed.Store(hungID, true)
	t.Cleanup(func() {
		sshVersionChecked.Delete(hungID)
		sshSandboxProbed.Delete(hungID)
	})

	mgr := newSSHTunnelManager()
	mgr.sshBin = func() string { return fakeSSH }
	t.Cleanup(func() { mgr.StopAll() })

	mgr.EnsureStarted("owner", desktopConnection{
		ID:   hungID,
		Kind: desktopConnectionKindSSH,
		SSH:  &desktopSSHConfig{Target: "hung-box", RemoteSock: "/home/u/agent.sock"},
	})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(buf.String(), "[SSH_TUNNEL] event=tunnel_connect_failed") {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if gotSock := mgr.ActiveSocket(hungID); gotSock != "" {
		t.Fatalf("hung tunnel must not expose ActiveSocket, got %q", gotSock)
	}
	hungLogs := buf.String()
	if !strings.Contains(hungLogs, "event=tunnel_login_warn connection="+hungID+" reason=health_timeout") {
		t.Fatalf("expected health_timeout tunnel_login_warn, got:\n%s", hungLogs)
	}
	if strings.Contains(hungLogs, "event=tunnel_ready connection="+hungID) {
		t.Fatalf("hung tunnel must never log tunnel_ready:\n%s", hungLogs)
	}
	mgr.Stop(hungID)

	// Part 2: Healthy tunnel + wake probes (nudgeCh) must NOT respawn or leak ssh;
	// an unhealthy wake probe must recycle and spawn a fresh ssh immediately.
	var healthFail atomic.Bool
	remoteMux := http.NewServeMux()
	remoteMux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		if healthFail.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	remoteMux.HandleFunc("/api/auth/login", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"token": "ssh-wake-jwt",
			"user":  map[string]string{"id": "default", "username": "devuser"},
		})
	})
	liveSock := startFakeSSHUnixServer(t, remoteMux)
	liveSpawnFile := filepath.Join(t.TempDir(), "live-spawns.log")
	t.Setenv("TEST_SPAWN_LOG", liveSpawnFile)
	t.Setenv("TEST_REAL_SOCK", liveSock)

	liveID := "1122334455667788aabbccddeeff0011"
	sshVersionChecked.Store(liveID, "test")
	sshSandboxProbed.Store(liveID, true)
	t.Cleanup(func() {
		sshVersionChecked.Delete(liveID)
		sshSandboxProbed.Delete(liveID)
	})

	countSpawns := func() int {
		raw, rerr := os.ReadFile(liveSpawnFile)
		if rerr != nil {
			return 0
		}
		return strings.Count(string(raw), "spawn")
	}

	entry := mgr.EnsureStarted("owner", desktopConnection{
		ID:   liveID,
		Kind: desktopConnectionKindSSH,
		SSH:  &desktopSSHConfig{Target: "live-box", RemoteSock: "/home/u/agent.sock"},
	})
	waitCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := mgr.WaitReady(waitCtx, liveID); err != nil {
		t.Fatalf("WaitReady(live): %v\nlogs:\n%s", err, buf.String())
	}
	if spawns := countSpawns(); spawns != 1 {
		t.Fatalf("initial spawns = %d, want 1", spawns)
	}

	// Send two wake nudges while healthy: must log wake_probe_ok twice and stay at 1 ssh process.
	for i := 1; i <= 2; i++ {
		entry.nudgeCh <- struct{}{}
		waitDeadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(waitDeadline) {
			if strings.Count(buf.String(), "event=wake_probe_ok connection="+liveID) >= i {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	if got := strings.Count(buf.String(), "event=wake_probe_ok connection="+liveID); got != 2 {
		t.Fatalf("wake_probe_ok count = %d, want 2\nlogs:\n%s", got, buf.String())
	}
	if spawns := countSpawns(); spawns != 1 {
		t.Fatalf("healthy wake probes must not respawn ssh, spawns = %d", spawns)
	}

	// Now fail /api/health, send a wake nudge -> must recycle once and spawn a fresh ssh immediately.
	healthFail.Store(true)
	entry.nudgeCh <- struct{}{}
	recycleDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(recycleDeadline) {
		if strings.Contains(buf.String(), "event=tunnel_recycled connection="+liveID) && countSpawns() >= 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(buf.String(), "event=tunnel_recycled connection="+liveID) || !strings.Contains(buf.String(), "reason=wake_probe_failed") {
		t.Fatalf("expected tunnel_recycled wake_probe_failed log:\n%s", buf.String())
	}
	if spawns := countSpawns(); spawns < 2 {
		t.Fatalf("unhealthy wake probe must spawn fresh ssh, spawns = %d", spawns)
	}
}

func TestSSHTunnelProxyFailureRecyclesDeadTunnelAndDedupesBursts(t *testing.T) {
	oldProbe, oldMax, oldBudget, oldRetry, oldCooldown := sshHealthProbeTimeout, sshHealthProbeMaxTimeout, sshHealthWaitBudget, sshHealthRetryInterval, sshProxyNudgeCooldown
	sshHealthProbeTimeout = 150 * time.Millisecond
	sshHealthProbeMaxTimeout = 300 * time.Millisecond
	sshHealthWaitBudget = 450 * time.Millisecond
	sshHealthRetryInterval = 30 * time.Millisecond
	sshProxyNudgeCooldown = 200 * time.Millisecond
	t.Cleanup(func() {
		sshHealthProbeTimeout, sshHealthProbeMaxTimeout, sshHealthWaitBudget, sshHealthRetryInterval, sshProxyNudgeCooldown = oldProbe, oldMax, oldBudget, oldRetry, oldCooldown
	})

	var healthFail atomic.Bool
	remoteMux := http.NewServeMux()
	remoteMux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		if healthFail.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	remoteMux.HandleFunc("/api/auth/login", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"token": "ssh-proxy-jwt",
			"user":  map[string]string{"id": "default", "username": "devuser"},
		})
	})
	liveSock := startFakeSSHUnixServer(t, remoteMux)
	spawnFile := filepath.Join(t.TempDir(), "proxy-spawns.log")
	fakeSSH := filepath.Join(t.TempDir(), "fake-ssh-proxy.sh")
	script := `#!/bin/sh
echo "spawn" >> "$TEST_SPAWN_LOG"
LOCAL_SOCK=""
while [ $# -gt 0 ]; do
  if [ "$1" = "-L" ]; then
    shift
    LOCAL_SOCK="${1%%:*}"
  fi
  shift
done
if [ -n "$LOCAL_SOCK" ] && [ -n "$TEST_REAL_SOCK" ]; then
  ln -sf "$TEST_REAL_SOCK" "$LOCAL_SOCK"
fi
trap 'exit 0' TERM INT
while true; do sleep 1; done
`
	if err := os.WriteFile(fakeSSH, []byte(script), 0700); err != nil {
		t.Fatalf("write fake ssh: %v", err)
	}
	t.Setenv("TEST_SPAWN_LOG", spawnFile)
	t.Setenv("TEST_REAL_SOCK", liveSock)

	var buf sshPerfLogBuffer
	prevOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prevOut) })

	connID := "2233445566778899aabbccddeeff0022"
	sshVersionChecked.Store(connID, "test")
	sshSandboxProbed.Store(connID, true)
	t.Cleanup(func() {
		sshVersionChecked.Delete(connID)
		sshSandboxProbed.Delete(connID)
	})

	mgr := newSSHTunnelManager()
	mgr.sshBin = func() string { return fakeSSH }
	t.Cleanup(func() { mgr.StopAll() })

	mgr.EnsureStarted("owner", desktopConnection{
		ID:   connID,
		Kind: desktopConnectionKindSSH,
		SSH:  &desktopSSHConfig{Target: "proxy-box", RemoteSock: "/home/u/agent.sock"},
	})
	waitCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := mgr.WaitReady(waitCtx, connID); err != nil {
		t.Fatalf("WaitReady: %v\nlogs:\n%s", err, buf.String())
	}

	// Burst of two proxy failures while healthy -> first nudges, second deduped; stays at 1 spawn.
	if !mgr.NotifyProxyFailure(connID, "proxy_failure") {
		t.Fatal("first NotifyProxyFailure = false, want true")
	}
	if mgr.NotifyProxyFailure(connID, "proxy_failure") {
		t.Fatal("second NotifyProxyFailure within cooldown = true, want false")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(buf.String(), "event=wake_probe_ok connection="+connID+" trigger=proxy_failure") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(buf.String(), "event=wake_probe_ok connection="+connID+" trigger=proxy_failure") {
		t.Fatalf("expected healthy proxy_failure probe ok:\n%s", buf.String())
	}

	// Wait past cooldown, break health, notify proxy failure -> must recycle immediately.
	time.Sleep(220 * time.Millisecond)
	healthFail.Store(true)
	if !mgr.NotifyProxyFailure(connID, "proxy_failure") {
		t.Fatal("post-cooldown NotifyProxyFailure = false, want true")
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(buf.String(), "reason=proxy_failure_probe_failed") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(buf.String(), "event=tunnel_recycled connection="+connID) || !strings.Contains(buf.String(), "reason=proxy_failure_probe_failed") {
		t.Fatalf("expected proxy_failure_probe_failed recycle:\n%s", buf.String())
	}
}

func TestSSHTunnelSleepWakeJumpDetectsAndRecycles(t *testing.T) {
	oldProbe, oldMax, oldBudget, oldTick, oldJump, oldWallNow := sshHealthProbeTimeout, sshHealthProbeMaxTimeout, sshHealthWaitBudget, sshWakeTickInterval, sshWakeJumpThreshold, sshWallNow
	sshHealthProbeTimeout = 150 * time.Millisecond
	sshHealthProbeMaxTimeout = 300 * time.Millisecond
	sshHealthWaitBudget = 450 * time.Millisecond
	sshWakeTickInterval = 30 * time.Millisecond
	sshWakeJumpThreshold = 15 * time.Second
	var wallOffset atomic.Int64
	sshWallNow = func() time.Time {
		return time.Now().Round(0).Add(time.Duration(wallOffset.Load()))
	}
	t.Cleanup(func() {
		sshHealthProbeTimeout, sshHealthProbeMaxTimeout, sshHealthWaitBudget, sshWakeTickInterval, sshWakeJumpThreshold, sshWallNow = oldProbe, oldMax, oldBudget, oldTick, oldJump, oldWallNow
	})

	var healthFail atomic.Bool
	remoteMux := http.NewServeMux()
	remoteMux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		if healthFail.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	remoteMux.HandleFunc("/api/auth/login", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"token": "ssh-sleep-jwt",
			"user":  map[string]string{"id": "default", "username": "devuser"},
		})
	})
	liveSock := startFakeSSHUnixServer(t, remoteMux)
	fakeSSH := filepath.Join(t.TempDir(), "fake-ssh-sleep.sh")
	script := `#!/bin/sh
LOCAL_SOCK=""
while [ $# -gt 0 ]; do
  if [ "$1" = "-L" ]; then
    shift
    LOCAL_SOCK="${1%%:*}"
  fi
  shift
done
if [ -n "$LOCAL_SOCK" ] && [ -n "$TEST_REAL_SOCK" ]; then
  ln -sf "$TEST_REAL_SOCK" "$LOCAL_SOCK"
fi
trap 'exit 0' TERM INT
while true; do sleep 1; done
`
	if err := os.WriteFile(fakeSSH, []byte(script), 0700); err != nil {
		t.Fatalf("write fake ssh: %v", err)
	}
	t.Setenv("TEST_REAL_SOCK", liveSock)

	var buf sshPerfLogBuffer
	prevOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prevOut) })

	connID := "3344556677889900aabbccddeeff0033"
	sshVersionChecked.Store(connID, "test")
	sshSandboxProbed.Store(connID, true)
	t.Cleanup(func() {
		sshVersionChecked.Delete(connID)
		sshSandboxProbed.Delete(connID)
	})

	mgr := newSSHTunnelManager()
	mgr.sshBin = func() string { return fakeSSH }
	t.Cleanup(func() { mgr.StopAll() })

	mgr.EnsureStarted("owner", desktopConnection{
		ID:   connID,
		Kind: desktopConnectionKindSSH,
		SSH:  &desktopSSHConfig{Target: "sleep-box", RemoteSock: "/home/u/agent.sock"},
	})
	waitCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := mgr.WaitReady(waitCtx, connID); err != nil {
		t.Fatalf("WaitReady: %v\nlogs:\n%s", err, buf.String())
	}

	// Simulate macOS sleeping 60s (wall clock jumps +60s while monotonic ticks 30ms) and dead tunnel.
	healthFail.Store(true)
	wallOffset.Store(int64(60 * time.Second))
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(buf.String(), "reason=sleep_wake_probe_failed") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	logs := buf.String()
	if !strings.Contains(logs, "event=sleep_wake_detected connection="+connID) {
		t.Fatalf("expected sleep_wake_detected log:\n%s", logs)
	}
	if !strings.Contains(logs, "event=tunnel_recycled connection="+connID) || !strings.Contains(logs, "reason=sleep_wake_probe_failed") {
		t.Fatalf("expected sleep_wake_probe_failed recycle:\n%s", logs)
	}
}

func TestSSHTunnelProgressiveHealthProbeHandlesSlowRTT(t *testing.T) {
	oldProbe, oldMax, oldRetry := sshHealthProbeTimeout, sshHealthProbeMaxTimeout, sshHealthRetryInterval
	sshHealthProbeTimeout = 100 * time.Millisecond
	sshHealthProbeMaxTimeout = 300 * time.Millisecond
	sshHealthRetryInterval = 20 * time.Millisecond
	t.Cleanup(func() {
		sshHealthProbeTimeout, sshHealthProbeMaxTimeout, sshHealthRetryInterval = oldProbe, oldMax, oldRetry
	})

	// Remote /api/health takes 150ms: exceeds attempt 1 (100ms), succeeds on attempt 2 (200ms).
	remoteMux := http.NewServeMux()
	remoteMux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(150 * time.Millisecond):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case <-r.Context().Done():
		}
	})
	sock := startFakeSSHUnixServer(t, remoteMux)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	attempts, err := waitForSSHUnixHealth(ctx, sock, make(chan error, 1))
	if err != nil {
		t.Fatalf("waitForSSHUnixHealth failed on slow RTT: %v", err)
	}
	if attempts < 2 {
		t.Fatalf("expected >= 2 progressive attempts on 150ms RTT, got %d", attempts)
	}
}

func TestSSHStaleRouteReason(t *testing.T) {
	if got := sshStaleRouteReason("ssh: connect to host 203.0.113.10 port 22: Can't assign requested address", nil); got != "eaddrnotavail" {
		t.Fatalf("macOS EADDRNOTAVAIL = %q, want eaddrnotavail", got)
	}
	if got := sshStaleRouteReason("ssh: connect to host 203.0.113.10 port 22: Cannot assign requested address", nil); got != "eaddrnotavail" {
		t.Fatalf("Linux EADDRNOTAVAIL = %q, want eaddrnotavail", got)
	}
	if got := sshStaleRouteReason("", syscall.EADDRNOTAVAIL); got != "eaddrnotavail" {
		t.Fatalf("syscall EADDRNOTAVAIL = %q, want eaddrnotavail", got)
	}
	if got := sshStaleRouteReason("ssh: connect to host 203.0.113.10 port 22: No route to host", nil); got != "ehostunreach" {
		t.Fatalf("EHOSTUNREACH = %q, want ehostunreach", got)
	}
	if got := sshStaleRouteReason("", syscall.EHOSTUNREACH); got != "ehostunreach" {
		t.Fatalf("syscall EHOSTUNREACH = %q, want ehostunreach", got)
	}
	if got := sshStaleRouteReason("ssh: connect to host 203.0.113.10 port 22: Network is unreachable", nil); got != "enetunreach" {
		t.Fatalf("ENETUNREACH = %q, want enetunreach", got)
	}
	if got := sshStaleRouteReason("Permission denied (publickey).", nil); got != "" {
		t.Fatalf("Permission denied = %q, want empty", got)
	}
}

// Regression test for #9155: enforce a single tunnel supervisor per connection,
// cancel pending backoff and hung in-flight attempts on reconnect_requested,
// and terminate any other registered supervisor/pending retry when tunnel_ready fires.
func TestSSHTunnelSingleSupervisorAndReadyCancelsPendingRetry(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_DIR", t.TempDir())

	oldProbe, oldMax, oldBudget, oldRetry, oldLogin, oldBackoff, oldCompanyDo, oldCloseIdle :=
		sshHealthProbeTimeout, sshHealthProbeMaxTimeout, sshHealthWaitBudget, sshHealthRetryInterval, sshLoginAttemptTimeout, sshInitialBackoff, sshCompanySetupDo, sshCloseIdleConns
	sshHealthProbeTimeout = 150 * time.Millisecond
	sshHealthProbeMaxTimeout = 300 * time.Millisecond
	sshHealthWaitBudget = 600 * time.Millisecond
	sshHealthRetryInterval = 25 * time.Millisecond
	sshLoginAttemptTimeout = 400 * time.Millisecond
	sshInitialBackoff = 30 * time.Second
	sshCompanySetupDo = func(context.Context, string, desktopConnection, string, string, string, io.Reader) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	}
	var idleClosed atomic.Int64
	sshCloseIdleConns = func() {
		idleClosed.Add(1)
	}
	t.Cleanup(func() {
		sshHealthProbeTimeout, sshHealthProbeMaxTimeout, sshHealthWaitBudget, sshHealthRetryInterval, sshLoginAttemptTimeout, sshInitialBackoff, sshCompanySetupDo, sshCloseIdleConns =
			oldProbe, oldMax, oldBudget, oldRetry, oldLogin, oldBackoff, oldCompanyDo, oldCloseIdle
	})

	remoteMux := http.NewServeMux()
	remoteMux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	remoteMux.HandleFunc("/api/auth/login", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"token": "ssh-single-sup-jwt",
			"user":  map[string]string{"id": "default", "username": "devuser"},
		})
	})
	liveSock := startFakeSSHUnixServer(t, remoteMux)

	// Subtest 1: ReconnectAll cancels a 30s backoff wait immediately and brings the tunnel ready.
	t.Run("reconnect_cancels_backoff", func(t *testing.T) {
		countFile := filepath.Join(t.TempDir(), "count")
		fakeSSH := filepath.Join(t.TempDir(), "fake-ssh-backoff.sh")
		script := `#!/bin/sh
if [ "$1" = "-S" ]; then exit 0; fi
N=0
if [ -f "$TEST_COUNT_FILE" ]; then N=$(cat "$TEST_COUNT_FILE"); fi
N=$((N + 1))
echo "$N" > "$TEST_COUNT_FILE"
if [ "$N" -eq 1 ]; then
  echo "ssh: connect to host 203.0.113.10 port 22: Connection refused" >&2
  exit 255
fi
LOCAL_SOCK=""
while [ $# -gt 0 ]; do
  if [ "$1" = "-L" ]; then shift; LOCAL_SOCK="${1%%:*}"; fi
  shift
done
ln -sf "$TEST_REAL_SOCK" "$LOCAL_SOCK"
trap 'exit 0' TERM INT
while true; do sleep 1; done
`
		if err := os.WriteFile(fakeSSH, []byte(script), 0700); err != nil {
			t.Fatalf("write fake ssh: %v", err)
		}
		t.Setenv("TEST_COUNT_FILE", countFile)
		t.Setenv("TEST_REAL_SOCK", liveSock)

		var buf sshPerfLogBuffer
		prevOut := log.Writer()
		log.SetOutput(&buf)
		t.Cleanup(func() { log.SetOutput(prevOut) })

		connID := "44556677889900112233445566778899"
		sshVersionChecked.Store(connID, "test")
		sshSandboxProbed.Store(connID, true)
		t.Cleanup(func() {
			sshVersionChecked.Delete(connID)
			sshSandboxProbed.Delete(connID)
		})

		mgr := newSSHTunnelManager()
		mgr.sshBin = func() string { return fakeSSH }
		t.Cleanup(func() { mgr.StopAll() })

		entry := mgr.EnsureStarted("owner", desktopConnection{
			ID:   connID,
			Kind: desktopConnectionKindSSH,
			SSH:  &desktopSSHConfig{Target: "backoff-box", RemoteSock: "/home/u/agent.sock"},
		})

		// Wait until attempt 1 failed and supervisor entered the 30s backoff wait.
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			entry.mu.Lock()
			inBackoff := entry.inBackoff
			entry.mu.Unlock()
			if inBackoff {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		entry.mu.Lock()
		inBackoff := entry.inBackoff
		entry.mu.Unlock()
		if !inBackoff {
			t.Fatalf("expected supervisor to enter backoff sleep, logs:\n%s", buf.String())
		}

		// ReconnectAll must cancel the 30s backoff and reach tunnel_ready quickly.
		mgr.ReconnectAll("")
		waitCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if _, err := mgr.WaitReady(waitCtx, connID); err != nil {
			t.Fatalf("WaitReady after ReconnectAll: %v\nlogs:\n%s", err, buf.String())
		}
		logs := buf.String()
		if !strings.Contains(logs, "event=retry_cancelled connection="+connID+" reason=reconnect_requested phase=backoff") {
			t.Fatalf("expected retry_cancelled phase=backoff log, got:\n%s", logs)
		}
		if idleClosed.Load() < 1 {
			t.Fatalf("expected ReconnectAll to close idle HTTP connections, count=%d", idleClosed.Load())
		}
	})

	// Subtest 2: ReconnectAll cancels a hung in-flight dial immediately, and tunnel_ready
	// terminates any other registered supervisor attempt + drains stale pre-ready nudges.
	t.Run("reconnect_cancels_inflight_and_ready_cancels_other_attempts", func(t *testing.T) {
		countFile := filepath.Join(t.TempDir(), "count")
		started1File := filepath.Join(t.TempDir(), "started1")
		fakeSSH := filepath.Join(t.TempDir(), "fake-ssh-inflight.sh")
		script := `#!/bin/sh
if [ "$1" = "-S" ]; then exit 0; fi
N=0
if [ -f "$TEST_COUNT_FILE" ]; then N=$(cat "$TEST_COUNT_FILE"); fi
N=$((N + 1))
echo "$N" > "$TEST_COUNT_FILE"
trap 'exit 0' TERM INT
if [ "$N" -eq 1 ]; then
  echo "1" > "$TEST_STARTED1_FILE"
  # Hang without creating local socket (simulating 12s hung dial on dead route).
  while true; do sleep 1; done
fi
LOCAL_SOCK=""
while [ $# -gt 0 ]; do
  if [ "$1" = "-L" ]; then shift; LOCAL_SOCK="${1%%:*}"; fi
  shift
done
sleep 0.12
ln -sf "$TEST_REAL_SOCK" "$LOCAL_SOCK"
while true; do sleep 1; done
`
		if err := os.WriteFile(fakeSSH, []byte(script), 0700); err != nil {
			t.Fatalf("write fake ssh: %v", err)
		}
		t.Setenv("TEST_COUNT_FILE", countFile)
		t.Setenv("TEST_STARTED1_FILE", started1File)
		t.Setenv("TEST_REAL_SOCK", liveSock)

		var buf sshPerfLogBuffer
		prevOut := log.Writer()
		log.SetOutput(&buf)
		t.Cleanup(func() { log.SetOutput(prevOut) })

		connID := "55667788990011223344556677889900"
		sshVersionChecked.Store(connID, "test")
		sshSandboxProbed.Store(connID, true)
		t.Cleanup(func() {
			sshVersionChecked.Delete(connID)
			sshSandboxProbed.Delete(connID)
		})

		mgr := newSSHTunnelManager()
		mgr.sshBin = func() string { return fakeSSH }
		t.Cleanup(func() { mgr.StopAll() })

		entry := mgr.EnsureStarted("owner", desktopConnection{
			ID:   connID,
			Kind: desktopConnectionKindSSH,
			SSH:  &desktopSSHConfig{Target: "inflight-box", RemoteSock: "/home/u/agent.sock"},
		})

		// Wait for attempt 1 to be actively hung in-flight.
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(started1File); err == nil {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if _, err := os.Stat(started1File); err != nil {
			t.Fatalf("attempt 1 never started")
		}

		// Register a simulated lingering/duplicate supervisor attempt for the same connection;
		// tunnel_ready must terminate it and drain any stale pre-ready nudge.
		var duplicateCancelled atomic.Bool
		mgr.mu.Lock()
		mgr.supervisors[connID][99999] = func() {
			duplicateCancelled.Store(true)
		}
		mgr.mu.Unlock()

		// Cancel the hung in-flight dial via ReconnectAll; attempt 2 should connect quickly
		// without waiting 12s for waitForUnixSocket timeout.
		mgr.ReconnectAll("")

		// Wait until attempt 2 has started, then enqueue a stale pre-ready nudge while it dials.
		attempt2Deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(attempt2Deadline) {
			if raw, rerr := os.ReadFile(countFile); rerr == nil && strings.TrimSpace(string(raw)) == "2" {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		select {
		case entry.nudgeCh <- struct{}{}:
		default:
		}

		waitCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if _, err := mgr.WaitReady(waitCtx, connID); err != nil {
			t.Fatalf("WaitReady after in-flight cancel: %v\nlogs:\n%s", err, buf.String())
		}
		if !duplicateCancelled.Load() {
			t.Fatalf("expected tunnel_ready to cancel other registered supervisor attempts")
		}
		// Give the inner connected loop a moment to ensure no stale wake probe or connect failure fires.
		time.Sleep(120 * time.Millisecond)
		logs := buf.String()
		if !strings.Contains(logs, "event=retry_cancelled connection="+connID+" reason=reconnect_requested phase=in_flight") {
			t.Fatalf("expected retry_cancelled phase=in_flight log, got:\n%s", logs)
		}
		if !strings.Contains(logs, "event=retry_cancelled connection="+connID+" reason=tunnel_ready cancelled_supervisors=1 drained_nudge=true") {
			t.Fatalf("expected retry_cancelled reason=tunnel_ready log, got:\n%s", logs)
		}
		if strings.Contains(logs, "event=tunnel_connect_failed connection="+connID) {
			t.Fatalf("cancelled in-flight attempt must not emit tunnel_connect_failed, got:\n%s", logs)
		}
		if strings.Contains(logs, "event=wake_probe_ok connection="+connID) {
			t.Fatalf("stale pre-ready nudge should have been drained on tunnel_ready, got:\n%s", logs)
		}
	})
}

// Regression test for #9155: EADDRNOTAVAIL / EHOSTUNREACH tears down any stale
// ControlMaster socket + idle HTTP connections and redials fresh with ControlPath=none.
func TestSSHTunnelStaleRouteRecoveryDropsControlSocketAndIdleConns(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_DIR", t.TempDir())

	oldProbe, oldMax, oldBudget, oldRetry, oldLogin, oldBackoff, oldCompanyDo, oldCloseIdle :=
		sshHealthProbeTimeout, sshHealthProbeMaxTimeout, sshHealthWaitBudget, sshHealthRetryInterval, sshLoginAttemptTimeout, sshInitialBackoff, sshCompanySetupDo, sshCloseIdleConns
	sshHealthProbeTimeout = 150 * time.Millisecond
	sshHealthProbeMaxTimeout = 300 * time.Millisecond
	sshHealthWaitBudget = 600 * time.Millisecond
	sshHealthRetryInterval = 25 * time.Millisecond
	sshLoginAttemptTimeout = 400 * time.Millisecond
	sshInitialBackoff = 30 * time.Second
	sshCompanySetupDo = func(context.Context, string, desktopConnection, string, string, string, io.Reader) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	}
	var idleClosed atomic.Int64
	sshCloseIdleConns = func() {
		idleClosed.Add(1)
	}
	t.Cleanup(func() {
		sshHealthProbeTimeout, sshHealthProbeMaxTimeout, sshHealthWaitBudget, sshHealthRetryInterval, sshLoginAttemptTimeout, sshInitialBackoff, sshCompanySetupDo, sshCloseIdleConns =
			oldProbe, oldMax, oldBudget, oldRetry, oldLogin, oldBackoff, oldCompanyDo, oldCloseIdle
	})

	remoteMux := http.NewServeMux()
	remoteMux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	remoteMux.HandleFunc("/api/auth/login", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"token": "ssh-fresh-dial-jwt",
			"user":  map[string]string{"id": "default", "username": "devuser"},
		})
	})
	liveSock := startFakeSSHUnixServer(t, remoteMux)

	t.Run("eaddrnotavail_tears_down_control_socket_and_redials_fresh", func(t *testing.T) {
		target := "stale-route-box"
		port := 2299
		ctrlPath := sshControlSocketPath(target, port, "")
		if err := os.WriteFile(ctrlPath, []byte("stale-ctrl"), 0600); err != nil {
			t.Fatalf("create fake stale ControlMaster socket: %v", err)
		}

		argsLog := filepath.Join(t.TempDir(), "args.log")
		ctrlExitLog := filepath.Join(t.TempDir(), "ctrl-exit.log")
		countFile := filepath.Join(t.TempDir(), "count")
		fakeSSH := filepath.Join(t.TempDir(), "fake-ssh-stale.sh")
		script := `#!/bin/sh
if [ "$1" = "-S" ]; then
  echo "$*" >> "$TEST_CTRL_EXIT_LOG"
  exit 0
fi
echo "$*" >> "$TEST_ARGS_LOG"
N=0
if [ -f "$TEST_COUNT_FILE" ]; then N=$(cat "$TEST_COUNT_FILE"); fi
N=$((N + 1))
echo "$N" > "$TEST_COUNT_FILE"
if [ "$N" -eq 1 ]; then
  echo "ssh: connect to host 203.0.113.10 port 2299: Can't assign requested address" >&2
  exit 255
fi
LOCAL_SOCK=""
while [ $# -gt 0 ]; do
  if [ "$1" = "-L" ]; then shift; LOCAL_SOCK="${1%%:*}"; fi
  shift
done
ln -sf "$TEST_REAL_SOCK" "$LOCAL_SOCK"
trap 'exit 0' TERM INT
while true; do sleep 1; done
`
		if err := os.WriteFile(fakeSSH, []byte(script), 0700); err != nil {
			t.Fatalf("write fake ssh: %v", err)
		}
		t.Setenv("TEST_ARGS_LOG", argsLog)
		t.Setenv("TEST_CTRL_EXIT_LOG", ctrlExitLog)
		t.Setenv("TEST_COUNT_FILE", countFile)
		t.Setenv("TEST_REAL_SOCK", liveSock)

		var buf sshPerfLogBuffer
		prevOut := log.Writer()
		log.SetOutput(&buf)
		t.Cleanup(func() { log.SetOutput(prevOut) })

		connID := "66778899001122334455667788990011"
		sshVersionChecked.Store(connID, "test")
		sshSandboxProbed.Store(connID, true)
		t.Cleanup(func() {
			sshVersionChecked.Delete(connID)
			sshSandboxProbed.Delete(connID)
		})

		idleClosed.Store(0)
		mgr := newSSHTunnelManager()
		mgr.sshBin = func() string { return fakeSSH }
		t.Cleanup(func() { mgr.StopAll() })

		mgr.EnsureStarted("owner", desktopConnection{
			ID:   connID,
			Kind: desktopConnectionKindSSH,
			SSH:  &desktopSSHConfig{Target: target, Port: port, RemoteSock: "/home/u/agent.sock"},
		})

		// Must recover immediately on attempt 2 (well under 30s sshInitialBackoff).
		waitCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if _, err := mgr.WaitReady(waitCtx, connID); err != nil {
			t.Fatalf("WaitReady after EADDRNOTAVAIL: %v\nlogs:\n%s", err, buf.String())
		}
		if _, err := os.Stat(ctrlPath); !os.IsNotExist(err) {
			t.Fatalf("stale ControlMaster socket %q still exists (err=%v)", ctrlPath, err)
		}
		if rawExit, err := os.ReadFile(ctrlExitLog); err != nil || !strings.Contains(string(rawExit), "-O exit") {
			t.Fatalf("expected ssh -S ... -O exit on stale ControlMaster, err=%v raw=%q", err, string(rawExit))
		}
		if idleClosed.Load() < 1 {
			t.Fatalf("expected idle HTTP connections to be closed on stale route, count=%d", idleClosed.Load())
		}
		rawArgs, err := os.ReadFile(argsLog)
		if err != nil {
			t.Fatalf("read args log: %v", err)
		}
		lines := strings.Split(strings.TrimSpace(string(rawArgs)), "\n")
		if len(lines) < 2 {
			t.Fatalf("expected 2 ssh attempts, got %d:\n%s", len(lines), string(rawArgs))
		}
		if !strings.Contains(lines[0], "ControlPath="+ctrlPath) {
			t.Fatalf("attempt 1 should have seen initial ControlPath=%s, got: %s", ctrlPath, lines[0])
		}
		if !strings.Contains(lines[1], "ControlPath=none") || !strings.Contains(lines[1], "ControlMaster=no") {
			t.Fatalf("attempt 2 fresh redial must pass ControlPath=none and ControlMaster=no, got: %s", lines[1])
		}
		logs := buf.String()
		if !strings.Contains(logs, "event=stale_route_reset connection="+connID+" cause=eaddrnotavail control_removed=true idle_conns_closed=true redial=immediate") {
			t.Fatalf("expected stale_route_reset log, got:\n%s", logs)
		}
	})

	t.Run("ehostunreach_resets_immediately_once_then_backs_off", func(t *testing.T) {
		countFile := filepath.Join(t.TempDir(), "count")
		fakeSSH := filepath.Join(t.TempDir(), "fake-ssh-unreach.sh")
		script := `#!/bin/sh
if [ "$1" = "-S" ]; then exit 0; fi
N=0
if [ -f "$TEST_COUNT_FILE" ]; then N=$(cat "$TEST_COUNT_FILE"); fi
N=$((N + 1))
echo "$N" > "$TEST_COUNT_FILE"
echo "ssh: connect to host 203.0.113.10 port 22: No route to host" >&2
exit 255
`
		if err := os.WriteFile(fakeSSH, []byte(script), 0700); err != nil {
			t.Fatalf("write fake ssh: %v", err)
		}
		t.Setenv("TEST_COUNT_FILE", countFile)

		var buf sshPerfLogBuffer
		prevOut := log.Writer()
		log.SetOutput(&buf)
		t.Cleanup(func() { log.SetOutput(prevOut) })

		connID := "77889900112233445566778899001122"
		sshVersionChecked.Store(connID, "test")
		sshSandboxProbed.Store(connID, true)
		t.Cleanup(func() {
			sshVersionChecked.Delete(connID)
			sshSandboxProbed.Delete(connID)
		})

		idleClosed.Store(0)
		mgr := newSSHTunnelManager()
		mgr.sshBin = func() string { return fakeSSH }
		t.Cleanup(func() { mgr.StopAll() })

		mgr.EnsureStarted("owner", desktopConnection{
			ID:   connID,
			Kind: desktopConnectionKindSSH,
			SSH:  &desktopSSHConfig{Target: "unreach-box", RemoteSock: "/home/u/agent.sock"},
		})

		readCount := func() int {
			raw, err := os.ReadFile(countFile)
			if err != nil {
				return 0
			}
			var n int
			for _, ch := range strings.TrimSpace(string(raw)) {
				if ch >= '0' && ch <= '9' {
					n = n*10 + int(ch-'0')
				}
			}
			return n
		}

		// Attempt 1 fails with EHOSTUNREACH -> immediate fresh redial (attempt 2).
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if readCount() >= 2 {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if got := readCount(); got != 2 {
			t.Fatalf("expected 2 attempts (initial + 1 immediate fresh redial), got %d\nlogs:\n%s", got, buf.String())
		}
		// Must then enter 30s backoff rather than spinning in a tight loop while genuinely offline.
		time.Sleep(250 * time.Millisecond)
		if got := readCount(); got != 2 {
			t.Fatalf("consecutive EHOSTUNREACH must back off instead of hot-looping, got %d attempts", got)
		}
		if idleClosed.Load() < 2 {
			t.Fatalf("expected idle connections closed on EHOSTUNREACH resets, count=%d", idleClosed.Load())
		}
		logs := buf.String()
		if !strings.Contains(logs, "event=stale_route_reset connection="+connID+" cause=ehostunreach control_removed=false idle_conns_closed=true redial=immediate") {
			t.Fatalf("expected immediate ehostunreach stale_route_reset log, got:\n%s", logs)
		}
	})
}
