#!/usr/bin/env bash
# Run on the target Mac architecture, in CI or for a local package test.
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
OUT="${1:-$ROOT/desktop/resources}"
mkdir -p "$OUT/bin" "$OUT/lib"
OUT="$(cd "$OUT" && pwd)"
VERSION="${AGENTWORKS_APP_VERSION:-$(node -p 'require(process.argv[1]).version' "$ROOT/desktop/package.json")}"
BUILD="$(git -C "$ROOT" rev-parse --short=12 HEAD)"
EPOCH="$(node -p 'require(process.argv[1]).compat_epoch' "$ROOT/deploy/cli-release.json")"
(
  cd "$ROOT/agent_go"
  CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.cliVersion=$VERSION -X main.cliBuild=$BUILD -X main.cliCompatEpoch=$EPOCH -X main.defaultLoginServer=${AGENTWORKS_DEFAULT_SERVER:-}" -o "$OUT/bin/agentworks" ./cmd/agentworks
  CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "$OUT/bin/mcpbridge" github.com/manishiitg/mcpagent/cmd/mcpbridge
)
bash "$ROOT/scripts/build-desktop-tmux.sh" "$OUT"
# The CLI license and native executable now ship in separate npm archives.
AGENT_BROWSER_VERSION=0.45.0
AB_LICENSE_SHA512='lzdtbRwTthLy/2FyxYBWpiI7rg6CGojoVjym1UP59hWwdTYDGSO13XwzQiEvYaInvDstHmNC5UBW7rXp6vMXMA=='
case "$(uname -m)" in
  arm64) AB_PLATFORM=darwin-arm64
    AB_SHA512='5oXJso0waXDJ4JhRlf0HMFWPfzCVGCDsAmQKrN05cDluqCCUj55ImWK0XEtiFkjwdJDpHJIJV3f6OOJD+K85Bg==' ;;
  x86_64) AB_PLATFORM=darwin-x64
    AB_SHA512='ILY9co+hxsupMFvKsh+qi3+5I2QiDM44eEgf/3S8scKpP4rVX/vXEk6gScJQ9fw4qQyg37A58JLqbVSZbKUsbw==' ;;
  *) echo "Unsupported CPU for agent-browser: $(uname -m)" >&2; exit 1 ;;
esac
(
  AB_STAGE="$(mktemp -d "$OUT/.browser.XXXXXX")"
  trap 'rm -rf "$AB_STAGE"' EXIT
  cd "$AB_STAGE"
  extract_browser_file() {
    local archive digest
    archive="$(npm pack --silent --ignore-scripts "$1@$AGENT_BROWSER_VERSION")"
    digest="$(openssl dgst -sha512 -binary "$archive" | base64 | tr -d '\n')"
    [ "$digest" = "$2" ] || { echo "$1 package checksum mismatch" >&2; exit 1; }
    tar -xzf "$archive" "$3"
  }
  extract_browser_file agent-browser "$AB_LICENSE_SHA512" package/LICENSE
  extract_browser_file "@agent-browser/cli-$AB_PLATFORM" "$AB_SHA512" package/bin/agent-browser
  install -m 755 package/bin/agent-browser "$OUT/bin/agent-browser"
  mkdir -p "$OUT/licenses"
  cp package/LICENSE "$OUT/licenses/agent-browser-LICENSE"
)
cp "$ROOT/install.sh" "$OUT/install.sh"
"$OUT/bin/agentworks" --version
"$OUT/bin/agent-browser" --version
