const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const {
  CLI_MODULE_MARKER,
  bundledCLITarget,
  createNativeAutoSetup,
  ensureWindowsUserPathDir,
  installBundledCLI,
  installNativeSetupIPC,
} = require('./nativeAutoSetup');

function fixture(t) {
 const home = fs.mkdtempSync(path.join(os.tmpdir(), 'native-setup-'));
 t.after(() => fs.rmSync(home, { recursive: true, force: true }));
 const bin = path.join(home, 'AgentWorks.app/Contents/Resources/bin/agentworks');
 fs.mkdirSync(path.dirname(bin), { recursive: true });
 fs.writeFileSync(bin, Buffer.concat([Buffer.from('bundled-'), CLI_MODULE_MARKER]));
 fs.chmodSync(bin, 0o700);
 return { home, bin, stateFile: path.join(home, 'state/auto.json') };
}

test('#2867: update runs both setups once, notice survives a remount, Turn off persists across releases', async t => {
 if (process.platform === 'win32') return;
 const files = fixture(t); const calls = []; const logs = [];
 let failRemoval = false;
 const config = { ...files, platform: 'darwin', version:'1', log:line=>logs.push(line), run: async (_bin,args) => {
  calls.push(args);
  return {stdout:JSON.stringify({apps:['claude','codex'].map(provider=>({provider,outcome:args.includes('--disable') ? (failRemoval?'failed':'removed'):'installed',cleanup: provider==='claude' ? [{removed:'agentworks-tools@agentworks',kept:'agentworks@agentworks',scope:'user',outcome:'removed'},{removed:'private-provider-output',kept:'agentworks@agentworks',scope:'user',outcome:'removed'}] : []}))})};
 }};
 let setup = createNativeAutoSetup(config);
 await setup.start(); await setup.start();
 assert.equal(calls.length,1);
 assert.equal(await setup.notice(),true); assert.equal(await setup.notice(),true);
 setup.dismissNotice(); assert.equal(await setup.notice(),false);
 setup = createNativeAutoSetup(config); await setup.start(); assert.equal(calls.length,1);
 setup = createNativeAutoSetup({...config,version:'2'}); await setup.start(); assert.equal(calls.length,2);
 failRemoval=true; assert.equal((await setup.turnOff()).ok,false);
 failRemoval=false; setup = createNativeAutoSetup({...config,version:'3'}); await setup.start();
 assert.deepEqual(calls.at(-1),['setup','desktop','--disable']);
 assert.equal(await setup.notice(),false);
 const count=calls.length; setup = createNativeAutoSetup({...config,version:'4'}); await setup.start(); assert.equal(calls.length,count);
 assert.ok(logs.some(s=>s==='[NATIVE_CONNECT] event=auto_setup outcome=installed provider=codex'));
 assert.ok(logs.some(s=>s==='[NATIVE_CONNECT] event=plugin_cleanup removed=agentworks-tools@agentworks kept=agentworks@agentworks scope=user outcome=removed'));
 assert.ok(!logs.some(s=>s.includes('private-provider-output')));
});

// #8077: Claude Code installed after AgentWorks was set up on the next app start, not only after an app update.
test('an app installed after AgentWorks is set up on the next start, alone', async t => {
 if (process.platform === 'win32') return;
 const files = fixture(t); const calls = []; let claudeInstalled = false;
 const config = { ...files, platform: 'darwin', version:'1', log:()=>{}, run: async (_bin,args) => {
  calls.push(args);
  const only = args.includes('--only') ? args[args.indexOf('--only')+1].split(',') : ['claude','codex'];
  return {stdout:JSON.stringify({apps:['claude','codex'].map(provider=>({provider,outcome:!only.includes(provider)?'current':provider==='codex'||claudeInstalled?'installed':'not_installed'}))})};
 }};
 await createNativeAutoSetup(config).start();
 assert.deepEqual(calls.at(-1),['setup','desktop']);
 claudeInstalled = true;
 await createNativeAutoSetup(config).start();
 assert.deepEqual(calls.at(-1),['setup','desktop','--only','claude']);
 const count = calls.length; await createNativeAutoSetup(config).start();
 assert.equal(calls.length,count);
});

