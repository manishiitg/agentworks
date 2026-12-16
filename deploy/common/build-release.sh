#!/usr/bin/env bash
# Build a whole release ONCE (PLAT-426); every server then only copies and activates it.
#
#   build-release.sh --source mcp-agent-builder-go <url> <sha> \
#                    [--arch amd64|arm64] [--builds-dir /srv/_builds] [--keep 1] [--force]
#   build-release.sh --prune-only [--builds-dir /srv/_builds] [--keep 1]     (removes old builds, builds nothing)
#
# Runs on a native Linux x86_64 or aarch64 build host, as root by default: set BUILD_AS=<user> to drop to an unprivileged account that
# owns the builds dir. It
#   1. takes a lock, and returns the existing build when one already holds exactly this revision (unless --force);
#   2. fetches the repository (mcpagent/ and multi-llm-provider-go/ are folders in it) at the given full commit id into a scratch folder under <builds-dir>/.work;
#   3. builds into <builds-dir>/<builder-sha8>-<utc timestamp>/ : bin/ (agent with cgo native STT and bin/lib, workspace, gateway,
#      browser, landlock runner, slotctl, slottmux, mcpbridge, workspace-security.test), frontend/, static/, downloads/ (AgentWorks
#      CLI for four targets), packages/, source/ (the repository without .git), SOURCE_REVISIONS and manifest.json (revisions, arch,
#      glibc, build time, sha256 of every file; deploy/common/release_manifest.py);
#   4. prunes old builds: all but the newest --keep (default 1; the products keep their own previous releases for rollback), never one younger than
#      15 minutes (an activation may still be copying from it), never one pinned with `./deploy.sh pin`. deploy.sh also prunes after every successful deploy.
# Product-specific parts (runtime-config.js, brand, MCP catalog, binary names, version.json) are added by each target's activation,
# so the one build serves every product. The last output lines are BUILD_NAME=<name> and BUILD_DIR=<path>.
set -euo pipefail
umask 022

case "$(uname -sm)" in
  'Linux x86_64') NATIVE_BUILD_ARCH=amd64 ;;
  'Linux aarch64') NATIVE_BUILD_ARCH=arm64 ;;
  *) echo 'Builds run on Linux x86_64 or aarch64 only.' >&2; exit 1 ;;
esac
BUILD_ARCH="${BUILD_ARCH:-$NATIVE_BUILD_ARCH}"

BUILDS="${BUILDS_DIR:-/srv/_builds}"
KEEP=1
FORCE=0
INNER=0
PRUNE_ONLY=0
WORK=""
NAME=""
STARTED="$(date +%s)"
declare -A URL REV
ORDER=(mcp-agent-builder-go)
while [[ $# -gt 0 ]]; do
  case "$1" in
    --arch) BUILD_ARCH="$2"; shift 2 ;;
    --inner) INNER=1; shift ;;
    --work) WORK="$2"; shift 2 ;;
    --name) NAME="$2"; shift 2 ;;
    --started) STARTED="$2"; shift 2 ;;
    --builds-dir) BUILDS="$2"; shift 2 ;;
    --keep) KEEP="$2"; shift 2 ;;
    --force) FORCE=1; shift ;;
    --prune-only) PRUNE_ONLY=1; shift ;;
    --source) URL[$2]="$3"; REV[$2]="$4"; shift 4 ;;
    *) echo "Unknown argument: $1" >&2; exit 2 ;;
  esac
