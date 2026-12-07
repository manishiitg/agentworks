package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	desktopConnectionKindSSH = "ssh"
	defaultRemoteSSHSockRel  = ".local/share/agentworks/run/agent.sock"
)

type desktopSSHConfig struct {
	Target     string `json:"target"`
	Port       int    `json:"port,omitempty"`
	RemoteUser string `json:"remote_user,omitempty"`
	RemoteHome string `json:"remote_home,omitempty"`
	RemoteSock string `json:"remote_sock,omitempty"`
	RemoteArch string `json:"remote_arch,omitempty"`
	ServiceMgr string `json:"service_mgr,omitempty"`
}

func sshConnectionID(owner, target string, port int) string {
	digest := sha256.Sum256([]byte(fmt.Sprintf("%s\x00ssh\x00%s\x00%d", owner, strings.TrimSpace(target), port)))
	return hex.EncodeToString(digest[:16])
}

func sshControlSocketPath(target string, port int) string {
	base := os.TempDir()
	if root, err := workflowCLIStateRoot(); err == nil && len(root) < 60 {
		base = filepath.Join(root, "ssh-ctrl")
	} else {
		base = filepath.Join(base, fmt.Sprintf("aw-ssh-%d", os.Getuid()))
	}
	_ = os.MkdirAll(base, 0700)
	digest := sha256.Sum256([]byte(fmt.Sprintf("%s:%d", strings.TrimSpace(target), port)))
	// Keep path short for macOS 104-byte sun_path limit.
	return filepath.Join(base, "c-"+hex.EncodeToString(digest[:8])+".sock")
}

func resolveRemoteSocketPath(cfg desktopSSHConfig) string {
	if s := strings.TrimSpace(cfg.RemoteSock); s != "" {
		return s
	}
	if h := strings.TrimRight(strings.TrimSpace(cfg.RemoteHome), "/"); h != "" {
		return h + "/" + defaultRemoteSSHSockRel
	}
	return defaultRemoteSSHSockRel
}

func sshTargetHasUser(target string) bool {
	return strings.Contains(strings.TrimSpace(target), "@")
}

// buildSSHTunnelArgs constructs the exact argv for macOS /usr/bin/ssh without a shell.
func buildSSHTunnelArgs(cfg desktopSSHConfig, localPort int, controlPath string) []string {
	args := []string{
		"-N",
		"-o", "ExitOnForwardFailure=yes",
		"-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=3",
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=10",
		"-o", "StrictHostKeyChecking=yes",
	}
	if controlPath != "" {
		args = append(args, "-o", "ControlPath="+controlPath, "-o", "ControlMaster=auto")
	}
	if cfg.Port > 0 {
		args = append(args, "-p", strconv.Itoa(cfg.Port))
	}
	// When root bootstrap handed off to a new non-root user on an SSH config
	// alias (no user@ in target), force -l <remoteUser> so ~/.ssh/config's
	// User root is never reused.
	if cfg.RemoteUser != "" && !sshTargetHasUser(cfg.Target) {
		args = append(args, "-l", cfg.RemoteUser)
	}
	args = append(args,
		"-L", fmt.Sprintf("127.0.0.1:%d:%s", localPort, resolveRemoteSocketPath(cfg)),
		"--", strings.TrimSpace(cfg.Target),
	)
	return args
}

func reserveLoopbackPort() (int, error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port, nil
}

type sshTunnelEntry struct {
	id         string
	owner      string
	cfg        desktopSSHConfig
	cancel     context.CancelFunc
	nudgeCh    chan struct{}
	mu         sync.Mutex
	localPort  int
	state      string // "connecting", "online", "reconnecting", "offline"
	lastErr    string
	readyCh    chan struct{}
	readyClose sync.Once
	cmd        *exec.Cmd
}

func (e *sshTunnelEntry) markReady(port int) {
	e.mu.Lock()
	e.localPort = port
	e.state = "online"
	e.lastErr = ""
	e.readyClose.Do(func() { close(e.readyCh) })
	e.mu.Unlock()
}

func (e *sshTunnelEntry) setState(state, errMsg string, port int) {
	e.mu.Lock()
	e.state = state
	e.lastErr = errMsg
	if port >= 0 {
		e.localPort = port
	}
	e.mu.Unlock()
}

func (e *sshTunnelEntry) activeURL() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.localPort <= 0 || e.state == "offline" {
		return ""
	}
	return fmt.Sprintf("http://127.0.0.1:%d", e.localPort)
}

func (e *sshTunnelEntry) status() (string, string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.state, e.lastErr
}

type sshTunnelManager struct {
	mu      sync.Mutex
	entries map[string]*sshTunnelEntry
	sshBin  func() string
}

var sshTunnels = newSSHTunnelManager()

