package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/creack/pty"
	"github.com/gorilla/mux"
)

const (
	linuxRemoteReleasesURL   = "https://github.com/manishiitg/agentworks/releases"
	sshAuthOutputLimit       = 64 * 1024
	sshAuthMaxDuration       = 5 * time.Minute
	sshBootstrapJobRetention = 30 * time.Minute
)

type sshExistingUser struct {
	Username string `json:"username"`
	Home     string `json:"home"`
}

type sshProbeResult struct {
	Status       string `json:"status"`                // "ready", "unsupported", "auth_required", "host_key_changed", "unreachable", "key_permissions"
	AuthReason   string `json:"auth_reason,omitempty"` // "host_key", "password_or_2fa"
	Error        string `json:"error,omitempty"`
	OS           string `json:"os,omitempty"`
	Arch         string `json:"arch,omitempty"`
	GoArch       string `json:"go_arch,omitempty"`
	UID          int    `json:"uid"`
	User         string `json:"user,omitempty"`
	Home         string `json:"home,omitempty"`
	Hostname     string `json:"hostname,omitempty"`
	IsRoot       bool   `json:"is_root"`
	ServiceMgr   string `json:"service_mgr,omitempty"` // "systemd" | "tmux" | ""
	SocketExists bool   `json:"socket_exists"`
	Installed    bool   `json:"installed"`
	// InstalledVersion is the bundle version recorded in ~/.local/share/agentworks/VERSION at install time.
	InstalledVersion string            `json:"installed_version,omitempty"`
	ExistingUsers    []sshExistingUser `json:"existing_users,omitempty"`
	DefaultNewUser   string            `json:"default_new_user,omitempty"`
	SuggestedName    string            `json:"suggested_name,omitempty"`
	DetectedCLIs     []string          `json:"detected_clis,omitempty"`
	MissingDeps      []string          `json:"missing_deps,omitempty"`
	RecommendedMode  string            `json:"recommended_mode,omitempty"` // "connect_existing", "normal_user", "root_bootstrap"
	// HostKeys: a machine this Mac has not seen yet, with the fingerprints to show before trusting it.
	HostKeys []sshHostKey `json:"host_keys,omitempty"`
}

const sshProbeScript = `set -u
# Some sshd setups start no login session, so XDG_RUNTIME_DIR is unset and systemctl --user can't find the user
# manager even though it runs (linger on). Its bus lives in /run/user/<uid>.
if [ -z "${XDG_RUNTIME_DIR:-}" ] && [ -d "/run/user/$(id -u)" ]; then
  export XDG_RUNTIME_DIR="/run/user/$(id -u)"
fi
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
printf 'VERSION=%s\n' "$(head -n 1 "${HOME:-}/.local/share/agentworks/VERSION" 2>/dev/null || true)"
if command -v systemctl >/dev/null 2>&1 && systemctl --user show-environment >/dev/null 2>&1; then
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
//
//	$1 = validated Linux username (never "root")
//	$2 = mode ("create_user" or "use_existing")
//	$3 = install_deps ("1" or "0")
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
    # A failed package step stops the setup here with what to fix, instead of failing later or silently.
    if command -v apt-get >/dev/null 2>&1; then
      export DEBIAN_FRONTEND=noninteractive
      apt-get update -qq >/dev/null || { echo "apt-get update failed on this machine. Fix its package sources, then try again." >&2; exit 1; }
      apt-get install -y -qq git tmux curl ca-certificates tar gzip >/dev/null || { echo "Could not install:$MISSING (apt-get install failed)." >&2; exit 1; }
    elif command -v dnf >/dev/null 2>&1; then
      dnf install -y -q git tmux curl ca-certificates tar gzip >/dev/null || { echo "Could not install:$MISSING (dnf install failed)." >&2; exit 1; }
    elif command -v yum >/dev/null 2>&1; then
      yum install -y -q git tmux curl ca-certificates tar gzip >/dev/null || { echo "Could not install:$MISSING (yum install failed)." >&2; exit 1; }
    elif command -v apk >/dev/null 2>&1; then
      apk add --no-cache git tmux curl ca-certificates tar gzip bash >/dev/null || { echo "Could not install:$MISSING (apk add failed)." >&2; exit 1; }
    else
      echo "No supported package manager found. Install$MISSING on this machine, then try again." >&2
      exit 1
    fi
    for cmd in $MISSING; do
      if ! command -v "$cmd" >/dev/null 2>&1; then
        echo "$cmd is still missing after installing packages. Install it on this machine, then try again." >&2
        exit 1
      fi
    done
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
  chown -R "$AW_USER:" "$USER_HOME/.ssh"
fi

# Linger keeps the user's systemd service running with nobody logged in and after a reboot. Where systemd-logind
# exists, root can always turn it on, so a failure is a real problem and stops the setup.
if command -v loginctl >/dev/null 2>&1; then
  if ! loginctl enable-linger "$AW_USER" >/dev/null 2>&1 || [ ! -e "/var/lib/systemd/linger/$AW_USER" ]; then
    echo "Could not turn on linger for $AW_USER (loginctl enable-linger), so AgentWorks would stop when you log out. Check systemd-logind on this machine, then try again." >&2
    exit 1
  fi
fi

printf 'HANDOFF_USER=%s\nHANDOFF_HOME=%s\n' "$AW_USER" "$USER_HOME"
`

