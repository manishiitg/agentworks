const { makeEditorOpener } = require('./lib/editorOpen');
const { app, BrowserWindow, dialog, shell, nativeTheme, Menu, Tray, ipcMain, nativeImage, session, Notification } = require('electron');
const path = require('path');
const { spawn, execFile } = require('child_process');
const http = require('http');
const https = require('https');
const fs = require('fs');
const crypto = require('crypto');
const {
  importLoginShellEnvAsync,
  mergePathDirs,
  createBoundedLogWriter: createSharedBoundedLogWriter,
  waitForHealth: waitForServersHealth,
  makeOpenExternalUrl,
  attachExternalNavigation,
  installSignalShutdown,
  spawnServer,
} = require('./lib');
const { localPorts, vaultState, vaultEnv, startVaultWithRetry, AGENT_PORT, WORKSPACE_PORT } = require('./lib/vault');

// Keep the historical data path while presenting the AgentWorks name to macOS.
// Changing userData would make existing installs appear empty after the rename.
const COMPAT_USER_DATA_PATH = path.join(app.getPath('appData'), 'runloop-desktop');
const CONFIGURED_USER_DATA_PATH = String(process.env.RUNLOOP_USER_DATA_DIR || '').trim();
const USER_DATA_PATH = CONFIGURED_USER_DATA_PATH
  ? path.resolve(CONFIGURED_USER_DATA_PATH)
  : COMPAT_USER_DATA_PATH;
app.setName('AgentWorks');
app.setPath('userData', USER_DATA_PATH);

// This account's own browser folder in /tmp, for both local servers: another account on this computer may already own
// the shared one, and then no terminal or command can start (#6785). An SSH machine's install does the same.
if (process.platform === 'linux' && !process.env.AGENTWORKS_BROWSER_STAGING_NAMESPACE) {
  process.env.AGENTWORKS_BROWSER_STAGING_NAMESPACE = `agentworks-desktop-${process.getuid()}`;
}

const { localProductEnv, stripParentClaudeEnv } = require('./lib/localProducts');
let parentClaudeEnvDropLogged = false;
const { migrateAccountAvailability } = require('./lib/accountAvailabilityMigration');
const { migrateTeamPathIdentities } = require('./lib/teamPathIdentityMigration');
const { createWalkthroughState } = require('./walkthroughState');
// Initialize lazily, after legacy profile migration has completed.
let walkthroughState;
const getWalkthroughState = () => walkthroughState ||
  (walkthroughState = createWalkthroughState(app.getPath('userData')));
ipcMain.on('get-walkthrough-dismissals', event => {
  event.returnValue = getWalkthroughState().getDismissed();
});
ipcMain.on('dismiss-walkthrough', (_event, key) => {
  try {
    getWalkthroughState().dismiss(key);
  } catch (error) {
    diagLog('[main] Failed to save walkthrough dismissal:', String(error));
  }
});

// Dynamic ports (assigned at runtime)
let dynamicAgentPort = 0;
let dynamicWorkspacePort = 0;
let dynamicVaultPort = 0;
let vaultTokenFile = '';
let plannedAgentPort = 0;
const workspaceApiToken = crypto.randomBytes(32).toString('hex');
let desktopConnectionsInstalled = false;
let desktopAgentReady = false;
let developmentAuthSecret;
const splitDevelopment = !!(process.env.DEV_URL && process.env.AGENTWORKS_DESKTOP_SOCKET && !process.env.AGENTWORKS_DEV_AGENT_BINARY);
const currentDesktopOrigin = () => splitDevelopment ? new URL(process.env.MCP_AGENT_SERVER_URL).origin : desktopAgentReady && agentProcess && agentProcess.exitCode === null && !agentProcess.killed
  ? (process.env.AGENTWORKS_DEV_AGENT_BINARY ? new URL(process.env.MCP_AGENT_SERVER_URL).origin : `http://127.0.0.1:${dynamicAgentPort}`) : null;
const desktopConnectionSecret = crypto.randomBytes(32).toString('hex');
// Admits this app's own notification stream on its local server (lib/notify.js).
const notifySecret = crypto.randomBytes(32).toString('hex');
let desktopConnectionsApi = null;
let stopNotifyStream = null;
const currentDesktopAppOrigin = () => process.env.DEV_URL ? new URL(process.env.DEV_URL).origin : currentDesktopOrigin();
const { withoutDesktopBootstrap } = require('./lib/connections');

const HEALTH_TIMEOUT_MS = 90000;
const HEALTH_POLL_MS = 100;
const HEALTH_INITIAL_DELAY_MS = 0;
const STARTUP_SPLASH_URL = 'data:text/html;charset=utf-8,' + encodeURIComponent(
  '<!doctype html><html><body style="margin:0;height:100vh;display:flex;align-items:center;justify-content:center;background:#1e1e1e;color:#9ca3af;font:14px -apple-system,BlinkMacSystemFont,sans-serif">Starting AgentWorks…</body></html>'
);
const DEFAULT_AUTH_SECRET = 'dev-secret-change-in-production';
const DEFAULT_MANAGED_LOG_MAX_BYTES = 25 * 1024 * 1024;
const LOG_TRIM_KEEP_RATIO = 0.75;
const DEFAULT_AGENT_PROMPT_LOG_MAX_SESSIONS = 10;
const AGENT_PROMPT_LOG_PRUNE_INTERVAL_MS = 10 * 60 * 1000;

function parsePositiveIntegerEnv(name, fallback) {
  const raw = process.env[name];
  if (!raw) return fallback;
  const parsed = Number.parseInt(raw, 10);
  return Number.isFinite(parsed) && parsed > 0 ? parsed : fallback;
}

function parseNonNegativeIntegerEnv(name, fallback) {
  const raw = process.env[name];
  if (raw === undefined || raw === '') return fallback;
  const parsed = Number.parseInt(raw, 10);
  return Number.isFinite(parsed) && parsed >= 0 ? parsed : fallback;
}

// The window's own light or dark (title bar, context menus) starts dark, the default look, then follows the person's
// look: 'system' for Match system, which also makes the page see the Mac's setting (#6140).
nativeTheme.themeSource = 'dark';
ipcMain.on('set-native-theme', (_event, source) => {
  if (!['system', 'light', 'dark'].includes(source) || nativeTheme.themeSource === source) return;
  nativeTheme.themeSource = source;
  console.log(`[APPEARANCE] event=native_theme source=${source} shown=${nativeTheme.shouldUseDarkColors ? 'dark' : 'light'}`);
});

// GUI-launched Mac apps inherit a minimal PATH (no Homebrew, no nvm, no ~/.local/bin),
// so spawned tools like `claude`, `npx`, etc. are not found. Resolve PATH from the user's
// login shell asynchronously in parallel with Electron init, then await before spawning
// child servers. Release helpers always precede the host PATH.
if (app.isPackaged) {
  process.env.MCP_BRIDGE_BINARY = path.join(process.resourcesPath, 'bin', process.platform === 'win32' ? 'mcpbridge.exe' : 'mcpbridge');
}
function prependPackagedBinDir() {
  if (!app.isPackaged) return;
  const binDir = path.join(process.resourcesPath, 'bin');
  const existing = process.env.PATH || '';
  const parts = existing.split(path.delimiter).filter(Boolean);
  if (parts[0] === binDir) return;
  process.env.PATH = [binDir, ...parts.filter((p) => p !== binDir)].join(path.delimiter);
}

let serverRuntimeSearchDirs = [];

function syncRuntimeSearchDirsFromServer(port) {
  if (!port) return Promise.resolve();
  return new Promise((resolve) => {
    const req = http.get(
      { host: '127.0.0.1', port, path: '/api/llm-config/providers', timeout: 5000 },
      (res) => {
        const chunks = [];
        res.on('data', (chunk) => chunks.push(chunk));
        res.on('end', () => {
          try {
            if (res.statusCode === 200) {
              const payload = JSON.parse(Buffer.concat(chunks).toString('utf8'));
              if (Array.isArray(payload?.runtime_search_dirs) && payload.runtime_search_dirs.length > 0) {
                serverRuntimeSearchDirs = payload.runtime_search_dirs;
                mergePathDirs(serverRuntimeSearchDirs);
                prependPackagedBinDir();
              }
            }
          } catch (_) {}
          resolve();
        });
      },
    );
    req.on('error', () => resolve());
    req.on('timeout', () => {
      req.destroy();
      resolve();
    });
  });
}

const loginEnvReady = importLoginShellEnvAsync().then(() => {
  prependPackagedBinDir();
});

app.whenReady().then(() => {
  const { powerMonitor } = require('electron');
  powerMonitor.on('resume', () => {
    importLoginShellEnvAsync({ extraPathDirs: serverRuntimeSearchDirs })
      .then(() => {
        prependPackagedBinDir();
        if (desktopAgentReady && dynamicAgentPort) {
          return syncRuntimeSearchDirsFromServer(dynamicAgentPort);
        }
      })
      .catch(() => {});
  });
});

const MANAGED_LOG_MAX_BYTES = parsePositiveIntegerEnv('RUNLOOP_MAX_LOG_BYTES', DEFAULT_MANAGED_LOG_MAX_BYTES);
const AGENT_PROMPT_LOG_MAX_SESSIONS = parseNonNegativeIntegerEnv(
  'RUNLOOP_AGENT_PROMPTS_MAX_SESSIONS',
  parseNonNegativeIntegerEnv('LOG_AGENT_PROMPTS_MAX_SESSIONS', DEFAULT_AGENT_PROMPT_LOG_MAX_SESSIONS)
);

const { installDevFrontendPerfLogger } = require('./lib/frontendPerfLog');

let workspaceProcess = null;
let agentProcess = null;
let vaultProcess = null;
// PLAT-856-502: a local server that stops on its own is restarted, a few times at most.
let appQuitting = false;
let localServerRestarts = [];
let mainWindow = null;
let settingsWindow = null;
let tray = null;
let agentPromptLogPruneInterval = null;
let frontendPerfLogger = null;
let baseDockIcon = null;
let dockActivityFrameTimer = null;
let dockActivityFrameIndex = 0;
let dockActivityRunningCount = 0;
let dockActivityBounceId = null;

// --- Diagnostic logging -----------------------------------------------------
// Console output is lost when the renderer blanks out and DevTools/terminal
// can't be opened. Mirror crash/error diagnostics to <userData>/logs/main.log
// so a post-mortem is always available. Best-effort; the logger never throws.
let diagLogStream = null;
function safeStringify(value) {
  try { return JSON.stringify(value); } catch (_e) { return String(value); }
}

// Bounded log writers are shared with the other desktop shells (lib/boundedLog.js);
// this keeps the local signature every call site here uses.
function createBoundedLogWriter(filePath, maxBytes = MANAGED_LOG_MAX_BYTES) {
  return createSharedBoundedLogWriter(filePath, { maxBytes, keepRatio: LOG_TRIM_KEEP_RATIO, appName: 'AgentWorks' });
}

function pruneAgentPromptLogs(userDataPath) {
  if (AGENT_PROMPT_LOG_MAX_SESSIONS <= 0) return;

  const promptRoot = path.join(userDataPath, 'logs', 'agent_prompts');
  let entries;
  try {
    entries = fs.readdirSync(promptRoot, { withFileTypes: true });
  } catch (_e) {
    return;
  }

  const sessionDirs = [];
  for (const entry of entries) {
    if (!entry.isDirectory()) continue;
    const fullPath = path.join(promptRoot, entry.name);
    try {
      const stat = fs.statSync(fullPath);
      sessionDirs.push({ name: entry.name, fullPath, mtimeMs: stat.mtimeMs });
    } catch (_e) {
      /* best-effort cleanup */
    }
  }

  if (sessionDirs.length <= AGENT_PROMPT_LOG_MAX_SESSIONS) return;

  sessionDirs.sort((a, b) => {
    if (b.mtimeMs !== a.mtimeMs) return b.mtimeMs - a.mtimeMs;
    return b.name.localeCompare(a.name);
  });

  for (const dir of sessionDirs.slice(AGENT_PROMPT_LOG_MAX_SESSIONS)) {
    try {
      fs.rmSync(dir.fullPath, { recursive: true, force: true });
      console.log(`[main] Pruned old agent prompt log session: ${dir.name}`);
    } catch (err) {
      console.warn('[main] Failed to prune agent prompt log session:', dir.name, err && err.message ? err.message : err);
    }
  }
}

function startAgentPromptLogPruning(userDataPath) {
  pruneAgentPromptLogs(userDataPath);
  if (agentPromptLogPruneInterval) clearInterval(agentPromptLogPruneInterval);
  agentPromptLogPruneInterval = setInterval(() => pruneAgentPromptLogs(userDataPath), AGENT_PROMPT_LOG_PRUNE_INTERVAL_MS);
  if (agentPromptLogPruneInterval.unref) agentPromptLogPruneInterval.unref();
}

function diagLog(...args) {
  const text = args.map((a) => (typeof a === 'string' ? a : safeStringify(a))).join(' ');
  const line = `[${new Date().toISOString()}] ${text}\n`;
  console.error(line.trimEnd());
  try {
    if (!diagLogStream) {
      const logsDir = path.join(app.getPath('userData'), 'logs');
      if (!fs.existsSync(logsDir)) fs.mkdirSync(logsDir, { recursive: true });
      diagLogStream = createBoundedLogWriter(path.join(logsDir, 'main.log'));
    }
    diagLogStream.write(line);
  } catch (_e) {
    /* best-effort: never let logging crash the app */
  }
}

