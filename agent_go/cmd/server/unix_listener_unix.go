//go:build !windows

package server

import (
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
)

// privateHTTPUnixListener wraps a private 0600 Unix domain socket listener and,
// on Linux, verifies peer UID via SO_PEERCRED before handing the connection to
// net/http so only this OS user (including sshd forwarding for this user) can
// connect.
type privateHTTPUnixListener struct {
	net.Listener
	osName    string
	checkPeer bool
	peerUID   func(net.Conn) (uint32, error)
	expectUID func() uint32
}

func (l *privateHTTPUnixListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if l.checkPeer {
			uid, credErr := l.peerUID(conn)
			if credErr != nil {
				_ = conn.Close()
				log.Printf("[SERVER_UNIX] event=peer_refused os=%s reason=peercred_failed", l.osName)
				continue
			}
			expected := l.expectUID()
			if uid != expected {
				_ = conn.Close()
				log.Printf("[SERVER_UNIX] event=peer_refused os=%s reason=peer_uid_mismatch peer_uid=%d expected_uid=%d", l.osName, uid, expected)
				continue
			}
		}
		return conn, nil
	}
}

func listenPrivateHTTPUnixSocket(path string) (net.Listener, func(), error) {
	osName := localAgentSocketHostOS
	if path == "" || !filepath.IsAbs(path) || strings.HasPrefix(path, "@") || strings.ContainsRune(path, 0) {
		log.Printf("[SERVER_UNIX] event=listen_refused os=%s reason=non_filesystem_socket", osName)
		return nil, nil, fmt.Errorf("listen-unix must be an absolute filesystem path")
	}
	listener, err := listenPrivateSocket(path)
	if err != nil {
		log.Printf("[SERVER_UNIX] event=listen_refused os=%s reason=listen_failed err=%q", osName, err.Error())
		return nil, nil, err
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSocket == 0 || !desktopSocketOwnedByUser(info) || info.Mode().Perm() != 0o600 {
		_ = listener.Close()
		_ = os.Remove(path)
		log.Printf("[SERVER_UNIX] event=listen_refused os=%s reason=socket_permissions_invalid", osName)
		return nil, nil, fmt.Errorf("listen-unix socket permissions could not be verified as owner-only 0600")
	}
	wrapped := &privateHTTPUnixListener{
		Listener:  listener,
		osName:    osName,
		checkPeer: osName == "linux",
		peerUID:   localAgentSocketPeerUID,
		expectUID: localAgentSocketExpectUID,
	}
	cleanup := func() {
		_ = wrapped.Close()
		_ = os.Remove(path)
	}
	return wrapped, cleanup, nil
}
