#!/usr/bin/env bash
# Fast compile-only check on the build host (target: 30-60s, no shared queue):
#   compile-check.sh --url <https git url> --sha <40-hex> [--builds-dir /srv/_builds]
#
# Runs only:
#   - Go: `go build` + `go vet` for changed packages (using warm shared GOCACHE/GOMODCACHE).
#   - Frontend: `tsc --noEmit` when frontend/ changed (using cached node_modules by lockfile hash).
# No unit tests, no npm ci on cache hit, no website build, no Mac CLI cross-build.
set -euo pipefail
umask 022

URL=""; SHA=""; BUILDS="${BUILDS_DIR:-/srv/_builds}"
while [[ $# -gt 0 ]]; do
  case "$1" in
    --url) URL="$2"; shift 2 ;;
    --sha) SHA="$2"; shift 2 ;;
    --builds-dir) BUILDS="$2"; shift 2 ;;
    *) echo "Unknown argument: $1" >&2; exit 2 ;;
  esac
done
[[ -n "$URL" && "$SHA" =~ ^[0-9a-f]{40}$ ]] || { echo "--url and a full 40-hex --sha are required" >&2; exit 2; }

export PATH="$BUILDS/.toolchain/go/bin:$HOME/.local/go/bin:/usr/local/go/bin:$PATH"
STARTED="$(date +%s)"
step() { echo "==> [check:${SHA:0:8}] $* ($(( $(date +%s) - STARTED ))s)"; }

sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  else
    shasum -a 256 "$1" | awk '{print $1}'
  fi
}

WORK="$(mktemp -d "$BUILDS/.check-${SHA:0:8}-XXXXXX")"
trap 'rm -rf "$WORK"' EXIT

step "Fetching commit into mirror"
MIRROR="$BUILDS/.verify-mirror"
(
  flock -w 120 9 || { echo "Mirror lock busy for 2 minutes" >&2; exit 1; }
  [[ -d "$MIRROR/objects" ]] || git init -q --bare "$MIRROR"
  git -C "$MIRROR" remote get-url origin >/dev/null 2>&1 || git -C "$MIRROR" remote add origin "$URL"
  git -C "$MIRROR" remote set-url origin "$URL"
  GIT_TERMINAL_PROMPT=0 git -C "$MIRROR" fetch -q origin "+refs/heads/main:refs/heads/main" "$SHA"
) 9>"$BUILDS/.verify-mirror.lock"

git clone -q --shared --no-checkout "$MIRROR" "$WORK/repo"
git -C "$WORK/repo" -c advice.detachedHead=false checkout -q --detach "$SHA"
[[ "$(git -C "$WORK/repo" rev-parse HEAD)" == "$SHA" ]] || { echo "Checked out wrong commit" >&2; exit 1; }

if git -C "$WORK/repo" merge-base --is-ancestor "$SHA" origin/main 2>/dev/null; then
  git -C "$WORK/repo" diff-tree --no-commit-id --name-only -r "$SHA" > "$WORK/changed.txt"
else
  base="$(git -C "$WORK/repo" merge-base "$SHA" origin/main)"
  git -C "$WORK/repo" diff --name-only "$base" "$SHA" > "$WORK/changed.txt"
fi

go_needed=false
frontend_needed=false
if grep -qE '^(agent_go|workspace|mcp-gateway|mcpagent|multi-llm-provider-go)/' "$WORK/changed.txt"; then
  go_needed=true
fi
if { grep '^frontend/' "$WORK/changed.txt" || true; } | grep -qvx 'frontend/src/version.ts'; then
  frontend_needed=true
fi

if [[ "$go_needed" == false && "$frontend_needed" == false ]]; then
  echo "COMPILE_CHECK: PASSED ($(( $(date +%s) - STARTED ))s, no Go or frontend changes)"
  exit 0
fi

# Warm shared caches (Go's GOCACHE uses atomic writes and is safe for concurrent builds).
export GOCACHE="$BUILDS/.cache/go-build"
export GOMODCACHE="$BUILDS/.cache/gomod"
export npm_config_cache="$BUILDS/.cache/npm"
mkdir -p "$GOCACHE" "$GOMODCACHE" "$npm_config_cache"