done
[[ "$BUILD_ARCH" == "$NATIVE_BUILD_ARCH" ]] || {
  echo "A $BUILD_ARCH release needs a native $BUILD_ARCH Linux host (this host is $NATIVE_BUILD_ARCH)." >&2
  exit 1
}
export BUILD_ARCH
# Keep the newest $KEEP builds; never remove a pinned one or one younger than 15 minutes (an activation or a shipment to server A may still be reading it);
# clear stale scratch folders.
prune_builds() {
python3 - "$BUILDS" "$KEEP" <<'PY'
import re, shutil, sys, time
from pathlib import Path
root, keep = Path(sys.argv[1]), int(sys.argv[2])
# A pinned build (marker file in <builds>/.pinned/, `./deploy.sh pin <build>`) is a known-good one to deploy later: while
# pinned it is never removed and does not count toward the newest $KEEP.
# A pin lasts 3 days: forgotten pins kept 29 builds (~20 GB) and helped fill the disk.
pinned = set()
for marker in (root / ".pinned").glob("*") if (root / ".pinned").is_dir() else ():
    if time.time() - marker.stat().st_mtime > 3 * 86400:
        print(f"pin expired: {marker.name}")
        marker.unlink()
    else:
        pinned.add(marker.name)
builds = sorted((d for d in root.iterdir() if re.fullmatch(r"[0-9a-f]{8}(?:-arm64)?-\d{14}", d.name) and (d / "manifest.json").is_file() and d.name not in pinned), key=lambda d: d.name.rsplit("-", 1)[1], reverse=True)
for arm64 in (False, True):
    architecture_builds = [d for d in builds if ("-arm64-" in d.name) == arm64]
    for old in architecture_builds[keep:]:
        if time.time() - (old / "manifest.json").stat().st_mtime > 900:
            print(f"pruning old build {old.name}")
            shutil.rmtree(old)
for stale in list(root.glob("*.partial")) + list((root / ".work").glob("*")):
    if time.time() - stale.stat().st_mtime > 86400:
        shutil.rmtree(stale, ignore_errors=True)
PY
}
if [[ "$PRUNE_ONLY" == 1 ]]; then
  prune_builds
  exit 0
fi
for repo in "${ORDER[@]}"; do
  [[ -n "${URL[$repo]:-}" && "${REV[$repo]:-}" =~ ^[0-9a-f]{40}$ ]] || { echo "--source $repo <url> <40-hex sha> is required" >&2; exit 2; }
done
SELF="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)/$(basename -- "${BASH_SOURCE[0]}")"
PASS=(--arch "$BUILD_ARCH" --builds-dir "$BUILDS" --keep "$KEEP" --started "$STARTED")
[[ "$FORCE" == 1 ]] && PASS+=(--force)
for repo in "${ORDER[@]}"; do PASS+=(--source "$repo" "${URL[$repo]}" "${REV[$repo]}"); done

# #3035: check the actual build filesystem before downloads or compilation.
# Embedded in both standalone launchers: neither has a source checkout yet.
check_build_disk() {
python3 - "$BUILDS" <<'DISK_CHECK'
import math, os, shutil, sys
minimum = os.environ.get("BUILD_DISK_MIN_FREE_GIB", "10")
try:
    minimum = float(minimum)
    if not math.isfinite(minimum) or minimum < 0:
        raise ValueError()
except ValueError:
    print("[DISK_CHECK] event=refused reason=invalid_minimum BUILD_DISK_MIN_FREE_GIB must be a nonnegative number", file=sys.stderr)
    raise SystemExit(2)
if "BUILD_DISK_MIN_FREE_GIB" in os.environ:
    print(f"[DISK_CHECK] event=operator_override minimum_free_gib={minimum:g}", file=sys.stderr)
try:
    usage = shutil.disk_usage(sys.argv[1])
except OSError as exc:
    print(f"[DISK_CHECK] event=refused reason=check_failed error={exc}", file=sys.stderr)
    raise SystemExit(2)
free_gib = usage.free / (1024 ** 3)
percent = math.ceil(100 * usage.used / max(1, usage.used + usage.free))
print(f"[DISK_CHECK] used_percent={percent} free_gib={free_gib:.2f}", file=sys.stderr)
if percent >= 85:
    print("WARNING: build disk is at least 85% full. Cleanup is needed.", file=sys.stderr)
if usage.free < minimum * 1024 ** 3:
    print(f"Build not started: less than {minimum:g} GiB free on the build disk. Free space and retry.", file=sys.stderr)
    raise SystemExit(2)
DISK_CHECK
}

if [[ "$INNER" == 0 ]]; then
  # ---- outer: lock, reuse, toolchain, fetch, then hand over to the script inside the fetched checkout --------------------------
  if [[ "$(id -u)" == 0 && -n "${BUILD_AS:-}" ]]; then
    install -d -m 0755 -o "$BUILD_AS" "$BUILDS"
    exec runuser -u "$BUILD_AS" -- env BUILD_AS= bash "$SELF" "${PASS[@]}"
  fi
  install -d -m 0755 "$BUILDS"
  exec 9>"$BUILDS/.lock"
  flock -w 3600 9 || { echo "Another build has held $BUILDS/.lock for an hour" >&2; exit 1; }

  existing=""
  if [[ "$FORCE" == 0 ]]; then
    existing="$(python3 - "$BUILDS" "${REV[mcp-agent-builder-go]}" "$(uname -m)" <<'PY'
