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
	sshTunnelHostPrefix      = "ssh-"
	sshTunnelHostSuffix      = ".agentworks.invalid"
)

type desktopSSHConfig struct {
	Target     string `json:"target"`
	Port       int    `json:"port,omitempty"`
	RemoteUser string `json:"remote_user,omitempty"`
	RemoteHome string `json:"remote_home,omitempty"`
	RemoteSock string `json:"remote_sock,omitempty"`
	RemoteArch string `json:"remote_arch,omitempty"`
	ServiceMgr string `json:"service_mgr,omitempty"`
	// IdentityFile is the key file chosen in Connect SSH machine, or the key made after a password sign-in (#6304).
	// Empty: ssh uses the Mac's usual keys. Only the path is saved, never the key.
	IdentityFile string `json:"identity_file,omitempty"`
}

func sshConnectionID(owner, target string, port int) string {
	digest := sha256.Sum256([]byte(fmt.Sprintf("%s\x00ssh\x00%s\x00%d", owner, strings.TrimSpace(target), port)))
	return hex.EncodeToString(digest[:16])
}

// sshTunnelOrigin returns the internal virtual HTTP origin used for an SSH
// desktopConnection. Requests to this host are intercepted by
// sshAwareDialContext and dialed exclusively over the Mac's private 0600 Unix
// tunnel socket — never DNS and never loopback TCP.
func sshTunnelOrigin(connID string) string {
	return "http://" + sshTunnelHostPrefix + strings.TrimSpace(connID) + sshTunnelHostSuffix
}

func sshTunnelConnIDFromAddr(addr string) (string, bool) {
	host := addr
	if h, _, err := net.SplitHostPort(addr); err == nil {
		host = h
	}
	host = strings.ToLower(strings.TrimSpace(host))
	if !strings.HasPrefix(host, sshTunnelHostPrefix) || !strings.HasSuffix(host, sshTunnelHostSuffix) {
		return "", false
	}
	id := strings.TrimSuffix(strings.TrimPrefix(host, sshTunnelHostPrefix), sshTunnelHostSuffix)
	if id == "" || strings.ContainsAny(id, "./:") {
		return "", false
	}
	return id, true
}

