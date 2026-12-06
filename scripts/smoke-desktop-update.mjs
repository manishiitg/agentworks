#!/usr/bin/env node
import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import fs from 'node:fs';
import http from 'node:http';
import { createRequire } from 'node:module';
import os from 'node:os';
import path from 'node:path';

const require = createRequire(import.meta.url);
const {
  desktopUpdateAsset,
  pickDesktopUpdate,
  prepareDesktopUpdate,
  releaseTag,
  verifyFileSha256,
} = require('../desktop/lib/updateInstaller');

function windowsSystemTool(name) {
  const root = String(process.env.SystemRoot || process.env.WINDIR || 'C:\\Windows').trim() || 'C:\\Windows';
  return path.win32.join(root, 'System32', name);
}

function parseArgs(argv) {
  const out = {
    exe: '',
    fromVersion: '',
    toVersion: '',
    nextAsset: '',
    nextSha256: '',
    extraArgs: [],
    timeoutMs: 120000,
  };
  for (let i = 0; i < argv.length; i += 1) {
    const a = argv[i];
    if (a === '--exe') out.exe = argv[++i] || '';
    else if (a.startsWith('--exe=')) out.exe = a.slice('--exe='.length);
    else if (a === '--from-version') out.fromVersion = argv[++i] || '';
    else if (a.startsWith('--from-version=')) out.fromVersion = a.slice('--from-version='.length);
    else if (a === '--to-version') out.toVersion = argv[++i] || '';
    else if (a.startsWith('--to-version=')) out.toVersion = a.slice('--to-version='.length);
    else if (a === '--next-asset') out.nextAsset = argv[++i] || '';
    else if (a.startsWith('--next-asset=')) out.nextAsset = a.slice('--next-asset='.length);
    else if (a === '--next-sha256') out.nextSha256 = argv[++i] || '';
    else if (a.startsWith('--next-sha256=')) out.nextSha256 = a.slice('--next-sha256='.length);
    else if (a === '--extra-arg') out.extraArgs.push(argv[++i] || '');
    else if (a.startsWith('--extra-arg=')) out.extraArgs.push(a.slice('--extra-arg='.length));
    else if (a === '--timeout-ms') out.timeoutMs = Number(argv[++i] || '120000');
    else if (a.startsWith('--timeout-ms=')) out.timeoutMs = Number(a.slice('--timeout-ms='.length));
    else throw new Error(`Unknown argument: ${a}`);
  }
  for (const key of ['exe', 'fromVersion', 'toVersion', 'nextAsset', 'nextSha256']) {
    if (!out[key]) throw new Error(`Missing required argument: ${key}`);
  }
  return out;
}

function sleep(ms) {
  return new Promise((r) => setTimeout(r, ms));
}

function readTail(filePath, maxBytes = 8000) {
  try {
    const text = fs.readFileSync(filePath, 'utf8');
    return text.length > maxBytes ? text.slice(-maxBytes) : text;
  } catch {
    return '<missing>';
  }
}

function httpGetBuffer(url, timeoutMs = 15000) {
  return new Promise((resolve, reject) => {
    const req = http.get(url, { timeout: timeoutMs }, (res) => {
      const chunks = [];
      res.on('data', (c) => chunks.push(c));
      res.on('end', () => resolve({ status: res.statusCode || 0, body: Buffer.concat(chunks) }));
    });
    req.on('timeout', () => req.destroy(new Error(`timeout fetching ${url}`)));
    req.on('error', reject);
  });
}

function downloadToFile(url, destPath, timeoutMs = 60000) {
  return new Promise((resolve, reject) => {
    const req = http.get(url, { timeout: timeoutMs }, (res) => {
      if (res.statusCode !== 200) {
        res.resume();
        reject(new Error(`HTTP ${res.statusCode} for ${url}`));
        return;
      }
      const out = fs.createWriteStream(destPath);
      res.on('error', (err) => { out.destroy(); reject(err); });
      out.on('error', reject);
      out.on('finish', () => out.close((err) => (err ? reject(err) : resolve())));
      res.pipe(out);
    });
    req.on('timeout', () => req.destroy(new Error(`timeout downloading ${url}`)));
    req.on('error', reject);
  });
}

async function pollOk(url) {
  try {
    const res = await httpGetBuffer(url, 2000);
    return res.status === 200;
  } catch {
    return false;
  }
}

