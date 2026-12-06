#!/usr/bin/env node
import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import fs from 'node:fs';
import http from 'node:http';
import { createRequire } from 'node:module';
import os from 'node:os';
import path from 'node:path';

const require = createRequire(import.meta.url);
const { normalizeEditorUrl, jetbrainsCommand } = require('../desktop/lib/editorOpen');
const { CLI_MODULE_MARKER, bundledCLITarget } = require('../desktop/lib/nativeAutoSetup');

function windowsSystemTool(name) {
  const root = String(process.env.SystemRoot || process.env.WINDIR || 'C:\\Windows').trim() || 'C:\\Windows';
  return path.win32.join(root, 'System32', name);
}

function parseArgs(argv) {
  const out = { exe: '', extraArgs: [], timeoutMs: 120000 };
  for (let i = 0; i < argv.length; i += 1) {
    const a = argv[i];
    if (a === '--exe') {
      out.exe = argv[++i] || '';
    } else if (a.startsWith('--exe=')) {
      out.exe = a.slice('--exe='.length);
    } else if (a === '--extra-arg') {
      out.extraArgs.push(argv[++i] || '');
    } else if (a.startsWith('--extra-arg=')) {
      out.extraArgs.push(a.slice('--extra-arg='.length));
    } else if (a === '--timeout-ms') {
      out.timeoutMs = Number(argv[++i] || '120000');
    } else if (a.startsWith('--timeout-ms=')) {
      out.timeoutMs = Number(a.slice('--timeout-ms='.length));
    } else {
      throw new Error(`Unknown argument: ${a}`);
    }
  }
  if (!out.exe) throw new Error('Missing required --exe <path>');
  return out;
}

function httpRequest(url, { method = 'GET', headers = {}, body = null, timeoutMs = 4000 } = {}) {
  return new Promise((resolve, reject) => {
    const req = http.request(url, { method, headers, timeout: timeoutMs }, (res) => {
      let data = '';
      res.on('data', (chunk) => { data += chunk; });
      res.on('end', () => resolve({ status: res.statusCode || 0, body: data }));
    });
    req.on('timeout', () => req.destroy(new Error(`timeout calling ${url}`)));
    req.on('error', reject);
    if (body !== null) req.write(body);
    req.end();
  });
}

async function pollOk(url) {
  try {
    const res = await httpRequest(url, { timeoutMs: 2000 });
    return res.status === 200;
  } catch {
    return false;
  }
}

function sleep(ms) {
  return new Promise((r) => setTimeout(r, ms));
}

function readTail(filePath, maxBytes = 6000) {
  try {
    const content = fs.readFileSync(filePath, 'utf8');
    return content.length > maxBytes ? content.slice(-maxBytes) : content;
  } catch {
    return '<missing>';
  }
}

function verifyInstalledResources(exePath) {
  assert.ok(fs.existsSync(exePath), `Installed executable not found: ${exePath}`);
  const resourcesDir = path.join(path.dirname(exePath), 'resources');
  assert.ok(fs.existsSync(resourcesDir), `Resources dir not found: ${resourcesDir}`);
  const required = process.platform === 'win32'
    ? [
        'agent-server.exe',
        'workspace-server.exe',
        'agentworks-vault.exe',
        path.join('bin', 'agentworks.exe'),
        path.join('bin', 'mcpbridge.exe'),
        path.join('icons', 'icon.png'),
        path.join('static', 'index.html'),
      ]
    : [
        'agent-server',
        'workspace-server',
        'agentworks-vault',
        path.join('bin', 'video-studio-landlock-runner'),
        path.join('bin', 'agentworks'),
        path.join('bin', 'mcpbridge'),
        path.join('icons', 'icon.png'),
        path.join('static', 'index.html'),
      ];
  for (const rel of required) {
    const full = path.join(resourcesDir, rel);
    assert.ok(fs.existsSync(full), `Missing packaged resource: ${full}`);
  }
  console.log(`[SMOKE] install_resources ok platform=${process.platform} count=${required.length} resources=${resourcesDir}`);
}

