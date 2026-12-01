package server

import (
	"os"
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