async function stopProcessTree(child) {
  if (!child || child.exitCode !== null) return;
  if (process.platform === 'win32') {
    try {
      execFileSync(windowsSystemTool('taskkill.exe'), ['/T', '/F', '/PID', String(child.pid)], {
        stdio: 'ignore',
        windowsHide: true,
      });
    } catch {
      try { child.kill(); } catch {}
    }
    for (let i = 0; i < 40 && child.exitCode === null; i += 1) {
      await sleep(100);
    }
    return;
  }
  try { process.kill(-child.pid, 'SIGTERM'); } catch {
    try { child.kill('SIGTERM'); } catch {}
  }
  for (let i = 0; i < 50 && child.exitCode === null; i += 1) {
    await sleep(100);
  }
  if (child.exitCode === null) {
    try { process.kill(-child.pid, 'SIGKILL'); } catch {
      try { child.kill('SIGKILL'); } catch {}
    }
  }
}

function linuxAncestorPids() {
  const keep = new Set([process.pid]);
  let cur = process.ppid;
  for (let i = 0; i < 32 && cur > 1 && !keep.has(cur); i += 1) {
    keep.add(cur);
    try {
      const stat = fs.readFileSync(`/proc/${cur}/stat`, 'utf8');
      const rparen = stat.lastIndexOf(')');
      const fields = stat.slice(rparen + 2).split(' ');
      cur = Number(fields[1] || '0');
    } catch {
      break;
    }
  }
  return keep;
}

function cleanupRelaunchedProcesses(userDataDir, exePath) {
  if (process.platform === 'win32') {
    const ps = path.win32.join(
      String(process.env.SystemRoot || 'C:\\Windows').trim() || 'C:\\Windows',
      'System32', 'WindowsPowerShell', 'v1.0', 'powershell.exe',
    );
    try {
      execFileSync(
        ps,
        ['-NoProfile', '-NonInteractive', '-InputFormat', 'None', '-Command', 'Get-Process AgentWorks,agent-server,workspace-server,agentworks-vault -ErrorAction SilentlyContinue | Stop-Process -Force'],
        { stdio: 'ignore', windowsHide: true },
      );
    } catch {}
    return;
  }
  // Walk /proc directly so cleanup never kills this smoke runner or its xvfb/dbus ancestors.
  const keep = linuxAncestorPids();
  const needles = [userDataDir, exePath].filter(Boolean);
  let entries = [];
  try { entries = fs.readdirSync('/proc'); } catch { return; }
  for (const name of entries) {
    if (!/^\d+$/.test(name)) continue;
    const pid = Number(name);
    if (keep.has(pid)) continue;
    let cmd = '';
    try {
      cmd = fs.readFileSync(`/proc/${pid}/cmdline`, 'utf8').replace(/\0/g, ' ');
    } catch {
      continue;
    }
    let env = '';
    try {
      env = fs.readFileSync(`/proc/${pid}/environ`, 'utf8').replace(/\0/g, ' ');
    } catch {}
    if (needles.some((n) => cmd.includes(n) || env.includes(n))) {
      try { process.kill(pid, 'SIGKILL'); } catch {}
    }
  }
}

function readConfig(userDataDir) {
  try {
    return JSON.parse(fs.readFileSync(path.join(userDataDir, 'config.json'), 'utf8'));
  } catch {
    return null;
  }
}

async function waitForVersionHealthy(userDataDir, wantVersion, timeoutMs, abortCheck) {
  const deadline = Date.now() + timeoutMs;
  let lastVersion = '';
  let agentPort = 45678;
  while (Date.now() < deadline) {
    if (abortCheck) abortCheck();
    const cfg = readConfig(userDataDir);
    if (cfg?.localPorts?.agent) agentPort = cfg.localPorts.agent;
    if (cfg?.lastFrontendCacheVersion) lastVersion = String(cfg.lastFrontendCacheVersion);
    if (lastVersion === wantVersion) {
      const ok = await pollOk(`http://127.0.0.1:${agentPort}/api/health`);
      if (ok) return { agentPort, version: lastVersion };
    }
    await sleep(500);
  }
  throw new Error(`Timed out waiting for version=${wantVersion} healthy (lastVersion=${lastVersion || '<none>'}, agentPort=${agentPort})`);
}

