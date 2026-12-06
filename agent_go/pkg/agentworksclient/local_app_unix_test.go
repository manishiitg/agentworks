//go:build !windows

package agentworksclient

import (
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestLocalAppUnixSocketPathAndValidation(t *testing.T) {
	if err := validateFilesystemSocketPath("@agentworks-abstract"); err == nil {
		t.Fatal("expected abstract @ socket path to be refused")
	}
	if err := validateFilesystemSocketPath("\x00agentworks"); err == nil {
		t.Fatal("expected NUL-prefixed abstract socket path to be refused")
	}
	if err := validateFilesystemSocketPath("relative/agentbridge.sock"); err == nil {
		t.Fatal("expected relative socket path to be refused")
	}

	if runtime.GOOS != "linux" {
		return
	}

	root, err := os.MkdirTemp("", "aw-la-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)

	// 1. Valid 0700 XDG_RUNTIME_DIR is preferred.
	runDir := filepath.Join(root, "run")
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(root, "state")
	t.Setenv("HOME", root)
	t.Setenv("XDG_RUNTIME_DIR", runDir)
	t.Setenv("XDG_STATE_HOME", stateDir)

	got, err := LocalAppSocketPath()
	if err != nil {
		t.Fatalf("LocalAppSocketPath with valid XDG_RUNTIME_DIR: %v", err)
	}
	wantRun := filepath.Join(runDir, "agentworks", "local-app", "agentbridge.sock")
	if got != wantRun {
		t.Fatalf("LocalAppSocketPath = %q, want %q", got, wantRun)
	}

	// 2. Unset XDG_RUNTIME_DIR falls back to XDG_STATE_HOME.
	t.Setenv("XDG_RUNTIME_DIR", "")
	got, err = LocalAppSocketPath()
	if err != nil {
		t.Fatalf("LocalAppSocketPath with XDG_RUNTIME_DIR unset: %v", err)
	}
	wantState := filepath.Join(stateDir, "agentworks", "local-app", "agentbridge.sock")
	if got != wantState {
		t.Fatalf("LocalAppSocketPath fallback = %q, want %q", got, wantState)
	}

	// 3. Permissive (0755) XDG_RUNTIME_DIR is rejected and falls back to app state dir.
	if err := os.Chmod(runDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", runDir)
	got, err = LocalAppSocketPath()
	if err != nil {
		t.Fatalf("LocalAppSocketPath with permissive XDG_RUNTIME_DIR: %v", err)
	}
	if got != wantState {
		t.Fatalf("expected permissive XDG_RUNTIME_DIR to fall back to %q, got %q", wantState, got)
	}

	// 4. Client check refuses permissive parent dir and permissive socket permissions.
	t.Setenv("XDG_RUNTIME_DIR", "")
	sockDir := filepath.Dir(wantState)
	if err := os.MkdirAll(sockDir, 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", wantState)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if err := os.Chmod(wantState, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := localAppSocket(); err == nil || !strings.Contains(err.Error(), "unsafe") {
		t.Fatalf("expected 0644 socket to be refused, got %v", err)
	}
	if err := os.Chmod(wantState, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sockDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := localAppSocket(); err == nil || !strings.Contains(err.Error(), "unsafe") {
		t.Fatalf("expected 0755 socket dir to be refused, got %v", err)
	}
	if err := os.Chmod(sockDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if resolved, err := localAppSocket(); err != nil || resolved != wantState {
		t.Fatalf("expected 0700 dir + 0600 socket to succeed, got %q, %v", resolved, err)
	}
}