function verifyVaultStateAndACLs(userDataDir) {
  const vaultDir = path.join(userDataDir, 'state', 'vault');
  assert.ok(fs.existsSync(vaultDir), `Vault state dir missing: ${vaultDir}`);
  const tokenFile = path.join(vaultDir, 'service-token');
  assert.ok(fs.existsSync(tokenFile), `Vault service-token missing: ${tokenFile}`);
  const tokenLen = fs.readFileSync(tokenFile, 'utf8').trim().length;
  assert.equal(tokenLen, 64, `Expected 64-char hex service-token, got length ${tokenLen}`);

  const entries = fs.readdirSync(vaultDir).filter((name) => !name.endsWith('-wal') && !name.endsWith('-shm'));
  assert.ok(entries.length >= 2, `Expected service-token + vault key/db files in ${vaultDir}, found: ${entries.join(', ')}`);

  if (process.platform === 'win32') {
    const targets = [vaultDir, ...fs.readdirSync(vaultDir).map((name) => path.join(vaultDir, name))];
    const forbidden = /(BUILTIN\\Users|NT AUTHORITY\\Authenticated Users|\bEveryone\b|S-1-1-0|S-1-5-32-545)/i;
    const icaclsBin = windowsSystemTool('icacls.exe');
    for (const target of targets) {
      const acl = execFileSync(icaclsBin, [target], { encoding: 'utf8', windowsHide: true });
      assert.equal(
        forbidden.test(acl),
        false,
        `Vault path ${target} has broad Windows ACE:\n${acl}`,
      );
    }
    console.log(`[SMOKE] vault_acl ok platform=win32 checked=${targets.length} files=${entries.join(',')}`);
  } else {
    const dirMode = fs.statSync(vaultDir).mode & 0o777;
    assert.equal(dirMode, 0o700, `Expected vault dir mode 0700, got 0${dirMode.toString(8)}`);
    for (const name of fs.readdirSync(vaultDir)) {
      const full = path.join(vaultDir, name);
      const stat = fs.statSync(full);
      if (stat.isFile()) {
        const mode = stat.mode & 0o777;
        assert.equal(mode & 0o077, 0, `Vault file ${name} has group/other permissions: 0${mode.toString(8)}`);
      }
    }
    console.log(`[SMOKE] vault_acl ok platform=${process.platform} dir_mode=0700 files=${entries.join(',')}`);
  }
}

async function verifyOpenInEditor(agentPort, repoDir) {
  const loginRes = await httpRequest(`http://127.0.0.1:${agentPort}/api/auth/login`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: '{}',
  });
  assert.equal(loginRes.status, 200, `Local login failed: status=${loginRes.status} body=${loginRes.body}`);
  const loginJson = JSON.parse(loginRes.body);
  assert.ok(typeof loginJson.token === 'string' && loginJson.token.length > 0, 'Local login did not return a token');

  const callEditor = async (payload) => {
    const res = await httpRequest(`http://127.0.0.1:${agentPort}/api/workspace-editor`, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        Authorization: `Bearer ${loginJson.token}`,
      },
      body: JSON.stringify(payload),
    });
    assert.equal(res.status, 200, `POST /api/workspace-editor (${payload.op}/${payload.editor || ''}) failed: status=${res.status} body=${res.body}`);
    return JSON.parse(res.body);
  };

  const vscode = await callEditor({
    workspace_path: '_users/default/Chats/smoke-proj',
    op: 'resolve',
    editor: 'vscode',
    repo: 'app',
    file: 'hello.txt',
    line: 1,
  });
  assert.equal(vscode.available, true, `VS Code editor unavailable: ${JSON.stringify(vscode)}`);
  assert.equal(
    normalizeEditorUrl(vscode.launch?.url),
    vscode.launch?.url,
    `desktop/lib/editorOpen rejected server URL: ${vscode.launch?.url}`,
  );
  assert.ok(vscode.launch.url.startsWith('vscode://file/') && vscode.launch.url.endsWith('/hello.txt:1'), `Unexpected VS Code URL: ${vscode.launch.url}`);

  const jetbrains = await callEditor({
    workspace_path: '_users/default/Chats/smoke-proj',
    op: 'resolve',
    editor: 'jetbrains',
    repo: 'app',
    file: 'hello.txt',
    line: 1,
  });
  const jbCmd = jetbrainsCommand(jetbrains.launch?.jetbrains, process.platform);
  assert.ok(jbCmd, `desktop/lib/editorOpen rejected JetBrains payload: ${JSON.stringify(jetbrains.launch)}`);
  assert.equal(jbCmd.bin, process.platform === 'win32' ? 'idea64.exe' : 'idea');

  const reveal = await callEditor({
    workspace_path: '_users/default/Chats/smoke-proj',
    op: 'reveal',
    file: 'app',
  });
  const normPath = (p) => {
    const resolved = fs.realpathSync.native(p);
    return process.platform === 'win32' ? resolved.toLowerCase() : resolved;
  };
  assert.equal(
    normPath(reveal.launch?.reveal),
    normPath(repoDir),
    `Reveal path mismatch: got=${reveal.launch?.reveal} want=${repoDir}`,
  );
  console.log(`[SMOKE] open_in_editor ok vscode_url=${vscode.launch.url} jetbrains_bin=${jbCmd.bin} reveal=${reveal.launch.reveal}`);
}

