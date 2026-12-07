#!/usr/bin/env node
import assert from 'node:assert/strict';
import crypto from 'node:crypto';
import { spawn, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import net from 'node:net';
import os from 'node:os';
import path from 'node:path';

import {
  buildAgentServerEnv,
  expectedInstallMethod,
  expectedMacNpmPrefixForScenario,
  findInstalledCliBinary,
  formatSmokeResult,
  getEnvCaseInsensitive,
  parseInstallEventLog,
  parseNpmInstallLog,
  parseSmokeCliArgs,
  setEnvCaseInsensitive,
  smokeOsLabel,
} from './lib/cli-install-smoke.mjs';
import {
  httpRequest,
  pollOk,
  readTail,
  sleep,
  stopProcessTree,
  windowsSystemTool,
} from './lib/desktop-smoke.mjs';

function allocatePort() {
  return new Promise((resolve, reject) => {
    const server = net.createServer();
    server.unref();
    server.on('error', reject);
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address();
      const port = typeof addr === 'object' && addr ? addr.port : 0;
      server.close((err) => {
        if (err) reject(err);
        else resolve(port);
      });
    });
  });
}

async function loginLocal(agentPort) {
  const res = await httpRequest(`http://127.0.0.1:${agentPort}/api/auth/login`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: '{}',
    timeoutMs: 10_000,
  });
  assert.equal(res.status, 200, `Local login failed: status=${res.status} body=${res.body}`);
  const parsed = JSON.parse(res.body);
  assert.ok(typeof parsed.token === 'string' && parsed.token.length > 0, 'Local login returned no token');
  return parsed.token;
}

async function fetchManifest(agentPort, token) {
  const res = await httpRequest(`http://127.0.0.1:${agentPort}/api/llm-config/providers`, {
    method: 'GET',
    headers: { Authorization: `Bearer ${token}` },
    timeoutMs: 30_000,
  });
  assert.equal(res.status, 200, `GET /api/llm-config/providers failed: status=${res.status} body=${res.body}`);
  const parsed = JSON.parse(res.body);
  assert.ok(Array.isArray(parsed.providers), `Manifest missing providers array: ${res.body}`);
  const byId = new Map();
  for (const entry of parsed.providers) {
    byId.set(entry.id, entry);
  }
  return { raw: parsed, byId };
}

async function runInAppInstall(agentPort, token, provider, timeoutMs) {
  const startRes = await httpRequest(`http://127.0.0.1:${agentPort}/api/provider-setup/sessions`, {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      Authorization: `Bearer ${token}`,
    },
    body: JSON.stringify({
      provider,
      action: 'install',
      cols: 120,
      rows: 36,
    }),
    timeoutMs: 180_000,
  });
  assert.equal(
    startRes.status,
    201,
    `POST /api/provider-setup/sessions (${provider} install) returned ${startRes.status}: ${startRes.body}`,
  );
  const started = JSON.parse(startRes.body);
  const sessionId = started?.session?.id;
  assert.ok(sessionId, `Setup session missing id: ${startRes.body}`);

  const deadline = Date.now() + timeoutMs;
  let lastSession = started.session;
  while (Date.now() < deadline) {
    const pollRes = await httpRequest(`http://127.0.0.1:${agentPort}/api/provider-setup/sessions/${encodeURIComponent(sessionId)}`, {
      method: 'GET',
      headers: { Authorization: `Bearer ${token}` },
      timeoutMs: 15_000,
    });
    assert.equal(pollRes.status, 200, `GET setup session ${sessionId} returned ${pollRes.status}: ${pollRes.body}`);
    lastSession = JSON.parse(pollRes.body)?.session;
    if (!lastSession || lastSession.status !== 'running') {
      return lastSession;
    }
    await sleep(1000);
  }
  throw new Error(`Timed out after ${timeoutMs}ms waiting for ${provider} install session ${sessionId} (status=${lastSession?.status})`);
}

