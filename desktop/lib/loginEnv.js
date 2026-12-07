'use strict';

// GUI-launched desktop apps inherit a minimal PATH (no Homebrew, no nvm, no
// ~/.local/bin on Mac/Linux; stale or missing profile PATH on Windows), so
// spawned CLIs like `claude`, `codex`, `agy`, `pi`, `muse` are not found.
// Read the user's real login-shell / PowerShell-profile environment at startup
// (with slow-profile retry, graceful SIGTERM before SIGKILL, and wake-from-sleep
// recovery). Vendor CLI fallback directories are owned by agent-server
// (runtime_lookup.go) and merged via mergePathDirs once the server is ready.
//
// Shared by desktop shells and their spawned tools.

const { spawn } = require('child_process');
const fs = require('fs');
const path = require('path');

const BEGIN = '__AW_ENV_BEGIN__';
const END = '__AW_ENV_END__';

const DEFAULT_TIMEOUT_MS = 5000;
const DEFAULT_SLOW_TIMEOUT_MS = 20000;
const DEFAULT_TERMINATE_GRACE_MS = 1000;
const LAUNCHCTL_TIMEOUT_MS = 2000;

const WINDOWS_PROFILE_ENV_NAMES = Object.freeze([
  'PATH',
  'FNM_DIR',
  'FNM_MULTISHELL_PATH',
  'VOLTA_HOME',
  'PNPM_HOME',
  'NVM_HOME',
  'NVM_SYMLINK',
]);

function windowsStartMarker(name) {
  return `__AW_WIN_ENV_${name}_BEGIN__`;
}

function windowsEndMarker(name) {
  return `__AW_WIN_ENV_${name}_END__`;
}

// parseEnvBlock extracts the NUL-separated KEY=VALUE pairs between the two
// markers. Markers isolate the env block even when the user's shell rc echoes
// extra text to stdout (ssh-agent banners, "Agent pid …", greeters).
function parseEnvBlock(stdout, begin = BEGIN, end = END) {
  const beginIdx = stdout.indexOf(begin);
  const endIdx = stdout.indexOf(end);
  if (beginIdx === -1 || endIdx === -1 || endIdx < beginIdx) return {};
  const block = stdout.slice(beginIdx + begin.length, endIdx);
  const out = {};
  for (const entry of block.split('\0')) {
    if (!entry) continue;
    const eq = entry.indexOf('=');
    if (eq <= 0) continue;
    out[entry.slice(0, eq)] = entry.slice(eq + 1);
  }
  return out;
}

function windowsShellCaptureCommand(names = WINDOWS_PROFILE_ENV_NAMES, { includeRegistryPath = false } = {}) {
  const lines = [
    "$ErrorActionPreference = 'SilentlyContinue'",
    'try { [Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false) } catch {}',
  ];
  for (const name of names) {
    lines.push(`Write-Output '${windowsStartMarker(name)}'`);
    if (name === 'PATH' && includeRegistryPath) {
      lines.push(
        "$u = [Environment]::GetEnvironmentVariable('Path','User'); " +
        "$m = [Environment]::GetEnvironmentVariable('Path','Machine'); " +
        "$v = (($u, $m, $env:Path) | Where-Object { $_ -and $_.Length -gt 0 }) -join ';'; " +
        'if ($v.Length -gt 0) { Write-Output $v }'
      );
    } else {
      lines.push(`$v = [Environment]::GetEnvironmentVariable('${name}'); if ($null -ne $v -and $v.Length -gt 0) { Write-Output $v }`);
    }
    lines.push(`Write-Output '${windowsEndMarker(name)}'`);
  }
  return lines.join('; ');
}

function parseWindowsEnvBlock(stdout, names = WINDOWS_PROFILE_ENV_NAMES) {
  const out = {};
  const text = String(stdout || '');
  for (const name of names) {
    const startMark = windowsStartMarker(name);
    const endMark = windowsEndMarker(name);
    const startIdx = text.indexOf(startMark);
    if (startIdx === -1) continue;
    const valueStart = startIdx + startMark.length;
    const endIdx = text.indexOf(endMark, valueStart);
    if (endIdx === -1) continue;
    const value = text.slice(valueStart, endIdx).replace(/^\r?\n/, '').replace(/\r?\n$/, '');
    if (value.length > 0) {
      out[name] = value;
    }
  }
  return out;
}

function readEnvCaseInsensitive(env, name) {
  const upper = name.toUpperCase();
  for (const [k, v] of Object.entries(env || {})) {
    if (k.toUpperCase() === upper && typeof v === 'string' && v.trim()) {
      return v.trim();
    }
  }
  return '';
}

