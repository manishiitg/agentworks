//go:build !windows

package agentworksclient

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

func unixOwnedByCurrentUser(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Geteuid())
}

func validateFilesystemSocketPath(path string) error {
	if path == "" || !filepath.IsAbs(path) || strings.HasPrefix(path, "@") || strings.ContainsRune(path, 0) {
		return errors.New("refusing non-filesystem local app socket path")
	}
	if len(path) >= 104 {
		return errors.New("local app socket path is too long for a Unix domain socket")
	}
	return nil
}

// LocalAppSocketPath returns the local desktop app's filesystem Unix socket.
// Only the desktop app creates it. Abstract Linux sockets (@...) are never used.
func LocalAppSocketPath() (string, error) {
	if runtime.GOOS == "linux" {
		return localAppSocketPathLinux()
	}
	dir, err := localAppDir()
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, "agentbridge.sock")
	if err := validateFilesystemSocketPath(path); err != nil {
		return "", err
	}
	return path, nil
}

func localAppSocketPathLinux() (string, error) {
	if xdg := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); xdg != "" {
		if filepath.IsAbs(xdg) && !strings.HasPrefix(xdg, "@") && !strings.ContainsRune(xdg, 0) {
			if info, err := os.Lstat(xdg); err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0 && unixOwnedByCurrentUser(info) && info.Mode().Perm()&0o077 == 0 {
				candidate := filepath.Join(xdg, "agentworks", "local-app", "agentbridge.sock")
				if validateFilesystemSocketPath(candidate) == nil {
					return candidate, nil
				}
			}
		}
	}
	// Fall back to the user's app state directory when XDG_RUNTIME_DIR is unset or unusable.
	stateBase := strings.TrimSpace(os.Getenv("XDG_STATE_HOME"))
	if stateBase == "" || !filepath.IsAbs(stateBase) || strings.HasPrefix(stateBase, "@") || strings.ContainsRune(stateBase, 0) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		stateBase = filepath.Join(home, ".local", "state")
	}
	candidate := filepath.Join(stateBase, "agentworks", "local-app", "agentbridge.sock")
	if err := validateFilesystemSocketPath(candidate); err != nil {
		return "", err
	}
	return candidate, nil
}

func localAppNotOpenError() error {
	if runtime.GOOS == "darwin" {
		return errors.New("Open the AgentWorks Mac app to connect this chat locally")
	}
	return errors.New("Open the AgentWorks app to connect this chat locally")
}

func localAppSocket() (string, error) {
	path, err := LocalAppSocketPath()
	if err != nil {
		return "", err
	}
	if err := validateFilesystemSocketPath(path); err != nil {
		return "", err
	}
	dir := filepath.Dir(path)
	dirInfo, err := os.Lstat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", localAppNotOpenError()
		}
		return "", fmt.Errorf("unsafe AgentWorks app socket directory: %w", err)
	}
	if !dirInfo.IsDir() || dirInfo.Mode()&os.ModeSymlink != 0 || !unixOwnedByCurrentUser(dirInfo) {
		return "", errors.New("unsafe AgentWorks app socket directory: must be owned by this user")
	}
	if err = CheckPrivateAccess(dir, dirInfo); err != nil {
		return "", fmt.Errorf("unsafe AgentWorks app socket directory: %w", err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", localAppNotOpenError()
		}
		return "", fmt.Errorf("unsafe AgentWorks app socket: %w", err)
	}
	if info.Mode()&os.ModeSocket == 0 || !unixOwnedByCurrentUser(info) {
		return "", errors.New("unsafe AgentWorks app socket: not a socket owned by this user")
	}
	if err = CheckPrivateAccess(path, info); err != nil {
		return "", fmt.Errorf("unsafe AgentWorks app socket: %w", err)
	}
	return path, nil
}

func localAppReady() error {
	_, err := localAppSocket()
	return err
}

func dialLocalApp(ctx context.Context) (net.Conn, error) {
	path, err := localAppSocket()
	if err != nil {
		return nil, err
	}
	return (&net.Dialer{}).DialContext(ctx, "unix", path)
}