function startFixtureServer(toVersion, assetName, nextAssetPath, nextSha256Path) {
  const tag = releaseTag(toVersion);
  const prerelease = toVersion.includes('-nightly.');
  const releasesJson = JSON.stringify([
    {
      tag_name: tag,
      draft: false,
      prerelease,
      html_url: `http://127.0.0.1/releases/${tag}`,
      body: `## What's new\n\n- Update smoke fixture ${toVersion}\n`,
      assets: [
        { name: assetName },
        { name: `${assetName}.sha256` },
      ],
    },
  ]);

  const server = http.createServer((req, res) => {
    if (req.url === '/releases') {
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(releasesJson);
      return;
    }
    if (req.url === `/download/${assetName}.sha256`) {
      res.writeHead(200, { 'Content-Type': 'text/plain; charset=utf-8' });
      fs.createReadStream(nextSha256Path).pipe(res);
      return;
    }
    if (req.url === `/download/${assetName}`) {
      const st = fs.statSync(nextAssetPath);
      res.writeHead(200, { 'Content-Type': 'application/octet-stream', 'Content-Length': st.size });
      fs.createReadStream(nextAssetPath).pipe(res);
      return;
    }
    if (req.url === `/download-tampered/${assetName}`) {
      const st = fs.statSync(nextAssetPath);
      res.writeHead(200, { 'Content-Type': 'application/octet-stream', 'Content-Length': st.size });
      let flipped = false;
      const stream = fs.createReadStream(nextAssetPath);
      stream.on('data', (chunk) => {
        if (!flipped && chunk.length > 0) {
          const copy = Buffer.from(chunk);
          copy[0] ^= 0xff;
          flipped = true;
          res.write(copy);
        } else {
          res.write(chunk);
        }
      });
      stream.on('end', () => res.end());
      stream.on('error', (err) => res.destroy(err));
      return;
    }
    res.writeHead(404);
    res.end('not found');
  });

  return new Promise((resolve, reject) => {
    server.on('error', reject);
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address();
      resolve({ server, port: addr.port });
    });
  });
}