function mergePathValues(primary, fallback, platform = process.platform) {
  const isWin = platform === 'win32';
  const sep = isWin ? ';' : ':';
  const seen = new Set();
  const out = [];
  for (const raw of [primary, fallback]) {
    if (!raw) continue;
    for (const part of String(raw).split(sep)) {
      const entry = isWin ? part.trim() : part;
      if (!entry) continue;
      const key = isWin ? entry.replace(/[\\/]+$/, '').toLowerCase() : entry.replace(/\/+$/, '') || '/';
      if (seen.has(key)) continue;
      seen.add(key);
      out.push(entry);
    }
  }
  return out.join(sep);
}

// mergePathDirs appends existing directories (such as runtime_search_dirs
// returned by agent-server) onto target's PATH without duplicates.
function mergePathDirs(dirs, target = process.env, {
  platform = process.platform,
  checkExists = fs.existsSync,
} = {}) {
  const existingDirs = (Array.isArray(dirs) ? dirs : []).filter((dir) => {
    try {
      return typeof dir === 'string' && dir.length > 0 && checkExists(dir);
    } catch {
      return false;
    }
  });
  if (existingDirs.length === 0) return false;
  const sep = platform === 'win32' ? ';' : ':';
  const currentPath = readEnvCaseInsensitive(target, 'PATH');
  const merged = mergePathValues(currentPath, existingDirs.join(sep), platform);
  if (!merged || merged === currentPath) return false;
  if (platform === 'win32') {
    for (const k of Object.keys(target)) {
      if (k.toUpperCase() === 'PATH' && k !== 'PATH') delete target[k];
    }
  }
  target.PATH = merged;
  return true;
}

function posixShellCandidates(explicitShell) {
  if (explicitShell) return [explicitShell];
  const out = [];
  for (const cand of [process.env.SHELL, '/bin/zsh', '/bin/bash']) {
    if (cand && !out.includes(cand)) out.push(cand);
  }
  return out;
}

function windowsPowerShellCandidates(env = process.env) {
  const systemRoot = readEnvCaseInsensitive(env, 'SystemRoot') || readEnvCaseInsensitive(env, 'WINDIR') || 'C:\\Windows';
  const systemPS = path.win32.join(systemRoot, 'System32', 'WindowsPowerShell', 'v1.0', 'powershell.exe');
  return ['pwsh.exe', systemPS, 'powershell.exe'];
}

function spawnProbeAsync(command, args, { timeoutMs, terminateGraceMs = DEFAULT_TERMINATE_GRACE_MS, maxBytes = 4 * 1024 * 1024 } = {}) {
  return new Promise((resolve) => {
    let settled = false;
    let timedOut = false;
    const chunks = [];
    let totalBytes = 0;
    let killTimer = null;

    const finish = (result) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      if (killTimer) clearTimeout(killTimer);
      resolve(result);
    };

    let child;
    const useGroup = process.platform !== 'win32';
    try {
      child = spawn(command, args, {
        stdio: ['ignore', 'pipe', 'ignore'],
        detached: useGroup,
        windowsHide: true,
      });
    } catch (err) {
      resolve({ ok: false, timedOut: false, stdout: '', error: err });
      return;
    }

    const signalChild = (sig) => {
      try {
        if (useGroup && child.pid) {
          process.kill(-child.pid, sig);
          return;
        }
      } catch (_) {}
      try { child.kill(sig); } catch (_) {}
    };

    const timer = setTimeout(() => {
      timedOut = true;
      signalChild('SIGTERM');
      killTimer = setTimeout(() => {
        signalChild('SIGKILL');
        finish({ ok: false, timedOut: true, stdout: Buffer.concat(chunks).toString('binary') });
      }, terminateGraceMs);
    }, timeoutMs);

    child.stdout.on('data', (chunk) => {
      if (totalBytes + chunk.length <= maxBytes) {
        chunks.push(chunk);
        totalBytes += chunk.length;
      }
    });
    child.on('error', (err) => {
      finish({ ok: false, timedOut, stdout: '', error: err });
    });
    child.on('close', (code) => {
      finish({
        ok: !timedOut && code === 0,
        timedOut,
        stdout: Buffer.concat(chunks).toString('binary'),
      });
    });
  });
}

