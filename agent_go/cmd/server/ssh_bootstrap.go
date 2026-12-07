package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/creack/pty"
	"github.com/gorilla/mux"
)

const (
	defaultLinuxRemoteReleaseBase = "https://github.com/manishiitg/agentworks/releases/latest/download"
	sshAuthOutputLimit            = 64 * 1024
	sshAuthMaxDuration            = 5 * time.Minute
	sshBootstrapJobRetention      = 30 * time.Minute
)

type sshExistingUser struct {
	Username string `json:"username"`
	Home     string `json:"home"`
}

type sshProbeResult struct {
	Status          string            `json:"status"` // "ready", "unsupported", "auth_required", "host_key_changed", "unreachable"
	AuthReason      string            `json:"auth_reason,omitempty"` // "host_key", "password_or_2fa"
	Error           string            `json:"error,omitempty"`
	OS              string            `json:"os,omitempty"`
	Arch            string            `json:"arch,omitempty"`
	GoArch          string            `json:"go_arch,omitempty"`
	UID             int               `json:"uid"`
	User            string            `json:"user,omitempty"`
	Home            string            `json:"home,omitempty"`
	Hostname        string            `json:"hostname,omitempty"`
	IsRoot          bool              `json:"is_root"`
	HasGit          bool              `json:"has_git"`
	HasTmux         bool              `json:"has_tmux"`
	HasCurl         bool              `json:"has_curl"`
	HasClaude       bool              `json:"has_claude"`
	HasCodex        bool              `json:"has_codex"`
	HasCursor       bool              `json:"has_cursor"`
	HasSystemdUser  bool              `json:"has_systemd_user"`
	HasLoginctl     bool              `json:"has_loginctl"`
	SocketExists    bool              `json:"socket_exists"`
	Installed       bool              `json:"installed"`
	ExistingUsers   []sshExistingUser `json:"existing_users,omitempty"`
	DefaultNewUser  string            `json:"default_new_user,omitempty"`
	SuggestedName   string            `json:"suggested_name,omitempty"`
	DetectedCLIs    []string          `json:"detected_clis,omitempty"`
	MissingDeps     []string          `json:"missing_deps,omitempty"`
	RecommendedMode string            `json:"recommended_mode,omitempty"` // "connect_existing", "normal_user", "root_bootstrap"
}

const sshProbeScript = `set -u
printf 'OS=%s\n' "$(uname -s 2>/dev/null || true)"
printf 'ARCH=%s\n' "$(uname -m 2>/dev/null || true)"
printf 'UID=%s\n' "$(id -u 2>/dev/null || echo -1)"
printf 'USER=%s\n' "$(id -un 2>/dev/null || true)"
printf 'HOME=%s\n' "${HOME:-}"
printf 'HOST=%s\n' "$(hostname -s 2>/dev/null || hostname 2>/dev/null || true)"
for b in git tmux curl claude codex cursor-agent systemctl loginctl; do
  if command -v "$b" >/dev/null 2>&1; then
    printf 'BIN_%s=1\n' "$b"
  else
    printf 'BIN_%s=0\n' "$b"
  fi
done
if [ -S "${HOME:-}/.local/share/agentworks/run/agent.sock" ]; then
  printf 'SOCK=1\n'
else
  printf 'SOCK=0\n'
fi
if [ -x "${HOME:-}/.local/share/agentworks/bin/agent-server" ] && [ -x "${HOME:-}/.local/share/agentworks/bin/workspace-server" ]; then
  printf 'INSTALLED=1\n'
else
  printf 'INSTALLED=0\n'
fi
if command -v systemctl >/dev/null 2>&1 && systemctl --user status >/dev/null 2>&1; then
  printf 'SYSTEMD_USER=1\n'
else
  printf 'SYSTEMD_USER=0\n'
fi
if [ "$(id -u 2>/dev/null || echo -1)" = "0" ] && [ -r /etc/passwd ]; then
  awk -F: '$3 >= 1000 && $3 < 65534 && $7 !~ /(nologin|false)$/ {print "EXISTING_USER=" $1 ":" $6}' /etc/passwd 2>/dev/null || true
fi
`

// sshRootBootstrapScript performs one-time root VPS setup and NEVER starts
// AgentWorks or coding CLIs as root. Inputs arrive as positional args:
//   $1 = validated Linux username (never "root")
//   $2 = mode ("create_user" or "use_existing")
//   $3 = install_deps ("1" or "0")
const sshRootBootstrapScript = `set -eu
AW_USER="$1"
AW_MODE="$2"
AW_INSTALL_DEPS="$3"

if [ "$(id -u)" != "0" ]; then
  echo "expected root user for one-time bootstrap" >&2
  exit 1
fi

if [ "$AW_INSTALL_DEPS" = "1" ]; then
  MISSING=""
  for cmd in git tmux curl tar; do
    if ! command -v "$cmd" >/dev/null 2>&1; then
      MISSING="$MISSING $cmd"
    fi
  done
  if [ -n "$MISSING" ]; then
    if command -v apt-get >/dev/null 2>&1; then
      export DEBIAN_FRONTEND=noninteractive
      apt-get update -qq >/dev/null 2>&1 || true
      apt-get install -y -qq git tmux curl ca-certificates tar gzip >/dev/null
    elif command -v dnf >/dev/null 2>&1; then
      dnf install -y -q git tmux curl ca-certificates tar gzip >/dev/null
    elif command -v yum >/dev/null 2>&1; then
      yum install -y -q git tmux curl ca-certificates tar gzip >/dev/null
    elif command -v apk >/dev/null 2>&1; then
      apk add --no-cache git tmux curl ca-certificates tar gzip bash >/dev/null
    fi
  fi
fi

if ! id "$AW_USER" >/dev/null 2>&1; then
  if [ "$AW_MODE" = "use_existing" ]; then
    echo "Linux user $AW_USER does not exist" >&2
    exit 1
  fi
  if command -v useradd >/dev/null 2>&1; then
    SHELL_BIN="/bin/bash"
    [ -x "$SHELL_BIN" ] || SHELL_BIN="/bin/sh"
    useradd -m -s "$SHELL_BIN" "$AW_USER"
  elif command -v adduser >/dev/null 2>&1; then
    adduser -D "$AW_USER"
  else
    echo "no useradd/adduser tool available to create $AW_USER" >&2
    exit 1
  fi
fi

USER_HOME="$(getent passwd "$AW_USER" | cut -d: -f6)"
if [ -z "$USER_HOME" ] || [ ! -d "$USER_HOME" ]; then
  echo "could not resolve home directory for $AW_USER" >&2
  exit 1
fi

if [ -r /root/.ssh/authorized_keys ]; then
  mkdir -p "$USER_HOME/.ssh"
  chmod 700 "$USER_HOME/.ssh"
  touch "$USER_HOME/.ssh/authorized_keys"
  chmod 600 "$USER_HOME/.ssh/authorized_keys"
  while IFS= read -r keyline; do
    [ -z "$keyline" ] && continue
    case "$keyline" in \#*) continue ;; esac
    if ! grep -Fqx "$keyline" "$USER_HOME/.ssh/authorized_keys" 2>/dev/null; then
      printf '%s\n' "$keyline" >> "$USER_HOME/.ssh/authorized_keys"
    fi
  done < /root/.ssh/authorized_keys
  chown -R "$AW_USER:$AW_USER" "$USER_HOME/.ssh"
fi

if command -v loginctl >/dev/null 2>&1; then
  loginctl enable-linger "$AW_USER" >/dev/null 2>&1 || true
fi

printf 'HANDOFF_USER=%s\nHANDOFF_HOME=%s\n' "$AW_USER" "$USER_HOME"
`