// sshAwareDialContext wraps a standard TCP DialContext so requests targeting an
// SSH connection's internal origin dial that connection's private 0600 Unix
// socket on the Mac instead of TCP or DNS.
func sshAwareDialContext(base func(ctx context.Context, network, addr string) (net.Conn, error)) func(ctx context.Context, network, addr string) (net.Conn, error) {
	if base == nil {
		base = (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if connID, ok := sshTunnelConnIDFromAddr(addr); ok {
			sockPath := sshTunnels.ActiveSocket(connID)
			if sockPath == "" {
				return nil, errors.New("SSH tunnel is offline")
			}
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", sockPath)
		}
		return base(ctx, network, addr)
	}
}

func sshPrivateSocketDir(sub string) string {
	base := os.TempDir()
	if root, err := workflowCLIStateRoot(); err == nil && len(root) < 60 {
		base = filepath.Join(root, sub)
	} else {
		base = filepath.Join(base, fmt.Sprintf("aw-%s-%d", sub, os.Getuid()))
	}
	_ = os.MkdirAll(base, 0700)
	_ = os.Chmod(base, 0700)
	return base
}

// sshControlSocketPath keys the shared SSH ControlMaster on the effective user,
// target, and port so a root -> normal-user handoff on an SSH config alias
// never reuses root's ControlMaster connection.
func sshControlSocketPath(target string, port int, overrideUser string) string {
	base := sshPrivateSocketDir("ssh-ctrl")
	digest := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%d", strings.TrimSpace(overrideUser), strings.TrimSpace(target), port)))
	// Keep path short for macOS 104-byte sun_path limit.
	return filepath.Join(base, "c-"+hex.EncodeToString(digest[:8])+".sock")
}

// sshLocalTunnelSocketPath returns a short owner-only Unix socket path on the
// Mac inside a 0700 directory for OpenSSH -L <local.sock>:<remote.sock>.
func sshLocalTunnelSocketPath(connID string) string {
	base := sshPrivateSocketDir("ssh-tunnels")
	digest := sha256.Sum256([]byte(strings.TrimSpace(connID)))
	return filepath.Join(base, "t-"+hex.EncodeToString(digest[:8])+".sock")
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

func sshEffectiveOverrideUser(cfg desktopSSHConfig) string {
	if cfg.RemoteUser != "" && !sshTargetHasUser(cfg.Target) {
		return cfg.RemoteUser
	}
	return ""
}

// buildSSHTunnelArgs constructs the exact argv for macOS /usr/bin/ssh without a shell.
// Forwards to a private local Unix socket (never loopback TCP) so other local
// accounts on the Mac cannot reach or authenticate against the remote backend.
func buildSSHTunnelArgs(cfg desktopSSHConfig, localSock string, controlPath string) []string {
	args := []string{
		"-N",
		"-o", "ExitOnForwardFailure=yes",
		"-o", "ServerAliveInterval=10",
		"-o", "ServerAliveCountMax=2",
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=10",
		"-o", "StrictHostKeyChecking=yes",
	}
	if controlPath != "" {
		args = append(args, "-o", "ControlPath="+controlPath, "-o", "ControlMaster=auto")
	} else {
		// Prevent OpenSSH from inheriting a stale ControlMaster from ~/.ssh/config
		// across network switches or after ControlMaster teardown (#9155).
		args = append(args, "-o", "ControlPath=none", "-o", "ControlMaster=no")
	}
	if cfg.Port > 0 {
		args = append(args, "-p", strconv.Itoa(cfg.Port))
	}
	// When root bootstrap handed off to a new non-root user on an SSH config
	// alias (no user@ in target), force -l <remoteUser> so ~/.ssh/config's
	// User root is never reused.
	if overrideUser := sshEffectiveOverrideUser(cfg); overrideUser != "" {
		args = append(args, "-l", overrideUser)
	}
	args = append(args, sshIdentityArgs(cfg.IdentityFile)...)
	args = append(args,
		"-L", fmt.Sprintf("%s:%s", localSock, resolveRemoteSocketPath(cfg)),
		"--", strings.TrimSpace(cfg.Target),
	)
	return args
}

func httpClientForUnixSocket(sockPath string, timeout time.Duration) *http.Client {
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", sockPath)
		},
		DisableKeepAlives: true,
	}
	return &http.Client{
		Transport:     transport,
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

type sshTunnelEntry struct {
	id             string
	owner          string
	cfg            desktopSSHConfig
	gen            uint64
	cancel         context.CancelFunc
	doneCh         chan struct{}
	nudgeCh        chan struct{}
	mu             sync.Mutex
	tokenMu        sync.Mutex
	localSock      string
	sessionToken   string // In-memory only; never persisted on disk.
	state          string // "connecting", "online", "reconnecting", "offline"
	lastErr        string
	readyCh        chan struct{}
	readyClose     sync.Once
	cmd            *exec.Cmd
	attemptCancel  context.CancelFunc
	inBackoff      bool
	nudgeReason    string
	lastProxyNudge time.Time
}

func (e *sshTunnelEntry) setAttemptCancel(cancel context.CancelFunc) {
	e.mu.Lock()
	e.attemptCancel = cancel
	e.mu.Unlock()
}

func (e *sshTunnelEntry) setInBackoff(v bool) {
	e.mu.Lock()
	e.inBackoff = v
	e.mu.Unlock()
}

func (e *sshTunnelEntry) drainNudge() bool {
	drained := false
	if e.nudgeCh != nil {
		for {
			select {
			case <-e.nudgeCh:
				drained = true
			default:
				goto done
			}
		}
	}
done:
	e.mu.Lock()
	if drained {
		e.nudgeReason = ""
	}
	e.mu.Unlock()
	return drained
}

// requestReconnect wakes a pending backoff wait or cancels an in-flight dial
// attempt immediately, returning the cancelled phase ("in_flight" or "backoff")
// when a retry/attempt was interrupted and "" when the tunnel is already online.
func (e *sshTunnelEntry) requestReconnect(reason string) string {
	e.mu.Lock()
	e.nudgeReason = reason
	cancelAttempt := e.attemptCancel
	phase := ""
	if cancelAttempt != nil {
		phase = "in_flight"
	} else if e.inBackoff {
		phase = "backoff"
	}
	e.mu.Unlock()
	if cancelAttempt != nil {
		cancelAttempt()
		return phase
	}
	if e.nudgeCh != nil {
		select {
		case e.nudgeCh <- struct{}{}:
		default:
		}
	}
	return phase
}

func (e *sshTunnelEntry) markReady(localSock, token string) {
	e.mu.Lock()
	e.localSock = localSock
	if token != "" {
		e.sessionToken = token
	}
	e.state = "online"
	e.lastErr = ""
	e.readyClose.Do(func() { close(e.readyCh) })
	e.mu.Unlock()
}

func (e *sshTunnelEntry) setState(state, errMsg string, localSock string) {
	e.mu.Lock()
	e.state = state
	e.lastErr = errMsg
	e.localSock = localSock
	e.mu.Unlock()
}

func (e *sshTunnelEntry) activeSocket() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.localSock == "" || e.state != "online" {
		return ""
	}
	return e.localSock
}

func (e *sshTunnelEntry) getToken() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.sessionToken
}

func (e *sshTunnelEntry) setToken(token string) {
	e.mu.Lock()
	e.sessionToken = token
	e.mu.Unlock()
}

func (e *sshTunnelEntry) status() (string, string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.state, e.lastErr
}

type sshTunnelManager struct {
	mu          sync.Mutex
	entries     map[string]*sshTunnelEntry
	nextGen     uint64
	supervisors map[string]map[uint64]context.CancelFunc
	sshBin      func() string
}

var sshTunnels = newSSHTunnelManager()

func newSSHTunnelManager() *sshTunnelManager {
	return &sshTunnelManager{
		entries:     map[string]*sshTunnelEntry{},
		supervisors: map[string]map[uint64]context.CancelFunc{},
		sshBin:      sshBinaryPath,
	}
}