import json, sys
from pathlib import Path
root, sha, arch = sys.argv[1:]
want = {"mcp-agent-builder-go": sha}
for manifest in sorted(Path(root).glob("*/manifest.json"), reverse=True):
    try:
        data = json.loads(manifest.read_text())
        if data.get("revisions") == want and data.get("arch") == arch:
            print(manifest.parent.name)
            break
    except ValueError:
        pass
PY
)"
  fi
  if [[ -n "$existing" ]]; then
    echo "Reusing build $existing (same revision)"
    echo "BUILD_NAME=$existing"
    echo "BUILD_DIR=$BUILDS/$existing"
    exit 0
  fi

  check_build_disk

  export PATH="$BUILDS/.toolchain/go/bin:$HOME/.local/go/bin:/usr/local/go/bin:$PATH"
  if ! command -v go >/dev/null; then
    echo "Installing the pinned Go toolchain into $BUILDS/.toolchain"
    install -d -m 0755 "$BUILDS/.toolchain"
    tmp="$(mktemp -d "$BUILDS/.toolchain/dl.XXXXXX")"
    curl --fail --location --silent --show-error https://go.dev/dl/go1.27.1.linux-$BUILD_ARCH.tar.gz -o "$tmp/go.tar.gz"
    curl --fail --location --silent --show-error 'https://go.dev/dl/?mode=json&include=all' -o "$tmp/go-releases.json"
    python3 - "$tmp" "$BUILD_ARCH" <<'PY'
import hashlib, json, pathlib, sys
p = pathlib.Path(sys.argv[1])
expected = next(f['sha256'] for v in json.loads((p/'go-releases.json').read_text()) for f in v['files'] if f['filename'] == f'go1.27.1.linux-{sys.argv[2]}.tar.gz')
assert hashlib.sha256((p/'go.tar.gz').read_bytes()).hexdigest() == expected, 'Go checksum mismatch'
PY
    tar -xzf "$tmp/go.tar.gz" -C "$BUILDS/.toolchain"
    rm -rf "$tmp"
  fi

  arch_suffix=""; [[ "$BUILD_ARCH" != arm64 ]] || arch_suffix=-arm64
  NAME="${REV[mcp-agent-builder-go]:0:8}$arch_suffix-$(date -u +%Y%m%d%H%M%S)"
  WORK="$BUILDS/.work/$NAME"
  rm -rf "$WORK"; mkdir -p "$WORK/source"
  trap 'rm -rf "$WORK"' EXIT
  for repo in "${ORDER[@]}"; do
    echo "Fetching $repo at ${REV[$repo]:0:10}"
    dir="$WORK/source/$repo"
    git init -q "$dir"
    git -C "$dir" remote add origin "${URL[$repo]}"
    GIT_TERMINAL_PROMPT=0 git -C "$dir" -c protocol.file.allow=always fetch -q --depth 1 origin "${REV[$repo]}" \
      || GIT_TERMINAL_PROMPT=0 git -C "$dir" -c protocol.file.allow=always fetch -q origin
    git -C "$dir" -c advice.detachedHead=false checkout -q --detach "${REV[$repo]}"
    [[ "$(git -C "$dir" rev-parse HEAD)" == "${REV[$repo]}" ]] || { echo "$repo: checked out the wrong commit" >&2; exit 1; }
  done
  # Not exec: the trap must still remove the scratch folder, and the lock (fd 9) stays held by this shell.
  bash "$WORK/source/mcp-agent-builder-go/deploy/common/build-release.sh" --inner --work "$WORK" --name "$NAME" "${PASS[@]}"
  exit $?
fi

