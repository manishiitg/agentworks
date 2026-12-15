'use strict';

const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('fs');
const net = require('net');
const os = require('os');
const path = require('path');

const { localPorts, freePort, vaultState, vaultEnv, startVault, startVaultWithRetry, parseWindowsUserSID, windowsIcaclsArgs, windowsSystemTool } = require('./vault');
const { createBoundedLogWriter } = require('./boundedLog');

function listenOn(port) {
  return new Promise((resolve, reject) => {
    const server = net.createServer();
    server.once('error', reject);
    server.listen(port, '127.0.0.1', () => resolve(server));
  });
}

function closeServer(server) {
  return new Promise((resolve) => server.close(() => resolve()));
}

async function findFreePortBlock(start, count) {
  for (let base = start; base < start + 1000; base += count) {
    const servers = [];
    try {
      for (let i = 0; i < count; i++) {
        servers.push(await listenOn(base + i));
      }
      for (const s of servers) await closeServer(s);
      return base;
    } catch (_) {
      for (const s of servers) await closeServer(s);
    }
  }
  throw new Error(`Could not find ${count} consecutive free ports from ${start}`);
}

test('localPorts reserves distinct agent, workspace, and Vault ports even when defaults are busy', async () => {
  const base = await findFreePortBlock(48100, 6);
  const defaults = { agent: base, workspace: base + 1, vault: base + 2 };

  // All defaults free.
  const clean = await localPorts({}, defaults);
  assert.deepEqual(clean, { agent: base, workspace: base + 1, vault: base + 2, moved: false });

  // Workspace default busy: workspace must skip Vault's port instead of clashing,
  // and saved agent/Vault ports do not move.
  const holdWorkspace = await listenOn(base + 1);
  try {
    const res = await localPorts({ agent: base, vault: base + 2 }, defaults);
    assert.equal(res.agent, base);
    assert.equal(res.vault, base + 2);
    assert.equal(res.workspace, base + 3);
    assert.equal(res.moved, false);
    assert.equal(new Set([res.agent, res.workspace, res.vault]).size, 3);
  } finally {
    await closeServer(holdWorkspace);
  }

  // Agent default busy: agent shifts onto workspace's default, so workspace must
  // skip both agent and Vault.
  const holdAgent = await listenOn(base);
  try {
    const res = await localPorts({}, defaults);
    assert.equal(res.agent, base + 1);
    assert.equal(res.vault, base + 2);
    assert.equal(res.workspace, base + 3);
    assert.equal(new Set([res.agent, res.workspace, res.vault]).size, 3);
  } finally {
    await closeServer(holdAgent);
  }

  // Saved Vault port on workspace's default: workspace must pick another free port.
  const res = await localPorts({ agent: base, vault: base + 1 }, defaults);
  assert.equal(res.agent, base);
  assert.equal(res.vault, base + 1);
  assert.equal(res.workspace, base + 2);
  assert.equal(res.moved, false);
});