// Renderer forwards uncaught errors / unhandled rejections / React error-boundary
// catches here (via the electronAPI.logRendererError preload bridge), so a blank
// screen leaves a trace even with no DevTools.
ipcMain.on('renderer-error', (_event, payload) => {
  diagLog('[renderer-error]', payload);
});

// Opt-in out-of-band debugging: launch with ELECTRON_REMOTE_DEBUG_PORT=9222 and
// attach Chrome at http://localhost:9222 even when the window is wedged/blank.
if (process.env.ELECTRON_REMOTE_DEBUG_PORT) {
  app.commandLine.appendSwitch('remote-debugging-port', process.env.ELECTRON_REMOTE_DEBUG_PORT);
}

function migrateLegacyUserData() {
  // A caller-selected profile is intentionally isolated. Importing a sibling
  // legacy profile would silently defeat that isolation on first launch.
  if (CONFIGURED_USER_DATA_PATH) {
    return;
  }
  const userDataPath = app.getPath('userData');
  const hasCurrentData = fs.existsSync(userDataPath) && fs.readdirSync(userDataPath).length > 0;
  if (hasCurrentData) {
    return;
  }

  const legacyProductName = ['Agent', 'Forge'].join('');
  const legacyUserDataPath = path.join(path.dirname(userDataPath), legacyProductName);
  if (legacyUserDataPath === userDataPath || !fs.existsSync(legacyUserDataPath)) {
    return;
  }

  try {
    fs.mkdirSync(userDataPath, { recursive: true });
    fs.cpSync(legacyUserDataPath, userDataPath, { recursive: true, errorOnExist: false });
    console.log(`[main] Migrated legacy user data from ${legacyUserDataPath} to ${userDataPath}`);
  } catch (error) {
    console.warn('[main] Failed to migrate legacy AgentWorks user data:', error);
  }
}

// Settings Management
function loadSettings() {
  const configPath = path.join(app.getPath('userData'), 'config.json');
  try {
    if (fs.existsSync(configPath)) {
      return JSON.parse(fs.readFileSync(configPath, 'utf8'));
    }
  } catch (e) {
    console.error('Failed to load settings:', e);
  }
  return { docsDir: '', authSecret: '', logAgentPrompts: false };
}

// Show a modal asking the user for the AUTH_SECRET used to encrypt provider keys.
// mode='unlock' (existing encrypted file) or 'create' (no file yet — just choose a secret).
// Resolves with the entered value (empty string = skip).
function promptAuthSecret(mode) {
  return new Promise((resolve) => {
    const win = new BrowserWindow({
      width: 460,
      height: 320,
      resizable: false,
      modal: true,
      parent: mainWindow || undefined,
      title: mode === 'unlock' ? 'Unlock Workspace Keys' : 'Set Workspace Encryption Secret',
      webPreferences: { nodeIntegration: true, contextIsolation: false },
    });
    let answered = false;
    const finish = (value) => {
      if (answered) return;
      answered = true;
      ipcMain.removeListener('auth-secret-result', handler);
      try { win.close(); } catch (_) {}
      resolve(value);
    };
    const handler = (_event, value) => finish(value);
    ipcMain.on('auth-secret-result', handler);
    win.on('closed', () => finish(''));
    win.loadFile(path.join(__dirname, 'auth-prompt.html'), { hash: mode });
  });
}

// Resolve workspace docs dir on first launch.
// Precedence: RUNLOOP_DOCS_DIR env > settings.docsDir > prompt user to pick > default (userData/workspace-docs)
async function resolveDocsDir() {
  if (process.env.RUNLOOP_DOCS_DIR) return process.env.RUNLOOP_DOCS_DIR;

  const settings = loadSettings();
  if (settings.docsDir && fs.existsSync(settings.docsDir)) return settings.docsDir;

  // First launch (or the folder was deleted): use the default without asking.
  // A question here came before any window and could hide behind other apps,
  // so the app looked stuck (PLAT-856-502). Settings > Workspace Folder changes it.
  const chosen = path.join(app.getPath('userData'), 'workspace-docs');
  fs.mkdirSync(chosen, { recursive: true });
  saveSettings({ ...settings, docsDir: chosen });
  return chosen;
}

function saveSettings(settings) {
  const configPath = path.join(app.getPath('userData'), 'config.json');
  fs.writeFileSync(configPath, JSON.stringify(settings, null, 2));
}

function generateAuthSecret() {
  return crypto.randomBytes(32).toString('hex');
}

function hasStoredProviderKeysPayload(keys) {
  if (!keys || typeof keys !== 'object') return false;

  const stringFields = [
    'openrouter',
    'openai',
    'anthropic',
    'zai',
    'kimi',
    'vertex',
    'codex_cli',
    'cursor_cli',
    'agy_cli',
    'minimax',
    'minimax_coding_plan',
    'elevenlabs',
    'deepgram',
  ];
  if (stringFields.some((field) => typeof keys[field] === 'string' && keys[field].trim())) {
    return true;
  }
  if (keys.bedrock && typeof keys.bedrock.region === 'string' && keys.bedrock.region.trim()) {
    return true;
  }
  if (
    keys.azure &&
    typeof keys.azure.endpoint === 'string' &&
    keys.azure.endpoint.trim() &&
    typeof keys.azure.api_key === 'string' &&
    keys.azure.api_key.trim()
  ) {
    return true;
  }
  return false;
}

function decryptProviderKeysContentWithSecret(content, secret) {
  const data = Buffer.from(content, 'base64');
  const nonceSize = 12;
  const tagSize = 16;
  if (data.length < nonceSize + tagSize) throw new Error('encrypted provider keys payload is too short');

  const nonce = data.subarray(0, nonceSize);
  const ciphertext = data.subarray(nonceSize, data.length - tagSize);
  const tag = data.subarray(data.length - tagSize);
  const key = crypto.createHmac('sha256', Buffer.from(secret)).update('secrets-encryption-key').digest();
  const decipher = crypto.createDecipheriv('aes-256-gcm', key, nonce);
  decipher.setAAD(Buffer.from('provider-keys'));
  decipher.setAuthTag(tag);
  const plaintext = Buffer.concat([decipher.update(ciphertext), decipher.final()]).toString('utf8');
  return JSON.parse(plaintext);
}

function encryptProviderKeysPayloadWithSecret(payload, secret) {
  const plaintext = Buffer.from(JSON.stringify(payload));
  const nonce = crypto.randomBytes(12);
  const key = crypto.createHmac('sha256', Buffer.from(secret)).update('secrets-encryption-key').digest();
  const cipher = crypto.createCipheriv('aes-256-gcm', key, nonce);
  cipher.setAAD(Buffer.from('provider-keys'));
  const ciphertext = Buffer.concat([cipher.update(plaintext), cipher.final()]);
  const tag = cipher.getAuthTag();
  return Buffer.concat([nonce, ciphertext, tag]).toString('base64');
}

function removeFileIfPresent(filePath) {
  try {
    fs.rmSync(filePath, { force: true });
  } catch (err) {
    diagLog('[main] Failed to remove empty provider keys file:', String(err && err.message ? err.message : err));
  }
}

function inspectProviderKeysFileForStartup(providerKeysPath) {
  if (!fs.existsSync(providerKeysPath)) return { needsUnlock: false };

  let content = '';
  try {
    content = fs.readFileSync(providerKeysPath, 'utf8').trim();
  } catch (err) {
    diagLog('[main] Failed to inspect provider keys file:', String(err && err.message ? err.message : err));
    return { needsUnlock: true };
  }

  if (!content) {
    removeFileIfPresent(providerKeysPath);
    return { needsUnlock: false };
  }

  try {
    const plaintext = JSON.parse(content);
    if (!hasStoredProviderKeysPayload(plaintext)) {
      removeFileIfPresent(providerKeysPath);
      return { needsUnlock: false };
    }
    return { needsUnlock: false, migratableKeys: plaintext };
  } catch (_) {}

  try {
    const plaintext = decryptProviderKeysContentWithSecret(content, DEFAULT_AUTH_SECRET);
    if (!hasStoredProviderKeysPayload(plaintext)) {
      removeFileIfPresent(providerKeysPath);
      return { needsUnlock: false };
    }
    return { needsUnlock: false, migratableKeys: plaintext };
  } catch (_) {}

  return { needsUnlock: true };
}

function persistAuthSecret(settings, authSecret) {
  saveSettings({ ...settings, authSecret });
  process.env.AUTH_SECRET = authSecret;
  return authSecret;
}

function persistGeneratedAuthSecret(settings) {
  return persistAuthSecret(settings, generateAuthSecret());
}

function migrateProviderKeysToGeneratedSecret(providerKeysPath, keys, settings) {
  const generated = generateAuthSecret();
  const encoded = encryptProviderKeysPayloadWithSecret(keys, generated);
  fs.writeFileSync(providerKeysPath, encoded);
  return persistAuthSecret(settings, generated);
}

async function clearFrontendCacheIfVersionChanged() {
  if (!app.isPackaged) return;

  const settings = loadSettings();
  const currentVersion = app.getVersion();
  if (settings.lastFrontendCacheVersion === currentVersion) return;

  try {
    console.log(`[main] Clearing frontend cache for version ${currentVersion}`);
    await session.defaultSession.clearCache();
    await session.defaultSession.clearStorageData({
      storages: ['serviceworkers', 'cachestorage'],
    });
    saveSettings({ ...settings, lastFrontendCacheVersion: currentVersion });
  } catch (err) {
    diagLog('[main] Failed to clear frontend cache after version change:', String(err && err.message ? err.message : err));
  }
}

function withDesktopVersionCacheBust(url) {
  if (!app.isPackaged || process.env.DEV_URL) return url;

  try {
    const parsed = new URL(url);
    parsed.searchParams.set('runloop_version', app.getVersion());
    return parsed.toString();
  } catch (_) {
    return url;
  }
}

// IPC Handlers for Settings
ipcMain.handle('get-settings', () => loadSettings());
ipcMain.handle('get-app-version', () => app.getVersion());
let notifyUseSystemSound = false;
ipcMain.on('set-notify-use-system-sound', (_event, useSystem) => {
  notifyUseSystemSound = useSystem === true;
});
ipcMain.on('get-notification-window-active', event => {
  const window = BrowserWindow.fromWebContents(event.sender);
  event.returnValue = window === mainWindow && require('./lib/notify').notificationWindowActive(window, process.platform);
});
ipcMain.handle('pick-docs-dir', async () => {
  const result = await dialog.showOpenDialog({
    title: 'Select workspace-docs folder',
    properties: ['openDirectory', 'createDirectory'],
  });
  if (result.canceled || !result.filePaths[0]) return null;
  return result.filePaths[0];
});
// Connect SSH machine (#6304): choose a private key file. Only its path goes back to the app; the key is never read here.
ipcMain.handle('pick-ssh-key-file', async () => {
  const result = await dialog.showOpenDialog(mainWindow || undefined, {
    title: 'Choose your SSH key file',
    defaultPath: path.join(require('os').homedir(), '.ssh'),
    properties: ['openFile', 'showHiddenFiles'],
  });
  if (result.canceled || !result.filePaths[0]) return null;
  return result.filePaths[0];
});
ipcMain.handle('pick-workflow-folder', async () => {
  const result = await dialog.showOpenDialog(mainWindow || undefined, {
    title: 'Attach a folder to this workflow',
    properties: ['openDirectory'],
  });
  if (result.canceled || !result.filePaths[0]) return null;
  return result.filePaths[0];
});

ipcMain.on('save-settings', (event, settings) => {
  // The settings window sends only its own fields; keep the rest (cache
  // version, nightly builds choice).
  saveSettings({ ...loadSettings(), ...settings });
  if (settings.docsDir) process.env.RUNLOOP_DOCS_DIR = settings.docsDir;
  if (settings.authSecret !== undefined) process.env.AUTH_SECRET = settings.authSecret;
  if (settingsWindow) settingsWindow.close();
  
  // Restart servers to apply changes
  dialog.showMessageBox(mainWindow, {
    type: 'info',
    title: 'Restart Required',
    message: 'Settings saved. The application servers will now restart to apply changes.',
    buttons: ['OK']
  }).then(() => {
    restartServers();
  });
});

// IPC Handler for dynamic workspace port
ipcMain.on('get-workspace-port', (event) => {
  event.returnValue = process.env.DEV_URL ? 8081 : dynamicWorkspacePort;
});

function openSettingsWindow() {
  if (settingsWindow) {
    settingsWindow.focus();
    return;
  }

  settingsWindow = new BrowserWindow({
    width: 500,
    height: 600,
    title: 'Settings',
    backgroundColor: '#1e1e1e',
    parent: mainWindow,
    modal: true,
    webPreferences: {
      nodeIntegration: true,
      contextIsolation: false // Simplifies simple settings UI
    }
  });

  settingsWindow.loadFile(path.join(__dirname, 'settings.html'));
  settingsWindow.on('closed', () => {
    settingsWindow = null;
  });
}