async function resolveLoginEnvAsync({
  shell,
  timeoutMs = DEFAULT_TIMEOUT_MS,
  slowTimeoutMs = DEFAULT_SLOW_TIMEOUT_MS,
  terminateGraceMs = DEFAULT_TERMINATE_GRACE_MS,
  platform = process.platform,
} = {}) {
  if (platform === 'win32') {
    for (const loadProfile of [true, false]) {
      const cmd = windowsShellCaptureCommand(WINDOWS_PROFILE_ENV_NAMES, { includeRegistryPath: true });
      const args = loadProfile ? ['-NoLogo', '-Command', cmd] : ['-NoLogo', '-NoProfile', '-Command', cmd];
      for (const exe of windowsPowerShellCandidates()) {
        const attempt = await spawnProbeAsync(exe, args, {
          timeoutMs: loadProfile ? timeoutMs : Math.max(timeoutMs, slowTimeoutMs),
          terminateGraceMs,
        });
        const parsed = parseWindowsEnvBlock(Buffer.from(attempt.stdout, 'binary').toString('utf8'));
        if (Object.keys(parsed).length > 0) return parsed;
        if (attempt.timedOut && loadProfile && slowTimeoutMs > timeoutMs) {
          const retry = await spawnProbeAsync(exe, args, { timeoutMs: slowTimeoutMs, terminateGraceMs });
          const retryParsed = parseWindowsEnvBlock(Buffer.from(retry.stdout, 'binary').toString('utf8'));
          if (Object.keys(retryParsed).length > 0) return retryParsed;
        }
        if (attempt.error && attempt.error.code === 'ENOENT') continue;
        break;
      }
    }
    return {};
  }

  if (platform !== 'darwin' && platform !== 'linux') return {};

  const probeCmd = `printf '%s' '${BEGIN}'; /usr/bin/env -0; printf '%s' '${END}'`;
  for (const cand of posixShellCandidates(shell)) {
    const first = await spawnProbeAsync(cand, ['-ilc', probeCmd], { timeoutMs, terminateGraceMs });
    const parsed = parseEnvBlock(first.stdout);
    if (Object.keys(parsed).length > 0) return parsed;

    // A shell profile can be slow only on cold boot or right after wake from sleep;
    // give the first timed-out probe one longer wait before falling back.
    if (first.timedOut && slowTimeoutMs > timeoutMs) {
      const second = await spawnProbeAsync(cand, ['-ilc', probeCmd], {
        timeoutMs: slowTimeoutMs,
        terminateGraceMs: Math.max(terminateGraceMs, 2000),
      });
      const secondParsed = parseEnvBlock(second.stdout);
      if (Object.keys(secondParsed).length > 0) return secondParsed;
    }
  }

  // macOS fallback: read launchd user PATH if the login shell timed out or failed.
  if (platform === 'darwin' && !shell) {
    const launchctl = await spawnProbeAsync('/bin/launchctl', ['getenv', 'PATH'], {
      timeoutMs: LAUNCHCTL_TIMEOUT_MS,
      terminateGraceMs,
    });
    const launchPath = launchctl.stdout.trim();
    if (launchPath) {
      return { PATH: launchPath };
    }
  }

  return {};
}

// applyLoginEnv merges the login environment into `target` (process.env by
// default). Existing values win — anything Electron or the launcher set
// intentionally stands — except PATH, which puts the login shell first while
// preserving existing PATH entries (and optional extraPathDirs from Go's
// runtime_search_dirs) without duplicates.
function applyLoginEnv(loginEnv, target = process.env, {
  extraPathDirs = [],
  platform = process.platform,
  checkExists = fs.existsSync,
} = {}) {
  let applied = 0;
  for (const [k, v] of Object.entries(loginEnv || {})) {
    if (k.toUpperCase() === 'PATH') continue;
    if (target[k] === undefined) {
      target[k] = v;
      applied++;
    }
  }

  const loginPath = readEnvCaseInsensitive(loginEnv, 'PATH');
  const existingPath = readEnvCaseInsensitive(target, 'PATH');
  const merged = mergePathValues(loginPath, existingPath, platform);
  if (merged && (loginPath || merged !== existingPath)) {
    if (platform === 'win32') {
      for (const k of Object.keys(target)) {
        if (k.toUpperCase() === 'PATH' && k !== 'PATH') delete target[k];
      }
    }
    target.PATH = merged;
    applied++;
  }
  if (Array.isArray(extraPathDirs) && extraPathDirs.length > 0) {
    if (mergePathDirs(extraPathDirs, target, { platform, checkExists })) {
      applied++;
    }
  }
  return applied;
}

async function importLoginShellEnvAsync(options = {}) {
  const loginEnv = await resolveLoginEnvAsync(options);
  const applied = applyLoginEnv(loginEnv, process.env, { extraPathDirs: options.extraPathDirs });
  const fromShell = Object.keys(loginEnv).length > 0;
  console.log('[main] Imported', Object.keys(loginEnv).length, 'env vars from login shell');
  return { loginEnv, applied, fromShell };
}

module.exports = {
  BEGIN,
  END,
  DEFAULT_TIMEOUT_MS,
  DEFAULT_SLOW_TIMEOUT_MS,
  parseEnvBlock,
  parseWindowsEnvBlock,
  windowsShellCaptureCommand,
  mergePathValues,
  mergePathDirs,
  resolveLoginEnvAsync,
  applyLoginEnv,
  importLoginShellEnvAsync,
};