# ---- inner: the build itself, from the checkout the outer step fetched ------------------------------------------------------------
[[ -n "$WORK" && -n "$NAME" ]] || { echo "--inner needs --work and --name" >&2; exit 2; }
WORKSPACE_ROOT="$WORK/source"
REPO_ROOT="$WORKSPACE_ROOT/mcp-agent-builder-go"
OUT="$BUILDS/$NAME.partial"
JOBS="${BUILD_JOBS:-$(nproc)}"
export PATH="$BUILDS/.toolchain/go/bin:$HOME/.local/go/bin:/usr/local/go/bin:$PATH"
export GOMAXPROCS="$JOBS" GOFLAGS="-p=$JOBS -modcacherw" NODE_OPTIONS=--max-old-space-size=4096
# Build caches persist between builds (a cold build recompiled and re-downloaded everything, ~9 minutes) but each has a hard cap.
# GOCACHE is LRU-trimmed oldest-first (24 GiB -> 18 GiB) instead of wiped to 0 bytes so hot objects survive;
# GOMODCACHE (8 GB) and npm_config_cache (4 GB) keep hard caps. Uncapped, the Go cache grew to 68 GB on a build host.
trim_gocache() { # dir max_mib target_mib
python3 - "$1" "$2" "$3" <<'GOCACHE_TRIM'
import os, sys

cache_dir = sys.argv[1]
max_bytes = int(float(sys.argv[2]) * 1024 * 1024)
target_bytes = int(float(sys.argv[3]) * 1024 * 1024)
if target_bytes > max_bytes:
    target_bytes = max_bytes
if not os.path.isdir(cache_dir):
    raise SystemExit(0)

entries = []
total = 0

def scan(path, is_root=False):
    global total
    try:
        with os.scandir(path) as it:
            for entry in it:
                if is_root and entry.name in ("README", "trim.txt"):
                    continue
                try:
                    if entry.is_dir(follow_symlinks=False):
                        scan(entry.path, False)
                    elif entry.is_file(follow_symlinks=False):
                        st = entry.stat(follow_symlinks=False)
                        last_used = max(st.st_mtime, st.st_atime)
                        entries.append((last_used, st.st_mtime, st.st_size, entry.path))
                        total += st.st_size
                except OSError:
                    pass
    except OSError:
        pass

scan(cache_dir, True)
if total <= max_bytes:
    raise SystemExit(0)

entries.sort(key=lambda item: (item[0], item[1]))
before = total
removed = 0
for _, _, size, path in entries:
    if total <= target_bytes:
        break
    try:
        os.unlink(path)
        total -= size
        removed += 1
    except OSError:
        pass

gib = 1024 ** 3
print(
    f"[GOCACHE_TRIM] dir={os.path.basename(cache_dir)} "
    f"before_gib={before / gib:.2f} after_gib={total / gib:.2f} removed={removed}",
    file=sys.stderr,
)
GOCACHE_TRIM
}

CACHE="$BUILDS/.cache"
export GOCACHE="$CACHE/go-build" GOMODCACHE="$CACHE/gomod" npm_config_cache="$CACHE/npm"
mkdir -p "$GOCACHE" "$GOMODCACHE" "$npm_config_cache"
trim_gocache "$GOCACHE" "${BUILD_GOCACHE_MAX_MIB:-24576}" "${BUILD_GOCACHE_TARGET_MIB:-18432}"
for capped in "$GOMODCACHE:8" "$npm_config_cache:4"; do
  dir="${capped%:*}" cap_gb="${capped##*:}"
  if [[ -d "$dir" ]] && (( $(du -sk "$dir" | cut -f1) > cap_gb * 1024 * 1024 )); then
    echo "Build cache $dir is over ${cap_gb} GB; wiping it"
    chmod -R u+w "$dir" 2>/dev/null || true
    rm -rf "$dir"
  fi
done
mkdir -p "$GOCACHE" "$GOMODCACHE" "$npm_config_cache"
for command in git go gcc npm node python3 file sha256sum; do command -v "$command" >/dev/null || { echo "Missing $command" >&2; exit 1; }; done
rm -rf "$OUT"
mkdir -p "$OUT/bin" "$OUT/frontend" "$OUT/static" "$OUT/downloads" "$OUT/packages"
trap 'rm -rf "$WORK" "$OUT"' EXIT
step() { echo "==> [$NAME] $* ($(( $(date +%s) - STARTED ))s)"; }