func (m *sshTunnelManager) registerSupervisorLocked(connID string, gen uint64, cancel context.CancelFunc) []context.CancelFunc {
	if m.supervisors == nil {
		m.supervisors = map[string]map[uint64]context.CancelFunc{}
	}
	var toCancel []context.CancelFunc
	if existing := m.supervisors[connID]; existing != nil {
		for otherGen, otherCancel := range existing {
			if otherGen != gen {
				if otherCancel != nil {
					toCancel = append(toCancel, otherCancel)
				}
				delete(existing, otherGen)
			}
		}
	} else {
		m.supervisors[connID] = map[uint64]context.CancelFunc{}
	}
	m.supervisors[connID][gen] = cancel
	return toCancel
}

func (m *sshTunnelManager) unregisterSupervisor(connID string, gen uint64) {
	m.mu.Lock()
	if existing := m.supervisors[connID]; existing != nil {
		delete(existing, gen)
		if len(existing) == 0 {
			delete(m.supervisors, connID)
		}
	}
	m.mu.Unlock()
}

func (m *sshTunnelManager) cancelOtherSupervisors(connID string, keepGen uint64) int {
	m.mu.Lock()
	var toCancel []context.CancelFunc
	if existing := m.supervisors[connID]; existing != nil {
		for otherGen, otherCancel := range existing {
			if otherGen != keepGen {
				if otherCancel != nil {
					toCancel = append(toCancel, otherCancel)
				}
				delete(existing, otherGen)
			}
		}
	}
	m.mu.Unlock()
	for _, cancel := range toCancel {
		cancel()
	}
	return len(toCancel)
}

func (m *sshTunnelManager) isCurrentEntry(entry *sshTunnelEntry) bool {
	m.mu.Lock()
	cur := m.entries[entry.id]
	m.mu.Unlock()
	return cur == entry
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
	m.nextGen++
	gen := m.nextGen
	superseded := m.registerSupervisorLocked(conn.ID, gen, cancel)
	entry := &sshTunnelEntry{
		id:      conn.ID,
		owner:   owner,
		cfg:     *conn.SSH,
		gen:     gen,
		cancel:  cancel,
		doneCh:  make(chan struct{}),
		nudgeCh: make(chan struct{}, 1),
		state:   "connecting",
		readyCh: make(chan struct{}),
	}
	m.entries[conn.ID] = entry
	m.mu.Unlock()

	for _, oldCancel := range superseded {
		oldCancel()
	}
	if len(superseded) > 0 {
		log.Printf("[SSH_TUNNEL] event=retry_cancelled connection=%s reason=superseded cancelled_supervisors=%d", conn.ID, len(superseded))
	}

	go m.supervise(ctx, entry)
	return entry
}

func (m *sshTunnelManager) ActiveSocket(connID string) string {
	m.mu.Lock()
	entry := m.entries[connID]
	m.mu.Unlock()
	if entry == nil {
		return ""
	}
	return entry.activeSocket()
}

func (m *sshTunnelManager) HasEntry(connID string) bool {
	m.mu.Lock()
	_, ok := m.entries[connID]
	m.mu.Unlock()
	return ok
}

// NotifyProxyFailure nudges a running SSH tunnel after a proxied request times
// out or fails, rate-limited per connection so concurrent timeouts trigger one
// short health probe instead of a storm. If the probe fails, supervise recycles
// the half-open tunnel immediately instead of waiting for ServerAlive (#7112).
func (m *sshTunnelManager) NotifyProxyFailure(connID, reason string) bool {
	if connID == "" {
		return false
	}
	m.mu.Lock()
	entry := m.entries[connID]
	m.mu.Unlock()
	if entry == nil {
		return false
	}
	now := time.Now()
	entry.mu.Lock()
	if entry.state != "online" || entry.localSock == "" {
		entry.mu.Unlock()
		return false
	}
	if !entry.lastProxyNudge.IsZero() && now.Sub(entry.lastProxyNudge) < sshProxyNudgeCooldown {
		entry.mu.Unlock()
		return false
	}
	entry.lastProxyNudge = now
	if reason == "" {
		reason = "proxy_failure"
	}
	entry.nudgeReason = reason
	entry.mu.Unlock()
	select {
	case entry.nudgeCh <- struct{}{}:
	default:
	}
	return true
}

func (m *sshTunnelManager) SessionToken(connID string) string {
	m.mu.Lock()
	entry := m.entries[connID]
	m.mu.Unlock()
	if entry == nil {
		return ""
	}
	return entry.getToken()
}

func (m *sshTunnelManager) SetToken(connID, token string) {
	m.mu.Lock()
	entry := m.entries[connID]
	m.mu.Unlock()
	if entry != nil {
		entry.setToken(token)
	}
}

func (m *sshTunnelManager) ClearToken(connID string) {
	m.SetToken(connID, "")
}

func (m *sshTunnelManager) RefreshToken(ctx context.Context, connID string) (string, UserInfo, error) {
	m.mu.Lock()
	entry := m.entries[connID]
	m.mu.Unlock()
	if entry == nil {
		return "", UserInfo{}, errors.New("SSH tunnel is not running")
	}
	entry.tokenMu.Lock()
	defer entry.tokenMu.Unlock()
	sock := entry.activeSocket()
	if sock == "" {
		return "", UserInfo{}, errors.New("SSH tunnel is offline")
	}
	token, user, err := loginOverSSHUnixSocket(ctx, sock)
	if err != nil {
		return "", UserInfo{}, err
	}
	entry.setToken(token)
	return token, user, nil
}

type sshOnlineTunnel struct {
	owner, id string
	cfg       desktopSSHConfig
}

