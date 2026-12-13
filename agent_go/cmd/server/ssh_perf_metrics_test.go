package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/mux"
)

type sshPerfLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *sshPerfLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *sshPerfLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestSSHProxyLatencyClassifyAndSummary(t *testing.T) {
	cases := []struct {
		method string
		path   string
		want   string
	}{
		{"POST", "/api/workspaces", sshProxyOpProjectList},
		{"GET", "/api/workflows/manifests", sshProxyOpProjectList},
		{"POST", "/api/query", sshProxyOpChatTurnStart},
		{"POST", "/api/agent-profiles/work/query", sshProxyOpChatTurnStart},
		{"GET", "/api/documents/notes/readme.md", sshProxyOpFileRead},
		{"GET", "/api/workspace-snapshots", sshProxyOpFileRead},
		{"GET", "/api/crew-code-files", sshProxyOpFileRead},
		{"GET", "/api/sessions/s1/file", sshProxyOpFileRead},
		{"GET", "/api/sessions/s1/events", sshProxyOpEventsRead},
		{"GET", "/api/sessions/s1/helper-events", sshProxyOpEventsRead},
		{"GET", "/api/chat-history/sessions/s1", sshProxyOpEventsRead},
		{"GET", "/api/poll-events", sshProxyOpEventsRead},
		{"GET", "/api/header-summary", sshProxyOpOther},
	}
	for _, tc := range cases {
		if got := classifySSHProxyOp(tc.method, tc.path); got != tc.want {
			t.Errorf("classifySSHProxyOp(%s, %s) = %q, want %q", tc.method, tc.path, got, tc.want)
		}
	}

	stats := newSSHProxyLatencyStats()
	connID := "conn-ssh-1"
	for _, d := range []time.Duration{10 * time.Millisecond, 20 * time.Millisecond, 30 * time.Millisecond, 200 * time.Millisecond} {
		stats.record(connID, sshProxyOpFileRead, http.StatusOK, d, false)
	}
	stats.record(connID, sshProxyOpFileRead, http.StatusGatewayTimeout, 6000*time.Millisecond, true)
	stats.recordCacheHit(connID, sshProxyOpFileRead)
	stats.recordCacheHit(connID, sshProxyOpFileRead)

	items := stats.drain()
	if len(items) != 1 {
		t.Fatalf("drain len = %d, want 1", len(items))
	}
	got := items[0]
	if got.Connection != connID || got.Op != sshProxyOpFileRead || got.Count != 5 || got.Timeouts != 1 || got.Errors5xx != 1 || got.CacheHits != 2 {
		t.Fatalf("summary = %+v", got)
	}
	if got.P50 != 30*time.Millisecond || got.Max != 6000*time.Millisecond {
		t.Fatalf("percentiles = p50:%v p95:%v max:%v", got.P50, got.P95, got.Max)
	}
	if !isSSHProxyTimeout(context.DeadlineExceeded, 0) || !isSSHProxyTimeout(nil, http.StatusGatewayTimeout) || isSSHProxyTimeout(errors.New("connection refused"), http.StatusBadGateway) {
		t.Fatalf("isSSHProxyTimeout classification mismatch")
	}

	var buf sshPerfLogBuffer
	prevOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prevOut) })
	logSSHProxyLatencySummary(5*time.Minute, items)

	line := buf.String()
	wantSubstrings := []string{
		"[SSH_PROXY_LATENCY]",
		"connection=conn-ssh-1",
		"op=file_read",
		"window=5m0s",
		"n=5",
		"p50=30ms",
		"max=6000ms",
		"timeouts=1",
		"err5xx=1",
		"cache_hit=2",
	}
	for _, want := range wantSubstrings {
		if !strings.Contains(line, want) {
			t.Errorf("log line %q missing %q", line, want)
		}
	}
}

func startFakeSSHUnixServer(t *testing.T, handler http.Handler) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "aw-ssh-perf-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	_ = os.Chmod(dir, 0700)
	sockPath := filepath.Join(dir, "remote.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("Listen unix: %v", err)
	}
	_ = os.Chmod(sockPath, 0600)
	srv := &http.Server{Handler: handler}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = ln.Close()
	})
	return sockPath
}

