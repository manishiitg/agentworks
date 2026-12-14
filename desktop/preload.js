const { contextBridge, ipcRenderer } = require('electron');

// Read once before React mounts, so an already-dismissed tour never flashes.
let walkthroughDismissals = new Set();
try {
  walkthroughDismissals = new Set(ipcRenderer.sendSync('get-walkthrough-dismissals'));
} catch (_) {
  // Older/test shells can continue using renderer localStorage.
}

const desktopConnection = ipcRenderer.sendSync('get-desktop-connection');
// Local-dev-only render perf bridge (#7420): exposed only when the dev launcher
// exports AGENTWORKS_FRONTEND_PERF_LOG (never set in packaged releases).
const frontendPerfLogEnabled = Boolean(
  typeof process !== 'undefined' && process.env && process.env.AGENTWORKS_FRONTEND_PERF_LOG
);

contextBridge.exposeInMainWorld('electronAPI', {
  platform: process.platform,
  getDesktopConnection: () => desktopConnection,
  isNotificationWindowActive: () => ipcRenderer.sendSync('get-notification-window-active'),
  onNotificationWindowActiveChanged: (callback) => {
    const handler = (_event, focused) => callback(focused === true);
    ipcRenderer.on('notification-window-active-changed', handler);
    return () => ipcRenderer.removeListener('notification-window-active-changed', handler);
  },
  onNotifySound: (callback) => {
    const handler = (_event, payload) => callback(payload);
    ipcRenderer.on('notify-sound', handler);
    return () => ipcRenderer.removeListener('notify-sound', handler);
  },
  setNotifyUseSystemSound: (useSystem) => ipcRenderer.send('set-notify-use-system-sound', useSystem === true),
  setNativeTheme: (source) => ipcRenderer.send('set-native-theme', source),
  getDesktopApiBaseUrl: () => ipcRenderer.sendSync('get-desktop-api-origin'),
  openDesktopConnection: (id, route) => ipcRenderer.invoke('open-desktop-connection', id, route),
  onOpenProjectInPlace: (callback) => {
    const handler = (_event, target) => callback(target);
    ipcRenderer.on('open-project-in-place', handler);
    return () => ipcRenderer.removeListener('open-project-in-place', handler);
  },
  isWalkthroughDismissed: key => walkthroughDismissals.has(key),
  dismissWalkthrough: key => {
    walkthroughDismissals.add(key);
    ipcRenderer.send('dismiss-walkthrough', key);
  },
  getApiBaseUrl: () => {
    // In dev mode, prefer the runtime-config file written by the launcher.
    const runtime = window.__APP_RUNTIME_CONFIG__;
    if (runtime?.apiBaseUrl) return runtime.apiBaseUrl;
    // Otherwise, use the port the window loaded from (dynamic agent port)
    return window.location.origin;
  },
  getWorkspaceApiBaseUrl: () => {
    const runtime = window.__APP_RUNTIME_CONFIG__;
    if (runtime?.workspaceApiBaseUrl) return runtime.workspaceApiBaseUrl;
    // Workspace calls go through the agent server's /api/wp proxy, which
    // checks access and holds the workspace service token; the workspace
    // service itself refuses callers without that token.
    const runtimeApi = runtime?.apiBaseUrl || window.location.origin;
    return `${runtimeApi.replace(/\/+$/, '')}/api/wp`;
  },
  nativeSetupNotice: () => ipcRenderer.invoke('native-setup-notice'),
  nativeSetupNoticeSeen: () => ipcRenderer.invoke('native-setup-notice-seen'),
  turnOffNativeSetup: () => ipcRenderer.invoke('native-setup-off'),
  getAppVersion: () => ipcRenderer.invoke('get-app-version'),
  setDockBadge: (text) => ipcRenderer.send('set-dock-badge', text),
  setRunningActivity: (payload) => ipcRenderer.send('set-running-activity', payload),
  openExternal: (url) => ipcRenderer.send('open-external', url),
  openEditor: (payload) => ipcRenderer.invoke('open-editor', payload),
  printToPDF: (filename) => ipcRenderer.invoke('print-to-pdf', filename),
  saveFlowImage: (payload) => ipcRenderer.invoke('save-flow-image', payload),
  captureFlowImage: (payload) => ipcRenderer.invoke('capture-flow-image', payload),
  captureRegion: (payload) => ipcRenderer.invoke('capture-region', payload),
  pickWorkflowFolder: () => ipcRenderer.invoke('pick-workflow-folder'),
  pickSSHKeyFile: () => ipcRenderer.invoke('pick-ssh-key-file'),
  // Forward uncaught renderer errors to the main process so they land in the
  // main log file even when DevTools can't be opened (blank-screen post-mortem).
  logRendererError: (payload) => ipcRenderer.send('renderer-error', payload),
  ...(frontendPerfLogEnabled
    ? { flushFrontendPerf: (entries) => ipcRenderer.send('frontend-perf-flush', entries) }
    : {}),

  // Auto-update: read current update state, subscribe to progress/availability,
  // start a background download, or restart to install.
  // onUpdateProgress receives {status:'idle'|'available'|'downloading'|'ready'|'error',
  // version, releaseUrl, notes, percent, transferred, total, message}.
  getUpdateState: () => ipcRenderer.invoke('get-update-state'),
  downloadUpdate: (version) => ipcRenderer.send('download-update', version),
  checkForUpdates: () => ipcRenderer.send('check-for-updates'),
  onUpdateProgress: (cb) => {
    const handler = (_e, payload) => cb(payload);
    ipcRenderer.on('update-progress', handler);
    return () => ipcRenderer.removeListener('update-progress', handler);
  },
  restartToInstall: () => ipcRenderer.send('restart-to-install'),
  // Close the update card or "Remind me tomorrow": hides the update nudge for a day (#8071).
  snoozeUpdate: () => ipcRenderer.send('snooze-update'),
});