func newSSHTunnelManager() *sshTunnelManager {
	return &sshTunnelManager{
		entries: map[string]*sshTunnelEntry{},
		sshBin:  sshBinaryPath,
	}
}

func (m *sshTunnelManager) EnsureStarted(owner string, conn desktopConnection) *sshTunnelEntry {
	if conn.Kind != desktopConnectionKindSSH || conn.SSH == nil || conn.ID == "" {
		return nil
	}
	if err := validateSSHTarget(conn.SSH.Target); err != nil {
		log.Printf("[SSH_TUNNEL] event=start_refused connection=%s reason=invalid_target err=%v", conn.ID, err)
		return nil
	}
	if err := validateSSHPort(conn.SSH.Port); err != nil {
		log.Printf("[SSH_TUNNEL] event=start_refused connection=%s reason=invalid_port err=%v", conn.ID, err)
		return nil
	}
	m.mu.Lock()
	if existing := m.entries[conn.ID]; existing != nil {
		m.mu.Unlock()
		return existing
	}
	ctx, cancel := context.WithCancel(context.Background())
	entry := &sshTunnelEntry{
		id:      conn.ID,
		owner:   owner,
		cfg:     *conn.SSH,
		cancel:  cancel,
		nudgeCh: make(chan struct{}, 1),
		state:   "connecting",
		readyCh: make(chan struct{}),
	}
	m.entries[conn.ID] = entry
	m.mu.Unlock()

	go m.supervise(ctx, entry)
	return entry
}

func (m *sshTunnelManager) ActiveURL(connID string) string {
	m.mu.Lock()
	entry := m.entries[connID]
	m.mu.Unlock()
	if entry == nil {
		return ""
	}
	return entry.activeURL()
}

func (m *sshTunnelManager) Status(connID string) (string, string) {
	m.mu.Lock()
	entry := m.entries[connID]
	m.mu.Unlock()
	if entry == nil {
		return "offline", ""
	}
	return entry.status()
}

func (m *sshTunnelManager) WaitReady(ctx context.Context, connID string) (string, error) {
	m.mu.Lock()
	entry := m.entries[connID]
	m.mu.Unlock()
	if entry == nil {
		return "", errors.New("SSH tunnel is not running")
	}
	select {
	case <-entry.readyCh:
		if u := entry.activeURL(); u != "" {
			return u, nil
		}
		_, lastErr := entry.status()
		if lastErr == "" {
			lastErr = "SSH tunnel did not become ready"
		}
		return "", errors.New(lastErr)
	case <-ctx.Done():
		_, lastErr := entry.status()
		if lastErr != "" {
			return "", errors.New(lastErr)
		}
		return "", ctx.Err()
	}
}

func (m *sshTunnelManager) Stop(connID string) {
	m.mu.Lock()
	entry := m.entries[connID]
	delete(m.entries, connID)
	m.mu.Unlock()
	if entry == nil {
		return
	}
	entry.cancel()
	entry.mu.Lock()
	cmd := entry.cmd
	entry.state = "offline"
	entry.localPort = 0
	entry.mu.Unlock()
	terminateSSHProcess(cmd)
	log.Printf("[SSH_TUNNEL] event=stopped connection=%s target=%s", entry.id, entry.cfg.Target)
}

func (m *sshTunnelManager) StopAll() {
	m.mu.Lock()
	ids := make([]string, 0, len(m.entries))
	for id := range m.entries {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		m.Stop(id)
	}
}

func (m *sshTunnelManager) ReconnectAll(owner string) int {
	// Ensure any saved SSH connections are started, and nudge all existing ones.
	if owner != "" {
		desktopConnectionsMu.Lock()
		records, err := readDesktopConnections(owner)
		desktopConnectionsMu.Unlock()
		if err == nil {
			for _, c := range records {
				if c.Kind == desktopConnectionKindSSH && c.SSH != nil {
					m.EnsureStarted(owner, c)
				}
			}
		}
	}
	m.mu.Lock()
	entries := make([]*sshTunnelEntry, 0, len(m.entries))
	for _, e := range m.entries {
		entries = append(entries, e)
	}
	m.mu.Unlock()
	for _, e := range entries {
		clearDesktopProxyUnreachable(e.id)
		select {
		case e.nudgeCh <- struct{}{}:
		default:
		}
	}
	log.Printf("[SSH_TUNNEL] event=reconnect_requested count=%d", len(entries))
	return len(entries)
}

func terminateSSHProcess(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	done := make(chan struct{})
	go func() {
		_, _ = cmd.Process.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		_ = cmd.Process.Kill()
	}
}

