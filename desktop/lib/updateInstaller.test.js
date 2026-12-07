const { test } = require('node:test');
const assert = require('node:assert/strict');
const crypto = require('node:crypto');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { execFileSync, spawn } = require('node:child_process');
const {
  prepareDesktopUpdate,
  desktopUpdateAsset,
  isUpdaterSupported,
  pickDesktopUpdate,
  parseSha256File,
  verifyFileSha256,
} = require('./updateInstaller');

test('desktop update passes literal paths and an explicit update to the bundled macOS installer', () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'agentworks-update-test-'));
  let staged;
  try {
    fs.writeFileSync(path.join(root, 'install.sh'), 'fixture');
    const dmg = path.join(root, "cache $(touch bad) ' quote.dmg");
    const spec = prepareDesktopUpdate(
      root,
      '/Applications/AgentWorks.app/Contents/MacOS/AgentWorks',
      '1.2.3',
      dmg,
      { platform: 'darwin' },
    );
    staged = path.dirname(spec.args[3]);
    assert.equal(spec.mode, 'darwin-dmg');
    assert.equal(spec.args[spec.args.indexOf('--dmg') + 1], dmg);
    assert.equal(spec.args[spec.args.indexOf('--app-dir') + 1], '/Applications');
    assert.ok(spec.args.includes('--update'));
    assert.equal(fs.readFileSync(spec.args[3], 'utf8'), 'fixture');
    assert.throws(() => prepareDesktopUpdate(root, '', '1; touch bad', dmg, { platform: 'darwin' }));
  } finally {
    fs.rmSync(root, { recursive: true, force: true });
    if (staged) fs.rmSync(staged, { recursive: true, force: true });
  }
});

// PLAT-746-303: the updater previously sent every Mac the ARM-only app.
test('desktopUpdateAsset selects the exact installer per OS, arch, and Linux packaging mode', () => {
  assert.equal(desktopUpdateAsset('1.2.3', 'x64', 'darwin'), 'AgentWorks-1.2.3-x64.dmg');
  assert.equal(desktopUpdateAsset('1.2.3', 'arm64', 'darwin'), 'AgentWorks-1.2.3-arm64.dmg');
  assert.throws(() => desktopUpdateAsset('1.2.3', 'ia32', 'darwin'));

  assert.equal(desktopUpdateAsset('1.2.3', 'x64', 'win32'), 'AgentWorks-Setup-1.2.3-x64.exe');
  assert.equal(
    desktopUpdateAsset('1.25.174-nightly.202612060858', 'x64', 'win32'),
    'AgentWorks-Setup-1.25.174-nightly.202612060858-x64.exe',
  );
  assert.throws(() => desktopUpdateAsset('1.2.3', 'arm64', 'win32'));

  assert.equal(desktopUpdateAsset('1.2.3', 'x64', 'linux', {}), 'AgentWorks-1.2.3-linux-amd64.deb');
  assert.equal(
    desktopUpdateAsset('1.2.3', 'x64', 'linux', { APPIMAGE: '/home/user/AgentWorks.AppImage' }),
    'AgentWorks-1.2.3-linux-x86_64.AppImage',
  );
  assert.throws(() => desktopUpdateAsset('1.2.3', 'arm64', 'linux', {}));

  assert.equal(isUpdaterSupported('darwin', 'arm64'), true);
  assert.equal(isUpdaterSupported('darwin', 'x64'), true);
  assert.equal(isUpdaterSupported('win32', 'x64'), true);
  assert.equal(isUpdaterSupported('linux', 'x64'), true);
  assert.equal(isUpdaterSupported('win32', 'arm64'), false);
  assert.equal(isUpdaterSupported('linux', 'arm64'), false);
});