function runCliVersionCheck(binaryPath, { extraPathDirs = [] } = {}) {
  const env = { ...process.env };
  const sep = process.platform === 'win32' ? ';' : ':';
  const currentPath = getEnvCaseInsensitive(env, 'PATH') || '';
  const merged = [...extraPathDirs.filter(Boolean), ...(currentPath ? [currentPath] : [])].join(sep);
  setEnvCaseInsensitive(env, 'PATH', merged);

  let res;
  if (process.platform === 'win32' && /\.(cmd|bat)$/i.test(binaryPath)) {
    res = spawnSync(windowsSystemTool('cmd.exe'), ['/d', '/c', binaryPath, '--version'], {
      env,
      encoding: 'utf8',
      timeout: 30_000,
      windowsHide: true,
    });
  } else {
    res = spawnSync(binaryPath, ['--version'], {
      env,
      encoding: 'utf8',
      timeout: 30_000,
      windowsHide: true,
    });
  }
  const output = `${res.stdout || ''}\n${res.stderr || ''}`.trim();
  const firstLine = output.split(/\r?\n/).map((s) => s.trim()).find(Boolean) || '';
  return {
    ok: !res.error && res.status === 0 && firstLine.length > 0,
    status: res.status ?? -1,
    output,
    firstLine,
    error: res.error ? String(res.error.message || res.error) : '',
  };
}

function expectedBinaryDirsFor({ provider, method, scenario, stateRoot, npmGlobalPrefix }) {
  const userLocalBin = path.join(os.homedir(), '.local', 'bin');
  const managedNodeBin = path.join(stateRoot, 'node', 'current', 'bin');

  if (process.platform === 'win32') {
    const appData = getEnvCaseInsensitive(process.env, 'APPDATA') || '';
    const localAppData = getEnvCaseInsensitive(process.env, 'LOCALAPPDATA') || '';
    const userProfile = getEnvCaseInsensitive(process.env, 'USERPROFILE') || os.homedir();
    if (provider === 'codex-cli') {
      return [path.win32.join(localAppData, 'Programs', 'OpenAI', 'Codex', 'bin')];
    }
    if (provider === 'claude-code') {
      return [path.win32.join(userProfile, '.local', 'bin')];
    }
    if (provider === 'agy-cli') {
      return [path.win32.join(localAppData, 'agy', 'bin')];
    }
    if (provider === 'pi-cli') {
      return [path.win32.join(appData, 'npm'), path.win32.join(stateRoot, 'node', 'current')];
    }
    return [path.win32.join(userProfile, '.local', 'bin')];
  }

  if (method === 'vendor') {
    return [userLocalBin];
  }
  if (scenario === 'mac-pkg-node') {
    return [userLocalBin];
  }
  if (scenario === 'mac-homebrew-node' && npmGlobalPrefix) {
    return [path.join(npmGlobalPrefix, 'bin')];
  }
  return [managedNodeBin, userLocalBin];
}

function readCombinedLogs(combinedLogFile, agentLogFile) {
  return `${readTail(combinedLogFile, 512_000)}\n${readTail(agentLogFile, 512_000)}`;
}

