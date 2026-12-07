package server

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProviderInstallUsesRegistryOnLocalDesktopOnly(t *testing.T) {
	original := providerInstallHostOS
	t.Cleanup(func() { providerInstallHostOS = original })
	origEnsure := ensureProviderInstallNode
	ensureProviderInstallNode = func(context.Context) error { return nil }
	t.Cleanup(func() { ensureProviderInstallNode = origEnsure })
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")

	providerInstallHostOS = "darwin"
	spec, err := providerSetupCommandFor("codex-cli", "install")
	if err != nil || spec.command != "/bin/bash" || len(spec.args) != 4 || spec.args[3] != providerInstallCommand("codex-cli") || spec.method != "vendor" {
		t.Fatalf("darwin vendor installer = %+v, %v", spec, err)
	}
	for _, provider := range []string{"openai", "unknown; echo unsafe"} {
		if providerInstallAvailable(provider) {
			t.Fatalf("unregistered installer allowed: %s", provider)
		}
	}

	// Hosted Linux server (not local mode) must refuse installation.
	providerInstallHostOS = "linux"
	if _, err := providerSetupCommandFor("codex-cli", "install"); err == nil {
		t.Fatal("hosted linux server allowed installation")
	}

	// Local Linux desktop allows in-app installation.
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	linuxSpec, err := providerSetupCommandFor("claude-code", "install")
	if err != nil || linuxSpec.command != "/bin/bash" || linuxSpec.method != "vendor" || !strings.Contains(linuxSpec.args[3], "https://claude.ai/install.sh") {
		t.Fatalf("local linux installer = %+v, %v", linuxSpec, err)
	}

	// Local Windows desktop uses PowerShell without PTY.
	providerInstallHostOS = "windows"
	winSpec, err := providerSetupCommandFor("codex-cli", "install")
	if err != nil || !winSpec.noPTY || winSpec.method != "vendor" || !strings.HasSuffix(strings.ToLower(winSpec.command), "powershell.exe") {
		t.Fatalf("local windows vendor installer = %+v, %v", winSpec, err)
	}
	if len(winSpec.args) < 5 || !strings.Contains(winSpec.args[4], "Join-Path $sr 'System32'") || !strings.Contains(winSpec.args[4], "chatgpt.com/codex/install.ps1") {
		t.Fatalf("windows codex args = %v", winSpec.args)
	}
	winPiSpec, err := providerSetupCommandFor("pi-cli", "install")
	if err != nil || !winPiSpec.noPTY || winPiSpec.method != "npm" {
		t.Fatalf("local windows pi installer = %+v, %v", winPiSpec, err)
	}

	// Multi-user hosts always refuse installation regardless of OS or deployment mode.
	providerInstallHostOS = "darwin"
	t.Setenv("MULTI_USER_MODE", "true")
	if _, err := providerSetupCommandFor("codex-cli", "install"); err == nil {
		t.Fatal("multi-user host allowed installation")
	}
}

func TestProviderInstallRejectsServerAndAccountScopedRequests(t *testing.T) {
	original := providerInstallHostOS
	t.Cleanup(func() { providerInstallHostOS = original })
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	for _, test := range []struct{ host, body string }{
		{"linux", `{"provider":"codex-cli","action":"install"}`},
		{"windows", `{"provider":"codex-cli","action":"install"}`},
		{"darwin", `{"provider":"codex-cli","action":"install","connection_id":"private-account"}`},
		{"darwin", `{"provider":"codex-cli","action":"install","workspace_path":"Chats/ExampleApp"}`},
	} {
		providerInstallHostOS = test.host
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, "/api/provider-setup", strings.NewReader(test.body))
		(&StreamingAPI{}).handleStartProviderSetup(recorder, request)
		if recorder.Code != http.StatusForbidden {
			t.Fatalf("%s (%s): status %d", test.body, test.host, recorder.Code)
		}
	}
}

func TestProviderInstallFinishLogsStructuredEventOnce(t *testing.T) {
	origOS := providerInstallHostOS
	providerInstallHostOS = "linux"
	t.Cleanup(func() { providerInstallHostOS = origOS })

	var buf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	session := &providerSetupSession{
		id:            "provider-setup-test",
		provider:      "claude-code",
		action:        "install",
		installMethod: "vendor",
		status:        "running",
		subscribers:   make(map[chan []byte]struct{}),
		done:          make(chan struct{}),
	}
	session.finish(nil)
	session.finish(nil) // idempotent: must log only once

	out := buf.String()
	want := "[PROVIDER_SETUP] event=install provider=claude-code os=linux method=vendor ok=true reason=ok"
	if strings.Count(out, want) != 1 {
		t.Fatalf("expected exactly 1 install log line %q, got:\n%s", want, out)
	}
}
