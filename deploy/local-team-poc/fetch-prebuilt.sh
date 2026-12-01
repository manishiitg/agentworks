#!/usr/bin/env bash
# Download and verify a prebuilt AgentWorks release into ./prebuilt for
# zero-build Docker runs (docker-compose.prebuilt.yml).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
FETCH_SCRIPT="$SCRIPT_DIR/../common/fetch-build.sh"
DEST="$SCRIPT_DIR/prebuilt"
ASSET="build-trimmed.tar.gz"
FORCE=0

usage() {
  cat <<'EOF'
Usage: ./fetch-prebuilt.sh [--asset build-trimmed.tar.gz|build.tar.gz] [--force] <build-tag> <manifest-sha256>

Downloads a verified release from github.com/manishiitg/agentworks-builds into
deploy/local-team-poc/prebuilt, writes same-origin runtime-config.js inside the
frontend bundle, and ensures ./mcp_servers.json exists.

Example:
  ./fetch-prebuilt.sh build-0123abcd <64-char-manifest-sha256>
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --asset)
      [[ $# -ge 2 ]] || { echo "error: --asset requires a value" >&2; exit 2; }
      ASSET="$2"
      shift 2
      ;;
    --force)
      FORCE=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    --)
      shift
      break
      ;;
    -*)
      echo "error: unknown option: $1" >&2
      usage >&2
      exit 2
      ;;
    *)
      break
      ;;
  esac
done

[[ $# -eq 2 ]] || { usage >&2; exit 2; }
TAG="$1"
SHA256="$2"

[[ -x "$FETCH_SCRIPT" ]] || { echo "error: missing $FETCH_SCRIPT" >&2; exit 1; }

if [[ -e "$DEST" ]]; then
  if [[ "$FORCE" -ne 1 ]]; then
    echo "error: $DEST already exists (pass --force to replace)." >&2
    exit 1
  fi
  rm -rf "$DEST"
fi

"$FETCH_SCRIPT" "$TAG" "$ASSET" "$SHA256" "$DEST"

# Write same-origin runtime-config.js directly inside the extracted frontend
# directory so docker-compose.prebuilt.yml avoids a nested bind-mount inside :ro.
cat > "$DEST/frontend/runtime-config.js" <<'EOF'
window.__AGENTWORKS_CONFIG__ = {
  apiBaseUrl: "",
  workspaceApiBaseUrl: "/api/wp"
};
EOF

if [[ ! -f "$SCRIPT_DIR/mcp_servers.json" ]]; then
  printf '{"mcpServers":{}}\n' > "$SCRIPT_DIR/mcp_servers.json"
fi

cat <<EOF
Prepared prebuilt bundle in $DEST.

Next:
  docker compose -f docker-compose.prebuilt.yml --profile cloudflare up -d --build
EOF