func waitForLoopbackTCP(ctx context.Context, port int, procDone <-chan error) error {
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	ticker := time.NewTicker(120 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-procDone:
			if err == nil {
				return errors.New("SSH tunnel exited unexpectedly")
			}
			return err
		case <-ticker.C:
			conn, err := net.DialTimeout("tcp4", addr, 300*time.Millisecond)
			if err == nil {
				_ = conn.Close()
				return nil
			}
		}
	}
}

func (m *sshTunnelManager) supervise(ctx context.Context, entry *sshTunnelEntry) {
	defer recoverDetachedGoroutine("ssh_tunnel_supervise", entry.id)
	backoff := 2 * time.Second
	const maxBackoff = 60 * time.Second

	for {
		if ctx.Err() != nil {
			entry.setState("offline", "", 0)
			return
		}
		sshBin := m.sshBin()
		if sshBin == "" {
			entry.setState("offline", "OpenSSH (/usr/bin/ssh) is not installed on this computer.", 0)
			log.Printf("[SSH_TUNNEL] event=start_failed connection=%s target=%s reason=ssh_missing", entry.id, entry.cfg.Target)
			return
		}

		port, err := reserveLoopbackPort()
		if err != nil {
			entry.setState("reconnecting", "Could not allocate a local port for SSH forwarding.", 0)
			log.Printf("[SSH_TUNNEL] event=port_failed connection=%s target=%s err=%v", entry.id, entry.cfg.Target, err)
		} else {
			ctrl := sshControlSocketPath(entry.cfg.Target, entry.cfg.Port)
			if _, statErr := os.Stat(ctrl); statErr != nil {
				ctrl = ""
			}
			args := buildSSHTunnelArgs(entry.cfg, port, ctrl)
			cmd := exec.CommandContext(ctx, sshBin, args...)
			var stderrBuf bytes.Buffer
			cmd.Stderr = &limitedBuffer{buf: &stderrBuf, max: 4096}

			if startErr := cmd.Start(); startErr != nil {
				entry.setState("reconnecting", fmt.Sprintf("Could not start SSH tunnel: %v", startErr), 0)
				log.Printf("[SSH_TUNNEL] event=exec_failed connection=%s target=%s err=%v", entry.id, entry.cfg.Target, startErr)
			} else {
				entry.mu.Lock()
				entry.cmd = cmd
				entry.localPort = port
				if entry.state != "online" {
					entry.state = "connecting"
				}
				entry.mu.Unlock()

				procDone := make(chan error, 1)
				go func() { procDone <- cmd.Wait() }()

				waitCtx, waitCancel := context.WithTimeout(ctx, 12*time.Second)
				readyErr := waitForLoopbackTCP(waitCtx, port, procDone)
				waitCancel()

				if readyErr == nil {
					backoff = 2 * time.Second
					entry.markReady(port)
					clearDesktopProxyUnreachable(entry.id)
					log.Printf("[SSH_TUNNEL] event=tunnel_ready connection=%s target=%s local_port=%d", entry.id, entry.cfg.Target, port)

					// Wait for process exit, context cancellation, or a manual reconnect nudge after sleep.
					select {
					case <-ctx.Done():
						terminateSSHProcess(cmd)
						return
					case exitErr := <-procDone:
						msg := summarizeSSHStderr(stderrBuf.String(), exitErr)
						entry.setState("reconnecting", msg, 0)
						log.Printf("[SSH_TUNNEL] event=tunnel_exited connection=%s target=%s backoff=%s reason=%q", entry.id, entry.cfg.Target, backoff, msg)
					case <-entry.nudgeCh:
						// Probe if the existing tunnel is still responsive; if not, cycle it.
						probeConn, dialErr := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), 1*time.Second)
						if dialErr == nil {
							_ = probeConn.Close()
							// Also verify HTTP health quickly so dead TCP half-open tunnels recycle right away.
							hc := &http.Client{Timeout: 2 * time.Second}
							resp, herr := hc.Get(fmt.Sprintf("http://127.0.0.1:%d/health", port))
							if herr == nil {
								_ = resp.Body.Close()
								continue
							}
						}
						terminateSSHProcess(cmd)
						<-procDone
						entry.setState("reconnecting", "Reconnecting after wake", 0)
						log.Printf("[SSH_TUNNEL] event=tunnel_recycled connection=%s target=%s reason=wake_probe_failed", entry.id, entry.cfg.Target)
						continue
					}
				} else {
					terminateSSHProcess(cmd)
					select {
					case <-procDone:
					case <-time.After(1 * time.Second):
					}
					msg := summarizeSSHStderr(stderrBuf.String(), readyErr)
					entry.setState("reconnecting", msg, 0)
					log.Printf("[SSH_TUNNEL] event=tunnel_connect_failed connection=%s target=%s backoff=%s reason=%q", entry.id, entry.cfg.Target, backoff, msg)
				}
			}
		}

		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-entry.nudgeCh:
			timer.Stop()
			backoff = 2 * time.Second
		case <-timer.C:
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
		}
	}
}