// sshNormalInstallScript installs the static Linux bundle into ~/.local/share/agentworks/bin and records its version.
// The archive comes either from a pinned release URL (checked against that release's SHA256SUMS) or on stdin from a
// local bundle on the Mac. Files are unpacked next to bin/ and renamed into place, so an upgrade works while the old
// binaries are still running.
//
//	$1 = "url" or "stdin"
//	$2 = tarball URL ("" for stdin)
//	$3 = SHA256SUMS URL ("" for stdin)
//	$4 = tarball filename
//	$5 = bundle version to record
const sshNormalInstallScript = `set -eu
MODE="$1"
TAR_URL="$2"
SUMS_URL="$3"
TAR_NAME="$4"
WANT_VERSION="$5"
BASE="$HOME/.local/share/agentworks"
mkdir -p "$BASE/bin" "$BASE/run" "$BASE/logs" "$BASE/state" "$BASE/workspace-docs"
chmod 700 "$BASE/run" "$BASE/state"
WORK="$(mktemp -d "$BASE/.install-XXXXXX")"
trap 'rm -rf "$WORK"' EXIT

if [ "$MODE" = "stdin" ]; then
  cat > "$WORK/$TAR_NAME"
else
  if ! command -v curl >/dev/null 2>&1; then
    echo "curl is required to download AgentWorks on this machine" >&2
    exit 1
  fi
  # The explanation goes first: only the first stderr line reaches the person.
  if ! curl -fsSL "$TAR_URL" -o "$WORK/$TAR_NAME" 2>"$WORK/curl.err"; then
    echo "Could not download $TAR_NAME for AgentWorks $WANT_VERSION: this release may not include the Linux bundle yet. Update the Mac app and try again. ($(head -c 200 "$WORK/curl.err" | tr '\n' ' '))" >&2
    exit 1
  fi
  if ! curl -fsSL "$SUMS_URL" -o "$WORK/SHA256SUMS" 2>"$WORK/curl.err"; then
    echo "Could not download SHA256SUMS for AgentWorks $WANT_VERSION. ($(head -c 200 "$WORK/curl.err" | tr '\n' ' '))" >&2
    exit 1
  fi
  EXPECTED="$(awk -v f="$TAR_NAME" '$2 == f || $2 == ("*" f) {print $1; exit}' "$WORK/SHA256SUMS")"
  if [ -z "$EXPECTED" ]; then
    echo "SHA256SUMS does not contain a checksum entry for $TAR_NAME" >&2
    exit 1
  fi
  if command -v sha256sum >/dev/null 2>&1; then
    ACTUAL="$(sha256sum "$WORK/$TAR_NAME" | awk '{print $1}')"
  elif command -v shasum >/dev/null 2>&1; then
    ACTUAL="$(shasum -a 256 "$WORK/$TAR_NAME" | awk '{print $1}')"
  else
    echo "sha256sum or shasum is required to verify $TAR_NAME" >&2
    exit 1
  fi
  if [ "$ACTUAL" != "$EXPECTED" ]; then
    echo "checksum mismatch for $TAR_NAME" >&2
    exit 1
  fi
fi

mkdir -p "$WORK/unpacked"
tar -xzf "$WORK/$TAR_NAME" -C "$WORK/unpacked"
if [ ! -f "$WORK/unpacked/agent-server" ] || [ ! -f "$WORK/unpacked/workspace-server" ]; then
  echo "the AgentWorks bundle is missing agent-server or workspace-server" >&2
  exit 1
fi
for f in "$WORK/unpacked"/*; do
  [ -f "$f" ] || continue
  chmod 755 "$f"
  mv -f "$f" "$BASE/bin/$(basename "$f")"
done
if [ -d "$WORK/unpacked/static" ] && [ -f "$WORK/unpacked/static/index.html" ]; then
  rm -rf "$BASE/static.new"
  mv "$WORK/unpacked/static" "$BASE/static.new"
  rm -rf "$BASE/static"
  mv "$BASE/static.new" "$BASE/static"
fi
# The bundled MCP catalog replaces the base file each install; servers people add live in mcp_servers_clean_user.json.
if [ -f "$WORK/unpacked/configs/mcp_servers_clean.json" ]; then
  mkdir -p "$BASE/configs"
  mv -f "$WORK/unpacked/configs/mcp_servers_clean.json" "$BASE/configs/mcp_servers_clean.json"
fi
printf '%s\n' "$WANT_VERSION" > "$BASE/VERSION"
`

