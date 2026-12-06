import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import fs from 'node:fs';
import http from 'node:http';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';

import {
  httpRequest,
  parseArgs,
  pollOk,
  readTail,
  sleep,
  stopProcessTree,
  windowsSystemTool,
} from './desktop-smoke.mjs';

test('windowsSystemTool builds System32 path from SystemRoot', () => {
  const prev = process.env.SystemRoot;
  process.env.SystemRoot = 'D:\\Windows';
  try {
    assert.equal(windowsSystemTool('taskkill.exe'), 'D:\\Windows\\System32\\taskkill.exe');
  } finally {
    if (prev === undefined) delete process.env.SystemRoot;
    else process.env.SystemRoot = prev;
  }
});

test('parseArgs handles shared and custom flags plus validation', () => {
  const install = parseArgs(['--exe', '/opt/aw', '--extra-arg=--no-sandbox', '--extra-arg', '--disable-gpu', '--timeout-ms=5000']);
  assert.deepEqual(install, {
    exe: '/opt/aw',
    extraArgs: ['--no-sandbox', '--disable-gpu'],
    timeoutMs: 5000,
  });

  const update = parseArgs(
    ['--exe=/a', '--from-version', '1.0.0', '--to-version=1.0.1', '--next-asset', '/b', '--next-sha256=/c'],
    {
      stringFlags: {
        '--from-version': 'fromVersion',
        '--to-version': 'toVersion',
        '--next-asset': 'nextAsset',
        '--next-sha256': 'nextSha256',
      },
      required: ['exe', 'fromVersion', 'toVersion', 'nextAsset', 'nextSha256'],
    },
  );
  assert.equal(update.fromVersion, '1.0.0');
  assert.equal(update.toVersion, '1.0.1');
  assert.equal(update.nextAsset, '/b');
  assert.equal(update.nextSha256, '/c');

  assert.throws(() => parseArgs([]), /Missing required argument: exe/);
  assert.throws(() => parseArgs(['--exe', '/a', '--bogus']), /Unknown argument: --bogus/);
  assert.throws(() => parseArgs(['--exe', '/a', '--timeout-ms=0']), /Invalid --timeout-ms/);
});

test('readTail truncates to maxBytes and returns <missing> for absent files', () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'aw-smoke-lib-'));
  try {
    const file = path.join(dir, 'log.txt');
    fs.writeFileSync(file, '0123456789abcdef', 'utf8');
    assert.equal(readTail(file, 6), 'abcdef');
    assert.equal(readTail(path.join(dir, 'nope.txt')), '<missing>');
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
});

test('httpRequest and pollOk support text, binary, and status checks', async () => {
  const srv = http.createServer((req, res) => {
    if (req.url === '/ok') {
      res.writeHead(200, { 'Content-Type': 'text/plain' });
      res.end('pong');
      return;
    }
    res.writeHead(503);
    res.end('down');
  });
  await new Promise((resolve) => srv.listen(0, '127.0.0.1', resolve));
  const { port } = srv.address();
  try {
    const text = await httpRequest(`http://127.0.0.1:${port}/ok`);
    assert.equal(text.status, 200);
    assert.equal(text.body, 'pong');

    const bin = await httpRequest(`http://127.0.0.1:${port}/ok`, { binary: true });
    assert.equal(bin.status, 200);
    assert.ok(Buffer.isBuffer(bin.body));
    assert.equal(bin.body.toString('utf8'), 'pong');

    assert.equal(await pollOk(`http://127.0.0.1:${port}/ok`), true);
    assert.equal(await pollOk(`http://127.0.0.1:${port}/fail`), false);
  } finally {
    await new Promise((resolve) => srv.close(resolve));
  }
});

test('stopProcessTree terminates a detached process group including grandchild', { skip: process.platform === 'win32' }, async () => {
  const pidFile = path.join(os.tmpdir(), `aw-smoke-grandchild-${process.pid}-${Date.now()}.pid`);
  const child = spawn(
    process.execPath,
    [
      '-e',
      `const fs = require('node:fs');
       const { spawn } = require('node:child_process');
       const sub = spawn(process.execPath, ['-e', 'setInterval(() => {}, 1000)'], { stdio: 'ignore' });
       fs.writeFileSync(${JSON.stringify(pidFile)}, String(sub.pid));
       setInterval(() => {}, 1000);`,
    ],
    { detached: true, stdio: 'ignore' },
  );

  let grandchildPid = 0;
  try {
    for (let i = 0; i < 50; i += 1) {
      if (fs.existsSync(pidFile)) {
        grandchildPid = Number(fs.readFileSync(pidFile, 'utf8').trim());
        if (grandchildPid > 0) break;
      }
      await sleep(50);
    }
    assert.ok(grandchildPid > 0, 'grandchild did not write pid');

    await stopProcessTree(child);
    assert.ok(child.exitCode !== null || child.signalCode !== null, 'detached parent did not exit');

    let grandchildAlive = true;
    for (let i = 0; i < 30; i += 1) {
      try {
        process.kill(grandchildPid, 0);
        await sleep(50);
      } catch {
        grandchildAlive = false;
        break;
      }
    }
    assert.equal(grandchildAlive, false, `grandchild pid ${grandchildPid} survived stopProcessTree`);
  } finally {
    try { fs.unlinkSync(pidFile); } catch {}
    if (grandchildPid > 0) {
      try { process.kill(grandchildPid, 'SIGKILL'); } catch {}
    }
  }
});