async function main() {
  const args = parseSmokeCliArgs(process.argv.slice(2));
  const osLabel = smokeOsLabel(process.platform);
  assert.ok(fs.existsSync(args.agentServer), `agent-server binary not found: ${args.agentServer}`);

  const userDataDir = fs.mkdtempSync(path.join(os.tmpdir(), `aw-cli-smoke-${args.scenario}-`));
  const stateRoot = path.join(userDataDir, 'state');
  const docsDir = path.join(userDataDir, 'docs');
  const dataDir = path.join(userDataDir, 'data');
  const logsDir = path.join(userDataDir, 'logs');
  fs.mkdirSync(stateRoot, { recursive: true });
  fs.mkdirSync(docsDir, { recursive: true });
  fs.mkdirSync(dataDir, { recursive: true });
  fs.mkdirSync(logsDir, { recursive: true });

  const workspaceBin = path.join(
    path.dirname(args.agentServer),
    process.platform === 'win32' ? 'workspace-server.exe' : 'workspace-server',
  );
  assert.ok(fs.existsSync(workspaceBin), `workspace-server binary not found next to agent-server: ${workspaceBin}`);

  const mcpConfigPath = path.join(userDataDir, 'mcp_config.json');
  fs.writeFileSync(mcpConfigPath, JSON.stringify({ mcpServers: {} }), 'utf8');
  const agentLogFile = path.join(logsDir, 'agent.log');
  const combinedLogFile = path.join(logsDir, 'stdio.log');
  const workspaceLogFile = path.join(logsDir, 'workspace.log');
  const combinedStream = fs.createWriteStream(combinedLogFile, { flags: 'a' });
  const workspaceStream = fs.createWriteStream(workspaceLogFile, { flags: 'a' });

  const workspacePort = await allocatePort();
  let port = await allocatePort();
  while (port === workspacePort) {
    port = await allocatePort();
  }
  const workspaceApiToken = crypto.randomBytes(24).toString('hex');
  const workspaceUrl = `http://127.0.0.1:${workspacePort}`;

  const serverEnv = buildAgentServerEnv({
    scenario: args.scenario,
    baseEnv: process.env,
    userDataDir,
    stateRoot,
    docsDir,
    logFile: agentLogFile,
    port,
    workspaceUrl,
    workspaceApiToken,
    homeDir: os.homedir(),
    platform: process.platform,
  });

  const workspaceChild = spawn(
    workspaceBin,
    ['server', '--port', String(workspacePort), '--docs-dir', docsDir],
    {
      cwd: userDataDir,
      env: {
        ...serverEnv,
        DATA_DIR: dataDir,
      },
      detached: process.platform !== 'win32',
      stdio: ['ignore', 'pipe', 'pipe'],
      windowsHide: true,
    },
  );
  workspaceChild.stdout.on('data', (chunk) => workspaceStream.write(chunk));
  workspaceChild.stderr.on('data', (chunk) => workspaceStream.write(chunk));

  let child = null;
  let stdioBuf = '';
  const failures = [];
  const createdFixtureDirs = [];

  try {
    const wsDeadline = Date.now() + args.startupTimeoutMs;
    let wsHealthy = false;
    while (Date.now() < wsDeadline) {
      if (workspaceChild.exitCode !== null) {
        throw new Error(`workspace-server exited prematurely with code ${workspaceChild.exitCode}`);
      }
      if (await pollOk(`${workspaceUrl}/health`)) {
        wsHealthy = true;
        break;
      }
      await sleep(300);
    }
    assert.ok(wsHealthy, `workspace-server did not become healthy on ${workspaceUrl}/health`);

    child = spawn(
      args.agentServer,
      [
        'server',
        '--host', '127.0.0.1',
        '--port', String(port),
        '--log-file', agentLogFile,
        '--log-level', 'debug',
        '--mcp-config', mcpConfigPath,
      ],
      {
        cwd: userDataDir,
        env: serverEnv,
        detached: process.platform !== 'win32',
        stdio: ['ignore', 'pipe', 'pipe'],
        windowsHide: true,
      },
    );

    const onData = (chunk) => {
      const text = chunk.toString('utf8');
      stdioBuf += text;
      combinedStream.write(text);
    };
    child.stdout.on('data', onData);
    child.stderr.on('data', onData);

    const healthDeadline = Date.now() + args.startupTimeoutMs;
    let healthy = false;
    while (Date.now() < healthDeadline) {
      if (child.exitCode !== null) {
        throw new Error(`agent-server exited prematurely with code ${child.exitCode}`);
      }
      if (await pollOk(`http://127.0.0.1:${port}/api/health`)) {
        healthy = true;
        break;
      }
      await sleep(500);
    }
    assert.ok(healthy, `agent-server did not become healthy on http://127.0.0.1:${port}/api/health`);
    console.log(`[SMOKE] agent_server_ready scenario=${args.scenario} os=${osLabel} port=${port} workspace_port=${workspacePort}`);

    const token = await loginLocal(port);
    const initial = await fetchManifest(port, token);

    // Pre-install cleanliness & single install-table assertions.
    for (const provider of ['codex-cli', 'claude-code']) {
      if (!args.providers.includes(provider)) continue;
      const entry = initial.byId.get(provider);
      assert.ok(entry, `Manifest missing provider ${provider}`);
      assert.equal(
        entry.runtime_available,
        false,
        `Expected ${provider} to be uninstalled initially on clean runner, got runtime_available=${entry.runtime_available}`,
      );
      assert.equal(
        entry.install_available,
        true,
        `Expected install_available=true on local desktop (${osLabel}) for ${provider}`,
      );
    }

    if (args.scenario === 'windows-clean') {
      assert.equal(initial.byId.get('claude-code')?.install_command, 'irm https://claude.ai/install.ps1 | iex');
      assert.equal(
        initial.byId.get('codex-cli')?.install_command,
        "$env:CODEX_NON_INTERACTIVE='1'; irm https://chatgpt.com/codex/install.ps1 | iex",
      );
      assert.equal(initial.byId.get('agy-cli')?.install_command, 'irm https://antigravity.google/cli/install.ps1 | iex');
      assert.equal(initial.byId.get('muse-cli')?.install_command, 'irm https://dev.meta.ai/install.ps1 | iex');
      assert.equal(initial.byId.get('cursor-cli')?.install_command, "irm 'https://cursor.com/install?win32=true' | iex");
      assert.equal(initial.byId.get('pi-cli')?.install_command, 'npm install -g @earendil-works/pi-coding-agent@latest');
      assert.equal(initial.byId.get('muse-cli')?.runtime_available, false);
      assert.equal(initial.byId.get('agy-cli')?.runtime_available, false);
      console.log('[SMOKE] windows_install_commands ok claude=ps1 codex=ps1 agy=ps1 muse=ps1 cursor=ps1 pi=npm');
    } else {
      assert.equal(initial.byId.get('claude-code')?.install_command, 'curl -fsSL https://claude.ai/install.sh | bash');
      assert.equal(
        initial.byId.get('codex-cli')?.install_command,
        'curl -fsSL https://chatgpt.com/codex/install.sh | CODEX_NON_INTERACTIVE=1 sh',
      );
      assert.equal(initial.byId.get('agy-cli')?.install_command, 'curl -fsSL https://antigravity.google/cli/install.sh | bash');
      assert.equal(initial.byId.get('pi-cli')?.install_command, 'npm install -g @earendil-works/pi-coding-agent@latest');
    }

    const expectedMacNpmPrefix = expectedMacNpmPrefixForScenario(args.scenario);
    let sawOutsidePathDiscovery = false;

    for (const provider of args.providers) {
      try {
        const beforeEntry = initial.byId.get(provider);
        assert.ok(beforeEntry, `Provider ${provider} missing from manifest`);
        const runtimeCommand = beforeEntry.runtime_command;
        assert.ok(runtimeCommand, `Provider ${provider} missing runtime_command`);
        assert.ok(beforeEntry.install_command, `Provider ${provider} missing install_command`);
        assert.equal(
          beforeEntry.install_available,
          true,
          `Expected install_available=true on local desktop (${osLabel}) for ${provider}`,
        );

        const method = expectedInstallMethod(provider);
        const logOffset = stdioBuf.length;

        const session = await runInAppInstall(port, token, provider, args.installTimeoutMs);
        if (!session || session.status !== 'completed' || session.exit_code !== 0) {
          throw new Error(
            `in-app install failed: status=${session?.status} exit_code=${session?.exit_code} error=${session?.error || ''}`,
          );
        }

        const newLogs = stdioBuf.slice(logOffset);
        const installLog = parseInstallEventLog(newLogs, provider);
        assert.ok(
          installLog,
          `Missing "[PROVIDER_SETUP] event=install provider=${provider} os=${osLabel} method=${method} ok=true reason=ok" log line`,
        );
        assert.equal(installLog.os, osLabel, `Expected os=${osLabel}, got ${installLog.line}`);
        assert.equal(installLog.method, method, `Expected method=${method}, got ${installLog.line}`);
        assert.equal(installLog.ok, true, `Expected ok=true, got ${installLog.line}`);
        assert.equal(installLog.reason, 'ok', `Expected reason=ok, got ${installLog.line}`);

        let npmLogMeta = null;
        if (method === 'npm' && expectedMacNpmPrefix) {
          npmLogMeta = parseNpmInstallLog(newLogs, provider);
          assert.ok(
            npmLogMeta,
            `Missing "[PROVIDER_SETUP] event=npm_install provider=${provider} prefix=... reason=..." log line`,
          );
          assert.equal(npmLogMeta.prefix, expectedMacNpmPrefix.prefix, `Unexpected npm prefix: ${npmLogMeta.line}`);
          assert.equal(npmLogMeta.reason, expectedMacNpmPrefix.reason, `Unexpected npm reason: ${npmLogMeta.line}`);
        }

        const expectedBinDirs = expectedBinaryDirsFor({
          provider,
          method,
          scenario: args.scenario,
          stateRoot,
          npmGlobalPrefix: npmLogMeta?.global || '',
        });
        const binaryPath = findInstalledCliBinary({
          command: runtimeCommand,
          dirs: expectedBinDirs,
          platform: process.platform,
        });
        assert.ok(
          binaryPath,
          `Installed ${runtimeCommand} not found in expected dir(s): ${expectedBinDirs.join(', ')}`,
        );

        // First manifest fetch triggers lookupRuntimeBinary (which adds fallback dirs to PATH);
        // second manifest fetch confirms probeCodingCLIVersions resolves installed_version via that PATH.
        const afterFirst = await fetchManifest(port, token);
        const firstEntry = afterFirst.byId.get(provider);
        assert.equal(
          firstEntry?.runtime_available,
          true,
          `Manifest did not report runtime_available=true for ${provider} right after install`,
        );

        const afterSecond = await fetchManifest(port, token);
        const secondEntry = afterSecond.byId.get(provider);
        assert.equal(
          secondEntry?.runtime_available,
          true,
          `Manifest did not report runtime_available=true on second probe for ${provider}`,
        );
        assert.ok(
          secondEntry?.installed_version && secondEntry.installed_version.length > 0,
          `Manifest installed_version empty for ${provider} after install (update_status=${secondEntry?.update_status})`,
        );

        const extraPathDirs = [path.dirname(binaryPath)];
        if (args.scenario === 'linux-no-node' || args.scenario === 'mac-no-node') {
          extraPathDirs.push(path.join(stateRoot, 'node', 'current', 'bin'));
        } else if (args.scenario === 'mac-pkg-node') {
          extraPathDirs.push('/usr/local/bin');
        } else if (args.scenario === 'mac-homebrew-node') {
          if (npmLogMeta?.global) extraPathDirs.push(path.join(npmLogMeta.global, 'bin'));
          extraPathDirs.push('/opt/homebrew/bin');
        }
        const versionCheck = runCliVersionCheck(binaryPath, { extraPathDirs });
        assert.ok(
          versionCheck.ok,
          `${binaryPath} --version failed (status=${versionCheck.status} err=${versionCheck.error}): ${versionCheck.output}`,
        );

        if (stdioBuf.includes(`[RUNTIME] event=found_outside_path program=${runtimeCommand}`)) {
          sawOutsidePathDiscovery = true;
        }

        console.log(
          formatSmokeResult({
            provider,
            os: osLabel,
            scenario: args.scenario,
            ok: true,
            reason: 'ok',
            extra: {
              method,
              prefix: npmLogMeta?.prefix,
              prefix_reason: npmLogMeta?.reason,
              binary: binaryPath,
              version: secondEntry.installed_version,
              cli_version: versionCheck.firstLine,
            },
          }),
        );
      } catch (err) {
        const msg = err && err.message ? err.message : String(err);
        failures.push({ provider, message: msg });
        console.error(
          formatSmokeResult({
            provider,
            os: osLabel,
            scenario: args.scenario,
            ok: false,
            reason: msg.replace(/\s+/g, ' ').slice(0, 240),
          }),
        );
      }
    }

    if (!sawOutsidePathDiscovery && failures.length === 0) {
      const msg = `Expected [RUNTIME] event=found_outside_path for newly installed CLI(s) in ${args.scenario}`;
      failures.push({ provider: 'runtime-fallback', message: msg });
      console.error(
        formatSmokeResult({
          provider: 'runtime-fallback',
          os: osLabel,
          scenario: args.scenario,
          ok: false,
          reason: msg,
        }),
      );
    }

    if (args.scenario === 'windows-clean') {
      const localAppData = getEnvCaseInsensitive(process.env, 'LOCALAPPDATA') || '';
      assert.ok(localAppData, 'LOCALAPPDATA is unset on Windows runner');

      // Verify #6167 (%LOCALAPPDATA%\Programs\muse) and #6192 (%LOCALAPPDATA%\agy\bin)
      // fallback directory discovery without requiring OAuth logins.
      const fixtures = [
        {
          provider: 'muse-cli',
          program: 'muse',
          dir: path.win32.join(localAppData, 'Programs', 'muse'),
          version: '1.3.0',
        },
        {
          provider: 'agy-cli',
          program: 'agy',
          dir: path.win32.join(localAppData, 'agy', 'bin'),
          version: '1.2.12',
        },
      ];
      for (const fx of fixtures) {
        try {
          const shimPath = path.win32.join(fx.dir, `${fx.program}.cmd`);
          fs.mkdirSync(fx.dir, { recursive: true });
          createdFixtureDirs.push(fx.dir);
          fs.writeFileSync(
            shimPath,
            `@echo off\r\nif "%1"=="--version" (\r\n  echo ${fx.program} ${fx.version}\r\n  exit /b 0\r\n)\r\nexit /b 0\r\n`,
            'utf8',
          );

          const afterFirst = await fetchManifest(port, token);
          assert.equal(
            afterFirst.byId.get(fx.provider)?.runtime_available,
            true,
            `Manifest did not discover ${shimPath}`,
          );
          const afterSecond = await fetchManifest(port, token);
          const entry = afterSecond.byId.get(fx.provider);
          assert.equal(entry?.runtime_available, true);
          assert.ok(
            entry?.installed_version && entry.installed_version.includes(fx.version),
            `Expected ${fx.provider} installed_version to include ${fx.version}, got ${JSON.stringify(entry?.installed_version)}`,
          );
          assert.ok(
            stdioBuf.includes(`[RUNTIME] event=found_outside_path program=${fx.program} `),
            `Missing [RUNTIME] event=found_outside_path program=${fx.program} log line`,
          );
          const ver = runCliVersionCheck(shimPath);
          assert.ok(ver.ok, `${shimPath} --version failed: ${ver.output}`);

          console.log(
            formatSmokeResult({
              provider: fx.provider,
              os: osLabel,
              scenario: args.scenario,
              ok: true,
              reason: 'ok',
              extra: {
                binary: shimPath,
                version: entry.installed_version,
                discovery: 'fallback_dir',
              },
            }),
          );
        } catch (err) {
          const msg = err && err.message ? err.message : String(err);
          failures.push({ provider: fx.provider, message: msg });
          console.error(
            formatSmokeResult({
              provider: fx.provider,
              os: osLabel,
              scenario: args.scenario,
              ok: false,
              reason: msg.replace(/\s+/g, ' ').slice(0, 240),
            }),
          );
        }
      }
    }

    if (failures.length > 0) {
      throw new Error(`${failures.length} CLI install check(s) failed: ${failures.map((f) => `${f.provider}: ${f.message}`).join(' | ')}`);
    }
    console.log(`[SMOKE] CLI INSTALL ALL PASSED scenario=${args.scenario} os=${osLabel}`);
  } catch (err) {
    console.error('[SMOKE] CLI INSTALL FAILURE:', err && err.stack ? err.stack : err);
    combinedStream.end();
    workspaceStream.end();
    await sleep(100);
    const logs = readCombinedLogs(combinedLogFile, agentLogFile);
    console.error('--- workspace-server logs (tail) ---\n' + readTail(workspaceLogFile, 4000));
    console.error('--- agent-server logs (tail) ---\n' + logs.slice(-12000));
    process.exitCode = 1;
  } finally {
    if (child) await stopProcessTree(child);
    await stopProcessTree(workspaceChild);
    combinedStream.end();
    workspaceStream.end();
    for (const dir of createdFixtureDirs) {
      try {
        fs.rmSync(dir, { recursive: true, force: true });
      } catch {}
    }
    await sleep(300);
    try {
      fs.rmSync(userDataDir, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
    } catch {}
  }
}

main();
