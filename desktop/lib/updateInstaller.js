'use strict';
const crypto = require('node:crypto');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');

// Releases are vX.Y.Z (version X.Y.Z). Nightly builds are GitHub pre-releases
// tagged nightly-X.Y.Z-nightly.N (version X.Y.Z-nightly.N). The nightly tag
// does not start with v<digit>, so apps without the nightly option and the
// installer never pick one up.
const VERSION_RE = /^\d+\.\d+\.\d+(-nightly\.\d+)?$/;
const NIGHTLY_TAG_RE = /^nightly-(\d+\.\d+\.\d+-nightly\.\d+)$/;
const RELEASE_TAG_RE = /^v(\d+\.\d+\.\d+)$/;
const SHA256_HEX_RE = /^[0-9a-fA-F]{64}$/;

function isAppImageEnv(env) {
  return Boolean(env && typeof env.APPIMAGE === 'string' && env.APPIMAGE.trim() !== '');
}

function isUpdaterSupported(platform = process.platform, arch = process.arch) {
  if (platform === 'darwin') return arch === 'arm64' || arch === 'x64';
  if (platform === 'win32') return arch === 'x64';
  if (platform === 'linux') return arch === 'x64';
  return false;
}

// Match the running OS, packaging mode, and CPU architecture so updates fetch
// the exact installer/package for this computer.
function desktopUpdateAsset(version, arch, platform = process.platform, env = process.env) {
  if (!VERSION_RE.test(version)) throw new Error('Invalid update version');
  if (platform === 'darwin') {
    if (!['arm64', 'x64'].includes(arch)) throw new Error('Unsupported Mac architecture');
    return `AgentWorks-${version}-${arch}.dmg`;
  }
  if (platform === 'win32') {
    if (arch !== 'x64') throw new Error('Unsupported Windows architecture');
    return `AgentWorks-Setup-${version}-${arch}.exe`;
  }
  if (platform === 'linux') {
    if (arch !== 'x64') throw new Error('Unsupported Linux architecture');
    if (isAppImageEnv(env)) return `AgentWorks-${version}-linux-x86_64.AppImage`;
    return `AgentWorks-${version}-linux-amd64.deb`;
  }
  throw new Error(`Unsupported update platform: ${platform}`);
}

function releaseTag(version) {
  return version.includes('-nightly.') ? `nightly-${version}` : `v${version}`;
}

function parseVersion(version) {
  const m = /^(\d+)\.(\d+)\.(\d+)(?:-(preview|nightly)\.(\d+))?$/.exec(String(version || ''));
  if (!m) return null;
  // Stable releases outrank nightlies, which outrank previews of the same X.Y.Z.
  const channelRank = m[4] === undefined ? 2 : m[4] === 'nightly' ? 1 : 0;
  const channelNum = m[5] === undefined ? 0 : Number(m[5]);
  return [Number(m[1]), Number(m[2]), Number(m[3]), channelRank, channelNum];
}

// Returns true when version a is newer than b.
function isNewerVersion(a, b) {
  const pa = parseVersion(a);
  const pb = parseVersion(b);
  if (!pa) return false;
  if (!pb) return true;
  for (let i = 0; i < pa.length; i++) {
    if (pa[i] !== pb[i]) return pa[i] > pb[i];
  }
  return false;
}

function releaseHasAssetWithChecksum(release, assetName) {
  if (!release || !Array.isArray(release.assets)) return true;
  const names = new Set(release.assets.map((a) => String(a && a.name ? a.name : '')));
  return names.has(assetName) && names.has(`${assetName}.sha256`);
}

// Pick the newest release the app should offer: releases always, nightly
// builds only when the person ticked "Get Nightly Builds". When target is
// supplied (and releases include an assets list), skip releases missing this
// OS's installer or its .sha256 checksum (for example, a nightly where a
// platform failed smoke tests and was omitted).
function pickDesktopUpdate(releases, currentVersion, nightly, target = null) {
  let best = null;
  let behind = 0; // installable releases newer than this app: the update nudge grows with it (#8071)
  for (const r of Array.isArray(releases) ? releases : []) {
    if (!r || r.draft) continue;
    const tag = String(r.tag_name || '');
    const m = RELEASE_TAG_RE.exec(tag) || (nightly && r.prerelease ? NIGHTLY_TAG_RE.exec(tag) : null);
    if (!m) continue;
    if (RELEASE_TAG_RE.test(tag) && r.prerelease) continue;
    let assetName = null;
    if (target) {
      assetName = desktopUpdateAsset(m[1], target.arch, target.platform, target.env);
      if (!releaseHasAssetWithChecksum(r, assetName)) continue;
    }
    if (isNewerVersion(m[1], currentVersion)) behind++;
    if (!best || isNewerVersion(m[1], best.version)) {
      best = assetName ? { release: r, version: m[1], assetName } : { release: r, version: m[1] };
    }
  }
  if (!best || !isNewerVersion(best.version, currentVersion)) return null;
  return { ...best, behind };
}