// Nightly builds reach only apps with "Get Nightly Builds" ticked, and a
// release of the same version replaces a nightly once it ships.
test('nightly builds are offered only when chosen, and releases win over nightlies', () => {
  const releases = [
    { tag_name: 'nightly-1.25.170-nightly.202611281200', prerelease: true },
    { tag_name: 'nightly-1.25.170-nightly.202611271200', prerelease: true },
    { tag_name: 'v1.25.169' },
    { tag_name: 'v1.25.171', draft: true },
    { tag_name: 'other-app-v9.0.0' },
  ];
  assert.equal(pickDesktopUpdate(releases, '1.25.168', false).version, '1.25.169');
  assert.equal(pickDesktopUpdate(releases, '1.25.168', true).version, '1.25.170-nightly.202611281200');
  assert.equal(pickDesktopUpdate(releases, '1.25.170-nightly.202611281200', true), null);
  // Unticking on a nightly waits for the next release; never a downgrade.
  assert.equal(pickDesktopUpdate(releases, '1.25.170-nightly.202611271200', false), null);
  assert.equal(pickDesktopUpdate([...releases, { tag_name: 'v1.25.170' }], '1.25.170-nightly.202611281200', false).version, '1.25.170');
  // Preview builds (X.Y.Z-preview.N) never downgrade to older stable releases,
  // and upgrade cleanly to a nightly or stable release of the same X.Y.Z.
  assert.equal(pickDesktopUpdate(releases, '1.25.170-preview.4', false), null);
  assert.equal(pickDesktopUpdate(releases, '1.25.170-preview.4', true).version, '1.25.170-nightly.202611281200');
  assert.equal(pickDesktopUpdate([...releases, { tag_name: 'v1.25.170' }], '1.25.170-preview.4', false).version, '1.25.170');
});

test('pickDesktopUpdate skips releases missing the platform asset or its .sha256', () => {
  const releases = [
    {
      tag_name: 'v1.25.175',
      prerelease: false,
      assets: [
        { name: 'AgentWorks-1.25.175-arm64.dmg' },
        { name: 'AgentWorks-1.25.175-arm64.dmg.sha256' },
      ],
    },
    {
      // Nightly where Windows failed smoke tests and was omitted.
      tag_name: 'nightly-1.25.176-nightly.202612060900',
      prerelease: true,
      assets: [
        { name: 'AgentWorks-1.25.176-nightly.202612060900-arm64.dmg' },
        { name: 'AgentWorks-1.25.176-nightly.202612060900-arm64.dmg.sha256' },
        { name: 'AgentWorks-1.25.176-nightly.202612060900-linux-amd64.deb' },
        { name: 'AgentWorks-1.25.176-nightly.202612060900-linux-amd64.deb.sha256' },
      ],
    },
    {
      // Nightly missing the .sha256 file for Windows: must be rejected.
      tag_name: 'nightly-1.25.176-nightly.202612060830',
      prerelease: true,
      assets: [
        { name: 'AgentWorks-Setup-1.25.176-nightly.202612060830-x64.exe' },
      ],
    },
    {
      // Complete nightly with Windows + Linux AppImage + .sha256.
      tag_name: 'nightly-1.25.176-nightly.202612060800',
      prerelease: true,
      assets: [
        { name: 'AgentWorks-Setup-1.25.176-nightly.202612060800-x64.exe' },
        { name: 'AgentWorks-Setup-1.25.176-nightly.202612060800-x64.exe.sha256' },
        { name: 'AgentWorks-1.25.176-nightly.202612060800-linux-x86_64.AppImage' },
        { name: 'AgentWorks-1.25.176-nightly.202612060800-linux-x86_64.AppImage.sha256' },
      ],
    },
  ];

  // Windows non-nightly sees nothing because v1.25.175 has only Mac DMG.
  assert.equal(pickDesktopUpdate(releases, '1.25.173', false, { platform: 'win32', arch: 'x64' }), null);
  // Windows nightly skips 0900 (omitted) and 0830 (missing sha256), picks 0800.
  const winPick = pickDesktopUpdate(releases, '1.25.173', true, { platform: 'win32', arch: 'x64' });
  assert.equal(winPick.version, '1.25.176-nightly.202612060800');
  assert.equal(winPick.assetName, 'AgentWorks-Setup-1.25.176-nightly.202612060800-x64.exe');
  // Linux .deb nightly gets 0900.
  const debPick = pickDesktopUpdate(releases, '1.25.173', true, { platform: 'linux', arch: 'x64', env: {} });
  assert.equal(debPick.version, '1.25.176-nightly.202612060900');
  // Linux AppImage nightly gets 0800.
  const aiPick = pickDesktopUpdate(releases, '1.25.173', true, {
    platform: 'linux',
    arch: 'x64',
    env: { APPIMAGE: '/home/user/AgentWorks.AppImage' },
  });
  assert.equal(aiPick.version, '1.25.176-nightly.202612060800');
});

