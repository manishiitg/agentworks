#!/usr/bin/env bash
# Per-user Linux accounts ("slots") for a rootless product host. Run as root ON the host:
#
#   ssh -p 2299 root@<host> 'PRODUCT=agents bash -s -- init'            < deploy/common/provision-slots.sh
#   ssh -p 2299 root@<host> 'PRODUCT=agents bash -s -- adduser <email> [role] [products]' < deploy/common/provision-slots.sh
#   ssh -p 2299 root@<host> 'PRODUCT=agents bash -s -- assign <user-id>' < deploy/common/provision-slots.sh
#
# What it sets up (idempotent):
#   - slot01..slotNN accounts, each with its own group; the product's service account joins every
#     slot group once, so adding a person later needs no service restart;
#   - the one program the service account may run as a slot (slotctl, root-owned) and a sudoers rule
#     that allows exactly that;
#   - /etc/agentworks/slots.json (user id -> slot), readable by the service account and changed only
#     here, so nothing the service runs can reassign slots;
#   - a user's tree under data/docs/_users/<id> belongs to that user's slot group, with no access
#     for anyone else.
# Signing in never provisions anything: an administrator runs `assign`.
set -euo pipefail

# PRODUCT is the service account. The layout defaults to the rootless-linux products (/srv/<product>);
# another host sets APP_DIR (releases, current, slots, .env), DOCS and SERVICE_HOME, for example the
# Server A EC2 host: PRODUCT=video-studio APP_DIR=/var/lib/video-studio/video-studio DOCS=/data/video-studio/docs
# SERVICE_HOME=/var/lib/video-studio
PRODUCT="${PRODUCT:-agents}"
HOME_DIR="${APP_DIR:-/srv/$PRODUCT}"
DOCS="${DOCS:-$HOME_DIR/data/docs}"
SERVICE_HOME="${SERVICE_HOME:-$HOME_DIR/home}"
# The app's private state folder (AGENTWORKS_STATE_ROOT of its services): the user directory lives in its
# server state database (#3156).
STATE_ROOT="${STATE_ROOT:-$HOME_DIR/state}"
SLOT_COUNT="${SLOT_COUNT:-50}"
# Per-person cap on everything a slot runs (its AI turns and the apps it keeps running), set per server in
# product.env: a ceiling, not a reservation (PLAT-856-506).
# deploy.sh passes them; a later run without them (a manual assign) reads the last ones from $ETC/slot-limits.env, so it
# never falls back to the 8G default on a small box.
SLOT_LIMITS_GIVEN="${SLOT_CPU_QUOTA:-}${SLOT_MEMORY_MAX:-}${SLOT_TASKS_MAX:-}"
# Products that share one host each get their own slot accounts, launcher, config, table and sudo rule, so a
# product's service account is only ever in its own slot groups. The default prefix "slot" keeps the original
# host-wide names (the first product on a host, server B's `agents`); any other prefix puts everything under
# a per-product name: accounts <prefix>01.., /usr/local/libexec/agentworks/<product>/, /etc/agentworks/<product>/,
# /etc/sudoers.d/agentworks-slots-<product>. Set the same prefix in the product's service environment
# (AGENTWORKS_SLOT_PREFIX, AGENTWORKS_SLOTCTL, AGENTWORKS_SLOTCTL_CONFIG, AGENTWORKS_SLOTS_FILE).
SLOT_PREFIX="${SLOT_PREFIX:-slot}"
[[ "$SLOT_PREFIX" =~ ^[a-z][a-z0-9]{0,15}$ ]] || { echo "SLOT_PREFIX must be lowercase letters and digits, starting with a letter." >&2; exit 2; }
if [[ "$SLOT_PREFIX" == slot ]]; then
  LIBEXEC=/usr/local/libexec/agentworks
  ETC=/etc/agentworks
  SUDOERS=/etc/sudoers.d/agentworks-slots
else
  LIBEXEC="/usr/local/libexec/agentworks/$PRODUCT"
  ETC="/etc/agentworks/$PRODUCT"
  SUDOERS="/etc/sudoers.d/agentworks-slots-$PRODUCT"
fi
SLOT_LIMITS_FILE="$ETC/slot-limits.env"
if [[ -z "$SLOT_LIMITS_GIVEN" && -r "$SLOT_LIMITS_FILE" ]]; then
  # shellcheck disable=SC1090
  . "$SLOT_LIMITS_FILE"
fi
SLOT_CPU_QUOTA="${SLOT_CPU_QUOTA:-200%}"
SLOT_MEMORY_MAX="${SLOT_MEMORY_MAX:-8G}"
SLOT_TASKS_MAX="${SLOT_TASKS_MAX:-2048}"
[[ "$SLOT_CPU_QUOTA" =~ ^[0-9]+%$ && "$SLOT_MEMORY_MAX" =~ ^[0-9]+[KMGT]?$ && "$SLOT_TASKS_MAX" =~ ^[0-9]+$ ]] || { echo "Bad slot limits." >&2; exit 2; }
SLOT_LIMITS_CHANGED=0
if [[ -n "$SLOT_LIMITS_GIVEN" && $EUID -eq 0 ]]; then
  install -d -m 0755 "$ETC"
  new_limits="$(printf 'SLOT_CPU_QUOTA=%s\nSLOT_MEMORY_MAX=%s\nSLOT_TASKS_MAX=%s\n' "$SLOT_CPU_QUOTA" "$SLOT_MEMORY_MAX" "$SLOT_TASKS_MAX")"
  old_limits="$(cat "$SLOT_LIMITS_FILE" 2>/dev/null || true)"
  if [[ "$new_limits" != "$old_limits" ]]; then
    SLOT_LIMITS_CHANGED=1
    printf '%s\n' "$new_limits" > "$SLOT_LIMITS_FILE"
    chmod 0644 "$SLOT_LIMITS_FILE"
  fi
fi
TABLE="$ETC/slots.json"
SLOTCTL_CONFIG="$LIBEXEC/slotctl.json"
# sudoers alias names are shared by every file under /etc/sudoers.d: one per product.
if [[ "$SLOT_PREFIX" == slot ]]; then ALIAS=AGENTWORKS_SLOTS; else ALIAS="AGENTWORKS_SLOTS_$(printf '%s' "$PRODUCT" | tr 'a-z-' 'A-Z_')"; fi

[[ $EUID -eq 0 ]] || { echo "Run as root." >&2; exit 1; }

# Writes the user directory as {"users":[...]} to $1, from the server state database (#3156). Writes nothing
# when the server has no directory yet, so readers keep treating that as "no accounts".
user_directory_json() {
  python3 - "$DOCS" "$STATE_ROOT" "$1" <<'PY_USERS'
import hashlib, json, os, shutil, sqlite3, sys
docs, state, out = sys.argv[1:]
db = os.path.join(state, "server-state", hashlib.sha256(os.path.realpath(docs).encode()).hexdigest(), "state.sqlite")
legacy = os.path.join(docs, "config", "users.json")
if os.path.exists(db):
    con = sqlite3.connect(db)
    try:
        imported = con.execute("SELECT COUNT(*) FROM state_imports WHERE name='users'").fetchone()[0]
        users = [json.loads(r[0]) for r in con.execute("SELECT record FROM users")] if imported else None
    finally:
        con.close()
    if users is not None:
        with open(out, "w") as f:
            json.dump({"users": users}, f)
        sys.exit(0)
# One-off: a release before the server's first start on the database still has the document. Remove this
# branch once every server has imported it.
if os.path.exists(legacy):
    shutil.copyfile(legacy, out)
PY_USERS
}
id "$PRODUCT" >/dev/null || { echo "Account $PRODUCT is missing." >&2; exit 1; }

