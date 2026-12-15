'use strict';

// Every Mac runs its own Vault (owner, 5 Nov): the packaged agentworks-vault
// beside the agent, in the same private platform mode the source launcher
// (agent_go/run_server_with_logging.sh) uses. Vault prints no port line, so it
// is started on a port chosen here and is ready once /healthz answers.

const crypto = require('crypto');
const fs = require('fs');
const path = require('path');
const { execFileSync, spawn } = require('child_process');
const net = require('net');
const { waitForHealth } = require('./health');

const AGENT_PORT = 45678;
const WORKSPACE_PORT = 45679;
const VAULT_PORT = 45680;

// localPorts keeps the agent and Vault on the ports they used last time, so the
// sign-in addresses apps saved in Vault keep matching, and picks a distinct port
// for workspace in the same pass so parallel startup cannot collide when a default
// port is busy. A saved agent/Vault port that is busy now is replaced by a free
// one and saved; moved says a saved one changed.
async function localPorts(saved = {}, defaults = {}) {
  const agentDefault = defaults.agent || AGENT_PORT;
  const workspaceDefault = defaults.workspace || WORKSPACE_PORT;
  const vaultDefault = defaults.vault || VAULT_PORT;
  const agent = await freePort(saved.agent || agentDefault);
  const vault = await freePort(saved.vault || vaultDefault, [agent]);
  const workspace = await freePort(workspaceDefault, [agent, vault]);
  const moved = Boolean(saved.agent && saved.agent !== agent || saved.vault && saved.vault !== vault);
  return { agent, workspace, vault, moved };
}

// freePort is the first port from preferred on that can be bound on 127.0.0.1, where both servers listen
// (detect-port also answers "free" for a port another program holds only on 127.0.0.1).
async function freePort(preferred, taken = []) {
  for (let port = preferred; port < preferred + 200; port++) {
    if (taken.includes(port)) continue;
    const ok = await new Promise((resolve) => {
      const probe = net.createServer();
      probe.once('error', () => resolve(false));
      probe.listen(port, '127.0.0.1', () => probe.close(() => resolve(true)));
    });
    if (ok) return port;
  }
  throw new Error(`No free local port near ${preferred}. Quit other programs using ports ${preferred}+ and open AgentWorks again.`);
}

const WINDOWS_SID_RE = /^S-1-5-\d+(?:-\d+)+$/;
const WINDOWS_ABS_ROOT_RE = /^[A-Za-z]:\\/;

function windowsSystemTool(name, env = process.env) {
  const candidate = String((env && (env.SystemRoot || env.WINDIR)) || '').trim();
  const root = WINDOWS_ABS_ROOT_RE.test(candidate) ? candidate : 'C:\\Windows';
  return path.win32.join(root, 'System32', name);
}

function parseWindowsUserSID(output) {
  const line = String(output || '').trim().split(/\r?\n/).find(Boolean) || '';
  const match = line.match(/"([^"]+)","([^"]+)"/);
  const sid = match ? match[2].trim() : '';
  if (!WINDOWS_SID_RE.test(sid)) {
    throw new Error('Could not resolve current Windows user SID for Vault ACL');
  }
  return sid;
}

function windowsIcaclsArgs(targetPath, userSid, isDir) {
  if (!WINDOWS_SID_RE.test(String(userSid || ''))) {
    throw new Error('Invalid Windows user SID for Vault ACL');
  }
  const perm = isDir ? '(OI)(CI)F' : 'F';
  return [
    targetPath,
    '/inheritance:r',
    '/grant:r',
    `*S-1-5-18:${perm}`,
    `*S-1-5-32-544:${perm}`,
    `*${userSid}:${perm}`,
  ];
}