// sshNormalConfigureAndStartScript writes env (preserving AUTH_SECRET and
// WORKSPACE_API_TOKEN), writes start.sh, runs it under systemd --user when linger
// is on (tmux otherwise), and waits for the private 0600 Unix socket to appear.
//
//	$1 = "1" to restart the service (a new bundle was just installed), else "0"
const sshNormalConfigureAndStartScript = `set -eu
RESTART="${1:-0}"
BASE="$HOME/.local/share/agentworks"
# Some sshd setups start no login session, so XDG_RUNTIME_DIR is unset and systemctl --user can't find the user
# manager even though it runs (linger on). Its bus lives in /run/user/<uid>.
if [ -z "${XDG_RUNTIME_DIR:-}" ] && [ -d "/run/user/$(id -u)" ]; then
  export XDG_RUNTIME_DIR="/run/user/$(id -u)"
fi
mkdir -p "$BASE/bin" "$BASE/run" "$BASE/logs" "$BASE/state" "$BASE/workspace-docs"
chmod 700 "$BASE/run" "$BASE/state"

ENV_FILE="$BASE/env"
read_env_val() {
  if [ -r "$ENV_FILE" ]; then
    awk -F= -v k="$1" '$1 == k {sub(/^[^=]*=/, ""); print; exit}' "$ENV_FILE" 2>/dev/null || true
  fi
}
gen_secret() {
  if command -v openssl >/dev/null 2>&1; then
    openssl rand -hex 32
  else
    od -An -tx1 -N32 /dev/urandom | tr -d ' \n'
  fi
}

AUTH_SECRET="$(read_env_val AUTH_SECRET)"
[ -n "$AUTH_SECRET" ] || AUTH_SECRET="$(gen_secret)"
WORKSPACE_API_TOKEN="$(read_env_val WORKSPACE_API_TOKEN)"
[ -n "$WORKSPACE_API_TOKEN" ] || WORKSPACE_API_TOKEN="$(gen_secret)"

umask 077
cat > "$ENV_FILE" <<EOF
AGENTWORKS_DEPLOYMENT_MODE=local
MULTI_USER_MODE=false
AGENTWORKS_SKIP_GLOBAL_BROWSER_CLEANUP=true
AGENTWORKS_BROWSER_STAGING_NAMESPACE=agentworks-remote-$(id -u)
AGENTWORKS_RELATIVE_FRONTEND_URLS=true
AGENTWORKS_LISTEN_UNIX=$BASE/run/agent.sock
STATIC_DIR=$BASE/static
WORKSPACE_DOCS_DIR=$BASE/workspace-docs
WORKSPACE_DOCS_PATH=$BASE/workspace-docs
DOCS_DIR=$BASE/workspace-docs
NATIVE_WORKSPACE=true
AUTH_SECRET=$AUTH_SECRET
WORKSPACE_API_TOKEN=$WORKSPACE_API_TOKEN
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
if [ -s "$BASE/VERSION" ] && [ -z "${AGENTWORKS_APP_VERSION:-}" ]; then
  export AGENTWORKS_APP_VERSION="$(head -n 1 "$BASE/VERSION" 2>/dev/null || true)"
fi
cd "$BASE"

WP_PORT="${WORKSPACE_PORT:-18081}"
AG_PORT="${AGENT_PORT:-18080}"
export WORKSPACE_API_URL="http://127.0.0.1:$WP_PORT"

cleanup() {
  [ -n "${AGENT_PID:-}" ] && kill "$AGENT_PID" 2>/dev/null || true
  [ -n "${WP_PID:-}" ] && kill "$WP_PID" 2>/dev/null || true
  [ -n "${VAULT_PID:-}" ] && kill "$VAULT_PID" 2>/dev/null || true
}
trap cleanup INT TERM EXIT

"$BASE/bin/workspace-server" server --host 127.0.0.1 --port "$WP_PORT" --docs-dir "$WORKSPACE_DOCS_DIR" >>"$BASE/logs/workspace.log" 2>&1 &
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

# Vault (MCP servers, apps, project secrets) runs beside the agent, as on a Mac.
# The agent still starts if Vault can't; vault.log says why.
VAULT_PORT="${VAULT_PORT:-18082}"
if [ -x "$BASE/bin/agentworks-vault" ]; then
  VAULT_DIR="$BASE/state/vault"
  mkdir -p "$VAULT_DIR"
  chmod 700 "$VAULT_DIR"
  VAULT_TOKEN_FILE="$VAULT_DIR/service-token"
  if [ ! -s "$VAULT_TOKEN_FILE" ]; then
    (umask 077; od -An -tx1 -N32 /dev/urandom | tr -d ' \n' > "$VAULT_TOKEN_FILE")
  fi
  chmod 600 "$VAULT_TOKEN_FILE"
  mkdir -p "$WORKSPACE_DOCS_DIR/_users/default/Chats/CapLayer"
  env GATEWAY_PORT="$VAULT_PORT" GATEWAY_BIND=127.0.0.1 GATEWAY_PUBLIC_URL="http://127.0.0.1:$VAULT_PORT" \
    GATEWAY_AUTH_MODE=platform GATEWAY_PRODUCT_URL="http://127.0.0.1:$AG_PORT" GATEWAY_STATE_DIR="$VAULT_DIR" \
    GATEWAY_HUMAN_TOKEN_FILE="$VAULT_TOKEN_FILE" GATEWAY_WORKSPACE_DIR="$WORKSPACE_DOCS_DIR/_users/default/Chats/CapLayer" \
    VAULT_AUDIT_PROVIDER=sqlite GATEWAY_ALLOW_LOCAL_COMMANDS=1 \
    "$BASE/bin/agentworks-vault" >>"$BASE/logs/vault.log" 2>&1 &
  VAULT_PID=$!
  VAULT_READY=0
  i=0
  while [ "$i" -lt 300 ]; do
    [ -d "/proc/$VAULT_PID" ] || break
    if command -v curl >/dev/null 2>&1 && curl -fsS "http://127.0.0.1:$VAULT_PORT/healthz" >/dev/null 2>&1; then
      VAULT_READY=1
      break
    fi
    sleep 0.1
    i=$((i + 1))
  done
  if [ "$VAULT_READY" = 1 ]; then
    export AGENTWORKS_LOCAL_SERVER_PRODUCTS=1
    export AGENTWORKS_ENABLED_PRODUCT_SURFACES=agentworks,work,mcp-gateway
    export CAPLAYER_SERVICE_URL="http://127.0.0.1:$VAULT_PORT"
    export CAPLAYER_SERVICE_TOKEN_FILE="$VAULT_TOKEN_FILE"
    echo "[VAULT] event=ready port=$VAULT_PORT" >>"$BASE/logs/vault.log"
  else
    echo "[VAULT] event=start_failed reason=not_healthy port=$VAULT_PORT" >>"$BASE/logs/vault.log"
  fi
fi

"$BASE/bin/agent-server" server --host 127.0.0.1 --port "$AG_PORT" --listen-unix "$AGENTWORKS_LISTEN_UNIX" >>"$BASE/logs/agent.log" 2>&1 &
AGENT_PID=$!
wait "$AGENT_PID"
EOF
chmod 755 "$BASE/bin/start.sh"

# Ubuntu 24.04+ blocks user namespaces for unprivileged programs (kernel.apparmor_restrict_unprivileged_userns=1).
# The terminal and command sandbox needs them, like on servers (provision-slots.sh): allow them for AgentWorks' own
# launcher and workspace server only, when sudo works without a password. Otherwise the sandbox refusal says what to do.
if [ "$(cat /proc/sys/kernel/apparmor_restrict_unprivileged_userns 2>/dev/null || echo 0)" = "1" ]; then
  USERNS_PROFILE="/etc/apparmor.d/agentworks-ssh-userns-$(id -un)"
  USERNS_BODY="abi <abi/4.0>,

# AgentWorks for $(id -un): its sandbox launcher and workspace server need user namespaces for the
# terminal and command sandbox. Path-scoped; every other program keeps the restriction.
$BASE/bin/video-studio-landlock-runner flags=(unconfined) {
  userns,
}

$BASE/bin/workspace-server flags=(unconfined) {
  userns,
}"
  if [ -r "$USERNS_PROFILE" ] \
    && grep -Fq "$BASE/bin/video-studio-landlock-runner" "$USERNS_PROFILE" 2>/dev/null \
    && grep -Fq "$BASE/bin/workspace-server" "$USERNS_PROFILE" 2>/dev/null \
    && grep -Fq "userns," "$USERNS_PROFILE" 2>/dev/null; then
    echo "SANDBOX_USERNS=present"
  elif sudo -n true >/dev/null 2>&1 && sudo -n sh -c 'command -v apparmor_parser' >/dev/null 2>&1; then
    printf '%s\n' "$USERNS_BODY" | sudo -n tee "$USERNS_PROFILE" >/dev/null && sudo -n apparmor_parser -r "$USERNS_PROFILE" \
      && { echo "SANDBOX_USERNS=installed"; RESTART=1; } \
      || echo "SANDBOX_USERNS=failed"
  else
    echo "SANDBOX_USERNS=no_passwordless_sudo"
  fi
else
  echo "SANDBOX_USERNS=not_restricted"
fi

SOCK="$BASE/run/agent.sock"
UNIT="agentworks-remote.service"
ME="$(id -un)"
HAS_SYSTEMD=0
if command -v systemctl >/dev/null 2>&1 && systemctl --user show-environment >/dev/null 2>&1; then
  HAS_SYSTEMD=1
fi
# systemd --user only keeps running with nobody logged in, and comes back after a reboot, when linger is on.
# A normal user may turn it on for themselves where the machine allows it.
LINGER=0
if [ "$HAS_SYSTEMD" = "1" ] && command -v loginctl >/dev/null 2>&1; then
  [ -e "/var/lib/systemd/linger/$ME" ] || loginctl enable-linger "$ME" >/dev/null 2>&1 || true
  [ -e "/var/lib/systemd/linger/$ME" ] && LINGER=1
fi

RUNNING_MGR=""
if [ -S "$SOCK" ]; then
  if [ "$HAS_SYSTEMD" = "1" ] && systemctl --user is-active "$UNIT" >/dev/null 2>&1; then
    RUNNING_MGR="systemd"
  elif command -v tmux >/dev/null 2>&1 && tmux has-session -t agentworks-remote 2>/dev/null; then
    RUNNING_MGR="tmux"
  fi
fi

if [ "$HAS_SYSTEMD" = "1" ] && [ "$LINGER" = "1" ]; then
  WANT_MGR="systemd"
elif command -v tmux >/dev/null 2>&1; then
  WANT_MGR="tmux"
elif [ "$HAS_SYSTEMD" = "1" ]; then
  echo "AgentWorks would stop when you log out: linger is off for $ME and tmux is not installed. Install tmux, or ask an admin to run: loginctl enable-linger $ME" >&2
  exit 1
else
  echo "systemd --user or tmux is required to keep AgentWorks running in the background" >&2
  exit 1
fi

if [ "$RESTART" = "1" ] || [ "$RUNNING_MGR" != "$WANT_MGR" ]; then
  # Stop whatever runs now (a new version, or a different service manager), then start fresh.
  if [ "$HAS_SYSTEMD" = "1" ]; then
    systemctl --user stop "$UNIT" >/dev/null 2>&1 || true
    if [ "$WANT_MGR" != "systemd" ]; then
      systemctl --user disable "$UNIT" >/dev/null 2>&1 || true
    fi
  fi
  if command -v tmux >/dev/null 2>&1; then
    tmux kill-session -t agentworks-remote 2>/dev/null || true
  fi
  i=0
  while [ -S "$SOCK" ] && [ "$i" -lt 50 ]; do
    sleep 0.1
    i=$((i + 1))
  done
  rm -f "$SOCK"
  if [ "$WANT_MGR" = "systemd" ]; then
    mkdir -p "$HOME/.config/systemd/user"
    cat > "$HOME/.config/systemd/user/$UNIT" <<EOF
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
    systemctl --user enable "$UNIT" >/dev/null
    systemctl --user start "$UNIT"
  else
    tmux new-session -d -s agentworks-remote "$BASE/bin/start.sh"
  fi
fi
SERVICE_MGR="$WANT_MGR"
SURVIVES_REBOOT=0
[ "$SERVICE_MGR" = "systemd" ] && SURVIVES_REBOOT=1

# Claude Code and Codex on this machine (#8192): put the bundled agentworks CLI on the person's PATH and set up its
# hooks in the background, so chats started here (Claude Desktop, claude.ai or a terminal) join the Team with no step.
# Never fails the connect; the outcome per app goes to logs/agent-plugins.log.
agent_plugins() {
  CLI="$BASE/bin/agentworks"
  [ -x "$CLI" ] || { echo "no_cli"; return; }
  mkdir -p "$HOME/.local/bin"
  LINK="$HOME/.local/bin/agentworks"
  if [ -e "$LINK" ] && [ "$(readlink "$LINK" 2>/dev/null)" != "$CLI" ]; then
    echo "own_cli"; return  # the person's own agentworks stays theirs
  fi
  ln -sfn "$CLI" "$LINK"
  LOGIN_PATH=""
  command -v bash >/dev/null 2>&1 && LOGIN_PATH="$(bash -lc 'printf %s "$PATH"' </dev/null 2>/dev/null | tail -n 1)"
  SETUP_PATH="$HOME/.local/bin:$HOME/.npm-global/bin:$HOME/.claude/local:/usr/local/bin:${LOGIN_PATH:-/usr/bin:/bin}"
  LOG="$BASE/logs/agent-plugins.log"
  # Detached from this ssh session: no stdin (the script itself arrives on stdin) and no hangup when ssh closes.
  ( trap '' HUP; cd "$HOME" && PATH="$SETUP_PATH" "$CLI" setup desktop </dev/null 2>>"$LOG" \
      | grep -o '"provider":"[a-z]*","outcome":"[a-z_]*"' \
      | sed 's/"provider":"\([a-z]*\)","outcome":"\([a-z_]*\)"/[SSH_MACHINE] event=agent_plugins provider=\1 outcome=\2/' \
      | while read -r line; do echo "$(date -u +%Y-%m-%dT%H:%M:%SZ) $line"; done >>"$LOG" ) </dev/null >/dev/null 2>&1 &
  echo "started"
}

# A first start on a busy machine can take well over 15 seconds before the socket opens.
i=0
while [ "$i" -lt 600 ]; do
  if [ -S "$SOCK" ]; then
    printf 'SERVICE_MGR=%s\nREMOTE_SOCK=%s\nSURVIVES_REBOOT=%s\nSOCK_WAIT_DS=%s\n' "$SERVICE_MGR" "$SOCK" "$SURVIVES_REBOOT" "$i"
    printf 'AGENT_PLUGINS=%s\n' "$(agent_plugins 2>/dev/null || echo failed)"
    exit 0
  fi
  sleep 0.1
  i=$((i + 1))
done

echo "AgentWorks did not start within 60 seconds. Check ~/.local/share/agentworks/logs/agent.log on the machine." >&2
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
	var hasGit, hasTmux, hasCurl, hasClaude, hasCodex, hasCursor, hasSystemdUser bool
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
			hasGit = v == "1"
		case "BIN_tmux":
			hasTmux = v == "1"
		case "BIN_curl":
			hasCurl = v == "1"
		case "BIN_claude":
			hasClaude = v == "1"
		case "BIN_codex":
			hasCodex = v == "1"
		case "BIN_cursor-agent":
			hasCursor = v == "1"
		case "SYSTEMD_USER":
			hasSystemdUser = v == "1"
		case "SOCK":
			res.SocketExists = v == "1"
		case "INSTALLED":
			res.Installed = v == "1"
		case "VERSION":
			res.InstalledVersion = v
		case "EXISTING_USER":
			u, h, hasColon := strings.Cut(v, ":")
			if hasColon && validateLinuxUsername(u) == nil {
				res.ExistingUsers = append(res.ExistingUsers, sshExistingUser{Username: u, Home: h})
			}
		}
	}
	if hasSystemdUser {
		res.ServiceMgr = "systemd"
	} else if hasTmux {
		res.ServiceMgr = "tmux"
	}
	if hasClaude {
		res.DetectedCLIs = append(res.DetectedCLIs, "Claude Code")
	}
	if hasCodex {
		res.DetectedCLIs = append(res.DetectedCLIs, "Codex")
	}
	if hasCursor {
		res.DetectedCLIs = append(res.DetectedCLIs, "Cursor")
	}
	if !hasGit {
		res.MissingDeps = append(res.MissingDeps, "git")
	}
	if !hasTmux {
		res.MissingDeps = append(res.MissingDeps, "tmux")
	}
	if !hasCurl {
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

func runSSHCommand(ctx context.Context, ep sshEndpoint, stdin io.Reader, remoteArgs ...string) (string, string, error) {
	sshBin := sshBinaryPath()
	if sshBin == "" {
		return "", "", errors.New("OpenSSH (/usr/bin/ssh) is not installed on this computer")
	}
	args := []string{
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=10",
		"-o", "StrictHostKeyChecking=yes",
	}
	effectiveOverride := ""
	if ep.User != "" && !sshTargetHasUser(ep.Target) {
		effectiveOverride = ep.User
	}
	if ep.NoControl {
		args = append(args, "-o", "ControlPath=none")
	} else {
		ctrl := sshControlSocketPath(ep.Target, ep.Port, effectiveOverride)
		if _, statErr := os.Stat(ctrl); statErr == nil {
			args = append(args, "-o", "ControlPath="+ctrl, "-o", "ControlMaster=auto")
		}
	}
	if ep.Port > 0 {
		args = append(args, "-p", strconv.Itoa(ep.Port))
	}
	if effectiveOverride != "" {
		args = append(args, "-l", effectiveOverride)
	}
	args = append(args, sshIdentityArgs(ep.IdentityFile)...)
	args = append(args, "--", strings.TrimSpace(ep.Target), sshRemoteCommand(remoteArgs))

	cmd := exec.CommandContext(ctx, sshBin, args...)
	cmd.Stdin = stdin
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &limitedBuffer{buf: &stdout, max: 256 * 1024}
	cmd.Stderr = &limitedBuffer{buf: &stderr, max: 64 * 1024}
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

// sshRemoteCommand quotes each argument for the remote shell. ssh joins its remote arguments with spaces and the
// remote shell splits them again, so an unquoted empty argument vanishes and a script passed to sh -c is cut apart.
func sshRemoteCommand(args []string) string {
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
	}
	return strings.Join(quoted, " ")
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

func probeSSHHost(ctx context.Context, ep sshEndpoint) sshProbeResult {
	stdout, stderr, err := runSSHCommand(ctx, ep, strings.NewReader(sshProbeScript), "sh", "-s")
	if err != nil {
		res := classifySSHProbeError(stderr, err)
		if res.Status == "unreachable" {
			// Name what was tried, so a wrong address or port is obvious (owner, 8 Dec: a test with the wrong
			// address showed only "Timed out connecting to the SSH machine.").
			res.Error = sshUnreachableMessage(ep, res.Error)
		}
		if res.AuthReason == "host_key" {
			// A machine this Mac has not seen: show its fingerprint so the person can trust it with one click.
			res.HostKeys = sshScanHostKeys(ctx, ep)
		}
		log.Printf("[SSH_BOOTSTRAP] event=probe_failed target=%s key_source=%s status=%s reason=%q host_keys=%d", ep.Target, ep.keySource(), res.Status, res.AuthReason, len(res.HostKeys))
		return res
	}
	res := parseSSHProbeOutput(stdout)
	res.SuggestedName = sanitizeSSHDisplayName(res.Hostname, ep.Target)
	log.Printf("[SSH_BOOTSTRAP] event=probe_complete target=%s key_source=%s status=%s os=%s arch=%s uid=%d installed=%t installed_version=%q sock=%t service=%s",
		ep.Target, ep.keySource(), res.Status, res.OS, res.GoArch, res.UID, res.Installed, res.InstalledVersion, res.SocketExists, res.ServiceMgr)
	return res
}

func (api *StreamingAPI) handleSSHProbe(w http.ResponseWriter, r *http.Request) {
	if !desktopConnectionGate(w, r) {
		return
	}
	var req struct {
		Target       string `json:"target"`
		Port         int    `json:"port,omitempty"`
		LinuxUser    string `json:"linux_user,omitempty"`
		IdentityFile string `json:"identity_file,omitempty"`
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
	identity, keyErr := resolveSSHIdentityFile(req.IdentityFile)
	if errors.Is(keyErr, errSSHKeyTooOpen) {
		log.Printf("[SSH_BOOTSTRAP] event=probe_refused target=%s key_source=file reason=key_too_open", strings.TrimSpace(req.Target))
		desktopJSON(w, sshProbeResult{Status: "key_permissions", Error: keyErr.Error()})
		return
	} else if keyErr != nil {
		log.Printf("[SSH_BOOTSTRAP] event=probe_refused target=%s key_source=file reason=key_unusable", strings.TrimSpace(req.Target))
		http.Error(w, fmt.Sprintf(`{"error":%q}`, keyErr.Error()), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	res := probeSSHHost(ctx, sshEndpoint{Target: strings.TrimSpace(req.Target), Port: req.Port, User: strings.TrimSpace(req.LinuxUser), IdentityFile: identity})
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
	// prompt is what ssh is waiting for ("host_key", "passphrase", "password", "code"); a password sign-in can't
	// reconnect on its own, so with keepSignedIn a key for this machine is added once it succeeds (#6304).
	prompt       string
	sawPassword  bool
	keepSignedIn bool
	identityFile string
	addingKey    bool
	addedKey     string
	keyErr       string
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
	var req struct {
		Target       string `json:"target"`
		Port         int    `json:"port,omitempty"`
		IdentityFile string `json:"identity_file,omitempty"`
		KeepSignedIn *bool  `json:"keep_signed_in,omitempty"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, `{"error":"Enter an SSH host."}`, http.StatusBadRequest)
		return
	}
	identity, keyErr := resolveSSHIdentityFile(req.IdentityFile)
	if keyErr != nil {
		http.Error(w, fmt.Sprintf(`{"error":%q}`, keyErr.Error()), http.StatusBadRequest)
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

	ctrl := sshControlSocketPath(target, req.Port, "")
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
	if identity != "" {
		// A passphrase typed here is kept in the Mac's keychain, so the always-on connection can use the key later.
		args = append(args, sshIdentityArgs(identity)...)
		args = append(args, "-o", "AddKeysToAgent=yes")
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

		keepSignedIn: req.KeepSignedIn == nil || *req.KeepSignedIn,
		identityFile: identity,
	}

	sshAuthSessions.Lock()
	pruneSSHAuthSessionsLocked()
	sshAuthSessions.m[sess.id] = sess
	sshAuthSessions.Unlock()

	log.Printf("[SSH_BOOTSTRAP] event=auth_pty_started session=%s target=%s key_source=%s keep_signed_in=%t", sess.id, target, (sshEndpoint{IdentityFile: identity}).keySource(), sess.keepSignedIn)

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
				if prompt := sshAuthPrompt(sess.output.String()); prompt != "" && prompt != sess.prompt {
					sess.prompt = prompt
					sess.sawPassword = sess.sawPassword || prompt == "password"
				}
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
		addKey := waitErr == nil && sess.sawPassword && sess.keepSignedIn
		sess.addingKey = addKey
		sess.mu.Unlock()
		addedKey, keyErr := "", ""
		if addKey {
			// Over the sign-in that just succeeded (its shared connection stays open for 10 minutes).
			keyCtx, keyCancel := context.WithTimeout(context.Background(), 60*time.Second)
			path, err := addSSHKeyForMachine(keyCtx, sshEndpoint{Target: target, Port: req.Port})
			keyCancel()
			if err != nil {
				keyErr = err.Error()
			} else {
				addedKey = path
			}
			log.Printf("[SSH_BOOTSTRAP] event=key_added session=%s target=%s ok=%t key=%q reason=%q", sess.id, target, err == nil, filepath.Base(path), keyErr)
		}
		sess.mu.Lock()
		sess.updated = time.Now()
		sess.addingKey = false
		sess.addedKey, sess.keyErr = addedKey, keyErr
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
		status, prompt := sess.status, sess.prompt
		sess.mu.Unlock()
		log.Printf("[SSH_BOOTSTRAP] event=auth_pty_finished session=%s target=%s status=%s last_prompt=%s password=%t key_added=%t", sess.id, target, status, prompt, addKey, addedKey != "")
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
		"id":             sess.id,
		"status":         sess.status,
		"output":         sess.output.String(),
		"exit_code":      sess.exitCode,
		"error":          sess.errMsg,
		"prompt":         sess.prompt,
		"keep_signed_in": sess.keepSignedIn,
		"adding_key":     sess.addingKey,
		"identity_file":  firstNonEmptyTrimmed(sess.addedKey, sess.identityFile),
		"key_added":      sess.addedKey != "",
		"key_error":      sess.keyErr,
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
		// KeepSignedIn: the "Stay connected without the password" box, sent with each answer.
		KeepSignedIn *bool `json:"keep_signed_in,omitempty"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, `{"error":"Invalid input."}`, http.StatusBadRequest)
		return
	}
	// Never log req.Input — it may be an SSH password, passphrase, or 2FA code.
	sess.mu.Lock()
	running := sess.status == "running"
	ptmx := sess.ptmx
	if req.KeepSignedIn != nil {
		sess.keepSignedIn = *req.KeepSignedIn
	}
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
	// IdentityFile: the key file for this machine (chosen, or made after a password sign-in), saved on the connection.
	IdentityFile string `json:"identity_file,omitempty"`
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

func (api *StreamingAPI) handleSSHBootstrapStart(w http.ResponseWriter, r *http.Request) {
	if !desktopConnectionGate(w, r) {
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
	identity, keyErr := resolveSSHIdentityFile(req.IdentityFile)
	if keyErr != nil {
		http.Error(w, fmt.Sprintf(`{"error":%q}`, keyErr.Error()), http.StatusBadRequest)
		return
	}
	req.IdentityFile = identity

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

// linuxRemoteBundle is the one Linux bundle this Mac installs on an SSH machine: the GitHub release pinned to this
// Mac app's version, or a local bundle a developer explicitly pointed AGENTWORKS_LINUX_REMOTE_BUNDLE_DIR at.
type linuxRemoteBundle struct {
	Version  string // recorded on the machine; a different recorded version triggers upgrade
	TarName  string
	TarURL   string
	SumsURL  string
	LocalTar string
}

func (b linuxRemoteBundle) source() string {
	if b.LocalTar != "" {
		return "local"
	}
	return "release"
}

// Release versions the Mac app carries: 1.25.177 (tag v1.25.177) and 1.25.175-nightly.202612070202 (tag nightly-…).
var linuxRemoteAppVersionRE = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(-nightly\.[0-9]+)?$`)

