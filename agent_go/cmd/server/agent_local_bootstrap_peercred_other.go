//go:build !linux && !windows

package server

import (
	"errors"
	"net"
)

func readLinuxPeerUID(_ net.Conn) (uint32, error) {
	return 0, errors.New("SO_PEERCRED is only available on Linux")
}
