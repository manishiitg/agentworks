//go:build !windows

package server

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The private HTTP Unix socket must enforce 0700 dir + 0600 socket permissions,
// check Linux SO_PEERCRED UID matching, reject mismatched UIDs, and remove the
// socket file on cleanup.
func TestPrivateHTTPUnixSocketPermissionsAndPeerUID(t *testing.T) {
	origOS, origPeer, origExpect := localAgentSocketHostOS, localAgentSocketPeerUID, localAgentSocketExpectUID
	t.Cleanup(func() {
		localAgentSocketHostOS, localAgentSocketPeerUID, localAgentSocketExpectUID = origOS, origPeer, origExpect
	})
	localAgentSocketHostOS = "linux"
	localAgentSocketExpectUID = func() uint32 { return 1000 }

	// Reject relative or abstract socket paths.
	for _, bad := range []string{"", "relative.sock", "@abstract"} {
		if _, _, err := listenPrivateHTTPUnixSocket(bad); err == nil {
			t.Fatalf("listenPrivateHTTPUnixSocket(%q) succeeded, want error", bad)
		}
	}

	// Use a short /tmp path so Unix socket sun_path stays well under 104 bytes on macOS/Linux.
	dir, err := os.MkdirTemp("", "aw-unix-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sockDir := filepath.Join(dir, "run")
	sockPath := filepath.Join(sockDir, "agent.sock")

	peerUID := uint32(1000)
	localAgentSocketPeerUID = func(net.Conn) (uint32, error) { return peerUID, nil }

	ln, cleanup, err := listenPrivateHTTPUnixSocket(sockPath)
	if err != nil {
		t.Fatalf("listenPrivateHTTPUnixSocket failed: %v", err)
	}

	dirInfo, err := os.Lstat(sockDir)
	if err != nil || dirInfo.Mode().Perm() != 0o700 {
		cleanup()
		t.Fatalf("socket dir mode = %o, want 0700 (err=%v)", dirInfo.Mode().Perm(), err)
	}
	sockInfo, err := os.Lstat(sockPath)
	if err != nil || sockInfo.Mode()&os.ModeSocket == 0 || sockInfo.Mode().Perm() != 0o600 {
		cleanup()
		t.Fatalf("socket mode = %v, want 0600 socket (err=%v)", sockInfo.Mode(), err)
	}

	srv := &http.Server{
		Handler: withUnixSocketRequest(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !isUnixSocketRequest(r) {
				http.Error(w, "missing unix marker", http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte("ok:" + r.RemoteAddr))
		})),
	}
	go func() { _ = srv.Serve(ln) }()

	client := &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", sockPath)
			},
			DisableKeepAlives: true,
		},
	}

	// Matching UID succeeds.
	resp, err := client.Get("http://unix/ping")
	if err != nil {
		cleanup()
		t.Fatalf("matching UID request failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "ok:127.0.0.1:0" {
		cleanup()
		t.Fatalf("unexpected response: status=%d body=%q", resp.StatusCode, string(body))
	}

	// Mismatched UID is closed at Accept before reaching HTTP handlers.
	peerUID = 2000
	if resp, err := client.Get("http://unix/ping"); err == nil {
		resp.Body.Close()
		cleanup()
		t.Fatalf("mismatched UID unexpectedly got HTTP %d", resp.StatusCode)
	}

	// Peercred read error is also rejected.
	localAgentSocketPeerUID = func(net.Conn) (uint32, error) { return 0, errors.New("boom") }
	if resp, err := client.Get("http://unix/ping"); err == nil {
		resp.Body.Close()
		cleanup()
		t.Fatalf("peercred failure unexpectedly got HTTP %d", resp.StatusCode)
	}

	_ = srv.Close()
	cleanup()
	if _, err := os.Lstat(sockPath); !os.IsNotExist(err) {
		t.Fatalf("socket file still exists after cleanup: err=%v", err)
	}
}