run_go_check() {
  command -v go >/dev/null || { echo "No Go toolchain on build host" >&2; return 1; }
  local mod pkg_list pkgs rc=0
  for mod in multi-llm-provider-go mcpagent mcp-gateway workspace agent_go; do
    [[ -f "$WORK/repo/$mod/go.mod" ]] || continue
    grep -q "^$mod/" "$WORK/changed.txt" || continue
    pkg_list="$(python3 - "$WORK/repo" "$WORK/changed.txt" "$mod" <<'PY'
import os, sys
repo, changed_path, mod = sys.argv[1], sys.argv[2], sys.argv[3]
prefix = mod + "/"
pkgs = set()
full = False
include_server = False
with open(changed_path) as f:
    for line in f:
        p = line.strip()
        if not p.startswith(prefix):
            continue
        rel = p[len(prefix):]
        if rel in ("go.mod", "go.sum"):
            full = True
            continue
        if not rel.endswith(".go"):
            continue
        d = os.path.dirname(rel)
        pkg_dir = os.path.join(repo, mod, d) if d else os.path.join(repo, mod)
        if os.path.isdir(pkg_dir) and any(x.endswith(".go") for x in os.listdir(pkg_dir)):
            pkgs.add("./" + d if d else ".")
        if mod == "agent_go" and d.startswith("internal"):
            include_server = True
if full:
    print("./...")
else:
    if include_server and os.path.isdir(os.path.join(repo, "agent_go/cmd/server")):
        pkgs.add("./cmd/server")
    for pkg in sorted(pkgs):
        print(pkg)
PY
)"
    [[ -n "$pkg_list" ]] || continue
    # shellcheck disable=SC2206
    pkgs=($pkg_list)
    step "Go build+vet ($mod: ${pkgs[*]})"
    if ! ( cd "$WORK/repo/$mod" && go build "${pkgs[@]}" && go vet "${pkgs[@]}" ); then
      rc=1
    fi
  done
  return "$rc"
}

prepare_node_modules() {
  local frontend_dir="$1"
  local lockfile="$frontend_dir/package-lock.json"
  local nm_root="$BUILDS/.cache/node_modules"
  mkdir -p "$nm_root"
  local lock_hash node_ver entry_dir ready_file cached_nm
  lock_hash="$(sha256_file "$lockfile")"
  node_ver="$(node -v)"
  entry_dir="$nm_root/$lock_hash"
  ready_file="$entry_dir/.verify-ready"
  cached_nm="$entry_dir/node_modules"

  # Fast lock-free path on cache hit.
  if [[ ! -f "$ready_file" || ! -d "$cached_nm" || "$(cat "$ready_file" 2>/dev/null || true)" != "$node_ver" ]]; then
    exec 7>"$nm_root/.lock"
    flock -w 300 7 || { exec 7>&-; echo "node_modules cache lock busy" >&2; return 1; }
    if [[ ! -f "$ready_file" || ! -d "$cached_nm" || "$(cat "$ready_file" 2>/dev/null || true)" != "$node_ver" ]]; then
      step "node_modules cache miss (${lock_hash:0:12}), populating"
      local stage="$nm_root/.stage-${lock_hash:0:12}-$$"
      rm -rf "$stage" && mkdir -p "$stage"
      cp "$frontend_dir/package.json" "$lockfile" "$stage/"
      if ! ( cd "$stage" && npm ci --no-audit --no-fund ); then
        rm -rf "$stage"; exec 7>&-; return 1
      fi
      printf '%s\n' "$node_ver" > "$stage/.verify-ready"
      rm -rf "$entry_dir" && mv "$stage" "$entry_dir"
    fi
    exec 7>&-
  fi

  rm -rf "$frontend_dir/node_modules"
  mkdir -p "$frontend_dir/node_modules"
  python3 - "$cached_nm" "$frontend_dir/node_modules" <<'NM_LINK'
import os, sys
src, dst = sys.argv[1], sys.argv[2]
skip = {".tmp", ".vite", ".vite-temp", ".cache", ".verify-ready"}
with os.scandir(src) as it:
    for entry in it:
        if entry.name not in skip:
            os.symlink(entry.path, os.path.join(dst, entry.name))
NM_LINK
}

run_frontend_check() {
  local frontend_dir="$WORK/repo/frontend"
  local fe_rc=0
  prepare_node_modules "$frontend_dir" || return 1
  step "Frontend tsc --noEmit"
  if ! ( cd "$frontend_dir" && ./node_modules/.bin/tsc -p tsconfig.app.json --noEmit ); then
    fe_rc=1
  fi
  if grep -qE '^frontend/(vite.*\.ts|tsconfig\.node\.json|scripts/.*\.ts)$' "$WORK/changed.txt"; then
    if ! ( cd "$frontend_dir" && ./node_modules/.bin/tsc -p tsconfig.node.json --noEmit ); then
      fe_rc=1
    fi
  fi
  return "$fe_rc"
}

rc=0
if [[ "$go_needed" == true && "$frontend_needed" == true ]]; then
  run_go_check >"$WORK/go.log" 2>&1 &
  pid_go=$!
  run_frontend_check >"$WORK/fe.log" 2>&1 &
  pid_fe=$!
  rc_go=0; rc_fe=0
  wait "$pid_go" || rc_go=$?
  wait "$pid_fe" || rc_fe=$?
  cat "$WORK/go.log"
  cat "$WORK/fe.log"
  [[ "$rc_go" == 0 && "$rc_fe" == 0 ]] || rc=1
elif [[ "$go_needed" == true ]]; then
  run_go_check || rc=$?
else
  run_frontend_check || rc=$?
fi

elapsed=$(( $(date +%s) - STARTED ))
if [[ "$rc" == 0 ]]; then
  echo "COMPILE_CHECK: PASSED (${elapsed}s)"
else
  echo "COMPILE_CHECK: FAILED (${elapsed}s)" >&2
fi
exit "$rc"
