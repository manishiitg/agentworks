//go:build windows

package procshutdown

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// errProcessGone means the process tree had already exited.
var errProcessGone = errors.New("process already gone")

func windowsTaskkillPath() string {
	root := strings.TrimSpace(os.Getenv("SystemRoot"))
	if root == "" {
		root = strings.TrimSpace(os.Getenv("WINDIR"))
	}
	if root != "" {
		return filepath.Join(root, "System32", "taskkill.exe")
	}
	return "taskkill"
}

// termGroup: Windows has no polite stop signal for another process or process
// groups, so it ends pid and everything it started (taskkill /T /F walks the tree).
func termGroup(pid int) error {
	if pid <= 0 {
		return errProcessGone
	}
	cmd := exec.Command(windowsTaskkillPath(), "/T", "/F", "/PID", strconv.Itoa(pid))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 128 { // no such process
			return errProcessGone
		}
		return err
	}
	return nil
}

// killGroup ends pid and its children; already gone is not an error. Falls back
// to Process.Kill when taskkill itself cannot run.
func killGroup(pid int) error {
	err := termGroup(pid)
	if err == nil || errors.Is(err, errProcessGone) {
		return nil
	}
	if proc, findErr := os.FindProcess(pid); findErr == nil {
		if killErr := proc.Kill(); killErr == nil || errors.Is(killErr, os.ErrProcessDone) {
			return nil
		}
	}
	return err
}