function protectWindowsPath(targetPath, isDir, run = execFileSync) {
  const op = isDir ? 'dir' : 'file';
  const whoamiBin = windowsSystemTool('whoami.exe');
  const icaclsBin = windowsSystemTool('icacls.exe');
  let userSid;
  try {
    const out = run(whoamiBin, ['/user', '/fo', 'csv', '/nh'], { encoding: 'utf8', windowsHide: true });
    userSid = parseWindowsUserSID(out);
  } catch (err) {
    console.warn(`[VAULT] event=acl_refused op=${op} reason=whoami_failed`);
    throw err;
  }
  try {
    run(icaclsBin, windowsIcaclsArgs(targetPath, userSid, isDir), { encoding: 'utf8', windowsHide: true });
  } catch (err) {
    console.warn(`[VAULT] event=acl_refused op=${op} reason=icacls_failed`);
    throw err;
  }
}

// vaultState makes the private state folder and the service credential the agent
// and Vault share (64 hex characters, owner-only). On Windows, owner-only DACLs
// are applied before writing any secret bytes.
function vaultState(stateRoot, opts = {}) {
  const platform = opts.platform || process.platform;
  const run = opts.execFileSync || execFileSync;
  const dir = path.join(stateRoot, 'vault');
  fs.mkdirSync(dir, { recursive: true, mode: 0o700 });
  if (platform === 'win32') {
    protectWindowsPath(dir, true, run);
  } else {
    fs.chmodSync(dir, 0o700);
  }
  const tokenFile = path.join(dir, 'service-token');
  const needsToken = !fs.existsSync(tokenFile) || fs.statSync(tokenFile).size === 0;
  if (needsToken) {
    // Pre-create empty file and restrict ACL before writing token bytes.
    fs.writeFileSync(tokenFile, '', { mode: 0o600 });
    if (platform === 'win32') {
      protectWindowsPath(tokenFile, false, run);
    } else {
      fs.chmodSync(tokenFile, 0o600);
    }
    fs.writeFileSync(tokenFile, crypto.randomBytes(32).toString('hex'), { mode: 0o600 });
  } else if (platform === 'win32') {
    protectWindowsPath(tokenFile, false, run);
  } else {
    fs.chmodSync(tokenFile, 0o600);
  }
  return { dir, tokenFile };
}

// vaultEnv drops inherited Vault settings so only this installation's apply.
function vaultEnv({ inherited, port, agentPort, stateDir, tokenFile, docsDir }) {
  const env = {};
  for (const [key, value] of Object.entries(inherited)) {
    if (!key.startsWith('GATEWAY_') && !key.startsWith('VAULT_') && !key.startsWith('CAPLAYER_')) env[key] = value;
  }
  return {
    ...env,
    GATEWAY_PORT: String(port),
    GATEWAY_BIND: '127.0.0.1',
    GATEWAY_PUBLIC_URL: `http://127.0.0.1:${port}`,
    GATEWAY_AUTH_MODE: 'platform',
    GATEWAY_PRODUCT_URL: `http://127.0.0.1:${agentPort}`,
    GATEWAY_STATE_DIR: stateDir,
    GATEWAY_HUMAN_TOKEN_FILE: tokenFile,
    // The Vault chat project, as on servers and the source launcher.
    GATEWAY_WORKSPACE_DIR: path.join(docsDir, '_users', 'default', 'Chats', 'CapLayer'),
    VAULT_AUDIT_PROVIDER: 'sqlite',
    // This Mac's own Vault may start the person's command MCP servers (imported from Claude, Codex or Cursor).
    GATEWAY_ALLOW_LOCAL_COMMANDS: '1',
  };
}

const ADDR_IN_USE_RE = /address already in use|EADDRINUSE|Only one usage of each socket address/i;

