package server

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidateSSHTargetAndLinuxUsername(t *testing.T) {
	validTargets := []string{
		"devbox",
		"dev@example.com",
		"ubuntu@203.0.113.10",
		"ops_user@build-01.internal.example.com",
	}
	for _, target := range validTargets {
		if err := validateSSHTarget(target); err != nil {
			t.Errorf("validateSSHTarget(%q) unexpected error: %v", target, err)
		}
	}

	invalidTargets := []string{
		"",
		"   ",
		"-oProxyCommand=sh",
		"user@-host",
		"devbox; rm -rf /",
		"devbox && id",
		"devbox | cat",
		"user@a@b",
		"dev box",
		"devbox\nnewline",
	}
	for _, target := range invalidTargets {
		if err := validateSSHTarget(target); err == nil {
			t.Errorf("validateSSHTarget(%q) expected error, got nil", target)
		}
	}

	if err := validateLinuxUsername("agentworks"); err != nil {
		t.Errorf("validateLinuxUsername(agentworks): %v", err)
	}
	if err := validateLinuxUsername("root"); err == nil {
		t.Errorf("validateLinuxUsername(root) must fail")
	}
	if err := validateLinuxUsername("BadUser"); err == nil {
		t.Errorf("validateLinuxUsername(BadUser) must fail")
	}
	if err := validateLinuxUsername("a;id"); err == nil {
		t.Errorf("validateLinuxUsername(a;id) must fail")
	}
}

func TestParseSSHConfigHosts(t *testing.T) {
	dir := t.TempDir()
	sshDir := filepath.Join(dir, ".ssh")
	confD := filepath.Join(sshDir, "config.d")
	if err := os.MkdirAll(confD, 0700); err != nil {
		t.Fatal(err)
	}

	extra := `
Host gpu-box
  HostName 203.0.113.20
  User ml
  Port 2222
  IdentityFile ~/.ssh/id_ed25519_gpu
`
	if err := os.WriteFile(filepath.Join(confD, "gpu.conf"), []byte(extra), 0600); err != nil {
		t.Fatal(err)
	}

	mainCfg := `
# Global defaults must be skipped
Host *
  ServerAliveInterval 30

Include config.d/*.conf

Host devbox staging-1 *.wild !excluded -badflag
  HostName 203.0.113.10 # inline comment
  User ubuntu
  Port=2200
  ProxyJump bastion

Host root-vps
  HostName 203.0.113.30
  User root
`
	cfgPath := filepath.Join(sshDir, "config")
	if err := os.WriteFile(cfgPath, []byte(mainCfg), 0600); err != nil {
		t.Fatal(err)
	}

	hosts := parseSSHConfigHosts(cfgPath)
	if len(hosts) != 4 {
		t.Fatalf("got %d hosts (%+v), want 4 (gpu-box, devbox, staging-1, root-vps)", len(hosts), hosts)
	}
	if hosts[0].Alias != "gpu-box" || hosts[0].Port != 2222 || hosts[0].IdentityFile != "id_ed25519_gpu" {
		t.Fatalf("hosts[0] = %+v", hosts[0])
	}
	if hosts[1].Alias != "devbox" || hosts[1].HostName != "203.0.113.10" || hosts[1].User != "ubuntu" || hosts[1].Port != 2200 || hosts[1].ProxyJump != "bastion" {
		t.Fatalf("hosts[1] = %+v", hosts[1])
	}
	if hosts[2].Alias != "staging-1" || hosts[2].User != "ubuntu" {
		t.Fatalf("hosts[2] = %+v", hosts[2])
	}
	if hosts[3].Alias != "root-vps" || hosts[3].User != "root" {
		t.Fatalf("hosts[3] = %+v", hosts[3])
	}
}