# Build exactly this checkout, resolving the in-repo library modules from a scratch go.work rather than any checked-in one.
DEPLOY_GOWORK="$OUT/go.work"
(cd "$OUT" && go work init "$REPO_ROOT/agent_go" "$REPO_ROOT/workspace" "$REPO_ROOT/mcpagent" "$REPO_ROOT/multi-llm-provider-go")
{
  for repo in "${ORDER[@]}"; do printf '%s=%s\n' "$repo" "${REV[$repo]}"; done
} > "$OUT/SOURCE_REVISIONS"

step "Saving the source (no .git, dependency or build folders)"
for repo in "${ORDER[@]}"; do
  mkdir -p "$OUT/source/$repo"
  tar -C "$WORKSPACE_ROOT/$repo" --exclude=.git --exclude=node_modules --exclude=dist -cf - . | tar -C "$OUT/source/$repo" -xf -
done

gobuild() { # gobuild OUTPUT PACKAGE [GOOS GOARCH CGO]
  (cd "$WORKSPACE_ROOT" && GOWORK="$DEPLOY_GOWORK" GOOS="${3:-linux}" GOARCH="${4:-$BUILD_ARCH}" CGO_ENABLED="${5:-0}" go build -o "$1" "$2")
}

# The server binaries, the CLI downloads and the website write to separate folders (bin/, downloads/, frontend/ static/ packages/)
# and the agent embeds none of the files the website build writes, so the three run at the same time. Each part logs to its own
# file, printed in order once all three have finished. (Bodies are not indented: one holds a multi-line python -c string.)
build_binaries() {
step "Building binaries (native linux/$BUILD_ARCH, cgo agent with sherpa-onnx)"
# The agent links sherpa-onnx (voice/STT) with cgo and an $ORIGIN/lib rpath; the libraries are staged in bin/lib beside it.
bash "$REPO_ROOT/deploy/aws-ec2/build/build-linux-agent.sh" "$OUT" "$REPO_ROOT/agent_go" "$WORKSPACE_ROOT"
mv "$OUT/bin/video-studio-agent" "$OUT/bin/agent"
gobuild "$OUT/bin/workspace" "$REPO_ROOT/workspace"
gobuild "$OUT/bin/browser" "$REPO_ROOT/workspace/cmd/shared-browser"
# Literal filename: workspace/security/landlock_policy.go resolves its sandbox launcher by this exact name for every product.
gobuild "$OUT/bin/video-studio-landlock-runner" "$REPO_ROOT/workspace/cmd/landlock-runner"
(cd "$WORKSPACE_ROOT" && GOWORK="$DEPLOY_GOWORK" GOOS=linux GOARCH="$BUILD_ARCH" CGO_ENABLED=0 go test -c -o "$OUT/bin/workspace-security.test" "$REPO_ROOT/workspace/security")
# Per-user accounts: slotctl and slottmux (deploy/common/slots.sh, shared with both activation scripts).
source "$REPO_ROOT/deploy/common/slots.sh"
slots_build "$WORKSPACE_ROOT" "$DEPLOY_GOWORK" "$REPO_ROOT" "$OUT"
gobuild "$OUT/bin/mcpbridge" "$REPO_ROOT/mcpagent/cmd/mcpbridge"
gobuild "$OUT/bin/gateway" "$REPO_ROOT/deploy/aws-ec2/server/auth-gateway.go"
# Include Vault in the same manifest-verified build. A prebuilt activation never
# compiles this service or creates its installer on the deployment host.
source "$REPO_ROOT/deploy/common/vault.sh"
vault_build "$REPO_ROOT" "$OUT"
install -m 0755 "$REPO_ROOT/deploy/aws-ec2/server/update-coding-clis.sh" "$OUT/bin/update-coding-clis"
step "Binaries built"

}

