'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const { normalizeEditorUrl, jetbrainsArgs, jetbrainsCommand, makeEditorOpener } = require('./editorOpen');
const { normalizeExternalUrl } = require('./externalNav');

// PLAT-746-1002: only dedicated main-window IPC may open a file in an editor.
test('editor file links never widen generic external navigation or allow commands', async () => {
  const urls = ['vscode://file/Users/example/project/a%20b.ts:9', 'cursor://file/Users/example/project', 'zed://file/Users/example/project/a%23b.ts:10'];
  for (const url of urls) {
    assert.equal(normalizeEditorUrl(url), url);
    assert.equal(normalizeExternalUrl(url), null);
  }
  const calls = [];
  const open = makeEditorOpener({ openExternal: async uri => calls.push(uri) }, () => { throw Error('unexpected process'); });
  for (const url of ['file:///etc/passwd', 'https://example.com', 'vscode://command/run', 'vscode://file/Users/example/a?windowId=1', 'vscode://user@file/Users/example/a', 'vscode://file/Users/example/a#fragment', 'vscode://file/%00', 'vscode://file/Users/example/%2e%2e/a', 'jetbrains://idea/installPlugin?pluginId=x']) {
    assert.equal(normalizeEditorUrl(url), null, url);
    assert.equal((await open({ url, requestId: 'fixture' })).ok, false);
  }
  assert.equal(calls.length, 0);
  assert.equal((await open({ url: urls[0], requestId: 'fixture' })).ok, true);
  assert.deepEqual(calls, [urls[0]]);
});

test('IDEA has a fixed executable and argument list, never a shell or a command URL', async () => {
  const target = { path: '/Users/example/project/$(command) file.ts', line: 42 };
  assert.deepEqual(jetbrainsArgs(target), ['-na', 'IntelliJ IDEA.app', '--args', '--line', '42', target.path]);
  for (const path of ['--help', '/a/../secret', '/a\nb']) assert.equal(jetbrainsArgs({ path, line: 0 }), null);
  assert.equal(jetbrainsArgs({ path: '/a', line: '3' }), null);
  const calls = [];
  const open = makeEditorOpener({ openExternal: async () => { throw Error('unexpected URL'); } }, (bin, args, options, done) => { calls.push({ bin, args, options }); done(null); }, 'darwin');
  assert.equal((await open({ jetbrains: target, requestId: 'fixture' })).ok, true);
  assert.deepEqual(calls, [{ bin: '/usr/bin/open', args: jetbrainsArgs(target, 'darwin'), options: { timeout: 10000 } }]);
  const failed = makeEditorOpener({ openExternal: async () => { throw Error('private details'); } });
  assert.deepEqual(await failed({ url: 'zed://file/Users/example/a', requestId: 'fixture' }), { ok: false, error: 'The editor could not open. Install it or choose another editor.' });
});

test('Windows and Linux JetBrains and editor file URLs use fixed argv lists without a shell', async () => {
  const winUrl = 'vscode://file/C:/Users/example/project/a%20b.ts:12';
  assert.equal(normalizeEditorUrl(winUrl), winUrl);

  const linuxCalls = [];
  const openLinux = makeEditorOpener({ openExternal: async () => { throw Error('unexpected URL'); } }, (bin, args, options, done) => { linuxCalls.push({ bin, args, options }); done(null); }, 'linux');
  assert.equal((await openLinux({ jetbrains: { path: '/home/example/project/a.ts', line: 7 }, requestId: 'lin' })).ok, true);
  assert.deepEqual(linuxCalls, [{ bin: 'idea', args: ['--line', '7', '/home/example/project/a.ts'], options: { timeout: 10000 } }]);

  const winCalls = [];
  const openWin = makeEditorOpener({ openExternal: async () => { throw Error('unexpected URL'); } }, (bin, args, options, done) => { winCalls.push({ bin, args, options }); done(null); }, 'win32');
  const winTarget = { path: 'C:\\Users\\example\\project\\a.ts', line: 12 };
  assert.equal((await openWin({ jetbrains: winTarget, requestId: 'win' })).ok, true);
  assert.deepEqual(winCalls, [{ bin: 'idea64.exe', args: ['--line', '12', winTarget.path], options: { timeout: 10000, windowsHide: true } }]);

  for (const bad of ['--help', 'C:\\Users\\..\\secret', 'C:\\a\nb', '/unix/path/on/win']) {
    assert.equal(jetbrainsCommand({ path: bad, line: 0 }, 'win32'), null, bad);
  }
});

// Show in Finder/File Explorer opens only an absolute folder the server resolved, never a relative or ".." path.
test('a revealed folder is opened as a path, never as a URL or command', async () => {
  const opened = [];
  const open = makeEditorOpener({ openPath: async folder => { opened.push(folder); return ''; }, openExternal: async () => { throw Error('unexpected URL'); } }, () => { throw Error('unexpected process'); });
  for (const reveal of ['reviews', '/a/../secret', '/a\nb', 'https://example.com']) assert.equal((await open({ reveal, requestId: 'fixture' })).ok, false, reveal);
  assert.equal((await open({ reveal: '/Users/example/project/reviews', requestId: 'fixture' })).ok, true);
  assert.equal((await open({ reveal: 'C:\\Users\\example\\project', requestId: 'fixture' })).ok, true);
  assert.deepEqual(opened, ['/Users/example/project/reviews', 'C:\\Users\\example\\project']);
});
