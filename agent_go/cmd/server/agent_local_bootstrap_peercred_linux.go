//go:build linux

package server

import (
	"errors"
	"net"
	"syscall"

	"golang.org/x/sys/unix"
)

func readLinuxPeerUID(conn net.Conn) (uint32, error) {
	sc, ok := conn.(syscall.Conn)
	if !ok {
		return 0, errors.New("connection does not expose raw socket")
	}
	raw, err := sc.SyscallConn()
	if err != nil {
		return 0, err
	}
	var (
		uid     uint32
		credErr error
	)
	if ctrlErr := raw.Control(func(fd uintptr) {
		ucred, err := unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		if err != nil {
			credErr = err
			return
		}
		uid = ucred.Uid
	}); ctrlErr != nil {
		return 0, ctrlErr
	}
	if credErr != nil {
		return 0, credErr
	}
	return uid, nil
}