func linuxRemoteBundleFor(goArch string) (linuxRemoteBundle, error) {
	tarName := fmt.Sprintf("agentworks-linux-remote-%s.tar.gz", goArch)
	if local := localRemoteBundleArchive(goArch); local != "" {
		f, err := os.Open(local)
		if err != nil {
			return linuxRemoteBundle{}, fmt.Errorf("could not read the local Linux bundle: %w", err)
		}
		defer f.Close()
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			return linuxRemoteBundle{}, fmt.Errorf("could not read the local Linux bundle: %w", err)
		}
		return linuxRemoteBundle{Version: "local-" + hex.EncodeToString(h.Sum(nil))[:12], TarName: tarName, LocalTar: local}, nil
	}
	return linuxRemoteReleaseBundle(strings.TrimSpace(os.Getenv("AGENTWORKS_APP_VERSION")), tarName)
}

// linuxRemoteReleaseBundle pins the SSH machine to this Mac app's exact release tag so upgrades trigger on app
// update and machines always record and log a real release version (never "latest").
func linuxRemoteReleaseBundle(appVersion, tarName string) (linuxRemoteBundle, error) {
	v := strings.TrimPrefix(strings.TrimSpace(appVersion), "v")
	if !linuxRemoteAppVersionRE.MatchString(v) {
		return linuxRemoteBundle{}, fmt.Errorf("This AgentWorks build has no release version, so it can't pick the matching Linux bundle. Use the AgentWorks Mac app, or set AGENTWORKS_LINUX_REMOTE_BUNDLE_DIR to a folder with %s.", tarName)
	}
	tag := "v" + v
	if strings.Contains(v, "-nightly.") {
		tag = "nightly-" + v
	}
	base := linuxRemoteReleasesURL + "/download/" + tag
	return linuxRemoteBundle{Version: v, TarName: tarName, TarURL: base + "/" + tarName, SumsURL: base + "/SHA256SUMS"}, nil
}

