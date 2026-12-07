import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';

import {
  buildAgentServerEnv,
  expectedInstallMethod,
  expectedMacNpmPrefixForScenario,
  findInstalledCliBinary,
  formatSmokeResult,
  parseInstallEventLog,
  parseNpmInstallLog,
  parseSmokeCliArgs,
  stripPathEntries,
} from './lib/cli-install-smoke.mjs';

test('parseSmokeCliArgs validates required flags and defaults', () => {
  const parsed = parseSmokeCliArgs([
    '--agent-server', '/opt/AgentWorks/resources/agent-server',
    '--scenario', 'mac-no-node',
  ]);
  assert.equal(parsed.agentServer, '/opt/AgentWorks/resources/agent-server');
  assert.equal(parsed.scenario, 'mac-no-node');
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

test('buildAgentServerEnv isolates PATH and strips vendor/npm dirs per scenario', () => {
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

  const macNoNode = buildAgentServerEnv({
    scenario: 'mac-no-node',
    baseEnv: {
      PATH: '/opt/homebrew/bin:/Users/runner/.local/bin:/usr/bin:/bin',
      NVM_DIR: '/Users/runner/.nvm',
    },
    userDataDir: '/tmp/u',
    stateRoot: '/tmp/u/state',
    docsDir: '/tmp/u/docs',
    logFile: '/tmp/u/agent.log',
    port: 41234,
    homeDir: '/Users/runner',
    platform: 'darwin',
  });
  assert.equal(macNoNode.NVM_DIR, undefined);
  assert.equal(macNoNode.PATH, '/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin');

  const winClean = buildAgentServerEnv({
    scenario: 'windows-clean',
    baseEnv: {
      Path: [
        'C:\\Users\\runner\\AppData\\Roaming\\npm',
        'C:\\Users\\runner\\AppData\\Local\\Programs\\OpenAI\\Codex\\bin',
        'C:\\Users\\runner\\AppData\\Local\\agy\\bin',
        'C:\\Users\\runner\\AppData\\Local\\Programs\\muse',
        'C:\\Users\\runner\\.local\\bin',
        'C:\\Program Files\\nodejs',
      ].join(';'),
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

test('parseInstallEventLog and parseNpmInstallLog extract structured provider setup logs', () => {
  const logs = [
    '2026/12/07 15:00:00 [PROVIDER_SETUP] event=install provider=codex-cli os=darwin method=vendor ok=true reason=ok',
    '2026/12/07 15:00:10 [PROVIDER_SETUP] event=npm_install provider=pi-cli prefix=user global="/usr/local" reason=global_not_writable',
    '2026/12/07 15:00:20 [PROVIDER_SETUP] event=install provider=pi-cli os=darwin method=npm ok=true reason=ok',
  ].join('\n');

  assert.deepEqual(parseInstallEventLog(logs, 'codex-cli'), {
    os: 'darwin',
    method: 'vendor',
    ok: true,
    reason: 'ok',
    line: '[PROVIDER_SETUP] event=install provider=codex-cli os=darwin method=vendor ok=true reason=ok',
  });
  assert.deepEqual(parseInstallEventLog(logs, 'pi-cli'), {
    os: 'darwin',
    method: 'npm',
    ok: true,
    reason: 'ok',
    line: '[PROVIDER_SETUP] event=install provider=pi-cli os=darwin method=npm ok=true reason=ok',
  });
  assert.equal(parseInstallEventLog(logs, 'claude-code'), null);

  const piNpm = parseNpmInstallLog(logs, 'pi-cli');
  assert.equal(piNpm?.prefix, 'user');
  assert.equal(piNpm?.reason, 'global_not_writable');
  assert.equal(expectedInstallMethod('codex-cli'), 'vendor');
  assert.equal(expectedInstallMethod('claude-code'), 'vendor');
  assert.equal(expectedInstallMethod('pi-cli'), 'npm');
  assert.deepEqual(expectedMacNpmPrefixForScenario('mac-pkg-node'), { prefix: 'user', reason: 'global_not_writable' });
  assert.equal(expectedMacNpmPrefixForScenario('mac-no-node'), null);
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
    scenario: 'mac-no-node',
    ok: true,
    reason: 'ok',
    extra: { method: 'vendor', version: '0.174.0', cli_version: 'codex-cli 0.174.0' },
  });
  assert.equal(
    line,
    '[SMOKE] cli_install provider=codex-cli os=darwin scenario=mac-no-node ok=true reason=ok method=vendor version=0.174.0 cli_version="codex-cli 0.174.0"',
  );
});
