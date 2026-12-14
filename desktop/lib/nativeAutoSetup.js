'use strict';
const fs = require('node:fs');
const path = require('node:path');
const os = require('node:os');
const crypto = require('node:crypto');
const { execFile } = require('node:child_process');
const { promisify } = require('node:util');
const { isAppFrame, withoutDesktopBootstrap } = require('./connections');

const CLI_MODULE_MARKER = Buffer.from('github.com/manishiitg/coding-agent-loop/agent_go/cmd/agentworks');
const MAX_CLI_BYTES = 128 * 1024 * 1024;
const BACKUP_MARKER = '.before-app-update-';

function isEphemeralLinuxMount(bin, env) {
  if (env && typeof env.APPIMAGE === 'string' && env.APPIMAGE.trim() !== '') return true;
  const normalized = String(bin || '').replace(/\\/g, '/');
  return normalized.includes('/.mount_');
}

function isKnownBundledCLISymlink(linkTarget) {
  const normalized = String(linkTarget || '').replace(/\\/g, '/');
  return (
    normalized.endsWith('/AgentWorks.app/Contents/Resources/bin/agentworks') ||
    normalized.endsWith('/resources/bin/agentworks')
  );
}

function bundledCLITarget(home, options = {}) {
  const platform = options.platform || process.platform;
  const env = options.env || process.env;
  if (platform === 'win32') {
    const localAppData = options.localAppData || (env && env.LOCALAPPDATA) || path.join(home, 'AppData', 'Local');
    const dir = path.join(localAppData, 'agentworks');
    return { dir, target: path.join(dir, 'agentworks.exe'), mode: 'copy', platform };
  }
  const dir = path.join(home, '.local', 'bin');
  const target = path.join(dir, 'agentworks');
  const mode = platform === 'linux' && isEphemeralLinuxMount(options.bin, env) ? 'copy' : 'symlink';
  return { dir, target, mode, platform };
}

function sha256Buffer(buf) {
  return crypto.createHash('sha256').update(buf).digest('hex');
}

function cleanupOldCLIBackups(dir, baseName, keepPath = '') {
  try {
    const prefix = baseName + BACKUP_MARKER;
    for (const entry of fs.readdirSync(dir)) {
      if (!entry.startsWith(prefix)) continue;
      const full = path.join(dir, entry);
      if (keepPath && full === keepPath) continue;
      try { fs.unlinkSync(full); } catch (_) {}
    }
  } catch (_) {}
}

// The installed app is the source of the CLI on macOS, Linux, and Windows
// (including drag-and-drop and AppImage installs). Never replace another
// program or an arbitrary symlink at this name.
function installBundledCLI(bin, home, options = {}) {
  const platform = options.platform || process.platform;
  const log = typeof options.log === 'function' ? options.log : null;
  fs.accessSync(bin, platform === 'win32' ? fs.constants.F_OK : fs.constants.X_OK);
  const { dir, target, mode } = bundledCLITarget(home, { ...options, platform, bin });
  const emit = (outcome) => {
    if (log) log(`[NATIVE_CONNECT] event=cli_install platform=${platform} mode=${mode} outcome=${outcome} target=${target}`);
    return outcome;
  };
  fs.mkdirSync(dir, { recursive: true });
  let previous;
  try { previous = fs.lstatSync(target); } catch (e) { if (e.code !== 'ENOENT') throw e; }

  let binBuf = null;
  if (previous?.isSymbolicLink()) {
    if (platform === 'win32') return emit('kept_existing');
    const old = fs.readlinkSync(target);
    if (mode === 'symlink' && old === bin) return emit('current');
    if (!isKnownBundledCLISymlink(old)) return emit('kept_existing');
  } else if (previous) {
    if (!previous.isFile() || previous.size > MAX_CLI_BYTES) return emit('kept_existing');
    const prevBuf = fs.readFileSync(target);
    if (!prevBuf.includes(CLI_MODULE_MARKER)) return emit('kept_existing');
    if (mode === 'copy') {
      binBuf = fs.readFileSync(bin);
      if (sha256Buffer(prevBuf) === sha256Buffer(binBuf)) {
        if (platform !== 'win32') {
          try { fs.chmodSync(target, 0o755); } catch (_) {}
        }
        cleanupOldCLIBackups(dir, path.basename(target));
        return emit('current');
      }
    }
  }

  const backupPath = previous ? target + BACKUP_MARKER + Date.now() : '';
  if (mode === 'copy') {
    const temp = target + '.tmp-' + crypto.randomUUID();
    try {
      if (binBuf) fs.writeFileSync(temp, binBuf);
      else fs.copyFileSync(bin, temp);
      if (platform !== 'win32') fs.chmodSync(temp, 0o755);
      if (previous) fs.renameSync(target, backupPath);
      try {
        fs.renameSync(temp, target);
      } catch (err) {
        if (backupPath && fs.existsSync(backupPath) && !fs.existsSync(target)) {
          try { fs.renameSync(backupPath, target); } catch (_) {}
        }
        throw err;
      }
    } finally {
      try { if (fs.existsSync(temp)) fs.unlinkSync(temp); } catch (_) {}
    }
    cleanupOldCLIBackups(dir, path.basename(target));
    return emit('installed');
  }

  if (previous) fs.renameSync(target, backupPath);
  try {
    fs.symlinkSync(bin, target);
  } catch (err) {
    if (backupPath && fs.existsSync(backupPath) && !fs.existsSync(target)) {
      try { fs.renameSync(backupPath, target); } catch (_) {}
    }
    throw err;
  }
  cleanupOldCLIBackups(dir, path.basename(target), backupPath);
  return emit('installed');
}

