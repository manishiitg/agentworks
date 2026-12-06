'use strict';

// Dedicated editor opening, deliberately NOT added to generic externalNav.
// No command URLs, extensions, hosts, auth fields or arbitrary query options.
function normalizeEditorUrl(raw) {
  if (typeof raw !== 'string' || raw.length > 16384) return null;
  try {
    const match = /^(vscode|cursor|zed):\/\/file(\/[^?#]*)$/.exec(raw);
    if (!match) return null;
    const originalPath = decodeURIComponent(match[2]);
    if (originalPath.split('/').some(p => p === '.' || p === '..')) return null;
    const uri = new URL(raw);
    if (uri.username || uri.password || uri.port || uri.hash) return null;
    const path = decodeURIComponent(uri.pathname);
    if (/[\x00-\x1f\x7f]/.test(path)) return null;
    if (['vscode:', 'cursor:', 'zed:'].includes(uri.protocol)) {
      if (uri.hostname !== 'file' || uri.search || !path.startsWith('/') || path === '/' || path.split('/').some(p => p === '..' || p === '.')) return null;
      return uri.toString();
    }
    return null;
  } catch (_) { return null; }
}

// No shell, user-supplied executable, app name, command or additional flags.
function validJetBrainsPath(raw, platform) {
  if (typeof raw !== 'string' || raw.length > 16384 || /[\x00-\x1f\x7f]/.test(raw)) return false;
  const absolute = platform === 'win32' ? /^[A-Za-z]:\\/.test(raw) : raw.startsWith('/');
  if (!absolute) return false;
  return !raw.split(/[\\/]/).some(p => p === '..' || p === '.');
}

function jetbrainsArgs(target, platform = 'darwin') {
  if (!target || !validJetBrainsPath(target.path, platform)) return null;
  if (!Number.isSafeInteger(target.line) || target.line < 0 || target.line > 10000000) return null;
  const lineArgs = target.line ? ['--line', String(target.line)] : [];
  if (platform === 'darwin') {
    return ['-na', 'IntelliJ IDEA.app', '--args', ...lineArgs, target.path];
  }
  return [...lineArgs, target.path];
}

function jetbrainsCommand(target, platform = process.platform) {
  const args = jetbrainsArgs(target, platform);
  if (!args) return null;
  if (platform === 'darwin') return { bin: '/usr/bin/open', args, options: { timeout: 10000 } };
  if (platform === 'win32') return { bin: 'idea64.exe', args, options: { timeout: 10000, windowsHide: true } };
  if (platform === 'linux') return { bin: 'idea', args, options: { timeout: 10000 } };
  return null;
}
// A project folder the server resolved, shown in Finder or File Explorer.
function revealFolderPath(raw) {
  if (typeof raw !== 'string' || raw.length > 16384 || /[\x00-\x1f\x7f]/.test(raw)) return null;
  const absolute = raw.startsWith('/') || /^[A-Za-z]:\\/.test(raw);
  if (!absolute || raw.split(/[\\/]/).some(p => p === '..' || p === '.')) return null;
  return raw;
}
function makeEditorOpener(shell, execFile, platform = process.platform) {
  return async function openEditor(payload) {
    if (payload?.reveal !== undefined) {
      const folder = revealFolderPath(payload.reveal);
      const rid = typeof payload?.requestId === 'string' && /^[a-zA-Z0-9:_-]{1,100}$/.test(payload.requestId) ? payload.requestId : 'unknown';
      const failed = folder ? await shell.openPath(folder) : 'unsupported';
      console.info(`[OPEN_EDITOR] request=${rid} op=reveal ok=${!failed}${failed ? ' reason=reveal_failed' : ''}`);
      return failed ? { ok: false, error: 'This folder could not be opened.' } : { ok: true };
    }
    const uri = normalizeEditorUrl(payload?.url);
    const cmd = payload?.url === undefined ? jetbrainsCommand(payload?.jetbrains, platform) : null;
    const id = typeof payload?.requestId === 'string' && /^[a-zA-Z0-9:_-]{1,100}$/.test(payload.requestId) ? payload.requestId : 'unknown';
    if ((!uri && !cmd) || (payload?.jetbrains && payload?.url !== undefined)) { console.warn(`[OPEN_EDITOR] request=${id} op=open ok=false reason=unsupported_url`); return { ok: false, error: 'This editor link is not supported.' }; }
    try {
      if (uri) await shell.openExternal(uri);
      else await new Promise((resolve, reject) => execFile(cmd.bin, cmd.args, cmd.options, error => error ? reject(error) : resolve()));
      console.info(`[OPEN_EDITOR] request=${id} op=open ok=true`);
      return { ok: true };
    } catch (_) {
      console.warn(`[OPEN_EDITOR] request=${id} op=open ok=false reason=editor_unavailable`);
      return { ok: false, error: 'The editor could not open. Install it or choose another editor.' };
    }
  };
}
module.exports = { normalizeEditorUrl, jetbrainsArgs, jetbrainsCommand, revealFolderPath, makeEditorOpener };