// linuxRemoteSetupBundle is the bundle for adding a machine. An app run from source has no release version to match:
// it keeps what the machine already runs, and a machine with nothing installed gets the latest release.
func linuxRemoteSetupBundle(ctx context.Context, probe sshProbeResult) (linuxRemoteBundle, error) {
	if hasConfiguredLinuxRemoteBundle() {
		return linuxRemoteBundleFor(probe.GoArch)
	}
	tarName := fmt.Sprintf("agentworks-linux-remote-%s.tar.gz", probe.GoArch)
	if probe.Installed && probe.InstalledVersion != "" {
		return linuxRemoteBundle{Version: probe.InstalledVersion, TarName: tarName}, nil
	}
	// GitHub answers releases/latest with a redirect to the release's tag, so the machine still records a real version.
	latestErr := errors.New("Could not find the latest AgentWorks release. Check this computer's internet connection, then try again.")
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, linuxRemoteReleasesURL+"/latest", nil)
	if err != nil {
		return linuxRemoteBundle{}, latestErr
	}
	client := &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return linuxRemoteBundle{}, latestErr
	}
	resp.Body.Close()
	bundle, err := linuxRemoteReleaseBundle(path.Base(resp.Header.Get("Location")), tarName)
	if err != nil {
		return linuxRemoteBundle{}, latestErr
	}
	return bundle, nil
}

