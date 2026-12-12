'use strict';

// Local-dev-only frontend rendering performance NDJSON logger (#7420).
// Strictly gated on !app.isPackaged && process.env.AGENTWORKS_FRONTEND_PERF_LOG:
// never active in packaged desktop releases or production web builds.

const fs = require('fs');
const path = require('path');

const DEFAULT_MAX_BYTES = 20 * 1024 * 1024; // 20 MB per file
const DEFAULT_MAX_BACKUPS = 3;
const DEFAULT_SAMPLE_INTERVAL_MS = 30 * 1000;
const MAX_ENTRIES_PER_FLUSH = 500;
const MAX_BYTES_PER_FLUSH = 512 * 1024;

function round1(n) {
  return Math.round(n * 10) / 10;
}

function scrubPathname(rawUrl) {
  if (typeof rawUrl !== 'string' || !rawUrl.trim()) return '';
  try {
    const parsed = new URL(rawUrl);
    if (parsed.protocol === 'http:' || parsed.protocol === 'https:') {
      return parsed.pathname || '/';
    }
    return '';
  } catch (_e) {
    const stripped = rawUrl.split(/[?#]/, 1)[0].trim();
    return stripped.startsWith('/') ? stripped : '';
  }
}

function rotateLogBackups(filePath, maxBackups = DEFAULT_MAX_BACKUPS) {
  try {
    if (maxBackups <= 0) {
      fs.writeFileSync(filePath, '', { mode: 0o600 });
      return;
    }
    const oldest = `${filePath}.${maxBackups}`;
    if (fs.existsSync(oldest)) fs.unlinkSync(oldest);
    for (let i = maxBackups - 1; i >= 1; i--) {
      const src = `${filePath}.${i}`;
      const dst = `${filePath}.${i + 1}`;
      if (fs.existsSync(src)) fs.renameSync(src, dst);
    }
    if (fs.existsSync(filePath)) fs.renameSync(filePath, `${filePath}.1`);
  } catch (_e) {
    /* best-effort: never crash dev Electron */
  }
}

function createFrontendPerfWriter(filePath, { maxBytes = DEFAULT_MAX_BYTES, maxBackups = DEFAULT_MAX_BACKUPS } = {}) {
  let dirReady = false;
  let currentSize = 0;
  try {
    fs.mkdirSync(path.dirname(filePath), { recursive: true });
    dirReady = true;
    const stat = fs.statSync(filePath);
    if (stat.isFile()) currentSize = stat.size;
  } catch (_e) {
    currentSize = 0;
  }

  function appendLines(lines) {
    if (!Array.isArray(lines) || lines.length === 0) return 0;
    let payload = '';
    let count = 0;
    for (const raw of lines) {
      if (count >= MAX_ENTRIES_PER_FLUSH) break;
      let serialized = '';
      if (typeof raw === 'string') {
        const trimmed = raw.trim();
        if (!trimmed) continue;
        // Validate JSON so malformed lines cannot corrupt NDJSON.
        try {
          serialized = JSON.stringify(JSON.parse(trimmed));
        } catch (_e) {
          continue;
        }
      } else if (raw && typeof raw === 'object') {
        try {
          serialized = JSON.stringify(raw);
        } catch (_e) {
          continue;
        }
      } else {
        continue;
      }
      const nextChunk = `${serialized}\n`;
      if (Buffer.byteLength(payload, 'utf8') + Buffer.byteLength(nextChunk, 'utf8') > MAX_BYTES_PER_FLUSH) {
        break;
      }
      payload += nextChunk;
      count += 1;
    }
    if (!payload) return 0;

    try {
      if (!dirReady) {
        fs.mkdirSync(path.dirname(filePath), { recursive: true });
        dirReady = true;
      }
      const buf = Buffer.from(payload, 'utf8');
      if (maxBytes > 0 && currentSize + buf.length > maxBytes) {
        rotateLogBackups(filePath, maxBackups);
        currentSize = 0;
      }
      fs.appendFileSync(filePath, buf, { mode: 0o600 });
      currentSize += buf.length;
      return count;
    } catch (_e) {
      return 0;
    }
  }

  return { filePath, appendLines };
}

function collectElectronMetrics({ app, getWindow, now = () => new Date().toISOString() }) {
  let rendererCount = 0;
  let rendererCpu = 0;
  let totalCpu = 0;
  let rendererWorkingSetKb = 0;
  let rendererPrivateKb = 0;
  let hasPrivateBytes = false;
  let totalWorkingSetKb = 0;

  try {
    const metrics = typeof app.getAppMetrics === 'function' ? app.getAppMetrics() : [];
    for (const proc of metrics) {
      if (!proc || typeof proc !== 'object') continue;
      const cpu = Number(proc.cpu && proc.cpu.percentCPUUsage) || 0;
      const ws = Number(proc.memory && proc.memory.workingSetSize) || 0;
      totalCpu += cpu;
      totalWorkingSetKb += ws;
      if (proc.type === 'Tab') {
        rendererCount += 1;
        rendererCpu += cpu;
        rendererWorkingSetKb += ws;
        if (proc.memory && typeof proc.memory.privateBytes === 'number' && Number.isFinite(proc.memory.privateBytes)) {
          hasPrivateBytes = true;
          rendererPrivateKb += proc.memory.privateBytes;
        }
      }
    }
  } catch (_e) {
    /* best-effort */
  }

  let visible = false;
  let focused = false;
  let route = '';
  try {
    const win = typeof getWindow === 'function' ? getWindow() : null;
    if (win && (!win.isDestroyed || !win.isDestroyed())) {
      visible = Boolean(win.isVisible && win.isVisible() && !(win.isMinimized && win.isMinimized()));
      focused = Boolean(win.isFocused && win.isFocused());
      if (win.webContents && (!win.webContents.isDestroyed || !win.webContents.isDestroyed()) && typeof win.webContents.getURL === 'function') {
        route = scrubPathname(win.webContents.getURL());
      }
    }
  } catch (_e) {
    /* best-effort */
  }

  const record = {
    ts: now(),
    kind: 'electron_metrics',
    visible,
    focused,
    route,
    renderer_count: rendererCount,
    renderer_cpu_pct: round1(rendererCpu),
    total_cpu_pct: round1(totalCpu),
    renderer_working_set_mb: round1(rendererWorkingSetKb / 1024),
    total_working_set_mb: round1(totalWorkingSetKb / 1024),
  };
  if (hasPrivateBytes) {
    record.renderer_private_mb = round1(rendererPrivateKb / 1024);
  }
  return record;
}

function installDevFrontendPerfLogger({
  app,
  ipcMain,
  getWindow,
  env = process.env,
  maxBytes = DEFAULT_MAX_BYTES,
  maxBackups = DEFAULT_MAX_BACKUPS,
  sampleIntervalMs = DEFAULT_SAMPLE_INTERVAL_MS,
} = {}) {
  // Never run in packaged releases or when the launcher did not opt in.
  if (!app || app.isPackaged) return null;
  const filePath = typeof env.AGENTWORKS_FRONTEND_PERF_LOG === 'string'
    ? env.AGENTWORKS_FRONTEND_PERF_LOG.trim()
    : '';
  if (!filePath) return null;

  const writer = createFrontendPerfWriter(filePath, { maxBytes, maxBackups });
  writer.appendLines([{
    ts: new Date().toISOString(),
    kind: 'session_start',
    source: 'electron',
    pid: process.pid,
  }]);

  const onFlush = (_event, payload) => {
    if (Array.isArray(payload)) {
      writer.appendLines(payload);
    } else if (payload && typeof payload === 'object') {
      writer.appendLines([payload]);
    }
  };
  if (ipcMain && typeof ipcMain.on === 'function') {
    ipcMain.on('frontend-perf-flush', onFlush);
  }

  const sampleNow = () => {
    const sample = collectElectronMetrics({ app, getWindow });
    writer.appendLines([sample]);
    return sample;
  };

  let timer = null;
  if (sampleIntervalMs > 0) {
    timer = setInterval(sampleNow, sampleIntervalMs);
    if (timer.unref) timer.unref();
  }

  let stopped = false;
  function stop() {
    if (stopped) return;
    stopped = true;
    if (timer) {
      clearInterval(timer);
      timer = null;
    }
    if (ipcMain && typeof ipcMain.removeListener === 'function') {
      ipcMain.removeListener('frontend-perf-flush', onFlush);
    }
  }

  return {
    filePath,
    appendEntries: writer.appendLines,
    sampleNow,
    stop,
  };
}

module.exports = {
  DEFAULT_MAX_BYTES,
  DEFAULT_MAX_BACKUPS,
  DEFAULT_SAMPLE_INTERVAL_MS,
  scrubPathname,
  rotateLogBackups,
  createFrontendPerfWriter,
  collectElectronMetrics,
  installDevFrontendPerfLogger,
};
