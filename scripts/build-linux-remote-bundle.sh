#!/usr/bin/env bash
# Build a self-contained static Linux bundle for single-user remote SSH hosts.
# Produces CGO_ENABLED=0 binaries (agent-server built with -tags novoice so it
# has zero glibc / ONNX / sherpa-onnx shared-library dependencies and runs on
# any Linux distribution).
#
# Usage:
#   scripts/build-linux-remote-bundle.sh [output_dir]
#   GOARCH=arm64 scripts/build-linux-remote-bundle.sh /path/to/out
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
ARCH="${GOARCH:-amd64}"
OUT="${1:-$REPO_ROOT/dist/linux-remote-$ARCH}"
BIN_DIR="$OUT/bin"

case "$ARCH" in
  amd64|arm64) ;;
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

# Verify static linkage when running on Linux (ldd returns non-zero or "not a dynamic executable" for static binaries).
if command -v ldd >/dev/null 2>&1 && [[ "$(uname -s)" == "Linux" ]]; then
  for bin in agent-server workspace-server mcpbridge video-studio-landlock-runner; do
    out="$(ldd "$BIN_DIR/$bin" 2>&1 || true)"
    if ! grep -Eq 'not a dynamic executable|statically linked' <<<"$out"; then
      echo "ERROR: $bin is not statically linked:" >&2
      echo "$out" >&2
      exit 1
    fi
  done
fi

if command -v sha256sum >/dev/null 2>&1; then
  (cd "$BIN_DIR" && sha256sum agent-server workspace-server mcpbridge video-studio-landlock-runner > "$OUT/SHA256SUMS")
elif command -v shasum >/dev/null 2>&1; then
  (cd "$BIN_DIR" && shasum -a 256 agent-server workspace-server mcpbridge video-studio-landlock-runner > "$OUT/SHA256SUMS")
fi

ls -lh "$BIN_DIR"
echo "Done: $OUT"
