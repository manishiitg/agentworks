#!/usr/bin/env bash
# Run from source: when this checkout's commit changes, rebuild the `agentworks` command that Claude Code and Codex
# chats use and set up their hooks, the way the packaged Mac app does (desktop/lib/nativeAutoSetup.js: the command at
# ~/.local/bin/agentworks, then `agentworks setup desktop`). agent_go/run_server_with_logging.sh runs it beside startup;
# it never stops the app from starting.
# Usage: dev-install-cli.sh [DETAILS_LOG]
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
LOG="${1:-/dev/null}"
DIR="$HOME/.local/bin"
TARGET="$DIR/agentworks"
# The packaged app's test for "an AgentWorks build" (CLI_MODULE_MARKER); anything else at TARGET stays.
MARKER='github.com/manishiitg/coding-agent-loop/agent_go/cmd/agentworks'

say() { printf 'agentworks command: %s\n' "$*"; }
real() { python3 -c 'import os, sys; print(os.path.realpath(sys.argv[1]))' "$1" 2>/dev/null; }

# Only the person's own checkout is the local app; an agent's worktree never replaces the person's command.
[ -d "$ROOT/.git" ] || exit 0
command -v go >/dev/null 2>&1 || { say "Go is not installed, so chats keep the current command."; exit 0; }
head="$(git -C "$ROOT" rev-parse HEAD 2>/dev/null)" || exit 0

# Fast path: the installed command was already built from this commit (read from its build info, without running it).
built_from() { go version -m "$1" 2>/dev/null | awk '$1 == "build" && index($2, "vcs.revision=") == 1 { print substr($2, 14) }'; }
[ "$(built_from "$TARGET")" = "$head" ] && exit 0

replaced_app=false
if [ -L "$TARGET" ]; then
    case "$(readlink "$TARGET")" in
        */AgentWorks.app/Contents/Resources/bin/agentworks|*/resources/bin/agentworks) replaced_app=true ;;
        *)
            # A link to another AgentWorks build (an earlier manual or source install) is replaced like the app's link;
            # a link to any other program stays.
            linked="$(real "$TARGET")"
            if ! { [ -f "$linked" ] && grep -aqF "$MARKER" "$linked"; }; then
                say "$TARGET links to $(readlink "$TARGET"), which is not AgentWorks, so it was left alone. Remove it to let source runs install the command."
                exit 0
            fi
            ;;
    esac
elif [ -e "$TARGET" ] && ! { [ -f "$TARGET" ] && grep -aqF "$MARKER" "$TARGET"; }; then
    say "$TARGET is another program, not AgentWorks, so it was left alone. Remove it to let source runs install the command."
    exit 0
fi

say "building it from this checkout (${head:0:10}) for Claude Code and Codex chats..."
mkdir -p "$DIR" || { say "could not create $DIR, so chats keep the current command."; exit 0; }
stage="$(mktemp -d "$DIR/.agentworks-build.XXXXXX")" || exit 0
trap 'rm -rf "$stage"' EXIT
# GOWORK=off keeps Go's commit stamp, so `agentworks --version` shows "dev (<commit>)" and the fast path can read it.
# A source build is "dev": it never replaces itself with a server release.
if ! (cd "$ROOT/agent_go" && GOWORK=off CGO_ENABLED=0 go build -o "$stage/agentworks" ./cmd/agentworks) >>"$LOG" 2>&1 </dev/null; then
    say "⚠️  the build failed, so chats keep the previous command; the app starts anyway. Details: $LOG"
    exit 0
fi
# A rename, so a running copy keeps its file; an older running AgentWorks helper replaces itself with the new one.
mv -f "$stage/agentworks" "$TARGET" || { say "⚠️  could not replace $TARGET, so chats keep the previous command."; exit 0; }
say "✅ installed $("$TARGET" --version </dev/null 2>/dev/null | sed 's/^agentworks version //') at $TARGET"
[ "$replaced_app" = true ] && say "this replaced the Mac app's link; the Mac app puts its own back when it starts."

login_path="$("${SHELL:-/bin/zsh}" -ilc 'printf "%s" "$PATH"' </dev/null 2>/dev/null | tail -n 1)"
found="$(PATH="${login_path:-$PATH}"; command -v agentworks 2>/dev/null)"
if [ -z "$found" ]; then
    say "~/.local/bin is not on your PATH, so chats can't find it. Add this line to your shell profile: export PATH=\"\$HOME/.local/bin:\$PATH\""
elif [ "$(real "$found")" != "$(real "$TARGET")" ]; then
    say "chats use $found, which AgentWorks does not manage, so it was left alone. To use this build, remove it or put ~/.local/bin before $(dirname "$found") in your PATH."
fi

# Hooks: the same setup the packaged Mac app runs (macOS only), unless the person turned them off in the Mac app.
if [ "$(uname -s)" = Darwin ]; then
    state="${RUNLOOP_USER_DATA_DIR:-$HOME/Library/Application Support/runloop-desktop}/native-auto-setup.json"
    if [ -f "$state" ] && python3 -c 'import json, sys; sys.exit(0 if json.load(open(sys.argv[1])).get("disabled") is True else 1)' "$state" 2>/dev/null; then
        say "Claude Code and Codex hooks are turned off in the Mac app, so they stay off."
    else
        unset AUTH_SECRET AGENTWORKS_BOOTSTRAP_FD
        while read -r name; do unset "$name"; done < <(compgen -e | grep '^AGENTWORKS_DESKTOP_')
        codex_before="$(cd "$HOME" && "$TARGET" setup status </dev/null 2>>"$LOG" | python3 -c 'import json, sys; print(any(a.get("provider") == "codex" and a.get("hooks") for a in json.load(sys.stdin)["apps"]))' 2>/dev/null)"
        outcomes="$(cd "$HOME" && PATH="$DIR:$PATH" "$TARGET" setup desktop </dev/null 2>>"$LOG" | python3 -c 'import json, sys; print(" ".join(a["provider"] + "=" + a["outcome"] for a in json.load(sys.stdin)["apps"]))' 2>/dev/null)"
        if [ -z "$outcomes" ]; then
            say "⚠️  could not set up the Claude Code and Codex hooks. Retry with: agentworks setup claude --hooks (or codex). Details: $LOG"
        fi
        for item in $outcomes; do
            case "$item" in
                claude=installed) say "Claude Code hooks are set up." ;;
                codex=installed)
                    say "Codex hooks are set up."
                    [ "$codex_before" = True ] || say "Codex needs your one-time Allow: in Codex, open Settings > Hooks and trust AgentWorks."
                    ;;
                *=failed) say "⚠️  setting up ${item%%=*} hooks failed. Retry with: agentworks setup ${item%%=*} --hooks. Details: $LOG" ;;
            esac
        done
    fi
fi
say "Claude Code and Codex chats that are already open keep their old AgentWorks connection until you reconnect them (/mcp, or restart the chat)."