async function main() {
  const args = parseArgs(process.argv.slice(2));
  assert.ok(fs.existsSync(args.exe), `Version N executable missing: ${args.exe}`);
  assert.ok(fs.existsSync(args.nextAsset), `Version N+1 asset missing: ${args.nextAsset}`);
  assert.ok(fs.existsSync(args.nextSha256), `Version N+1 sha256 missing: ${args.nextSha256}`);

  const userDataDir = fs.mkdtempSync(path.join(os.tmpdir(), 'aw-upd-smoke-'));
  const docsDir = path.join(userDataDir, 'workspace-docs');
  const cacheDir = path.join(userDataDir, 'updates');
  fs.mkdirSync(docsDir, { recursive: true });
  fs.mkdirSync(cacheDir, { recursive: true });

  const smokeEnv = {
    ...process.env,
    RUNLOOP_USER_DATA_DIR: userDataDir,
    RUNLOOP_DOCS_DIR: docsDir,
    CLI_UPDATE_ENABLED: 'false',
    ELECTRON_ENABLE_LOGGING: '1',
  };
  if (process.platform === 'linux') {
    smokeEnv.APPIMAGE = path.resolve(args.exe);
    smokeEnv.APPIMAGE_EXTRACT_AND_RUN = '1';
  }

  const expectedAsset = desktopUpdateAsset(args.toVersion, process.arch, process.platform, smokeEnv);
  const { server, port: fixturePort } = await startFixtureServer(
    args.toVersion,
    expectedAsset,
    args.nextAsset,
    args.nextSha256,
  );
  const fixtureBase = `http://127.0.0.1:${fixturePort}`;
  const updateLogPath = path.join(userDataDir, 'update-install.log');

  let childN = null;
  let helperDiag = '';
  let combinedOutput = '';
  const appendOutput = (chunk) => {
    combinedOutput += chunk.toString('utf8');
    if (combinedOutput.length > 64000) combinedOutput = combinedOutput.slice(-64000);
  };

  try {
    // 1. Launch installed version N and verify it boots healthy at fromVersion.
    childN = spawn(args.exe, args.extraArgs, {
      env: smokeEnv,
      detached: process.platform !== 'win32',
      stdio: ['ignore', 'pipe', 'pipe'],
      windowsHide: true,
    });
    childN.stdout.on('data', appendOutput);
    childN.stderr.on('data', appendOutput);

    const bootedN = await waitForVersionHealthy(userDataDir, args.fromVersion, args.timeoutMs, () => {
      if (childN.exitCode !== null) {
        throw new Error(`Version N exited prematurely with code ${childN.exitCode}`);
      }
    });
    console.log(`[SMOKE] update_boot_n ok platform=${process.platform} version=${bootedN.version} pid=${childN.pid} agent=${bootedN.agentPort}`);

    // 2. Discover N+1 from the local fixture and prove a tampered asset (SHA-256 mismatch) is refused.
    const relRes = await httpGetBuffer(`${fixtureBase}/releases`);
    assert.equal(relRes.status, 200, `Fixture /releases returned HTTP ${relRes.status}`);
    const releases = JSON.parse(relRes.body.toString('utf8'));
    const nightly = args.toVersion.includes('-nightly.');
    const picked = pickDesktopUpdate(releases, args.fromVersion, nightly, {
      platform: process.platform,
      arch: process.arch,
      env: smokeEnv,
    });
    assert.ok(picked, `pickDesktopUpdate did not select ${args.toVersion} from fixture`);
    assert.equal(picked.version, args.toVersion);
    assert.equal(picked.assetName, expectedAsset);

    const shaRes = await httpGetBuffer(`${fixtureBase}/download/${expectedAsset}.sha256`);
    assert.equal(shaRes.status, 200, `Fixture .sha256 returned HTTP ${shaRes.status}`);
    const sha256Text = shaRes.body.toString('utf8');

    const tamperedPath = path.join(cacheDir, `tampered-${expectedAsset}`);
    await downloadToFile(`${fixtureBase}/download-tampered/${expectedAsset}`, tamperedPath);
    await assert.rejects(
      () => verifyFileSha256(tamperedPath, sha256Text),
      /Checksum mismatch/,
      'Tampered asset was not rejected by verifyFileSha256',
    );
    fs.unlinkSync(tamperedPath);
    assert.equal(
      readConfig(userDataDir)?.lastFrontendCacheVersion,
      args.fromVersion,
      'Tampered update check must leave installed version N untouched',
    );
    console.log(`[SMOKE] update_tampered_refused ok platform=${process.platform} version=${args.toVersion} asset=${expectedAsset} reason=checksum_mismatch`);

    // 3. Download genuine N+1 from the local fixture, verify SHA-256, run detached updater, quit N, and verify N+1 relaunches.
    const verifiedPath = path.join(cacheDir, expectedAsset);
    await downloadToFile(`${fixtureBase}/download/${expectedAsset}`, verifiedPath);
    const verifiedHash = await verifyFileSha256(verifiedPath, sha256Text);
    assert.match(verifiedHash, /^[0-9a-f]{64}$/);

    const install = prepareDesktopUpdate('', args.exe, args.toVersion, verifiedPath, {
      platform: process.platform,
      env: smokeEnv,
      pid: childN.pid,
      relaunchArgs: args.extraArgs,
      logPath: updateLogPath,
    });
    const wantMode = process.platform === 'win32' ? 'windows-nsis' : 'linux-appimage';
    assert.equal(install.mode, wantMode, `Expected install.mode=${wantMode}, got ${install.mode} (${install.reason || ''})`);

    let helper;
    const detached = install.detached !== false;
    if (install.usesOwnLog) {
      helper = spawn(install.command, install.args, {
        detached,
        env: smokeEnv,
        windowsHide: Boolean(install.windowsHide),
        stdio: 'ignore',
      });
    } else {
      const logFd = fs.openSync(updateLogPath, 'a', 0o600);
      helper = spawn(install.command, install.args, {
        detached,
        env: smokeEnv,
        windowsHide: Boolean(install.windowsHide),
        stdio: ['ignore', logFd, logFd],
      });
      fs.closeSync(logFd);
    }
    helper.on('error', (e) => { helperDiag += `helper error: ${e.message}\n`; });
    helper.on('exit', (code, sig) => { helperDiag += `helper exit: code=${code} signal=${sig}\n`; });
    helper.unref();

    // Quit version N cleanly so the detached helper replaces files and relaunches N+1.
    await stopProcessTree(childN);
    childN = null;

    const bootedNext = await waitForVersionHealthy(userDataDir, args.toVersion, args.timeoutMs);
    const updateLog = readTail(updateLogPath, 16000);
    assert.ok(
      updateLog.includes('[UPDATE] event=relaunched'),
      `Expected [UPDATE] event=relaunched in update-install.log:\n${updateLog}`,
    );
    if (process.platform === 'win32') {
      assert.ok(
        updateLog.includes('[UPDATE] event=installer_exit platform=win32 code=0'),
        `Expected installer_exit code=0 in update-install.log:\n${updateLog}`,
      );
    } else {
      assert.ok(
        updateLog.includes('[UPDATE] event=replaced platform=linux mode=appimage'),
        `Expected event=replaced in update-install.log:\n${updateLog}`,
      );
    }
    console.log(`[SMOKE] update_n_to_n_plus_1 ok platform=${process.platform} mode=${install.mode} from=${args.fromVersion} to=${bootedNext.version} agent=${bootedNext.agentPort} relaunched=true`);
  } catch (err) {
    console.error('[SMOKE] UPDATE FAILURE:', err && err.stack ? err.stack : err);
    if (helperDiag) console.error('--- helper diag ---\n' + helperDiag);
    console.error('--- update-install.log ---\n' + readTail(updateLogPath));
    console.error('--- main.log ---\n' + readTail(path.join(userDataDir, 'logs', 'main.log')));
    console.error('--- agent.log ---\n' + readTail(path.join(userDataDir, 'logs', 'agent.log')));
    console.error('--- stdout/stderr (N) ---\n' + combinedOutput.slice(-6000));
    process.exitCode = 1;
  } finally {
    await new Promise((r) => server.close(() => r()));
    await stopProcessTree(childN);
    cleanupRelaunchedProcesses(userDataDir, args.exe);
    await sleep(800);
    try {
      fs.rmSync(userDataDir, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
    } catch {}
  }
}

main();