function verifyInstalledCLIAndLocalTransport(exePath, cliTarget, stubContent) {
  assert.ok(fs.existsSync(cliTarget), `Installed CLI missing at ${cliTarget}`);
  const st = fs.lstatSync(cliTarget);
  if (st.isSymbolicLink()) {
    const linkDest = fs.readlinkSync(cliTarget);
    const wantBundled = path.join(path.dirname(exePath), 'resources', 'bin', 'agentworks');
    assert.equal(
      fs.realpathSync.native(linkDest),
      fs.realpathSync.native(wantBundled),
      `CLI symlink ${cliTarget} -> ${linkDest}, expected ${wantBundled}`,
    );
  } else {
    const installedBytes = fs.readFileSync(cliTarget);
    assert.equal(
      installedBytes.equals(stubContent),
      false,
      `Installed CLI at ${cliTarget} was not overwritten over the pre-existing stub`,
    );
  }

  const cleanEnv = { ...process.env };
  delete cleanEnv.AGENTWORKS_CONFIG;
  delete cleanEnv.AGENTWORKS_SERVER;
  delete cleanEnv.AGENTWORKS_TOKEN;

  const verOut = execFileSync(cliTarget, ['--version'], {
    encoding: 'utf8',
    env: cleanEnv,
    timeout: 15000,
    windowsHide: true,
  }).trim();
  assert.ok(verOut.startsWith('agentworks version '), `Unexpected CLI --version output: ${verOut}`);

  // Run the installed CLI with no login; it must discover the running app's
  // local Unix socket (Linux) or named pipe (Windows) and succeed.
  const agentsOut = execFileSync(cliTarget, ['agents', '--json'], {
    encoding: 'utf8',
    env: cleanEnv,
    timeout: 20000,
    windowsHide: true,
  });
  const parsed = JSON.parse(agentsOut);
  assert.ok(parsed && typeof parsed === 'object' && ('agents' in parsed || 'directories' in parsed), `Unexpected agents --json output: ${agentsOut}`);
  console.log(`[SMOKE] cli_install_and_local_transport ok platform=${process.platform} target=${cliTarget} version="${verOut}"`);
}

function verifyTray(userDataDir, combinedOutput) {
  const mainLog = readTail(path.join(userDataDir, 'logs', 'main.log'), 64000);
  const combined = `${mainLog}\n${combinedOutput}`;
  const expected = `[TRAY] event=created platform=${process.platform} icon_size=24`;
  assert.equal(
    combined.includes('[TRAY] event=create_refused'),
    false,
    `Tray creation was refused in logs:\n${combined}`,
  );
  assert.ok(
    combined.includes(expected),
    `Expected tray creation log line "${expected}" not found.\nmain.log:\n${mainLog}\nstdout/stderr:\n${combinedOutput}`,
  );
  console.log(`[SMOKE] tray ok log="${expected}"`);
}

async function stopProcessTree(child) {
  if (!child || child.exitCode !== null) return;
  if (process.platform === 'win32') {
    try {
      execFileSync(windowsSystemTool('taskkill.exe'), ['/T', '/F', '/PID', String(child.pid)], { stdio: 'ignore', windowsHide: true });
    } catch {
      try { child.kill(); } catch {}
    }
    return;
  }
  try { child.kill('SIGTERM'); } catch {}
  for (let i = 0; i < 50 && child.exitCode === null; i += 1) {
    await sleep(100);
  }
  if (child.exitCode === null) {
    try { child.kill('SIGKILL'); } catch {}
  }
}

