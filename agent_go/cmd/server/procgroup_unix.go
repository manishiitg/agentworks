//go:build !windows

package server

import "syscall"

// ownProcessGroup starts a helper process in its own process group.
func ownProcessGroup() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setpgid: true} }

// killProcessGroup ends a process started with ownProcessGroup and everything it started.
func killProcessGroup(pid int) {
	if pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGTERM)
	}
}