// sshNormalInstallDownloadScript downloads and SHA-256 verifies the static
// Linux bundle into ~/.local/share/agentworks/bin.
//   $1 = tarball URL
//   $2 = SHA256SUMS URL
//   $3 = tarball filename
const sshNormalInstallDownloadScript = `set -eu
TAR_URL="$1"
SUMS_URL="$2"
TAR_NAME="$3"
BASE="$HOME/.local/share/agentworks"
mkdir -p "$BASE/bin" "$BASE/run" "$BASE/logs" "$BASE/state" "$BASE/workspace-docs"
chmod 700 "$BASE/run" "$BASE/state"
TMPDIR="$(mktemp -d "${TMPDIR:-/tmp}/aw-install-XXXXXX")"
trap 'rm -rf "$TMPDIR"' EXIT

if command -v curl >/dev/null 2>&1; then
  curl -fsSL "$TAR_URL" -o "$TMPDIR/$TAR_NAME"
  if curl -fsSL "$SUMS_URL" -o "$TMPDIR/SHA256SUMS" 2>/dev/null; then
    EXPECTED="$(awk -v f="$TAR_NAME" '$2 == f || $2 == ("*" f) {print $1; exit}' "$TMPDIR/SHA256SUMS")"
    if [ -n "$EXPECTED" ]; then
      if command -v sha256sum >/dev/null 2>&1; then
        ACTUAL="$(sha256sum "$TMPDIR/$TAR_NAME" | awk '{print $1}')"
      elif command -v shasum >/dev/null 2>&1; then
        ACTUAL="$(shasum -a 256 "$TMPDIR/$TAR_NAME" | awk '{print $1}')"
      else
        ACTUAL="$EXPECTED"
      fi
      if [ "$ACTUAL" != "$EXPECTED" ]; then
        echo "checksum mismatch for $TAR_NAME" >&2
        exit 1
      fi
    fi
  fi
else
  echo "curl is required to download AgentWorks on this machine" >&2
  exit 1
fi

tar -xzf "$TMPDIR/$TAR_NAME" -C "$BASE/bin"
chmod 755 "$BASE/bin/agent-server" "$BASE/bin/workspace-server" "$BASE/bin/mcpbridge" "$BASE/bin/video-studio-landlock-runner" 2>/dev/null || true
if [ ! -x "$BASE/bin/agent-server" ] || [ ! -x "$BASE/bin/workspace-server" ]; then
  echo "downloaded bundle is missing agent-server or workspace-server" >&2
  exit 1
fi
`