test('startVault spawns Vault once without GATEWAY_BOOTSTRAP_ONLY, waits for /healthz, and logs output', { skip: process.platform === 'win32' }, async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'awvault-'));
  try {
    const port = await freePort(48200);
    const bin = path.join(dir, 'fake-vault.sh');
    const countFile = path.join(dir, 'spawn-count');
    const script = path.join(dir, 'fake-vault.js');
    fs.writeFileSync(script, `
      const fs = require('fs');
      const http = require('http');
      fs.appendFileSync(${JSON.stringify(countFile)}, 'spawn:' + (process.env.GATEWAY_BOOTSTRAP_ONLY || '') + '\\n');
      let healthy = false;
      const srv = http.createServer((req, res) => {
        res.statusCode = req.url === '/healthz' && healthy ? 200 : 503;
        res.end();
      });
      setTimeout(() => {
        srv.listen(Number(process.env.GATEWAY_PORT), '127.0.0.1', () => {
          console.log('vault listening');
          setTimeout(() => { healthy = true; }, 80);
        });
      }, 60);
      process.on('SIGTERM', () => srv.close(() => process.exit(0)));
    `);
    fs.writeFileSync(bin, `#!/bin/sh\nexec "${process.execPath}" "${script}"\n`, { mode: 0o755 });
    const logFile = path.join(dir, 'vault.log');
    const fileLog = createBoundedLogWriter(logFile);
    let exitCalled = false;
    const child = await startVault({
      bin,
      env: { ...process.env, GATEWAY_PORT: String(port) },
      log: fileLog,
      pollMs: 20,
      readyTimeoutMs: 5000,
      onExit: () => { exitCalled = true; },
    });
    // Vault must already be answering 200 on /healthz by the time startVault resolves.
    const status = await new Promise((resolve, reject) => {
      const req = require('http').get(`http://127.0.0.1:${port}/healthz`, (res) => {
        res.resume();
        resolve(res.statusCode);
      });
      req.on('error', reject);
    });
    assert.equal(status, 200);
    assert.equal(exitCalled, false);

    const exited = new Promise((r) => child.on('exit', r));
    child.kill('SIGTERM');
    await exited;

    const lines = fs.readFileSync(countFile, 'utf8').trim().split('\n');
    assert.deepEqual(lines, ['spawn:']);
    assert.equal(exitCalled, true);
    assert.match(fs.readFileSync(logFile, 'utf8'), /vault listening/);
    assert.match(fs.readFileSync(logFile, 'utf8'), /vault exited/);

    // Early crash before /healthz rejects immediately and does not trigger onExit.
    const crashBin = path.join(dir, 'crash-vault.sh');
    fs.writeFileSync(crashBin, '#!/bin/sh\necho "fatal init error" >&2\nexit 2\n', { mode: 0o755 });
    let crashOnExit = false;
    await assert.rejects(
      startVault({
        bin: crashBin,
        env: { ...process.env, GATEWAY_PORT: String(port) },
        log: fileLog,
        pollMs: 20,
        readyTimeoutMs: 5000,
        onExit: () => { crashOnExit = true; },
      }),
      /Vault stopped before startup completed \(exit 2/,
    );
    assert.equal(crashOnExit, false);

    // Timeout kills the child and does not trigger onExit.
    const hangBin = path.join(dir, 'hang-vault.sh');
    fs.writeFileSync(hangBin, '#!/bin/sh\nexec sleep 30\n', { mode: 0o755 });
    let hangOnExit = false;
    await assert.rejects(
      startVault({
        bin: hangBin,
        env: { ...process.env, GATEWAY_PORT: String(port) },
        log: fileLog,
        pollMs: 20,
        readyTimeoutMs: 120,
        onExit: () => { hangOnExit = true; },
      }),
      /Not ready: Vault/,
    );
    await new Promise((r) => setTimeout(r, 60));
    assert.equal(hangOnExit, false);

    await assert.rejects(
      startVault({ bin: path.join(dir, 'missing-vault'), env: process.env, log: fileLog }),
      /ENOENT/,
    );
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
});

test('startVaultWithRetry moves to the next free port when another socket grabs the probed port (#8182)', { skip: process.platform === 'win32' }, async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'awvault-retry-'));
  const base = await findFreePortBlock(48300, 4);
  const blocker = await listenOn(base);
  blocker.on('connection', (sock) => sock.destroy());
  try {
    const script = path.join(dir, 'bind-vault.js');
    const bin = path.join(dir, 'bind-vault.sh');
    fs.writeFileSync(script, `
      const http = require('http');
      const port = Number(process.env.GATEWAY_PORT);
      const srv = http.createServer((req, res) => {
        res.statusCode = req.url === '/healthz' ? 200 : 404;
        res.end();
      });
      srv.on('error', (err) => {
        console.error('gateway: listen tcp 127.0.0.1:' + port + ': bind: address already in use (' + err.code + ')');
        process.exit(1);
      });
      srv.listen(port, '127.0.0.1', () => console.log('gateway: listening on 127.0.0.1:' + port));
      process.on('SIGTERM', () => srv.close(() => process.exit(0)));
    `);
    fs.writeFileSync(bin, `#!/bin/sh\nexec "${process.execPath}" "${script}"\n`, { mode: 0o755 });
    const logFile = path.join(dir, 'vault.log');
    const fileLog = createBoundedLogWriter(logFile);

    // Single attempt tags the bind collision as EADDRINUSE so the retry loop can recover.
    let singleOnExit = false;
    await assert.rejects(
      startVault({
        bin,
        env: { ...process.env, GATEWAY_PORT: String(base) },
        log: fileLog,
        pollMs: 20,
        readyTimeoutMs: 5000,
        onExit: () => { singleOnExit = true; },
      }),
      (err) => err && err.code === 'EADDRINUSE',
    );
    assert.equal(singleOnExit, false);

    // Retry skips the taken sibling port (base + 1) and lands cleanly on base + 2.
    const retries = [];
    let retryOnExit = false;
    const result = await startVaultWithRetry({
      bin,
      port: base,
      takenPorts: [base + 1],
      buildEnv: (p) => ({ ...process.env, GATEWAY_PORT: String(p) }),
      log: fileLog,
      pollMs: 20,
      readyTimeoutMs: 5000,
      onExit: () => { retryOnExit = true; },
      onPortRetry: (info) => retries.push(info),
    });
    assert.equal(result.retried, true);
    assert.equal(result.port, base + 2);
    assert.deepEqual(retries, [{ from: base, to: base + 2, attempt: 1 }]);
    assert.equal(retryOnExit, false);

    const exited = new Promise((r) => result.child.on('exit', r));
    result.child.kill('SIGTERM');
    await exited;
    assert.equal(retryOnExit, true);
  } finally {
    await closeServer(blocker);
    fs.rmSync(dir, { recursive: true, force: true });
  }
});

