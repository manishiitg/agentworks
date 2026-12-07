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
  deleteEnvCaseInsensitive,
  expectedMacPrefixForScenario,
  findInstalledCliBinary,
  formatSmokeResult,
  getEnvCaseInsensitive,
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
    timeoutMs: 30_000,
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

function runShellInstallCommand(command, { scenario, managedNodeBinDir, timeoutMs }) {
  const env = { ...process.env };
  deleteEnvCaseInsensitive(env, 'NPM_CONFIG_PREFIX');

  if (scenario === 'linux-no-node') {
    deleteEnvCaseInsensitive(env, 'NVM_DIR');
    deleteEnvCaseInsensitive(env, 'NVM_BIN');
    setEnvCaseInsensitive(
      env,
      'PATH',
      `${managedNodeBinDir}:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin`,
    );
    const res = spawnSync('/bin/bash', ['-o', 'pipefail', '-c', command], {
      env,
      encoding: 'utf8',
      timeout: timeoutMs,
      maxBuffer: 16 * 1024 * 1024,
    });
    return {
      status: res.status ?? -1,
      stdout: res.stdout || '',
      stderr: res.stderr || '',
      error: res.error,
    };
  }

  if (scenario === 'windows-clean') {
    const ps = windowsSystemTool('WindowsPowerShell\\v1.0\\powershell.exe');
    const res = spawnSync(ps, ['-NoProfile', '-ExecutionPolicy', 'Bypass', '-Command', command], {
      env,
      encoding: 'utf8',
      timeout: timeoutMs,
      maxBuffer: 16 * 1024 * 1024,
      windowsHide: true,
    });
    return {
      status: res.status ?? -1,
      stdout: res.stdout || '',
      stderr: res.stderr || '',
      error: res.error,
    };
  }

  throw new Error(`Unexpected shell install scenario: ${scenario}`);
}