func TestSSHProxyLatencyRecordedThroughDesktopProxy(t *testing.T) {
	desktopTestEnvironment(t)
	sshProxyLatency.drain()
	t.Cleanup(func() { sshProxyLatency.drain() })

	remoteMux := http.NewServeMux()
	remoteMux.HandleFunc("/api/query", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	remoteMux.HandleFunc("/api/documents/readme.md", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("hello"))
	})
	remoteMux.HandleFunc("/api/sessions/s1/events", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusGatewayTimeout)
		_, _ = w.Write([]byte(`{"error":"timeout"}`))
	})
	sockPath := startFakeSSHUnixServer(t, remoteMux)

	connID := "aabbccddeeff00112233445566778899"
	readyCh := make(chan struct{})
	close(readyCh)
	sshTunnels.mu.Lock()
	sshTunnels.entries[connID] = &sshTunnelEntry{
		id:           connID,
		owner:        "owner",
		cfg:          desktopSSHConfig{Target: "example-box"},
		localSock:    sockPath,
		sessionToken: "ssh-jwt-test",
		state:        "online",
		readyCh:      readyCh,
	}
	sshTunnels.mu.Unlock()
	t.Cleanup(func() {
		sshTunnels.mu.Lock()
		delete(sshTunnels.entries, connID)
		sshTunnels.mu.Unlock()
	})

	nonSSHRemote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer nonSSHRemote.Close()

	if err := writeDesktopConnections("owner", []desktopConnection{
		{
			ID:     connID,
			Name:   "devbox",
			Kind:   desktopConnectionKindSSH,
			Server: sshTunnelOrigin(connID),
			SSH:    &desktopSSHConfig{Target: "example-box"},
		},
		{
			ID:     "online-server-1",
			Name:   "online",
			Kind:   "server",
			Server: nonSSHRemote.URL,
			Token:  "online-tok",
		},
	}); err != nil {
		t.Fatalf("writeDesktopConnections: %v", err)
	}

	api := &StreamingAPI{}
	call := func(cID, method, subPath string) int {
		r := desktopTestRequest(method, "/api/connections/"+cID+"/"+subPath, `{}`, "owner")
		r = mux.SetURLVars(r, map[string]string{"connection": cID, "path": subPath})
		w := httptest.NewRecorder()
		api.handleDesktopConnectionProxy(w, r)
		return w.Code
	}

	if code := call(connID, http.MethodPost, "api/query"); code != http.StatusOK {
		t.Fatalf("query status = %d", code)
	}
	if code := call(connID, http.MethodGet, "api/documents/readme.md"); code != http.StatusOK {
		t.Fatalf("documents status = %d", code)
	}
	if code := call(connID, http.MethodGet, "api/sessions/s1/events"); code != http.StatusGatewayTimeout {
		t.Fatalf("events status = %d", code)
	}
	// Non-SSH connection must not be recorded in sshProxyLatency.
	if code := call("online-server-1", http.MethodPost, "api/query"); code != http.StatusOK {
		t.Fatalf("online query status = %d", code)
	}

	got := map[string]sshProxyLatencySummary{}
	for _, item := range sshProxyLatency.drain() {
		if item.Connection != connID {
			t.Fatalf("unexpected non-SSH connection recorded: %+v", item)
		}
		got[item.Op] = item
	}
	if got[sshProxyOpChatTurnStart].Count != 1 {
		t.Fatalf("chat_turn_start = %+v", got[sshProxyOpChatTurnStart])
	}
	if got[sshProxyOpFileRead].Count != 1 {
		t.Fatalf("file_read = %+v", got[sshProxyOpFileRead])
	}
	if got[sshProxyOpEventsRead].Count != 1 || got[sshProxyOpEventsRead].Timeouts != 1 || got[sshProxyOpEventsRead].Errors5xx != 1 {
		t.Fatalf("events_read = %+v", got[sshProxyOpEventsRead])
	}
}

func TestSSHInventoryLatencyRecordedForSSHConnection(t *testing.T) {
	desktopTestEnvironment(t)
	sshProxyLatency.drain()
	t.Cleanup(func() { sshProxyLatency.drain() })

	remoteMux := http.NewServeMux()
	remoteMux.HandleFunc("/api/workspaces", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"workspaces":[]}`))
	})
	remoteMux.HandleFunc("/api/workflows/manifests", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"workflows":[]}`))
	})
	sockPath := startFakeSSHUnixServer(t, remoteMux)

	connID := "11223344556677889900aabbccddeeff"
	readyCh := make(chan struct{})
	close(readyCh)
	sshTunnels.mu.Lock()
	sshTunnels.entries[connID] = &sshTunnelEntry{
		id:           connID,
		owner:        "owner",
		cfg:          desktopSSHConfig{Target: "example-box"},
		localSock:    sockPath,
		sessionToken: "ssh-jwt-test",
		state:        "online",
		readyCh:      readyCh,
	}
	sshTunnels.mu.Unlock()
	t.Cleanup(func() {
		sshTunnels.mu.Lock()
		delete(sshTunnels.entries, connID)
		sshTunnels.mu.Unlock()
	})

	conn := desktopConnection{
		ID:     connID,
		Kind:   desktopConnectionKindSSH,
		Server: sshTunnelOrigin(connID),
		Token:  "ssh-jwt-test",
		SSH:    &desktopSSHConfig{Target: "example-box"},
	}
	api := &StreamingAPI{}
	_, status, _ := api.fetchDesktopConnectionInventory(context.Background(), connID, "owner", conn.Server, conn.Token, conn, "")
	if status != "connected" {
		t.Fatalf("inventory status = %q, want connected", status)
	}
	items := sshProxyLatency.drain()
	if len(items) != 1 || items[0].Connection != connID || items[0].Op != sshProxyOpProjectList || items[0].Count != 1 || items[0].Timeouts != 0 {
		t.Fatalf("inventory latency = %+v", items)
	}
}