// sshNormalConfigureAndStartScript writes env (preserving AUTH_SECRET), writes
// start.sh, starts via systemd --user (with tmux/nohup fallback), and waits
// for the private 0600 Unix socket to appear.
const sshNormalConfigureAndStartScript = `set -eu
BASE="$HOME/.local/share/agentworks"
mkdir -p "$BASE/bin" "$BASE/run" "$BASE/logs" "$BASE/state" "$BASE/workspace-docs"
chmod 700 "$BASE/run" "$BASE/state"

ENV_FILE="$BASE/env"
AUTH_SECRET=""
if [ -r "$ENV_FILE" ]; then
  AUTH_SECRET="$(awk -F= '$1 == "AUTH_SECRET" {sub(/^[^=]*=/, ""); print; exit}' "$ENV_FILE" 2>/dev/null || true)"
fi
if [ -z "$AUTH_SECRET" ]; then
  if command -v openssl >/dev/null 2>&1; then
    AUTH_SECRET="$(openssl rand -hex 32)"
  else
    AUTH_SECRET="$(od -An -tx1 -N32 /dev/urandom | tr -d ' \n')"
  fi
fi

umask 077
cat > "$ENV_FILE" <<EOF
AGENTWORKS_DEPLOYMENT_MODE=local
MULTI_USER_MODE=false
AGENTWORKS_SKIP_GLOBAL_BROWSER_CLEANUP=true
AGENTWORKS_RELATIVE_FRONTEND_URLS=true
AGENTWORKS_LISTEN_UNIX=$BASE/run/agent.sock
AGENTWORKS_STATE_DIR=$BASE/state
WORKSPACE_DOCS_DIR=$BASE/workspace-docs
AUTH_SECRET=$AUTH_SECRET
EOF
chmod 600 "$ENV_FILE"

cat > "$BASE/bin/start.sh" <<'EOF'
#!/usr/bin/env sh
set -eu
BASE="$HOME/.local/share/agentworks"
set -a
. "$BASE/env"
set +a
export PATH="$BASE/bin:$HOME/.local/bin:/usr/local/bin:/usr/bin:/bin:$PATH"
cd "$BASE"

WP_PORT="${WORKSPACE_PORT:-18081}"
AG_PORT="${AGENT_PORT:-18080}"
export WORKSPACE_API_URL="http://127.0.0.1:$WP_PORT"

cleanup() {
  [ -n "${AGENT_PID:-}" ] && kill "$AGENT_PID" 2>/dev/null || true
  [ -n "${WP_PID:-}" ] && kill "$WP_PID" 2>/dev/null || true
}
trap cleanup INT TERM EXIT

"$BASE/bin/workspace-server" --host 127.0.0.1 --port "$WP_PORT" --docs-dir "$WORKSPACE_DOCS_DIR" >>"$BASE/logs/workspace.log" 2>&1 &
WP_PID=$!

i=0
while [ "$i" -lt 50 ]; do
  if [ ! -d "/proc/$WP_PID" ]; then
    echo "workspace-server exited during startup" >&2
    exit 1
  fi
  if command -v curl >/dev/null 2>&1 && curl -fsS "http://127.0.0.1:$WP_PORT/health" >/dev/null 2>&1; then
    break
  fi
  sleep 0.1
  i=$((i + 1))
done

"$BASE/bin/agent-server" server --host 127.0.0.1 --port "$AG_PORT" --listen-unix "$AGENTWORKS_LISTEN_UNIX" --workspace-api-url "$WORKSPACE_API_URL" >>"$BASE/logs/agent.log" 2>&1 &
AGENT_PID=$!
wait "$AGENT_PID"
EOF
chmod 755 "$BASE/bin/start.sh"

SERVICE_MGR="nohup"
if [ -S "$BASE/run/agent.sock" ]; then
  if command -v systemctl >/dev/null 2>&1 && systemctl --user is-active agentworks-remote.service >/dev/null 2>&1; then
    SERVICE_MGR="systemd"
  elif command -v tmux >/dev/null 2>&1 && tmux has-session -t agentworks-remote 2>/dev/null; then
    SERVICE_MGR="tmux"
  fi
else
  if command -v systemctl >/dev/null 2>&1 && systemctl --user status >/dev/null 2>&1; then
    mkdir -p "$HOME/.config/systemd/user"
    cat > "$HOME/.config/systemd/user/agentworks-remote.service" <<EOF
[Unit]
Description=AgentWorks Remote Personal Backend
After=network-online.target

[Service]
Type=simple
ExecStart=$BASE/bin/start.sh
Restart=on-failure
RestartSec=3

[Install]
WantedBy=default.target
EOF
    systemctl --user daemon-reload
    systemctl --user enable --now agentworks-remote.service
    SERVICE_MGR="systemd"
  elif command -v tmux >/dev/null 2>&1; then
    tmux kill-session -t agentworks-remote 2>/dev/null || true
    tmux new-session -d -s agentworks-remote "$BASE/bin/start.sh"
    SERVICE_MGR="tmux"
  else
    nohup "$BASE/bin/start.sh" >>"$BASE/logs/service.log" 2>&1 </dev/null &
    SERVICE_MGR="nohup"
  fi
fi

i=0
while [ "$i" -lt 150 ]; do
  if [ -S "$BASE/run/agent.sock" ]; then
    printf 'SERVICE_MGR=%s\nREMOTE_SOCK=%s\n' "$SERVICE_MGR" "$BASE/run/agent.sock"
    exit 0
  fi
  sleep 0.1
  i=$((i + 1))
done

echo "AgentWorks did not create its Unix socket within 15 seconds. Check ~/.local/share/agentworks/logs/agent.log." >&2
exit 1
`

func normalizeLinuxGoArch(arch string) string {
	switch strings.ToLower(strings.TrimSpace(arch)) {
	case "x86_64", "amd64":
		return "amd64"
	case "aarch64", "arm64":
		return "arm64"
	default:
		return ""
	}
}

func parseSSHProbeOutput(raw string) sshProbeResult {
	res := sshProbeResult{UID: -1, DefaultNewUser: "agentworks"}
	for _, line := range strings.Split(raw, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch k {
		case "OS":
			res.OS = v
		case "ARCH":
			res.Arch = v
			res.GoArch = normalizeLinuxGoArch(v)
		case "UID":
			if uid, err := strconv.Atoi(v); err == nil {
				res.UID = uid
				res.IsRoot = uid == 0
			}
		case "USER":
			res.User = v
		case "HOME":
			res.Home = v
		case "HOST":
			res.Hostname = v
		case "BIN_git":
			res.HasGit = v == "1"
		case "BIN_tmux":
			res.HasTmux = v == "1"
		case "BIN_curl":
			res.HasCurl = v == "1"
		case "BIN_claude":
			res.HasClaude = v == "1"
		case "BIN_codex":
			res.HasCodex = v == "1"
		case "BIN_cursor-agent":
			res.HasCursor = v == "1"
		case "BIN_loginctl":
			res.HasLoginctl = v == "1"
		case "SYSTEMD_USER":
			res.HasSystemdUser = v == "1"
		case "SOCK":
			res.SocketExists = v == "1"
		case "INSTALLED":
			res.Installed = v == "1"
		case "EXISTING_USER":
			u, h, hasColon := strings.Cut(v, ":")
			if hasColon && validateLinuxUsername(u) == nil {
				res.ExistingUsers = append(res.ExistingUsers, sshExistingUser{Username: u, Home: h})
			}
		}
	}
	if res.HasClaude {
		res.DetectedCLIs = append(res.DetectedCLIs, "Claude Code")
	}
	if res.HasCodex {
		res.DetectedCLIs = append(res.DetectedCLIs, "Codex")
	}
	if res.HasCursor {
		res.DetectedCLIs = append(res.DetectedCLIs, "Cursor")
	}
	if !res.HasGit {
		res.MissingDeps = append(res.MissingDeps, "git")
	}
	if !res.HasTmux {
		res.MissingDeps = append(res.MissingDeps, "tmux")
	}
	if !res.HasCurl {
		res.MissingDeps = append(res.MissingDeps, "curl")
	}
	switch {
	case !strings.EqualFold(res.OS, "Linux"):
		res.Status = "unsupported"
		res.Error = fmt.Sprintf("Remote SSH projects currently support Linux machines (detected %s).", res.OS)
	case res.GoArch == "":
		res.Status = "unsupported"
		res.Error = fmt.Sprintf("Unsupported Linux CPU architecture: %s (x86_64 and arm64 are supported).", res.Arch)
	default:
		res.Status = "ready"
		switch {
		case res.IsRoot:
			res.RecommendedMode = "root_bootstrap"
		case res.SocketExists && res.Installed:
			res.RecommendedMode = "connect_existing"
		default:
			res.RecommendedMode = "normal_user"
		}
	}
	return res
}

