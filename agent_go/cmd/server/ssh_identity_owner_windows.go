//go:build windows

package server

import "os"

// fileOwnedByCurrentUser: SSH machines are set up from the Mac app; Windows has no owner check here.
func fileOwnedByCurrentUser(info os.FileInfo) bool { return true }
