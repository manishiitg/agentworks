package server

import (
	"strings"
	"testing"
)

func TestParseSSHProbeOutputNormalAndRoot(t *testing.T) {
	normalOut := `
OS=Linux
ARCH=x86_64
UID=1000
USER=devuser
HOME=/home/devuser
HOST=devbox-01
BIN_git=1
BIN_tmux=1
BIN_curl=1
BIN_claude=1
BIN_codex=1
BIN_cursor-agent=0
BIN_systemctl=1
BIN_loginctl=1
SOCK=0
INSTALLED=0
SYSTEMD_USER=1
`
	res := parseSSHProbeOutput(normalOut)
	if res.Status != "ready" || res.IsRoot || res.GoArch != "amd64" || res.User != "devuser" {
		t.Fatalf("normal probe = %+v", res)
	}
	if res.RecommendedMode != "normal_user" || len(res.DetectedCLIs) != 2 {
		t.Fatalf("normal probe mode/clis = %q / %v", res.RecommendedMode, res.DetectedCLIs)
	}

	rootOut := `
OS=Linux
ARCH=aarch64
UID=0
USER=root
HOME=/root
HOST=vps-fresh
BIN_git=0
BIN_tmux=0
BIN_curl=1
BIN_claude=0
BIN_codex=0
BIN_cursor-agent=0
BIN_systemctl=1
BIN_loginctl=1
SOCK=0
INSTALLED=0
SYSTEMD_USER=0
EXISTING_USER=ubuntu:/home/ubuntu
EXISTING_USER=root:/root
`
	rootRes := parseSSHProbeOutput(rootOut)
	if rootRes.Status != "ready" || !rootRes.IsRoot || rootRes.GoArch != "arm64" {
		t.Fatalf("root probe = %+v", rootRes)
	}
	if rootRes.RecommendedMode != "root_bootstrap" || rootRes.DefaultNewUser != "agentworks" {
		t.Fatalf("root mode = %q default = %q", rootRes.RecommendedMode, rootRes.DefaultNewUser)
	}
	// root:/root must be filtered out of ExistingUsers.
	if len(rootRes.ExistingUsers) != 1 || rootRes.ExistingUsers[0].Username != "ubuntu" {
		t.Fatalf("existing users = %+v, want only [ubuntu]", rootRes.ExistingUsers)
	}
	if len(rootRes.MissingDeps) != 2 {
		t.Fatalf("missing deps = %v, want [git tmux]", rootRes.MissingDeps)
	}

	macOut := `
OS=Darwin
ARCH=arm64
UID=501
USER=alice
HOME=/Users/alice
HOST=macbook
`
	macRes := parseSSHProbeOutput(macOut)
	if macRes.Status != "unsupported" {
		t.Fatalf("mac probe status = %q, want unsupported", macRes.Status)
	}
}

func TestClassifySSHProbeError(t *testing.T) {
	if got := classifySSHProbeError("REMOTE HOST IDENTIFICATION HAS CHANGED!", nil); got.Status != "host_key_changed" {
		t.Fatalf("got %+v, want host_key_changed", got)
	}
	if got := classifySSHProbeError("Host key verification failed.", nil); got.Status != "auth_required" || got.AuthReason != "host_key" {
		t.Fatalf("got %+v, want auth_required/host_key", got)
	}
	if got := classifySSHProbeError("Permission denied (publickey,keyboard-interactive).", nil); got.Status != "auth_required" || got.AuthReason != "password_or_2fa" {
		t.Fatalf("got %+v, want auth_required/password_or_2fa", got)
	}
	if got := classifySSHProbeError("ssh: connect to host example.com port 22: Operation timed out", nil); got.Status != "unreachable" {
		t.Fatalf("got %+v, want unreachable", got)
	}
}

func TestTargetForHandoffUser(t *testing.T) {
	target, override := targetForHandoffUser("root@example.com", "agentworks")
	if target != "agentworks@example.com" || override != "" {
		t.Fatalf("got target=%q override=%q", target, override)
	}
	target2, override2 := targetForHandoffUser("my-vps-alias", "agentworks")
	if target2 != "my-vps-alias" || override2 != "agentworks" {
		t.Fatalf("got target=%q override=%q", target2, override2)
	}
}

func TestSSHBootstrapScriptsCLIContract(t *testing.T) {
	if !strings.Contains(sshNormalConfigureAndStartScript, `"$BASE/bin/workspace-server" server --host 127.0.0.1 --port "$WP_PORT" --docs-dir "$WORKSPACE_DOCS_DIR"`) {
		t.Fatalf("start.sh must invoke workspace-server with the Cobra 'server' subcommand")
	}
	if strings.Contains(sshNormalConfigureAndStartScript, "--workspace-api-url") {
		t.Fatalf("start.sh must not pass unknown --workspace-api-url flag to agent-server (use WORKSPACE_API_URL env)")
	}
	if !strings.Contains(sshNormalConfigureAndStartScript, `export WORKSPACE_API_URL="http://127.0.0.1:$WP_PORT"`) {
		t.Fatalf("start.sh must export WORKSPACE_API_URL for agent-server")
	}
	if !strings.Contains(sshNormalConfigureAndStartScript, "MULTI_USER_MODE=false") {
		t.Fatalf("env file must set MULTI_USER_MODE=false")
	}
	if !strings.Contains(sshNormalConfigureAndStartScript, "systemctl --user show-environment") {
		t.Fatalf("start script should detect user systemd bus via show-environment")
	}
}
