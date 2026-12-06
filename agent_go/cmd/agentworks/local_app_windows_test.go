//go:build windows

package main

import (
	"path/filepath"
	"testing"

	"github.com/Microsoft/go-winio"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentworksclient"
	"golang.org/x/sys/windows"
)

// On Windows, the CLI picks up the local desktop app's owner+SYSTEM-only named
// pipe when no login/server/token is configured, without ever overriding an
// explicit or saved remote login.
func TestLocalBootstrapWindowsPipeDoesNotOverrideSelectedLogin(t *testing.T) {
	root := t.TempDir()
	t.Setenv("APPDATA", filepath.Join(root, "Roaming"))
	t.Setenv("LOCALAPPDATA", filepath.Join(root, "Local"))
	for _, key := range []string{"AGENTWORKS_CONFIG", "AGENTWORKS_SERVER", "AGENTWORKS_TOKEN"} {
		t.Setenv(key, "")
	}
	pipePath, err := agentworksclient.LocalAppSocketPath()
	if err != nil {
		t.Fatalf("LocalAppSocketPath: %v", err)
	}
	tokUser, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatalf("GetTokenUser: %v", err)
	}
	sddl, err := agentworksclient.LocalAppWindowsPipeSDDL(tokUser.User.Sid.String())
	if err != nil {
		t.Fatalf("LocalAppWindowsPipeSDDL: %v", err)
	}
	ln, err := winio.ListenPipe(pipePath, &winio.PipeConfig{SecurityDescriptor: sddl})
	if err != nil {
		t.Fatalf("ListenPipe(%q): %v", pipePath, err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()

	wantPath, err := agentworksclient.LocalAppConfigPath()
	if err != nil {
		t.Fatalf("LocalAppConfigPath: %v", err)
	}
	o := &options{getenv: func(k string) string { return "" }}
	cfg, got, err := o.connection(false)
	if err != nil || got != wantPath || cfg.Server != agentworksclient.LocalAppServer {
		t.Fatalf("local Windows fallback = (%+v, %q, %v), want server=%q path=%q", cfg, got, err, agentworksclient.LocalAppServer, wantPath)
	}

	custom := &options{getenv: func(k string) string { return "" }, configPath: filepath.Join(root, "absent-login.json")}
	if _, _, err := custom.connection(false); err == nil {
		t.Fatal("explicit missing login switched to local app")
	}

	saved, err := agentworksclient.DefaultConfigPath()
	if err != nil {
		t.Fatalf("DefaultConfigPath: %v", err)
	}
	remote := agentworksclient.Config{Server: "https://example.com", Token: "fixture-remote"}
	if err := agentworksclient.SaveConfig(saved, remote); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	cfg, got, err = o.connection(false)
	if err != nil || got != saved || cfg.Server != remote.Server || cfg.Token != remote.Token {
		t.Fatalf("selected login was replaced: (%+v, %q, %v)", cfg, got, err)
	}
}