function resolveWindowsPowerShell(env = process.env) {
  const sysRoot = env && (env.SystemRoot || env.SYSTEMROOT || env.windir);
  if (sysRoot && typeof sysRoot === 'string' && sysRoot.trim()) {
    return path.win32.join(sysRoot.trim(), 'System32', 'WindowsPowerShell', 'v1.0', 'powershell.exe');
  }
  return 'powershell.exe';
}

const WINDOWS_ADD_USER_PATH_SCRIPT = [
  '$dir = $env:AGENTWORKS_PATH_DIR',
  'if (-not $dir) { Write-Output "skipped"; exit 0 }',
  '$cur = [Environment]::GetEnvironmentVariable("Path", "User")',
  '$parts = @($cur -split ";" | Where-Object { $_ -and $_.Trim() -ne "" })',
  '$norm = $dir.TrimEnd("\\")',
  '$exists = $parts | Where-Object { $_.Trim().TrimEnd("\\") -ieq $norm }',
  'if ($exists) { Write-Output "present"; exit 0 }',
  '$next = (($parts + $dir) -join ";")',
  '[Environment]::SetEnvironmentVariable("Path", $next, "User")',
  'Write-Output "added"',
].join('; ');

async function ensureWindowsUserPathDir(dir, options = {}) {
  const platform = options.platform || process.platform;
  const log = typeof options.log === 'function' ? options.log : null;
  if (platform !== 'win32' || !dir) return 'skipped';
  const env = options.env || process.env;
  const run = options.run || promisify(execFile);
  try {
    const { stdout } = await run(
      resolveWindowsPowerShell(env),
      ['-NoProfile', '-NonInteractive', '-Command', WINDOWS_ADD_USER_PATH_SCRIPT],
      {
        env: { ...env, AGENTWORKS_PATH_DIR: dir },
        timeout: 15000,
        maxBuffer: 16384,
        windowsHide: true,
      },
    );
    const outcome = String(stdout || '').trim() || 'present';
    if (log) log(`[NATIVE_CONNECT] event=cli_path platform=win32 outcome=${outcome} dir=${dir}`);
    return outcome;
  } catch (err) {
    if (log) log(`[NATIVE_CONNECT] event=cli_path platform=win32 outcome=failed dir=${dir} reason=${String(err?.message || err)}`);
    return 'failed';
  }
}