function restartServers() {
  if (splitDevelopment) {
    // These processes belong to the person's separate terminals.
    mainWindow?.reload();
    return;
  }
  killChildren();
  // Small delay to ensure ports freed
  setTimeout(() => {
    const userDataPath = app.getPath('userData');
    startAgentPromptLogPruning(userDataPath);
    const started = process.env.AGENTWORKS_DEV_AGENT_BINARY
      ? spawnDevelopmentAgent()
      : startLocalServers(userDataPath)
        .then(() => {
          const agentHealthUrl = `http://127.0.0.1:${dynamicAgentPort}/api/health`;
          const workspaceHealthUrl = `http://127.0.0.1:${dynamicWorkspacePort}/health`;
          return waitForHealth(agentHealthUrl, workspaceHealthUrl);
        });
    started.then(() => {
        desktopAgentReady = true;
        if (!mainWindow || mainWindow.isDestroyed()) return;
        let route = '/';
        try {
          const previous = new URL(mainWindow.webContents.getURL());
          if (previous.protocol === 'http:') route = previous.pathname + previous.search;
        } catch (_) {}
        mainWindow.loadURL(currentDesktopAppOrigin() + route);
      })
      .catch(err => {
        showErrorAndExit('Failed to restart servers: ' + err);
      });
  }, 2000); // Increased delay to 2s
}

// Setup Native Application Menu
function createMenu() {
  const isMac = process.platform === 'darwin';

  const template = [
    // { role: 'appMenu' }
    ...(isMac ? [{
      label: app.name,
      submenu: [
        { role: 'about' },
        { type: 'separator' },
        { label: 'Check for Updates…', click: () => checkForUpdates(true) },
        {
          label: 'Get Nightly Builds',
          type: 'checkbox',
          checked: loadSettings().nightlyUpdates === true,
          click: (item) => {
            saveSettings({ ...loadSettings(), nightlyUpdates: item.checked });
            if (item.checked) checkForUpdates(true);
          },
        },
        { type: 'separator' },
        { label: 'Settings...', click: openSettingsWindow },
        { type: 'separator' },
        { role: 'services' },
        { type: 'separator' },
        { role: 'hide' },
        { role: 'hideOthers' },
        { role: 'unhide' },
        { type: 'separator' },
        { role: 'quit' }
      ]
    }] : []),
    // { role: 'fileMenu' }
    {
      label: 'File',
      submenu: [
        { label: 'Check for Updates…', click: () => checkForUpdates(true) },
        ...(!isMac ? [{
          label: 'Get Nightly Builds',
          type: 'checkbox',
          checked: loadSettings().nightlyUpdates === true,
          click: (item) => {
            saveSettings({ ...loadSettings(), nightlyUpdates: item.checked });
            if (item.checked) checkForUpdates(true);
          },
        }] : []),
        { label: 'Settings...', click: openSettingsWindow },
        { type: 'separator' },
        { role: isMac ? 'close' : 'quit' }
      ]
    },
    // { role: 'editMenu' }
    {
      label: 'Edit',
      submenu: [
        { role: 'undo' },
        { role: 'redo' },
        { type: 'separator' },
        { role: 'cut' },
        { role: 'copy' },
        { role: 'paste' },
        ...(isMac ? [
          { role: 'pasteAndMatchStyle' },
          { role: 'delete' },
          { role: 'selectAll' },
          { type: 'separator' },
          {
            label: 'Speech',
            submenu: [
              { role: 'startSpeaking' },
              { role: 'stopSpeaking' }
            ]
          }
        ] : [
          { role: 'delete' },
          { type: 'separator' },
          { role: 'selectAll' }
        ])
      ]
    },
    // { role: 'viewMenu' }
    {
      label: 'View',
      submenu: [
        { role: 'reload' },
        { role: 'forceReload' },
        { role: 'toggleDevTools' },
        { type: 'separator' },
        { role: 'resetZoom' },
        { role: 'zoomIn' },
        { role: 'zoomOut' },
        { type: 'separator' },
        { role: 'togglefullscreen' }
      ]
    },
    // { role: 'windowMenu' }
    {
      label: 'Window',
      submenu: [
        { role: 'minimize' },
        { role: 'zoom' },
        ...(isMac ? [
          { type: 'separator' },
          { role: 'front' },
          { type: 'separator' },
          { role: 'window' }
        ] : [
          { role: 'close' }
        ])
      ]
    },
    {
      role: 'help',
      submenu: [
        {
          label: 'Learn More',
          click: async () => {
            await shell.openExternal('https://github.com/manishiitg/coding-agent-loop')
          }
        }
      ]
    }
  ];

  const menu = Menu.buildFromTemplate(template);
  Menu.setApplicationMenu(menu);
}

ipcMain.handle('print-to-pdf', async (event, suggestedFilename) => {
  const { canceled, filePath } = await dialog.showSaveDialog(mainWindow, {
    defaultPath: suggestedFilename,
    filters: [{ name: 'PDF Files', extensions: ['pdf'] }]
  })
  if (canceled || !filePath) return { canceled: true }
  const data = await event.sender.printToPDF({
    printBackground: true,
    pageSize: 'A4',
    margins: { marginType: 'custom', top: 15000, bottom: 15000, left: 10000, right: 10000 }
  })
  await require('fs').promises.writeFile(filePath, data)
  return { canceled: false }
})

ipcMain.handle('save-flow-image', async (event, { filename, dataUrl, format }) => {
  const extension = format === 'jpeg' ? 'jpg' : format === 'svg' ? 'svg' : 'png';
  const safeFilename = (filename || `workflow-flow.${extension}`).replace(/[\\/]/g, '-');
  const downloadsDir = app.getPath('downloads');
  const parsed = path.parse(safeFilename);
  let filePath = path.join(downloadsDir, safeFilename);
  let suffix = 1;
  while (fs.existsSync(filePath)) {
    filePath = path.join(downloadsDir, `${parsed.name}-${suffix}${parsed.ext || `.${extension}`}`);
    suffix += 1;
  }

  const rawData = String(dataUrl || '');
  const commaIndex = rawData.indexOf(',');
  const base64 = commaIndex >= 0 ? rawData.slice(commaIndex + 1) : rawData;
  const buffer = Buffer.from(base64, 'base64');
  if (format === 'png' && !buffer.subarray(0, 8).equals(Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]))) {
    throw new Error('PNG export payload was invalid.');
  }
  if (format === 'svg' && !buffer.toString('utf8', 0, 128).trimStart().startsWith('<svg')) {
    throw new Error('SVG export payload was invalid.');
  }
  await fs.promises.writeFile(filePath, buffer);
  return { canceled: false, filePath };
});

ipcMain.handle('capture-flow-image', async (event, { filename, format, rect }) => {
  const extension = format === 'jpeg' ? 'jpg' : 'png';
  const safeFilename = (filename || `workflow-flow.${extension}`).replace(/[\\/]/g, '-');
  const downloadsDir = app.getPath('downloads');
  const parsed = path.parse(safeFilename);
  let filePath = path.join(downloadsDir, safeFilename);
  let suffix = 1;
  while (fs.existsSync(filePath)) {
    filePath = path.join(downloadsDir, `${parsed.name}-${suffix}${parsed.ext || `.${extension}`}`);
    suffix += 1;
  }

  const bounds = {
    x: Math.max(0, Math.round(rect?.x || 0)),
    y: Math.max(0, Math.round(rect?.y || 0)),
    width: Math.max(1, Math.round(rect?.width || 1)),
    height: Math.max(1, Math.round(rect?.height || 1)),
  };
  const image = await event.sender.capturePage(bounds);
  const buffer = format === 'jpeg' ? image.toJPEG(95) : image.toPNG();
  await fs.promises.writeFile(filePath, buffer);
  return { canceled: false, filePath };
});

// Capture a single on-screen rectangle and return it as a PNG data URL WITHOUT
// writing to disk. Used by the report exporter to scroll-and-stitch a tall
// report into one full-length, pixel-perfect image (capturePage only grabs the
// visible viewport, so the renderer captures each slice and stitches them).
ipcMain.handle('capture-region', async (event, { rect }) => {
  const bounds = {
    x: Math.max(0, Math.round(rect?.x || 0)),
    y: Math.max(0, Math.round(rect?.y || 0)),
    width: Math.max(1, Math.round(rect?.width || 1)),
    height: Math.max(1, Math.round(rect?.height || 1)),
  };
  const image = await event.sender.capturePage(bounds);
  return { dataUrl: image.toDataURL() };
});

// IPC Handler for Dock Badge
ipcMain.on('set-dock-badge', (event, text) => {
  if (process.platform === 'darwin') {
    app.dock.setBadge(text);
  }
});

ipcMain.on('set-running-activity', (_event, payload) => {
  const count = Number(payload && payload.count);
  dockActivityRunningCount = Number.isFinite(count) && count > 0 ? Math.floor(count) : 0;
  updateDockActivityAnimation();
});

// External-URL handling is shared with the other desktop shells (lib/externalNav.js).
const openExternalUrl = makeOpenExternalUrl(shell);

const openChosenEditor = makeEditorOpener(shell, execFile);
ipcMain.handle('open-editor', async (event, payload) => {
  // Only the trusted main renderer, never a report iframe or auxiliary window.
  if (!mainWindow || event.sender !== mainWindow.webContents || event.senderFrame !== mainWindow.webContents.mainFrame) {
    return { ok: false, error: 'Open the editor from your project in the main app window.' };
  }
  return openChosenEditor(payload);
});

// IPC Handler for opening external URLs
ipcMain.on('open-external', (event, url) => {
  // External sign-in and browser-connection links may contain one-use credentials.
  openExternalUrl(url, 'ipc');
});

function getResourcesDir() {
  if (app.isPackaged) {
    return process.resourcesPath;
  }
  return path.join(__dirname, 'resources');
}

// Unify all agent log files under <userData>/logs/.
//
// The Go agent server hardcodes paths like `logs/llm_debug.log` and
// `logs/schedule.log` (also `logs/agent_prompts/` when LOG_AGENT_PROMPTS=true)
// relative to its cwd, which in packaged mode is the .app's Resources dir.
// That means those logs land *inside the app bundle* and get wiped on every
// reinstall/upgrade. We symlink Resources/logs → <userData>/logs so all log
// files end up in the same persistent place as agent.log + workspace.log.
//
// Idempotent: safe to call on every launch.
function unifyAgentLogsDir(userDataPath) {
  if (!app.isPackaged || process.platform === 'linux') return; // dev runs from agent_go/; Linux uses userDataPath as cwd
  try {
    const userLogsDir = path.join(userDataPath, 'logs');
    const resourcesLogsDir = path.join(getResourcesDir(), 'logs');
    fs.mkdirSync(userLogsDir, { recursive: true });

    let stat;
    try { stat = fs.lstatSync(resourcesLogsDir); } catch (_) { stat = null; }

    if (stat && stat.isSymbolicLink()) {
      const current = fs.readlinkSync(resourcesLogsDir);
      if (current === userLogsDir) return; // already linked correctly
      fs.unlinkSync(resourcesLogsDir);
    } else if (stat && stat.isDirectory()) {
      // Move any existing files into userLogsDir (don't lose old logs), then rm dir.
      for (const entry of fs.readdirSync(resourcesLogsDir)) {
        const src = path.join(resourcesLogsDir, entry);
        const dst = path.join(userLogsDir, entry);
        try {
          if (!fs.existsSync(dst)) fs.renameSync(src, dst);
        } catch (e) {
          console.warn('[main] could not move existing log', entry, e.message);
        }
      }
      try { fs.rmSync(resourcesLogsDir, { recursive: true, force: true }); } catch (_) {}
    }

    fs.symlinkSync(userLogsDir, resourcesLogsDir, process.platform === 'win32' ? 'junction' : 'dir');
    console.log(`[main] Linked ${resourcesLogsDir} → ${userLogsDir}`);
  } catch (err) {
    console.warn('[main] Failed to unify logs dir:', err && err.message ? err.message : err);
  }
}

function getBinaryPath(name) {
  const base = getResourcesDir();
  return path.join(base, process.platform === 'win32' ? `${name}.exe` : name);
}

function getLandlockRunnerPath() {
  if (process.platform !== 'linux') return '';
  if (process.env.AGENTWORKS_LANDLOCK_RUNNER) return process.env.AGENTWORKS_LANDLOCK_RUNNER;
  const base = getResourcesDir();
  for (const candidate of [path.join(base, 'bin', 'video-studio-landlock-runner'), path.join(base, 'video-studio-landlock-runner')]) {
    if (fs.existsSync(candidate)) return candidate;
  }
  return '';
}

function getAppIconPath() {
  if (app.isPackaged) {
    return path.join(process.resourcesPath, 'icons', 'icon.png');
  }
  return path.join(__dirname, 'resources', 'icons', 'icon.png');
}

function loadAppIcon() {
  const iconPath = getAppIconPath();
  if (!fs.existsSync(iconPath)) {
    console.warn(`[main] App icon not found at ${iconPath}`);
    return null;
  }

  const icon = nativeImage.createFromPath(iconPath);
  if (icon.isEmpty()) {
    console.warn(`[main] Failed to load app icon from ${iconPath}`);
    return null;
  }

  return icon;
}

