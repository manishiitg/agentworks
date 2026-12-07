import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';

import {
  buildAgentServerEnv,
  expectedMacPrefixForScenario,
  findInstalledCliBinary,
  formatSmokeResult,
  parseNpmInstallLog,
  parseSmokeCliArgs,
  stripPathEntries,
} from './lib/cli-install-smoke.mjs';

test('parseSmokeCliArgs validates required flags and defaults', () => {
  const parsed = parseSmokeCliArgs([
    '--agent-server', '/opt/AgentWorks/resources/agent-server',
    '--scenario', 'linux-no-node',
  ]);
  assert.equal(parsed.agentServer, '/opt/AgentWorks/resources/agent-server');
  assert.equal(parsed.scenario, 'linux-no-node');
  assert.deepEqual(parsed.providers, ['codex-cli', 'claude-code', 'pi-cli']);

  assert.throws(() => parseSmokeCliArgs(['--scenario', 'linux-no-node']), /Missing required argument/);
  assert.throws(() => parseSmokeCliArgs(['--agent-server', '/bin/true', '--scenario', 'bogus']), /Invalid --scenario/);
});

test('stripPathEntries removes excluded folders case-insensitively on Windows and exact on POSIX', () => {
  assert.equal(
    stripPathEntries('/Users/me/.local/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin', [
      '/Users/me/.local/bin/',
      '/opt/homebrew/bin',
    ], 'darwin'),
    '/usr/local/bin:/usr/bin',
  );

  assert.equal(
    stripPathEntries('C:\\Users\\runner\\AppData\\Roaming\\npm;C:\\Program Files\\nodejs;C:\\npm\\prefix\\', [
      'c:\\users\\runner\\appdata\\roaming\\npm',
      'C:\\npm\\prefix',
    ], 'win32'),
    'C:\\Program Files\\nodejs',
  );
});

test('buildAgentServerEnv isolates PATH and strips NPM_CONFIG_PREFIX per scenario', () => {
  const macPkg = buildAgentServerEnv({
    scenario: 'mac-pkg-node',
    baseEnv: {
      PATH: '/Users/runner/.local/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin',
      NPM_CONFIG_PREFIX: '/tmp/override',
    },
    userDataDir: '/tmp/u',
    stateRoot: '/tmp/u/state',
    docsDir: '/tmp/u/docs',
    logFile: '/tmp/u/agent.log',
    port: 41234,
    workspaceUrl: 'http://127.0.0.1:41235',
    workspaceApiToken: 'tok-test',
    homeDir: '/Users/runner',
    platform: 'darwin',
  });
  assert.equal(macPkg.NPM_CONFIG_PREFIX, undefined);
  assert.match(macPkg.AUTH_SECRET, /^[0-9a-f]{64}$/);
  assert.equal(macPkg.WORKSPACE_API_URL, 'http://127.0.0.1:41235');
  assert.equal(macPkg.WORKSPACE_API_TOKEN, 'tok-test');
  assert.equal(macPkg.PATH.startsWith('/usr/local/bin:'), true);
  assert.equal(macPkg.PATH.includes('/opt/homebrew/bin'), false);
  assert.equal(macPkg.PATH.includes('/Users/runner/.local/bin'), false);

  const linuxNoNode = buildAgentServerEnv({
    scenario: 'linux-no-node',
    baseEnv: {
      PATH: '/opt/hostedtoolcache/node/22/bin:/usr/bin:/bin',
      NVM_DIR: '/home/runner/.nvm',
    },
    userDataDir: '/tmp/u',
    stateRoot: '/tmp/u/state',
    docsDir: '/tmp/u/docs',
    logFile: '/tmp/u/agent.log',
    port: 41234,
    homeDir: '/home/runner',
    platform: 'linux',
  });
  assert.equal(linuxNoNode.NVM_DIR, undefined);
  assert.equal(linuxNoNode.PATH, '/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin');

  const winClean = buildAgentServerEnv({
    scenario: 'windows-clean',
    baseEnv: {
      Path: 'C:\\Users\\runner\\AppData\\Roaming\\npm;C:\\Users\\runner\\AppData\\Local\\Programs\\muse;C:\\Program Files\\nodejs',
      APPDATA: 'C:\\Users\\runner\\AppData\\Roaming',
      LOCALAPPDATA: 'C:\\Users\\runner\\AppData\\Local',
      USERPROFILE: 'C:\\Users\\runner',
      npm_config_prefix: 'C:\\npm\\prefix',
    },
    userDataDir: 'C:\\Temp\\u',
    stateRoot: 'C:\\Temp\\u\\state',
    docsDir: 'C:\\Temp\\u\\docs',
    logFile: 'C:\\Temp\\u\\agent.log',
    port: 41234,
    homeDir: 'C:\\Users\\runner',
    platform: 'win32',
  });
  assert.equal(winClean.npm_config_prefix, undefined);
  assert.equal(winClean.Path, undefined);
  assert.equal(winClean.PATH, 'C:\\Program Files\\nodejs');
});