function parseSha256File(text) {
  const firstLine = String(text || '').trim().split(/\r?\n/)[0] || '';
  const digest = firstLine.trim().split(/\s+/)[0] || '';
  if (!SHA256_HEX_RE.test(digest)) {
    throw new Error('Invalid SHA-256 checksum file');
  }
  return digest.toLowerCase();
}

function sha256File(filePath) {
  return new Promise((resolve, reject) => {
    const hash = crypto.createHash('sha256');
    const stream = fs.createReadStream(filePath);
    stream.on('error', reject);
    stream.on('data', (chunk) => hash.update(chunk));
    stream.on('end', () => resolve(hash.digest('hex').toLowerCase()));
  });
}

async function verifyFileSha256(filePath, sha256TextOrHex) {
  const expected = parseSha256File(sha256TextOrHex);
  const actual = await sha256File(filePath);
  const a = Buffer.from(expected, 'hex');
  const b = Buffer.from(actual, 'hex');
  if (a.length !== b.length || !crypto.timingSafeEqual(a, b)) {
    throw new Error(`Checksum mismatch (expected ${expected.slice(0, 12)}…, got ${actual.slice(0, 12)}…)`);
  }
  return actual;
}

function findExecutableOnPath(name, env = process.env) {
  const dirs = [];
  if (process.platform !== 'win32') {
    dirs.push('/usr/bin', '/bin', '/usr/local/bin');
  }
  const envPath = env && typeof env.PATH === 'string' ? env.PATH : '';
  for (const part of envPath.split(path.delimiter)) {
    if (part) dirs.push(part);
  }
  const seen = new Set();
  for (const dir of dirs) {
    if (seen.has(dir)) continue;
    seen.add(dir);
    const candidate = path.join(dir, name);
    try {
      const st = fs.statSync(candidate);
      if (st.isFile()) {
        fs.accessSync(candidate, fs.constants.X_OK);
        return candidate;
      }
    } catch (_) {}
  }
  return null;
}

function resolveWindowsPowerShell(env = process.env) {
  const sysRoot = env && (env.SystemRoot || env.SYSTEMROOT || env.windir);
  if (sysRoot && typeof sysRoot === 'string' && sysRoot.trim()) {
    return path.win32.join(sysRoot.trim(), 'System32', 'WindowsPowerShell', 'v1.0', 'powershell.exe');
  }
  return 'powershell.exe';
}

const WINDOWS_UPDATE_SCRIPT = [
  'param(',
  '  [Parameter(Mandatory=$true)][int]$ParentPid,',
  '  [Parameter(Mandatory=$true)][string]$InstallerPath,',
  '  [Parameter(Mandatory=$false)][string]$RelaunchPath = "",',
  '  [Parameter(Mandatory=$false)][string]$LogPath = ""',
  ')',
  '$ErrorActionPreference = "Stop"',
  'function Write-UpdateLog([string]$Line) {',
  '  if ($LogPath) {',
  '    try { [IO.File]::AppendAllText($LogPath, $Line + [Environment]::NewLine) } catch {}',
  '  } else {',
  '    Write-Output $Line',
  '    try { [Console]::Out.Flush() } catch {}',
  '  }',
  '}',
  'try {',
  '  Write-UpdateLog "[UPDATE] event=helper_start platform=win32 parent_pid=$ParentPid installer=$InstallerPath"',
  '  $deadline = (Get-Date).AddSeconds(30)',
  '  while ((Get-Date) -lt $deadline) {',
  '    if (-not (Get-Process -Id $ParentPid -ErrorAction SilentlyContinue)) { break }',
  '    Start-Sleep -Milliseconds 500',
  '  }',
  '  $p = Start-Process -FilePath $InstallerPath -ArgumentList "/S" -Wait -PassThru',
  '  Write-UpdateLog "[UPDATE] event=installer_exit platform=win32 code=$($p.ExitCode)"',
  '  if ($p.ExitCode -ne 0) { exit $p.ExitCode }',
  '  if ($RelaunchPath -and (Test-Path -LiteralPath $RelaunchPath)) {',
  '    Start-Process -FilePath $RelaunchPath',
  '    Write-UpdateLog "[UPDATE] event=relaunched platform=win32 exe=$RelaunchPath"',
  '  }',
  '} catch {',
  '  Write-UpdateLog "[UPDATE] event=helper_error platform=win32 reason=$($_.Exception.Message)"',
  '  exit 1',
  '}',
  '',
].join('\r\n');

