#!/usr/bin/env bash
# Build a self-contained static Linux bundle for single-user remote SSH hosts.
# Produces CGO_ENABLED=0 binaries (agent-server built with -tags novoice so it
# has zero glibc / ONNX / sherpa-onnx shared-library dependencies and runs on
# any Linux distribution).
#
# Usage:
#   scripts/build-linux-remote-bundle.sh [--tar] [--static-dir <dir> | --no-static] [output_dir]
#   GOARCH=arm64 scripts/build-linux-remote-bundle.sh --tar --static-dir frontend/dist /path/to/out
#
# When --tar is passed, also packages an archive at
#   <output_dir>/agentworks-linux-remote-<arch>.tar.gz
# plus <output_dir>/agentworks-linux-remote-<arch>.tar.gz.sha256, matching the
# archive layout extracted by agent_go/cmd/server/ssh_bootstrap.go into
# ~/.local/share/agentworks/bin (and static/ into ~/.local/share/agentworks/static
# when the built frontend is bundled for Direct Remote Control).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
ARCH="${GOARCH:-amd64}"
CREATE_TAR=false
STATIC_DIR=""
INCLUDE_STATIC=auto
OUT=""

while [[ $# -gt 0 ]]; do
  case "$1" in
    --tar)
      CREATE_TAR=true
      shift
      ;;
    --static-dir)
      if [[ $# -lt 2 ]]; then
        echo "Missing argument for --static-dir" >&2
        exit 1
      fi
      STATIC_DIR="$2"
      INCLUDE_STATIC=yes
      shift 2
      ;;
    --no-static)
      INCLUDE_STATIC=no
      STATIC_DIR=""
      shift
      ;;
    -h|--help)
      sed -n '2,17p' "${BASH_SOURCE[0]}"
      exit 0
      ;;
    *)
      if [[ -z "$OUT" ]]; then
        OUT="$1"
        shift
      else
        echo "Unexpected argument: $1" >&2
        exit 1
      fi
      ;;
  esac
done

if [[ "$INCLUDE_STATIC" == "auto" && -f "$REPO_ROOT/frontend/dist/index.html" ]]; then
  STATIC_DIR="$REPO_ROOT/frontend/dist"
  INCLUDE_STATIC=yes
elif [[ "$INCLUDE_STATIC" == "yes" && ! -f "$STATIC_DIR/index.html" ]]; then
  echo "ERROR: --static-dir '$STATIC_DIR' does not contain index.html" >&2
  exit 1
fi

OUT="${OUT:-$REPO_ROOT/dist/linux-remote-$ARCH}"
BIN_DIR="$OUT/bin"

case "$ARCH" in
  amd64) EXPECTED_ELF_MACHINE="X86-64" ;;
  arm64) EXPECTED_ELF_MACHINE="AArch64" ;;
  *)
    echo "Unsupported GOARCH=$ARCH (expected amd64 or arm64)" >&2
    exit 1
    ;;
esac

mkdir -p "$BIN_DIR"

echo "Building static Linux ($ARCH) remote bundle into $OUT ..."

(
  cd "$REPO_ROOT/agent_go"
  CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" go build -trimpath -ldflags "-s -w" -tags novoice -o "$BIN_DIR/agent-server" .
  CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" go build -trimpath -ldflags "-s -w" -o "$BIN_DIR/mcpbridge" github.com/manishiitg/mcpagent/cmd/mcpbridge
  # The agentworks CLI: Claude Code and Codex hooks on the SSH machine call it to join the Team (#8192). Same version
  # stamps as the Mac app's copy (scripts/build-desktop-helpers.sh).
  CLI_VERSION="${AGENTWORKS_APP_VERSION:-$(node -p 'require(process.argv[1]).version' "$REPO_ROOT/desktop/package.json" 2>/dev/null || echo dev)}"
  CLI_BUILD="$(git -C "$REPO_ROOT" rev-parse --short=12 HEAD 2>/dev/null || echo unknown)"
  CLI_EPOCH="$(node -p 'require(process.argv[1]).compat_epoch' "$REPO_ROOT/deploy/cli-release.json" 2>/dev/null || echo 0)"
  CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" go build -trimpath -ldflags "-s -w -X main.cliVersion=$CLI_VERSION -X main.cliBuild=$CLI_BUILD -X main.cliCompatEpoch=$CLI_EPOCH" -o "$BIN_DIR/agentworks" ./cmd/agentworks
)

(
  cd "$REPO_ROOT/workspace"
  CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" go build -trimpath -ldflags "-s -w" -o "$BIN_DIR/workspace-server" .
  CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" go build -trimpath -ldflags "-s -w" -o "$BIN_DIR/video-studio-landlock-runner" ./cmd/landlock-runner
)

# Vault (MCP servers, apps and project secrets) runs beside the agent on the
# SSH machine, as it does on every Mac. Its own module, so GOWORK=off.
(
  cd "$REPO_ROOT/mcp-gateway"
  GOWORK=off CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" go build -trimpath -buildvcs=false -ldflags "-s -w" -o "$BIN_DIR/agentworks-vault" ./cmd/server
)

