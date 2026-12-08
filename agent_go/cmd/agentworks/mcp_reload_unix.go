//go:build !windows

package main

import (
	"io"
	"os"
	"syscall"
	"time"
)

// reloadableStdin returns stdin as a file that supports read deadlines, so the
// reader can stop between messages without a read in progress when the process
// re-execs. A pipe or socket qualifies; anything else serves without reloading.
func reloadableStdin(in io.Reader) (*os.File, bool) {
	if f, ok := in.(*os.File); !ok || f != os.Stdin {
		return nil, false
	}
	if syscall.SetNonblock(0, true) != nil {
		return nil, false
	}
	f := os.NewFile(0, "/dev/stdin")
	reloadStdin = f // a dropped *os.File would close fd 0 when collected
	if f.SetReadDeadline(time.Time{}) != nil {
		_ = syscall.SetNonblock(0, false)
		return nil, false
	}
	return f, true
}

var reloadStdin *os.File

func execMCPReload(exe string, env []string) error {
	return syscall.Exec(exe, os.Args, env)
}
