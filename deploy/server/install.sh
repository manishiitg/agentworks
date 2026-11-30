#!/usr/bin/env bash
# Install or update an AgentWorks server on one Linux machine (AWS, GCP, Hetzner or any VM).
#
#   curl -fsSL https://raw.githubusercontent.com/manishiitg/agentworks/main/deploy/server/install.sh | sudo bash
#   curl -fsSL .../install.sh | sudo DOMAIN=agents.example.com bash     # your own domain (point its DNS here first)
#
# Needs: root on a fresh Ubuntu 22.04+ or Debian 12+ x86_64 machine with systemd, ports 80 and 443 open,
# at least 2 vCPU, 4 GB RAM and 30 GB disk.
#
# What it does (safe to run again; a re-run updates to the newest build and keeps data and settings):
#   1. installs the system packages it needs, Caddy (automatic HTTPS) and Google Chrome (the agents' browser);
#   2. creates the unprivileged `agentworks` account in /srv/agentworks with its services (agent, workspace, gateway)
#      and writes /srv/agentworks/.env once, with fresh secrets and one admin account;
#   3. downloads the newest published server build (nothing is compiled here) and activates it with the same
#      activation script the managed servers run;
#   4. gives every person their own Linux account ("slot") for their agents' commands, so people cannot read each
#      other's private files.
#
# Settings (environment variables, all optional):
#   DOMAIN       the site name. Default: <public-ip>.sslip.io, a free name that points at this machine.
#   ADMIN_USER   the first admin's user name (default admin). The password is generated and shown at the end.
#   SLOT_COUNT   how many people the server can hold (default 20).
#   BUILD_TAG    a specific build to install (build-xxxxxxxx); default the newest.
set -euo pipefail

PRODUCT=agentworks
APP=/srv/$PRODUCT
DOCS=$APP/data/docs
AGENT_PORT=23000
WORKSPACE_PORT=23001
GATEWAY_PORT=23080
SLOT_COUNT="${SLOT_COUNT:-20}"
ADMIN_USER="${ADMIN_USER:-admin}"
BUILDS_REPO=manishiitg/agentworks-builds
NODE_VERSION=24.21.0
NODE_SHA256=fd8e59d5a511510f6a298afb548f18c7d2b1be404d8b4a27d94fbe49f56cb2d6
RUNTIME_PATH="$APP/tools/node/bin:$APP/tools/bin:$APP/home/.local/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
INSTALL_ENV=$APP/install.env   # what this script chose on the first run (domain), reused on updates

say() { printf '\n==> %s\n' "$*"; }
die() { printf 'error: %s\n' "$*" >&2; exit 1; }

# Commands run as the service account; it cannot enter the caller's folder (find and others fail there).
cd /

# --- 0. Checks -------------------------------------------------------------------------------------------------
[[ $EUID -eq 0 ]] || die "run as root (sudo bash)."
[[ "$(uname -sm)" == "Linux x86_64" ]] || die "this installer supports Linux x86_64 only for now."
[[ -d /run/systemd/system ]] || die "systemd is required (a full VM, not a plain container)."
command -v apt-get >/dev/null || die "an apt-based system (Ubuntu or Debian) is required."
[[ "$ADMIN_USER" =~ ^[a-z][a-z0-9._-]{1,31}$ ]] || die "ADMIN_USER must be lowercase letters, digits, dot, dash or underscore."
[[ "$SLOT_COUNT" =~ ^[0-9]+$ && "$SLOT_COUNT" -ge 2 && "$SLOT_COUNT" -le 200 ]] || die "SLOT_COUNT must be 2 to 200."

# --- 1. System packages ----------------------------------------------------------------------------------------
say "Installing system packages"
export DEBIAN_FRONTEND=noninteractive
apt-get update -qq
apt-get install -y -qq curl ca-certificates tar gzip xz-utils python3 python3-venv file openssl git tmux jq acl sudo logrotate sqlite3 \
  gnupg apparmor >/dev/null
if ! command -v caddy >/dev/null; then
  if ! apt-get install -y -qq caddy >/dev/null 2>&1; then
    # Older releases (Ubuntu 22.04) have no caddy package: use Caddy's own apt repository.
    curl -fsSL https://dl.cloudsmith.io/public/caddy/stable/gpg.key | gpg --dearmor --yes -o /usr/share/keyrings/caddy-stable-archive-keyring.gpg
    curl -fsSL https://dl.cloudsmith.io/public/caddy/stable/debian.deb.txt > /etc/apt/sources.list.d/caddy-stable.list
    apt-get update -qq
    apt-get install -y -qq caddy >/dev/null
  fi
