import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import http from 'node:http';
import path from 'node:path';

export function windowsSystemTool(name) {
  const root = String(process.env.SystemRoot || process.env.WINDIR || 'C:\\Windows').trim() || 'C:\\Windows';
  return path.win32.join(root, 'System32', name);
}

export function parseArgs(argv, { stringFlags = {}, required = ['exe'], defaultTimeoutMs = 120000 } = {}) {
  const out = { exe: '', extraArgs: [], timeoutMs: defaultTimeoutMs };
  for (const key of Object.values(stringFlags)) {
    out[key] = '';
  }
  const allStringFlags = { '--exe': 'exe', ...stringFlags };

  for (let i = 0; i < argv.length; i += 1) {
    const a = argv[i];
    if (a in allStringFlags) {
      out[allStringFlags[a]] = argv[++i] || '';
      continue;
    }
    const eq = a.indexOf('=');
    if (eq > 0) {
      const flag = a.slice(0, eq);
      const val = a.slice(eq + 1);
      if (flag in allStringFlags) {
        out[allStringFlags[flag]] = val;
        continue;
      }
      if (flag === '--extra-arg') {
        out.extraArgs.push(val);
        continue;
      }
      if (flag === '--timeout-ms') {
        out.timeoutMs = Number(val);
        continue;
      }
    }
    if (a === '--extra-arg') {
      out.extraArgs.push(argv[++i] || '');
    } else if (a === '--timeout-ms') {
      out.timeoutMs = Number(argv[++i] || String(defaultTimeoutMs));
    } else {
      throw new Error(`Unknown argument: ${a}`);
    }
  }

  for (const key of required) {
    if (!out[key]) {
      throw new Error(`Missing required argument: ${key}`);
    }
  }
  if (!Number.isFinite(out.timeoutMs) || out.timeoutMs <= 0) {
    throw new Error(`Invalid --timeout-ms value: ${out.timeoutMs}`);
  }
  return out;
}

export function sleep(ms) {
  return new Promise((r) => setTimeout(r, ms));
}

export function readTail(filePath, maxBytes = 8000) {
  try {
    const content = fs.readFileSync(filePath, 'utf8');
    return content.length > maxBytes ? content.slice(-maxBytes) : content;
  } catch {
    return '<missing>';
  }
}

export function httpRequest(url, { method = 'GET', headers = {}, body = null, timeoutMs = 4000, binary = false } = {}) {
  return new Promise((resolve, reject) => {
    const req = http.request(url, { method, headers, timeout: timeoutMs }, (res) => {
      const chunks = [];
      res.on('data', (chunk) => chunks.push(chunk));
      res.on('end', () => {
        const buf = Buffer.concat(chunks);
        resolve({ status: res.statusCode || 0, body: binary ? buf : buf.toString('utf8') });
      });
    });
    req.on('timeout', () => req.destroy(new Error(`timeout calling ${url}`)));
    req.on('error', reject);
    if (body !== null) req.write(body);
    req.end();
  });
}

export async function pollOk(url) {
  try {
    const res = await httpRequest(url, { timeoutMs: 2000, binary: true });
    return res.status === 200;
  } catch {
    return false;
  }
}

function hasExited(child) {
  return !child || child.exitCode !== null || child.signalCode !== null;
}

export async function stopProcessTree(child) {
  if (hasExited(child)) return;
  if (process.platform === 'win32') {
    try {
      execFileSync(windowsSystemTool('taskkill.exe'), ['/T', '/F', '/PID', String(child.pid)], {
        stdio: 'ignore',
        windowsHide: true,
      });
    } catch {
      try { child.kill(); } catch {}
    }
    for (let i = 0; i < 40 && !hasExited(child); i += 1) {
      await sleep(100);
    }
    return;
  }
  try {
    process.kill(-child.pid, 'SIGTERM');
  } catch {
    try { child.kill('SIGTERM'); } catch {}
  }
  for (let i = 0; i < 50 && !hasExited(child); i += 1) {
    await sleep(100);
  }
  if (!hasExited(child)) {
    try {
      process.kill(-child.pid, 'SIGKILL');
    } catch {
      try { child.kill('SIGKILL'); } catch {}
    }
    for (let i = 0; i < 20 && !hasExited(child); i += 1) {
      await sleep(100);
    }
  }
}
