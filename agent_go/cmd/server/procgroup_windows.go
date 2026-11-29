//go:build windows

package server

import (
	"os/exec"
	"strconv"
	"syscall"
)

// ownProcessGroup starts a helper process in its own process group.
func ownProcessGroup() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

// killProcessGroup ends a process started with ownProcessGroup and the processes it started.
func killProcessGroup(pid int) {
	if pid > 0 {
		_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid)).Run()
	}
}
