'use strict';
const assert = require('node:assert/strict');
const test = require('node:test');
const { localProductEnv, stripParentClaudeEnv } = require('./localProducts');

test('desktop runs its own Vault, no Brain, never an inherited Vault', () => {
  const inherited = {
    AGENTWORKS_DEPLOYMENT_MODE: 'server',
    AGENT_PRODUCTS: 'relays,example-app',
    AGENTWORKS_LOCAL_SERVER_PRODUCTS: '0',
    AGENTWORKS_ENABLED_PRODUCT_SURFACES: 'relays,knowledgebase,mcp-gateway,llm-gateway',
    AGENTWORKS_DEFAULT_PRODUCT_SURFACE: 'knowledgebase',
    CAPLAYER_SERVICE_URL: 'https://example.test',
    CAPLAYER_SERVICE_TOKEN: 'test-token',
    CAPLAYER_SERVICE_TOKEN_FILE: '/test/token',
    WORKSPACE_DOCS_PATH: '/existing/docs',
  };
  const env = localProductEnv(inherited, { url: 'http://127.0.0.1:45680', tokenFile: '/state/vault/service-token' });
  assert.equal(env.AGENTWORKS_DEPLOYMENT_MODE, 'local');
  assert.equal(env.AGENT_PRODUCTS, 'agentworks,work');
  assert.equal(env.AGENTWORKS_LOCAL_SERVER_PRODUCTS, '1');
  assert.equal(env.AGENTWORKS_ENABLED_PRODUCT_SURFACES, 'agentworks,work,mcp-gateway');
  assert.equal(env.AGENTWORKS_DEFAULT_PRODUCT_SURFACE, 'agentworks');
  assert.equal(env.CAPLAYER_SERVICE_URL, 'http://127.0.0.1:45680');
  assert.equal(env.CAPLAYER_SERVICE_TOKEN, '');
  assert.equal(env.CAPLAYER_SERVICE_TOKEN_FILE, '/state/vault/service-token');
  assert.equal(env.WORKSPACE_DOCS_PATH, '/existing/docs');
  assert.equal(inherited.AGENTWORKS_DEPLOYMENT_MODE, 'server');
  // No Vault of its own (the Windows app today): Vault stays off.
  assert.equal(localProductEnv(inherited).AGENTWORKS_LOCAL_SERVER_PRODUCTS, '0');
  assert.equal(localProductEnv(inherited).CAPLAYER_SERVICE_URL, '');
});

test('DMG packages agent, workspace and Vault', () => {
  const resources = require('../package.json').build.mac.extraResources.map(resource => resource.to);
  assert.ok(resources.includes('agent-server'));
  assert.ok(resources.includes('workspace-server'));
  assert.ok(resources.includes('agentworks-vault'));
});

test('stripParentClaudeEnv and localProductEnv drop parent Claude session variables while keeping auth/config', () => {
  const inherited = {
    PATH: '/usr/bin',
    CLAUDECODE: '1',
    CLAUDE_CODE_CHILD_NOTES_DIR: '/tmp/notes',
    CLAUDE_CODE_CHILD_SESSION: '1',
    CLAUDE_CODE_ENTRYPOINT: 'cli',
    CLAUDE_CODE_EXECPATH: '/nonexistent/claude',
    CLAUDE_CODE_MESSAGING_SOCKET: '/tmp/sock',
    CLAUDE_CODE_MESSAGING_TOKEN: 'secret-msg-token',
    CLAUDE_CODE_SESSION_ATTENDED: '1',
    CLAUDE_CODE_SESSION_ID: 'sess-1',
    CLAUDE_CODE_STARTER_READS_FOLDER_SETTINGS: '1',
    CLAUDE_EFFORT: 'high',
    CLAUDE_PID: '12345',
    CLAUDE_CODE_OAUTH_TOKEN: 'keep-oauth',
    CLAUDE_CONFIG_DIR: '/home/user/.claude',
    CLAUDE_AGENT_SDK_PATH: '/opt/sdk/sdk.mjs',
  };

  const { env, dropped } = stripParentClaudeEnv(inherited);
  assert.deepEqual(dropped, [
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
  for (const name of dropped) {
    assert.equal(Object.prototype.hasOwnProperty.call(env, name), false, `expected ${name} to be dropped`);
  }
  assert.equal(env.PATH, '/usr/bin');
  assert.equal(env.CLAUDE_CODE_OAUTH_TOKEN, 'keep-oauth');
  assert.equal(env.CLAUDE_CONFIG_DIR, '/home/user/.claude');
  assert.equal(env.CLAUDE_AGENT_SDK_PATH, '/opt/sdk/sdk.mjs');
  // Original inherited object must not be mutated.
  assert.equal(inherited.CLAUDECODE, '1');

  const localEnv = localProductEnv(inherited);
  assert.equal(Object.prototype.hasOwnProperty.call(localEnv, 'CLAUDECODE'), false);
  assert.equal(Object.prototype.hasOwnProperty.call(localEnv, 'CLAUDE_CODE_EXECPATH'), false);
  assert.equal(localEnv.CLAUDE_CONFIG_DIR, '/home/user/.claude');
});