test('#2867: CLI update preserves unknown programs; IPC refuses dashboard frames and arbitrary windows', async t => {
 if (process.platform === 'win32') return;
 const files = fixture(t); const target=path.join(files.home,'.local/bin/agentworks');
 assert.equal(installBundledCLI(files.bin,files.home,{platform:'darwin'}),'installed');
 fs.unlinkSync(target); fs.writeFileSync(target,'unrelated');
 assert.equal(installBundledCLI(files.bin,files.home,{platform:'darwin'}),'kept_existing'); assert.equal(fs.readFileSync(target,'utf8'),'unrelated');
 const handlers={}; let called=0; const frame={url:'http://localhost:123/crew'}; const contents={mainFrame:frame};
 installNativeSetupIPC({ipcMain:{handle:(name,fn)=>handlers[name]=fn},controller:{turnOff:()=>{called++},notice:()=>true,dismissNotice:()=>{}},getWindow:()=>({webContents:contents}),getOrigin:()=> 'http://localhost:123'});
 const off=handlers['native-setup-off'];
 await assert.rejects(off({sender:contents,senderFrame:{url:frame.url}}));
 await assert.rejects(off({sender:{},senderFrame:frame})); assert.equal(called,0);
 await off({sender:contents,senderFrame:frame}); assert.equal(called,1);
 fs.mkdirSync(path.dirname(files.stateFile),{recursive:true});fs.writeFileSync(files.stateFile,'broken');
 assert.throws(()=>createNativeAutoSetup({...files,version:'1'}));
});

test('Windows installBundledCLI copies atomically, overwrites older AgentWorks CLI, and preserves unrelated programs', t => {
 const root = fs.mkdtempSync(path.join(os.tmpdir(), 'native-setup-win-'));
 t.after(() => fs.rmSync(root, { recursive: true, force: true }));
 const localAppData = path.join(root, 'LocalAppData');
 const binV1 = path.join(root, 'app-v1', 'resources', 'bin', 'agentworks.exe');
 const binV2 = path.join(root, 'app-v2', 'resources', 'bin', 'agentworks.exe');
 fs.mkdirSync(path.dirname(binV1), { recursive: true });
 fs.mkdirSync(path.dirname(binV2), { recursive: true });
 fs.writeFileSync(binV1, Buffer.concat([Buffer.from('v1-'), CLI_MODULE_MARKER]));
 fs.writeFileSync(binV2, Buffer.concat([Buffer.from('v2-'), CLI_MODULE_MARKER]));

 const logs = [];
 const opts = { platform: 'win32', env: { LOCALAPPDATA: localAppData }, log: line => logs.push(line) };
 const { target, mode } = bundledCLITarget(root, opts);
 assert.equal(mode, 'copy');
 assert.equal(target, path.join(localAppData, 'agentworks', 'agentworks.exe'));

 // Initial install copies binary.
 assert.equal(installBundledCLI(binV1, root, opts), 'installed');
 assert.ok(fs.readFileSync(target).equals(fs.readFileSync(binV1)));
 // Same content is a no-op ('current').
 assert.equal(installBundledCLI(binV1, root, opts), 'current');
 // Newer bundled CLI overwrites older AgentWorks CLI.
 assert.equal(installBundledCLI(binV2, root, opts), 'installed');
 assert.ok(fs.readFileSync(target).equals(fs.readFileSync(binV2)));
 // Unrelated program at target is never overwritten.
 fs.writeFileSync(target, 'third-party-program');
 assert.equal(installBundledCLI(binV2, root, opts), 'kept_existing');
 assert.equal(fs.readFileSync(target, 'utf8'), 'third-party-program');
 assert.ok(logs.some(l => l.includes('[NATIVE_CONNECT] event=cli_install platform=win32 mode=copy outcome=installed')));
});