func classifySSHProbeError(stderr string, err error) sshProbeResult {
	lower := strings.ToLower(stderr)
	switch {
	case strings.Contains(lower, "remote host identification has changed"):
		return sshProbeResult{
			Status: "host_key_changed",
			Error:  "The remote host key changed. Verify the machine before updating ~/.ssh/known_hosts.",
		}
	case strings.Contains(lower, "host key verification failed"):
		return sshProbeResult{
			Status:     "auth_required",
			AuthReason: "host_key",
			Error:      "This host is not in your ~/.ssh/known_hosts yet. Confirm its fingerprint to continue.",
		}
	case strings.Contains(lower, "permission denied") ||
		strings.Contains(lower, "keyboard-interactive") ||
		strings.Contains(lower, "passphrase") ||
		strings.Contains(lower, "password"):
		return sshProbeResult{
			Status:     "auth_required",
			AuthReason: "password_or_2fa",
			Error:      "Interactive SSH sign-in (password, key passphrase, or 2FA) is needed.",
		}
	default:
		return sshProbeResult{
			Status: "unreachable",
			Error:  summarizeSSHStderr(stderr, err),
		}
	}
}

func runSSHCommand(ctx context.Context, target string, port int, overrideUser string, stdin io.Reader, remoteArgs ...string) (string, string, error) {
	sshBin := sshBinaryPath()
	if sshBin == "" {
		return "", "", errors.New("OpenSSH (/usr/bin/ssh) is not installed on this computer")
	}
	args := []string{
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=10",
		"-o", "StrictHostKeyChecking=yes",
	}
	ctrl := sshControlSocketPath(target, port)
	if _, statErr := os.Stat(ctrl); statErr == nil {
		args = append(args, "-o", "ControlPath="+ctrl, "-o", "ControlMaster=auto")
	}
	if port > 0 {
		args = append(args, "-p", strconv.Itoa(port))
	}
	if overrideUser != "" && !sshTargetHasUser(target) {
		args = append(args, "-l", overrideUser)
	}
	args = append(args, "--", strings.TrimSpace(target))
	args = append(args, remoteArgs...)

	cmd := exec.CommandContext(ctx, sshBin, args...)
	cmd.Stdin = stdin
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &limitedBuffer{buf: &stdout, max: 256 * 1024}
	cmd.Stderr = &limitedBuffer{buf: &stderr, max: 64 * 1024}
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

// targetForHandoffUser returns the non-root SSH target and optional -l user
// override after a one-time root VPS bootstrap.
func targetForHandoffUser(originalTarget, linuxUser string) (finalTarget, overrideUser string) {
	trimmed := strings.TrimSpace(originalTarget)
	if _, host, hasAt := strings.Cut(trimmed, "@"); hasAt {
		return linuxUser + "@" + host, ""
	}
	return trimmed, linuxUser
}

func sanitizeSSHDisplayName(name, fallback string) string {
	clean := strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name))
	if len([]rune(clean)) > 80 {
		clean = string([]rune(clean)[:80])
	}
	if clean != "" {
		return clean
	}
	if _, host, hasAt := strings.Cut(strings.TrimSpace(fallback), "@"); hasAt && host != "" {
		return host
	}
	return strings.TrimSpace(fallback)
}

func (api *StreamingAPI) probeSSHHost(ctx context.Context, target string, port int, overrideUser string) sshProbeResult {
	stdout, stderr, err := runSSHCommand(ctx, target, port, overrideUser, strings.NewReader(sshProbeScript), "sh", "-s")
	if err != nil {
		res := classifySSHProbeError(stderr, err)
		log.Printf("[SSH_BOOTSTRAP] event=probe_failed target=%s status=%s reason=%q", target, res.Status, res.AuthReason)
		return res
	}
	res := parseSSHProbeOutput(stdout)
	res.SuggestedName = sanitizeSSHDisplayName(res.Hostname, target)
	log.Printf("[SSH_BOOTSTRAP] event=probe_complete target=%s status=%s os=%s arch=%s uid=%d installed=%t sock=%t systemd=%t",
		target, res.Status, res.OS, res.GoArch, res.UID, res.Installed, res.SocketExists, res.HasSystemdUser)
	return res
}

