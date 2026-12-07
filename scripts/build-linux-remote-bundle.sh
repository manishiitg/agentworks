#!/usr/bin/env bash
# Build a self-contained static Linux bundle for single-user remote SSH hosts.
# Produces CGO_ENABLED=0 binaries (agent-server built with -tags novoice so it
# has zero glibc / ONNX / sherpa-onnx shared-library dependencies and runs on
# any Linux distribution).
#
# Usage:
#   scripts/build-linux-remote-bundle.sh [--tar] [output_dir]
#   GOARCH=arm64 scripts/build-linux-remote-bundle.sh --tar /path/to/out
#
# When --tar is passed, also packages a flat tarball at
#   <output_dir>/agentworks-linux-remote-<arch>.tar.gz
# plus <output_dir>/agentworks-linux-remote-<arch>.tar.gz.sha256, matching the
# archive layout extracted by agent_go/cmd/server/ssh_bootstrap.go into
# ~/.local/share/agentworks/bin.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
ARCH="${GOARCH:-amd64}"
CREATE_TAR=false
OUT=""

while [[ $# -gt 0 ]]; do
  case "$1" in
    --tar)
      CREATE_TAR=true
      shift
      ;;
    -h|--help)
      sed -n '2,15p' "${BASH_SOURCE[0]}"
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
)

(
  cd "$REPO_ROOT/workspace"
  CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" go build -trimpath -ldflags "-s -w" -o "$BIN_DIR/workspace-server" .
  CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" go build -trimpath -ldflags "-s -w" -o "$BIN_DIR/video-studio-landlock-runner" ./cmd/landlock-runner
)

# Verify ELF architecture and static linkage on Linux.
# readelf inspects both native and cross-compiled ELF binaries (amd64 & arm64)
# without requiring foreign dynamic loaders: a static CGO_ENABLED=0 binary has
# neither a PT_INTERP nor a PT_DYNAMIC segment.
if command -v readelf >/dev/null 2>&1; then
  for bin in agent-server workspace-server mcpbridge video-studio-landlock-runner; do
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
  for bin in agent-server workspace-server mcpbridge video-studio-landlock-runner; do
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

(cd "$BIN_DIR" && sha256_file agent-server workspace-server mcpbridge video-studio-landlock-runner > "$OUT/SHA256SUMS")

if $CREATE_TAR; then
  TAR_NAME="agentworks-linux-remote-$ARCH.tar.gz"
  COPYFILE_DISABLE=1 tar -C "$BIN_DIR" -czf "$OUT/$TAR_NAME" agent-server workspace-server mcpbridge video-studio-landlock-runner
  # Verify flat archive layout (extracts directly into ~/.local/share/agentworks/bin).
  actual_entries="$(tar -tzf "$OUT/$TAR_NAME" | LC_ALL=C sort)"
  expected_entries=$'agent-server\nmcpbridge\nvideo-studio-landlock-runner\nworkspace-server'
  if [[ "$actual_entries" != "$expected_entries" ]]; then
    echo "ERROR: unexpected tarball entries in $OUT/$TAR_NAME:" >&2
    echo "$actual_entries" >&2
    exit 1
  fi
  (cd "$OUT" && sha256_file "$TAR_NAME" > "$TAR_NAME.sha256")
  echo "Packaged: $OUT/$TAR_NAME"
fi

ls -lh "$BIN_DIR"
echo "Done: $OUT"
