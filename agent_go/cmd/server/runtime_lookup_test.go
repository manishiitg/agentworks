package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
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
	userProfile := filepath.Join(t.TempDir(), "Profile")
	t.Setenv("APPDATA", appData)
	t.Setenv("LOCALAPPDATA", localAppData)
	t.Setenv("USERPROFILE", userProfile)

	dirs := runtimeFallbackDirsForOS("windows")
	want := []string{
		filepath.Join(appData, "npm"),
		filepath.Join(localAppData, "agentworks"),
		filepath.Join(localAppData, "Programs", "OpenAI", "Codex", "bin"),
		filepath.Join(localAppData, "agy", "bin"),
		filepath.Join(localAppData, "Programs", "muse"),
		filepath.Join(localAppData, "Programs", "cursor-agent"),
		filepath.Join(localAppData, "Microsoft", "WinGet", "Links"),
		filepath.Join(localAppData, "Volta", "bin"),
		filepath.Join(localAppData, "pnpm"),
		filepath.Join(userProfile, ".local", "bin"),
		filepath.Join(userProfile, ".bun", "bin"),
		filepath.Join(userProfile, "scoop", "shims"),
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
	t.Setenv("USERPROFILE", "relative/home")
	if bad := runtimeFallbackDirsForOS("windows"); len(bad) != 0 {
		t.Fatalf("relative APPDATA/LOCALAPPDATA/USERPROFILE produced fallback dirs: %v", bad)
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
	localAppData := filepath.Join(t.TempDir(), "Local")
	museDir := filepath.Join(localAppData, "Programs", "muse")
	if err := os.MkdirAll(museDir, 0o755); err != nil {
		t.Fatal(err)
	}
	museCmd := filepath.Join(museDir, "muse.cmd")
	if err := os.WriteFile(museCmd, []byte("@echo off\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	t.Setenv("APPDATA", appData)
	t.Setenv("LOCALAPPDATA", localAppData)
	t.Setenv("USERPROFILE", "")

	got, err := lookupRuntimeBinary("claude")
	if err != nil || got != claudeCmd {
		t.Fatalf("lookupRuntimeBinary(claude) = %q, %v; want %q", got, err, claudeCmd)
	}
	if !pathListHas(os.Getenv("PATH"), npmDir) {
		t.Fatalf("PATH %q does not include %q", os.Getenv("PATH"), npmDir)
	}
	gotMuse, err := lookupRuntimeBinary("muse")
	if err != nil || gotMuse != museCmd {
		t.Fatalf("lookupRuntimeBinary(muse) = %q, %v; want %q", gotMuse, err, museCmd)
	}
	if !pathListHas(os.Getenv("PATH"), museDir) {
		t.Fatalf("PATH %q does not include %q", os.Getenv("PATH"), museDir)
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
	origOS := runtimeLookupHostOS
	runtimeLookupHostOS = "darwin"
	t.Cleanup(func() { runtimeLookupHostOS = origOS })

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

	runtimeLookupHostOS = "windows"
	if got := runtimeMissingMessage("muse-cli", "Muse", true); !strings.Contains(got, "on this PC") || !strings.Contains(got, "dev.meta.ai/install.ps1") {
		t.Fatalf("windows muse: %q", got)
	}
	if got := runtimeMissingMessage("agy-cli", "Antigravity", true); !strings.Contains(got, "on this PC") || !strings.Contains(got, "antigravity.google/cli/install.ps1") {
		t.Fatalf("windows agy: %q", got)
	}
	if got := runtimeMissingMessage("unknown-cli", "Unknown", true); !strings.Contains(got, "native Windows installer") {
		t.Fatalf("windows unknown: %q", got)
	}
}

// #6274: GET /api/llm-config/providers exposes runtime_search_dirs only on
// local single-user installs, never on hosted or multi-user servers.
func TestProviderManifestRuntimeSearchDirsLocalOnly(t *testing.T) {
	env := newProviderAccountsEnv(t, "")
	old := runtimeFallbackDirs
	runtimeFallbackDirs = func() []string { return []string{"/opt/example/bin"} }
	t.Cleanup(func() { runtimeFallbackDirs = old })

	fetch := func() map[string]interface{} {
		t.Helper()
		w := env.do(t, env.api.handleGetProviderManifest, http.MethodGet, "/api/llm-config/providers", "alice", nil, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("GET /api/llm-config/providers HTTP %d: %s", w.Code, w.Body.String())
		}
		var out map[string]interface{}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode manifest: %v", err)
		}
		return out
	}

	// Local single-user install includes runtime_search_dirs.
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "")
	localResp := fetch()
	dirs, ok := localResp["runtime_search_dirs"].([]interface{})
	if !ok || len(dirs) != 1 || dirs[0] != "/opt/example/bin" {
		t.Fatalf("local manifest runtime_search_dirs = %#v, want [\"/opt/example/bin\"]", localResp["runtime_search_dirs"])
	}

	// Hosted server omits runtime_search_dirs.
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	if resp := fetch(); resp["runtime_search_dirs"] != nil {
		t.Fatalf("hosted server leaked runtime_search_dirs: %#v", resp["runtime_search_dirs"])
	}

	// Multi-user server omits runtime_search_dirs.
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "true")
	if resp := fetch(); resp["runtime_search_dirs"] != nil {
		t.Fatalf("multi-user server leaked runtime_search_dirs: %#v", resp["runtime_search_dirs"])
	}
}

// #6331: server exposes OS-appropriate host_label ("this Mac", "this PC",
// "this computer") on local installs so the composer footer does not say
// "on this Mac" on Windows or Linux.
func TestLocalHostComputerLabelByOS(t *testing.T) {
	origOS := runtimeLookupHostOS
	t.Cleanup(func() { runtimeLookupHostOS = origOS })

	cases := map[string]string{
		"darwin":  "this Mac",
		"windows": "this PC",
		"linux":   "this computer",
	}
	api := &StreamingAPI{}
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	for goos, want := range cases {
		runtimeLookupHostOS = goos
		if got := localHostComputerLabel(); got != want {
			t.Fatalf("localHostComputerLabel(%s) = %q, want %q", goos, got, want)
		}
		rec := httptest.NewRecorder()
		api.handleCapabilities(rec, httptest.NewRequest(http.MethodGet, "/api/capabilities", nil))
		var caps map[string]interface{}
		if err := json.Unmarshal(rec.Body.Bytes(), &caps); err != nil {
			t.Fatalf("decode capabilities (%s): %v", goos, err)
		}
		if caps["host_label"] != want {
			t.Fatalf("capabilities host_label (%s) = %#v, want %q", goos, caps["host_label"], want)
		}
	}

	// Hosted server omits host_label.
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	rec := httptest.NewRecorder()
	api.handleCapabilities(rec, httptest.NewRequest(http.MethodGet, "/api/capabilities", nil))
	var serverCaps map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &serverCaps); err != nil {
		t.Fatalf("decode server capabilities: %v", err)
	}
	if serverCaps["host_label"] != nil {
		t.Fatalf("hosted server should omit host_label, got %#v", serverCaps["host_label"])
	}
}