test('parseNpmInstallLog extracts prefix, global, and reason for matching provider', () => {
  const logs = [
    '2026/12/07 15:00:00 [PROVIDER_SETUP] event=npm_install provider=codex-cli prefix=user global="/usr/local" reason=global_not_writable',
    '2026/12/07 15:01:00 [PROVIDER_SETUP] event=npm_install provider=claude-code prefix=global global="/opt/homebrew" reason=writable',
  ].join('\n');

  const codex = parseNpmInstallLog(logs, 'codex-cli');
  assert.deepEqual(codex, {
    prefix: 'user',
    global: '/usr/local',
    reason: 'global_not_writable',
    line: '[PROVIDER_SETUP] event=npm_install provider=codex-cli prefix=user global="/usr/local" reason=global_not_writable',
  });

  const claude = parseNpmInstallLog(logs, 'claude-code');
  assert.equal(claude?.prefix, 'global');
  assert.equal(claude?.global, '/opt/homebrew');
  assert.equal(claude?.reason, 'writable');

  assert.equal(parseNpmInstallLog(logs, 'pi-cli'), null);
  assert.deepEqual(expectedMacPrefixForScenario('mac-pkg-node'), { prefix: 'user', reason: 'global_not_writable' });
  assert.deepEqual(expectedMacPrefixForScenario('mac-homebrew-node'), { prefix: 'global', reason: 'writable' });
  assert.equal(expectedMacPrefixForScenario('linux-no-node'), null);
});

test('findInstalledCliBinary locates executable on POSIX and .cmd on Windows', () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'aw-cli-bin-test-'));
  try {
    const posixBin = path.join(dir, 'codex');
    fs.writeFileSync(posixBin, '#!/bin/sh\necho 1.0.0\n', { mode: 0o755 });
    assert.equal(findInstalledCliBinary({ command: 'codex', dirs: [dir], platform: 'linux' }), posixBin);

    const winCmd = path.join(dir, 'muse.cmd');
    fs.writeFileSync(winCmd, '@echo off\r\necho 1.3.0\r\n', 'utf8');
    const foundWin = findInstalledCliBinary({ command: 'muse', dirs: [dir], platform: 'win32' });
    assert.equal(foundWin.endsWith('muse.cmd'), true);
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
});

test('formatSmokeResult emits structured [SMOKE] cli_install line', () => {
  const line = formatSmokeResult({
    provider: 'codex-cli',
    os: 'darwin',
    scenario: 'mac-pkg-node',
    ok: true,
    reason: 'ok',
    extra: { prefix: 'user', version: '0.167.0', cli_version: 'codex-cli 0.167.0' },
  });
  assert.equal(
    line,
    '[SMOKE] cli_install provider=codex-cli os=darwin scenario=mac-pkg-node ok=true reason=ok prefix=user version=0.167.0 cli_version="codex-cli 0.167.0"',
  );
});
