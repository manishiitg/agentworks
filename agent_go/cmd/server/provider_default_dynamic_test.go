package server

import (
	"bytes"
	"context"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
)

func TestProviderInstallCommandForOSWindows(t *testing.T) {
	if got := providerInstallCommandForOS("claude-code", "windows"); got != "irm https://claude.ai/install.ps1 | iex" {
		t.Fatalf("windows claude install = %q", got)
	}
	if got := providerInstallCommandForOS("codex-cli", "windows"); got != "$env:CODEX_NON_INTERACTIVE='1'; irm https://chatgpt.com/codex/install.ps1 | iex" {
		t.Fatalf("windows codex install = %q", got)
	}
	if got := providerInstallCommandForOS("agy-cli", "windows"); got != "irm https://antigravity.google/cli/install.ps1 | iex" {
		t.Fatalf("windows agy install = %q", got)
	}
	if got := providerInstallCommandForOS("muse-cli", "windows"); got != "irm https://dev.meta.ai/install.ps1 | iex" {
		t.Fatalf("windows muse install = %q", got)
	}
	if got := providerInstallCommandForOS("cursor-cli", "windows"); got != "irm 'https://cursor.com/install?win32=true' | iex" {
		t.Fatalf("windows cursor install = %q", got)
	}
	if got := providerInstallCommandForOS("pi-cli", "windows"); got != "npm install -g @earendil-works/pi-coding-agent@latest" {
		t.Fatalf("windows pi install = %q", got)
	}
	if got := providerInstallCommandForOS("claude-code", "darwin"); got != "curl -fsSL https://claude.ai/install.sh | bash" {
		t.Fatalf("darwin claude install = %q", got)
	}
	if got := providerInstallCommandForOS("codex-cli", "linux"); got != "curl -fsSL https://chatgpt.com/codex/install.sh | CODEX_NON_INTERACTIVE=1 sh" {
		t.Fatalf("linux codex install = %q", got)
	}
	if got := providerInstallCommandForOS("agy-cli", "darwin"); got != "curl -fsSL https://antigravity.google/cli/install.sh | bash" {
		t.Fatalf("darwin agy install = %q", got)
	}
	if got := providerInstallCommandForOS("muse-cli", "darwin"); !strings.Contains(got, "install.sh | bash") {
		t.Fatalf("darwin muse install = %q", got)
	}
}

func TestProviderRuntimeAvailableLogsOncePerChange(t *testing.T) {
	origOS := runtimeLookupHostOS
	runtimeLookupHostOS = "windows"
	t.Cleanup(func() { runtimeLookupHostOS = origOS })

	localAppData := filepath.Join(t.TempDir(), "Local")
	museDir := filepath.Join(localAppData, "Programs", "muse")
	t.Setenv("PATH", t.TempDir())
	t.Setenv("APPDATA", "")
	t.Setenv("LOCALAPPDATA", localAppData)
	t.Setenv("USERPROFILE", "")
	logOnChangeLast.Delete("provider_runtime|muse-cli|windows")

	var buf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	// Missing twice -> logs once.
	if got := providerRuntimeAvailable("muse-cli"); got == nil || *got {
		t.Fatalf("expected muse-cli missing, got %v", got)
	}
	if got := providerRuntimeAvailable("muse-cli"); got == nil || *got {
		t.Fatalf("expected muse-cli still missing, got %v", got)
	}
	out := buf.String()
	wantMissing := "[PROVIDER_RUNTIME] provider=muse-cli os=windows command=muse found=false reason=not_found"
	if strings.Count(out, wantMissing) != 1 {
		t.Fatalf("expected 1 missing log line, got:\n%s", out)
	}

	// Installing muse.cmd -> state changes, logs found=true once.
	if err := os.MkdirAll(museDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(museDir, "muse.cmd"), []byte("@echo off\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := providerRuntimeAvailable("muse-cli"); got == nil || !*got {
		t.Fatalf("expected muse-cli found after install, got %v", got)
	}
	out = buf.String()
	wantFound := "[PROVIDER_RUNTIME] provider=muse-cli os=windows command=muse found=true reason=found"
	if strings.Count(out, wantFound) != 1 {
		t.Fatalf("expected 1 found log line, got:\n%s", out)
	}
}

func TestDynamicDefaultProviderOptionSkipsUninstalledLocalCLI(t *testing.T) {
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("WORKSPACE_API_URL", "http://127.0.0.1:1")
	t.Setenv("AGENTWORKS_PROVIDER_POLICY", "")
	providerAccountSettingsCache.Lock()
	providerAccountSettingsCache.loaded = false
	providerAccountSettingsCache.Unlock()

	// Only pi is installed; codex and claude binaries are absent.
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "pi"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("PI_BIN", "")
	oldFallback := runtimeFallbackDirs
	runtimeFallbackDirs = func() []string { return nil }
	t.Cleanup(func() { runtimeFallbackDirs = oldFallback })

	// Give Pi an API key so it's auth-configured, and give Codex a key too to
	// prove runtime_available=false disqualifies Codex even when authenticated.
	t.Setenv("CODEX_API_KEY", "fixture-codex-key")
	t.Setenv("OPENROUTER_API_KEY", "fixture-openrouter-key")

	options := []agentprofiles.ProviderOption{
		{ID: "claude-code", Provider: "claude-code", Default: true, ModelID: "claude-sonnet-5-5"},
		{ID: "codex-cli", Provider: "codex-cli", ModelID: "gpt-6.1-sol"},
		{ID: "pi-cli", Provider: "pi-cli", ModelID: "google/gemini-4-hydrogen"},
		{ID: "muse-cli", Provider: "muse-cli", ModelID: "muse-1"},
	}

	got, ok := dynamicDefaultProviderOption(context.Background(), "work", options)
	if !ok || got.Provider != "pi-cli" {
		t.Fatalf("dynamicDefaultProviderOption = %+v (ok=%v), want pi-cli", got, ok)
	}

	// Even if no provider has auth configured yet on a local single-user desktop,
	// fall back to the first installed CLI (pi-cli) rather than uninstalled codex/claude.
	t.Setenv("CODEX_API_KEY", "")
	t.Setenv("OPENROUTER_API_KEY", "")
	t.Setenv("PI_API_KEY", "")
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("GOOGLE_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	gotFallback, ok := dynamicDefaultProviderOption(context.Background(), "work", options)
	if !ok || gotFallback.Provider != "pi-cli" {
		t.Fatalf("local fallback dynamicDefaultProviderOption = %+v (ok=%v), want pi-cli", gotFallback, ok)
	}
}