function applyAppIcon() {
  const icon = loadAppIcon();
  if (!icon) return;
  baseDockIcon = icon;

  if (process.platform === 'darwin' && app.dock) {
    app.dock.setIcon(icon);
  }
}

function createDockActivityIcon(frameIndex) {
  const baseIcon = baseDockIcon || loadAppIcon();
  if (!baseIcon || baseIcon.isEmpty()) return null;
  baseDockIcon = baseIcon;

  const size = 256;
  const bitmap = Buffer.from(baseIcon.resize({ width: size, height: size }).toBitmap());
  const frames = [
    { ringOpacity: 0.28, dotOpacity: 0.95, radius: 22 },
    { ringOpacity: 0.58, dotOpacity: 1, radius: 34 },
    { ringOpacity: 0.24, dotOpacity: 0.9, radius: 46 },
  ];
  const frame = frames[frameIndex % frames.length];
  const cx = 196;
  const cy = 60;
  const stroke = 14;
  const cyan = { r: 34, g: 211, b: 238 };

  const blendPixel = (x, y, opacity) => {
    if (x < 0 || y < 0 || x >= size || y >= size) return;
    const idx = (y * size + x) * 4;
    const inv = 1 - opacity;
    // Electron bitmap buffers are BGRA; keep alpha opaque so the Dock tile stays crisp.
    bitmap[idx] = Math.round(bitmap[idx] * inv + cyan.b * opacity);
    bitmap[idx + 1] = Math.round(bitmap[idx + 1] * inv + cyan.g * opacity);
    bitmap[idx + 2] = Math.round(bitmap[idx + 2] * inv + cyan.r * opacity);
    bitmap[idx + 3] = 255;
  };

  const minX = Math.max(0, Math.floor(cx - frame.radius - stroke));
  const maxX = Math.min(size - 1, Math.ceil(cx + frame.radius + stroke));
  const minY = Math.max(0, Math.floor(cy - frame.radius - stroke));
  const maxY = Math.min(size - 1, Math.ceil(cy + frame.radius + stroke));

  for (let y = minY; y <= maxY; y += 1) {
    for (let x = minX; x <= maxX; x += 1) {
      const dist = Math.hypot(x - cx, y - cy);
      if (dist <= 18) {
        blendPixel(x, y, frame.dotOpacity);
      } else if (Math.abs(dist - frame.radius) <= stroke / 2) {
        blendPixel(x, y, frame.ringOpacity);
      }
    }
  }

  return nativeImage.createFromBitmap(bitmap, { width: size, height: size });
}

function isMainWindowBackgrounded() {
  if (!mainWindow || mainWindow.isDestroyed()) return true;
  return mainWindow.isMinimized() || !mainWindow.isVisible();
}

function stopDockActivityAnimation() {
  if (dockActivityFrameTimer) {
    clearInterval(dockActivityFrameTimer);
    dockActivityFrameTimer = null;
  }
  if (process.platform === 'darwin' && app.dock && dockActivityBounceId !== null) {
    app.dock.cancelBounce(dockActivityBounceId);
    dockActivityBounceId = null;
  }
  dockActivityFrameIndex = 0;
  if (process.platform === 'darwin' && app.dock && baseDockIcon && !baseDockIcon.isEmpty()) {
    app.dock.setIcon(baseDockIcon);
  }
}

function renderDockActivityFrame() {
  if (process.platform !== 'darwin' || !app.dock) return;
  const icon = createDockActivityIcon(dockActivityFrameIndex);
  dockActivityFrameIndex += 1;
  if (icon && !icon.isEmpty()) {
    app.dock.setIcon(icon);
  }
}

function updateDockActivityAnimation() {
  if (process.platform !== 'darwin' || !app.dock) return;
  const shouldAnimate = dockActivityRunningCount > 0 && isMainWindowBackgrounded();
  if (!shouldAnimate) {
    stopDockActivityAnimation();
    return;
  }

  if (!dockActivityFrameTimer) {
    renderDockActivityFrame();
    dockActivityFrameTimer = setInterval(renderDockActivityFrame, 650);
    if (dockActivityBounceId === null) {
      dockActivityBounceId = app.dock.bounce('informational');
    }
  }
}

function openMainWindow() {
  if (mainWindow) {
    mainWindow.show();
    mainWindow.focus();
    return;
  }

  const devUrl = process.env.DEV_URL;
  if (devUrl) {
    createWindow(devUrl);
    startNotifications();
    return;
  }

  if (dynamicAgentPort) {
    createWindow();
  }
}

const { createDesktopTray } = require('./lib/tray');

function createTray() {
  tray = createDesktopTray({
    platform: process.platform,
    iconPath: getAppIconPath(),
    existingTray: tray,
    Tray,
    Menu,
    nativeImage,
    onOpen: openMainWindow,
    onQuit: () => app.quit(),
    log: (line) => diagLog(line),
  });
}

// isPortInUse function is no longer needed with dynamic ports
// but we keep it if we ever need to check specific ports

function spawnWorkspace(userDataPath, ports) {
  return new Promise((resolve, reject) => {
    try {
      migrateTeamPathIdentities({ stateDir: process.env.AGENTWORKS_STATE_ROOT || path.join(userDataPath, 'state'), docsDir: process.env.RUNLOOP_DOCS_DIR || path.join(userDataPath, 'workspace-docs') });
    } catch (error) { return reject(error); }
    const bin = getBinaryPath('workspace-server');
    if (!fs.existsSync(bin)) {
      return reject(new Error(`Workspace server binary not found at ${bin}. Place workspace-server in desktop/resources/ for development.`));
    }
    const docsDir = process.env.RUNLOOP_DOCS_DIR || path.join(userDataPath, 'workspace-docs');
    const dataDir = path.join(userDataPath, 'data');
    const logsDir = path.join(userDataPath, 'logs');

    if (!fs.existsSync(dataDir)) {
      fs.mkdirSync(dataDir, { recursive: true });
    }
    if (!fs.existsSync(logsDir)) {
      fs.mkdirSync(logsDir, { recursive: true });
    }

    const logFile = path.join(logsDir, 'workspace.log');
    const logStream = createBoundedLogWriter(logFile);

    // Load Settings
    const settings = loadSettings();
    const landlockRunner = getLandlockRunnerPath();
    const env = { 
      ...process.env, 
      DOCS_DIR: docsDir,
      RUNLOOP_USER_DATA_DIR: userDataPath,
      AGENTWORKS_STATE_ROOT: process.env.AGENTWORKS_STATE_ROOT || path.join(userDataPath, 'state'),
      AGENTWORKS_DEPLOYMENT_MODE: 'local',
      DATA_DIR: dataDir,
      ...(landlockRunner ? { AGENTWORKS_LANDLOCK_RUNNER: landlockRunner } : {}),
      // workspace-server executes /api/execute shell commands. Mark it native so
      // the safe shell env preserves the imported login-shell PATH/HOME instead
      // of using the Docker-style minimal PATH.
      NATIVE_WORKSPACE: 'true',
      WORKSPACE_API_TOKEN: workspaceApiToken
    };

    // Prefer fixed port 45679 so frontend localStorage stays stable across launches;
    // takenPorts excludes agent and Vault so parallel startup never clashes.
    const preferredPort = ports?.workspace || WORKSPACE_PORT;
    const takenPorts = [ports?.agent, ports?.vault].filter(Boolean);
    let started = null;
    spawnServer({
      name: 'workspace', bin, args: ['server', '--port', spawnServer.PORT_PLACEHOLDER, '--docs-dir', docsDir],
      preferredPort, takenPorts, env: withoutDesktopBootstrap(env), log: logStream, echoToConsole: true,
      onExit: (code, signal) => handleLocalServerExit('workspace', started, code, signal),
    }).then(({ child, port }) => {
      started = child;
      workspaceProcess = child;
      dynamicWorkspacePort = port;
      console.log(`[main] Workspace server started on dynamic port: ${dynamicWorkspacePort}`);
      resolve();
    }).catch(reject);
  });
}

// Reserve distinct agent, workspace, and Vault ports up front before spawning
// Workspace and Vault in parallel so a busy default port cannot cause a clash.
async function planLocalPorts() {
  const settings = loadSettings();
  const ports = await localPorts(settings.localPorts);
  if (settings.localPorts?.agent !== ports.agent || settings.localPorts?.vault !== ports.vault) {
    saveSettings({ ...settings, localPorts: { agent: ports.agent, vault: ports.vault } });
  }
  if (ports.moved) {
    diagLog(`[main] local ports moved: agent ${ports.agent}, vault ${ports.vault}`);
    if (Notification.isSupported()) {
      const hostLabel = process.platform === 'darwin' ? 'this Mac' : process.platform === 'win32' ? 'this PC' : 'this computer';
      new Notification({ title: 'AgentWorks', body: `The usual address on ${hostLabel} was busy, so AgentWorks moved. If an app you connected in Vault stops working, connect it again there.` }).show();
    }
  }
  plannedAgentPort = ports.agent;
  return ports;
}

async function startLocalServers(userDataPath) {
  const ports = await planLocalPorts();
  await Promise.all([
    spawnWorkspace(userDataPath, ports),
    spawnVault(userDataPath, ports),
  ]);
  await spawnAgent(userDataPath, ports);
}

// Every local desktop installation runs its own Vault on loopback (127.0.0.1).
// The agent and Vault keep the ports they used last time; when one is busy a
// free one is saved instead and the person is told that an app signed in through
// Vault may need signing in again.
async function spawnVault(userDataPath, ports) {
  const bin = getBinaryPath('agentworks-vault');
  if (!fs.existsSync(bin)) {
    diagLog(`[VAULT] event=start_refused reason=binary_missing platform=${process.platform}`);
    throw new Error(`Vault binary not found at ${bin}. Run desktop/dev-setup.sh to build it.`);
  }
  const resolvedPorts = ports || await planLocalPorts();
  const state = vaultState(process.env.AGENTWORKS_STATE_ROOT || path.join(userDataPath, 'state'));
  const docsDir = process.env.RUNLOOP_DOCS_DIR || path.join(userDataPath, 'workspace-docs');
  const vaultLog = createBoundedLogWriter(path.join(userDataPath, 'logs', 'vault.log'));
  let started = null;
  const result = await startVaultWithRetry({
    bin,
    port: resolvedPorts.vault,
    takenPorts: [resolvedPorts.agent, resolvedPorts.workspace].filter(Boolean),
    buildEnv: (vaultPort) => vaultEnv({
      inherited: process.env, port: vaultPort, agentPort: resolvedPorts.agent, stateDir: state.dir, tokenFile: state.tokenFile,
      docsDir,
    }),
    log: vaultLog,
    onExit: (code, signal) => handleLocalServerExit('vault', started, code, signal),
    onPortRetry: ({ from, to, attempt }) => {
      diagLog(`[VAULT] event=port_retry from=${from} to=${to} attempt=${attempt} reason=address_already_in_use`);
    },
  });
  started = result.child;
  if (appQuitting) {
    try { started.kill('SIGTERM'); } catch (_) {}
    return;
  }
  resolvedPorts.vault = result.port;
  if (result.retried) {
    const settings = loadSettings();
    saveSettings({ ...settings, localPorts: { ...(settings.localPorts || {}), agent: resolvedPorts.agent, vault: result.port } });
  }
  vaultProcess = started;
  dynamicVaultPort = result.port;
  vaultTokenFile = state.tokenFile;
  console.log(`[main] Vault ready on port: ${dynamicVaultPort}`);
}

async function spawnDevelopmentAgent() {
  migrateTeamPathIdentities({ stateDir: process.env.AGENTWORKS_STATE_ROOT || path.join(app.getPath('userData'), 'state'), docsDir: process.env.RUNLOOP_DOCS_DIR || path.join(app.getPath('userData'), 'workspace-docs') });
  const { startDevelopmentAgent } = require('./lib/devAgent');
  developmentAuthSecret ??= fs.readFileSync(0, 'utf8').trim();
  const result = await startDevelopmentAgent({
    env: process.env, appOrigin: currentDesktopAppOrigin(), secret: desktopConnectionSecret, notifySecret,
    authSecret: developmentAuthSecret,
    log: createBoundedLogWriter(path.resolve(process.env.AGENTWORKS_DEV_AGENT_CWD, process.env.AGENTWORKS_DEV_AGENT_LOG)),
  });
  agentProcess = result.child;
  dynamicAgentPort = result.port;
  desktopAgentReady = true;
}

