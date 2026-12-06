'use strict';

const { test } = require('node:test');
const assert = require('node:assert/strict');
const { createDesktopTray, trayIconSize } = require('./tray');

function fakeDeps({ empty = false } = {}) {
  const created = [];
  class FakeTray {
    constructor(icon) {
      this.icon = icon;
      this.tooltip = '';
      this.menu = null;
      this.handlers = {};
      created.push(this);
    }
    setToolTip(t) { this.tooltip = t; }
    setContextMenu(m) { this.menu = m; }
    on(event, fn) { this.handlers[event] = fn; }
  }
  const Menu = { buildFromTemplate: (items) => items };
  const nativeImage = {
    createFromPath: (p) => ({
      path: p,
      isEmpty: () => empty,
      resize: (dims) => ({ path: p, ...dims }),
    }),
  };
  return { Tray: FakeTray, Menu, nativeImage, created };
}

test('createDesktopTray creates tray on darwin, win32, and linux with platform icon sizes', () => {
  for (const [platform, size] of [['darwin', 18], ['win32', 24], ['linux', 24]]) {
    const deps = fakeDeps();
    let opened = 0;
    let quit = 0;
    const logs = [];
    const tray = createDesktopTray({
      platform,
      iconPath: '/icons/icon.png',
      ...deps,
      onOpen: () => { opened += 1; },
      onQuit: () => { quit += 1; },
      fsExists: () => true,
      log: (line) => logs.push(line),
    });
    assert.ok(tray, `expected tray on ${platform}`);
    assert.equal(tray.icon.width, size);
    assert.equal(tray.icon.height, size);
    assert.equal(tray.tooltip, 'AgentWorks');
    assert.equal(tray.menu.length, 3);
    tray.handlers.click();
    tray.menu[2].click();
    assert.equal(opened, 1);
    assert.equal(quit, 1);
    assert.equal(logs.length, 1);
    assert.match(logs[0], new RegExp(`\\[TRAY\\] event=created platform=${platform} icon_size=${size}`));
    assert.equal(trayIconSize(platform), size);
  }
});

test('createDesktopTray logs create_failed and returns null when Tray constructor throws', () => {
  const logs = [];
  const deps = fakeDeps();
  class FailingTray {
    constructor() { throw new Error('no tray daemon'); }
  }
  const tray = createDesktopTray({
    platform: 'linux',
    iconPath: '/icon.png',
    ...deps,
    Tray: FailingTray,
    onOpen: () => {},
    onQuit: () => {},
    fsExists: () => true,
    log: (l) => logs.push(l),
  });
  assert.equal(tray, null);
  assert.match(logs[0], /\[TRAY\] event=create_refused platform=linux reason=create_failed/);
});

test('createDesktopTray refuses missing icon, empty icon, and unsupported platforms with reason=', () => {
  const logs = [];
  const deps = fakeDeps();
  assert.equal(createDesktopTray({
    platform: 'win32', iconPath: '/missing.png', ...deps, onOpen: () => {}, onQuit: () => {},
    fsExists: () => false, log: (l) => logs.push(l),
  }), null);
  assert.match(logs[0], /reason=icon_missing/);

  const emptyDeps = fakeDeps({ empty: true });
  assert.equal(createDesktopTray({
    platform: 'linux', iconPath: '/empty.png', ...emptyDeps, onOpen: () => {}, onQuit: () => {},
    fsExists: () => true, log: (l) => logs.push(l),
  }), null);
  assert.match(logs[1], /reason=icon_empty/);

  assert.equal(createDesktopTray({
    platform: 'freebsd', iconPath: '/icon.png', ...deps, onOpen: () => {}, onQuit: () => {},
    fsExists: () => true, log: (l) => logs.push(l),
  }), null);
  assert.match(logs[2], /reason=unsupported_platform/);
});