const SAFE_LINUX_RELAUNCH_FLAGS = new Set([
  '--no-sandbox',
  '--disable-gpu',
  '--disable-dev-shm-usage',
]);

function filterSafeLinuxRelaunchArgs(args) {
  if (!Array.isArray(args)) return [];
  const out = [];
  for (const a of args) {
    if (typeof a === 'string' && SAFE_LINUX_RELAUNCH_FLAGS.has(a) && !out.includes(a)) {
      out.push(a);
    }
  }
  return out;
}

const LINUX_APPIMAGE_UPDATE_SCRIPT = [
  '#!/bin/sh',
  'set -eu',
  'PARENT_PID="$1"',
  'NEW_IMG="$2"',
  'TARGET="$3"',
  'shift 3',
  'echo "[UPDATE] event=helper_start platform=linux mode=appimage parent_pid=$PARENT_PID target=$TARGET"',
  'i=0',
  'while [ "$i" -lt 60 ]; do',
  '  kill -0 "$PARENT_PID" 2>/dev/null || break',
  '  sleep 0.5',
  '  i=$((i + 1))',
  'done',
  'DIR="$(dirname "$TARGET")"',
  'BASE="$(basename "$TARGET")"',
  'TMP="$DIR/.$BASE.update.$$"',
  'BAK="$DIR/.$BASE.prev.$$"',
  'cp "$NEW_IMG" "$TMP"',
  'chmod 0755 "$TMP"',
  'mv "$TARGET" "$BAK"',
  'if ! mv "$TMP" "$TARGET"; then',
  '  mv "$BAK" "$TARGET" || true',
  '  rm -f "$TMP" || true',
  '  echo "[UPDATE] event=replace_failed platform=linux mode=appimage"',
  '  exit 1',
  'fi',
  'rm -f "$BAK" || true',
  'echo "[UPDATE] event=replaced platform=linux mode=appimage target=$TARGET"',
  'nohup "$TARGET" "$@" >/dev/null 2>&1 &',
  'echo "[UPDATE] event=relaunched platform=linux mode=appimage"',
  '',
].join('\n');

const LINUX_DEB_UPDATE_SCRIPT = [
  '#!/bin/sh',
  'set -eu',
  'PARENT_PID="$1"',
  'DEB_PATH="$2"',
  'RELAUNCH="$3"',
  'PKEXEC="$4"',
  'shift 4',
  'echo "[UPDATE] event=helper_start platform=linux mode=deb parent_pid=$PARENT_PID deb=$DEB_PATH"',
  'i=0',
  'while [ "$i" -lt 60 ]; do',
  '  kill -0 "$PARENT_PID" 2>/dev/null || break',
  '  sleep 0.5',
  '  i=$((i + 1))',
  'done',
  'set +e',
  'if command -v apt-get >/dev/null 2>&1; then',
  '  "$PKEXEC" apt-get install -y "$DEB_PATH"',
  '  RC=$?',
  'else',
  '  "$PKEXEC" dpkg -i "$DEB_PATH"',
  '  RC=$?',
  'fi',
  'set -e',
  'echo "[UPDATE] event=installer_exit platform=linux mode=deb code=$RC"',
  'if [ "$RC" -ne 0 ]; then',
  '  exit "$RC"',
  'fi',
  'if [ -n "$RELAUNCH" ] && [ -x "$RELAUNCH" ]; then',
  '  nohup "$RELAUNCH" "$@" >/dev/null 2>&1 &',
  '  echo "[UPDATE] event=relaunched platform=linux mode=deb exe=$RELAUNCH"',
  'fi',
  '',
].join('\n');