// hasConfiguredLinuxRemoteBundle reports whether this process has either a local bundle override or a valid pinned
// Mac app release version, so unversioned source runs skip redundant SSH upgrade probes.
func hasConfiguredLinuxRemoteBundle() bool {
	if strings.TrimSpace(os.Getenv("AGENTWORKS_LINUX_REMOTE_BUNDLE_DIR")) != "" {
		return true
	}
	v := strings.TrimPrefix(strings.TrimSpace(os.Getenv("AGENTWORKS_APP_VERSION")), "v")
	return linuxRemoteAppVersionRE.MatchString(v)
}

// sshInstallAction says what to do with the bundle on the machine: "install" (none there yet), "upgrade" (another
// version, including legacy "latest" or empty VERSION), or "keep".
func sshInstallAction(installed bool, installedVersion, want string) string {
	switch {
	case !installed:
		return "install"
	case strings.TrimSpace(installedVersion) != want:
		return "upgrade"
	default:
		return "keep"
	}
}

// installLinuxRemoteBundle installs b on the machine and records its version there.
func installLinuxRemoteBundle(ctx context.Context, ep sshEndpoint, b linuxRemoteBundle) error {
	var stderr string
	var err error
	if b.LocalTar != "" {
		f, openErr := os.Open(b.LocalTar)
		if openErr != nil {
			return fmt.Errorf("could not read the local Linux bundle: %w", openErr)
		}
		defer f.Close()
		// The archive comes on stdin, so the script goes as sh -c's argument.
		_, stderr, err = runSSHCommand(ctx, ep, f, "sh", "-c", sshNormalInstallScript, "sh", "stdin", "", "", b.TarName, b.Version)
	} else {
		_, stderr, err = runSSHCommand(ctx, ep, strings.NewReader(sshNormalInstallScript), "sh", "-s", "--", "url", b.TarURL, b.SumsURL, b.TarName, b.Version)
	}
	if err != nil {
		return errors.New(summarizeSSHStderr(stderr, err))
	}
	return nil
}

type linuxRemoteService struct {
	Manager        string // "systemd" or "tmux"
	Sock           string
	SurvivesReboot bool
	SockWaitMs     int    // how long the machine took to open its socket after the service started
	SandboxUserns  string // "present" | "installed" | "not_restricted" | "no_passwordless_sudo" | "failed"
	AgentPlugins   string // Claude Code / Codex hook setup on the machine: "started" | "no_cli" | "own_cli" | "failed"
}