# Verify ELF architecture and static linkage on Linux.
# readelf inspects both native and cross-compiled ELF binaries (amd64 & arm64)
# without requiring foreign dynamic loaders: a static CGO_ENABLED=0 binary has
# neither a PT_INTERP nor a PT_DYNAMIC segment.
if command -v readelf >/dev/null 2>&1; then
  for bin in agent-server workspace-server mcpbridge video-studio-landlock-runner agentworks-vault agentworks; do
    hdr="$(readelf -h "$BIN_DIR/$bin" 2>&1)"
    if ! grep -Fq "$EXPECTED_ELF_MACHINE" <<<"$hdr"; then
      echo "ERROR: $bin ELF machine does not match $ARCH ($EXPECTED_ELF_MACHINE):" >&2
      grep -i 'Machine:' <<<"$hdr" >&2 || true
      exit 1
    fi
    phdrs="$(readelf -l "$BIN_DIR/$bin" 2>&1)"
    if grep -Eq '^[[:space:]]+(INTERP|DYNAMIC)[[:space:]]' <<<"$phdrs"; then
      echo "ERROR: $bin is dynamically linked (found INTERP/DYNAMIC segment):" >&2
      grep -E '^[[:space:]]+(INTERP|DYNAMIC)[[:space:]]' <<<"$phdrs" >&2 || true
      exit 1
    fi
  done
elif command -v ldd >/dev/null 2>&1 && [[ "$(uname -s)" == "Linux" ]]; then
  for bin in agent-server workspace-server mcpbridge video-studio-landlock-runner agentworks-vault agentworks; do
    out="$(ldd "$BIN_DIR/$bin" 2>&1 || true)"
    if ! grep -Eq 'not a dynamic executable|statically linked' <<<"$out"; then
      echo "ERROR: $bin is not statically linked:" >&2
      echo "$out" >&2
      exit 1
    fi
  done
fi

sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$@"
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$@"
  else
    echo "ERROR: neither sha256sum nor shasum found" >&2
    exit 1
  fi
}

(cd "$BIN_DIR" && sha256_file agent-server workspace-server mcpbridge video-studio-landlock-runner agentworks-vault agentworks > "$OUT/SHA256SUMS")

if [[ "$INCLUDE_STATIC" == "yes" ]]; then
  rm -rf "$OUT/static"
  mkdir -p "$OUT/static"
  cp -R "$STATIC_DIR"/. "$OUT/static/"
  echo "Bundled static frontend from: $STATIC_DIR"
fi

if $CREATE_TAR; then
  TAR_NAME="agentworks-linux-remote-$ARCH.tar.gz"
  TAR_STAGE="$OUT/.tar-stage"
  rm -rf "$TAR_STAGE"
  mkdir -p "$TAR_STAGE"
  cp "$BIN_DIR/agent-server" "$BIN_DIR/workspace-server" "$BIN_DIR/mcpbridge" "$BIN_DIR/video-studio-landlock-runner" "$BIN_DIR/agentworks-vault" "$TAR_STAGE/"
  TAR_MEMBERS=(agent-server workspace-server mcpbridge video-studio-landlock-runner agentworks-vault agentworks configs)
  # The MCP server catalog (Slack, Google, GitHub, ... entries the sign-in and connect flows resolve against).
  # Without it an SSH machine starts with an empty catalog and every catalog sign-in fails.
  mkdir -p "$TAR_STAGE/configs"
  cp "$REPO_ROOT/agent_go/configs/mcp_servers_clean.json" "$TAR_STAGE/configs/mcp_servers_clean.json"
  if [[ "$INCLUDE_STATIC" == "yes" ]]; then
    cp -R "$OUT/static" "$TAR_STAGE/static"
    TAR_MEMBERS+=(static)
  fi
  COPYFILE_DISABLE=1 tar -C "$TAR_STAGE" -czf "$OUT/$TAR_NAME" "${TAR_MEMBERS[@]}"
  rm -rf "$TAR_STAGE"
  # Verify archive layout: binaries at root (extracted into ~/.local/share/agentworks/bin)
  # plus optional static/ directory (extracted into ~/.local/share/agentworks/static).
  tar_list="$(tar -tzf "$OUT/$TAR_NAME")"
  top_entries="$(awk -F/ '{print $1}' <<<"$tar_list" | LC_ALL=C sort -u)"
  if [[ "$INCLUDE_STATIC" == "yes" ]]; then
    expected_top=$'agent-server\nagentworks-vault\nconfigs\nmcpbridge\nstatic\nvideo-studio-landlock-runner\nworkspace-server'
  else
    expected_top=$'agent-server\nagentworks-vault\nconfigs\nmcpbridge\nvideo-studio-landlock-runner\nworkspace-server'
  fi
  if [[ "$top_entries" != "$expected_top" ]]; then
    echo "ERROR: unexpected top-level tarball entries in $OUT/$TAR_NAME:" >&2
    echo "$top_entries" >&2
    exit 1
  fi
  if ! grep -qx 'configs/mcp_servers_clean.json' <<<"$tar_list"; then
    echo "ERROR: configs/mcp_servers_clean.json missing from $OUT/$TAR_NAME" >&2
    exit 1
  fi
  if [[ "$INCLUDE_STATIC" == "yes" ]] && ! grep -qx 'static/index.html' <<<"$tar_list"; then
    echo "ERROR: static/index.html missing from $OUT/$TAR_NAME" >&2
    exit 1
  fi
  (cd "$OUT" && sha256_file "$TAR_NAME" > "$TAR_NAME.sha256")
  echo "Packaged: $OUT/$TAR_NAME"
fi

ls -lh "$BIN_DIR"
echo "Done: $OUT"
