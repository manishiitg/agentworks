//go:build !windows

package server

import (
	"os"
	"syscall"
)

// fileOwnedByCurrentUser: a key file chosen in Connect SSH machine must belong to the person running the app.
func fileOwnedByCurrentUser(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid()
}