// Online lists the tunnels that are up, with the person who owns each.
func (m *sshTunnelManager) Online() []sshOnlineTunnel {
	m.mu.Lock()
	entries := make([]*sshTunnelEntry, 0, len(m.entries))
	for _, e := range m.entries {
		entries = append(entries, e)
	}
	m.mu.Unlock()
	out := []sshOnlineTunnel{}
	for _, e := range entries {
		if e.activeSocket() != "" {
			out = append(out, sshOnlineTunnel{owner: e.owner, id: e.id, cfg: e.cfg})
		}
	}
	return out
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
		if sock := entry.activeSocket(); sock != "" {
			return sock, nil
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
	var extraCancels []context.CancelFunc
	if existing := m.supervisors[connID]; existing != nil {
		for _, c := range existing {
			if c != nil {
				extraCancels = append(extraCancels, c)
			}
		}
		delete(m.supervisors, connID)
	}
	m.mu.Unlock()
	for _, c := range extraCancels {
		c()
	}
	if entry == nil {
		return
	}
	if entry.cancel != nil {
		entry.cancel()
	}
	entry.mu.Lock()
	cmd := entry.cmd
	sock := entry.localSock
	attemptCancel := entry.attemptCancel
	entry.attemptCancel = nil
	entry.state = "offline"
	entry.localSock = ""
	entry.sessionToken = ""
	entry.mu.Unlock()
	if attemptCancel != nil {
		attemptCancel()
	}
	terminateSSHProcess(cmd)
	if entry.doneCh != nil {
		select {
		case <-entry.doneCh:
		case <-time.After(500 * time.Millisecond):
		}
	}
	if !m.HasEntry(connID) {
		if sock != "" {
			_ = os.Remove(sock)
		}
		_ = os.Remove(sshLocalTunnelSocketPath(connID))
	}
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
	stopAllSSHPreviewForwarders()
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
	if len(entries) > 0 {
		sshCloseIdleConns()
	}
	for _, e := range entries {
		clearDesktopProxyUnreachable(e.id)
		if phase := e.requestReconnect("wake"); phase != "" {
			log.Printf("[SSH_TUNNEL] event=retry_cancelled connection=%s reason=reconnect_requested phase=%s", e.id, phase)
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

// Readiness probe, wake detection, backoff, and login deadlines (vars so tests can tighten them).
var (
	sshHealthProbeTimeout    = 2 * time.Second
	sshHealthProbeMaxTimeout = 4 * time.Second
	sshHealthWaitBudget      = 10 * time.Second
	sshHealthRetryInterval   = 150 * time.Millisecond
	sshLoginAttemptTimeout   = 4 * time.Second
	sshInitialBackoff        = 2 * time.Second
	sshWakeTickInterval      = 5 * time.Second
	sshWakeJumpThreshold     = 15 * time.Second
	sshProxyNudgeCooldown    = 10 * time.Second
	sshWallNow               = func() time.Time { return time.Now().Round(0) }
	sshCloseIdleConns        = closeIdleDesktopProxyConns
)

// sshStaleRouteReason classifies OpenSSH / syscall failures caused by a stale
// source address or dead route after a laptop network switch (#9155).
func sshStaleRouteReason(stderr string, err error) string {
	lower := strings.ToLower(stderr)
	switch {
	case errors.Is(err, syscall.EADDRNOTAVAIL) ||
		strings.Contains(lower, "can't assign requested address") ||
		strings.Contains(lower, "cannot assign requested address"):
		return "eaddrnotavail"
	case errors.Is(err, syscall.EHOSTUNREACH) ||
		strings.Contains(lower, "no route to host"):
		return "ehostunreach"
	case errors.Is(err, syscall.ENETUNREACH) ||
		strings.Contains(lower, "network is unreachable"):
		return "enetunreach"
	default:
		return ""
	}
}

// teardownSSHControlSocket asks any live ControlMaster on ctrlPath to exit
// cleanly and unlinks the socket so subsequent dials open a fresh transport.
func teardownSSHControlSocket(sshBin string, cfg desktopSSHConfig, ctrlPath string) bool {
	if ctrlPath == "" {
		return false
	}
	if _, err := os.Stat(ctrlPath); err != nil {
		return false
	}
	if sshBin != "" && strings.TrimSpace(cfg.Target) != "" {
		exitCtx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
		args := []string{
			"-S", ctrlPath,
			"-O", "exit",
			"-o", "BatchMode=yes",
		}
		if cfg.Port > 0 {
			args = append(args, "-p", strconv.Itoa(cfg.Port))
		}
		if overrideUser := sshEffectiveOverrideUser(cfg); overrideUser != "" {
			args = append(args, "-l", overrideUser)
		}
		args = append(args, "--", strings.TrimSpace(cfg.Target))
		_ = exec.CommandContext(exitCtx, sshBin, args...).Run()
		cancel()
	}
	_ = os.Remove(ctrlPath)
	return true
}

func waitForUnixSocket(ctx context.Context, sockPath string, procDone <-chan error) error {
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
			conn, err := net.DialTimeout("unix", sockPath, 300*time.Millisecond)
			if err == nil {
				_ = conn.Close()
				return nil
			}
		}
	}
}

// probeSSHUnixHealthOnce verifies that the forwarded Unix socket actually carries HTTP
// bytes end-to-end to the remote agent-server (any HTTP status < 500 proves the tunnel
// is live; a hung/half-open forward times out within timeout).
func probeSSHUnixHealthOnce(ctx context.Context, sockPath string, timeout time.Duration) error {
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://unix/api/health", nil)
	if err != nil {
		return err
	}
	hc := httpClientForUnixSocket(sockPath, timeout)
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	if resp.StatusCode >= http.StatusInternalServerError {
		return fmt.Errorf("remote health returned HTTP %d", resp.StatusCode)
	}
	return nil
}

// waitForSSHUnixHealth retries progressive-timeout /api/health reads over sockPath
// (starting at sshHealthProbeTimeout and stepping up to sshHealthProbeMaxTimeout) so
// brief WAN RTT spikes do not repeatedly kill freshly connected tunnels while dead
// sockets still fail within sshHealthWaitBudget (#7112).
func waitForSSHUnixHealth(ctx context.Context, sockPath string, procDone <-chan error) (int, error) {
	attempts := 0
	var lastErr error
	for {
		attempts++
		attemptTimeout := sshHealthProbeTimeout * time.Duration(attempts)
		if sshHealthProbeMaxTimeout > 0 && attemptTimeout > sshHealthProbeMaxTimeout {
			attemptTimeout = sshHealthProbeMaxTimeout
		}
		if attemptTimeout <= 0 {
			attemptTimeout = sshHealthProbeTimeout
		}
		probeErrCh := make(chan error, 1)
		probeCtx, probeCancel := context.WithCancel(ctx)
		go func(timeout time.Duration) {
			probeErrCh <- probeSSHUnixHealthOnce(probeCtx, sockPath, timeout)
		}(attemptTimeout)
		select {
		case err := <-probeErrCh:
			probeCancel()
			if err == nil {
				return attempts, nil
			}
			lastErr = err
		case err := <-procDone:
			probeCancel()
			if err == nil {
				return attempts, errors.New("SSH tunnel exited unexpectedly")
			}
			return attempts, err
		case <-ctx.Done():
			probeCancel()
			if lastErr != nil {
				return attempts, lastErr
			}
			return attempts, ctx.Err()
		}

		timer := time.NewTimer(sshHealthRetryInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			if lastErr != nil {
				return attempts, lastErr
			}
			return attempts, ctx.Err()
		case err := <-procDone:
			timer.Stop()
			if err == nil {
				return attempts, errors.New("SSH tunnel exited unexpectedly")
			}
			return attempts, err
		case <-timer.C:
		}
	}
}

func sshTunnelFailureReason(phase string, err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return phase + "_timeout"
	}
	return phase + "_failed"
}

func (m *sshTunnelManager) supervise(ctx context.Context, entry *sshTunnelEntry) {
	defer recoverDetachedGoroutine("ssh_tunnel_supervise", entry.id)
	initialBackoff := func() time.Duration {
		if sshInitialBackoff > 0 {
			return sshInitialBackoff
		}
		return 2 * time.Second
	}
	backoff := initialBackoff()
	const maxBackoff = 60 * time.Second
	localSock := sshLocalTunnelSocketPath(entry.id)
	defer func() {
		entry.setAttemptCancel(nil)
		entry.setInBackoff(false)
		m.unregisterSupervisor(entry.id, entry.gen)
		if m.isCurrentEntry(entry) {
			_ = os.Remove(localSock)
		}
		if entry.doneCh != nil {
			close(entry.doneCh)
		}
	}()

	// Log user@host once per connection; subsequent tunnel events carry connection=<id> only.
	logOnChange("ssh_tunnel_target:"+entry.id, "[SSH_TUNNEL] event=connection_registered connection=%s target=%s", entry.id, entry.cfg.Target)

	// Once per Mac app run (a setup that just installed counts): bring the machine to this app's bundle version.
	if _, checked := sshVersionChecked.Load(entry.id); !checked {
		upgradeCtx, upgradeCancel := context.WithTimeout(ctx, 5*time.Minute)
		upgradeSSHMachineIfOutdated(upgradeCtx, entry.owner, entry.id, entry.cfg)
		upgradeCancel()
	}

	forceFreshDial := false
	staleRouteFreshRedialed := false

	for {
		if ctx.Err() != nil || !m.isCurrentEntry(entry) {
			if m.isCurrentEntry(entry) {
				entry.setState("offline", "", "")
			}
			return
		}
		sshBin := m.sshBin()
		if sshBin == "" {
			entry.setState("offline", "OpenSSH (/usr/bin/ssh) is not installed on this computer.", "")
			log.Printf("[SSH_TUNNEL] event=start_failed connection=%s reason=ssh_missing", entry.id)
			return
		}

		// Ensure parent dir is strictly 0700 and clear any stale socket before ssh -L creates it.
		_ = os.MkdirAll(filepath.Dir(localSock), 0700)
		_ = os.Chmod(filepath.Dir(localSock), 0700)
		_ = os.Remove(localSock)

		// A key file that moved or changed can't connect; say so instead of a generic ssh refusal, and keep retrying
		// so it reconnects once the file is back or another one is chosen.
		if entry.cfg.IdentityFile != "" {
			if _, keyErr := resolveSSHIdentityFile(entry.cfg.IdentityFile); keyErr != nil {
				entry.setState("reconnecting", keyErr.Error(), "")
				logOnChange("ssh_tunnel_key:"+entry.id, "[SSH_TUNNEL] event=start_failed connection=%s reason=key_file_unusable", entry.id)
				entry.setInBackoff(true)
				timer := time.NewTimer(backoff)
				select {
				case <-ctx.Done():
					timer.Stop()
					entry.setInBackoff(false)
					return
				case <-entry.nudgeCh:
					timer.Stop()
					entry.setInBackoff(false)
					backoff = initialBackoff()
					continue
				case <-timer.C:
					entry.setInBackoff(false)
				}
				if backoff *= 2; backoff > maxBackoff {
					backoff = maxBackoff
				}
				continue
			}
		}

		ctrlPath := sshControlSocketPath(entry.cfg.Target, entry.cfg.Port, sshEffectiveOverrideUser(entry.cfg))
		ctrl := ""
		if !forceFreshDial {
			if _, statErr := os.Stat(ctrlPath); statErr == nil {
				ctrl = ctrlPath
			}
		}
		forceFreshDial = false
		args := buildSSHTunnelArgs(entry.cfg, localSock, ctrl)
		cmd := exec.CommandContext(ctx, sshBin, args...)
		var stderrBuf bytes.Buffer
		cmd.Stderr = &limitedBuffer{buf: &stderrBuf, max: 4096}

		attemptCtx, attemptCancel := context.WithCancel(ctx)
		entry.setAttemptCancel(attemptCancel)

		connectStart := time.Now()
		skipBackoff := false
		if startErr := cmd.Start(); startErr != nil {
			entry.setAttemptCancel(nil)
			cancelledDuringStart := attemptCtx.Err() != nil && ctx.Err() == nil
			attemptCancel()
			if cancelledDuringStart {
				skipBackoff = true
			} else {
				entry.setState("reconnecting", fmt.Sprintf("Could not start SSH tunnel: %v", startErr), "")
				log.Printf("[SSH_TUNNEL] event=exec_failed connection=%s reason=start_failed err=%v", entry.id, startErr)
			}
		} else {
			entry.mu.Lock()
			entry.cmd = cmd
			// Do not publish entry.localSock until health + login succeed in markReady,
			// so concurrent proxy callers never dial a half-open socket during startup.
			entry.localSock = ""
			if entry.state != "online" {
				entry.state = "connecting"
			}
			entry.mu.Unlock()

			procDone := make(chan error, 1)
			procExited := make(chan struct{})
			go func() {
				procDone <- cmd.Wait()
				close(procExited)
			}()

			waitCtx, waitCancel := context.WithTimeout(attemptCtx, 12*time.Second)
			readyErr := waitForUnixSocket(waitCtx, localSock, procDone)
			waitCancel()
			socketWaitMs := time.Since(connectStart).Milliseconds()

			var healthMs, loginMs int64
			healthAttempts := 0
			token := ""
			if readyErr == nil {
				// Enforce owner-only 0600 permissions on the Mac tunnel socket inside the 0700 dir.
				if chmodErr := os.Chmod(localSock, 0600); chmodErr != nil {
					log.Printf("[SSH_TUNNEL] event=socket_chmod_failed connection=%s reason=chmod_failed err=%v", entry.id, chmodErr)
				}
				// Verify the forwarded socket actually passes HTTP bytes before running login,
				// so a dead/not-yet-forwarding socket or stale ControlMaster fails fast instead of hanging.
				healthStart := time.Now()
				healthCtx, healthCancel := context.WithTimeout(attemptCtx, sshHealthWaitBudget)
				healthAttempts, readyErr = waitForSSHUnixHealth(healthCtx, localSock, procDone)
				healthCancel()
				healthMs = time.Since(healthStart).Milliseconds()
				if readyErr != nil && attemptCtx.Err() == nil {
					log.Printf("[SSH_TUNNEL] event=tunnel_login_warn connection=%s reason=%s health_ms=%d attempts=%d err=%v",
						entry.id, sshTunnelFailureReason("health", readyErr), healthMs, healthAttempts, readyErr)
				} else if readyErr == nil {
					// Mint an in-memory session JWT over the verified private Unix socket.
					loginStart := time.Now()
					loginCtx, loginCancel := context.WithTimeout(attemptCtx, sshLoginAttemptTimeout)
					var loginErr error
					token, _, loginErr = loginOverSSHUnixSocket(loginCtx, localSock)
					loginCancel()
					loginMs = time.Since(loginStart).Milliseconds()
					if loginErr != nil {
						if attemptCtx.Err() == nil {
							log.Printf("[SSH_TUNNEL] event=tunnel_login_warn connection=%s reason=%s health_ms=%d login_ms=%d err=%v",
								entry.id, sshTunnelFailureReason("login", loginErr), healthMs, loginMs, loginErr)
						}
						readyErr = loginErr
					}
				}
			}

			entry.setAttemptCancel(nil)
			attemptCancelled := attemptCtx.Err() != nil && ctx.Err() == nil
			attemptCancel()

			if readyErr == nil {
				if !m.isCurrentEntry(entry) {
					terminateSSHProcess(cmd)
					select {
					case <-procExited:
					case <-time.After(1 * time.Second):
					}
					return
				}
				backoff = initialBackoff()
				staleRouteFreshRedialed = false
				cancelledSups := m.cancelOtherSupervisors(entry.id, entry.gen)
				drainedNudge := entry.drainNudge()
				if cancelledSups > 0 || drainedNudge {
					log.Printf("[SSH_TUNNEL] event=retry_cancelled connection=%s reason=tunnel_ready cancelled_supervisors=%d drained_nudge=%t",
						entry.id, cancelledSups, drainedNudge)
				}
				// Capture wall/monotonic baseline before markReady unblocks WaitReady callers
				// so a sleep/wake jump right after readiness is never missed.
				lastWall := sshWallNow()
				lastMono := time.Now()
				entry.markReady(localSock, token)
				clearDesktopProxyUnreachable(entry.id)
				log.Printf("[SSH_TUNNEL] event=tunnel_ready connection=%s transport=unix_0600 ms=%d socket_wait_ms=%d health_ms=%d health_attempts=%d login_ms=%d",
					entry.id, time.Since(connectStart).Milliseconds(), socketWaitMs, healthMs, healthAttempts, loginMs)
				if token != "" {
					go pushCompanySetupToSSH(entry.owner, entry.id, entry.cfg)
					go checkSSHSandboxIfMissing(entry.owner, entry.id, entry.cfg)
					go syncSSHMachineIDIfMissing(entry.owner, entry.id, localSock, token)
				}

				// Stay in the inner wait loop across healthy wake/proxy probes so we never leak
				// or respawn an already-healthy ssh child process. Also watch wall-clock vs
				// monotonic time to detect macOS sleep/wake immediately instead of waiting 20s
				// for OpenSSH ServerAlive (#7112).
				connected := true
				wakeTicker := time.NewTicker(sshWakeTickInterval)
				recycleIfUnhealthy := func(trigger string) bool {
					probeStart := time.Now()
					herr := probeSSHUnixHealthOnce(ctx, localSock, sshHealthProbeTimeout)
					probeMs := time.Since(probeStart).Milliseconds()
					if herr == nil {
						log.Printf("[SSH_TUNNEL] event=wake_probe_ok connection=%s trigger=%s ms=%d", entry.id, trigger, probeMs)
						return false
					}
					terminateSSHProcess(cmd)
					select {
					case <-procExited:
					case <-time.After(1 * time.Second):
					}
					if m.isCurrentEntry(entry) {
						_ = os.Remove(localSock)
					}
					teardownSSHControlSocket(sshBin, entry.cfg, ctrlPath)
					sshCloseIdleConns()
					forceFreshDial = true
					entry.setState("reconnecting", "Reconnecting after "+trigger, "")
					log.Printf("[SSH_TUNNEL] event=tunnel_recycled connection=%s ms=%d reason=%s_probe_failed", entry.id, probeMs, trigger)
					skipBackoff = true
					return true
				}
				for connected {
					select {
					case <-ctx.Done():
						wakeTicker.Stop()
						terminateSSHProcess(cmd)
						if m.isCurrentEntry(entry) {
							_ = os.Remove(localSock)
						}
						return
					case exitErr := <-procDone:
						if m.isCurrentEntry(entry) {
							_ = os.Remove(localSock)
						}
						teardownSSHControlSocket(sshBin, entry.cfg, ctrlPath)
						sshCloseIdleConns()
						forceFreshDial = true
						msg := summarizeSSHStderr(stderrBuf.String(), exitErr)
						entry.setState("reconnecting", msg, "")
						log.Printf("[SSH_TUNNEL] event=tunnel_exited connection=%s backoff=%s reason=%q", entry.id, backoff, msg)
						connected = false
					case <-wakeTicker.C:
						nowWall := sshWallNow()
						nowMono := time.Now()
						wallElapsed := nowWall.Sub(lastWall)
						monoElapsed := nowMono.Sub(lastMono)
						lastWall = nowWall
						lastMono = nowMono
						sleepGap := wallElapsed - monoElapsed
						if sleepGap >= sshWakeJumpThreshold {
							log.Printf("[SSH_TUNNEL] event=sleep_wake_detected connection=%s sleep_s=%d", entry.id, int(sleepGap.Seconds()))
							if recycleIfUnhealthy("sleep_wake") {
								connected = false
							}
						}
					case <-entry.nudgeCh:
						entry.mu.Lock()
						trigger := entry.nudgeReason
						entry.nudgeReason = ""
						entry.mu.Unlock()
						if trigger == "" {
							trigger = "wake"
						}
						if recycleIfUnhealthy(trigger) {
							connected = false
						}
					}
				}
				wakeTicker.Stop()
			} else {
				terminateSSHProcess(cmd)
				select {
				case <-procExited:
				case <-time.After(1 * time.Second):
				}
				if m.isCurrentEntry(entry) {
					_ = os.Remove(localSock)
				}
				if ctx.Err() != nil || !m.isCurrentEntry(entry) {
					return
				}
				if attemptCancelled {
					entry.drainNudge()
					if ctrl != "" {
						teardownSSHControlSocket(sshBin, entry.cfg, ctrl)
					}
					sshCloseIdleConns()
					forceFreshDial = true
					staleRouteFreshRedialed = false
					skipBackoff = true
				} else {
					stderrStr := stderrBuf.String()
					if staleRoute := sshStaleRouteReason(stderrStr, readyErr); staleRoute != "" {
						ctrlRemoved := teardownSSHControlSocket(sshBin, entry.cfg, ctrlPath)
						sshCloseIdleConns()
						forceFreshDial = true
						if !staleRouteFreshRedialed || ctrlRemoved {
							staleRouteFreshRedialed = true
							skipBackoff = true
							log.Printf("[SSH_TUNNEL] event=stale_route_reset connection=%s cause=%s control_removed=%t idle_conns_closed=true redial=immediate",
								entry.id, staleRoute, ctrlRemoved)
						} else {
							logOnChange("ssh_stale_route_backoff:"+entry.id+":"+staleRoute,
								"[SSH_TUNNEL] event=stale_route_reset connection=%s cause=%s control_removed=false idle_conns_closed=true redial=backoff",
								entry.id, staleRoute)
						}
					} else {
						staleRouteFreshRedialed = false
						// A failed health/login over a reused ControlMaster often means the master is half-open;
						// evict it so the next attempt opens a fresh SSH transport.
						if ctrl != "" {
							teardownSSHControlSocket(sshBin, entry.cfg, ctrl)
							sshCloseIdleConns()
						}
					}
					msg := summarizeSSHStderr(stderrStr, readyErr)
					entry.setState("reconnecting", msg, "")
					log.Printf("[SSH_TUNNEL] event=tunnel_connect_failed connection=%s ms=%d socket_wait_ms=%d health_ms=%d login_ms=%d backoff=%s reason=%q",
						entry.id, time.Since(connectStart).Milliseconds(), socketWaitMs, healthMs, loginMs, backoff, msg)
				}
			}
		}

		if skipBackoff {
			backoff = initialBackoff()
			continue
		}

		entry.setInBackoff(true)
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			entry.setInBackoff(false)
			return
		case <-entry.nudgeCh:
			timer.Stop()
			entry.setInBackoff(false)
			backoff = initialBackoff()
			staleRouteFreshRedialed = false
			forceFreshDial = true
		case <-timer.C:
			entry.setInBackoff(false)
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

const sshLoginRefused = "SSH authentication was refused. Check your SSH key or sign in interactively."

func sshLoginWasRefused(id string) bool {
	_, detail := sshTunnels.Status(id)
	return detail == sshLoginRefused
}

func summarizeSSHStderr(stderr string, err error) string {
	lower := strings.ToLower(stderr)
	switch {
	case strings.Contains(lower, "remote host identification has changed"):
		return "Host key changed on this SSH machine. Check ~/.ssh/known_hosts before reconnecting."
	case strings.Contains(lower, "host key verification failed"):
		return "This SSH host is not in your known_hosts yet. Complete interactive verification to trust it."
	case strings.Contains(lower, "permission denied"):
		return sshLoginRefused
	case strings.Contains(lower, "could not resolve hostname"):
		return "Could not resolve the machine's name. Check the spelling, or use its IP address."
	case strings.Contains(lower, "connection refused"):
		return "The machine refused the SSH connection: SSH isn't running there or uses another port. Check the port."
	case strings.Contains(lower, "can't assign requested address") || strings.Contains(lower, "cannot assign requested address"):
		return "This Mac's network address changed while connecting. Retrying on a fresh connection."
	case strings.Contains(lower, "no route to host") || strings.Contains(lower, "network is unreachable"):
		return "This Mac has no route to the machine. Join its network or VPN, then try again."
	case strings.Contains(lower, "operation timed out") || strings.Contains(lower, "timed out"):
		return "Nothing answered on the machine's SSH port. Check the address and port, and that this Mac can reach it (same network or VPN)."
	case strings.Contains(lower, "forwarding failed") || strings.Contains(lower, "connect_to") || strings.Contains(lower, "open failed"):
		return "SSH connected, but AgentWorks is not listening on its Unix socket yet."
	}
	// The last line is the reason: setup scripts print progress first (systemctl's "Created symlink …") and their
	// error last, and ssh prints its own complaint after any banner.
	lines := strings.Split(stderr, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		trimmed := strings.TrimSpace(lines[i])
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

// loginOverSSHUnixSocket exchanges the authenticated private 0600 Unix-socket
// tunnel for the remote single-user backend's session JWT (never logs the token).
func loginOverSSHUnixSocket(ctx context.Context, sockPath string) (string, UserInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://unix/api/auth/login", bytes.NewReader([]byte(`{}`)))
	if err != nil {
		return "", UserInfo{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	client := httpClientForUnixSocket(sockPath, 10*time.Second)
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

// resolveSSHConnection fills in the internal Unix-socket-backed origin and
// in-memory session JWT for an SSH desktopConnection (no loopback TCP port and
// no persisted remote token).
func resolveSSHConnection(owner string, c desktopConnection) desktopConnection {
	if c.Kind != desktopConnectionKindSSH || c.SSH == nil {
		return c
	}
	sshTunnels.EnsureStarted(owner, c)
	c.Server = sshTunnelOrigin(c.ID)
	token := sshTunnels.SessionToken(c.ID)
	if token == "" && sshTunnels.ActiveSocket(c.ID) != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if fresh, _, err := sshTunnels.RefreshToken(ctx, c.ID); err == nil {
			token = fresh
		}
		cancel()
	}
	c.Token = token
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