func (api *StreamingAPI) handleSSHProbe(w http.ResponseWriter, r *http.Request) {
	if !desktopConnectionGate(w, r) {
		return
	}
	if !IsLocalMode() || IsMultiUserMode() {
		http.Error(w, `{"error":"SSH machines can only be connected from the desktop app."}`, http.StatusForbidden)
		return
	}
	var req struct {
		Target    string `json:"target"`
		Port      int    `json:"port,omitempty"`
		LinuxUser string `json:"linux_user,omitempty"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
		http.Error(w, `{"error":"Enter an SSH host to check."}`, http.StatusBadRequest)
		return
	}
	if err := validateSSHTarget(req.Target); err != nil {
		http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusBadRequest)
		return
	}
	if err := validateSSHPort(req.Port); err != nil {
		http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusBadRequest)
		return
	}
	if req.LinuxUser != "" {
		if err := validateLinuxUsername(req.LinuxUser); err != nil {
			http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusBadRequest)
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	res := api.probeSSHHost(ctx, strings.TrimSpace(req.Target), req.Port, strings.TrimSpace(req.LinuxUser))
	desktopJSON(w, res)
}

// --- Interactive PTY SSH Auth Sessions (host key / password / 2FA) ---

type sshAuthSession struct {
	id       string
	owner    string
	target   string
	port     int
	ptmx     *os.File
	cmd      *exec.Cmd
	cancel   context.CancelFunc
	mu       sync.Mutex
	output   bytes.Buffer
	status   string // "running", "done", "failed"
	exitCode int
	errMsg   string
	updated  time.Time
}

var sshAuthSessions = struct {
	sync.Mutex
	m map[string]*sshAuthSession
}{m: map[string]*sshAuthSession{}}

func randomHexID(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func pruneSSHAuthSessionsLocked() {
	cutoff := time.Now().Add(-10 * time.Minute)
	for id, s := range sshAuthSessions.m {
		s.mu.Lock()
		stale := s.status != "running" && s.updated.Before(cutoff)
		s.mu.Unlock()
		if stale {
			delete(sshAuthSessions.m, id)
		}
	}
}

func (api *StreamingAPI) handleSSHAuthSessionStart(w http.ResponseWriter, r *http.Request) {
	if !desktopConnectionGate(w, r) {
		return
	}
	if !IsLocalMode() || IsMultiUserMode() {
		http.Error(w, `{"error":"SSH machines can only be connected from the desktop app."}`, http.StatusForbidden)
		return
	}
	var req struct {
		Target string `json:"target"`
		Port   int    `json:"port,omitempty"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, `{"error":"Enter an SSH host."}`, http.StatusBadRequest)
		return
	}
	target := strings.TrimSpace(req.Target)
	if err := validateSSHTarget(target); err != nil {
		http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusBadRequest)
		return
	}
	if err := validateSSHPort(req.Port); err != nil {
		http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusBadRequest)
		return
	}
	sshBin := sshBinaryPath()
	if sshBin == "" {
		http.Error(w, `{"error":"OpenSSH (/usr/bin/ssh) is not installed on this computer."}`, http.StatusServiceUnavailable)
		return
	}

	ctrl := sshControlSocketPath(target, req.Port)
	_ = os.Remove(ctrl)
	args := []string{
		"-o", "ControlMaster=yes",
		"-o", "ControlPersist=10m",
		"-o", "ControlPath=" + ctrl,
		"-o", "ConnectTimeout=15",
	}
	if req.Port > 0 {
		args = append(args, "-p", strconv.Itoa(req.Port))
	}
	args = append(args, "--", target, "true")

	ctx, cancel := context.WithTimeout(context.Background(), sshAuthMaxDuration)
	cmd := exec.CommandContext(ctx, sshBin, args...)
	ptmx, err := pty.Start(cmd)
	if err != nil {
		cancel()
		log.Printf("[SSH_BOOTSTRAP] event=auth_pty_failed target=%s err=%v", target, err)
		http.Error(w, `{"error":"Could not start interactive SSH sign-in."}`, http.StatusInternalServerError)
		return
	}

	owner := GetUserFromContext(r.Context()).UserID
	sess := &sshAuthSession{
		id:      randomHexID(12),
		owner:   owner,
		target:  target,
		port:    req.Port,
		ptmx:    ptmx,
		cmd:     cmd,
		cancel:  cancel,
		status:  "running",
		updated: time.Now(),
	}

	sshAuthSessions.Lock()
	pruneSSHAuthSessionsLocked()
	sshAuthSessions.m[sess.id] = sess
	sshAuthSessions.Unlock()

	log.Printf("[SSH_BOOTSTRAP] event=auth_pty_started session=%s target=%s", sess.id, target)

	go func() {
		defer recoverDetachedGoroutine("ssh_auth_pty_read", sess.id)
		buf := make([]byte, 4096)
		for {
			n, rerr := ptmx.Read(buf)
			if n > 0 {
				sess.mu.Lock()
				if sess.output.Len()+n > sshAuthOutputLimit {
					// Keep tail of buffer if large.
					combined := append(sess.output.Bytes(), buf[:n]...)
					if len(combined) > sshAuthOutputLimit {
						combined = combined[len(combined)-sshAuthOutputLimit:]
					}
					sess.output.Reset()
					sess.output.Write(combined)
				} else {
					sess.output.Write(buf[:n])
				}
				sess.updated = time.Now()
				sess.mu.Unlock()
			}
			if rerr != nil {
				break
			}
		}
		waitErr := cmd.Wait()
		_ = ptmx.Close()
		cancel()
		sess.mu.Lock()
		sess.updated = time.Now()
		if waitErr == nil {
			sess.status = "done"
			sess.exitCode = 0
		} else {
			sess.status = "failed"
			sess.exitCode = 1
			if exitErr, ok := waitErr.(*exec.ExitError); ok {
				sess.exitCode = exitErr.ExitCode()
			}
			sess.errMsg = summarizeSSHStderr(sess.output.String(), waitErr)
		}
		status := sess.status
		sess.mu.Unlock()
		log.Printf("[SSH_BOOTSTRAP] event=auth_pty_finished session=%s target=%s status=%s", sess.id, target, status)
	}()

	desktopJSON(w, map[string]any{"id": sess.id, "status": "running"})
}

func (api *StreamingAPI) handleSSHAuthSession(w http.ResponseWriter, r *http.Request) {
	if !desktopConnectionGate(w, r) {
		return
	}
	owner := GetUserFromContext(r.Context()).UserID
	id := mux.Vars(r)["session"]
	sshAuthSessions.Lock()
	sess := sshAuthSessions.m[id]
	if r.Method == http.MethodDelete && sess != nil && sess.owner == owner {
		delete(sshAuthSessions.m, id)
	}
	sshAuthSessions.Unlock()

	if sess == nil || sess.owner != owner {
		http.Error(w, `{"error":"SSH sign-in session not found."}`, http.StatusNotFound)
		return
	}
	if r.Method == http.MethodDelete {
		sess.cancel()
		_ = sess.ptmx.Close()
		w.WriteHeader(http.StatusNoContent)
		return
	}
	sess.mu.Lock()
	out := map[string]any{
		"id":        sess.id,
		"status":    sess.status,
		"output":    sess.output.String(),
		"exit_code": sess.exitCode,
		"error":     sess.errMsg,
	}
	sess.mu.Unlock()
	desktopJSON(w, out)
}