function spawnAgent(userDataPath, ports) {
  return new Promise((resolve, reject) => {
    const selected = process.platform === 'darwin' && (app.isPackaged || fs.existsSync(path.join(getResourcesDir(), 'voice', 'minimum-macos.json')))
      ? require('./lib/voiceRuntime').selectPackagedAgent(getResourcesDir(), process.getSystemVersion())
      : { binary: getBinaryPath('agent-server'), voiceHelperBinary: '', voiceUnavailableReason: '' };
    const bin = selected.binary;
    if (!fs.existsSync(bin)) {
      return reject(new Error(`Agent server binary not found at ${bin}. Place agent-server in desktop/resources/ for development.`));
    }
    const resourcesDir = getResourcesDir();
    // On packaged Linux (AppImage FUSE mount or /opt .deb install), resourcesDir is read-only.
    // Run with cwd=userDataPath and point STATIC_DIR at resourcesDir/static so relative logs/ writes succeed.
    const cwd = app.isPackaged ? (process.platform === 'linux' ? userDataPath : resourcesDir) : path.join(__dirname, '..', 'agent_go');
    
    // Ensure logs directory exists
    const logsDir = path.join(userDataPath, 'logs');
    if (!fs.existsSync(logsDir)) {
      fs.mkdirSync(logsDir, { recursive: true });
    }

    const logFile = path.join(logsDir, 'agent.log');
    const logStream = createBoundedLogWriter(logFile);

    // Load settings + resolve docsDir up-front so the MCP rewrite below
    // (and the env block further down) can both use them.
    const settings = loadSettings();
    const docsDir = process.env.RUNLOOP_DOCS_DIR || path.join(userDataPath, 'workspace-docs');

    // MCP Config handling
    const configDir = path.join(userDataPath, 'configs');
    if (!fs.existsSync(configDir)) {
      fs.mkdirSync(configDir, { recursive: true });
    }
    const mcpConfigPath = path.join(configDir, 'mcp_servers.json');

    // Copy default config if it doesn't exist in userData
    if (!fs.existsSync(mcpConfigPath)) {
      const defaultConfigPath = path.join(app.isPackaged ? resourcesDir : cwd, 'configs', 'mcp_servers_clean.json');
      if (fs.existsSync(defaultConfigPath)) {
        try {
          fs.copyFileSync(defaultConfigPath, mcpConfigPath);
          console.log(`[agent] Copied default config to ${mcpConfigPath}`);
        } catch (err) {
          console.error(`[agent] Failed to copy default config: ${err}`);
        }
      } else {
        console.warn(`[agent] Default MCP config not found at ${defaultConfigPath}`);
      }
    }

    // Rewrite relative `../workspace-docs` paths to the absolute resolved
    // docsDir, plus ensure the Downloads subdir exists. The default MCP
    // config (and many older user configs) hardcode `../workspace-docs/...`
    // which only resolves when the agent's cwd is `<repo>/agent_go/`. In the
    // packaged app the cwd is the .app's Resources dir, so the relative path
    // points at a non-existent location and stdio MCPs fail with "chdir ...:
    // no such file or directory". Patches both `working_dir` strings and any
    // arg values. Idempotent.
    try {
      fs.mkdirSync(path.join(docsDir, 'Downloads'), { recursive: true });
    } catch (e) {
      console.warn('[agent] Could not ensure Downloads dir:', e.message);
    }
    try {
      let raw = fs.readFileSync(mcpConfigPath, 'utf8');
      const original = raw;

      // (a) Migrate legacy relative `../workspace-docs` to absolute current docsDir.
      raw = raw.replaceAll('../workspace-docs', docsDir);

      // (b) Migrate any previously-recorded absolute docsDir to the new one.
      // This is what makes the rewrite dynamic when the user changes their
      // workspace folder via Settings → Workspace Folder → Change…
      if (settings.previousDocsDir && settings.previousDocsDir !== docsDir) {
        raw = raw.replaceAll(settings.previousDocsDir, docsDir);
      }

      if (raw !== original) {
        fs.writeFileSync(mcpConfigPath, raw);
        console.log(`[agent] Rewrote workspace-docs paths in mcp_servers.json → ${docsDir}`);
      }
    } catch (e) {
      console.warn('[agent] Could not rewrite mcp_servers.json:', e.message);
    }

    // Remember which docsDir we just substituted so the next spawn (after a
    // potential folder change) can migrate from it.
    if (settings.previousDocsDir !== docsDir) {
      saveSettings({ ...settings, previousDocsDir: docsDir });
    }

    // Port resolved by spawnServer — prefer fixed 45678 so frontend localStorage persists.
    const args = [
      'server',
      '--port', spawnServer.PORT_PLACEHOLDER,
      '--log-file', logFile,
      '--log-level', 'debug',
      '--mcp-config', mcpConfigPath
    ];

    // settings and docsDir are loaded earlier (before the MCP rewrite block).
    // WORKSPACE_DOCS_PATH below tells the agent the real filesystem path so
    // LLM-generated shell commands (jq, cat, etc.) use the correct absolute
    // paths. The same docsDir is also passed to workspace-server via --docs-dir
    // in spawnWorkspace().
    const landlockRunner = getLandlockRunnerPath();
    const { env: cleanedParentEnv, dropped: droppedParentClaudeEnv } = stripParentClaudeEnv(process.env);
    if (droppedParentClaudeEnv.length > 0 && !parentClaudeEnvDropLogged) {
      parentClaudeEnvDropLogged = true;
      console.log(`[CHILD_ENV] event=parent_claude_env_dropped names=${droppedParentClaudeEnv.join(',')}`);
    }
    const env = {
      // The agent reaches this computer's own Vault, started just before it.
      ...localProductEnv(cleanedParentEnv, dynamicVaultPort ? { url: `http://127.0.0.1:${dynamicVaultPort}`, tokenFile: vaultTokenFile } : {}),
      // Keep workflow coding-CLI projections stable across app/server restarts
      // and separate from workspace documents. The Go server also has a safe
      // per-user fallback for direct launches, but Desktop owns a more precise
      // application data root and should pass it explicitly.
      RUNLOOP_USER_DATA_DIR: userDataPath,
      AGENTWORKS_STATE_ROOT: process.env.AGENTWORKS_STATE_ROOT || path.join(userDataPath, 'state'),
      ...(app.isPackaged ? { STATIC_DIR: path.join(resourcesDir, 'static') } : {}),
      ...(landlockRunner ? { AGENTWORKS_LANDLOCK_RUNNER: landlockRunner } : {}),
      WORKSPACE_API_URL: `http://127.0.0.1:${dynamicWorkspacePort}`,
      // The Mac app's version, for the Team page: which version each teammate's Mac runs.
      AGENTWORKS_APP_VERSION: app.getVersion(),
      AGENTWORKS_VOICE_UNAVAILABLE_REASON: selected.voiceUnavailableReason,
      ...(selected.voiceHelperBinary && fs.existsSync(selected.voiceHelperBinary)
        ? { AGENTWORKS_VOICE_HELPER_BIN: selected.voiceHelperBinary }
        : {}),
      WORKSPACE_DOCS_PATH: docsDir,
      DOCS_DIR: docsDir,
      LOG_FILE: logFile,
      // Both servers run as native binaries on the host (no Docker). Without
      // this, the agent assumes the workspace is in Docker and emits
      // host.docker.internal URLs in MCP_API_URL — which the LLM-generated
      // shell commands then fail to reach (host.docker.internal isn't
      // resolvable on macOS without Docker Desktop running).
      NATIVE_WORKSPACE: 'true',
      WORKSPACE_API_TOKEN: workspaceApiToken
    };
    try {
      migrateAccountAvailability({ workspaceDir: docsDir, stateDir: env.AGENTWORKS_STATE_ROOT, env });
    } catch {
      return reject(new Error('Could not migrate saved AI-account access. No account credentials were changed.'));
    }
    // Debug: persist the final system prompt + user message + tool calls for
    // every LLM call to <cwd>/logs/agent_prompts/{session_id}/. Off by default
    // because output is verbose; useful when debugging why the LLM produced
    // a particular shell command or chose a tool. Do not inherit this from the
    // user's shell in production; the explicit app setting is authoritative.
    if (settings.logAgentPrompts === true) {
      env.LOG_AGENT_PROMPTS = 'true';
    } else {
      delete env.LOG_AGENT_PROMPTS;
    }

    const takenPorts = [dynamicWorkspacePort, dynamicVaultPort].filter(Boolean);
    let started = null;
    spawnServer({
      name: 'agent', bin, args, preferredPort: ports?.agent || plannedAgentPort || AGENT_PORT, takenPorts, cwd,
      // The packaged Mac app keeps the CLI's default login on its own account (#6242); source runs never touch it.
      bootstrap: port => ({ secret: desktopConnectionSecret, host: `127.0.0.1:${port}`, auth_secret: env.AUTH_SECRET, notify_secret: notifySecret, manage_cli_login: app.isPackaged && process.platform === 'darwin' }),
      env: (port) => ({
        ...withoutDesktopBootstrap(env),
        // OAuth tools run without an incoming browser request, so they need a
        // callback origin in the process environment. Use the port selected by
        // the desktop launcher; an explicit deployment value still wins.
        PUBLIC_URL: env.PUBLIC_URL || `http://127.0.0.1:${port}`,
        MCP_AGENT_SERVER_URL: env.MCP_AGENT_SERVER_URL || `http://127.0.0.1:${port}`,
      }),
      log: logStream, echoToConsole: true,
      onExit: (code, signal) => handleLocalServerExit('agent', started, code, signal),
    }).then(({ child, port }) => {
      started = child;
      agentProcess = child;
      dynamicAgentPort = port;
      const startupMsg = `[agent] Spawned agent-server with log-file=${logFile}, port=${port}\n`;
      console.log(startupMsg.trim());
      logStream.write(startupMsg);
      resolve();
    }).catch(reject);
  });
}

// Readiness polling is shared with the other desktop shells (lib/health.js).
function waitForHealth(agentUrl, workspaceUrl) {
  return waitForServersHealth({
    checks: [
      { name: 'agent (port ' + dynamicAgentPort + ')', url: agentUrl },
      { name: 'workspace (port ' + dynamicWorkspacePort + ')', url: workspaceUrl },
      ...(dynamicVaultPort ? [{ name: 'Vault (port ' + dynamicVaultPort + ')', url: `http://127.0.0.1:${dynamicVaultPort}/healthz` }] : []),
    ],
    timeoutMs: HEALTH_TIMEOUT_MS,
    pollMs: HEALTH_POLL_MS,
    initialDelayMs: HEALTH_INITIAL_DELAY_MS,
    hint: 'Ensure agent-server and workspace-server are in desktop/resources/.',
  });
}

// Update flow for unsigned desktop builds (macOS, Windows, Linux).
//
// We don't use electron-updater / Squirrel — those assume signed builds.
// Instead: poll GitHub Releases on startup; pick the newest release that has
// this OS/arch's asset + .sha256; download in the background, verify SHA-256,
// then spawn a detached argv-only installer helper and quit so the helper
// replaces the app and relaunches it.
function fetchTextWithRedirects(url, redirectsLeft = 6) {
  return new Promise((resolve, reject) => {
    let parsed;
    try { parsed = new URL(url); } catch (err) { reject(err); return; }
    if (parsed.protocol !== 'https:') {
      reject(new Error(`Refusing non-HTTPS update URL: ${parsed.protocol}`));
      return;
    }
    const req = https.get(parsed.toString(), { headers: { 'User-Agent': 'AgentWorks' } }, (res) => {
      if (res.statusCode >= 300 && res.statusCode < 400 && res.headers.location) {
        res.resume();
        if (redirectsLeft <= 0) {
          reject(new Error('Too many redirects'));
          return;
        }
        const redirectUrl = new URL(res.headers.location, parsed).toString();
        fetchTextWithRedirects(redirectUrl, redirectsLeft - 1).then(resolve, reject);
        return;
      }

      let data = '';
      res.on('data', (chunk) => data += chunk);
      res.on('end', () => {
        if (res.statusCode !== 200) {
          reject(new Error(`GitHub returned HTTP ${res.statusCode}`));
          return;
        }
        resolve(data);
      });
    });
    req.on('error', reject);
  });
}

async function fetchJsonWithRedirects(url, redirectsLeft = 6) {
  const data = await fetchTextWithRedirects(url, redirectsLeft);
  try {
    return JSON.parse(data);
  } catch (err) {
    throw new Error(`Could not parse GitHub response: ${err.message}`);
  }
}