// startLinuxRemoteService writes the machine's env and start script and makes sure the service runs; restart starts
// it again on a newly installed bundle.
func startLinuxRemoteService(ctx context.Context, ep sshEndpoint, restart bool) (linuxRemoteService, error) {
	flag := "0"
	if restart {
		flag = "1"
	}
	stdout, stderr, err := runSSHCommand(ctx, ep, strings.NewReader(sshNormalConfigureAndStartScript), "sh", "-s", "--", flag)
	if err != nil {
		return linuxRemoteService{}, errors.New(summarizeSSHStderr(stderr, err))
	}
	svc := linuxRemoteService{Manager: "tmux"}
	for _, line := range strings.Split(stdout, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok || v == "" {
			continue
		}
		switch k {
		case "SERVICE_MGR":
			svc.Manager = v
		case "REMOTE_SOCK":
			svc.Sock = v
		case "SURVIVES_REBOOT":
			svc.SurvivesReboot = v == "1"
		case "AGENT_PLUGINS":
			// started / no_cli (an older bundle) / own_cli (the person's own agentworks is on PATH) / failed (#8192).
			svc.AgentPlugins = v
		case "SANDBOX_USERNS":
			// present / installed / not_restricted / failed / no_passwordless_sudo: whether terminals can use the sandbox on this machine.
			svc.SandboxUserns = v
			log.Printf("[SSH_SANDBOX] event=userns_profile status=%s", v)
		case "SOCK_WAIT_DS":
			if ds, err := strconv.Atoi(v); err == nil {
				svc.SockWaitMs = ds * 100
			}
		}
	}
	return svc, nil
}

// sshVersionChecked holds, per connection, the bundle version already checked or installed by this Mac app run, so
// the tunnel does not check again right after a setup.
var sshVersionChecked sync.Map

// upgradeSSHMachineIfOutdated brings a saved SSH machine to this Mac app's bundle before its tunnel opens, so
// updating the Mac app updates the machine too. A machine that can't be checked or updated keeps running its
// current version; the reason is logged.
func upgradeSSHMachineIfOutdated(ctx context.Context, owner, connID string, cfg desktopSSHConfig) {
	started := time.Now()
	if !hasConfiguredLinuxRemoteBundle() {
		sshVersionChecked.Store(connID, "no_matching_bundle")
		log.Printf("[SSH_UPGRADE] event=skipped connection=%s reason=no_matching_bundle ms=%d", connID, time.Since(started).Milliseconds())
		return
	}
	ep := cfg.endpoint()
	probe := probeSSHHost(ctx, ep)
	if probe.Status != "ready" || probe.IsRoot || !probe.Installed {
		log.Printf("[SSH_UPGRADE] event=skipped connection=%s reason=probe_%s installed=%t root=%t ms=%d", connID, firstNonEmptyTrimmed(probe.Status, "failed"), probe.Installed, probe.IsRoot, time.Since(started).Milliseconds())
		return
	}
	bundle, err := linuxRemoteBundleFor(probe.GoArch)
	if err != nil {
		log.Printf("[SSH_UPGRADE] event=skipped connection=%s installed_version=%q reason=no_matching_bundle ms=%d", connID, probe.InstalledVersion, time.Since(started).Milliseconds())
		return
	}
	action := sshInstallAction(true, probe.InstalledVersion, bundle.Version)
	log.Printf("[SSH_UPGRADE] event=version_check connection=%s installed_version=%q want_version=%q source=%s action=%s ms=%d", connID, probe.InstalledVersion, bundle.Version, bundle.source(), action, time.Since(started).Milliseconds())
	if action == "keep" {
		sshVersionChecked.Store(connID, bundle.Version)
		return
	}
	installStart := time.Now()
	if err := installLinuxRemoteBundle(ctx, ep, bundle); err != nil {
		log.Printf("[SSH_UPGRADE] event=failed connection=%s step=install want_version=%q ms=%d reason=%q", connID, bundle.Version, time.Since(started).Milliseconds(), err.Error())
		return
	}
	installMs := time.Since(installStart).Milliseconds()
	serviceStart := time.Now()
	svc, err := startLinuxRemoteService(ctx, ep, true)
	if err != nil {
		log.Printf("[SSH_UPGRADE] event=failed connection=%s step=service want_version=%q ms=%d reason=%q", connID, bundle.Version, time.Since(started).Milliseconds(), err.Error())
		return
	}
	serviceMs := time.Since(serviceStart).Milliseconds()
	if sb := sshSandboxStatusFor(svc.SandboxUserns, cfg.RemoteUser, cfg.RemoteHome); sb != nil {
		if _, _, saveErr := saveSSHSandboxStatus(owner, connID, sb); saveErr == nil {
			logSSHSandboxState(connID, sb)
		}
	}
	sshVersionChecked.Store(connID, bundle.Version)
	log.Printf("[SSH_UPGRADE] event=upgraded connection=%s from=%q to=%q service=%s survives_reboot=%t ms=%d install_ms=%d service_ms=%d", connID, probe.InstalledVersion, bundle.Version, svc.Manager, svc.SurvivesReboot, time.Since(started).Milliseconds(), installMs, serviceMs)
	logSSHAgentPlugins(connID, "upgrade", svc.AgentPlugins)
}