build_cli_downloads() {
step "Building AgentWorks CLI downloads"
# shellcheck source=deploy/common/cli-build-id.sh
source "$REPO_ROOT/deploy/common/cli-build-id.sh"
cli_build="$(cli_build_id "$REPO_ROOT" "$WORKSPACE_ROOT" "$DEPLOY_GOWORK")"
cli_epoch="$(python3 -c 'import json, re, sys
e = json.load(open(sys.argv[1])).get("compat_epoch", "")
if not isinstance(e, str) or not re.fullmatch(r"[A-Za-z0-9._-]{0,63}", e): sys.exit("deploy/cli-release.json: compat_epoch must be letters, digits, . _ - and under 64 characters")
print(e)' "$REPO_ROOT/deploy/cli-release.json")"
local cli_key="" cli_cached=""
if [[ -n "$cli_build" ]]; then
  cli_key="$(printf '%s\n%s\n%s\n%s\n' "$cli_build" "$cli_epoch" "$(go env GOVERSION)" "${GH_BUILDS_REPO:-manishiitg/agentworks-builds}" | sha256sum | cut -c1-32)"
  cli_cached="$CACHE/cli-downloads/$cli_key"
fi
if [[ "${BUILD_CLI_CACHE:-1}" != 0 && -n "$cli_cached" && -f "$cli_cached/.published" && -d "$cli_cached/downloads" ]]; then
  step "Reusing CLI downloads built from the same CLI sources ($cli_build)"
  mkdir -p "$OUT/downloads"
  cp -R "$cli_cached/downloads/." "$OUT/downloads/"
  touch "$cli_cached/.published"
  touch "$WORK/cli-downloads-reused"
  step "CLI downloads ready (cached)"
  return 0
fi
cli_built_at="$(date +%s)"
mkdir -p "$OUT/downloads"; printf '%s' "$cli_build" > "$OUT/downloads/cli-build.txt"; printf '%s' "$cli_built_at" > "$OUT/downloads/cli-built-at.txt"
for target in darwin-arm64 darwin-amd64 linux-amd64 linux-arm64 windows-amd64 windows-arm64; do
  os="${target%-*}"; arch="${target#*-}"; name="agentworks-$target"; [[ "$os" != windows ]] || name="$name.exe"
  (cd "$WORKSPACE_ROOT" && GOWORK="$DEPLOY_GOWORK" GOOS="$os" GOARCH="$arch" CGO_ENABLED=0 go build -ldflags "-s -w -X main.cliVersion=${REV[mcp-agent-builder-go]} -X main.cliBuild=$cli_build -X main.cliCompatEpoch=$cli_epoch -X main.cliBuiltAt=$cli_built_at" -o "$OUT/downloads/$name" "$REPO_ROOT/agent_go/cmd/agentworks")
  [[ "$os" == windows ]] || chmod +x "$OUT/downloads/$name"
  (cd "$OUT/downloads" && sha256sum "$name" > "$name.sha256" && sha256sum -c "$name.sha256")
  gzip -n -9 -c "$OUT/downloads/$name" > "$OUT/downloads/$name.gz"
  case "$target" in darwin-*) expected=Mach-O ;; linux-*) expected=ELF ;; windows-*) expected=PE32 ;; esac
  actual="$(file -b "$OUT/downloads/$name")"
  [[ "$actual" == *"$expected"* ]] || { echo "Invalid $name binary: $actual" >&2; exit 1; }
done
# Each built executable has stamped build metadata, so pin downloads to this
# exact build, including forced rebuilds. CLI releases outlive server bundles.
printf 'https://github.com/%s/releases/download/cli-%s\n' "${GH_BUILDS_REPO:-manishiitg/agentworks-builds}" "$NAME" > "$OUT/downloads/cli-download-base.txt"
(cd "$OUT/downloads" && sha256sum agentworks-*.gz > cli-archives.sha256)
install -m 0644 "$REPO_ROOT/scripts/install-agentworks-cli.sh" "$OUT/downloads/install-agentworks.sh"
install -m 0644 "$REPO_ROOT/scripts/install-agentworks-cli.ps1" "$OUT/downloads/install-agentworks.ps1"
# The CLI compatibility epoch (deploy/cli-release.json); the deploy turns it into version.json.
install -m 0644 "$REPO_ROOT/deploy/cli-release.json" "$OUT/downloads/cli-release.json"
bash -n "$OUT/downloads/install-agentworks.sh"
if [[ -n "$cli_cached" ]]; then
  printf '%s' "$cli_cached" > "$WORK/cli-downloads-cache-dir"
fi
step "CLI downloads built"

}

