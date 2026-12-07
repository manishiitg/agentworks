//go:build windows

package server

import (
	"fmt"
	"log"
	"net"
)

func listenPrivateHTTPUnixSocket(path string) (net.Listener, func(), error) {
	log.Printf("[SERVER_UNIX] event=listen_refused os=windows reason=unsupported_platform")
	return nil, nil, fmt.Errorf("listen-unix is supported on Linux and macOS only")
}
