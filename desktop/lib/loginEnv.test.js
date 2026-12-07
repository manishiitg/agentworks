'use strict';

const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('fs');
const os = require('os');
const path = require('path');

const {
  BEGIN,
  END,
  applyLoginEnv,
  knownCliDirs,
  mergePathValues,
  parseWindowsEnvBlock,
  resolveLoginEnvAsync,
  windowsShellCaptureCommand,
} = require('./loginEnv');

test('resolveLoginEnvAsync reads login env without blocking the event loop', async () => {
  if (process.platform !== 'darwin' && process.platform !== 'linux') return;
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'awenv-'));
  try {
    const fakeShell = path.join(dir, 'fake-shell.sh');
    fs.writeFileSync(fakeShell, `#!/bin/sh
printf 'banner line\\n'
printf '%s' '${BEGIN}'
printf 'PATH=/opt/test/bin:/usr/bin\\0TEST_VAR=hello\\0'
printf '%s' '${END}'
`, { mode: 0o755 });
    const env = await resolveLoginEnvAsync({ shell: fakeShell, timeoutMs: 5000 });
    assert.equal(env.PATH, '/opt/test/bin:/usr/bin');
    assert.equal(env.TEST_VAR, 'hello');
    const missing = await resolveLoginEnvAsync({ shell: path.join(dir, 'missing-shell'), timeoutMs: 1000 });
    assert.deepEqual(missing, {});
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
});

test('resolveLoginEnvAsync retries slow profile with slowTimeoutMs and sends SIGTERM before SIGKILL', async () => {
  if (process.platform !== 'darwin' && process.platform !== 'linux') return;
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'awenv-slow-'));
  try {
    const markerFile = path.join(dir, 'sigterm-seen');
    const attemptFile = path.join(dir, 'attempts');
    const fakeShell = path.join(dir, 'slow-shell.sh');
    fs.writeFileSync(fakeShell, `#!/bin/sh
trap 'touch "${markerFile}"; exit 143' TERM
count=0
if [ -f "${attemptFile}" ]; then count=$(cat "${attemptFile}"); fi
count=$((count + 1))
echo "$count" > "${attemptFile}"
if [ "$count" -eq 1 ]; then
  sleep 10 &
  wait $!
else
  sleep 0.2
  printf '%s' '${BEGIN}'
  printf 'PATH=/Users/test/.local/bin:/usr/bin\\0SLOW_OK=1\\0'
  printf '%s' '${END}'
fi
`, { mode: 0o755 });
    const env = await resolveLoginEnvAsync({
      shell: fakeShell,
      timeoutMs: 400,
      slowTimeoutMs: 2500,
      terminateGraceMs: 500,
    });
    assert.equal(env.PATH, '/Users/test/.local/bin:/usr/bin');
    assert.equal(env.SLOW_OK, '1');
    assert.equal(fs.existsSync(markerFile), true, 'timed-out shell should receive SIGTERM before SIGKILL');
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
});

test('parseWindowsEnvBlock extracts UTF-8 PowerShell PATH and version-manager env vars', () => {
  const cmd = windowsShellCaptureCommand();
  assert.match(cmd, /UTF8Encoding/);
  const stdout = [
    'Welcome to PowerShell',
    '__AW_WIN_ENV_PATH_BEGIN__',
    'C:\\Users\\alice\\.local\\bin;C:\\Users\\alice\\AppData\\Local\\Programs\\OpenAI\\Codex\\bin',
    '__AW_WIN_ENV_PATH_END__',
    '__AW_WIN_ENV_VOLTA_HOME_BEGIN__',
    'C:\\Users\\alice\\AppData\\Local\\Volta',
    '__AW_WIN_ENV_VOLTA_HOME_END__',
  ].join('\r\n');
  const parsed = parseWindowsEnvBlock(stdout);
  assert.equal(
    parsed.PATH,
    'C:\\Users\\alice\\.local\\bin;C:\\Users\\alice\\AppData\\Local\\Programs\\OpenAI\\Codex\\bin',
  );
  assert.equal(parsed.VOLTA_HOME, 'C:\\Users\\alice\\AppData\\Local\\Volta');
});

test('mergePathValues and applyLoginEnv with mergeKnownDirs preserve vendor CLI install dirs', () => {
  assert.equal(
    mergePathValues('/opt/homebrew/bin:/usr/bin', '/usr/bin:/Users/me/.local/bin', 'darwin'),
    '/opt/homebrew/bin:/usr/bin:/Users/me/.local/bin',
  );
  assert.equal(
    mergePathValues('C:\\Windows\\System32;C:\\Users\\Me\\.local\\bin\\', 'c:\\users\\me\\.local\\bin;C:\\App\\bin', 'win32'),
    'C:\\Windows\\System32;C:\\Users\\Me\\.local\\bin\\;C:\\App\\bin',
  );

  const winDirs = knownCliDirs({
    platform: 'win32',
    env: {
      USERPROFILE: 'C:\\Users\\alice',
      LOCALAPPDATA: 'C:\\Users\\alice\\AppData\\Local',
      APPDATA: 'C:\\Users\\alice\\AppData\\Roaming',
    },
    checkExists: () => true,
  });
  assert.ok(winDirs.includes('C:\\Users\\alice\\.local\\bin'));
  assert.ok(winDirs.includes('C:\\Users\\alice\\AppData\\Local\\Programs\\OpenAI\\Codex\\bin'));
  assert.ok(winDirs.includes('C:\\Users\\alice\\AppData\\Local\\agy\\bin'));
  assert.ok(winDirs.includes('C:\\Users\\alice\\AppData\\Local\\Programs\\muse'));
  assert.ok(winDirs.includes('C:\\Users\\alice\\AppData\\Roaming\\npm'));

  const target = { PATH: '/usr/bin:/bin', HOME: '/Users/alice' };
  applyLoginEnv(
    { PATH: '/opt/homebrew/bin:/usr/bin' },
    target,
    {
      mergeKnownDirs: true,
      platform: 'darwin',
      homeDir: '/Users/alice',
      checkExists: (d) => d === '/Users/alice/.local/bin',
    },
  );
  assert.equal(target.PATH, '/opt/homebrew/bin:/usr/bin:/bin:/Users/alice/.local/bin');
});
