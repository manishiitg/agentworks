//go:build darwin || linux

package localfiles

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

func configureShellProcess(cmd *exec.Cmd) func() {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	// A new session, not just a new process group: a CLI started from a terminal passes its controlling terminal on, and
	// macOS stops an interactive zsh in a background group of that terminal (SIGTTIN/SIGTTOU) before it runs anything, so
	// every command hung until its timeout. A session leader has no controlling terminal, and its group ID is its PID, so
	// kill(-pid) below still ends the whole tree.
	cmd.SysProcAttr.Setsid = true
	kill := func() {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
	}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		kill()
		return nil
	}
	cmd.WaitDelay = time.Second
	return kill
}

func runShellCommand(cmd *exec.Cmd) error { return cmd.Run() }

func windowsShellCommand(context.Context, string, string) (*exec.Cmd, func(), error) {
	return nil, nil, errors.New("not Windows")
}