func TestSSHTunnelReadyLogsDuration(t *testing.T) {
	desktopTestEnvironment(t)
	t.Setenv("AGENTWORKS_STATE_DIR", t.TempDir())

	remoteMux := http.NewServeMux()
	remoteMux.HandleFunc("/api/auth/login", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"token": "ssh-session-jwt-ready",
			"user":  map[string]string{"id": "default", "username": "devuser"},
		})
	})
	realSock := startFakeSSHUnixServer(t, remoteMux)

	// Fake ssh script parses -L <localSock>:<remoteSock>, symlinks localSock to the
	// in-process Unix socket server, and stays alive until terminated.
	fakeSSH := filepath.Join(t.TempDir(), "fake-ssh.sh")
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
	t.Setenv("TEST_REAL_SOCK", realSock)

	prevDo := sshCompanySetupDo
	sshCompanySetupDo = func(ctx context.Context, owner string, c desktopConnection, method, route, contentType string, body io.Reader) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	}
	t.Cleanup(func() { sshCompanySetupDo = prevDo })

	connID := "fedcba9876543210fedcba9876543210"
	sshVersionChecked.Store(connID, "test")
	t.Cleanup(func() { sshVersionChecked.Delete(connID) })

	var buf sshPerfLogBuffer
	prevOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prevOut) })

	mgr := newSSHTunnelManager()
	mgr.sshBin = func() string { return fakeSSH }
	t.Cleanup(func() { mgr.StopAll() })

	mgr.EnsureStarted("owner", desktopConnection{
		ID:   connID,
		Kind: desktopConnectionKindSSH,
		SSH:  &desktopSSHConfig{Target: "example-box", RemoteSock: "/home/u/agent.sock"},
	})
	waitCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := mgr.WaitReady(waitCtx, connID); err != nil {
		t.Fatalf("WaitReady: %v\nlogs:\n%s", err, buf.String())
	}

	// Wait for both tunnel_ready and the background company-setup goroutine so no
	// goroutine writes to log after t.Cleanup restores log.SetOutput.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		s := buf.String()
		if strings.Contains(s, "[SSH_TUNNEL] event=tunnel_ready") && strings.Contains(s, "[SSH_COMPANY_SETUP]") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	logs := buf.String()
	for _, want := range []string{
		"[SSH_TUNNEL] event=connection_registered",
		"target=example-box",
		"[SSH_TUNNEL] event=tunnel_ready",
		"connection=" + connID,
		"transport=unix_0600",
		"ms=",
		"socket_wait_ms=",
		"login_ms=",
	} {
		if !strings.Contains(logs, want) {
			t.Fatalf("tunnel_ready log missing %q:\n%s", want, logs)
		}
	}
	for _, line := range strings.Split(logs, "\n") {
		if strings.Contains(line, "event=tunnel_ready") && strings.Contains(line, "target=") {
			t.Fatalf("tunnel_ready must not repeat target= after connection_registered:\n%s", line)
		}
	}
}

func TestParseLinuxStatmRSSMB(t *testing.T) {
	// 38078 pages * 4096 bytes = 155,967,488 bytes = 148 MB.
	mb, ok := parseLinuxStatmRSSMB("364650 38078 12345 100 0 50000 0\n", 4096)
	if !ok || mb != 148 {
		t.Fatalf("parseLinuxStatmRSSMB = (%d, %t), want (148, true)", mb, ok)
	}
	if _, ok := parseLinuxStatmRSSMB("bad", 4096); ok {
		t.Fatalf("expected invalid statm to return ok=false")
	}
	if _, ok := parseLinuxStatmRSSMB("100 200", 0); ok {
		t.Fatalf("expected zero pageSize to return ok=false")
	}
}