function checkForUpdates(manual = false) {
  const { isUpdaterSupported, pickDesktopUpdate } = require('./lib/updateInstaller');
  if (!isUpdaterSupported(process.platform, process.arch)) {
    console.log(`[UPDATE] event=skipped reason=unsupported_platform platform=${process.platform} arch=${process.arch}`);
    if (manual) {
      dialog.showMessageBox({
        type: 'info',
        title: 'Updates',
        message: `In-app updates are not available for ${process.platform}/${process.arch}. Download the latest build from GitHub Releases.`,
        buttons: ['OK'],
      });
    }
    return;
  }
  if (!app.isPackaged) {
    console.log('[update] Skipping check — not packaged');
    if (manual) {
      dialog.showMessageBox({
        type: 'info',
        title: 'Updates',
        message: 'Update checks are disabled in development mode.',
        buttons: ['OK'],
      });
    }
    return;
  }

  // Only vX.Y.Z releases, plus nightly-* pre-releases when the person ticked
  // "Get Nightly Builds". Filter to releases that actually contain this OS's
  // installer + .sha256 so omitted platforms never 404.
  const nightly = loadSettings().nightlyUpdates === true;
  const target = { platform: process.platform, arch: process.arch, env: process.env };
  fetchJsonWithRedirects('https://api.github.com/repos/manishiitg/agentworks/releases?per_page=50')
    .then(async (releases) => {
      const currentVersion = app.getVersion();
      const picked = pickDesktopUpdate(releases, currentVersion, nightly, target);
      const release = picked && picked.release;
      const latestVersion = picked && picked.version;
      if (picked) {
        updateState.behind = picked.behind || 1;
        markUpdateWaiting(currentVersion);
      }
      if (!picked) {
        console.log(`[UPDATE] event=up_to_date platform=${process.platform} arch=${process.arch} current=${currentVersion} nightly=${nightly} manual=${manual}`);
        if (updateState.status === 'available' || updateState.status === 'error') {
          updateState = { ...updateState, status: 'idle', version: null, releaseUrl: null, notes: '', sha256: null, message: null };
          sendUpdateProgress(getUpdateStatusPayload());
          if (tray) { try { tray.setToolTip('AgentWorks'); } catch (_) {} }
        }
        if (manual) {
          dialog.showMessageBox({
            type: 'info',
            title: "You're up to date",
            message: `AgentWorks ${currentVersion} is the latest ${nightly ? 'build' : 'version'}.`,
            buttons: ['OK'],
          });
        }
        return;
      }
      if (updateState.downloading || (updateState.dmgPath && updateState.version === latestVersion)) {
        // A download for this version is already in flight or finished — don't
        // start a second one. Keep background checks quiet; re-surface dialog only on manual check.
        sendUpdateProgress(getUpdateStatusPayload());
        if (manual) {
          if (updateState.dmgPath) promptInstallReady(latestVersion);
          else {
            dialog.showMessageBox({ type: 'info', title: 'Downloading update', message: `AgentWorks ${latestVersion} is downloading…`, buttons: ['OK'] });
          }
        }
        return;
      }
      const notes = formatReleaseNotes(release.body);
      const releaseUrl = release.html_url || null;
      updateState = {
        ...updateState,
        status: 'available',
        version: latestVersion,
        releaseUrl,
        notes,
        percent: 0,
        transferred: 0,
        total: 0,
        message: null,
      };
      console.log(`[UPDATE] event=available platform=${process.platform} arch=${process.arch} current=${currentVersion} version=${latestVersion} asset=${picked.assetName} nightly=${nightly} manual=${manual}`);
      sendUpdateProgress(getUpdateStatusPayload());
      if (tray) { try { tray.setToolTip(`AgentWorks — v${latestVersion} available`); } catch (_) {} }
      // Background checks download the newest version quietly (progress only in
      // the sidebar pill); the person is asked before restarting once it is ready.
      // Only manual checks pop the native dialog.
      if (!manual) {
        console.log(`[UPDATE] event=auto_download platform=${process.platform} arch=${process.arch} current=${currentVersion} version=${latestVersion} nightly=${nightly}`);
        downloadAndPrepareUpdate(latestVersion, { showDialogs: false, auto: true });
        return;
      }
      const choice = await dialog.showMessageBox({
        type: 'info',
        title: 'Update Available',
        message: latestVersion.includes('-nightly.')
          ? `Nightly build ${latestVersion} is available.`
          : `AgentWorks ${latestVersion} is available.`,
        detail:
          `You're on ${currentVersion}.\n\n` +
          (notes ? `What's new in ${latestVersion}:\n${notes}\n\n` : '') +
          `AgentWorks will download the new version (~150 MB) in the background — you can keep working. When it's ready you'll be asked to restart to install (a few seconds).`,
        buttons: ['Download', 'Full Notes…', 'Later'],
        defaultId: 0,
        cancelId: 2,
      });
      if (choice.response === 0) {
        downloadAndPrepareUpdate(latestVersion, { showDialogs: true });
      } else if (choice.response === 1) {
        if (releaseUrl) shell.openExternal(releaseUrl);
      }
    })
    .catch((err) => {
      console.warn('[update] check failed:', err?.message || err);
      if (manual) {
        dialog.showErrorBox('Update check failed', String(err?.message || err));
      }
    });
}


// The update dialog shows only the release body's "## What's new" section,
// which scripts/desktop-release.sh writes as at most five short bullets plus an
// "and N more" line. Install text and the full commit list stay on the release
// page ("Full Notes…"). A body without that section shows no notes.
function formatReleaseNotes(body, maxLen = 400) {
  const match = /^##\s+What's new\s*$([\s\S]*?)(?=^##\s|(?![\s\S]))/m.exec(body || '');
  if (!match) return '';
  let text = match[1]
    .split('\n')
    .map((line) => line.trim())
    .filter((line) => /^[-*]\s+/.test(line))
    .map((line) => '• ' + line.replace(/^[-*]\s+/, '').replace(/\*\*(.*?)\*\*/g, '$1').replace(/`([^`]+)`/g, '$1'))
    .join('\n');
  if (text.length > maxLen) {
    text = text.slice(0, maxLen).replace(/\s+\S*$/, '') + '…';
  }
  return text;
}

// Update state for the background-download flow. The DMG is fetched while the
// app stays usable (progress to the dock + all renderer windows); install is a fast
// mount+copy+relaunch using the pre-downloaded file, triggered on user consent.
let updateState = {
  status: 'idle',
  downloading: false,
  version: null,
  releaseUrl: null,
  notes: '',
  dmgPath: null,
  sha256: null,
  percent: 0,
  transferred: 0,
  total: 0,
  message: null,
  auto: false,
  behind: 0,
};

// The growing update nudge (#8071): when this version first had an update
// waiting, and until when the person asked to be reminded tomorrow. Only an
// installed app gets here; an app run from source never checks for updates.
function markUpdateWaiting(currentVersion) {
  const { waitingSince } = require('./lib/updateNudge');
  const settings = loadSettings();
  const next = waitingSince(settings.updateWaiting, currentVersion, Date.now());
  if (next !== settings.updateWaiting) saveSettings({ ...settings, updateWaiting: next, updateSnoozeUntil: 0 });
}

let lastNudgeStage = '';
function updateNudgePayload() {
  const { nudgeStage } = require('./lib/updateNudge');
  const settings = loadSettings();
  const snoozedUntil = Number(settings.updateSnoozeUntil) || 0;
  const { stage, waitingDays } = nudgeStage({ behind: updateState.behind, since: settings.updateWaiting?.since, snoozedUntil, now: Date.now() });
  if (stage !== lastNudgeStage) {
    lastNudgeStage = stage;
    console.log(`[UPDATE] event=nudge_stage stage=${stage} version=${updateState.version} current=${app.getVersion()} behind=${updateState.behind} waiting_days=${waitingDays}`);
  }
  return { stage, behind: updateState.behind, waitingDays, snoozedUntil: snoozedUntil || undefined };
}

function getUpdateStatusPayload() {
  if (!updateState.status || updateState.status === 'idle') {
    return { status: 'idle', packaged: app.isPackaged };
  }
  return {
    packaged: app.isPackaged,
    ...(updateState.status === 'ready' ? updateNudgePayload() : {}),
    status: updateState.status,
    version: updateState.version || undefined,
    releaseUrl: updateState.releaseUrl || undefined,
    notes: updateState.notes || undefined,
    percent: updateState.status === 'downloading' ? updateState.percent : updateState.status === 'ready' ? 1 : undefined,
    transferred: updateState.status === 'downloading' ? updateState.transferred : undefined,
    total: updateState.status === 'downloading' ? updateState.total : undefined,
    message: updateState.status === 'error' ? (updateState.message || undefined) : undefined,
    auto: updateState.auto || undefined,
  };
}

function updateCacheDir() {
  return path.join(app.getPath('userData'), 'updates');
}

// Remove any previously-cached update artifacts so a stale/partial dmg can't be
// reused and the cache doesn't accumulate ~150 MB files across versions.
function cleanUpdateCache() {
  try {
    const dir = updateCacheDir();
    if (!fs.existsSync(dir)) return;
    for (const f of fs.readdirSync(dir)) {
      try { fs.unlinkSync(path.join(dir, f)); } catch (_) {}
    }
  } catch (_) {}
}

function sendUpdateProgress(payload) {
  try {
    for (const win of BrowserWindow.getAllWindows()) {
      if (win && !win.isDestroyed()) {
        win.webContents.send('update-progress', payload);
      }
    }
  } catch (_) {}
}

// Download url → destPath, following GitHub's HTTPS redirects to the asset CDN,
// and reporting (transferred, total) bytes as the body streams in.
function downloadFileWithProgress(url, destPath, onProgress, redirectsLeft = 6) {
  return new Promise((resolve, reject) => {
    let parsed;
    try { parsed = new URL(url); } catch (err) { reject(err); return; }
    if (parsed.protocol !== 'https:') {
      reject(new Error(`Refusing non-HTTPS update URL: ${parsed.protocol}`));
      return;
    }
    const req = https.get(parsed.toString(), { headers: { 'User-Agent': 'AgentWorks' } }, (res) => {
      if (res.statusCode >= 300 && res.statusCode < 400 && res.headers.location) {
        res.resume();
        if (redirectsLeft <= 0) { reject(new Error('Too many redirects')); return; }
        const nextUrl = new URL(res.headers.location, parsed).toString();
        downloadFileWithProgress(nextUrl, destPath, onProgress, redirectsLeft - 1).then(resolve, reject);
        return;
      }
      if (res.statusCode !== 200) {
        res.resume();
        reject(new Error(`HTTP ${res.statusCode}`));
        return;
      }
      const total = parseInt(res.headers['content-length'] || '0', 10);
      let transferred = 0;
      const file = fs.createWriteStream(destPath);
      res.on('data', (chunk) => {
        transferred += chunk.length;
        if (onProgress) onProgress(transferred, total);
      });
      res.on('error', (err) => { file.destroy(); try { fs.unlinkSync(destPath); } catch (_) {} reject(err); });
      file.on('error', (err) => { try { fs.unlinkSync(destPath); } catch (_) {} reject(err); });
      file.on('finish', () => file.close((err) => err ? reject(err) : resolve()));
      res.pipe(file);
    });
    req.on('error', reject);
  });
}

// Background download of the update installer/package with progress and
// SHA-256 verification, then prompt to install.
// targetVersion is the bare version (no leading "v").
async function downloadAndPrepareUpdate(targetVersion, options = {}) {
  if (updateState.downloading) return;
  const showDialogs = options.showDialogs === true;
  const versionNoV = String(targetVersion).replace(/^v/, '');
  const sameRelease = updateState.version === versionNoV;
  updateState = {
    ...updateState,
    status: 'downloading',
    downloading: true,
    auto: options.auto === true,
    version: versionNoV,
    releaseUrl: sameRelease ? updateState.releaseUrl : null,
    notes: sameRelease ? updateState.notes : '',
    dmgPath: null,
    sha256: null,
    percent: 0,
    transferred: 0,
    total: 0,
    message: null,
  };

  const { desktopUpdateAsset, releaseTag, verifyFileSha256 } = require('./lib/updateInstaller');
  const assetName = desktopUpdateAsset(versionNoV, process.arch, process.platform, process.env);
  const tag = releaseTag(versionNoV);
  const baseUrl = `https://github.com/manishiitg/agentworks/releases/download/${tag}`;
  const url = `${baseUrl}/${assetName}`;
  const checksumUrl = `${baseUrl}/${assetName}.sha256`;
  const dir = updateCacheDir();
  try { fs.mkdirSync(dir, { recursive: true }); } catch (_) {}
  cleanUpdateCache();
  const destPath = path.join(dir, assetName);

  console.log(`[UPDATE] event=download_started platform=${process.platform} version=${versionNoV} asset=${assetName} show_dialogs=${showDialogs} auto=${updateState.auto} dest=${destPath}`);
  sendUpdateProgress(getUpdateStatusPayload());
  if (tray) { try { tray.setToolTip(`AgentWorks — downloading v${versionNoV}…`); } catch (_) {} }

  let lastEmit = 0;
  let verifiedSha256 = null;
  try {
    const [sha256Text] = await Promise.all([
      fetchTextWithRedirects(checksumUrl),
      downloadFileWithProgress(url, destPath, (transferred, total) => {
        const percent = total > 0 ? transferred / total : 0;
        updateState.percent = percent;
        updateState.transferred = transferred;
        updateState.total = total;
        try { if (mainWindow && !mainWindow.isDestroyed()) mainWindow.setProgressBar(percent > 0 ? percent : -1); } catch (_) {}
        const now = Date.now();
        if (now - lastEmit > 200 || (total > 0 && transferred >= total)) {
          lastEmit = now;
          sendUpdateProgress(getUpdateStatusPayload());
        }
      }),
    ]);
    verifiedSha256 = await verifyFileSha256(destPath, sha256Text);
    console.log(`[UPDATE] event=checksum_ok platform=${process.platform} version=${versionNoV} asset=${assetName}`);
  } catch (err) {
    try { if (fs.existsSync(destPath)) fs.unlinkSync(destPath); } catch (_) {}
    const errMsg = String(err?.message || err);
    updateState.status = 'error';
    updateState.downloading = false;
    updateState.sha256 = null;
    updateState.message = errMsg;
    try { if (mainWindow && !mainWindow.isDestroyed()) mainWindow.setProgressBar(-1); } catch (_) {}
    if (tray) { try { tray.setToolTip('AgentWorks'); } catch (_) {} }
    console.error(`[UPDATE] event=download_error platform=${process.platform} version=${versionNoV} asset=${assetName} reason=${errMsg}`);
    sendUpdateProgress(getUpdateStatusPayload());
    if (showDialogs) {
      dialog.showErrorBox('Update download failed', `Could not download AgentWorks ${versionNoV}.\n\n${errMsg}`);
    }
    return;
  }

  updateState.status = 'ready';
  updateState.downloading = false;
  updateState.dmgPath = destPath;
  updateState.sha256 = verifiedSha256;
  updateState.percent = 1;
  updateState.message = null;
  try { if (mainWindow && !mainWindow.isDestroyed()) mainWindow.setProgressBar(-1); } catch (_) {}
  if (tray) { try { tray.setToolTip(`AgentWorks — v${versionNoV} ready to install`); } catch (_) {} }
  console.log(`[UPDATE] event=ready platform=${process.platform} version=${versionNoV} asset=${assetName}`);
  sendUpdateProgress(getUpdateStatusPayload());

  if (showDialogs) {
    promptInstallReady(versionNoV);
  }
}

