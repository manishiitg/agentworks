#!/usr/bin/env bash
# The company server the app test signs in to, on a throwaway GitHub runner only: the same build as the app's, run by its
# own account, with two made-up people. Usage: setup-server.sh <machine bundle>
set -euo pipefail
[[ "${GITHUB_ACTIONS:-}" == "true" ]] || { echo "Runs on a GitHub runner only: it adds an account." >&2; exit 1; }
bundle="$1" app=/home/company/app agent=18090 workspace=18091

sudo useradd --create-home --shell /bin/bash company
sudo -u company mkdir -p -m 700 "$app" "$app/docs" "$app/state" "$app/logs"
sudo -u company tar -xz -C "$app" < "$bundle"

# Team chats use the company Pi account even for their maker (#8100).
# Use the same loopback model as the personal accounts, not a real login.
sudo -u company mkdir -m 700 "$app/test-pi"
sudo -u company tee "$app/test-pi/models.json" >/dev/null <<'MODEL'
{"providers":{"openai-compatible":{"baseUrl":"http://127.0.0.1:18092/v1","api":"openai-completions","apiKey":"$OPENAI_COMPATIBLE_API_KEY","models":[{"id":"place-test","name":"Test AI","reasoning":false}]}}}
MODEL

# Anna uses the app and owns the project; Ben is a teammate in Place test; Cara is an isolated member for new-user
# online project onboarding (#8602). The passwords live only on this runner.
secret() { local value; value="$(openssl rand -hex 24)"; echo "::add-mask::$value" >&2; printf %s "$value"; }
anna="$(secret)" ben="$(secret)" cara="$(secret)" builder="$(secret)"
(umask 077; printf '{"server":"http://127.0.0.1:%s","people":{"anna":"%s","ben":"%s","cara":"%s","builder":"%s"}}\n' "$agent" "$anna" "$ben" "$cara" "$builder" > ~/.place-test-server.json)
sudo -u company tee "$app/env" >/dev/null <<ENV
MULTI_USER_MODE=true
AUTH_PROVIDERS=simple
AUTH_USERS=anna:$anna,ben:$ben,cara:$cara,builder:$builder
ADMIN_USERS=anna
AUTH_SECRET=$(secret)
WORKSPACE_API_TOKEN=$(secret)
PUBLIC_URL=http://127.0.0.1:$agent
WORKSPACE_API_URL=http://127.0.0.1:$workspace
MCP_API_URL=http://127.0.0.1:$agent
AGENT_API_URL=http://127.0.0.1:$agent
AGENTWORKS_RELATIVE_FRONTEND_URLS=true
STATIC_DIR=$app/static
DOCS_DIR=$app/docs
WORKSPACE_DOCS_PATH=$app/docs
AGENTWORKS_STATE_ROOT=$app/state
MCP_BRIDGE_BINARY=$app/mcpbridge
NATIVE_WORKSPACE=true
HOME=/home/company
PATH=/usr/local/bin:/usr/bin:/bin
AGENT_PRODUCTS=work
VAULT_ENABLED=false
AGENTWORKS_ENABLED_PRODUCT_SURFACES=work,agentworks
AGENTWORKS_PRODUCTS_AVAILABLE_TO_ALL=work
AGENTWORKS_DEFAULT_PRODUCT_SURFACE=work
AGENTWORKS_MCP_BUILDER_ENABLED=true
AGENTWORKS_CREW_SHARED_ROOT=on
AGENTWORKS_BROWSER_STAGING_NAMESPACE=company
SUPPORTED_LLM_PROVIDERS=pi-cli
PI_CLI_AGENT_TEMPLATE_DIR=$app/test-pi
OPENAI_COMPATIBLE_API_KEY=not-a-key
AGENTWORKS_BYOK_ALLOW_PRIVATE_ENDPOINTS=1
AGENTWORKS_INSTALL_RING=test
APP_NAME=AgentWorks
ENV
sudo -u company chmod 600 "$app/env"

start() { # name, command and arguments
  local name="$1"; shift
  sudo systemd-run --quiet --unit="company-$name" --uid=company --gid=company -p EnvironmentFile="$app/env" -p WorkingDirectory="$app" \
    -p StandardOutput="append:$app/logs/$name.log" -p StandardError="append:$app/logs/$name.log" "$@"
}
start workspace "$app/workspace-server" server --host 127.0.0.1 --port "$workspace" --docs-dir "$app/docs"
start agent "$app/agent-server" server --host 127.0.0.1 --port "$agent" --mcp-config "$app/configs/mcp_servers_clean.json"
for _ in $(seq 1 90); do
  curl -fsS "http://127.0.0.1:$agent/api/health" >/dev/null 2>&1 && { echo "[place-test] company server ready"; exit 0; }
  sleep 1
done
sudo tail -n 60 "$app/logs/agent.log" "$app/logs/workspace.log"
exit 1