async function main() {
  const args = parseArgs(process.argv.slice(2));
  verifyInstalledResources(args.exe);

  const userDataDir = fs.mkdtempSync(path.join(os.tmpdir(), 'aw-smoke-'));
  const docsDir = path.join(userDataDir, 'workspace-docs');
  const repoDir = path.join(docsDir, '_users', 'default', 'Chats', 'smoke-proj', 'app');
  fs.mkdirSync(repoDir, { recursive: true });
  execFileSync('git', ['init', '-q'], { cwd: repoDir, windowsHide: true });
  fs.writeFileSync(path.join(repoDir, 'hello.txt'), 'hello smoke\n', 'utf8');

  // Pre-plant a fake older AgentWorks CLI containing the Go module marker so
  // startup proves the packaged app overwrites an existing CLI on this OS.
  const { target: cliTarget } = bundledCLITarget(os.homedir(), { platform: process.platform, env: process.env });
  fs.mkdirSync(path.dirname(cliTarget), { recursive: true });
  const stubContent = Buffer.concat([Buffer.from('#!/bin/sh\n# stale-agentworks-cli\n'), CLI_MODULE_MARKER, Buffer.from('\n')]);
  try { fs.unlinkSync(cliTarget); } catch {}
  fs.writeFileSync(cliTarget, stubContent, { mode: 0o755 });

  let combinedOutput = '';
  const appendOutput = (chunk) => {
    combinedOutput += chunk.toString('utf8');
    if (combinedOutput.length > 64000) combinedOutput = combinedOutput.slice(-64000);
  };

  const child = spawn(args.exe, args.extraArgs, {
    env: {
      ...process.env,
      RUNLOOP_USER_DATA_DIR: userDataDir,
      RUNLOOP_DOCS_DIR: docsDir,
      CLI_UPDATE_ENABLED: 'false',
      ELECTRON_ENABLE_LOGGING: '1',
    },
    stdio: ['ignore', 'pipe', 'pipe'],
    windowsHide: true,
  });
  child.stdout.on('data', appendOutput);
  child.stderr.on('data', appendOutput);

  try {
    const deadline = Date.now() + args.timeoutMs;
    let agentPort = 45678;
    let workspacePort = 45679;
    let vaultPort = 45680;
    let vaultOk = false;
    let workspaceOk = false;
    let agentOk = false;

    while (Date.now() < deadline) {
      if (child.exitCode !== null) {
        throw new Error(`AgentWorks exited prematurely with code ${child.exitCode}`);
      }
      try {
        const cfg = JSON.parse(fs.readFileSync(path.join(userDataDir, 'config.json'), 'utf8'));
        if (cfg.localPorts?.agent) agentPort = cfg.localPorts.agent;
        if (cfg.localPorts?.vault) vaultPort = cfg.localPorts.vault;
      } catch {}
      const wsMatch = combinedOutput.match(/Workspace server started on dynamic port:\s*(\d+)/);
      if (wsMatch) workspacePort = Number(wsMatch[1]);

      vaultOk = await pollOk(`http://127.0.0.1:${vaultPort}/healthz`);
      workspaceOk = await pollOk(`http://127.0.0.1:${workspacePort}/health`);
      agentOk = await pollOk(`http://127.0.0.1:${agentPort}/api/health`);
      if (vaultOk && workspaceOk && agentOk) break;
      await sleep(500);
    }

    assert.ok(vaultOk, `Vault did not become healthy on http://127.0.0.1:${vaultPort}/healthz`);
    assert.ok(workspaceOk, `Workspace server did not become healthy on http://127.0.0.1:${workspacePort}/health`);
    assert.ok(agentOk, `Agent server did not become healthy on http://127.0.0.1:${agentPort}/api/health`);
    console.log(`[SMOKE] launch_and_health ok agent=${agentPort} workspace=${workspacePort} vault=${vaultPort}`);

    const rootRes = await httpRequest(`http://127.0.0.1:${agentPort}/`);
    assert.equal(rootRes.status, 200, `Frontend root returned HTTP ${rootRes.status}`);
    assert.ok(rootRes.body.includes('id="root"'), 'Frontend HTML missing root container');
    console.log(`[SMOKE] frontend_root ok status=200 bytes=${rootRes.body.length}`);

    verifyVaultStateAndACLs(userDataDir);
    await verifyOpenInEditor(agentPort, repoDir);
    verifyInstalledCLIAndLocalTransport(args.exe, cliTarget, stubContent);
    verifyTray(userDataDir, combinedOutput);
    console.log(`[SMOKE] ALL CHECKS PASSED platform=${process.platform}`);
  } catch (err) {
    console.error('[SMOKE] FAILURE:', err && err.stack ? err.stack : err);
    console.error('--- main.log ---\n' + readTail(path.join(userDataDir, 'logs', 'main.log')));
    console.error('--- vault.log ---\n' + readTail(path.join(userDataDir, 'logs', 'vault.log')));
    console.error('--- workspace.log ---\n' + readTail(path.join(userDataDir, 'logs', 'workspace.log')));
    console.error('--- agent.log ---\n' + readTail(path.join(userDataDir, 'logs', 'agent.log')));
    console.error('--- stdout/stderr ---\n' + combinedOutput.slice(-6000));
    process.exitCode = 1;
  } finally {
    await stopProcessTree(child);
    await sleep(500);
    try {
      fs.rmSync(userDataDir, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
    } catch {}
  }
}

main();