slot_name() { printf '%s%02d' "$SLOT_PREFIX" "$1"; }

# A systemd user service inherits groups from its long-lived user manager. A
# service restart alone does not pick up groups added by usermod (PLAT-650).
# Leave the restart to the operator so provisioning cannot interrupt live runs.
print_group_refresh_notice() {
  echo "The service account's slot groups are configured. Check /proc/<agent-or-workspace-pid>/status, not just id $PRODUCT."
  echo "For systemd user services: wait for active work to finish, then as root run: systemctl restart user@$(id -u "$PRODUCT").service"
  echo "Restarting individual user services alone does not refresh their inherited groups. Verify services and run the slot self-test afterward."
}

# Slots must be able to walk to their own files (they cannot list anything they have no access to):
# search-only for everyone on the folders above the app and the docs, nothing else. Runs in both
# full init and fast-path ensure so a deploy step that resets <app>/data or <app>/data/docs to 0700
# cannot lock slots out (#8556).
ensure_slot_traversal() {
  local walk dir
  for walk in "$HOME_DIR" "$DOCS"; do
    for dir in "$walk" $(python3 -c 'import os,sys
p=os.path.dirname(sys.argv[1])
while p not in ("/", ""):
    print(p); p=os.path.dirname(p)' "$walk"); do
      [[ -d "$dir" && "$dir" != /srv && "$dir" != /var && "$dir" != /var/lib && "$dir" != /data ]] || continue
      [[ "$(stat -c %a "$dir")" =~ [1357]$ ]] || chmod o+x "$dir"
    done
  done
  if [[ -d /etc/agentworks ]]; then chmod o+x /etc/agentworks; fi
  if [[ -d "$DOCS/_users" ]]; then chmod 0711 "$DOCS/_users"; fi
  if [[ -d "$DOCS/config" ]]; then chmod 0700 "$DOCS/config"; fi
}

cmd_init() {
  # A shared host's existing account may belong to another product. Reject
  # the complete range before changing groups, directories or sudo rules.
  local n slot existing_home
  for n in $(seq 1 "$SLOT_COUNT"); do
    slot="$(slot_name "$n")"
    if id "$slot" >/dev/null 2>&1; then
      existing_home="$(getent passwd "$slot" | cut -d: -f6)"
      [[ "$existing_home" == "$HOME_DIR/slots/home/$slot" ]] || {
        echo "Slot account $slot belongs to a different product; choose an unused SLOT_PREFIX." >&2
        exit 1
      }
    fi
  done
  command -v setfacl >/dev/null || { echo "Installing the acl package (setfacl)"; DEBIAN_FRONTEND=noninteractive apt-get install -y acl >/dev/null; }
  command -v setfacl >/dev/null || { echo "setfacl is missing and could not be installed." >&2; exit 1; }
  local slotctl_src
  slotctl_src="$(readlink -f "$HOME_DIR/current/bin/slotctl" 2>/dev/null || true)"
  [[ -x "$slotctl_src" ]] || { echo "No slotctl in $HOME_DIR/current/bin: deploy a release that builds it first." >&2; exit 1; }

  local names=""
  for n in $(seq 1 "$SLOT_COUNT"); do
    slot="$(slot_name "$n")"
    getent group "$slot" >/dev/null || groupadd "$slot"
    id "$slot" >/dev/null 2>&1 || useradd -M -N -g "$slot" -d "$HOME_DIR/slots/home/$slot" -s /usr/sbin/nologin -c "AgentWorks slot" "$slot"
    id -nG "$PRODUCT" | tr ' ' '\n' | grep -qx "$slot" || usermod -aG "$slot" "$PRODUCT"
    set_slot_limits "$slot"
    names="${names:+$names, }$slot"
  done

  # Folders the slots live in. The service account owns them; each slot's group gets in.
  install -d -o "$PRODUCT" -g "$PRODUCT" -m 0711 "$HOME_DIR/slots" "$HOME_DIR/slots/home" "$HOME_DIR/slots/state" "$HOME_DIR/slots/run"
  for n in $(seq 1 "$SLOT_COUNT"); do
    slot="$(slot_name "$n")"
    install -d -o "$slot" -g "$slot" -m 0700 "$HOME_DIR/slots/home/$slot"
    install -d -o "$PRODUCT" -g "$slot" -m 2770 "$HOME_DIR/slots/state/$slot" "$HOME_DIR/slots/run/$slot"
  done
  install -d -o "$PRODUCT" -g "$PRODUCT" -m 0700 "$HOME_DIR/slots/run/.sessions"
  ensure_slot_traversal

  # The one program the service account may run as a slot.
  install -d -o root -g root -m 0755 "$(dirname "$LIBEXEC")" "$LIBEXEC"
  install -o root -g root -m 0755 "$slotctl_src" "$LIBEXEC/slotctl"
  install -d -o root -g "$PRODUCT" -m 0750 "$ETC"
  # A product's folder below /etc/agentworks is only reachable if every parent is searchable: /etc/agentworks
  # belongs to the first product's group (server B's agents, 0750), which would hide another product's folder
  # from its own service ("slot table unavailable: permission denied", server C 2026-10-01). Search-only for
  # everyone on that one parent; each product's own folder and table stay closed to the others. Always, not only for
  # the other products: running init for the first product itself resets the folder to 0750 (server B's init on
  # 2026-10-02 took server C's table away again).
  chmod o+x /etc/agentworks
  local docker_flag
  docker_flag="$(slot_docker_enabled)"
  # node: the system one, or the product's managed one where the host has none (a host without one: the Claude SDK bridge runs
  # it, and a Claude slot launch was refused "node is not an allowed program", PLAT-872-86).
  cat > "$SLOTCTL_CONFIG.new" <<JSON
{
  "slot_prefix": "$SLOT_PREFIX",
  "slot_docker": $docker_flag,
  "allowed_exec": ["$HOME_DIR/releases/*/bin/video-studio-landlock-runner", "/usr/bin/tmux", "/usr/bin/chmod", "/usr/bin/node", "$HOME_DIR/tools/node/bin/node"],
  "allowed_cwd": ["$DOCS", "$HOME_DIR/slots"],
  "slot_run_root": "$HOME_DIR/slots/run",
  "slot_state_root": "$HOME_DIR/slots/state",
  "docs_root": "$DOCS",
  "slot_table": "$TABLE"
}
JSON
  install -o root -g root -m 0644 "$SLOTCTL_CONFIG.new" "$SLOTCTL_CONFIG" && rm -f "$SLOTCTL_CONFIG.new"
  [[ -f "$TABLE" ]] || printf '{"slots":{}}\n' | install -o root -g "$PRODUCT" -m 0640 /dev/stdin "$TABLE"
  sync_native_owners

  cat > "$SUDOERS.new" <<SUDO
# Managed by provision-slots.sh. The service account may run exactly one program as a slot.
Defaults:$PRODUCT !requiretty
Defaults:$PRODUCT env_reset
Defaults:$PRODUCT secure_path="/usr/bin:/bin"
Runas_Alias $ALIAS = $names
$PRODUCT ALL=($ALIAS) NOPASSWD: $LIBEXEC/slotctl exec, $LIBEXEC/slotctl exec --request-file *
SUDO
  # sudo-rs (Ubuntu 26.04's sudo) has no `requiretty` setting at all; it never requires a terminal, which is what the line asked
  # for. Drop it where the installed sudo rejects it, and validate again.
  if ! visudo -cf "$SUDOERS.new" >/dev/null 2>&1; then sed -i '/!requiretty/d' "$SUDOERS.new"; fi
  visudo -cf "$SUDOERS.new" >/dev/null || { visudo -cf "$SUDOERS.new" >&2 || true; echo "sudoers did not validate; nothing installed." >&2; rm -f "$SUDOERS.new"; exit 1; }
  install -o root -g root -m 0440 "$SUDOERS.new" "$SUDOERS" && rm -f "$SUDOERS.new"

  # Nobody but the service account reads another person's tree, even before it is assigned.
  if [[ -d "$DOCS/_users" ]]; then
    chmod 0711 "$DOCS/_users"
    find "$DOCS/_users" -mindepth 1 -maxdepth 1 -type d -exec chmod o-rwx {} +
  fi
  [[ -d "$DOCS/config" ]] && chmod 0700 "$DOCS/config"
  cmd_shared
  echo "Slots 1..$SLOT_COUNT are in place for $PRODUCT."
  print_group_refresh_notice
}

# Folders every account shares (workflows, downloads, skills): they belong to the service account, and a slot
# account could not even enter a workflow's folder, so every shell command a workflow ran as a slot failed
# ("fork/exec ...: permission denied", server C and server A, 2026-10-01). One group per product holds the service
# account and every slot; the shared folders get that group, group read/write and setgid, so what the service
# writes there stays reachable by the slots and the other way round. Private trees stay closed to other slots.
# SHARED_DIRS (below DOCS) can be overridden. Safe to run again; run it after adding slots.
cmd_shared() {
  local group="${SLOT_PREFIX}shared" n dir
  getent group "$group" >/dev/null || groupadd "$group"
  for n in $(seq 1 "$SLOT_COUNT"); do usermod -aG "$group" "$(slot_name "$n")"; done
  usermod -aG "$group" "$PRODUCT"
  for dir in ${SHARED_DIRS:-Workflow Downloads skills subagents tmp}; do
    [[ -d "$DOCS/$dir" ]] || continue
    chgrp -R "$group" "$DOCS/$dir"
    chmod -R g+rwX "$DOCS/$dir"
    find "$DOCS/$dir" -type d -exec chmod g+s {} +
    # What the service creates here later is not covered by the lines above: a Relay's run folder is made by the service with its
    # own group and modes (runs 0710, .relay_ipc group of the service account), so a slot account could not open the runner it was
    # asked to run ("python3: can't open file ... .relay_ipc/runner.py: Permission denied"). A default ACL gives the shared group
    # access to everything created below, whatever group or mode the creating code picks (the mode still limits it, as before).
    setfacl -R -m "g:$group:rwX" "$DOCS/$dir" && setfacl -R -d -m "g:$group:rwX" "$DOCS/$dir"
    echo "shared folder: $DOCS/$dir -> group $group"
  done
  print_group_refresh_notice
}

# Whether this host gives every slot its own Docker (slot_docker in the slotctl config): "true" or "false".
slot_docker_enabled() {
  python3 - "$SLOTCTL_CONFIG" <<'PY' 2>/dev/null || echo false
import json, sys
try:
    print("true" if json.load(open(sys.argv[1])).get("slot_docker") else "false")
except Exception:
    print("false")
PY
}

alloc_subid() {
  local file="$1" option="$2" account="$3" start
  grep -q "^${account}:" "$file" && return
  start="$(awk -F: 'BEGIN { max=100000; block=65536 } NF == 3 { end=$2+$3; if (end > max) max=end } END { print int((max+block-1)/block)*block }' /etc/subuid /etc/subgid)"
  usermod "$option" "$start-$((start + 65535))" "$account"
}

# A private rootless Docker for one slot: the slot's commands reach it through DOCKER_HOST (set by the platform,
# see slot_docker), so a user can run containers without the platform's own Docker, which their account cannot
# reach, and without seeing or stopping anyone else's containers. Each slot keeps its own images and volumes
# under its home: mind the disk, and the memory (a running daemon is roughly 100-150 MB). Safe to run again.
# One safety net per person, not a ration (owner, 2 Nov, PLAT-856-506): it catches runaway apps a Crew left
# running. It applies to everything in the slot's own user session.
set_slot_limits() {
  local slot="$1" uid
  uid="$(id -u "$slot")" || return 0
  systemctl set-property "user-${uid}.slice" CPUQuota="$SLOT_CPU_QUOTA" MemoryMax="$SLOT_MEMORY_MAX" TasksMax="$SLOT_TASKS_MAX" || echo "Could not set limits for $slot." >&2
}

# A slot in use keeps its own user session running, so apps it started outlive a platform restart.
enable_slot_session() {
  local slot="$1"
  loginctl enable-linger "$slot" || echo "Could not keep a session for $slot." >&2
  set_slot_limits "$slot"
}

enable_slot_docker() {
  local slot="$1" uid home env
  uid="$(id -u "$slot")"
  home="$(getent passwd "$slot" | cut -d: -f6)"
  alloc_subid /etc/subuid --add-subuids "$slot"
  alloc_subid /etc/subgid --add-subgids "$slot"
  loginctl enable-linger "$slot"
  systemctl start "user@${uid}.service"
  env="HOME=$home XDG_RUNTIME_DIR=/run/user/$uid DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/$uid/bus"
  runuser -u "$slot" -- env $env systemctl --user daemon-reload
  if [[ ! -f "$home/.config/systemd/user/docker.service" ]]; then
    runuser -u "$slot" -- env $env dockerd-rootless-setuptool.sh install >/dev/null
  fi
  slot_docker_on_demand "$slot" || return 1
  ensure_slot_docker_private
}

# A slot's Docker starts on first use (owner, 4 Nov 2026: nobody used it, and nine idle engines held about 460 MB of RAM).
# systemd owns the slot's socket /run/user/<uid>/docker.sock, the address DOCKER_HOST already names; the first connection
# starts the engine (listening on docker-engine.sock beside it) and a byte proxy between the two. The engine of a slot with
# no running container is stopped, so it uses nothing until the next docker command. Proven on every run: a docker info as
# the slot goes through the socket and must start a rootless engine. Safe to run again; runs on every deploy.
slot_docker_on_demand() {
  local slot="$1" uid home env units sock running exec_bin
  uid="$(id -u "$slot")" || return 0
  home="$(getent passwd "$slot" | cut -d: -f6)"
  units="$home/.config/systemd/user"
  [[ -f "$units/docker.service" ]] || return 0
  env="HOME=$home XDG_RUNTIME_DIR=/run/user/$uid DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/$uid/bus"
  sock="/run/user/$uid/docker.sock"
  slot_docker() { runuser -u "$slot" -- env $env DOCKER_HOST="unix://$sock" timeout 90 docker "$@"; }
  slot_systemctl() { runuser -u "$slot" -- env $env systemctl --user "$@"; }
  running=0
  if slot_systemctl is-active --quiet docker.service 2>/dev/null; then
    running="$(slot_docker ps -q 2>/dev/null | wc -l)"
  fi
  if ! slot_systemctl is-enabled --quiet docker-on-demand.socket 2>/dev/null; then
    # The engine still listens on the socket itself: moving it means a restart, which would stop running containers.
    if [[ "$running" -gt 0 ]]; then
      echo "docker on demand: $slot kept as it is ($running running containers); it moves at a deploy when none run"
      return 0
    fi
    exec_bin="$(sed -n 's/^ExecStart=\([^ ]*\).*/\1/p' "$units/docker.service" | head -1)"
    [[ -x "$exec_bin" ]] || { echo "$slot: cannot read its Docker start command" >&2; return 1; }
    slot_systemctl disable --now docker.service >/dev/null 2>&1 || true
    rm -f "$sock"
    install -d -o "$slot" -g "$slot" -m 0755 "$units/docker.service.d"
    printf '[Service]\nExecStart=\nExecStart=%s -H unix://%%t/docker-engine.sock\n' "$exec_bin" > "$units/docker.service.d/on-demand.conf"
    printf '[Unit]\nDescription=Docker socket: starts this slot'"'"'s Docker on first use\n\n[Socket]\nListenStream=%%t/docker.sock\nSocketMode=0600\n\n[Install]\nWantedBy=sockets.target\n' > "$units/docker-on-demand.socket"
    printf '[Unit]\nDescription=Docker on demand: passes the socket to the engine\nRequires=docker.service docker-on-demand.socket\nBindsTo=docker.service\nAfter=docker.service docker-on-demand.socket\n\n[Service]\nExecStart=/usr/lib/systemd/systemd-socket-proxyd %%t/docker-engine.sock\n' > "$units/docker-on-demand.service"
    chown "$slot:$slot" "$units/docker.service.d/on-demand.conf" "$units/docker-on-demand.socket" "$units/docker-on-demand.service"
    slot_systemctl daemon-reload
    slot_systemctl enable --now docker-on-demand.socket
  fi
  # A slot whose Docker was just installed: the engine it ran while installing can remove docker.sock while it shuts down,
  # after the socket unit has created it, leaving the unit active with no file (a new Team home slot, 2026-11-16).
  # Restarting the socket unit puts the file back.
  [[ -S "$sock" ]] || slot_systemctl restart docker-on-demand.socket
  slot_docker info --format '{{.SecurityOptions}}' 2>/dev/null | grep -q rootless \
    || { echo "$slot: its Docker did not start on first use, or is not rootless" >&2; return 1; }
  running="$(slot_docker ps -q 2>/dev/null | wc -l)"
  if [[ "$running" -eq 0 ]]; then
    slot_systemctl stop docker-on-demand.service docker.service
    echo "docker on demand: $slot (no containers running: engine stopped, starts on the next docker command)"
  else
    echo "docker on demand: $slot ($running running containers: engine left running)"
  fi
}

cmd_docker_on_demand() {
  local slot
  [[ -f "$TABLE" ]] || { echo "no slot table: nothing to do"; return 0; }
  while IFS= read -r slot; do
    [[ -n "$slot" ]] && slot_docker_on_demand "$slot"
  done < <(python3 -c 'import json,sys; print("\n".join(sorted(json.load(open(sys.argv[1])).get("slots",{}))))' "$TABLE")
  ensure_slot_docker_private
}

cmd_docker() {
  # Ubuntu 24.04 restricts unprivileged user namespaces and ships a profile that lets /usr/bin/rootlesskit make them:
  # with that profile in place rootless Docker works for any account (the server A app account's own Docker already does).
  if [[ "$(sysctl -n kernel.apparmor_restrict_unprivileged_userns 2>/dev/null || echo 0)" == 1 && -z "${FORCE_DOCKER:-}" && ! -e /etc/apparmor.d/rootlesskit ]]; then
    echo "Unprivileged user namespaces are restricted by AppArmor on this host and there is no rootlesskit profile: rootless Docker needs an exception first (FORCE_DOCKER=1 tries anyway)." >&2
    exit 1
  fi
  command -v dockerd-rootless-setuptool.sh >/dev/null || { echo "docker-ce-rootless-extras (and uidmap) are not installed." >&2; exit 1; }
  [[ -f "$TABLE" ]] || { echo "Run init first." >&2; exit 1; }
  local -a targets=("$@") slot
  if [[ ${#targets[@]} -eq 0 ]]; then
    while IFS= read -r slot; do targets+=("$slot"); done < <(python3 -c 'import json,sys; print("\n".join(sorted(json.load(open(sys.argv[1])).get("slots",{}))))' "$TABLE")
  fi
  for slot in "${targets[@]}"; do
    [[ "$slot" =~ ^${SLOT_PREFIX}[0-9]{2,3}$ ]] || { echo "not a slot name: $slot" >&2; exit 2; }
    enable_slot_docker "$slot"
  done
  python3 - "$SLOTCTL_CONFIG" <<'PY'
import json, os, sys
path = sys.argv[1]
cfg = json.load(open(path))
cfg["slot_docker"] = True
tmp = path + ".new"
json.dump(cfg, open(tmp, "w"), indent=2)
os.chmod(tmp, 0o644)
os.replace(tmp, path)
PY
  echo "slot_docker is on for $PRODUCT: commands run as a slot now use that slot's own Docker."
}

user_tree() { printf '%s/_users/%s' "$DOCS" "$1"; }

# Readable owner IDs live in the existing root-owned policy file. Never open
# the private master table to slots. Re-read while holding its normal lock, so
# concurrent assign/release operations cannot publish an older assignment map.
sync_native_owners() {
  python3 - "$TABLE" "$SLOTCTL_CONFIG" <<'PY_NATIVE_OWNERS'
import fcntl, json, os, sys, tempfile
master, config = sys.argv[1:]
with open(master + ".lock", "a") as lock:
    fcntl.flock(lock, fcntl.LOCK_EX)
    owners = json.load(open(master)).get("slots", {})
    cfg = json.load(open(config))
    cfg["native_owners"] = owners
    fd, temporary = tempfile.mkstemp(prefix=".slot-policy-", dir=os.path.dirname(config))
    try:
        with os.fdopen(fd, "w") as stream:
            os.fchown(stream.fileno(), 0, 0)
            os.fchmod(stream.fileno(), 0o644)
            json.dump(cfg, stream, indent=2)
        os.replace(temporary, config)
    finally:
        if os.path.exists(temporary): os.unlink(temporary)
PY_NATIVE_OWNERS
}

cmd_assign() {
  local user_id="${1:-}" slot="${2:-}"
  [[ "$user_id" =~ ^[A-Za-z0-9_.-]+$ ]] || { echo "usage: assign <user-id> [slotNN]" >&2; exit 2; }
  [[ -z "$slot" || "$slot" =~ ^${SLOT_PREFIX}[0-9]{2,3}$ ]] || { echo "usage: assign <user-id> [${SLOT_PREFIX}NN]: $slot is not a slot name" >&2; exit 2; }
  [[ $# -le 2 ]] || { echo "usage: assign <user-id> [slotNN]" >&2; exit 2; }
  [[ -f "$TABLE" ]] || { echo "Run init first." >&2; exit 1; }
  slot="$(python3 - "$TABLE" "$user_id" "$slot" "$SLOT_COUNT" "$SLOT_PREFIX" <<'PY'
import json, os, sys, fcntl
path, user, want, count, prefix = sys.argv[1], sys.argv[2], sys.argv[3], int(sys.argv[4]), sys.argv[5]
with open(path + ".lock", "a") as lock:
    fcntl.flock(lock, fcntl.LOCK_EX)
    table = json.load(open(path))
    slots = table.setdefault("slots", {})
    held = next((s for s, u in slots.items() if u == user), None)
    if held:
        print(held); sys.exit(0)
    free = want or next(("%s%02d" % (prefix, n) for n in range(1, count + 1) if "%s%02d" % (prefix, n) not in slots), None)
    if not free:
        sys.exit("no free slot: raise SLOT_COUNT and run init again")
    if free in slots and slots[free] != user:
        sys.exit("%s is held by another user" % free)
    slots[free] = user
    tmp = path + ".new"
    json.dump(table, open(tmp, "w"), indent=2)
    os.chmod(tmp, 0o640)
    # Keep the owner and group of the table, root and the product group: the service reads it through that group.
    # A plain rewrite as root left it root:root and the platform refused every slot user, server A 2026-10-04.
    current = os.stat(path)
    os.chown(tmp, current.st_uid, current.st_gid)
    os.replace(tmp, path)
    print(free)
PY
)"
  sync_native_owners
  local tree
  tree="$(user_tree "$user_id")"
  getent group "$slot" >/dev/null || { echo "$slot has no account: run init." >&2; exit 1; }
  # A fresh install may have no _users yet: create it as the service account's, never root's (#4954).
  [[ -d "$DOCS/_users" ]] || install -d -o "$PRODUCT" -g "$PRODUCT" -m 0711 "$DOCS/_users"
  mkdir -p "$tree"
  chown "$PRODUCT:$slot" "$tree"
  chgrp -R "$slot" "$tree"
  chmod -R g+rwX,o-rwx "$tree"
  find "$tree" -type d -exec chmod g+s {} +
  # The slot's own runtime and state areas are group-owned too (created at init).
  chown root:"$PRODUCT" "$TABLE"; chmod 0640 "$TABLE"
  echo "$user_id -> $slot (tree $tree is group $slot, closed to everyone else)"
  enable_slot_session "$slot"
  if [[ "$(slot_docker_enabled)" == true ]]; then enable_slot_docker "$slot"; fi
}

# Add a person (an account an administrator provisions) and give them a slot, in one step. Signing in
# never creates an account. The account is created by the server's own `add-user` command with the
# service environment, so it has the same shape as one made in the Users panel.
# [teams] (company Teams, comma-separated, such as "Engineering,QA") puts the person in those Teams, made when missing.
cmd_adduser() {
  local email="${1:-}" role="${2:-member}" products="${3:-code}" teams="${4:-}"
  [[ "$email" =~ ^[^[:space:]@]+@[^[:space:]@]+\.[^[:space:]@]+$ ]] || { echo "usage: adduser <email> [admin|member] [products] [teams]" >&2; exit 2; }
  [[ "$role" =~ ^(admin|member)$ ]] || { echo "role must be admin or member" >&2; exit 2; }
  [[ "$products" =~ ^[a-z0-9_,-]+$ ]] || { echo "products must be a comma-separated list like code" >&2; exit 2; }
  [[ -z "$teams" || ! "$teams" =~ [[:cntrl:]] ]] || { echo "teams must be a comma-separated list like Engineering,QA" >&2; exit 2; }
  [[ -x "$HOME_DIR/current/bin/$PRODUCT-agent" ]] || { echo "No $PRODUCT-agent in $HOME_DIR/current/bin." >&2; exit 1; }
  local out id
  out="$(runuser -u "$PRODUCT" -- env HOME="$SERVICE_HOME" bash -c 'set -a; . "$1/.env"; set +a; exec "$1/current/bin/$2-agent" server add-user --email "$3" --role "$4" --products "$5" ${6:+--teams "$6"}' _ "$HOME_DIR" "$PRODUCT" "$email" "$role" "$products" "$teams")"
  printf '%s\n' "$out" | tail -1
  id="$(printf '%s' "$out" | tail -1 | python3 -c 'import json,sys; print(json.loads(sys.stdin.read())["id"])')"
  cmd_assign "$id"
}

cmd_release() {
  local user_id="${1:-}"
  [[ -n "$user_id" ]] || { echo "usage: release <user-id>" >&2; exit 2; }
  python3 - "$TABLE" "$user_id" <<'PY'
import json, os, sys, fcntl
path, user = sys.argv[1], sys.argv[2]
with open(path + ".lock", "a") as lock:
    fcntl.flock(lock, fcntl.LOCK_EX)
    table = json.load(open(path))
    slots = table.get("slots", {})
    for s in [s for s, u in slots.items() if u == user]:
        del slots[s]
    tmp = path + ".new"
    json.dump(table, open(tmp, "w"), indent=2)
    os.chmod(tmp, 0o640)
    # Keep the owner and group of the table, root and the product group: the service reads it through that group.
    # A plain rewrite as root left it root:root and the platform refused every slot user, server A 2026-10-04.
    current = os.stat(path)
    os.chown(tmp, current.st_uid, current.st_gid)
    os.replace(tmp, path)
PY
  sync_native_owners
  echo "$user_id released (files keep their group; clear them before reusing the slot)"
}

cmd_status() {
  echo "service account: $PRODUCT; slot accounts: $(getent passwd | grep -c "^${SLOT_PREFIX}[0-9]")"
  [[ -f "$TABLE" ]] && python3 -c 'import json,sys; t=json.load(open(sys.argv[1])).get("slots",{}); print("assigned:", len(t)); [print(" ",s,"->",u) for s,u in sorted(t.items())]' "$TABLE"
  ls -l "$LIBEXEC/slotctl" "$SLOTCTL_CONFIG" "$SUDOERS" 2>&1 | sed 's/^/  /'
}

# PLAT-480 (F1): a slot command runs in its own user and mount namespaces so the launcher can hide the slot's tmux
# socket folder from it. Hosts whose AppArmor restricts unprivileged user namespaces (Ubuntu 24.04+, the server A instance)
# strip the launcher's capabilities in them unless its binary has a profile with `userns`. Path-scoped and
# unconfined otherwise, like the product's own exception: every unrelated process keeps the host-wide restriction.
USERNS_PROFILE="/etc/apparmor.d/$PRODUCT-slot-userns"
userns_profile() {
  cat <<PROFILE
abi <abi/4.0>,

# Slot commands (PLAT-480): the launcher mounts an empty folder over the slot run root inside its own
# namespaces. slotctl creates the namespaces after switching to the slot; the launcher uses them.
$LIBEXEC/slotctl flags=(unconfined) {
  userns,
}

$HOME_DIR/releases/**/bin/video-studio-landlock-runner flags=(unconfined) {
  userns,
}

# The deploy's slot self-test starts the launcher the way the workspace service does, so it needs the same exception.
$HOME_DIR/releases/**/bin/slotcheck flags=(unconfined) {
  userns,
}

# The product's own workspace service starts the launcher in namespaces it creates itself (the private /tmp probe and any policy
# with a blocked path inside a granted one). Without this entry AppArmor puts that child in its restricted "unprivileged_userns"
# profile, where mounts are denied: private /tmp is unavailable and such commands fail with SANDBOX_UNAVAILABLE (a customer server, 2026-10-09,
# kernel log: operation="mount" profile="unprivileged_userns" comm="video-studio-la").
$HOME_DIR/releases/**/bin/$PRODUCT-workspace flags=(unconfined) {
  userns,
}

# The agent service also creates launcher namespaces for some chat shell commands. A kernel-log denial (operation="mount",
# profile="unprivileged_userns", comm="video-studio-la") was seen once right after it did; no command failure has been traced to
# it, so this is a precaution that matches the workspace entry above, not a proven fix.
$HOME_DIR/releases/**/bin/$PRODUCT-agent flags=(unconfined) {
  userns,
}

# The deploy proves the sandbox works on the host with this test before a release goes live (build-and-activate.sh).
$HOME_DIR/releases/**/bin/workspace-security.test flags=(unconfined) {
  userns,
}
PROFILE
}

# The same profile on every Linux server (owner, 2026-10-14): installed wherever AppArmor is active, also where the host does not
# restrict user namespaces today (harmless there, and a kernel or sysctl change later cannot break the sandbox). Older per-product
# profiles that only covered the workspace binary are retired by `userns-retire`, after the services run under the standard one.
LEGACY_USERNS_PROFILES="${LEGACY_USERNS_PROFILES:-video-studio-userns}"
cmd_userns() {
  if [[ "${1:-}" == --print ]]; then userns_profile; return; fi
  if [[ ! -d /sys/kernel/security/apparmor ]]; then
    echo "AppArmor is not active here: nothing to allow."
    return 0
  fi
  command -v apparmor_parser >/dev/null || { echo "apparmor_parser is missing: cannot install the user-namespace exception." >&2; exit 1; }
  userns_profile > "$USERNS_PROFILE.new"
  apparmor_parser -Q "$USERNS_PROFILE.new" || { rm -f "$USERNS_PROFILE.new"; echo "the AppArmor profile does not parse; nothing changed." >&2; exit 1; }
  install -o root -g root -m 0644 "$USERNS_PROFILE.new" "$USERNS_PROFILE" && rm -f "$USERNS_PROFILE.new"
  apparmor_parser -r "$USERNS_PROFILE"
  echo "installed $USERNS_PROFILE"
}

# Retire the older per-product profiles, but only once the running services already attach to the standard one: AppArmor attaches at
# exec, so removing a loaded profile under a process that still runs with it leaves that process on the stock restricted profile
# until it restarts. Run after the release is activated (the services re-exec). Nothing is removed while any process of this
# product's releases still lacks the standard profile. The refusal and the stale pid go to standard output, so a deploy log (also the
# SSM path, which shows only standard output on success) names why nothing was retired.
cmd_userns_retire() {
  [[ -d /sys/kernel/security/apparmor ]] || { echo "AppArmor is not active here: nothing to retire."; return 0; }
  [[ -f "$USERNS_PROFILE" ]] || { echo "the standard profile $USERNS_PROFILE is not installed: nothing retired." >&2; return 1; }
  local legacy stale=0 pid exe attr
  for legacy in $LEGACY_USERNS_PROFILES; do
    [[ "/etc/apparmor.d/$legacy" != "$USERNS_PROFILE" && -f "/etc/apparmor.d/$legacy" ]] || continue
    for pid in $(pgrep -f "$HOME_DIR/releases/" 2>/dev/null); do
      exe="$(readlink "/proc/$pid/exe" 2>/dev/null || true)"
      case "$exe" in "$HOME_DIR"/releases/*/bin/"$PRODUCT"-workspace|"$HOME_DIR"/releases/*/bin/"$PRODUCT"-agent) ;; *) continue ;; esac
      attr="$(cat "/proc/$pid/attr/current" 2>/dev/null || true)"
      # A profile is named by the path it attaches to: the standard one shows as "<HOME_DIR>/releases/**/bin/<binary> (unconfined)".
      case "$attr" in "$HOME_DIR/releases/**/bin/"*) ;; *) echo "pid $pid ($exe) still runs under '${attr:-no profile}': restart the services first."; stale=1 ;; esac
    done
    [[ $stale == 0 ]] || { echo "not retiring $legacy yet; run userns-retire again after the services restart."; return 0; }
    apparmor_parser -R "/etc/apparmor.d/$legacy" 2>/dev/null || true
    rm -f "/etc/apparmor.d/$legacy" && echo "retired /etc/apparmor.d/$legacy (the standard profile covers it)"
  done
}

# Make the host match its user directory: slots exist, every account has one, and the service sees its slot groups. Safe to run
# on every deploy (nothing changes when it is already right). A new account gets its slot here, so no one is left without.
# Every deploy: what the service creates inside a shared folder stays usable by the slots (a Relay's run folder is made by the
# service with its own group and modes, so a slot could not open runner.py). Only the folder itself gets the default ACL here,
# which is cheap and leaves existing content alone; `shared` does the full recursive pass once. A host that never ran `shared`
# has no shared group and is skipped.
ensure_shared_default_acl() {
  local group="${SLOT_PREFIX}shared" dir
  getent group "$group" >/dev/null || return 0
  for dir in ${SHARED_DIRS:-Workflow Downloads skills subagents tmp}; do
    [[ -d "$DOCS/$dir" ]] || continue
    setfacl -m "g:$group:rwX" "$DOCS/$dir" && setfacl -d -m "g:$group:rwX" "$DOCS/$dir" || echo "warning: could not set the default ACL on $DOCS/$dir" >&2
  done
}

# A slot's Docker is usable only by that slot (owner decision 2026-10-15). What keeps the service account out is the slot's
# runtime folder /run/user/<uid>: systemd-logind creates it 0700, and the service account (a member of every slot group) cannot
# even traverse it, whatever mode the socket inside has. That held only by logind's default; this asserts it on every `ensure`
# (every deploy of a slot host), repairs it, and says so when it had to. The socket is made 0600 when it exists (the daemon
# recreates it on restart, so the folder is the real guard). Idempotent; a slot without a runtime folder is skipped.
ensure_slot_docker_private() {
  local slot uid dir mode acl repaired=0
  while IFS= read -r slot; do
    [[ -n "$slot" ]] || continue
    uid="$(id -u "$slot" 2>/dev/null)" || continue
    dir="/run/user/$uid"
    [[ -d "$dir" ]] || continue
    mode="$(stat -c %a "$dir")"
    acl=""
    command -v getfacl >/dev/null 2>&1 && acl="$(getfacl -p -s "$dir" 2>/dev/null | grep -E '^(user|group|mask):[^:]*:' | grep -v '^user::' | grep -v '^group::' || true)"
    if [[ "$mode" != 700 || -n "$acl" ]]; then
      chmod 0700 "$dir"
      command -v setfacl >/dev/null 2>&1 && setfacl -b "$dir"
      echo "repaired: $dir (slot $slot) was mode $mode${acl:+ with extra ACL entries}; now owner-only"
      repaired=1
    fi
    if [[ -S "$dir/docker.sock" && "$(stat -c %a "$dir/docker.sock")" != 600 ]]; then
      chmod 0600 "$dir/docker.sock"
    fi
  done < <(python3 - "$TABLE" <<'PY'
import json, sys
try:
    for slot in sorted(json.load(open(sys.argv[1])).get("slots", {})):
        print(slot)
except (OSError, ValueError):
    pass
PY
)
  [[ "$repaired" == 0 ]] && echo "slot Docker folders are owner-only (/run/user/<slot uid> 0700, no ACL)"
  return 0
}

# #2803: the periodic path never initializes accounts, changes groups, or restarts
# a user manager. It frees the slots of deleted or disabled accounts (a removed Team agent account, #3501)
# and assigns unassigned canonical users to pre-created slots.
trusted_timer_script() {
  local script="$1" owner mode
  [[ -f "$script" && ! -L "$script" ]] || return 1
  read -r owner mode < <(stat -c '%u %a' "$script")
  [[ "$owner" == 0 && "$mode" =~ ^[0-7]+$ ]] || return 1
  (( (8#$mode & 8#022) == 0 ))
}

cmd_repair_missing() {
  local script="${BASH_SOURCE[0]}"
  trusted_timer_script "$script" || { echo '[TEAM_SLOT] event=repair outcome=refused reason=unsafe_script' >&2; return 1; }
  release_stale_slots
  local users_file
  users_file="$(mktemp -d)/users.json"
  user_directory_json "$users_file"
  python3 - "$users_file" "$TABLE" "$ETC/timer-failures.json" "$script" <<'PY_MISSING'
import json, os, re, subprocess, sys, tempfile
users_path, table, state_path, script = sys.argv[1:]
try:
    users = json.load(open(users_path)).get("users", [])
except FileNotFoundError:
    users = []
assigned = set(json.load(open(table)).get("slots", {}).values())
try:
    failures = json.load(open(state_path))
except FileNotFoundError:
    failures = {}
current = {}
for user in users:
    uid = user.get("id", "")
    if not uid or user.get("disabled") or uid in assigned:
        continue
    if not isinstance(uid, str) or not re.fullmatch(r"[A-Za-z0-9_.-]+", uid):
        uid, reason = "invalid_account", "invalid_id"
    else:
        # A separate shell retains errexit inside cmd_assign; a failure never
        # stops subsequent accounts. Do not emit raw provisioning output.
        result = subprocess.run(["bash", script, "assign", uid], capture_output=True, text=True)
        if result.returncode == 0:
            print(f"[TEAM_SLOT] event=repair account={uid} outcome=ok", flush=True)
            continue
        reason = "slots_full" if "no free slot" in result.stderr else "assignment_failed"
    current[uid] = reason
    if failures.get(uid) != reason:
        print(f"[TEAM_SLOT] event=repair account={uid} outcome=failed reason={reason}", flush=True)
# Root-only state, outside the app tree. A recovery clears suppression so a
# subsequent new failure is visible again. No untrusted error text is stored.
fd, temporary = tempfile.mkstemp(dir=os.path.dirname(state_path), prefix='.timer-failures-')
try:
    with os.fdopen(fd, 'w') as out:
        json.dump(current, out)
    os.replace(temporary, state_path)
finally:
    if os.path.exists(temporary): os.unlink(temporary)
PY_MISSING
  rm -rf "$(dirname "$users_file")"
}

cmd_install_timer() {
  # This script is installed by the operator, never read from an app release.
  [[ "$PRODUCT" =~ ^[a-z][a-z0-9-]*$ ]] || exit 2
  local unit="agentworks-slot-repair-$PRODUCT" script="/usr/local/libexec/agentworks-slot-repair-$PRODUCT.sh"
  trusted_timer_script "$script" || { echo "[TEAM_SLOT] event=timer_install outcome=refused reason=unsafe_script" >&2; return 1; }
  # systemd Environment values are quoted, not shell evaluated.
  python3 - "$PRODUCT" "$HOME_DIR" "$DOCS" "$SERVICE_HOME" "$SLOT_PREFIX" "$SLOT_COUNT" "$unit" "$script" "$STATE_ROOT" <<'PY_UNIT'
import pathlib, sys
product, home, docs, service_home, prefix, count, unit, script, state_root = sys.argv[1:]
def quote(value):
    if any(c in value for c in '\n\r\x00'):
        raise ValueError("invalid unit environment")
    return '"' + value.replace('\\', '\\\\').replace('"', '\\"').replace('%', '%%') + '"'
env = dict(PRODUCT=product, APP_DIR=home, DOCS=docs, SERVICE_HOME=service_home,
           SLOT_PREFIX=prefix, SLOT_COUNT=count, STATE_ROOT=state_root)
body = "[Unit]\nDescription=Repair missing account slots\n[Service]\nType=oneshot\nUser=root\n"
body += ''.join('Environment=' + quote(k+'='+v) + '\n' for k,v in env.items())
body += 'ExecStart=/bin/bash ' + script + ' repair-missing\n'
pathlib.Path('/etc/systemd/system/'+unit+'.service').write_text(body)
pathlib.Path('/etc/systemd/system/'+unit+'.timer').write_text(
    '[Unit]\nDescription=Check for missing account slots\n[Timer]\nOnBootSec=60s\nOnUnitInactiveSec=60s\n[Install]\nWantedBy=timers.target\n')
PY_UNIT
  chmod 0644 "/etc/systemd/system/$unit.service" "/etc/systemd/system/$unit.timer"
  systemctl daemon-reload
  systemctl enable --now "$unit.timer"
  # The server imports its user directory into the state database only once the installed repair copy reads it
  # from there (#3156); an older copy would find no users.json afterwards and stop assigning slots.
  if grep -q 'user_directory_json' "$script"; then
    printf '{"user_directory":"server-state"}\n' > "$ETC/slot-repair.json"
    chmod 0644 "$ETC/slot-repair.json"
    echo "[TEAM_SLOT] event=timer_install user_directory=server-state"
  else
    rm -f "$ETC/slot-repair.json"
  fi
  echo "[TEAM_SLOT] event=timer_install outcome=ok"
}

# A slot whose account is gone or disabled (a deleted person, a retired Team account) is freed, and a user tree
# still carrying a slot group it no longer holds goes back to the service group, closed to every slot: otherwise
# the next account given that slot could read the old files. Files are kept, never deleted.
release_stale_slots() {
  local stale user_id users_file
  users_file="$(mktemp -d)/users.json"
  user_directory_json "$users_file"
  stale="$(python3 - "$TABLE" "$users_file" <<'PY_STALE'
import json, sys
slots = json.load(open(sys.argv[1])).get("slots", {})
try:
    users = {u.get("id"): u for u in json.load(open(sys.argv[2])).get("users", [])}
except FileNotFoundError:
    sys.exit(0)  # no directory yet: release nothing
if not users:
    sys.exit(0)  # an empty read is never "everyone left": release nothing
for user in sorted(set(slots.values())):
    if user not in users or users[user].get("disabled"):
        print(user)
PY_STALE
)"
  rm -rf "$(dirname "$users_file")"
  for user_id in $stale; do
    echo "[TEAM_SLOT] event=release account=$user_id reason=account_gone"
    cmd_release "$user_id" >/dev/null
  done
  [[ -d "$DOCS/_users" ]] || return 0
  local tree group holder
  for tree in "$DOCS/_users"/*/; do
    # An empty _users (a fresh install) leaves the pattern itself, and stat on it stopped the deploy (#4954).
    [[ -d "$tree" ]] || continue
    tree="${tree%/}"
    group="$(stat -c %G "$tree")"
    [[ "$group" =~ ^${SLOT_PREFIX}[0-9]{2,3}$ ]] || continue
    holder="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get("slots",{}).get(sys.argv[2],""))' "$TABLE" "$group")"
    [[ "$holder" == "$(basename "$tree")" ]] && continue
    echo "[TEAM_SLOT] event=close_tree account=$(basename "$tree") slot=$group"
    chgrp -R "$PRODUCT" "$tree"
    chmod -R o-rwx "$tree"
  done
}

slots_already_initialized() {
  [[ "${SLOT_FULL_SYNC:-0}" != 1 && "$SLOT_LIMITS_CHANGED" == 0 ]] || return 1
  [[ -f "$TABLE" && -x "$LIBEXEC/slotctl" && -f "$SLOTCTL_CONFIG" && -f "$SUDOERS" ]] || return 1
  local first last
  first="$(slot_name 1)"
  last="$(slot_name "$SLOT_COUNT")"
  id "$first" >/dev/null 2>&1 && id "$last" >/dev/null 2>&1 || return 1
  id -nG "$PRODUCT" | tr ' ' '\n' | grep -qx "$last" || return 1
  getent group "${SLOT_PREFIX}shared" >/dev/null 2>&1 || return 1
  return 0
}

cmd_ensure() {
  local fast=0
  if slots_already_initialized; then
    fast=1
    ensure_slot_traversal
  else
    # init is idempotent and is what installs the sudo rule and the launcher config: run it whenever anything is missing
    # (fresh host, higher SLOT_COUNT, changed limits, or SLOT_FULL_SYNC=1).
    cmd_init
  fi
  local ids user_id users_file
  users_file="$(mktemp -d)/users.json"
  user_directory_json "$users_file"
  ids="$(python3 - "$users_file" "$TABLE" "$fast" <<'PY'
import json, sys
users_path, table_path, fast = sys.argv[1], sys.argv[2], sys.argv[3] == "1"
try:
    users = json.load(open(users_path)).get("users", [])
except FileNotFoundError:
    users = []
assigned = set()
if fast:
    try:
        assigned = set(json.load(open(table_path)).get("slots", {}).values())
    except (OSError, ValueError):
        assigned = set()
for user in users:
    uid = user.get("id")
    if uid and not user.get("disabled") and uid not in assigned:
        print(uid)
PY
)"
  rm -rf "$(dirname "$users_file")"
  release_stale_slots
  for user_id in $ids; do cmd_assign "$user_id"; done
  if [[ "$fast" == 1 && -z "$ids" ]]; then
    echo "[TEAM_SLOT] product=$PRODUCT mode=fast assigned=0 (existing slots unchanged)"
  fi
  # A systemd user manager gives its services the groups it had when it started: a service restart alone never picks up
  # slot groups added by usermod (PLAT-650). Restart the manager once when it lacks them; its enabled services come back.
  local uid manager_pid gid
  uid="$(id -u "$PRODUCT")"
  # The last slot's group: slots added by a higher SLOT_COUNT are missing even when slot 1's group is present.
  gid="$(getent group "$(slot_name "$SLOT_COUNT")" | cut -d: -f3)"
  manager_pid="$(systemctl show "user@$uid.service" -p MainPID --value 2>/dev/null || echo 0)"
  if [[ "$manager_pid" != 0 && -n "$manager_pid" ]] && ! grep -E '^Groups:' "/proc/$manager_pid/status" | tr -s '[:space:]' '\n' | grep -qx "$gid"; then
    echo "The service account's user manager lacks the slot groups: restarting it (the product's services come back with it)."
    systemctl restart "user@$uid.service"
    sleep 5
  fi
  ensure_shared_default_acl
  ensure_slot_docker_private
  echo "Every account in the user directory has a slot."
}

# Install the matching pair after activation: before the first release with
# this helper, current/bin cannot supply it. This operation touches binaries
# only, never slot assignments, journals, directory permissions or ACLs.
cmd_native_session() {
  local source_dir
  # install-native-session passes root-checked copies here; run by hand it is the active release's bin/.
  source_dir="$(readlink -f "${NATIVE_SOURCE_DIR:-$HOME_DIR/current/bin}")"
  [[ -x "$source_dir/slotctl" && -x "$source_dir/native-session" ]] || { echo "The active release lacks its native session helper." >&2; exit 1; }
  sync_native_owners
  install -o root -g root -m 0755 "$source_dir/native-session" "$LIBEXEC/native-session"
  install -o root -g root -m 0755 "$source_dir/slotctl" "$LIBEXEC/slotctl"
}

case "${1:-}" in
  ensure) cmd_ensure ;;
  repair-missing) cmd_repair_missing ;;
  install-timer) cmd_install_timer ;;
  native-session) cmd_native_session ;;
  userns) shift; cmd_userns "$@" ;;
  userns-retire) shift; cmd_userns_retire "$@" ;;
  init) cmd_init ;;
  shared) cmd_shared ;;
  docker) shift; cmd_docker "$@" ;;
  docker-on-demand) cmd_docker_on_demand ;;
  assign) shift; cmd_assign "$@" ;;
  adduser) shift; cmd_adduser "$@" ;;
  release) shift; cmd_release "$@" ;;
  status) cmd_status ;;
  *) echo "usage: provision-slots.sh init | ensure | native-session | userns [--print] | userns-retire | shared | docker [slotNN ...] | docker-on-demand | adduser <email> [role] [products] [teams] | assign <user-id> [slot] | release <user-id> | status" >&2; exit 2 ;;
esac