test('vaultState and vaultEnv strip inherited gateway vars and keep private permissions', () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'awvault-state-'));
  try {
    const state = vaultState(dir);
    assert.equal(fs.readFileSync(state.tokenFile, 'utf8').length, 64);
    const env = vaultEnv({
      inherited: { PATH: '/usr/bin', GATEWAY_PORT: '9999', VAULT_OLD: '1', CAPLAYER_X: '2' },
      port: 45680,
      agentPort: 45678,
      stateDir: state.dir,
      tokenFile: state.tokenFile,
      docsDir: '/tmp/docs',
    });
    assert.equal(env.GATEWAY_PORT, '45680');
    assert.equal(env.GATEWAY_BIND, '127.0.0.1');
    assert.equal(env.GATEWAY_PUBLIC_URL, 'http://127.0.0.1:45680');
    assert.equal(env.GATEWAY_PRODUCT_URL, 'http://127.0.0.1:45678');
    assert.equal(env.VAULT_OLD, undefined);
    assert.equal(env.CAPLAYER_X, undefined);
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
});

test('Windows vaultState applies owner-only DACL via icacls before writing token bytes and refuses on ACL error', () => {
  assert.equal(parseWindowsUserSID('"DESKTOP\\alice","S-1-5-21-100-200-300-1001"\r\n'), 'S-1-5-21-100-200-300-1001');
  assert.throws(() => parseWindowsUserSID('"DESKTOP\\alice","bad-sid"'), /SID/);

  const dirArgs = windowsIcaclsArgs('C:\\state\\vault', 'S-1-5-21-1-2-3-1001', true);
  assert.deepEqual(dirArgs, [
    'C:\\state\\vault',
    '/inheritance:r',
    '/grant:r',
    '*S-1-5-18:(OI)(CI)F',
    '*S-1-5-32-544:(OI)(CI)F',
    '*S-1-5-21-1-2-3-1001:(OI)(CI)F',
  ]);
  assert.equal(dirArgs.some(a => /Everyone|Users|S-1-1-0|S-1-5-32-545/i.test(a)), false);

  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'awvault-win-'));
  try {
    assert.equal(windowsSystemTool('whoami.exe', { SystemRoot: 'C:\\Windows' }), 'C:\\Windows\\System32\\whoami.exe');
    assert.equal(windowsSystemTool('icacls.exe', { SystemRoot: 'relative\\bad' }), 'C:\\Windows\\System32\\icacls.exe');

    const calls = [];
    const tokenSizesAtAcl = [];
    const state = vaultState(dir, {
      platform: 'win32',
      execFileSync: (cmd, args) => {
        calls.push([cmd, args]);
        if (cmd.toLowerCase().endsWith('\\system32\\whoami.exe')) return '"HOST\\owner","S-1-5-21-111-222-333-1001"\r\n';
        if (cmd.toLowerCase().endsWith('\\system32\\icacls.exe') && args[0].endsWith('service-token')) {
          tokenSizesAtAcl.push(fs.statSync(args[0]).size);
        }
        return '';
      },
    });
    assert.equal(tokenSizesAtAcl[0], 0, 'token file must be empty when owner-only ACL is applied');
    assert.equal(fs.readFileSync(state.tokenFile, 'utf8').length, 64);
    const icaclsCalls = calls.filter(([cmd]) => cmd.toLowerCase().endsWith('\\system32\\icacls.exe'));
    assert.equal(icaclsCalls.length, 2);
    assert.ok(icaclsCalls[0][1].includes('/inheritance:r'));
    assert.ok(icaclsCalls[1][1].includes('*S-1-5-21-111-222-333-1001:F'));

    // Failing ACL must stop token creation (fail closed).
    const failDir = path.join(dir, 'fail');
    assert.throws(() => vaultState(failDir, {
      platform: 'win32',
      execFileSync: (cmd) => {
        if (cmd.toLowerCase().endsWith('\\system32\\whoami.exe')) return '"HOST\\owner","S-1-5-21-111-222-333-1001"\r\n';
        throw new Error('icacls denied');
      },
    }), /icacls denied/);
    assert.equal(fs.existsSync(path.join(failDir, 'vault', 'service-token')), false);
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
});
