'use strict';

// Parent Claude Code session variables inherited when Desktop is launched from
// a terminal running inside Claude Code. Dropping them before starting
// agent-server keeps every child process free of the parent session's identity,
// messaging socket, or executable path while preserving login/config variables
// such as CLAUDE_CODE_OAUTH_TOKEN, CLAUDE_CONFIG_DIR, and CLAUDE_AGENT_SDK_PATH.
const PARENT_CLAUDE_ENV_NAMES = Object.freeze([
  'CLAUDECODE',
  'CLAUDE_CODE_CHILD_NOTES_DIR',
  'CLAUDE_CODE_CHILD_SESSION',
  'CLAUDE_CODE_ENTRYPOINT',
  'CLAUDE_CODE_EXECPATH',
  'CLAUDE_CODE_MESSAGING_SOCKET',
  'CLAUDE_CODE_MESSAGING_TOKEN',
  'CLAUDE_CODE_SESSION_ATTENDED',
  'CLAUDE_CODE_SESSION_ID',
  'CLAUDE_CODE_STARTER_READS_FOLDER_SETTINGS',
  'CLAUDE_EFFORT',
  'CLAUDE_PID',
]);

function stripParentClaudeEnv(inherited = process.env) {
  const env = { ...inherited };
  const dropped = [];
  for (const name of PARENT_CLAUDE_ENV_NAMES) {
    if (Object.prototype.hasOwnProperty.call(env, name)) {
      delete env[name];
      dropped.push(name);
    }
  }
  return { env, dropped };
}

// The desktop installation owns this profile. Every Mac runs its own Vault
// (owner, 5 Nov), as the source launcher does with server products on
// (agent_go/run_server_with_logging.sh). Brain runs only on servers (owner,
// 22 Nov); Relays and Code stay off. Inherited
// server configuration must not point the agent at another Vault: only this
// installation's Vault, started before the agent, is used.
function localProductEnv(inherited = process.env, vault = {}) {
  // Without this installation's own Vault (the Windows app does not ship one yet) Vault stays off.
  const own = Boolean(vault.url);
  const { env: cleaned } = stripParentClaudeEnv(inherited);
  return {
    ...cleaned,
    AGENTWORKS_DEPLOYMENT_MODE: 'local',
    AGENT_PRODUCTS: 'agentworks,work',
    AGENTWORKS_LOCAL_SERVER_PRODUCTS: own ? '1' : '0',
    AGENTWORKS_ENABLED_PRODUCT_SURFACES: own ? 'agentworks,work,mcp-gateway' : 'agentworks,work',
    AGENTWORKS_DEFAULT_PRODUCT_SURFACE: 'agentworks',
    CAPLAYER_SERVICE_URL: vault.url || '',
    CAPLAYER_SERVICE_TOKEN: '',
    CAPLAYER_SERVICE_TOKEN_FILE: vault.tokenFile || '',
  };
}

module.exports = { PARENT_CLAUDE_ENV_NAMES, stripParentClaudeEnv, localProductEnv };