type limitedBuffer struct {
	buf *bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	remaining := l.max - l.buf.Len()
	if remaining > 0 {
		if len(p) > remaining {
			l.buf.Write(p[:remaining])
		} else {
			l.buf.Write(p)
		}
	}
	return len(p), nil
}

func summarizeSSHStderr(stderr string, err error) string {
	lower := strings.ToLower(stderr)
	switch {
	case strings.Contains(lower, "remote host identification has changed"):
		return "Host key changed on this SSH machine. Check ~/.ssh/known_hosts before reconnecting."
	case strings.Contains(lower, "host key verification failed"):
		return "This SSH host is not in your known_hosts yet. Complete interactive verification to trust it."
	case strings.Contains(lower, "permission denied"):
		return "SSH authentication was refused. Check your SSH key or sign in interactively."
	case strings.Contains(lower, "could not resolve hostname"):
		return "Could not resolve the SSH hostname."
	case strings.Contains(lower, "connection refused"):
		return "SSH connection refused on the remote host."
	case strings.Contains(lower, "operation timed out") || strings.Contains(lower, "timed out"):
		return "Timed out connecting to the SSH machine."
	case strings.Contains(lower, "forwarding failed") || strings.Contains(lower, "connect_to") || strings.Contains(lower, "open failed"):
		return "SSH connected, but AgentWorks is not listening on its Unix socket yet."
	}
	for _, line := range strings.Split(stderr, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" && !strings.HasPrefix(trimmed, "Warning:") {
			if len(trimmed) > 180 {
				trimmed = trimmed[:180]
			}
			return trimmed
		}
	}
	if err != nil {
		return err.Error()
	}
	return "Could not reach this SSH machine."
}

// loginOverSSHTunnel exchanges the authenticated private Unix-socket tunnel
// for the remote single-user backend's session JWT (never logs the token).
func loginOverSSHTunnel(ctx context.Context, tunnelURL string) (string, UserInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(tunnelURL, "/")+"/api/auth/login", bytes.NewReader([]byte(`{}`)))
	if err != nil {
		return "", UserInfo{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", UserInfo{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", UserInfo{}, fmt.Errorf("remote sign-in failed (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var payload struct {
		Token string   `json:"token"`
		User  UserInfo `json:"user"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return "", UserInfo{}, err
	}
	if strings.TrimSpace(payload.Token) == "" {
		return "", UserInfo{}, errors.New("remote sign-in returned no session token")
	}
	if payload.User.ID == "" {
		payload.User.ID = "default"
	}
	if payload.User.Username == "" {
		payload.User.Username = "user"
	}
	return payload.Token, payload.User, nil
}

// resolveSSHConnection fills in the live loopback tunnel origin for an SSH
// desktopConnection without persisting an ephemeral port.
func resolveSSHConnection(owner string, c desktopConnection) desktopConnection {
	if c.Kind != desktopConnectionKindSSH || c.SSH == nil {
		return c
	}
	sshTunnels.EnsureStarted(owner, c)
	if u := sshTunnels.ActiveURL(c.ID); u != "" {
		c.Server = u
	} else {
		// Unreachable loopback port so reverse proxy fails fast with clean 502.
		c.Server = "http://127.0.0.1:1"
	}
	return c
}

// startSSHTunnels starts supervised SSH tunnels on app startup for all saved
// SSH machines and returns a shutdown hook that stops local ssh children
// without touching the remote always-on Linux boxes.
func (api *StreamingAPI) startSSHTunnels() context.CancelFunc {
	if !IsLocalMode() || IsMultiUserMode() {
		return func() {}
	}
	go func() {
		defer recoverDetachedGoroutine("ssh_tunnels_startup", "default")
		owner := GetDefaultUserID()
		desktopConnectionsMu.Lock()
		records, err := readDesktopConnections(owner)
		desktopConnectionsMu.Unlock()
		if err != nil {
			return
		}
		started := 0
		for _, c := range records {
			if c.Kind == desktopConnectionKindSSH && c.SSH != nil {
				sshTunnels.EnsureStarted(owner, c)
				started++
			}
		}
		if started > 0 {
			log.Printf("[SSH_TUNNEL] event=startup_reconnected count=%d", started)
		}
	}()
	return func() {
		sshTunnels.StopAll()
	}
}

func (api *StreamingAPI) handleSSHReconnect(w http.ResponseWriter, r *http.Request) {
	if !desktopConnectionGate(w, r) {
		return
	}
	owner := GetUserFromContext(r.Context()).UserID
	count := sshTunnels.ReconnectAll(owner)
	desktopJSON(w, map[string]any{"reconnecting": count})
}