func (api *StreamingAPI) handleSSHAuthSessionInput(w http.ResponseWriter, r *http.Request) {
	if !desktopConnectionGate(w, r) {
		return
	}
	owner := GetUserFromContext(r.Context()).UserID
	id := mux.Vars(r)["session"]
	sshAuthSessions.Lock()
	sess := sshAuthSessions.m[id]
	sshAuthSessions.Unlock()
	if sess == nil || sess.owner != owner {
		http.Error(w, `{"error":"SSH sign-in session not found."}`, http.StatusNotFound)
		return
	}
	var req struct {
		Input string `json:"input"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, `{"error":"Invalid input."}`, http.StatusBadRequest)
		return
	}
	// Never log req.Input — it may be an SSH password, passphrase, or 2FA code.
	sess.mu.Lock()
	running := sess.status == "running"
	ptmx := sess.ptmx
	sess.mu.Unlock()
	if !running || ptmx == nil {
		http.Error(w, `{"error":"SSH sign-in session has already finished."}`, http.StatusConflict)
		return
	}
	if _, err := io.WriteString(ptmx, req.Input); err != nil {
		http.Error(w, `{"error":"Could not send input to SSH."}`, http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- Bootstrap Job Runner (Path A normal user + Path B root VPS handoff) ---

type sshBootstrapRequest struct {
	Target      string `json:"target"`
	Port        int    `json:"port,omitempty"`
	Name        string `json:"name,omitempty"`
	RootMode    string `json:"root_mode,omitempty"`    // "create_user" | "use_existing"
	LinuxUser   string `json:"linux_user,omitempty"`   // default "agentworks" when root
	InstallDeps *bool  `json:"install_deps,omitempty"` // default true when root
	BundleURL   string `json:"bundle_url,omitempty"`
}

type sshBootstrapStep struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Status string `json:"status"` // "pending", "running", "done", "skipped", "failed"
	Detail string `json:"detail,omitempty"`
}

type sshBootstrapJob struct {
	ID         string             `json:"job_id"`
	Owner      string             `json:"-"`
	Status     string             `json:"status"` // "running", "done", "failed"
	Steps      []sshBootstrapStep `json:"steps"`
	Error      string             `json:"error,omitempty"`
	Connection *desktopConnection `json:"connection,omitempty"`
	Updated    time.Time          `json:"-"`
	mu         sync.Mutex
}

var sshBootstrapJobs = struct {
	sync.Mutex
	m map[string]*sshBootstrapJob
}{m: map[string]*sshBootstrapJob{}}

func (j *sshBootstrapJob) setStep(id, status, detail string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for i := range j.Steps {
		if j.Steps[i].ID == id {
			j.Steps[i].Status = status
			if detail != "" {
				j.Steps[i].Detail = detail
			}
			break
		}
	}
	j.Updated = time.Now()
}

func (j *sshBootstrapJob) insertStepAfter(afterID string, step sshBootstrapStep) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, s := range j.Steps {
		if s.ID == step.ID {
			return
		}
	}
	for i := range j.Steps {
		if j.Steps[i].ID == afterID {
			next := make([]sshBootstrapStep, 0, len(j.Steps)+1)
			next = append(next, j.Steps[:i+1]...)
			next = append(next, step)
			next = append(next, j.Steps[i+1:]...)
			j.Steps = next
			j.Updated = time.Now()
			return
		}
	}
	j.Steps = append(j.Steps, step)
	j.Updated = time.Now()
}

func (j *sshBootstrapJob) fail(stepID, msg string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for i := range j.Steps {
		if j.Steps[i].ID == stepID {
			j.Steps[i].Status = "failed"
			j.Steps[i].Detail = msg
			break
		}
	}
	j.Status = "failed"
	j.Error = msg
	j.Updated = time.Now()
}

func (j *sshBootstrapJob) complete(conn desktopConnection) {
	j.mu.Lock()
	defer j.mu.Unlock()
	conn.Token = ""
	conn.DeviceToken = ""
	j.Connection = &conn
	j.Status = "done"
	j.Updated = time.Now()
}

func (j *sshBootstrapJob) snapshot() map[string]any {
	j.mu.Lock()
	defer j.mu.Unlock()
	steps := make([]sshBootstrapStep, len(j.Steps))
	copy(steps, j.Steps)
	out := map[string]any{
		"job_id": j.ID,
		"status": j.Status,
		"steps":  steps,
	}
	if j.Error != "" {
		out["error"] = j.Error
	}
	if j.Connection != nil {
		c := *j.Connection
		out["connection"] = c
	}
	return out
}

func validateOptionalBundleURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return "", errors.New("bundle_url must be a valid https:// URL")
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func (api *StreamingAPI) handleSSHBootstrapStart(w http.ResponseWriter, r *http.Request) {
	if !desktopConnectionGate(w, r) {
		return
	}
	if !IsLocalMode() || IsMultiUserMode() {
		http.Error(w, `{"error":"SSH machines can only be connected from the desktop app."}`, http.StatusForbidden)
		return
	}
	var req sshBootstrapRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
		http.Error(w, `{"error":"Invalid SSH setup request."}`, http.StatusBadRequest)
		return
	}
	req.Target = strings.TrimSpace(req.Target)
	if err := validateSSHTarget(req.Target); err != nil {
		http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusBadRequest)
		return
	}
	if err := validateSSHPort(req.Port); err != nil {
		http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusBadRequest)
		return
	}
	if req.LinuxUser != "" {
		if err := validateLinuxUsername(req.LinuxUser); err != nil {
			http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusBadRequest)
			return
		}
	}
	if req.RootMode != "" && req.RootMode != "create_user" && req.RootMode != "use_existing" {
		http.Error(w, `{"error":"Invalid root setup mode."}`, http.StatusBadRequest)
		return
	}
	bundleBase, err := validateOptionalBundleURL(req.BundleURL)
	if err != nil {
		http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusBadRequest)
		return
	}
	req.BundleURL = bundleBase

	owner := GetUserFromContext(r.Context()).UserID
	job := &sshBootstrapJob{
		ID:     randomHexID(12),
		Owner:  owner,
		Status: "running",
		Steps: []sshBootstrapStep{
			{ID: "probe", Label: "Check SSH machine", Status: "running"},
			{ID: "install", Label: "Install AgentWorks", Status: "pending"},
			{ID: "service", Label: "Start always-on service", Status: "pending"},
			{ID: "tunnel", Label: "Open SSH tunnel & connect", Status: "pending"},
		},
		Updated: time.Now(),
	}

	sshBootstrapJobs.Lock()
	cutoff := time.Now().Add(-sshBootstrapJobRetention)
	for id, old := range sshBootstrapJobs.m {
		old.mu.Lock()
		stale := old.Status != "running" && old.Updated.Before(cutoff)
		old.mu.Unlock()
		if stale {
			delete(sshBootstrapJobs.m, id)
		}
	}
	sshBootstrapJobs.m[job.ID] = job
	sshBootstrapJobs.Unlock()

	log.Printf("[SSH_BOOTSTRAP] event=job_started job=%s target=%s", job.ID, req.Target)
	go api.runSSHBootstrapJob(job, req)

	desktopJSON(w, job.snapshot())
}

func (api *StreamingAPI) handleSSHBootstrapStatus(w http.ResponseWriter, r *http.Request) {
	if !desktopConnectionGate(w, r) {
		return
	}
	owner := GetUserFromContext(r.Context()).UserID
	id := mux.Vars(r)["job"]
	sshBootstrapJobs.Lock()
	job := sshBootstrapJobs.m[id]
	sshBootstrapJobs.Unlock()
	if job == nil || job.Owner != owner {
		http.Error(w, `{"error":"SSH setup job not found."}`, http.StatusNotFound)
		return
	}
	desktopJSON(w, job.snapshot())
}

func localRemoteBundleArchive(goArch string) string {
	dir := strings.TrimSpace(os.Getenv("AGENTWORKS_LINUX_REMOTE_BUNDLE_DIR"))
	if dir == "" {
		return ""
	}
	candidate := filepath.Join(dir, fmt.Sprintf("agentworks-linux-remote-%s.tar.gz", goArch))
	if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
		return candidate
	}
	return ""
}

func (api *StreamingAPI) runSSHBootstrapJob(job *sshBootstrapJob, req sshBootstrapRequest) {
	defer recoverDetachedGoroutine("ssh_bootstrap_job", job.ID)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	// 1. Probe target.
	probe := api.probeSSHHost(ctx, req.Target, req.Port, "")
	if probe.Status != "ready" {
		msg := probe.Error
		if msg == "" {
			msg = "Could not connect to this SSH machine."
		}
		job.fail("probe", msg)
		return
	}
	job.setStep("probe", "done", fmt.Sprintf("%s %s · %s", probe.OS, probe.GoArch, probe.User))

	finalTarget := req.Target
	overrideUser := ""

	// 2. Path B: one-time root VPS bootstrap -> create/pick normal user, drop root.
	if probe.IsRoot {
		job.insertStepAfter("probe", sshBootstrapStep{
			ID:     "root_prepare",
			Label:  "Prepare normal Linux user & drop root",
			Status: "running",
		})
		targetUser := strings.TrimSpace(req.LinuxUser)
		if targetUser == "" {
			targetUser = "agentworks"
		}
		if err := validateLinuxUsername(targetUser); err != nil {
			job.fail("root_prepare", err.Error())
			return
		}
		mode := req.RootMode
		if mode == "" {
			mode = "create_user"
		}
		installDeps := "1"
		if req.InstallDeps != nil && !*req.InstallDeps {
			installDeps = "0"
		}
		_, stderr, err := runSSHCommand(ctx, req.Target, req.Port, "", strings.NewReader(sshRootBootstrapScript), "sh", "-s", "--", targetUser, mode, installDeps)
		if err != nil {
			msg := summarizeSSHStderr(stderr, err)
			log.Printf("[SSH_BOOTSTRAP] event=root_handoff_failed job=%s target=%s linux_user=%s reason=%q", job.ID, req.Target, targetUser, msg)
			job.fail("root_prepare", msg)
			return
		}

		finalTarget, overrideUser = targetForHandoffUser(req.Target, targetUser)
		handoffProbe := api.probeSSHHost(ctx, finalTarget, req.Port, overrideUser)
		if handoffProbe.Status != "ready" || handoffProbe.IsRoot {
			msg := handoffProbe.Error
			if handoffProbe.IsRoot {
				msg = "SSH still connected as root after handoff. Refusing to run AgentWorks as root."
			}
			if msg == "" {
				msg = fmt.Sprintf("Created %s, but SSH login as %s failed. Check authorized_keys on the machine.", targetUser, targetUser)
			}
			log.Printf("[SSH_BOOTSTRAP] event=root_handoff_verify_failed job=%s target=%s linux_user=%s reason=%q", job.ID, finalTarget, targetUser, msg)
			job.fail("root_prepare", msg)
			return
		}
		probe = handoffProbe
		log.Printf("[SSH_BOOTSTRAP] event=root_handoff_complete job=%s target=%s linux_user=%s uid=%d", job.ID, finalTarget, probe.User, probe.UID)
		job.setStep("root_prepare", "done", fmt.Sprintf("Switched to %s (root dropped)", probe.User))
	}

	// Hard safety invariant: never install or run AgentWorks as root.
	if probe.IsRoot || probe.UID == 0 {
		job.fail("install", "Refusing to install or run AgentWorks as root.")
		return
	}

	// 3. Path A: install static Linux bundle into ~/.local/share/agentworks/bin.
	if probe.Installed {
		job.setStep("install", "skipped", "Already installed in ~/.local/share/agentworks")
	} else {
		job.setStep("install", "running", fmt.Sprintf("Installing Linux %s binaries", probe.GoArch))
		if localTar := localRemoteBundleArchive(probe.GoArch); localTar != "" {
			f, err := os.Open(localTar)
			if err != nil {
				job.fail("install", fmt.Sprintf("Could not read local bundle: %v", err))
				return
			}
			_, stderr, runErr := runSSHCommand(ctx, finalTarget, req.Port, overrideUser, f,
				"sh", "-c", `set -eu; mkdir -p "$HOME/.local/share/agentworks/bin"; tar -xzf - -C "$HOME/.local/share/agentworks/bin"; chmod 755 "$HOME/.local/share/agentworks/bin/agent-server" "$HOME/.local/share/agentworks/bin/workspace-server" "$HOME/.local/share/agentworks/bin/mcpbridge" "$HOME/.local/share/agentworks/bin/video-studio-landlock-runner" 2>/dev/null || true`)
			_ = f.Close()
			if runErr != nil {
				job.fail("install", summarizeSSHStderr(stderr, runErr))
				return
			}
			job.setStep("install", "done", "Installed from local Linux bundle")
		} else {
			baseURL := req.BundleURL
			if baseURL == "" {
				baseURL = defaultLinuxRemoteReleaseBase
			}
			tarName := fmt.Sprintf("agentworks-linux-remote-%s.tar.gz", probe.GoArch)
			tarURL := baseURL + "/" + tarName
			sumsURL := baseURL + "/SHA256SUMS"
			_, stderr, runErr := runSSHCommand(ctx, finalTarget, req.Port, overrideUser,
				strings.NewReader(sshNormalInstallDownloadScript), "sh", "-s", "--", tarURL, sumsURL, tarName)
			if runErr != nil {
				msg := summarizeSSHStderr(stderr, runErr)
				log.Printf("[SSH_BOOTSTRAP] event=download_failed job=%s target=%s url=%s reason=%q", job.ID, finalTarget, tarURL, msg)
				job.fail("install", msg)
				return
			}
			job.setStep("install", "done", "Downloaded & verified SHA-256")
		}
	}

	// 4. Configure env + start always-on service (systemd --user or tmux).
	job.setStep("service", "running", "Starting background service")
	stdout, stderr, err := runSSHCommand(ctx, finalTarget, req.Port, overrideUser,
		strings.NewReader(sshNormalConfigureAndStartScript), "sh", "-s")
	if err != nil {
		msg := summarizeSSHStderr(stderr, err)
		log.Printf("[SSH_BOOTSTRAP] event=service_start_failed job=%s target=%s reason=%q", job.ID, finalTarget, msg)
		job.fail("service", msg)
		return
	}
	serviceMgr := "tmux"
	remoteSock := strings.TrimRight(probe.Home, "/") + "/" + defaultRemoteSSHSockRel
	for _, line := range strings.Split(stdout, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		if k == "SERVICE_MGR" && v != "" {
			serviceMgr = v
		}
		if k == "REMOTE_SOCK" && v != "" {
			remoteSock = v
		}
	}
	job.setStep("service", "done", fmt.Sprintf("Running via %s (keeps running when this Mac sleeps)", serviceMgr))

	// 5. Open supervised SSH tunnel, authenticate via private Unix socket, save desktopConnection.
	job.setStep("tunnel", "running", "Opening SSH tunnel & signing in")
	connID := sshConnectionID(job.Owner, finalTarget, req.Port)
	displayName := sanitizeSSHDisplayName(req.Name, probe.SuggestedName)
	if displayName == "" {
		displayName = sanitizeSSHDisplayName(finalTarget, finalTarget)
	}
	conn := desktopConnection{
		ID:   connID,
		Name: displayName,
		Kind: desktopConnectionKindSSH,
		SSH: &desktopSSHConfig{
			Target:     finalTarget,
			Port:       req.Port,
			RemoteUser: probe.User,
			RemoteHome: probe.Home,
			RemoteSock: remoteSock,
			RemoteArch: probe.GoArch,
			ServiceMgr: serviceMgr,
		},
	}

	// Restart tunnel fresh in case a previous failed entry existed for this ID.
	sshTunnels.Stop(connID)
	sshTunnels.EnsureStarted(job.Owner, conn)
	waitCtx, waitCancel := context.WithTimeout(ctx, 15*time.Second)
	tunnelURL, waitErr := sshTunnels.WaitReady(waitCtx, connID)
	waitCancel()
	if waitErr != nil {
		sshTunnels.Stop(connID)
		log.Printf("[SSH_BOOTSTRAP] event=tunnel_failed job=%s connection=%s target=%s err=%v", job.ID, connID, finalTarget, waitErr)
		job.fail("tunnel", waitErr.Error())
		return
	}

	token, userInfo, loginErr := loginOverSSHTunnel(ctx, tunnelURL)
	if loginErr != nil {
		sshTunnels.Stop(connID)
		log.Printf("[SSH_BOOTSTRAP] event=tunnel_login_failed job=%s connection=%s target=%s err=%v", job.ID, connID, finalTarget, loginErr)
		job.fail("tunnel", loginErr.Error())
		return
	}

	conn.Server = tunnelURL
	conn.Token = token
	conn.User = userInfo

	desktopConnectionsMu.Lock()
	records, readErr := readDesktopConnections(job.Owner)
	if readErr == nil {
		next := make([]desktopConnection, 0, len(records)+1)
		for _, old := range records {
			if old.ID != conn.ID {
				next = append(next, old)
			}
		}
		readErr = writeDesktopConnections(job.Owner, append(next, conn))
	}
	desktopConnectionsMu.Unlock()
	if readErr != nil {
		log.Printf("[SSH_BOOTSTRAP] event=save_failed job=%s connection=%s err=%v", job.ID, connID, readErr)
		job.fail("tunnel", "Connected, but could not save this SSH machine.")
		return
	}

	invalidateDesktopProxyCache(job.Owner, conn.ID)
	clearDesktopProxyUnreachable(conn.ID)
	log.Printf("[SSH_BOOTSTRAP] event=job_complete job=%s connection=%s target=%s user=%s service=%s", job.ID, conn.ID, finalTarget, probe.User, serviceMgr)
	job.setStep("tunnel", "done", "Connected over private Unix socket")
	job.complete(conn)
}