// Non-blocking "Restart & Install / Later" prompt once the update is verified.
async function promptInstallReady(versionNoV) {
  if (!updateState.dmgPath || !fs.existsSync(updateState.dmgPath)) return;
  const choice = await dialog.showMessageBox({
    type: 'info',
    title: 'Update Ready',
    message: `AgentWorks ${versionNoV} is downloaded and ready to install.`,
    detail: 'Installing takes a few seconds and relaunches the app. Any in-progress chats or workflow runs will be interrupted.',
    buttons: ['Restart & Install', 'Later'],
    defaultId: 0,
    cancelId: 1,
  });
  if (choice.response === 0) void installDownloadedUpdate();
}

// Install the already-downloaded and SHA-256-verified update package using a
// detached argv-only helper, then quit so the helper can replace & relaunch.
async function installDownloadedUpdate() {
  if (!updateState.dmgPath || !fs.existsSync(updateState.dmgPath)) {
    dialog.showErrorBox('Update error', 'The downloaded update was not found. Please check for updates again.');
    return;
  }
  const { prepareDesktopUpdate, verifyFileSha256 } = require('./lib/updateInstaller');
  try {
    if (updateState.sha256) {
      await verifyFileSha256(updateState.dmgPath, updateState.sha256);
    }
  } catch (err) {
    console.error(`[UPDATE] event=reverify_failed platform=${process.platform} version=${updateState.version} reason=${err?.message || err}`);
    dialog.showErrorBox('Update verification failed', `The downloaded update failed integrity verification and was not installed.\n\n${err?.message || err}`);
    return;
  }

  const updateLogPath = path.join(app.getPath('userData'), 'update-install.log');
  let install;
  try {
    install = prepareDesktopUpdate(
      process.resourcesPath,
      process.execPath,
      updateState.version,
      updateState.dmgPath,
      { platform: process.platform, env: process.env, pid: process.pid, relaunchArgs: process.argv.slice(1), logPath: updateLogPath },
    );
  } catch (err) {
    dialog.showErrorBox('Update failed to start', String(err?.message || err));
    return;
  }

  if (install.mode === 'manual') {
    console.log(`[UPDATE] event=manual_fallback platform=${process.platform} version=${updateState.version} reason=${install.reason}`);
    const detail = install.reason === 'no_pkexec'
      ? `The verified package was saved to:\n${install.assetPath}\n\nInstall it from a terminal with:\nsudo apt install "${install.assetPath}"`
      : `The current AppImage location is not writable. The verified AppImage was saved to:\n${install.assetPath}`;
    const choice = await dialog.showMessageBox({
      type: 'info',
      title: 'Manual Install Required',
      message: `AgentWorks ${updateState.version} is downloaded and verified.`,
      detail,
      buttons: ['Show in Folder', 'Close'],
      defaultId: 0,
      cancelId: 1,
    });
    if (choice.response === 0) {
      try { shell.showItemInFolder(install.assetPath); } catch (_) {}
    }
    return;
  }

  console.log(`[UPDATE] event=install_started platform=${process.platform} mode=${install.mode} version=${updateState.version}`);
  try {
    const detached = install.detached !== false;
    if (install.usesOwnLog) {
      const child = spawn(install.command, install.args, {
        detached,
        windowsHide: Boolean(install.windowsHide),
        stdio: 'ignore',
      });
      child.unref();
    } else {
      const log = fs.openSync(updateLogPath, 'a', 0o600);
      const child = spawn(install.command, install.args, {
        detached,
        windowsHide: Boolean(install.windowsHide),
        stdio: ['ignore', log, log],
      });
      fs.closeSync(log);
      child.unref();
    }
  } catch (err) {
    dialog.showErrorBox('Update failed to start', String(err?.message || err));
    return;
  }

  try {
    const { Notification } = require('electron');
    if (Notification.isSupported()) {
      new Notification({
        title: 'Installing AgentWorks…',
        body: `Installing v${updateState.version}. The app will reopen automatically in a few seconds.`,
        silent: false,
      }).show();
    }
  } catch (_) {}
  if (tray) { try { tray.setToolTip(`AgentWorks — installing v${updateState.version}…`); } catch (_) {} }

  // Brief delay so the detached helper starts before quit.
  setTimeout(() => app.quit(), 1000);
}

// Renderer-driven update state query, download trigger, manual check, and install trigger.
ipcMain.handle('get-update-state', () => getUpdateStatusPayload());
ipcMain.on('download-update', (_event, requestedVersion) => {
  const target = requestedVersion || updateState.version;
  if (target) {
    downloadAndPrepareUpdate(target, { showDialogs: false });
  } else {
    checkForUpdates(false);
  }
});
ipcMain.on('check-for-updates', () => {
  checkForUpdates(true);
});
ipcMain.on('restart-to-install', () => {
  if (updateState.dmgPath) void installDownloadedUpdate();
});
// Close the card or "Remind me tomorrow": hide the update nudge for a day (#8071).
ipcMain.on('snooze-update', () => {
  const { DAY_MS } = require('./lib/updateNudge');
  const until = Date.now() + DAY_MS;
  saveSettings({ ...loadSettings(), updateSnoozeUntil: until });
  console.log(`[UPDATE] event=snoozed version=${updateState.version} stage=${lastNudgeStage} until=${new Date(until).toISOString()}`);
  sendUpdateProgress(getUpdateStatusPayload());
});

function killChildren() {
  desktopAgentReady = false;
  if (workspaceProcess) {
    try {
      workspaceProcess.kill('SIGTERM');
    } catch (_) {}
    workspaceProcess = null;
  }
  if (agentProcess) {
    try {
      agentProcess.kill('SIGTERM');
    } catch (_) {}
    agentProcess = null;
  }
  if (vaultProcess) {
    try {
      vaultProcess.kill('SIGTERM');
    } catch (_) {}
    vaultProcess = null;
  }
  dynamicVaultPort = 0;
  if (agentPromptLogPruneInterval) {
    clearInterval(agentPromptLogPruneInterval);
    agentPromptLogPruneInterval = null;
  }
}

// A server stopped by killChildren (settings restart, quit) is no longer the
// current one, so only a server that stopped on its own is restarted. Without
// this, a crash left the window blank until the person quit and reopened.
function handleLocalServerExit(name, child, code, signal) {
  const current = { agent: agentProcess, vault: vaultProcess, workspace: workspaceProcess }[name];
  if (!child || appQuitting || current !== child) return;
  if (name === 'agent') agentProcess = null; else if (name === 'vault') vaultProcess = null; else workspaceProcess = null;
  desktopAgentReady = false;
  const now = Date.now();
  localServerRestarts = localServerRestarts.filter(t => now - t < 10 * 60 * 1000);
  diagLog(`[main] ${name}-server stopped unexpectedly (exit ${code}, signal ${signal || 'none'})`);
  if (localServerRestarts.length >= 3) {
    const agentLogPath = path.join(app.getPath('userData'), 'logs', 'agent.log');
    showErrorAndExit(`AgentWorks stopped working ${localServerRestarts.length + 1} times in a few minutes. Quit and open it again; if it keeps happening, send us ${agentLogPath}.`);
    return;
  }
  localServerRestarts.push(now);
  diagLog(`[main] restarting local servers (${localServerRestarts.length} of 3 in 10 minutes)`);
  restartServers();
}

// Notifications this Mac has turned on arrive here, window open or not (lib/notify.js); clicking opens the chat.
function startNotifications() {
  if (stopNotifyStream) return;
  const { startNotifyStream, notifyRoute, sessionToken, developmentNotifyHeaders, keepAwakeBlocker } = require('./lib/notify');
  const { powerSaveBlocker, powerMonitor } = require('electron');
  const keepAwake = keepAwakeBlocker({ powerSaveBlocker, powerMonitor, log: diagLog });
  stopNotifyStream = startNotifyStream({
    keepAwake,
    getOrigin: currentDesktopOrigin,
    getHeaders: origin => splitDevelopment
      ? developmentNotifyHeaders(process.env.AGENTWORKS_DESKTOP_SOCKET, origin, currentDesktopAppOrigin())
      : { 'X-AgentWorks-Notify': notifySecret, Authorization: `Bearer ${sessionToken(developmentAuthSecret || process.env.AUTH_SECRET, process.env.DEFAULT_USER_ID || 'default')}` },
    log: diagLog,
    show: msg => {
      // In-app indicators handle OS banners while the Mac window is visible.
      // Recheck at delivery time: renderer heartbeats can lag hide/minimize.
      const activeWindow = require('./lib/notify').notificationWindowActive(mainWindow, process.platform);
      const event = ['finished', 'failed', 'needs_you', 'team_clash'].includes(msg.event) ? msg.event : 'finished';
      const session = typeof msg.session === 'string' ? msg.session : '';
      // An urgent Task shows even while the window is in front (owner, 6 Dec).
      const urgent = msg.urgent === true;
      const showOsBanner = !(process.platform === 'darwin' && activeWindow && !urgent) && Notification.isSupported() && typeof msg.title === 'string';
      // Always forward to renderer for our distinct Web Audio chime (renderer suppresses only if that exact chat has keyboard focus, and deduplicates with livefeed).
      if (mainWindow && !mainWindow.isDestroyed() && mainWindow.webContents && !mainWindow.webContents.isDestroyed()) {
        mainWindow.webContents.send('notify-sound', { event, session, viaOsNotification: showOsBanner });
      }
      if (process.platform === 'darwin' && activeWindow && !urgent) {
        diagLog('[notify] delivery=skipped reason=app_visible');
        return;
      }
      diagLog(`[notify] delivery=checking notification_window_active=${activeWindow} urgent=${urgent} session=${session}`);
      if (!Notification.isSupported()) { diagLog('[notify] delivery=skipped reason=unsupported'); return; }
      if (typeof msg.title !== 'string') return;
      const notice = new Notification({ title: msg.title, body: typeof msg.body === 'string' ? msg.body : '', silent: !(msg.sound && notifyUseSystemSound) });
      notice.on('click', () => {
        const connection = typeof msg.connection === 'string' && /^[a-f0-9]{32}$/.test(msg.connection) ? msg.connection : 'local';
        openMainWindow();
        const route = notifyRoute(msg.route, connection !== 'local');
        diagLog(`[notify] click connection=${connection} route=${route} session=${session}`);
        desktopConnectionsApi?.open(connection, route).catch(err => diagLog('[notify] could not open the chat:', err.message));
      });
      notice.on('show', () => diagLog(`[notify] delivery=shown event=${event}`));
      notice.on('failed', (_event, error) => diagLog(`[notify] delivery=failed event=${event} reason=${String(error)}`));
      diagLog(`[notify] delivery=requested event=${event}`);
      notice.show();
    },
  });
}

function showErrorAndExit(message) {
  const summary = String(message || '').replace(/\s+/g, ' ').trim().slice(0, 300);
  diagLog(`[MAIN] event=startup_failed reason=${summary}`);
  dialog.showMessageBoxSync({
    type: 'error',
    title: 'AgentWorks',
    message: 'Startup failed',
    detail: message,
  });
  killChildren();
  app.exit(1);
}