fi
if [[ ! -x /opt/google/chrome/chrome ]]; then
  say "Installing Google Chrome (the agents' browser)"
  chrome_deb="$(mktemp -d)/chrome.deb"
  curl -fsSL -o "$chrome_deb" https://dl.google.com/linux/direct/google-chrome-stable_current_amd64.deb
  apt-get install -y -qq "$chrome_deb" >/dev/null
  rm -rf "$(dirname "$chrome_deb")"
fi

# --- 2. Site name ----------------------------------------------------------------------------------------------
saved_domain=""
[[ -f "$INSTALL_ENV" ]] && saved_domain="$(sed -n 's/^DOMAIN=//p' "$INSTALL_ENV")"
if [[ -z "${DOMAIN:-}" ]]; then
  DOMAIN="$saved_domain"
fi
if [[ -z "${DOMAIN:-}" ]]; then
  public_ip="$(curl -fsS --max-time 10 https://api.ipify.org || true)"
  [[ "$public_ip" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "could not find this machine's public IPv4 address; set DOMAIN=your.domain."
  DOMAIN="${public_ip//./-}.sslip.io"
fi
[[ "$DOMAIN" =~ ^[A-Za-z0-9.-]+$ ]] || die "DOMAIN must be a plain host name, like agents.example.com."
[[ -z "$saved_domain" || "$saved_domain" == "$DOMAIN" ]] || die "this server was installed for $saved_domain; changing the domain is not supported by this script yet."
PUBLIC_URL="https://$DOMAIN"
echo "Site: $PUBLIC_URL"

# --- 3. Service account, folders, .env and services ------------------------------------------------------------
say "Preparing the $PRODUCT account"
if ! id "$PRODUCT" >/dev/null 2>&1; then
  useradd --create-home --home-dir "$APP" --shell /bin/bash "$PRODUCT"
fi
[[ "$(getent passwd "$PRODUCT" | cut -d: -f6)" == "$APP" ]] || die "the $PRODUCT account exists with another home folder."
if id -nG "$PRODUCT" | tr ' ' '\n' | grep -Eq '^(sudo|docker|wheel|admin)$'; then die "the $PRODUCT account must not be an administrator."; fi
for directory in home home/Downloads home/.local home/.config tools tools/bin builds prebuilt releases logs state state/agent-tmp \
  data data/docs data/docs/Downloads .config .config/systemd .config/systemd/user; do
  [[ -d "$APP/$directory" ]] || install -d -o "$PRODUCT" -g "$PRODUCT" -m 700 "$APP/$directory"
done
printf 'DOMAIN=%s\n' "$DOMAIN" > "$INSTALL_ENV"
chmod 600 "$INSTALL_ENV"

first_install=0
if [[ ! -e "$APP/.env" ]]; then
  first_install=1
  admin_password="$(openssl rand -base64 24 | tr -dc 'A-Za-z0-9' | cut -c1-20)"
  umask 077
  {
    printf 'AUTH_SECRET=%s\n' "$(openssl rand -hex 32)"
    printf 'GOG_KEYRING_PASSWORD=%s\n' "$(openssl rand -hex 32)"
    printf 'AUTH_USERS=%s:%s\n' "$ADMIN_USER" "$admin_password"
    printf 'ADMIN_USERS=%s\n' "$ADMIN_USER"
    printf 'PUBLIC_URL=%s\n' "$PUBLIC_URL"
    cat <<ENV
AUTH_PROVIDERS=simple
MULTI_USER_MODE=true
GATEWAY_DISABLE_PASSWORD_GATE=true
GOG_KEYRING_BACKEND=file
HOME=$APP/home
PATH=$RUNTIME_PATH
WORKSPACE_DOCS_PATH=$DOCS
WORKSPACE_API_URL=http://127.0.0.1:$WORKSPACE_PORT
MCP_API_URL=http://127.0.0.1:$AGENT_PORT
AGENT_API_URL=http://127.0.0.1:$AGENT_PORT
STATIC_DIR=$APP/current/frontend
FRONTEND_DIR=$APP/current/frontend
GATEWAY_ADDR=127.0.0.1:$GATEWAY_PORT
ENV
  } > "$APP/.env"
  umask 022
  chown "$PRODUCT:$PRODUCT" "$APP/.env"
  printf 'user: %s\npassword: %s\n' "$ADMIN_USER" "$admin_password" > /root/agentworks-admin.txt
  chmod 600 /root/agentworks-admin.txt
fi
chmod 600 "$APP/.env"

# The product's deploy settings, read by the activation (the same format as deploy/rootless-linux/products/example).
CONFIG="$APP/config"
install -d -o root -g "$PRODUCT" -m 750 "$CONFIG"
cat > "$CONFIG/product.env" <<CONF
# Written by deploy/server/install.sh on every run; edit the installer's settings instead.
PRODUCT=$PRODUCT
DOMAIN="$DOMAIN"
AGENT_PORT=$AGENT_PORT
WORKSPACE_PORT=$WORKSPACE_PORT
VAULT_ENABLED=false
GATEWAY_ADDR="127.0.0.1:$GATEWAY_PORT"
AGENT_PRODUCTS="work"
AGENT_MAX_TURNS=100
PIN_NODE_VERSION="$NODE_VERSION"
EXPECTED_PUBLIC_URL="$PUBLIC_URL"
SLOTS_ENABLED=true
SLOT_COUNT=$SLOT_COUNT
EXTRA_ENV=(
  "MULTI_USER_MODE=true"
  "PUBLIC_URL=$PUBLIC_URL"
  "AGENTWORKS_ENABLED_PRODUCT_SURFACES=work,mcp-gateway,knowledgebase,agentworks,bullpen"
  "AGENTWORKS_PRODUCTS_AVAILABLE_TO_ALL=work,knowledgebase,mcp-gateway,bullpen"
  "AGENTWORKS_ADMIN_ONLY_PRODUCT_SURFACES="
  "AGENTWORKS_DEFAULT_PRODUCT_SURFACE=work"
  "AGENTWORKS_MCP_BUILDER_ENABLED=true"
  "AGENTWORKS_CREW_SHARED_ROOT=on"
  "AGENTWORKS_BROWSER_SESSION_PREFIX=$PRODUCT"
  "AGENTWORKS_BROWSER_STAGING_NAMESPACE=$PRODUCT"
  "SANDBOX_EXTRA_SYSTEM_PATHS=$APP/tools"
  "SUPPORTED_LLM_PROVIDERS=claude-code,codex-cli,cursor-cli,pi-cli,agy-cli"
  "AGENTWORKS_SLOTS=on"
  "AGENTWORKS_SLOT_PREFIX=slot"
  "AGENTWORKS_SLOTCTL=/usr/local/libexec/agentworks/slotctl"
  "AGENTWORKS_SLOTCTL_CONFIG=/usr/local/libexec/agentworks/slotctl.json"
  "AGENTWORKS_SLOTS_FILE=/etc/agentworks/slots.json"
  "GATEWAY_SSO_ONLY=false"
  "APP_NAME=AgentWorks"
)
AGENT_EXTRA_ENV=(
  "TMPDIR=$APP/state/agent-tmp"
  "TMUX_TMPDIR=/tmp"
)
CONF
cat > "$CONFIG/runtime-config.js" <<'JS'
window.__APP_RUNTIME_CONFIG__ = {
  apiBaseUrl: "",
  workspaceApiBaseUrl: "/api/wp",
  cdpEnabled: false,
  appName: "AgentWorks",
  enabledProductSurfaces: ["work", "mcp-gateway", "knowledgebase", "agentworks", "bullpen"],
  defaultProductSurface: "work"
};
JS
chmod 640 "$CONFIG/product.env" "$CONFIG/runtime-config.js"
chgrp "$PRODUCT" "$CONFIG/product.env" "$CONFIG/runtime-config.js"

# Start the account's user service manager before writing units, so it does not start them before the first release exists
# (the activation reloads and starts them).
loginctl enable-linger "$PRODUCT"
app_uid="$(id -u "$PRODUCT")"
for _ in $(seq 1 30); do [[ -S "/run/user/$app_uid/bus" ]] && break; sleep 1; done
[[ -S "/run/user/$app_uid/bus" ]] || die "the $PRODUCT account's user services did not start (loginctl enable-linger)."
unit_dir=$APP/.config/systemd/user
install -d -o "$PRODUCT" -g "$PRODUCT" -m 755 "$unit_dir/default.target.wants"
write_unit() { # name; content on stdin. Written once: later deploys manage drop-ins, not the unit itself.
  local file="$unit_dir/$1.service"
  if [[ ! -e "$file" ]]; then cat > "$file"; chown "$PRODUCT:$PRODUCT" "$file"; else cat >/dev/null; fi
  ln -sfn "../$1.service" "$unit_dir/default.target.wants/$1.service"
  chown -h "$PRODUCT:$PRODUCT" "$unit_dir/default.target.wants/$1.service"
}
write_unit "$PRODUCT-workspace" <<UNIT
[Unit]
Description=AgentWorks workspace
After=network-online.target
Wants=network-online.target
[Service]
EnvironmentFile=$APP/.env
Environment=HOME=$APP/home
Environment=AGENTWORKS_STATE_ROOT=$APP/state
WorkingDirectory=$APP/current
ExecStart=$APP/current/bin/$PRODUCT-workspace server --host 127.0.0.1 --port $WORKSPACE_PORT --docs-dir $DOCS
StandardOutput=append:$APP/logs/workspace.log
StandardError=append:$APP/logs/workspace.log
Restart=always
RestartSec=5
LimitNOFILE=65536
[Install]
WantedBy=default.target
UNIT
write_unit "$PRODUCT-agent" <<UNIT
[Unit]
Description=AgentWorks agent
After=network-online.target $PRODUCT-workspace.service
Wants=network-online.target
[Service]
EnvironmentFile=$APP/.env
Environment=HOME=$APP/home
Environment=MCP_BRIDGE_BINARY=$APP/current/bin/mcpbridge
Environment=AGENTWORKS_STATE_ROOT=$APP/state
WorkingDirectory=$APP/current
ExecStart=$APP/current/bin/$PRODUCT-agent server --host 127.0.0.1 --port $AGENT_PORT --log-level info --log-file $APP/logs/agent.log --mcp-config $APP/current/configs/mcp_servers_$PRODUCT.json --max-turns 100
StandardOutput=append:$APP/logs/agent.log
StandardError=append:$APP/logs/agent.log
Restart=always
RestartSec=5
LimitNOFILE=65536
[Install]
WantedBy=default.target
UNIT
write_unit "$PRODUCT-gateway" <<UNIT
[Unit]
Description=AgentWorks gateway
After=network-online.target $PRODUCT-agent.service $PRODUCT-workspace.service
Wants=network-online.target
[Service]
EnvironmentFile=$APP/.env
Environment=HOME=$APP/home
WorkingDirectory=$APP/current
ExecStart=$APP/current/bin/$PRODUCT-gateway
StandardOutput=append:$APP/logs/gateway.log
StandardError=append:$APP/logs/gateway.log
Restart=always
RestartSec=3
[Install]
WantedBy=default.target
UNIT

# Run a command as the service account, with its user services reachable.
as_app() {
  runuser -u "$PRODUCT" -- env -i HOME="$APP" USER="$PRODUCT" LOGNAME="$PRODUCT" PATH="$RUNTIME_PATH" LANG=C.UTF-8 \
    XDG_RUNTIME_DIR="/run/user/$app_uid" DBUS_SESSION_BUS_ADDRESS="unix:path=/run/user/$app_uid/bus" "$@"
}

# --- 4. Download the build -------------------------------------------------------------------------------------
say "Finding the newest server build"
builds_download="https://github.com/$BUILDS_REPO/releases/download"
if [[ -z "${BUILD_TAG:-}" ]]; then
  # The build host keeps this pointer at the newest x86_64 build (deploy/common/publish-build.sh).
  read -r BUILD_TAG BUILD_NAME MANIFEST_SHA < <(curl -fsSL "$builds_download/server-latest/latest.json" | python3 -c '
import json, sys
d = json.load(sys.stdin)
print(d["tag"], d["build"], d["manifest_sha256"])') || die "could not read the newest build from $builds_download/server-latest/latest.json"
else
  read -r BUILD_NAME MANIFEST_SHA < <(curl -fsSL "https://api.github.com/repos/$BUILDS_REPO/releases/tags/$BUILD_TAG" | python3 -c '
import json, re, sys
body = json.load(sys.stdin).get("body") or ""
name = re.search(r"^build:\s*(\S+)\s*$", body, re.M)
sha = re.search(r"^manifest-sha256:\s*([0-9a-f]{64})\s*$", body, re.M)
print(name.group(1), sha.group(1))') || die "could not read build $BUILD_TAG"
fi
[[ "$BUILD_TAG" =~ ^build-[0-9a-f]{8}$ && "$BUILD_NAME" =~ ^[0-9a-f]{8}-[0-9]{14}$ && "$MANIFEST_SHA" =~ ^[0-9a-f]{64}$ ]] \
  || die "the build pointer is not valid ($BUILD_TAG)."
PREBUILT="$APP/prebuilt/$BUILD_NAME"
echo "Build: $BUILD_TAG ($BUILD_NAME)"
if [[ ! -d "$PREBUILT" ]]; then
  fetch="$(mktemp)"
  curl -fsSL -o "$fetch" "https://raw.githubusercontent.com/manishiitg/agentworks/${BUILD_NAME:0:8}/deploy/common/fetch-build.sh" \
    || curl -fsSL -o "$fetch" "https://raw.githubusercontent.com/manishiitg/agentworks/main/deploy/common/fetch-build.sh"
  chmod 644 "$fetch"
  as_app bash "$fetch" "$BUILD_TAG" build.tar.gz "$MANIFEST_SHA" "$PREBUILT"
  rm -f "$fetch"
fi
SRC="$PREBUILT/source/mcp-agent-builder-go"
[[ -d "$SRC/deploy" ]] || die "the build has no deploy scripts."
# Keep only the build in use and the one before it.
find "$APP/prebuilt" -mindepth 1 -maxdepth 1 -type d ! -name "$BUILD_NAME" -printf '%T@ %p\n' | sort -rn | tail -n +2 | cut -d' ' -f2- \
  | while read -r old; do rm -rf "$old"; done

# --- 5. Tools: Node, ffmpeg, Slack, Gmail, coding CLIs ----------------------------------------------------------
say "Installing Node $NODE_VERSION"
if [[ ! -x "$APP/tools/node-v$NODE_VERSION/bin/node" ]]; then
  as_app bash -c "set -e
    stage=\$(mktemp -d '$APP/tools/.node.XXXXXX'); trap 'rm -rf \"\$stage\"' EXIT
    curl -fsSL 'https://nodejs.org/dist/v$NODE_VERSION/node-v$NODE_VERSION-linux-x64.tar.xz' -o \"\$stage/node.tar.xz\"
    printf '%s  %s\n' '$NODE_SHA256' \"\$stage/node.tar.xz\" | sha256sum -c - >/dev/null
    tar -xJf \"\$stage/node.tar.xz\" -C \"\$stage\"
    mv \"\$stage/node-v$NODE_VERSION-linux-x64\" '$APP/tools/node-v$NODE_VERSION'"
fi
as_app ln -sfn "$APP/tools/node-v$NODE_VERSION" "$APP/tools/node"

say "Installing ffmpeg, Slack, Gmail and model-proxy tools"
as_app bash -c "command -v ffmpeg" >/dev/null 2>&1 || as_app env REMOTE_APP="$APP" python3 "$SRC/deploy/rootless-linux/install-ffmpeg.py"
as_app bash "$SRC/agent_go/scripts/install-slack-cli.sh" "$APP/tools"
as_app bash "$SRC/deploy/common/install-gog.sh" "$APP/tools"
as_app bash "$SRC/deploy/common/install-cli-proxy-api.sh" "$APP/tools"

say "Installing coding CLIs (Claude Code, Codex, Cursor, Pi, Antigravity) and the agent browser"
helpers="$APP/tools/.install-cli-helpers"
install -d -o "$PRODUCT" -g "$PRODUCT" -m 700 "$helpers"
install -o "$PRODUCT" -g "$PRODUCT" -m 600 "$SRC/deploy/common/install-coding-clis.sh" "$SRC/deploy/common/install-agy.sh" \
  "$SRC/deploy/common/coding-cli-state.py" "$SRC/agent_go/internal/codingsdks/coding-sdks.cjs" "$helpers/"
as_app bash "$helpers/install-coding-clis.sh" "$APP/tools" "$APP/home" auto "${DEPLOY_REFRESH_TOOLS:-0}" "$helpers/coding-sdks.cjs"
rm -rf "$helpers"

# --- 6. Per-person accounts and the sandbox's user-namespace exception -----------------------------------------
say "Setting up per-person accounts ($SLOT_COUNT)"
slots() { env PRODUCT="$PRODUCT" SLOT_PREFIX=slot SLOT_COUNT="$SLOT_COUNT" bash "$SRC/deploy/common/provision-slots.sh" "$@"; }
# The first run has no active release yet; slot setup only needs this build's slotctl.
[[ -e "$APP/current" ]] || ln -sfn "$PREBUILT" "$APP/current"
slots userns
slots ensure

# --- 7. HTTPS (before the activation: its last check calls the public site) ------------------------------------------------------------------------------------------------------
say "Configuring HTTPS for $DOMAIN"
caddyfile=/etc/caddy/Caddyfile
site="$DOMAIN {
    encode zstd gzip
    reverse_proxy 127.0.0.1:$GATEWAY_PORT
}"
if ! grep -q "^$DOMAIN {" "$caddyfile" 2>/dev/null; then
  if [[ -f "$caddyfile" ]] && grep -q '^:80 {' "$caddyfile"; then
    # The package's placeholder site: replace it.
    cp -p "$caddyfile" "$caddyfile.bak-$(date +%Y%m%d%H%M%S)"
    printf '%s\n' "$site" > "$caddyfile"
  else
    [[ -f "$caddyfile" ]] && cp -p "$caddyfile" "$caddyfile.bak-$(date +%Y%m%d%H%M%S)"
    printf '\n%s\n' "$site" >> "$caddyfile"
  fi
  caddy validate --config "$caddyfile" --adapter caddyfile >/dev/null || die "the Caddy configuration did not validate: $caddyfile"
fi
systemctl enable caddy >/dev/null 2>&1 || true
systemctl reload-or-restart caddy

# --- 8. Activate -------------------------------------------------------------------------------------------------
say "Activating the release (copy, checks, restart)"
as_app env PRODUCT="$PRODUCT" EXPECTED_PUBLIC_URL="$PUBLIC_URL" python3 "$SRC/deploy/rootless-linux/deployment_checks.py" preflight
as_app env PRODUCT_CONFIG_DIR="$CONFIG" DRAIN_TIMEOUT_SECONDS=0 \
  bash "$SRC/deploy/rootless-linux/build-and-activate.sh" "$PREBUILT/source" "$PRODUCT" --prebuilt "$PREBUILT"

say "Finishing per-person accounts"
slots native-session
repair=/usr/local/libexec/agentworks-slot-repair-$PRODUCT.sh
install -d -o root -g root -m 755 /usr/local/libexec
install -o root -g root -m 700 "$SRC/deploy/common/provision-slots.sh" "$repair"
env PRODUCT="$PRODUCT" SLOT_PREFIX=slot SLOT_COUNT="$SLOT_COUNT" bash "$repair" install-timer
slots ensure
slots userns-retire >/dev/null 2>&1 || true
as_app env PRODUCT="$PRODUCT" EXPECTED_PUBLIC_URL="$PUBLIC_URL" python3 "$SRC/deploy/rootless-linux/deployment_checks.py" running

say "Waiting for $PUBLIC_URL"
ok=0
for _ in $(seq 1 60); do
  code="$(curl -sS -o /dev/null -w '%{http_code}' --max-time 10 "$PUBLIC_URL/login" 2>/dev/null || true)"
  [[ "$code" == 200 ]] && { ok=1; break; }
  sleep 5
done

echo
if [[ "$ok" == 1 ]]; then
  echo "AgentWorks is running at $PUBLIC_URL"
else
  echo "AgentWorks is installed, but $PUBLIC_URL did not answer yet. Check that ports 80 and 443 are open and that"
  echo "$DOMAIN points at this machine; Caddy gets the HTTPS certificate on its own once they are (journalctl -u caddy)."
fi
if [[ "$first_install" == 1 ]]; then
  echo
  echo "Sign in as the admin:"
  sed 's/^/  /' /root/agentworks-admin.txt
  echo "(saved in /root/agentworks-admin.txt; change it after you sign in)"
fi
echo
echo "Next: sign in and connect an AI account (Claude, Codex or an API key)."
echo "Add a teammate (creates their account and their own Linux account), then set their password in the app's Users page:"
echo "  sudo PRODUCT=$PRODUCT SLOT_COUNT=$SLOT_COUNT bash /usr/local/libexec/agentworks-slot-repair-$PRODUCT.sh adduser teammate@example.com"
echo "Update later by running this installer again. Logs: $APP/logs/"
