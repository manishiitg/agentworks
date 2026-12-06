'use strict';

const fs = require('fs');

const SUPPORTED_TRAY_PLATFORMS = new Set(['darwin', 'win32', 'linux']);

function trayIconSize(platform = process.platform) {
  return platform === 'darwin' ? 18 : 24;
}

function createDesktopTray({
  platform = process.platform,
  iconPath,
  existingTray = null,
  Tray,
  Menu,
  nativeImage,
  onOpen,
  onQuit,
  fsExists = fs.existsSync,
  log = console.warn,
}) {
  if (existingTray) return existingTray;
  if (!SUPPORTED_TRAY_PLATFORMS.has(platform)) {
    log(`[TRAY] event=create_refused platform=${platform} reason=unsupported_platform`);
    return null;
  }
  if (!iconPath || !fsExists(iconPath)) {
    log(`[TRAY] event=create_refused platform=${platform} reason=icon_missing`);
    return null;
  }
  const icon = nativeImage.createFromPath(iconPath);
  if (!icon || icon.isEmpty()) {
    log(`[TRAY] event=create_refused platform=${platform} reason=icon_empty`);
    return null;
  }
  const size = trayIconSize(platform);
  const trayIcon = icon.resize({ width: size, height: size });
  let tray;
  try {
    tray = new Tray(trayIcon);
    tray.setToolTip('AgentWorks');
    tray.setContextMenu(Menu.buildFromTemplate([
      { label: 'Open AgentWorks', click: onOpen },
      { type: 'separator' },
      { label: 'Quit AgentWorks (Stop Servers)', click: onQuit },
    ]));
    tray.on('click', onOpen);
  } catch (err) {
    log(`[TRAY] event=create_refused platform=${platform} reason=create_failed error=${String((err && err.message) || err)}`);
    return null;
  }
  log(`[TRAY] event=created platform=${platform} icon_size=${size}`);
  return tray;
}

module.exports = { createDesktopTray, trayIconSize, SUPPORTED_TRAY_PLATFORMS };
