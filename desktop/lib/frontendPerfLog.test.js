'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('fs');
const os = require('os');
const path = require('path');

const {
  scrubPathname,
  installDevFrontendPerfLogger,
} = require('./frontendPerfLog');

test('packaged app never registers IPC, timers, or writes files (#7420)', () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'aw-fperf-pkg-'));
  const logFile = path.join(dir, 'frontend_perf.jsonl');
  const registered = [];
  const ipcMain = { on: (ch) => registered.push(ch), removeListener: () => {} };
  const result = installDevFrontendPerfLogger({
    app: { isPackaged: true, getAppMetrics: () => [] },
    ipcMain,
    getWindow: () => null,
    env: { AGENTWORKS_FRONTEND_PERF_LOG: logFile },
  });
  assert.equal(result, null);
  assert.deepEqual(registered, []);
  assert.equal(fs.existsSync(logFile), false);
  fs.rmSync(dir, { recursive: true, force: true });
});

test('unset AGENTWORKS_FRONTEND_PERF_LOG is a no-op', () => {
  const registered = [];
  const result = installDevFrontendPerfLogger({
    app: { isPackaged: false, getAppMetrics: () => [] },
    ipcMain: { on: (ch) => registered.push(ch), removeListener: () => {} },
    getWindow: () => null,
    env: {},
  });
  assert.equal(result, null);
  assert.deepEqual(registered, []);
});

test('scrubPathname strips query strings, hashes, and credentials', () => {
  assert.equal(scrubPathname('http://127.0.0.1:51733/work/proj-1?token=secret#frag'), '/work/proj-1');
  assert.equal(scrubPathname('https://user:pass@example.com/settings?key=123'), '/settings');
  assert.equal(scrubPathname('file:///Users/secret/app.html'), '');
  assert.equal(scrubPathname('/work/chat?foo=bar'), '/work/chat');
});

test('dev logger appends NDJSON, samples electron_metrics, and rotates at maxBytes keeping 3 backups', () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'aw-fperf-dev-'));
  const logFile = path.join(dir, 'frontend_perf.jsonl');
  const listeners = new Map();
  const ipcMain = {
    on: (ch, fn) => listeners.set(ch, fn),
    removeListener: (ch, fn) => {
      if (listeners.get(ch) === fn) listeners.delete(ch);
    },
  };
  const logger = installDevFrontendPerfLogger({
    app: {
      isPackaged: false,
      getAppMetrics: () => [
        { type: 'Browser', cpu: { percentCPUUsage: 2.5 }, memory: { workingSetSize: 102400 } },
        { type: 'Tab', cpu: { percentCPUUsage: 14.25 }, memory: { workingSetSize: 204800, privateBytes: 153600 } },
      ],
    },
    ipcMain,
    getWindow: () => ({
      isDestroyed: () => false,
      isVisible: () => true,
      isMinimized: () => false,
      isFocused: () => true,
      webContents: {
        isDestroyed: () => false,
        getURL: () => 'http://127.0.0.1:51733/work?secret=abc#hash',
      },
    }),
    env: { AGENTWORKS_FRONTEND_PERF_LOG: logFile },
    maxBytes: 420,
    maxBackups: 3,
    sampleIntervalMs: 0,
  });

  try {
    assert.ok(logger);
    assert.ok(listeners.has('frontend-perf-flush'));

    const sample = logger.sampleNow();
    assert.equal(sample.kind, 'electron_metrics');
    assert.equal(sample.route, '/work');
    assert.equal(sample.visible, true);
    assert.equal(sample.focused, true);
    assert.equal(sample.renderer_cpu_pct, 14.3);
    assert.equal(sample.renderer_working_set_mb, 200);
    assert.equal(sample.renderer_private_mb, 150);

    const flushHandler = listeners.get('frontend-perf-flush');
    for (let i = 0; i < 12; i++) {
      flushHandler({}, [{ ts: '2026-12-12T00:00:00.000Z', kind: 'render_window', area: `area_${i}`, renders: i + 1 }]);
    }

    assert.equal(fs.existsSync(logFile), true);
    assert.equal(fs.existsSync(`${logFile}.1`), true);
    assert.equal(fs.existsSync(`${logFile}.2`), true);
    assert.equal(fs.existsSync(`${logFile}.3`), true);
    assert.equal(fs.existsSync(`${logFile}.4`), false);

    // Every line in the active file is valid JSON without the scrubbed query param.
    const raw = fs.readFileSync(logFile, 'utf8').trim();
    assert.ok(!raw.includes('secret=abc'));
    for (const line of raw.split('\n')) {
      assert.doesNotThrow(() => JSON.parse(line));
    }
  } finally {
    logger.stop();
    assert.equal(listeners.has('frontend-perf-flush'), false);
    fs.rmSync(dir, { recursive: true, force: true });
  }
});