test('verifyFileSha256 accepts matching sha256sum output and rejects mismatches or malformed checksums', async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'agentworks-sha-test-'));
  try {
    const file = path.join(dir, 'installer.bin');
    const data = Buffer.from('agentworks-installer-payload');
    fs.writeFileSync(file, data);
    const expected = crypto.createHash('sha256').update(data).digest('hex');

    assert.equal(parseSha256File(`${expected.toUpperCase()}  installer.bin\n`), expected);
    assert.throws(() => parseSha256File('not-a-hash  installer.bin'));

    const got = await verifyFileSha256(file, `${expected}  installer.bin\n`);
    assert.equal(got, expected);

    const wrong = '0'.repeat(64);
    await assert.rejects(() => verifyFileSha256(file, `${wrong}  installer.bin\n`), /Checksum mismatch/);
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
});

test('Windows prepareDesktopUpdate stages PowerShell helper via SystemRoot with literal argv', () => {
  const installer = "C:\\Users\\Alice O'Neil\\AppData\\Local\\Temp\\AgentWorks-Setup-1.2.3-x64.exe";
  const exe = "C:\\Users\\Alice O'Neil\\AppData\\Local\\Programs\\runloop-desktop\\AgentWorks.exe";
  const logFile = "C:\\Users\\Alice O'Neil\\AppData\\Roaming\\AgentWorks\\update-install.log";
  let staged;
  try {
    const spec = prepareDesktopUpdate('', exe, '1.2.3', installer, {
      platform: 'win32',
      env: { SystemRoot: 'C:\\Windows' },
      pid: 4242,
      logPath: logFile,
    });
    const scriptPath = spec.args[spec.args.indexOf('-File') + 1];
    staged = path.dirname(scriptPath);
    assert.equal(spec.mode, 'windows-nsis');
    assert.equal(spec.detached, false);
    assert.equal(spec.windowsHide, true);
    assert.equal(spec.usesOwnLog, true);
    assert.equal(spec.command, 'C:\\Windows\\System32\\WindowsPowerShell\\v1.0\\powershell.exe');
    assert.ok(spec.args.includes('-NonInteractive'));
    assert.equal(spec.args[spec.args.indexOf('-InputFormat') + 1], 'None');
    assert.equal(spec.args[spec.args.indexOf('-ParentPid') + 1], '4242');
    assert.equal(spec.args[spec.args.indexOf('-InstallerPath') + 1], installer);
    assert.equal(spec.args[spec.args.indexOf('-RelaunchPath') + 1], exe);
    assert.equal(spec.args[spec.args.indexOf('-LogPath') + 1], logFile);
    const scriptText = fs.readFileSync(scriptPath, 'utf8');
    assert.ok(!scriptText.includes("O'Neil"), 'paths must not be interpolated into script source');
  } finally {
    if (staged) fs.rmSync(staged, { recursive: true, force: true });
  }
});

test('Windows prepareDesktopUpdate helper executes live with CREATE_NO_WINDOW and writes update log', async () => {
  if (process.platform !== 'win32') return;
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'agentworks-win-helper-test-'));
  const logFile = path.join(dir, 'update-install.log');
  const dummyExe = path.win32.join(process.env.SystemRoot || 'C:\\Windows', 'System32', 'where.exe');
  let staged;
  try {
    const spec = prepareDesktopUpdate('', dummyExe, '1.2.3', dummyExe, {
      platform: 'win32',
      env: process.env,
      pid: 999999,
      logPath: logFile,
    });
    staged = path.dirname(spec.args[spec.args.indexOf('-File') + 1]);
    await new Promise((resolve, reject) => {
      const child = spawn(spec.command, spec.args, {
        detached: spec.detached,
        windowsHide: Boolean(spec.windowsHide),
        stdio: 'ignore',
      });
      child.on('error', reject);
      child.on('exit', () => resolve());
    });
    const log = fs.readFileSync(logFile, 'utf8');
    assert.ok(log.includes('[UPDATE] event=helper_start platform=win32'), `Missing helper_start in log:\n${log}`);
    assert.ok(log.includes('[UPDATE] event=installer_exit platform=win32'), `Missing installer_exit in log:\n${log}`);
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
    if (staged) fs.rmSync(staged, { recursive: true, force: true });
  }
});