function createWindow(initialUrl) {
  const isSplash = initialUrl === STARTUP_SPLASH_URL;
  const targetUrl = isSplash
    ? STARTUP_SPLASH_URL
    : withDesktopVersionCacheBust(initialUrl || `http://127.0.0.1:${dynamicAgentPort}`);
  // One app window: the Dock's activate can open it while the local agent is still starting, so startup reuses it.
  if (mainWindow && !mainWindow.isDestroyed()) {
    if (!isSplash && mainWindow.__awaitingStartupUrl) {
      mainWindow.__awaitingStartupUrl = false;
      console.log('[main] Navigating warm window to:', targetUrl);
      mainWindow.loadURL(targetUrl);
    }
    mainWindow.show();
    mainWindow.focus();
    return;
  }
  console.log('[main] Creating main window for:', isSplash ? 'startup splash' : targetUrl);

  mainWindow = new BrowserWindow({
    width: 1400,
    height: 900,
    backgroundColor: '#1e1e1e', // Dark background to match theme and prevent white flash
    webPreferences: {
      preload: path.join(__dirname, 'preload.js'),
      nodeIntegration: false,
      contextIsolation: true,
    },
  });
  mainWindow.__awaitingStartupUrl = isSplash;
  
  console.log('[main] Initializing window handlers...');

  mainWindow.webContents.on('did-start-loading', () => {
    console.log('[main] Window started loading:', targetUrl);
  });

  mainWindow.webContents.on('did-finish-load', () => {
    console.log('[main] Window finished loading:', mainWindow?.webContents.getURL());
  });

  let loadRetries = 0;
  mainWindow.webContents.on('did-finish-load', () => { loadRetries = 0; });
  mainWindow.webContents.on('did-fail-load', (_event, errorCode, errorDescription, validatedURL, isMainFrame) => {
    // -3 is ERR_ABORTED (benign — e.g. a canceled/replaced subframe load).
    if (errorCode === -3) return;
    diagLog('[main] Window failed to load:', { errorCode, errorDescription, validatedURL });
    // The local server is starting or restarting: try again rather than stay
    // blank (PLAT-856-502). -102 refused, -101 reset, -7 timed out.
    const window = mainWindow;
    if (!isMainFrame || ![-102, -101, -7].includes(errorCode) || loadRetries >= 30) return;
    let local = false;
    try { local = ['127.0.0.1', 'localhost'].includes(new URL(validatedURL).hostname); } catch (_) {}
    if (!local) return;
    loadRetries += 1;
    setTimeout(() => {
      if (window && !window.isDestroyed() && window === mainWindow) window.loadURL(validatedURL);
    }, 2000);
  });

  mainWindow.webContents.on('render-process-gone', (_event, details) => {
    diagLog('[main] Renderer process gone:', details);
    // Auto-recover a crashed renderer so the user isn't stranded on a blank
    // screen having to discover Ctrl+R themselves.
    if (details && details.reason !== 'clean-exit' && mainWindow && !mainWindow.isDestroyed()) {
      diagLog('[main] Auto-reloading renderer after crash');
      try { mainWindow.webContents.reload(); } catch (e) { diagLog('[main] auto-reload failed:', String(e)); }
    }
  });

  mainWindow.webContents.on('unresponsive', () => {
    diagLog('[main] Window became unresponsive');
  });

  mainWindow.webContents.on('responsive', () => {
    diagLog('[main] Window became responsive again');
  });

  mainWindow.webContents.on('preload-error', (_event, preloadPath, error) => {
    diagLog('[main] Preload error:', preloadPath, String((error && error.stack) || error));
  });

  // window.open / target=_blank and plain <a href> navigations to anything
  // non-local open in the system browser; loopback/app navigation proceeds.
  // Shared with the other desktop shells (lib/externalNav.js).
  attachExternalNavigation(mainWindow.webContents, shell);

  const devUrl = process.env.DEV_URL;
  if (devUrl && process.env.ELECTRON_OPEN_DEVTOOLS === '1') {
    // DevTools is expensive on large workflow/event views; keep it opt-in.
    mainWindow.webContents.openDevTools({ mode: 'detach' });
  }

  // Always allow DevTools via Cmd+Shift+I / Ctrl+Shift+I
  mainWindow.webContents.on('before-input-event', (event, input) => {
    if ((input.meta || input.control) && input.shift && input.key === 'I') {
      mainWindow.webContents.toggleDevTools();
    }
  });

  if (!desktopConnectionsInstalled) {
  desktopConnectionsInstalled = true;
  desktopConnectionsApi = require('./lib/connections').installDesktopConnections({
    session: mainWindow.webContents.session, ipcMain, getWindow: () => mainWindow,
    getOrigin: currentDesktopOrigin, getAppOrigin: currentDesktopAppOrigin, secret: desktopConnectionSecret,
    getSecret: splitDevelopment ? () => require('./lib/devConnection').readDevelopmentProof(
      process.env.AGENTWORKS_DESKTOP_SOCKET, currentDesktopOrigin(), currentDesktopAppOrigin()) : undefined,
  });
  }
  // Native visibility is authoritative on Mac, including on another monitor.
  // Websites and other desktop platforms retain the active-window rule.
  const chatWindow = mainWindow;
  let lastNotificationFocus;
  const reportNotificationFocus = () => {
    if (chatWindow.isDestroyed() || chatWindow.webContents.isDestroyed()) return;
    const focused = require('./lib/notify').notificationWindowActive(chatWindow, process.platform);
    chatWindow.webContents.send('notification-window-active-changed', focused);
    if (focused !== lastNotificationFocus) {
      diagLog(`[notify] window_active=${focused} visible=${chatWindow.isVisible()} minimized=${chatWindow.isMinimized()} focused=${chatWindow.isFocused()}`);
      lastNotificationFocus = focused;
    }
  };
  ['focus', 'blur', 'hide', 'minimize', 'restore', 'show'].forEach(event => chatWindow.on(event, reportNotificationFocus));
  chatWindow.webContents.on('did-finish-load', reportNotificationFocus);
  mainWindow.loadURL(targetUrl);

  ['minimize', 'hide', 'restore', 'show', 'focus'].forEach((eventName) => {
    mainWindow.on(eventName, updateDockActivityAnimation);
  });

  if (process.env.RUNLOOP_DOCK_ACTIVITY_PREVIEW === '1') {
    dockActivityRunningCount = 1;
    setTimeout(() => {
      if (!mainWindow || mainWindow.isDestroyed()) return;
      if (process.env.RUNLOOP_DOCK_ACTIVITY_PREVIEW_MINIMIZE === '1') {
        mainWindow.minimize();
      }
      updateDockActivityAnimation();
    }, 1200);
  }
  
  const closingWindow = mainWindow;
  closingWindow.on('closed', () => {
    console.log('[main] Main window closed');
    // Only forget the window that closed: the open one keeps its access to saved servers.
    if (mainWindow === closingWindow) mainWindow = null;
    updateDockActivityAnimation();
  });
}

app.whenReady().then(async () => {
  if (!app.isPackaged && process.env.AGENTWORKS_FRONTEND_PERF_LOG) {
    frontendPerfLogger = installDevFrontendPerfLogger({
      app,
      ipcMain,
      getWindow: () => mainWindow,
    });
  }
  migrateLegacyUserData();
  applyAppIcon();
  createMenu();
  createTray();
  
  // The local launcher keeps Vite/workspace separate, but Electron owns the
  // agent child so connection credentials use the same private pipe as releases.
  const devUrl = process.env.DEV_URL;
  if (devUrl) {
    if (process.env.AGENTWORKS_DEV_AGENT_BINARY) {
      await loginEnvReady;
      try { await spawnDevelopmentAgent(); }
      catch (error) { showErrorAndExit(error.message); return; }
    }
    createWindow(devUrl);
    startNotifications();
    return;
  }
  
  const userDataPath = app.getPath('userData');

  // Resolve workspace-docs dir (prompts user on first launch if needed).
  // Cached in process.env so spawn helpers pick it up consistently.
  let resolvedDocsDir;
  try {
    resolvedDocsDir = await resolveDocsDir();
    process.env.RUNLOOP_DOCS_DIR = resolvedDocsDir;
    console.log(`[main] Workspace docs dir: ${resolvedDocsDir}`);
  } catch (err) {
    showErrorAndExit('Failed to resolve workspace folder: ' + (err.message || err));
    return;
  }

  // Prompt only when an existing provider key file needs a prior AUTH_SECRET.
  // Fresh workspaces get an app-generated secret so first launch stays quiet.
  const settings = loadSettings();
  if (!settings.authSecret && !process.env.AUTH_SECRET) {
    const providerKeysPath = path.join(resolvedDocsDir, 'config', 'provider-api-keys.json');
    const providerKeysState = inspectProviderKeysFileForStartup(providerKeysPath);
    if (providerKeysState.migratableKeys) {
      try {
        migrateProviderKeysToGeneratedSecret(providerKeysPath, providerKeysState.migratableKeys, settings);
      } catch (err) {
        diagLog('[main] Failed to migrate provider keys:', String(err && err.message ? err.message : err));
        process.env.AUTH_SECRET = DEFAULT_AUTH_SECRET;
      }
    } else if (providerKeysState.needsUnlock) {
      const entered = await promptAuthSecret('unlock');
      if (entered) {
        saveSettings({ ...settings, authSecret: entered });
        process.env.AUTH_SECRET = entered;
      }
    } else {
      persistGeneratedAuthSecret(settings);
    }
  } else if (settings.authSecret) {
    process.env.AUTH_SECRET = settings.authSecret;
  }

  // Open the dark window early so Chromium/GPU initializes in parallel with the local servers.
  createWindow(STARTUP_SPLASH_URL);

  // Ensure the async login-shell PATH import finished before launching helper CLIs or servers.
  await loginEnvReady;

  // Packaged installs/updates install/overwrite the bundled CLI on all OSes
  // without blocking app startup; macOS also prepares Claude/Codex hooks.
  // Source development leaves this to ./run_agentworks (scripts/dev-install-cli.sh).
  if (app.isPackaged) {
    try {
      const {
        bundledCLITarget,
        createNativeAutoSetup,
        ensureWindowsUserPathDir,
        installBundledCLI,
        installNativeSetupIPC,
      } = require('./lib/nativeAutoSetup');
      const cliBin = path.join(process.resourcesPath, 'bin', process.platform === 'win32' ? 'agentworks.exe' : 'agentworks');
      if (process.platform === 'darwin') {
        const controller = createNativeAutoSetup({
          stateFile: path.join(userDataPath, 'native-auto-setup.json'),
          bin: cliBin, version: app.getVersion(),
          log: line => diagLog(line),
        });
        installNativeSetupIPC({ ipcMain, controller, getWindow: () => mainWindow, getOrigin: currentDesktopAppOrigin });
        void controller.start().catch(() => diagLog('[NATIVE_CONNECT] event=auto_setup outcome=failed provider=app'));
      } else if (process.platform === 'win32' || process.platform === 'linux') {
        const homeDir = require('os').homedir();
        const { dir: cliDir } = bundledCLITarget(homeDir, { platform: process.platform, env: process.env, bin: cliBin });
        const outcome = installBundledCLI(cliBin, homeDir, { platform: process.platform, env: process.env, log: line => diagLog(line) });
        diagLog(`[NATIVE_CONNECT] event=auto_setup outcome=${outcome} provider=cli`);
        if (outcome === 'installed' || outcome === 'current') {
          const curPath = process.env.PATH || '';
          const sep = path.delimiter;
          const entries = curPath.split(sep).filter(Boolean);
          const already = entries.some(p => process.platform === 'win32' ? p.toLowerCase() === cliDir.toLowerCase() : p === cliDir);
          if (!already) process.env.PATH = cliDir + (curPath ? sep + curPath : '');
          if (process.platform === 'win32') {
            void ensureWindowsUserPathDir(cliDir, { platform: process.platform, env: process.env, log: line => diagLog(line) });
          }
        }
      }
    } catch (err) {
      diagLog(`[NATIVE_CONNECT] event=auto_setup outcome=state_failed provider=app reason=${String(err?.message || err)}`);
    }
  }

  // 2. Spawn servers (Workspace and Vault in parallel, then Agent)
  try {
    unifyAgentLogsDir(userDataPath);
    startAgentPromptLogPruning(userDataPath);
    console.log('[main] Spawning local servers...');
    await startLocalServers(userDataPath);
  } catch (err) {
    showErrorAndExit(err.message || String(err));
    return;
  }

  // 3. Wait for health
  try {
    console.log('[main] Waiting for backend health...');
    const agentHealthUrl = `http://127.0.0.1:${dynamicAgentPort}/api/health`;
    const workspaceHealthUrl = `http://127.0.0.1:${dynamicWorkspacePort}/health`;
    await waitForHealth(agentHealthUrl, workspaceHealthUrl);
    desktopAgentReady = true;
    syncRuntimeSearchDirsFromServer(dynamicAgentPort).catch(() => {});
    await clearFrontendCacheIfVersionChanged();
  } catch (err) {
    showErrorAndExit(err.message || String(err));
    return;
  }

  // 4. Create Window
  createWindow();
  startNotifications();
  checkForUpdates();
  // Re-check every 4 hours so long-running sessions notice new releases
  // without requiring a manual restart.
  setInterval(() => checkForUpdates(), 4 * 60 * 60 * 1000);
});

app.on('window-all-closed', () => {
  console.log('[main] window-all-closed');
  if (process.platform !== 'darwin') {
    app.quit();
  }
});

app.on('activate', () => {
  console.log('[main] activate');
  openMainWindow();
});

app.on('hide', updateDockActivityAnimation);
app.on('show', updateDockActivityAnimation);

app.on('before-quit', () => {
  console.log('[main] before-quit');
  appQuitting = true;
  if (frontendPerfLogger) {
    try { frontendPerfLogger.stop(); } catch (_) {}
    frontendPerfLogger = null;
  }
  stopDockActivityAnimation();
  if (tray) {
    try { tray.destroy(); } catch (_) {}
    tray = null;
  }
  killChildren();
});

app.on('will-quit', () => {
  console.log('[main] will-quit');
  killChildren();
});

app.on('quit', (_event, exitCode) => {
  console.log('[main] quit with exit code:', exitCode);
});

// A signal to the main process never runs the quit handlers above; without
// this the servers are orphaned. Shared with the other desktop shells.
installSignalShutdown({ app, stop: killChildren });