test('Linux installBundledCLI symlinks deb installs, copies AppImage installs, and overwrites cleanly across both', t => {
 if (process.platform === 'win32') return;
 const root = fs.mkdtempSync(path.join(os.tmpdir(), 'native-setup-linux-'));
 t.after(() => fs.rmSync(root, { recursive: true, force: true }));
 const debBin = path.join(root, 'opt', 'AgentWorks', 'resources', 'bin', 'agentworks');
 const aiBin = path.join(root, 'tmp', '.mount_AgentW123', 'resources', 'bin', 'agentworks');
 fs.mkdirSync(path.dirname(debBin), { recursive: true });
 fs.mkdirSync(path.dirname(aiBin), { recursive: true });
 fs.writeFileSync(debBin, Buffer.concat([Buffer.from('deb-'), CLI_MODULE_MARKER]), { mode: 0o755 });
 fs.writeFileSync(aiBin, Buffer.concat([Buffer.from('appimage-'), CLI_MODULE_MARKER]), { mode: 0o755 });

 const target = path.join(root, '.local', 'bin', 'agentworks');
 // 1. deb install symlinks into ~/.local/bin/agentworks.
 assert.equal(installBundledCLI(debBin, root, { platform: 'linux', env: {} }), 'installed');
 assert.ok(fs.lstatSync(target).isSymbolicLink());
 assert.equal(fs.readlinkSync(target), debBin);
 assert.equal(installBundledCLI(debBin, root, { platform: 'linux', env: {} }), 'current');

 // 2. AppImage install overwrites the deb symlink with a real copied binary (never symlinks into /tmp/.mount_*).
 assert.equal(installBundledCLI(aiBin, root, { platform: 'linux', env: { APPIMAGE: '/home/u/AgentWorks.AppImage' } }), 'installed');
 assert.equal(fs.lstatSync(target).isSymbolicLink(), false);
 assert.ok(fs.readFileSync(target).equals(fs.readFileSync(aiBin)));
 assert.equal(fs.statSync(target).mode & 0o111, 0o111);
 assert.equal(installBundledCLI(aiBin, root, { platform: 'linux', env: { APPIMAGE: '/home/u/AgentWorks.AppImage' } }), 'current');

 // 3. Switching back to deb overwrites the copied AppImage CLI with a symlink.
 assert.equal(installBundledCLI(debBin, root, { platform: 'linux', env: {} }), 'installed');
 assert.ok(fs.lstatSync(target).isSymbolicLink());
 assert.equal(fs.readlinkSync(target), debBin);

 // 4. Unrelated symlink is preserved.
 fs.unlinkSync(target);
 fs.symlinkSync('/usr/local/bin/something-else', target);
 assert.equal(installBundledCLI(debBin, root, { platform: 'linux', env: {} }), 'kept_existing');
 assert.equal(fs.readlinkSync(target), '/usr/local/bin/something-else');
});

test('ensureWindowsUserPathDir invokes SystemRoot PowerShell with dir in env (no interpolation)', async () => {
 let seen;
 const dir = "C:\\Users\\Alice O'Neil\\AppData\\Local\\agentworks";
 const outcome = await ensureWindowsUserPathDir(dir, {
  platform: 'win32',
  env: { SystemRoot: 'C:\\Windows' },
  run: async (cmd, args, opts) => {
   seen = { cmd, args, opts };
   return { stdout: 'added\n' };
  },
 });
 assert.equal(outcome, 'added');
 assert.equal(seen.cmd, 'C:\\Windows\\System32\\WindowsPowerShell\\v1.0\\powershell.exe');
 assert.equal(seen.opts.env.AGENTWORKS_PATH_DIR, dir);
 assert.ok(!seen.args.join(' ').includes("O'Neil"));
 assert.equal(await ensureWindowsUserPathDir(dir, { platform: 'linux' }), 'skipped');
});