function createNativeAutoSetup({ stateFile, bin, version, home = os.homedir(), platform = process.platform, env = process.env, run = promisify(execFile), log = console.log }) {
  let state = {};
  // Bad state is not permission to re-enable something the person turned off.
  try {
    if (fs.lstatSync(stateFile).isSymbolicLink()) throw new Error('Linked native setup state');
    state = JSON.parse(fs.readFileSync(stateFile, 'utf8'));
  }
  catch (e) { if (e.code !== 'ENOENT') throw e; }
  if (!state || typeof state !== 'object' || Array.isArray(state)) throw new Error('Invalid native setup state');
  const save = () => {
    fs.mkdirSync(path.dirname(stateFile), { recursive: true });
    const temp = stateFile + '.' + crypto.randomUUID() + '.tmp';
    try {
      fs.writeFileSync(temp, JSON.stringify(state), { mode: 0o600, flag: 'wx' });
      fs.renameSync(temp, stateFile);
    } finally { try { fs.unlinkSync(temp); } catch (_) {} }
  };
  const report = (provider, outcome) => log(`[NATIVE_CONNECT] event=auto_setup outcome=${outcome} provider=${provider}`);
  let pending;
  async function apply(disable, only = []) {
    try {
      const { stdout } = await run(bin, ['setup', 'desktop', ...(disable ? ['--disable'] : []), ...(only.length ? ['--only', only.join(',')] : [])], {
        env: { ...withoutDesktopBootstrap(env), PATH: path.join(home, '.local', 'bin') + path.delimiter + (env.PATH || '') },
        cwd: home, timeout: 390000, maxBuffer: 65536, windowsHide: true,
      });
      const { apps } = JSON.parse(stdout);
      if (!Array.isArray(apps) || apps.length !== 2 || !['claude', 'codex'].every(p => apps.some(a => a.provider === p && ['installed', 'removed', 'not_installed', 'failed', 'current'].includes(a.outcome)))) throw new Error('Invalid setup receipt');
      for (const a of apps) {
        report(a.provider, a.outcome);
        if (a.provider === 'claude' && Array.isArray(a.cleanup)) for (const c of a.cleanup) {
          if (!['none', 'agentworks@agentworks', 'agentworks-tools@agentworks'].includes(c.removed) || !['agentworks@agentworks', 'agentworks-tools@agentworks'].includes(c.kept) || !['user', 'project', 'local'].includes(c.scope) || !['kept', 'removed', 'failed'].includes(c.outcome)) continue;
          log(`[NATIVE_CONNECT] event=plugin_cleanup removed=${c.removed} kept=${c.kept} scope=${c.scope} outcome=${c.outcome}`);
        }
      }
      const complete = apps.every(a => a.outcome !== 'failed');
      if (disable) state.removed = complete;
      else {
        // An app not installed now is asked about again on the next start (#8077), not only after an app update.
        state.missing = apps.filter(a => a.outcome === 'not_installed').map(a => a.provider);
        if (complete) state.version = version;
        if (complete && apps.some(a => a.outcome === 'installed')) state.ready = true;
      }
      save();
      return complete;
    } catch (_) { report('claude', 'failed'); report('codex', 'failed'); return false; }
  }
  return {
    start() {
      if (pending) return pending;
      pending = (async () => {
        try {
          const outcome = installBundledCLI(bin, home, { platform, env, log }); report('cli', outcome);
          if (outcome === 'kept_existing') { report('claude', 'cli_conflict'); report('codex', 'cli_conflict'); return; }
        }
        catch (_) { report('cli', 'failed'); return; }
        if (state.disabled) {
          if (!state.removed) await apply(true);
          else { report('claude', 'disabled'); report('codex', 'disabled'); }
        } else if (state.version !== version) await apply(false);
        else if (Array.isArray(state.missing) && state.missing.length) await apply(false, state.missing.filter(p => p === 'claude' || p === 'codex'));
        else { report('claude', 'current'); report('codex', 'current'); }
      })();
      return pending;
    },
    async notice() {
      await this.start();
      if (state.disabled || !state.ready || state.noticeSeen) return false;
      return true;
    },
    dismissNotice() { state.noticeSeen = true; save(); },
    async turnOff() {
      // Persist before invoking providers, so an error never re-enables hooks on update.
      state.disabled = true; state.removed = false; save();
      await this.start();
      return { ok: await apply(true) };
    },
  };
}

function installNativeSetupIPC({ ipcMain, controller, getWindow, getOrigin }) {
  for (const [name, action] of [['native-setup-notice', 'notice'], ['native-setup-off', 'turnOff'], ['native-setup-notice-seen', 'dismissNotice']]) {
    ipcMain.handle(name, async event => {
      const contents = getWindow()?.webContents;
      if (!contents || event.sender !== contents || !isAppFrame(event.senderFrame, contents, getOrigin())) throw new Error('Use the main app window.');
      return controller[action]();
    });
  }
}
module.exports = {
  CLI_MODULE_MARKER,
  bundledCLITarget,
  createNativeAutoSetup,
  ensureWindowsUserPathDir,
  installBundledCLI,
  installNativeSetupIPC,
};
