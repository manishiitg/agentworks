//go:build !windows

package server

import (
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Test hook for deterministic Linux SO_PEERCRED tests.
var (
	localAgentSocketPeerUID    = readLinuxPeerUID
	localAgentSocketExpectUID  = func() uint32 { return uint32(os.Geteuid()) }
	localAgentSocketHostOS     = runtime.GOOS
)

type localAppUnixListener struct {
	net.Listener
	osName    string
	checkPeer bool
	peerUID   func(net.Conn) (uint32, error)
	expectUID func() uint32
}

func (l *localAppUnixListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if l.checkPeer {
			uid, credErr := l.peerUID(conn)
			if credErr != nil {
				_ = conn.Close()
				log.Printf("[AGENTBRIDGE] event=local_bootstrap_refused os=%s reason=peercred_failed", l.osName)
				continue
			}
			expected := l.expectUID()
			if uid != expected {
				_ = conn.Close()
				log.Printf("[AGENTBRIDGE] event=local_bootstrap_refused os=%s reason=peer_uid_mismatch peer_uid=%d expected_uid=%d", l.osName, uid, expected)
				continue
			}
			logOnChange("local_bootstrap|allow|"+l.osName, "[AGENTBRIDGE] event=local_bootstrap_allow os=%s owner=%s uid=%d", l.osName, GetDefaultUserID(), uid)
			return conn, nil
		}
		logOnChange("local_bootstrap|allow|"+l.osName, "[AGENTBRIDGE] event=local_bootstrap_allow os=%s owner=%s", l.osName, GetDefaultUserID())
		return conn, nil
	}
}

func listenLocalAgentSocket(path string) (net.Listener, error) {
	osName := localAgentSocketHostOS
	if path == "" || !filepath.IsAbs(path) || strings.HasPrefix(path, "@") || strings.ContainsRune(path, 0) {
		log.Printf("[AGENTBRIDGE] event=local_bootstrap_refused os=%s reason=non_filesystem_socket", osName)
		return nil, fmt.Errorf("local app socket must be an absolute filesystem path")
	}
	listener, err := listenPrivateSocket(path)
	if err != nil {
		log.Printf("[AGENTBRIDGE] event=local_bootstrap_refused os=%s reason=listen_failed", osName)
		return nil, err
	}
	// Re-verify owner and 0600 permissions on the bound socket before accepting connections.
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSocket == 0 || !desktopSocketOwnedByUser(info) || info.Mode().Perm() != 0o600 {
		_ = listener.Close()
		log.Printf("[AGENTBRIDGE] event=local_bootstrap_refused os=%s reason=socket_permissions_invalid", osName)
		return nil, fmt.Errorf("local app socket permissions could not be verified as owner-only 0600")
	}
	return &localAppUnixListener{
		Listener:  listener,
		osName:    osName,
		checkPeer: osName == "linux",
		peerUID:   localAgentSocketPeerUID,
		expectUID: localAgentSocketExpectUID,
	}, nil
}