// startVault launches agentworks-vault directly and waits until /healthz answers
// 200 (so SQLite, the Platform group, and the listener are ready before the
// agent starts) without a separate GATEWAY_BOOTSTRAP_ONLY pre-run.
function startVault({ bin, env, log, onExit, readyUrl, readyTimeoutMs = 30000, pollMs = 50 }) {
  const healthUrl = readyUrl !== undefined
    ? readyUrl
    : (env && env.GATEWAY_PORT ? `http://127.0.0.1:${env.GATEWAY_PORT}/healthz` : '');
  return new Promise((resolve, reject) => {
    const child = spawn(bin, [], { env, stdio: ['ignore', 'pipe', 'pipe'] });
    let addrInUse = false;
    let tail = '';
    const recordOutput = (d) => {
      log.write(d);
      if (!addrInUse) {
        tail = (tail + d.toString('utf8')).slice(-2048);
        if (ADDR_IN_USE_RE.test(tail)) addrInUse = true;
      }
    };
    child.stdout.on('data', recordOutput);
    child.stderr.on('data', recordOutput);
    let settled = false;
    let ready = false;
    let exited = false;
    let exitReason = '';
    const finish = (err) => {
      if (settled) return;
      settled = true;
      if (err) reject(err);
      else resolve(child);
    };
    child.on('error', (err) => {
      exitReason = err && err.message ? err.message : String(err);
      finish(err);
    });
    child.on('exit', (code, signal) => {
      exited = true;
      exitReason = `Vault stopped before startup completed (exit ${code}, signal ${signal || 'none'}). Check vault.log for the cause.`;
      if (ready && onExit) {
        log.write(`\n=== vault exited code=${code} signal=${signal} ===\n`);
        onExit(code, signal);
      }
    });
    // Finalize pre-ready failures on 'close' so stdio drains before checking addrInUse.
    child.on('close', (code, signal) => {
      if (!ready) {
        log.write(`\n=== vault exited code=${code} signal=${signal} ===\n`);
      }
      if (!settled) {
        exitReason = `Vault stopped before startup completed (exit ${code}, signal ${signal || 'none'}). Check vault.log for the cause.`;
        const err = new Error(exitReason);
        if (addrInUse) err.code = 'EADDRINUSE';
        finish(err);
      }
    });
    child.once('spawn', () => {
      if (!healthUrl) {
        ready = true;
        finish(null);
        return;
      }
      waitForHealth({
        checks: [{ name: 'Vault', url: healthUrl }],
        timeoutMs: readyTimeoutMs,
        pollMs,
        initialDelayMs: 0,
        isAlive: () => exitReason || null,
        hint: 'Check vault.log for the cause.',
      }).then(
        () => {
          ready = true;
          finish(null);
        },
        (err) => {
          if (!exited) {
            try { child.kill('SIGTERM'); } catch (_) {}
            finish(err);
          }
        },
      );
    });
  });
}

// startVaultWithRetry retries on another free loopback port when another socket grabs
// the probed port in the window between freePort() and Vault's listen() (#8182).
async function startVaultWithRetry({
  bin,
  port,
  takenPorts = [],
  maxAttempts = 5,
  buildEnv,
  log,
  onExit,
  onPortRetry,
  readyUrl,
  readyTimeoutMs,
  pollMs,
  findPort = freePort,
  launch = startVault,
}) {
  let currentPort = port;
  const tried = [...takenPorts];
  for (let attempt = 1; attempt <= maxAttempts; attempt++) {
    try {
      const child = await launch({
        bin,
        env: buildEnv(currentPort),
        log,
        onExit,
        readyUrl,
        readyTimeoutMs,
        pollMs,
      });
      return { child, port: currentPort, retried: attempt > 1 };
    } catch (err) {
      if (err && err.code === 'EADDRINUSE' && attempt < maxAttempts) {
        tried.push(currentPort);
        const nextPort = await findPort(currentPort + 1, tried);
        if (onPortRetry) onPortRetry({ from: currentPort, to: nextPort, attempt });
        currentPort = nextPort;
        continue;
      }
      throw err;
    }
  }
}

module.exports = { localPorts, freePort, vaultState, vaultEnv, startVault, startVaultWithRetry, parseWindowsUserSID, windowsIcaclsArgs, windowsSystemTool, protectWindowsPath, AGENT_PORT, WORKSPACE_PORT, VAULT_PORT };
