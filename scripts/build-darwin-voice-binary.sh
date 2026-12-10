#!/usr/bin/env bash
# Builds the macOS speech binary for desktop development and CI:
#
#   scripts/build-darwin-voice-binary.sh <package-dir> <output-binary> [arm64|amd64]
#
# - On Apple Silicon (arm64) for voice-helper: builds the Swift FluidAudio
#   Core ML helper (desktop/voice-helper-swift, Cohere Transcribe 2.0 Nano,
#   macOS 15+, zero bundled dylibs) unless AGENTWORKS_DARWIN_VOICE_BACKEND=sherpa.
# - On Intel (amd64), standalone agent-server targets, or when sherpa is
#   requested: builds the Go sherpa-onnx binary with cgo and stages its dylibs
#   in <out-dir>/lib with @executable_path/lib rpath.
set -euo pipefail

PKG_DIR="$1"
OUT="$2"
ARCH="${3:-$(uname -m)}"
case "$ARCH" in
  arm64|aarch64) GOARCH=arm64; LIB_ARCH=aarch64-apple-darwin ;;
  amd64|x86_64)  GOARCH=amd64; LIB_ARCH=x86_64-apple-darwin ;;
  *) echo "unknown arch $ARCH (want arm64 or amd64)" >&2; exit 1 ;;
esac

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
mkdir -p "$(dirname "$OUT")"
OUT_DIR="$(cd "$(dirname "$OUT")" && pwd)"
OUT="$OUT_DIR/$(basename "$OUT")"

if [ "$GOARCH" = "arm64" ] && [ "$(basename "$OUT")" = "voice-helper" ] && [ "${AGENTWORKS_DARWIN_VOICE_BACKEND:-coreml}" != "sherpa" ]; then
  SWIFT_PKG="$ROOT/desktop/voice-helper-swift"
  test -f "$SWIFT_PKG/Package.swift" || { echo "Swift voice helper package not found under $SWIFT_PKG" >&2; exit 1; }
  echo "Building Apple Silicon Core ML voice-helper (FluidAudio + Cohere Transcribe 2.0 Nano)..."
  echo "Swift toolchain: $(swift --version | head -n 1) (DEVELOPER_DIR=${DEVELOPER_DIR:-default})"
  (cd "$SWIFT_PKG" && MACOSX_DEPLOYMENT_TARGET=15.0 swift build -c release --arch arm64)
  BIN_DIR="$(cd "$SWIFT_PKG" && MACOSX_DEPLOYMENT_TARGET=15.0 swift build --show-bin-path -c release --arch arm64)"
  BUILT="$BIN_DIR/voice-helper"
  test -x "$BUILT" || { echo "Swift voice-helper binary not found at $BUILT" >&2; exit 1; }
  rm -rf "$OUT_DIR/lib"
  install -m 0755 "$BUILT" "$OUT"
  file "$OUT"
  "$OUT" --help >/dev/null
  echo "Built Core ML voice-helper at $OUT"
  exit 0
fi

mkdir -p "$OUT_DIR/lib"

MOD_DIR="$(cd "$PKG_DIR" && go list -m -f '{{.Dir}}' github.com/k2-fsa/sherpa-onnx-go-macos)"
LIB_SRC="$MOD_DIR/lib/$LIB_ARCH"
test -f "$LIB_SRC/libsherpa-onnx-c-api.dylib" || { echo "speech runtime libraries not found under $LIB_SRC" >&2; exit 1; }
install -m 0644 "$LIB_SRC"/libsherpa-onnx-c-api.dylib "$LIB_SRC"/libonnxruntime.dylib "$OUT_DIR/lib/"

(cd "$PKG_DIR" && CGO_ENABLED=1 GOOS=darwin GOARCH="$GOARCH" CGO_LDFLAGS='-Wl,-rpath,@executable_path/lib' go build -trimpath -ldflags "-s -w" -o "$OUT" .)

otool -l "$OUT" | grep -A2 LC_RPATH | grep -q '@executable_path/lib' || { echo "built binary lacks the @executable_path/lib rpath" >&2; exit 1; }
file "$OUT"
echo "Staged $(ls "$OUT_DIR/lib" | tr '\n' ' ')in $OUT_DIR/lib"