function runCliVersionCheck(binaryPath, { extraPathDirs = [] } = {}) {
  const env = { ...process.env };
  const sep = process.platform === 'win32' ? ';' : ':';
  const currentPath = getEnvCaseInsensitive(env, 'PATH') || '';
  const merged = [...extraPathDirs.filter(Boolean), ...(currentPath ? [currentPath] : [])].join(sep);
  setEnvCaseInsensitive(env, 'PATH', merged);

  let res;
  if (process.platform === 'win32' && /\.(cmd|bat)$/i.test(binaryPath)) {
    res = spawnSync(windowsSystemTool('cmd.exe'), ['/d', '/s', '/c', `"${binaryPath}" --version`], {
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

async function waitForManagedNode(stateRoot, timeoutMs) {
  const binDir = path.join(stateRoot, 'node', 'current', 'bin');
  const nodeBin = path.join(binDir, 'node');
  const npmBin = path.join(binDir, 'npm');
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    try {
      const nodeStat = fs.statSync(nodeBin);
      const npmStat = fs.statSync(npmBin);
      if (nodeStat.isFile() && (nodeStat.mode & 0o111) !== 0 && npmStat.isFile() && (npmStat.mode & 0o111) !== 0) {
        return { binDir, nodeBin, npmBin };
      }
    } catch {
      // still downloading
    }
    await sleep(1000);
  }
  throw new Error(`App-managed Node.js did not appear at ${binDir} within ${timeoutMs}ms`);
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
  let createdMuseFixtureDir = '';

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

    let managedNode = null;
    if (args.scenario === 'linux-no-node') {
      managedNode = await waitForManagedNode(stateRoot, args.managedNodeTimeoutMs);
      const nodeVer = runCliVersionCheck(managedNode.nodeBin, { extraPathDirs: [managedNode.binDir] });
      assert.ok(nodeVer.ok, `App-managed node --version failed: ${nodeVer.output}`);
      console.log(
        `[SMOKE] managed_node ok os=linux node=${managedNode.nodeBin} version=${JSON.stringify(nodeVer.firstLine)}`,
      );
    }

    const token = await loginLocal(port);
    const initial = await fetchManifest(port, token);

    // Pre-install cleanliness and OS-contract assertions.
    for (const provider of ['codex-cli', 'claude-code']) {
      if (!args.providers.includes(provider)) continue;
      const entry = initial.byId.get(provider);
      assert.ok(entry, `Manifest missing provider ${provider}`);
      assert.equal(
        entry.runtime_available,
        false,
        `Expected ${provider} to be uninstalled initially on clean runner, got runtime_available=${entry.runtime_available}`,
      );
    }

    if (args.scenario === 'windows-clean') {
      const muse = initial.byId.get('muse-cli');
      const cursor = initial.byId.get('cursor-cli');
      const agy = initial.byId.get('agy-cli');
      assert.equal(muse?.install_command, 'irm https://dev.meta.ai/install.ps1 | iex', `Unexpected Windows muse-cli install_command: ${muse?.install_command}`);
      assert.equal(muse?.runtime_available, false, `Expected muse-cli uninstalled initially, got ${muse?.runtime_available}`);
      assert.equal(cursor?.install_command, "irm 'https://cursor.com/install?win32=true' | iex", `Unexpected Windows cursor-cli install_command: ${cursor?.install_command}`);
      assert.equal(agy?.install_command || '', '', `Expected empty Windows agy-cli install_command, got ${agy?.install_command}`);
      console.log('[SMOKE] windows_install_commands ok muse=ps1 cursor=ps1 agy=empty');
    }

    const expectedMacPrefix = expectedMacPrefixForScenario(args.scenario);
    let sawWindowsNpmFallback = false;

    for (const provider of args.providers) {
      try {
        const beforeEntry = initial.byId.get(provider);
        assert.ok(beforeEntry, `Provider ${provider} missing from manifest`);
        const runtimeCommand = beforeEntry.runtime_command;
        assert.ok(runtimeCommand, `Provider ${provider} missing runtime_command`);
        assert.ok(beforeEntry.install_command, `Provider ${provider} missing install_command`);

        const logOffset = stdioBuf.length;
        let expectedBinDirs = [];
        let forbiddenBinDirs = [];
        let npmLogMeta = null;

        if (expectedMacPrefix) {
          assert.equal(
            beforeEntry.install_available,
            true,
            `Expected install_available=true on macOS for ${provider}`,
          );
          const session = await runInAppInstall(port, token, provider, args.installTimeoutMs);
          if (!session || session.status !== 'completed' || session.exit_code !== 0) {
            throw new Error(
              `in-app install failed: status=${session?.status} exit_code=${session?.exit_code} error=${session?.error || ''}`,
            );
          }

          const newLogs = stdioBuf.slice(logOffset);
          npmLogMeta = parseNpmInstallLog(newLogs, provider);
          assert.ok(
            npmLogMeta,
            `Missing "[PROVIDER_SETUP] event=npm_install provider=${provider} prefix=... reason=..." log line`,
          );
          assert.equal(
            npmLogMeta.prefix,
            expectedMacPrefix.prefix,
            `Expected prefix=${expectedMacPrefix.prefix}, got ${npmLogMeta.line}`,
          );
          assert.equal(
            npmLogMeta.reason,
            expectedMacPrefix.reason,
            `Expected reason=${expectedMacPrefix.reason}, got ${npmLogMeta.line}`,
          );

          const userLocalBin = path.join(os.homedir(), '.local', 'bin');
          if (args.scenario === 'mac-pkg-node') {
            expectedBinDirs = [userLocalBin];
          } else {
            expectedBinDirs = [path.join(npmLogMeta.global, 'bin')];
            forbiddenBinDirs = [userLocalBin];
          }
        } else {
          assert.equal(
            beforeEntry.install_available,
            false,
            `Expected install_available=false on ${osLabel} for ${provider}`,
          );
          const res = runShellInstallCommand(beforeEntry.install_command, {
            scenario: args.scenario,
            managedNodeBinDir: managedNode?.binDir || '',
            timeoutMs: args.installTimeoutMs,
          });
          if (res.error || res.status !== 0) {
            const tail = `${res.stdout}\n${res.stderr}`.trim().slice(-2000);
            throw new Error(
              `install command failed (status=${res.status}${res.error ? ` err=${res.error.message}` : ''}): ${tail}`,
            );
          }
          if (args.scenario === 'linux-no-node') {
            expectedBinDirs = [managedNode.binDir];
          } else if (args.scenario === 'windows-clean') {
            const appData = getEnvCaseInsensitive(process.env, 'APPDATA') || '';
            assert.ok(appData, 'APPDATA is unset on Windows runner');
            expectedBinDirs = [path.win32.join(appData, 'npm')];
          }
        }

        const binaryPath = findInstalledCliBinary({
          command: runtimeCommand,
          dirs: expectedBinDirs,
          platform: process.platform,
        });
        assert.ok(
          binaryPath,
          `Installed ${runtimeCommand} not found in expected dir(s): ${expectedBinDirs.join(', ')}`,
        );

        if (forbiddenBinDirs.length > 0) {
          const unexpectedPath = findInstalledCliBinary({
            command: runtimeCommand,
            dirs: forbiddenBinDirs,
            platform: process.platform,
          });
          assert.equal(
            unexpectedPath,
            '',
            `Writable global prefix scenario unexpectedly installed ${runtimeCommand} into ${unexpectedPath}`,
          );
        }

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

        const extraPathDirs = [];
        if (args.scenario === 'linux-no-node') {
          extraPathDirs.push(managedNode.binDir);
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

        if (
          args.scenario === 'windows-clean' &&
          stdioBuf.includes(`[RUNTIME] event=found_outside_path program=${runtimeCommand}`)
        ) {
          sawWindowsNpmFallback = true;
        }

        console.log(
          formatSmokeResult({
            provider,
            os: osLabel,
            scenario: args.scenario,
            ok: true,
            reason: 'ok',
            extra: {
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

    if (args.scenario === 'windows-clean') {
      if (!sawWindowsNpmFallback && failures.length === 0) {
        const msg = 'Expected [RUNTIME] event=found_outside_path for at least one %APPDATA%\\npm CLI';
        failures.push({ provider: 'windows-npm-fallback', message: msg });
        console.error(
          formatSmokeResult({
            provider: 'windows-npm-fallback',
            os: osLabel,
            scenario: args.scenario,
            ok: false,
            reason: msg,
          }),
        );
      }

      // Verify #6167 %LOCALAPPDATA%\Programs\muse (.cmd) discovery without Meta OAuth login.
      try {
        const localAppData = getEnvCaseInsensitive(process.env, 'LOCALAPPDATA') || '';
        assert.ok(localAppData, 'LOCALAPPDATA is unset on Windows runner');
        const museDir = path.win32.join(localAppData, 'Programs', 'muse');
        const museCmd = path.win32.join(museDir, 'muse.cmd');
        fs.mkdirSync(museDir, { recursive: true });
        createdMuseFixtureDir = museDir;
        fs.writeFileSync(
          museCmd,
          '@echo off\r\nif "%1"=="--version" (\r\n  echo muse 1.3.0\r\n  exit /b 0\r\n)\r\nexit /b 0\r\n',
          'utf8',
        );

        const afterFirst = await fetchManifest(port, token);
        assert.equal(
          afterFirst.byId.get('muse-cli')?.runtime_available,
          true,
          'Manifest did not discover muse.cmd in %LOCALAPPDATA%\\Programs\\muse',
        );
        const afterSecond = await fetchManifest(port, token);
        const museEntry = afterSecond.byId.get('muse-cli');
        assert.equal(museEntry?.runtime_available, true, 'muse-cli runtime_available not true on second fetch');
        assert.ok(
          museEntry?.installed_version && museEntry.installed_version.includes('1.3.0'),
          `Expected muse-cli installed_version to include 1.3.0, got ${JSON.stringify(museEntry?.installed_version)}`,
        );
        assert.ok(
          stdioBuf.includes('[RUNTIME] event=found_outside_path program=muse '),
          'Missing [RUNTIME] event=found_outside_path program=muse log line',
        );
        const ver = runCliVersionCheck(museCmd);
        assert.ok(ver.ok, `muse.cmd --version failed: ${ver.output}`);

        console.log(
          formatSmokeResult({
            provider: 'muse-cli',
            os: osLabel,
            scenario: args.scenario,
            ok: true,
            reason: 'ok',
            extra: {
              binary: museCmd,
              version: museEntry.installed_version,
              discovery: 'fallback_dir',
            },
          }),
        );
      } catch (err) {
        const msg = err && err.message ? err.message : String(err);
        failures.push({ provider: 'muse-cli', message: msg });
        console.error(
          formatSmokeResult({
            provider: 'muse-cli',
            os: osLabel,
            scenario: args.scenario,
            ok: false,
            reason: msg.replace(/\s+/g, ' ').slice(0, 240),
          }),
        );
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
    if (createdMuseFixtureDir) {
      try {
        fs.rmSync(createdMuseFixtureDir, { recursive: true, force: true });
      } catch {}
    }
    await sleep(300);
    try {
      fs.rmSync(userDataDir, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
    } catch {}
  }
}

main();
