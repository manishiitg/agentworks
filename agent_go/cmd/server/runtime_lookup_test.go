package server

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// #5246: cursor-agent installed in ~/.local/bin but missing from the app's PATH is found, and its folder is added
// to PATH so the chat runtime's own lookup finds the same program.
func TestRuntimeLookupFindsProgramOutsidePath(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "cursor-agent"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := runtimeFallbackDirs
	runtimeFallbackDirs = func() []string { return []string{bin} }
	t.Cleanup(func() { runtimeFallbackDirs = old })

	path, err := runtimeAvailableForProvider("cursor-cli")
	if err != nil || path != filepath.Join(bin, "cursor-agent") {
		t.Fatalf("runtimeAvailableForProvider = %q, %v", path, err)
	}
	if !pathListHas(os.Getenv("PATH"), bin) {
		t.Fatalf("PATH %q does not include %q", os.Getenv("PATH"), bin)
	}
	if _, err := runtimeAvailableForProvider("cursor-cli"); err != nil {
		t.Fatalf("second lookup: %v", err)
	}
	if n := strings.Count(os.Getenv("PATH"), bin); n != 1 {
		t.Fatalf("folder added %d times", n)
	}
}

func TestRuntimeLookupIgnoresNonExecutable(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "cursor-agent"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := runtimeFallbackDirs
	runtimeFallbackDirs = func() []string { return []string{bin} }
	t.Cleanup(func() { runtimeFallbackDirs = old })
	if _, err := runtimeAvailableForProvider("cursor-cli"); err == nil {
		t.Fatal("a non-executable file must not count as installed")
	}
}

func TestRuntimeFallbackDirsWindowsAbsoluteOnly(t *testing.T) {
	appData := filepath.Join(t.TempDir(), "AppData", "Roaming")
	localAppData := filepath.Join(t.TempDir(), "AppData", "Local")
	t.Setenv("APPDATA", appData)
	t.Setenv("LOCALAPPDATA", localAppData)

	dirs := runtimeFallbackDirsForOS("windows")
	want := []string{
		filepath.Join(appData, "npm"),
		filepath.Join(localAppData, "agentworks"),
		filepath.Join(localAppData, "Programs", "cursor-agent"),
		filepath.Join(localAppData, "Microsoft", "WinGet", "Links"),
	}
	if len(dirs) != len(want) {
		t.Fatalf("dirs = %v, want %v", dirs, want)
	}
	for i := range want {
		if dirs[i] != want[i] {
			t.Errorf("dirs[%d] = %q, want %q", i, dirs[i], want[i])
		}
	}

	// Relative env values and traversal paths must be refused.
	t.Setenv("APPDATA", "relative/npm")
	t.Setenv("LOCALAPPDATA", "../escape")
	if bad := runtimeFallbackDirsForOS("windows"); len(bad) != 0 {
		t.Fatalf("relative APPDATA/LOCALAPPDATA produced fallback dirs: %v", bad)
	}
}

func TestRuntimeLookupWindowsFindsCmdInFallbackDir(t *testing.T) {
	origOS := runtimeLookupHostOS
	runtimeLookupHostOS = "windows"
	t.Cleanup(func() { runtimeLookupHostOS = origOS })

	appData := filepath.Join(t.TempDir(), "Roaming")
	npmDir := filepath.Join(appData, "npm")
	if err := os.MkdirAll(npmDir, 0o755); err != nil {
		t.Fatal(err)
	}
	claudeCmd := filepath.Join(npmDir, "claude.cmd")
	if err := os.WriteFile(claudeCmd, []byte("@echo off\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	t.Setenv("APPDATA", appData)
	t.Setenv("LOCALAPPDATA", "")

	got, err := lookupRuntimeBinary("claude")
	if err != nil || got != claudeCmd {
		t.Fatalf("lookupRuntimeBinary(claude) = %q, %v; want %q", got, err, claudeCmd)
	}
	if !pathListHas(os.Getenv("PATH"), npmDir) {
		t.Fatalf("PATH %q does not include %q", os.Getenv("PATH"), npmDir)
	}
}

func TestRuntimeLookupPreservesExecErrDot(t *testing.T) {
	cwd := t.TempDir()
	bin := filepath.Join(cwd, "fake-cli-dot")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	oldWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(cwd); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldWD) })

	// Put "." on PATH so Go's exec.LookPath returns exec.ErrDot; lookupRuntimeBinary must preserve it.
	t.Setenv("PATH", ".")
	fallback := t.TempDir()
	if err := os.WriteFile(filepath.Join(fallback, "fake-cli-dot"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := runtimeFallbackDirs
	runtimeFallbackDirs = func() []string { return []string{fallback} }
	t.Cleanup(func() { runtimeFallbackDirs = old })

	_, err = lookupRuntimeBinary("fake-cli-dot")
	if !errors.Is(err, exec.ErrDot) {
		t.Fatalf("expected exec.ErrDot, got %v", err)
	}
	if pathListHas(os.Getenv("PATH"), fallback) {
		t.Fatalf("fallback dir was added despite exec.ErrDot: PATH=%q", os.Getenv("PATH"))
	}
}

// The Cursor editor app is not the CLI: when only the app is there, say which part is missing.
func TestRuntimeMissingMessageNamesCursorCLI(t *testing.T) {
	apps := t.TempDir()
	app := filepath.Join(apps, "Cursor.app")
	old := cursorAppPaths
	cursorAppPaths = func() []string { return []string{app} }
	t.Cleanup(func() { cursorAppPaths = old })

	if got := runtimeMissingMessage("cursor-cli", "Cursor", true); got != "Cursor is not installed on this Mac. Install it in Settings → AI accounts." {
		t.Fatalf("no app: %q", got)
	}
	if err := os.Mkdir(app, 0o755); err != nil {
		t.Fatal(err)
	}
	got := runtimeMissingMessage("cursor-cli", "Cursor", true)
	if !strings.Contains(got, "The Cursor app is installed") || !strings.Contains(got, "cursor-agent") {
		t.Fatalf("app only: %q", got)
	}
	if got := runtimeMissingMessage("codex-cli", "Codex", false); got != "Codex is not installed. Install it in Settings → AI accounts." {
		t.Fatalf("codex: %q", got)
	}
}
