//go:build !windows

package server

import (
	"bytes"
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentworksclient"
)

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestLocalAgentSocketRefusesAbstractAndPermissivePaths(t *testing.T) {
	for _, bad := range []string{"@agentworks-abstract", "\x00agentworks-abstract", "relative/agentbridge.sock"} {
		if ln, err := listenLocalAgentSocket(bad); ln != nil || err == nil {
			if ln != nil {
				ln.Close()
			}
			t.Fatalf("expected non-filesystem path %q to be refused", bad)
		}
	}

	root, err := os.MkdirTemp("", "aw-perm-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	if err := os.Chmod(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if ln, err := listenLocalAgentSocket(filepath.Join(root, "agentbridge.sock")); ln != nil || err == nil {
		if ln != nil {
			ln.Close()
		}
		t.Fatal("expected 0755 parent directory to be refused")
	}

	priv := filepath.Join(root, "priv")
	if err := os.MkdirAll(priv, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(priv, "agentbridge.sock")
	if err := os.Symlink(filepath.Join(root, "outside.sock"), link); err != nil {
		t.Fatal(err)
	}
	if ln, err := listenLocalAgentSocket(link); ln != nil || err == nil {
		if ln != nil {
			ln.Close()
		}
		t.Fatal("expected symlink socket path to be refused")
	}
}

func TestLocalAgentSocketLinuxPeerCredAllowAndRefuse(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("SO_PEERCRED verification runs on Linux")
	}
	_ = newTriggerLinkEnv(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("DEFAULT_USER_ID", "owner")
	t.Setenv("AUTH_SECRET", "local-peercred-fixture-key")
	localAppLogin.family, localAppLogin.access = "", ""

	root, err := os.MkdirTemp("", "aw-lin-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	sockPath := filepath.Join(root, "local-app", "agentbridge.sock")

	var logs lockedBuffer
	prevOut := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(prevOut) })
	logOnChangeLast.Delete("local_bootstrap|allow|linux")

	mux := http.NewServeMux()
	mux.HandleFunc("/api/external/v1/ping", func(w http.ResponseWriter, r *http.Request) {
		if !fromLocalAppSocket(r) {
			http.Error(w, "missing local socket context", http.StatusForbidden)
			return
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			http.Error(w, "missing injected bearer token", http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/api/workflows", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	origExpect := localAgentSocketExpectUID
	origPeer := localAgentSocketPeerUID
	t.Cleanup(func() {
		localAgentSocketExpectUID = origExpect
		localAgentSocketPeerUID = origPeer
	})

	ln, err := serveLocalAgentSocket(mux, sockPath)
	if err != nil {
		t.Fatalf("serveLocalAgentSocket: %v", err)
	}
	defer ln.Close()

	// Verify 0700 dir + 0600 socket permissions.
	if info, err := os.Lstat(filepath.Dir(sockPath)); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("expected 0700 socket dir, got %v %v", info, err)
	}
	if info, err := os.Lstat(sockPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 socket, got %v %v", info, err)
	}

	newClient := func() *http.Client {
		return &http.Client{
			Timeout: 3 * time.Second,
			Transport: &http.Transport{
				DisableKeepAlives: true,
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return (&net.Dialer{}).DialContext(ctx, "unix", sockPath)
				},
			},
		}
	}

	// 1. Real kernel SO_PEERCRED UID matches current user: messaging route allowed,
	// non-messaging route blocked (404), and allow log emitted once via logOnChange.
	client := newClient()
	for i := 0; i < 2; i++ {
		resp, err := client.Get(agentworksclient.LocalAppServer + "/api/external/v1/ping")
		if err != nil {
			t.Fatalf("allowed request %d failed: %v", i, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("allowed request %d status = %d, want 200", i, resp.StatusCode)
		}
	}
	blocked, err := client.Get(agentworksclient.LocalAppServer + "/api/workflows")
	if err != nil {
		t.Fatalf("blocked route request error: %v", err)
	}
	blocked.Body.Close()
	if blocked.StatusCode != http.StatusNotFound {
		t.Fatalf("non-messaging route status = %d, want 404", blocked.StatusCode)
	}
	if got := strings.Count(logs.String(), "[AGENTBRIDGE] event=local_bootstrap_allow os=linux"); got != 1 {
		t.Fatalf("expected allow log once via logOnChange, got %d:\n%s", got, logs.String())
	}

	// 2. Mismatched peer UID (real SO_PEERCRED reads current euid, expected UID differs):
	// server closes connection before HTTP handler runs and logs reason=peer_uid_mismatch.
	ul := ln.(*localAppUnixListener)
	ul.expectUID = func() uint32 { return uint32(os.Geteuid()) + 1 }
	if resp, err := newClient().Get(agentworksclient.LocalAppServer + "/api/external/v1/ping"); err == nil {
		resp.Body.Close()
		t.Fatalf("expected mismatched peer UID connection to be closed, got status %d", resp.StatusCode)
	}
	if !strings.Contains(logs.String(), "event=local_bootstrap_refused os=linux reason=peer_uid_mismatch") {
		t.Fatalf("expected peer_uid_mismatch refusal log, got:\n%s", logs.String())
	}

	// 3. SO_PEERCRED read failure: server closes connection and logs reason=peercred_failed.
	ul.expectUID = origExpect
	ul.peerUID = func(net.Conn) (uint32, error) { return 0, errors.New("getsockopt failed") }
	if resp, err := newClient().Get(agentworksclient.LocalAppServer + "/api/external/v1/ping"); err == nil {
		resp.Body.Close()
		t.Fatalf("expected failed SO_PEERCRED connection to be closed, got status %d", resp.StatusCode)
	}
	if !strings.Contains(logs.String(), "event=local_bootstrap_refused os=linux reason=peercred_failed") {
		t.Fatalf("expected peercred_failed refusal log, got:\n%s", logs.String())
	}
}