test('Linux AppImage prepareDesktopUpdate refuses symlinks and atomically replaces writable AppImage', () => {
  if (process.platform === 'win32') return;
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'agentworks-ai-test-'));
  let staged;
  try {
    const target = path.join(dir, "AgentWorks 'quoted'.AppImage");
    const link = path.join(dir, 'link.AppImage');
    const downloaded = path.join(dir, 'new.AppImage');
    const marker = path.join(dir, 'launched.txt');

    fs.writeFileSync(target, '#!/bin/sh\necho old\n', { mode: 0o755 });
    fs.symlinkSync(target, link);
    fs.writeFileSync(downloaded, `#!/bin/sh\necho new > "${marker}"\n`, { mode: 0o644 });

    // Symlinked APPIMAGE falls back to manual mode instead of following link.
    const symlinkSpec = prepareDesktopUpdate('', '/tmp/ignored', '1.2.3', downloaded, {
      platform: 'linux',
      env: { APPIMAGE: link },
      pid: 999999,
    });
    assert.equal(symlinkSpec.mode, 'manual');
    assert.equal(symlinkSpec.reason, 'appimage_not_writable');

    // Regular writable AppImage gets an argv-only /bin/sh helper and forwards only allowlisted relaunch flags.
    const spec = prepareDesktopUpdate('', '/tmp/ignored', '1.2.3', downloaded, {
      platform: 'linux',
      env: { APPIMAGE: target },
      pid: 999999,
      relaunchArgs: ['--no-sandbox', '--arbitrary-flag', '--disable-gpu', '--no-sandbox'],
    });
    staged = path.dirname(spec.args[0]);
    assert.equal(spec.mode, 'linux-appimage');
    assert.equal(spec.command, '/bin/sh');
    assert.equal(spec.args[2], downloaded);
    assert.equal(spec.args[3], target);
    assert.deepEqual(spec.args.slice(4), ['--no-sandbox', '--disable-gpu']);
    assert.ok(!fs.readFileSync(spec.args[0], 'utf8').includes('quoted'));

    // Execute the staged helper against a dead PID and confirm atomic replacement + relaunch.
    execFileSync(spec.command, spec.args, { stdio: 'pipe' });
    assert.ok(fs.readFileSync(target, 'utf8').includes('echo new'));
    assert.equal(fs.statSync(target).mode & 0o111, 0o111);
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
    if (staged) fs.rmSync(staged, { recursive: true, force: true });
  }
});

test('Linux deb prepareDesktopUpdate uses pkexec when present and falls back to manual when absent', () => {
  let staged;
  try {
    const manual = prepareDesktopUpdate('', '/opt/AgentWorks/agentworks', '1.2.3', '/tmp/a.deb', {
      platform: 'linux',
      env: {},
      pkexecPath: '',
      pid: 1234,
    });
    assert.equal(manual.mode, 'manual');
    assert.equal(manual.reason, 'no_pkexec');
    assert.equal(manual.assetPath, '/tmp/a.deb');

    const debSpec = prepareDesktopUpdate('', '/opt/AgentWorks/agentworks', '1.2.3', "/tmp/a 'b'.deb", {
      platform: 'linux',
      env: {},
      pkexecPath: '/usr/bin/pkexec',
      pid: 1234,
    });
    staged = path.dirname(debSpec.args[0]);
    assert.equal(debSpec.mode, 'linux-deb');
    assert.equal(debSpec.command, '/bin/sh');
    assert.equal(debSpec.args[1], '1234');
    assert.equal(debSpec.args[2], "/tmp/a 'b'.deb");
    assert.equal(debSpec.args[3], '/opt/AgentWorks/agentworks');
    assert.equal(debSpec.args[4], '/usr/bin/pkexec');
  } finally {
    if (staged) fs.rmSync(staged, { recursive: true, force: true });
  }
});

test('Windows prepareDesktopUpdate helper executes live with CREATE_NO_WINDOW and writes update log', async () => {
  if (process.platform !== 'win32') return;
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'agentworks-win-helper-test-'));
  const logFile = path.join(dir, 'update-install.log');
  const dummyExe = path.win32.join(process.env.SystemRoot || 'C:\\Windows', 'System32', 'where.exe');
  let staged;
  try {
    const spec = prepareDesktopUpdate('', dummyExe, '1.2.3', dummyExe, {
      platform: 'win32',
      env: process.env,
      pid: 999999,
      logPath: logFile,
    });
    staged = path.dirname(spec.args[spec.args.indexOf('-File') + 1]);
    await new Promise((resolve, reject) => {
      const child = spawn(spec.command, spec.args, {
        detached: spec.detached,
        windowsHide: Boolean(spec.windowsHide),
        stdio: 'ignore',
      });
      child.on('error', reject);
      child.on('exit', () => resolve());
    });
    const log = fs.readFileSync(logFile, 'utf8');
    assert.ok(log.includes('[UPDATE] event=helper_start platform=win32'), `Missing helper_start in log:\n${log}`);
    assert.ok(log.includes('[UPDATE] event=installer_exit platform=win32'), `Missing installer_exit in log:\n${log}`);
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
    if (staged) fs.rmSync(staged, { recursive: true, force: true });
  }
});