build_frontend() {
# The website is the slowest part (~90s more than the binaries) and most deploys do not change it. Its output is kept by the
# Git trees it reads (frontend/, the two agent_go static folders it writes into, this script) and the Node version, and
# reused when they are the same. BUILD_FRONTEND_CACHE=0 always builds.
local key="" cached="" trees=""
# Hash tracked frontend + static inputs, excluding frontend/src/version.ts (auto-bumped on every
# commit by pre-commit) and unit test files (not bundled by Vite). agent_go/cmd/server/static is
# generated at build time (report-preview.js) and usually untracked; git ls-tree handles missing
# paths without failing.
if trees="$(cd "$REPO_ROOT" && {
  git ls-tree -r HEAD -- frontend agent_go/static agent_go/cmd/server/static \
    | grep -Ev $'\t(frontend/src/version\\.ts|frontend/.*\\.(test|spec)\\.(ts|tsx|js|jsx))$'
  git rev-parse --verify -q HEAD:deploy/common/build-release.sh
})" && [[ -n "$trees" ]]; then
  key="$(printf '%s\n%s\n' "$trees" "$(node --version)" | sha256sum | cut -c1-32)"
fi
cached="$CACHE/frontend/${key:-none}"
if [[ "${BUILD_FRONTEND_CACHE:-1}" != 0 && -n "$key" && -f "$cached/.complete" ]]; then
  step "Reusing the website built from the same sources ($key)"
  cp -R "$cached/frontend/." "$OUT/frontend/"
  cp -R "$cached/static/." "$OUT/static/"
  touch "$cached/.complete"
else
if [[ -z "$key" ]]; then
  step "Building frontend (cache disabled: failed to compute source key)"
else
  step "Building frontend (cache miss $key)"
fi
local lock_hash="" node_ver="" nm_root="$CACHE/node_modules" nm_entry="" nm_ready="" nm_cached=""
if [[ "${BUILD_FRONTEND_CACHE:-1}" != 0 && -f "$REPO_ROOT/frontend/package-lock.json" ]]; then
  mkdir -p "$nm_root"
  lock_hash="$(sha256sum "$REPO_ROOT/frontend/package-lock.json" | awk '{print $1}')"
  node_ver="$(node -v)"
  nm_entry="$nm_root/$lock_hash"
  nm_ready="$nm_entry/.verify-ready"
  nm_cached="$nm_entry/node_modules"
  if [[ ! -f "$nm_ready" || ! -d "$nm_cached" || "$(cat "$nm_ready" 2>/dev/null || true)" != "$node_ver" ]]; then
    (
      flock -w 300 7 || exit 1
      if [[ ! -f "$nm_ready" || ! -d "$nm_cached" || "$(cat "$nm_ready" 2>/dev/null || true)" != "$node_ver" ]]; then
        step "node_modules cache miss (${lock_hash:0:12}), populating"
        stage="$nm_root/.stage-${lock_hash:0:12}-$$"
        rm -rf "$stage" && mkdir -p "$stage"
        cp "$REPO_ROOT/frontend/package.json" "$REPO_ROOT/frontend/package-lock.json" "$stage/"
        (cd "$stage" && npm ci --no-audit --no-fund)
        printf '%s\n' "$node_ver" > "$stage/.verify-ready"
        rm -rf "$nm_entry" && mv "$stage" "$nm_entry"
      fi
    ) 7>"$nm_root/.lock"
  else
    step "Reusing cached node_modules (${lock_hash:0:12})"
  fi
  rm -rf "$REPO_ROOT/frontend/node_modules"
  mkdir -p "$REPO_ROOT/frontend/node_modules"
  python3 - "$nm_cached" "$REPO_ROOT/frontend/node_modules" <<'NM_LINK'
import os, sys
src, dst = sys.argv[1], sys.argv[2]
skip = {".tmp", ".vite", ".vite-temp", ".cache", ".verify-ready"}
with os.scandir(src) as it:
    for entry in it:
        if entry.name not in skip:
            os.symlink(entry.path, os.path.join(dst, entry.name))
NM_LINK
else
  (cd "$REPO_ROOT/frontend" && npm ci)
