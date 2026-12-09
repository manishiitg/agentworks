#!/usr/bin/env bash
set -euo pipefail
repo="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
export GOMAXPROCS=3
export GOFLAGS=-p=2
export GOWORK=off
# Synthetic workspace only. The run store is needed for manual program calls;
# this launcher creates no clock schedules and copies no accounts or live data.
export SCHEDULER_ENABLED=true
export AGENTWORKS_CLI_DOWNLOAD_DIR="$repo/.local/agentworks-instances/unified-crew/cli-downloads"
mkdir -p "$AGENTWORKS_CLI_DOWNLOAD_DIR"
exec "$repo/scripts/run-local-instance.sh" --instance unified-crew \
 --agent-port 20743 --workspace-port 20744 --gateway-port 20745 \
 --frontend-port 53733 --electron-debug-port 20233 \
 --app-name 'AgentWorks Crew Lab' "$@"
