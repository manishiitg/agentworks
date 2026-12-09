package server

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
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