// Use this release's installer/helper and literal argv. Do not fetch executable
// code from main or interpolate app/cache paths into shell code.
function prepareDesktopUpdate(resources, executable, version, downloadedAsset, options = {}) {
  if (!VERSION_RE.test(version)) throw new Error('Invalid update version');
  if (!downloadedAsset || typeof downloadedAsset !== 'string') throw new Error('Missing downloaded update path');
  const platform = options.platform || process.platform;
  const env = options.env || process.env;
  const pid = Number.isInteger(options.pid) && options.pid > 0 ? options.pid : process.pid;

  if (platform === 'darwin') {
    const stage = fs.mkdtempSync(path.join(os.tmpdir(), 'agentworks-update-'));
    const installer = path.join(stage, 'install.sh');
    fs.copyFileSync(path.join(resources, 'install.sh'), installer);
    return {
      mode: 'darwin-dmg',
      command: '/bin/bash',
      args: ['-c', 'sleep 2; exec /bin/bash "$@"', 'agentworks-update', installer, '--update', '--version', releaseTag(version), '--dmg', downloadedAsset, '--app-dir', path.posix.resolve(path.posix.dirname(executable), '../../..')],
      detached: true,
    };
  }

  if (platform === 'win32') {
    const stage = fs.mkdtempSync(path.join(os.tmpdir(), 'agentworks-update-'));
    const script = path.join(stage, 'apply-update.ps1');
    fs.writeFileSync(script, WINDOWS_UPDATE_SCRIPT, { encoding: 'utf8', mode: 0o600 });
    const logPath = typeof options.logPath === 'string' ? options.logPath : '';
    const args = [
      '-NoProfile',
      '-NonInteractive',
      '-InputFormat', 'None',
      '-ExecutionPolicy', 'Bypass',
      '-File', script,
      '-ParentPid', String(pid),
      '-InstallerPath', downloadedAsset,
      '-RelaunchPath', executable || '',
    ];
    if (logPath) {
      args.push('-LogPath', logPath);
    }
    return {
      mode: 'windows-nsis',
      command: resolveWindowsPowerShell(env),
      args,
      // On Windows, detached:true sets DETACHED_PROCESS which breaks
      // powershell.exe ConsoleHost init on headless/server sessions;
      // detached:false + windowsHide:true sets CREATE_NO_WINDOW and
      // child processes still outlive the exiting parent app once unref()'d.
      detached: false,
      windowsHide: true,
      usesOwnLog: Boolean(logPath),
    };
  }

  if (platform === 'linux') {
    const safeRelaunchArgs = filterSafeLinuxRelaunchArgs(options.relaunchArgs);
    if (isAppImageEnv(env)) {
      const targetAppImage = env.APPIMAGE.trim();
      let writableRegularFile = false;
      if (path.isAbsolute(targetAppImage)) {
        try {
          const st = fs.lstatSync(targetAppImage);
          if (!st.isSymbolicLink() && st.isFile()) {
            fs.accessSync(path.dirname(targetAppImage), fs.constants.W_OK);
            writableRegularFile = true;
          }
        } catch (_) {}
      }
      if (!writableRegularFile) {
        return {
          mode: 'manual',
          reason: 'appimage_not_writable',
          assetPath: downloadedAsset,
        };
      }
      const stage = fs.mkdtempSync(path.join(os.tmpdir(), 'agentworks-update-'));
      const script = path.join(stage, 'apply-update.sh');
      fs.writeFileSync(script, LINUX_APPIMAGE_UPDATE_SCRIPT, { encoding: 'utf8', mode: 0o700 });
      return {
        mode: 'linux-appimage',
        command: '/bin/sh',
        args: [script, String(pid), downloadedAsset, targetAppImage, ...safeRelaunchArgs],
        detached: true,
      };
    }

    const pkexecPath = typeof options.pkexecPath === 'string'
      ? (options.pkexecPath || null)
      : findExecutableOnPath('pkexec', env);
    if (!pkexecPath) {
      return {
        mode: 'manual',
        reason: 'no_pkexec',
        assetPath: downloadedAsset,
      };
    }
    const stage = fs.mkdtempSync(path.join(os.tmpdir(), 'agentworks-update-'));
    const script = path.join(stage, 'apply-update.sh');
    fs.writeFileSync(script, LINUX_DEB_UPDATE_SCRIPT, { encoding: 'utf8', mode: 0o700 });
    return {
      mode: 'linux-deb',
      command: '/bin/sh',
      args: [script, String(pid), downloadedAsset, executable || '/opt/AgentWorks/agentworks', pkexecPath, ...safeRelaunchArgs],
      detached: true,
    };
  }

  throw new Error(`Unsupported update platform: ${platform}`);
}

module.exports = {
  prepareDesktopUpdate,
  desktopUpdateAsset,
  isUpdaterSupported,
  isNewerVersion,
  pickDesktopUpdate,
  releaseTag,
  parseSha256File,
  verifyFileSha256,
};