fi
(cd "$REPO_ROOT/frontend" && VITE_API_BASE_URL='' VITE_WORKSPACE_API_URL=/api/wp npm run build)
cp -R "$REPO_ROOT/frontend/dist/." "$OUT/frontend/"
# The frontend build writes report-preview.js here, into the checkout, never into dist; the agent serves it from ./static/.
cp -R "$REPO_ROOT/agent_go/cmd/server/static/." "$OUT/static/"
if [[ -n "$key" ]]; then
rm -rf "$cached.partial"; mkdir -p "$cached.partial"
cp -R "$OUT/frontend" "$OUT/static" "$cached.partial/" && touch "$cached.partial/.complete" && rm -rf "$cached" && mv "$cached.partial" "$cached"
# Keep the five most recently used websites.
ls -1dt "$CACHE/frontend"/*/ 2>/dev/null | tail -n +6 | xargs -r rm -rf
fi
fi
node "$REPO_ROOT/frontend/scripts/check-release-assets.mjs" "$OUT/frontend"
python3 "$REPO_ROOT/scripts/build-playwright-packages.py" "$OUT/packages" >/dev/null
step "Website ready"

}

declare -A part_pid=()
for part in binaries cli_downloads frontend; do
  "build_$part" > "$WORK/part-$part.log" 2>&1 &
  part_pid[$part]=$!
done
failed=()
for part in binaries cli_downloads frontend; do wait "${part_pid[$part]}" || failed+=("$part"); done
for part in binaries cli_downloads frontend; do cat "$WORK/part-$part.log"; done
step "Binaries, CLI downloads and website built"
(( ${#failed[@]} == 0 )) || { echo "Build failed in: ${failed[*]} (its log is above)" >&2; exit 1; }

# A binary that cannot find a shared library must never be announced as a build.
missing="$(LD_LIBRARY_PATH="$OUT/bin/lib" ldd "$OUT/bin/agent" | grep 'not found' || true)"
[[ -z "$missing" ]] || { echo "agent has unresolved libraries: $missing" >&2; exit 1; }
rm -f "$OUT/go.work" "$OUT/go.work.sum"

chmod -R u+rwX,go+rX,go-w "$OUT"

step "Writing manifest.json"
elapsed=$(( $(date +%s) - STARTED ))
revision_args=()
for repo in "${ORDER[@]}"; do revision_args+=(--rev "$repo=${REV[$repo]}"); done
python3 "$REPO_ROOT/deploy/common/release_manifest.py" create "$OUT" --name "$NAME" "${revision_args[@]}" --build-seconds "$elapsed" \
  --note "go=$(go env GOVERSION)" --note "node=$(node --version)" --note "builder=$(id -un)"
python3 "$REPO_ROOT/deploy/common/release_manifest.py" verify "$OUT" >/dev/null
chmod 0644 "$OUT/manifest.json"
mv "$OUT" "$BUILDS/$NAME"
chmod 0755 "$BUILDS/$NAME"

prune_builds
trap 'rm -rf "$WORK"' EXIT
# Upload the build to the public builds repository so servers can download it (publish-build.sh; PLAT-426). Best effort: without a
# token it only prints a message, and a failure here never fails the build (BUILD_PUBLISH=0 turns it off).
if [[ -f "$WORK/cli-downloads-reused" ]]; then
  step "Skipping CLI GitHub publish (reused already-published CLI downloads)"
elif [[ "${BUILD_PUBLISH:-1}" != 0 && -f "$REPO_ROOT/deploy/common/publish-build.sh" ]]; then
  # Only the CLI downloads (~50 MB), which the live site links to; the ~500 MB server bundle is published by the deploy of a
  # server that downloads it (build-once.sh publish_build_remote). That upload was ~45 s of every deploy to the build host.
  step "Publishing the CLI downloads to GitHub"
  if bash "$REPO_ROOT/deploy/common/publish-build.sh" --cli-only "$BUILDS/$NAME"; then
    if [[ -f "$WORK/cli-downloads-cache-dir" ]]; then
      cli_cached_dir="$(cat "$WORK/cli-downloads-cache-dir")"
      mkdir -p "$CACHE/cli-downloads"
      rm -rf "$cli_cached_dir.partial" && mkdir -p "$cli_cached_dir.partial"
      cp -R "$BUILDS/$NAME/downloads" "$cli_cached_dir.partial/" && touch "$cli_cached_dir.partial/.published" && rm -rf "$cli_cached_dir" && mv "$cli_cached_dir.partial" "$cli_cached_dir"
      ls -1dt "$CACHE/cli-downloads"/*/ 2>/dev/null | tail -n +4 | xargs -r rm -rf
    fi
  else
    echo "Publishing the CLI downloads to GitHub failed (the build itself is fine)" >&2
  fi
fi
step "Build complete"
echo "BUILD_NAME=$NAME"
echo "BUILD_DIR=$BUILDS/$NAME"