// logSSHAgentPlugins says whether Claude Code / Codex hook setup started on the machine (#8192). The per-app outcome
// (installed / not_installed / failed) is in the machine's logs/agent-plugins.log, since setup runs in the background.
func logSSHAgentPlugins(id, step, outcome string) {
	reason := ""
	switch outcome {
	case "started":
	case "":
		outcome, reason = "skipped", "no_report"
	case "no_cli":
		outcome, reason = "skipped", "bundle_without_cli"
	case "own_cli":
		outcome, reason = "skipped", "own_agentworks_on_path"
	default:
		outcome, reason = "failed", outcome
	}
	log.Printf("[SSH_MACHINE] event=agent_plugins id=%s step=%s outcome=%s reason=%s", id, step, outcome, firstNonEmptyTrimmed(reason, "-"))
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
	jobStart := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	// 1. Probe target.
	probeStart := time.Now()
	ep := sshEndpoint{Target: req.Target, Port: req.Port, IdentityFile: req.IdentityFile}
	probe := probeSSHHost(ctx, ep)
	probeMs := time.Since(probeStart).Milliseconds()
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
		_, stderr, err := runSSHCommand(ctx, ep, strings.NewReader(sshRootBootstrapScript), "sh", "-s", "--", targetUser, mode, installDeps)
		if err != nil {
			msg := summarizeSSHStderr(stderr, err)
			log.Printf("[SSH_BOOTSTRAP] event=root_handoff_failed job=%s target=%s linux_user=%s reason=%q", job.ID, req.Target, targetUser, msg)
			job.fail("root_prepare", msg)
			return
		}

		finalTarget, overrideUser = targetForHandoffUser(req.Target, targetUser)
		handoffProbe := probeSSHHost(ctx, sshEndpoint{Target: finalTarget, Port: req.Port, User: overrideUser, IdentityFile: req.IdentityFile})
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

	// 3. Path A: install the pinned Linux bundle (or an explicit local test bundle).
	bundle, bundleErr := linuxRemoteSetupBundle(ctx, probe)
	if bundleErr != nil {
		log.Printf("[SSH_BOOTSTRAP] event=install_refused job=%s target=%s reason=bundle_error bundle_dir_set=%t err=%q", job.ID, finalTarget, strings.TrimSpace(os.Getenv("AGENTWORKS_LINUX_REMOTE_BUNDLE_DIR")) != "", bundleErr.Error())
		job.fail("install", bundleErr.Error())
		return
	}
	action := sshInstallAction(probe.Installed, probe.InstalledVersion, bundle.Version)
	log.Printf("[SSH_BOOTSTRAP] event=install_decision job=%s target=%s installed=%t installed_version=%q want_version=%q source=%s action=%s",
		job.ID, finalTarget, probe.Installed, probe.InstalledVersion, bundle.Version, bundle.source(), action)
	var installMs int64
	if action == "keep" {
		job.setStep("install", "skipped", "Up to date (AgentWorks "+bundle.Version+")")
	} else {
		job.setStep("install", "running", fmt.Sprintf("Installing AgentWorks %s for Linux %s", bundle.Version, probe.GoArch))
		installStart := time.Now()
		if err := installLinuxRemoteBundle(ctx, sshEndpoint{Target: finalTarget, Port: req.Port, User: overrideUser, IdentityFile: req.IdentityFile}, bundle); err != nil {
			log.Printf("[SSH_BOOTSTRAP] event=install_failed job=%s target=%s want_version=%q ms=%d reason=%q", job.ID, finalTarget, bundle.Version, time.Since(jobStart).Milliseconds(), err.Error())
			job.fail("install", err.Error())
			return
		}
		installMs = time.Since(installStart).Milliseconds()
		if action == "upgrade" {
			job.setStep("install", "done", fmt.Sprintf("Updated from %s to %s", firstNonEmptyTrimmed(probe.InstalledVersion, "an older version"), bundle.Version))
		} else {
			job.setStep("install", "done", "Installed AgentWorks "+bundle.Version)
		}
	}
	sshVersionChecked.Store(sshConnectionID(job.Owner, finalTarget, req.Port), bundle.Version)

	// 4. Configure env + start always-on service (systemd --user with linger, else tmux).
	job.setStep("service", "running", "Starting background service")
	serviceStart := time.Now()
	svc, err := startLinuxRemoteService(ctx, sshEndpoint{Target: finalTarget, Port: req.Port, User: overrideUser, IdentityFile: req.IdentityFile}, action != "keep")
	if err != nil {
		log.Printf("[SSH_BOOTSTRAP] event=service_start_failed job=%s target=%s ms=%d reason=%q", job.ID, finalTarget, time.Since(jobStart).Milliseconds(), err.Error())
		job.fail("service", err.Error())
		return
	}
	serviceMs := time.Since(serviceStart).Milliseconds()
	serviceMgr := svc.Manager
	remoteSock := svc.Sock
	if remoteSock == "" {
		remoteSock = strings.TrimRight(probe.Home, "/") + "/" + defaultRemoteSSHSockRel
	}
	log.Printf("[SSH_BOOTSTRAP] event=service_ready job=%s target=%s service=%s survives_reboot=%t restarted=%t sock_wait_ms=%d", job.ID, finalTarget, serviceMgr, svc.SurvivesReboot, action != "keep", svc.SockWaitMs)
	logSSHAgentPlugins(job.ID, "connect", svc.AgentPlugins)
	if svc.SurvivesReboot {
		job.setStep("service", "done", "Running via systemd (keeps running when this Mac sleeps and after the machine restarts)")
	} else {
		job.setStep("service", "done", "Running in tmux (keeps running when this Mac sleeps, but not after the machine restarts; reconnect here to start it again)")
	}

	// 5. Open supervised SSH tunnel, authenticate via private Unix socket, save desktopConnection.
	job.setStep("tunnel", "running", "Opening SSH tunnel & signing in")
	connID := sshConnectionID(job.Owner, finalTarget, req.Port)
	displayName := sanitizeSSHDisplayName(req.Name, probe.SuggestedName)
	if displayName == "" {
		displayName = sanitizeSSHDisplayName(finalTarget, finalTarget)
	}
	conn := desktopConnection{
		ID:      connID,
		Name:    displayName,
		Kind:    desktopConnectionKindSSH,
		Sandbox: sshSandboxStatusFor(svc.SandboxUserns, probe.User, probe.Home),
		SSH: &desktopSSHConfig{
			Target:     finalTarget,
			Port:       req.Port,
			RemoteUser: probe.User,
			RemoteHome: probe.Home,
			RemoteSock: remoteSock,
			RemoteArch: probe.GoArch,
			ServiceMgr: serviceMgr,

			IdentityFile: req.IdentityFile,
		},
	}

	// Restart tunnel fresh in case a previous failed entry existed for this ID.
	tunnelStart := time.Now()
	sshTunnels.Stop(connID)
	sshTunnels.EnsureStarted(job.Owner, conn)
	waitCtx, waitCancel := context.WithTimeout(ctx, 15*time.Second)
	localSock, waitErr := sshTunnels.WaitReady(waitCtx, connID)
	waitCancel()
	if waitErr != nil {
		sshTunnels.Stop(connID)
		log.Printf("[SSH_BOOTSTRAP] event=tunnel_failed job=%s connection=%s target=%s ms=%d err=%v", job.ID, connID, finalTarget, time.Since(jobStart).Milliseconds(), waitErr)
		job.fail("tunnel", waitErr.Error())
		return
	}

	token, userInfo, loginErr := loginOverSSHUnixSocket(ctx, localSock)
	if loginErr != nil {
		sshTunnels.Stop(connID)
		log.Printf("[SSH_BOOTSTRAP] event=tunnel_login_failed job=%s connection=%s target=%s ms=%d err=%v", job.ID, connID, finalTarget, time.Since(jobStart).Milliseconds(), loginErr)
		job.fail("tunnel", loginErr.Error())
		return
	}
	tunnelMs := time.Since(tunnelStart).Milliseconds()
	// Keep the session JWT in memory only (re-minted over the 0600 Mac Unix socket).
	sshTunnels.SetToken(connID, token)

	conn.Server = sshTunnelOrigin(connID)
	conn.Token = ""
	conn.User = userInfo

	desktopConnectionsMu.Lock()
	records, readErr := readDesktopConnections(job.Owner)
	if readErr == nil {
		next := make([]desktopConnection, 0, len(records)+1)
		for _, old := range records {
			if old.ID != conn.ID {
				next = append(next, old)
			} else if conn.AccentColor == "" {
				conn.AccentColor = old.AccentColor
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
	forgetDesktopInventory(job.Owner, conn.ID)
	clearDesktopProxyUnreachable(conn.ID)
	logSSHSandboxState(conn.ID, conn.Sandbox)
	log.Printf("[SSH_BOOTSTRAP] event=job_complete job=%s connection=%s target=%s user=%s service=%s key_source=%s ms=%d probe_ms=%d install_ms=%d service_ms=%d tunnel_ms=%d", job.ID, conn.ID, finalTarget, probe.User, serviceMgr, ep.keySource(), time.Since(jobStart).Milliseconds(), probeMs, installMs, serviceMs, tunnelMs)
	job.setStep("tunnel", "done", "Connected over private Unix socket")
	job.complete(conn)
}

// sshUnreachableMessage puts the address (and port, when one was given) in front of the reason.
func sshUnreachableMessage(ep sshEndpoint, reason string) string {
	where := strings.TrimSpace(ep.Target)
	if ep.Port > 0 {
		where = fmt.Sprintf("%s, port %d", where, ep.Port)
	}
	if where == "" {
		return reason
	}
	return fmt.Sprintf("Couldn't connect to %s. %s", where, reason)
}
