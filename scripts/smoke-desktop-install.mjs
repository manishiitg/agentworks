#!/usr/bin/env node
import assert from 'node:assert/strict';
import { execFileSync, spawn, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import { createRequire } from 'node:module';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import {
  httpRequest,
  parseArgs,
  pollOk,
  readTail,
  sleep,
  stopProcessTree,
  windowsSystemTool,
} from './lib/desktop-smoke.mjs';

const require = createRequire(import.meta.url);
const REPO_ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const { normalizeEditorUrl, jetbrainsCommand } = require('../desktop/lib/editorOpen');
const { CLI_MODULE_MARKER, bundledCLITarget } = require('../desktop/lib/nativeAutoSetup');

function verifyInstalledResources(exePath) {
  assert.ok(fs.existsSync(exePath), `Installed executable not found: ${exePath}`);
  const resourcesDir = path.join(path.dirname(exePath), 'resources');
  assert.ok(fs.existsSync(resourcesDir), `Resources dir not found: ${resourcesDir}`);
  const required = process.platform === 'win32'
    ? [
        'agent-server.exe',
        'workspace-server.exe',
        'agentworks-vault.exe',
        path.join('bin', 'agentworks.exe'),
        path.join('bin', 'mcpbridge.exe'),
        path.join('icons', 'icon.png'),
        path.join('static', 'index.html'),
      ]
    : [
        'agent-server',
        'workspace-server',
        'agentworks-vault',
        path.join('bin', 'video-studio-landlock-runner'),
        path.join('bin', 'agentworks'),
        path.join('bin', 'mcpbridge'),
        path.join('icons', 'icon.png'),
        path.join('static', 'index.html'),
      ];
  for (const rel of required) {
    const full = path.join(resourcesDir, rel);
    assert.ok(fs.existsSync(full), `Missing packaged resource: ${full}`);
  }
  console.log(`[SMOKE] install_resources ok platform=${process.platform} count=${required.length} resources=${resourcesDir}`);
}

function verifyVaultStateAndACLs(userDataDir) {
  const vaultDir = path.join(userDataDir, 'state', 'vault');
  assert.ok(fs.existsSync(vaultDir), `Vault state dir missing: ${vaultDir}`);
  const tokenFile = path.join(vaultDir, 'service-token');
  assert.ok(fs.existsSync(tokenFile), `Vault service-token missing: ${tokenFile}`);
  const tokenLen = fs.readFileSync(tokenFile, 'utf8').trim().length;
  assert.equal(tokenLen, 64, `Expected 64-char hex service-token, got length ${tokenLen}`);

  const entries = fs.readdirSync(vaultDir).filter((name) => !name.endsWith('-wal') && !name.endsWith('-shm'));
  assert.ok(entries.length >= 2, `Expected service-token + vault key/db files in ${vaultDir}, found: ${entries.join(', ')}`);

  if (process.platform === 'win32') {
    const targets = [vaultDir, ...fs.readdirSync(vaultDir).map((name) => path.join(vaultDir, name))];
    const forbidden = /(BUILTIN\\Users|NT AUTHORITY\\Authenticated Users|\bEveryone\b|S-1-1-0|S-1-5-32-545)/i;
    const icaclsBin = windowsSystemTool('icacls.exe');
    for (const target of targets) {
      const acl = execFileSync(icaclsBin, [target], { encoding: 'utf8', windowsHide: true });
      assert.equal(
        forbidden.test(acl),
        false,
        `Vault path ${target} has broad Windows ACE:\n${acl}`,
      );
    }
    console.log(`[SMOKE] vault_acl ok platform=win32 checked=${targets.length} files=${entries.join(',')}`);
  } else {
    const dirMode = fs.statSync(vaultDir).mode & 0o777;
    assert.equal(dirMode, 0o700, `Expected vault dir mode 0700, got 0${dirMode.toString(8)}`);
    for (const name of fs.readdirSync(vaultDir)) {
      const full = path.join(vaultDir, name);
      const stat = fs.statSync(full);
      if (stat.isFile()) {
        const mode = stat.mode & 0o777;
        assert.equal(mode & 0o077, 0, `Vault file ${name} has group/other permissions: 0${mode.toString(8)}`);
      }
    }
    console.log(`[SMOKE] vault_acl ok platform=${process.platform} dir_mode=0700 files=${entries.join(',')}`);
  }
}

async function verifyOpenInEditor(agentPort, repoDir) {
  const loginRes = await httpRequest(`http://127.0.0.1:${agentPort}/api/auth/login`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: '{}',
  });
  assert.equal(loginRes.status, 200, `Local login failed: status=${loginRes.status} body=${loginRes.body}`);
  const loginJson = JSON.parse(loginRes.body);
  assert.ok(typeof loginJson.token === 'string' && loginJson.token.length > 0, 'Local login did not return a token');

  const callEditor = async (payload) => {
    const res = await httpRequest(`http://127.0.0.1:${agentPort}/api/workspace-editor`, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        Authorization: `Bearer ${loginJson.token}`,
      },
      body: JSON.stringify(payload),
    });
    assert.equal(res.status, 200, `POST /api/workspace-editor (${payload.op}/${payload.editor || ''}) failed: status=${res.status} body=${res.body}`);
    return JSON.parse(res.body);
  };

  const vscode = await callEditor({
    workspace_path: '_users/default/Chats/smoke-proj',
    op: 'resolve',
    editor: 'vscode',
    repo: 'app',
    file: 'hello.txt',
    line: 1,
  });
  assert.equal(vscode.available, true, `VS Code editor unavailable: ${JSON.stringify(vscode)}`);
  assert.equal(
    normalizeEditorUrl(vscode.launch?.url),
    vscode.launch?.url,
    `desktop/lib/editorOpen rejected server URL: ${vscode.launch?.url}`,
  );
  assert.ok(vscode.launch.url.startsWith('vscode://file/') && vscode.launch.url.endsWith('/hello.txt:1'), `Unexpected VS Code URL: ${vscode.launch.url}`);

  const jetbrains = await callEditor({
    workspace_path: '_users/default/Chats/smoke-proj',
    op: 'resolve',
    editor: 'jetbrains',
    repo: 'app',
    file: 'hello.txt',
    line: 1,
  });
  const jbCmd = jetbrainsCommand(jetbrains.launch?.jetbrains, process.platform);
  assert.ok(jbCmd, `desktop/lib/editorOpen rejected JetBrains payload: ${JSON.stringify(jetbrains.launch)}`);
  assert.equal(jbCmd.bin, process.platform === 'win32' ? 'idea64.exe' : 'idea');

  const reveal = await callEditor({
    workspace_path: '_users/default/Chats/smoke-proj',
    op: 'reveal',
    file: 'app',
  });
  const normPath = (p) => {
    const resolved = fs.realpathSync.native(p);
    return process.platform === 'win32' ? resolved.toLowerCase() : resolved;
  };
  assert.equal(
    normPath(reveal.launch?.reveal),
    normPath(repoDir),
    `Reveal path mismatch: got=${reveal.launch?.reveal} want=${repoDir}`,
  );
  console.log(`[SMOKE] open_in_editor ok vscode_url=${vscode.launch.url} jetbrains_bin=${jbCmd.bin} reveal=${reveal.launch.reveal}`);
}

function verifyInstalledCLIAndLocalTransport(exePath, cliTarget, stubContent) {
  assert.ok(fs.existsSync(cliTarget), `Installed CLI missing at ${cliTarget}`);
  const st = fs.lstatSync(cliTarget);
  if (st.isSymbolicLink()) {
    const linkDest = fs.readlinkSync(cliTarget);
    const wantBundled = path.join(path.dirname(exePath), 'resources', 'bin', 'agentworks');
    assert.equal(
      fs.realpathSync.native(linkDest),
      fs.realpathSync.native(wantBundled),
      `CLI symlink ${cliTarget} -> ${linkDest}, expected ${wantBundled}`,
    );
  } else {
    const installedBytes = fs.readFileSync(cliTarget);
    assert.equal(
      installedBytes.equals(stubContent),
      false,
      `Installed CLI at ${cliTarget} was not overwritten over the pre-existing stub`,
    );
  }

  const cleanEnv = { ...process.env };
  delete cleanEnv.AGENTWORKS_CONFIG;
  delete cleanEnv.AGENTWORKS_SERVER;
  delete cleanEnv.AGENTWORKS_TOKEN;

  const verOut = execFileSync(cliTarget, ['--version'], {
    encoding: 'utf8',
    env: cleanEnv,
    timeout: 15000,
    windowsHide: true,
  }).trim();
  assert.ok(verOut.startsWith('agentworks version '), `Unexpected CLI --version output: ${verOut}`);

  // Run the installed CLI with no login; it must discover the running app's
  // local Unix socket (Linux) or named pipe (Windows) and succeed.
  const agentsOut = execFileSync(cliTarget, ['agents', '--json'], {
    encoding: 'utf8',
    env: cleanEnv,
    timeout: 20000,
    windowsHide: true,
  });
  const parsed = JSON.parse(agentsOut);
  assert.ok(parsed && typeof parsed === 'object' && ('agents' in parsed || 'directories' in parsed), `Unexpected agents --json output: ${agentsOut}`);
  console.log(`[SMOKE] cli_install_and_local_transport ok platform=${process.platform} target=${cliTarget} version="${verOut}"`);
}

function verifyTray(userDataDir, combinedOutput) {
  const mainLog = readTail(path.join(userDataDir, 'logs', 'main.log'), 64000);
  const combined = `${mainLog}\n${combinedOutput}`;
  const expected = `[TRAY] event=created platform=${process.platform} icon_size=24`;
  assert.equal(
    combined.includes('[TRAY] event=create_refused'),
    false,
    `Tray creation was refused in logs:\n${combined}`,
  );
  assert.ok(
    combined.includes(expected),
    `Expected tray creation log line "${expected}" not found.\nmain.log:\n${mainLog}\nstdout/stderr:\n${combinedOutput}`,
  );
  console.log(`[SMOKE] tray ok log="${expected}"`);
}

function verifyClaudeSDKBridgeLoad(exePath, userDataDir, { expectShellWrap = '' } = {}) {
  const resourcesDir = path.join(path.dirname(exePath), 'resources');
  const agentBin = path.join(resourcesDir, process.platform === 'win32' ? 'agent-server.exe' : 'agent-server');
  const agentBytes = fs.readFileSync(agentBin);
  for (const marker of ['AGENTWORKS_CLI_LAUNCH', '@anthropic-ai/claude-agent-sdk', 'sdk_failure']) {
    assert.ok(
      agentBytes.includes(Buffer.from(marker, 'utf8')),
      `Packaged ${agentBin} is missing embedded Claude SDK marker "${marker}"`,
    );
  }

  // Confirm agent-server extracted coding-sdks.cjs into the writable userData state dir
  // (never next to the installed binary or read-only AppImage mount) and that it validates
  // a local ESM sdk.mjs entry cleanly without network or login.
  const sdkInstaller = path.join(userDataDir, 'state', 'coding-sdks', 'coding-sdks.cjs');
  assert.ok(fs.existsSync(sdkInstaller), `coding-sdks.cjs was not extracted to writable state dir: ${sdkInstaller}`);

  const bridgePath = path.join(REPO_ROOT, 'multi-llm-provider-go', 'pkg', 'adapters', 'claudecode', 'claude_sdk_bridge.cjs');
  assert.ok(fs.existsSync(bridgePath), `Claude SDK bridge script missing: ${bridgePath}`);

  const probeDir = fs.mkdtempSync(path.join(os.tmpdir(), 'aw-claude-bridge-smoke-'));
  try {
    const okSdk = path.join(probeDir, 'sdk-ok.mjs');
    fs.writeFileSync(okSdk, `export function query({ prompt }) {
  const iter = (async function* () {
    const first = await prompt.next();
    yield { type: 'system', subtype: 'init', session_id: 'smoke-session' };
    yield { type: 'result', result: 'bridge-ok', user_message_uuids: [first.value.uuid] };
  })();
  iter.close = () => {};
  return iter;
}
`, 'utf8');

    const checkSdk = spawnSync(
      process.execPath,
      [sdkInstaller, '--prefix', path.join(probeDir, 'prefix'), '--provider', 'claude-code', '--check-only'],
      {
        encoding: 'utf8',
        env: { ...process.env, CLAUDE_AGENT_SDK_PATH: okSdk },
        timeout: 30000,
        windowsHide: true,
      },
    );
    assert.equal(
      checkSdk.status,
      0,
      `Extracted coding-sdks.cjs check failed (status=${checkSdk.status}): stdout=${checkSdk.stdout} stderr=${checkSdk.stderr}`,
    );
    const sdkReport = JSON.parse(checkSdk.stdout);
    assert.ok(Array.isArray(sdkReport.ready) && sdkReport.ready.includes('Claude'), `Unexpected coding-sdks report: ${checkSdk.stdout}`);

    // Boot claude_sdk_bridge.cjs with the stub ESM SDK and verify a turn completes cleanly.
    const okRun = spawnSync(
      process.execPath,
      [bridgePath, okSdk, 'unused'],
      {
        input: JSON.stringify({ type: 'prompt', text: 'smoke ping' }) + '\n',
        encoding: 'utf8',
        env: { ...process.env, AGENTWORKS_CLI_LAUNCH: '' },
        timeout: 15000,
        windowsHide: true,
      },
    );
    assert.equal(
      okRun.status,
      0,
      `claude_sdk_bridge.cjs failed to load/run stub SDK (status=${okRun.status}): stdout=${okRun.stdout} stderr=${okRun.stderr}`,
    );
    const okEvents = okRun.stdout.split('\n').filter(Boolean).map((line) => JSON.parse(line));
    const okResult = okEvents.find((ev) => ev.type === 'result');
    assert.equal(okResult?.result, 'bridge-ok', `Unexpected bridge result event: ${okRun.stdout}`);

    // Verify thrown SDK errors emit structured sdk_failure telemetry (not blind "Error").
    const failSdk = path.join(probeDir, 'sdk-fail.mjs');
    fs.writeFileSync(failSdk, `export function query() {
  const err = new Error('stub launch failed');
  err.code = 'SMOKE_ERR';
  throw err;
}
`, 'utf8');
    const failRun = spawnSync(
      process.execPath,
      [bridgePath, failSdk, 'unused'],
      {
        input: JSON.stringify({ type: 'prompt', text: 'smoke ping' }) + '\n',
        encoding: 'utf8',
        env: { ...process.env, AGENTWORKS_CLI_LAUNCH: '' },
        timeout: 15000,
        windowsHide: true,
      },
    );
    assert.equal(failRun.status, 1, `Expected failing bridge to exit 1, got ${failRun.status}`);
    const failEvents = failRun.stdout.split('\n').filter(Boolean).map((line) => JSON.parse(line));
    const failResult = failEvents.find((ev) => ev.type === 'result');
    assert.equal(failResult?.is_error, true, `Expected error result event: ${failRun.stdout}`);
    assert.equal(failResult?.sdk_failure?.code, 'SMOKE_ERR', `Expected sdk_failure.code=SMOKE_ERR: ${failRun.stdout}`);
    assert.equal(failResult?.sdk_failure?.message, 'stub launch failed', `Expected sdk_failure.message: ${failRun.stdout}`);

    // On Linux, probe packaged video-studio-landlock-runner bare vs ShellWrap, and verify the
    // real app's Claude SDK LandlockChild launch path: the bridge runs outside Landlock from a
    // temp claude-sdk-* folder (claudecode_sdk.go:160), receives AGENTWORKS_CLI_LAUNCH, writes
    // policy-<uuid>.json there, and spawns the confined CLI via video-studio-landlock-runner
    // (with ShellWrap skipped when AppArmor blocks user namespaces, e.g. Ubuntu 24.04).
    if (process.platform === 'linux') {
      const runner = path.join(resourcesDir, 'bin', 'video-studio-landlock-runner');
      const runProbe = (policy, cmdArgs = ['/bin/true'], opts = {}) => {
        const cfg = path.join(probeDir, `landlock-${Math.random().toString(16).slice(2)}.json`);
        fs.writeFileSync(cfg, JSON.stringify(policy), { mode: 0o600 });
        return spawnSync(runner, ['--config', cfg, '--', ...cmdArgs], {
          encoding: 'utf8',
          timeout: 15000,
          ...opts,
        });
      };
      const bare = runProbe({ work_dir: probeDir });
      const wrapped = runProbe({
        work_dir: probeDir,
        shell_wrap: { inner: { work_dir: probeDir } },
      });
      const wrappedStderr = (wrapped.stderr || '').trim().slice(0, 200);
      console.log(
        `[SMOKE] landlock_runner_probe bare_exit=${bare.status} shell_wrap_exit=${wrapped.status} shell_wrap_stderr=${JSON.stringify(wrappedStderr)}`,
      );
      assert.equal(bare.status, 0, `Bare Landlock launcher failed (status=${bare.status}): ${bare.stderr}`);

      const useShellWrap = wrapped.status === 0;
      if (expectShellWrap === 'ok') {
        assert.equal(
          wrapped.status,
          0,
          `Expected shell_wrap=ok for ${runner}, got status=${wrapped.status} stderr=${wrappedStderr}`,
        );
      } else if (expectShellWrap === 'skipped') {
        assert.notEqual(
          wrapped.status,
          0,
          `Expected shell_wrap=skipped (userns_restricted) for ${runner}, but ShellWrap succeeded`,
        );
      }
      const confinedPolicy = {
        read_paths: [probeDir],
        write_paths: [probeDir],
        work_dir: probeDir,
        list_paths: ['/'],
      };
      if (useShellWrap) {
        confinedPolicy.shell_wrap = {
          inner: {
            read_paths: [probeDir],
            write_paths: [probeDir],
            work_dir: probeDir,
            list_paths: ['/'],
          },
        };
      } else {
        console.log(`[SANDBOX] event=shell_wrap_skipped reason=userns_restricted runner=${runner}`);
      }

      if (useShellWrap) {
        // Escape probe (#6274): with ShellWrap active, private /tmp hides host
        // /tmp sockets (such as tmux) and user-manager sockets under
        // /run/user/<uid> are hidden so `systemd-run --user /bin/true` must fail.
        const hostTmpCanary = path.join('/tmp', `aw-host-tmp-canary-${process.pid}-${Date.now()}`);
        fs.writeFileSync(hostTmpCanary, 'host-only\n', { mode: 0o600 });
        try {
          const escapeRun = runProbe(confinedPolicy, ['/bin/sh', '-c', 'systemd-run --user /bin/true']);
          assert.notEqual(
            escapeRun.status,
            0,
            `Escape probe FAILED: confined systemd-run --user /bin/true succeeded (stdout=${escapeRun.stdout} stderr=${escapeRun.stderr})`,
          );
          const tmpIsoRun = runProbe(confinedPolicy, ['/bin/sh', '-c', `test ! -e ${JSON.stringify(hostTmpCanary)}`]);
          assert.equal(
            tmpIsoRun.status,
            0,
            `Private /tmp probe FAILED: host canary ${hostTmpCanary} remained visible inside confined command (status=${tmpIsoRun.status} stderr=${tmpIsoRun.stderr})`,
          );
          console.log(
            `[SMOKE] landlock_escape_probe ok systemd_run_exit=${escapeRun.status} host_tmp_hidden=true`,
          );
        } finally {
          try { fs.unlinkSync(hostTmpCanary); } catch {}
        }
      }

      const bridgeDir = fs.mkdtempSync(path.join(os.tmpdir(), 'claude-sdk-'));
      const outsideDir = fs.mkdtempSync(path.join(os.tmpdir(), 'aw-landlock-outside-'));
      try {
        const extractedBridge = path.join(bridgeDir, 'bridge.cjs');
        fs.copyFileSync(bridgePath, extractedBridge);
        fs.chmodSync(extractedBridge, 0o600);

        const outsideSecret = path.join(outsideDir, 'secret.txt');
        fs.writeFileSync(outsideSecret, 'OUTSIDE-SECRET', { mode: 0o600 });

        const confinedSdk = path.join(probeDir, 'sdk-confined.mjs');
        fs.writeFileSync(confinedSdk, `export function query({ prompt, options }) {
  const iter = (async function* () {
    const first = await prompt.next();
    yield { type: 'system', subtype: 'init', session_id: 'smoke-confined' };
    const child = options.spawnClaudeCodeProcess({
      command: '/bin/sh',
      args: ['-c', process.env.SMOKE_CHILD_CMD],
      cwd: options.cwd,
      env: options.env,
    });
    let stdout = '';
    let stderr = '';
    child.stdout.on('data', (chunk) => { stdout += chunk.toString('utf8'); });
    child.stderr.on('data', (chunk) => { stderr += chunk.toString('utf8'); });
    const code = await new Promise((resolve, reject) => {
      child.on('error', reject);
      child.on('close', resolve);
    });
    if (code !== 0) {
      throw new Error(\`confined child exit \${code}: \${stderr.trim()}\`);
    }
    yield { type: 'result', result: stdout.trim(), user_message_uuids: [first.value.uuid] };
  })();
  iter.close = () => {};
  return iter;
}
`, 'utf8');

        const fencedFile = path.join(probeDir, 'fenced.txt');
        const childCmd = [
          `echo fenced > ${JSON.stringify(fencedFile)}`,
          `! cat ${JSON.stringify(outsideSecret)} >/dev/null 2>&1`,
          `! cat ${JSON.stringify(extractedBridge)} >/dev/null 2>&1`,
          'printf confined-child-ok',
        ].join(' && ');

        const confinedBridge = spawnSync(
          process.execPath,
          [extractedBridge, confinedSdk, '/bin/sh'],
          {
            cwd: probeDir,
            input: JSON.stringify({ type: 'prompt', text: 'smoke ping' }) + '\n',
            encoding: 'utf8',
            env: {
              ...process.env,
              AGENTWORKS_CLI_LAUNCH: JSON.stringify({
                runner,
                env_args: ['/usr/bin/env'],
                policy: confinedPolicy,
              }),
              SMOKE_CHILD_CMD: childCmd,
            },
            timeout: 15000,
            windowsHide: true,
          },
        );
        assert.equal(
          confinedBridge.status,
          0,
          `Confined claude_sdk_bridge.cjs launch failed (status=${confinedBridge.status}, shell_wrap=${useShellWrap}): stdout=${confinedBridge.stdout} stderr=${confinedBridge.stderr}`,
        );
        const confinedEvents = confinedBridge.stdout.split('\n').filter(Boolean).map((line) => JSON.parse(line));
        const confinedResult = confinedEvents.find((ev) => ev.type === 'result');
        assert.equal(confinedResult?.result, 'confined-child-ok', `Unexpected confined bridge result: ${confinedBridge.stdout}`);
        assert.equal(fs.readFileSync(fencedFile, 'utf8').trim(), 'fenced', 'Confined child did not write inside granted folder');
      } finally {
        try { fs.rmSync(bridgeDir, { recursive: true, force: true }); } catch {}
        try { fs.rmSync(outsideDir, { recursive: true, force: true }); } catch {}
      }
      console.log(
        `[SMOKE] landlock_confined_probe ok shell_wrap=${useShellWrap ? 'on' : 'skipped'} reason=${useShellWrap ? 'ok' : 'userns_restricted'} bridge_result=confined-child-ok outside_read_blocked=true`,
      );
    }

    console.log(`[SMOKE] claude_sdk_bridge ok platform=${process.platform} node=${process.version}`);
  } finally {
    try { fs.rmSync(probeDir, { recursive: true, force: true }); } catch {}
  }
}

async function verifyLinuxSandboxCapabilities(agentPort, userDataDir, combinedOutput, { expectShellWrap = '' } = {}) {
  if (process.platform !== 'linux' || !expectShellWrap) return;
  const res = await httpRequest(`http://127.0.0.1:${agentPort}/api/capabilities`, { timeoutMs: 15000 });
  assert.equal(res.status, 200, `GET /api/capabilities returned HTTP ${res.status}: ${res.body}`);
  const caps = JSON.parse(res.body);
  if (expectShellWrap === 'ok') {
    assert.ok(
      !caps.linux_sandbox?.reduced,
      `Expected no reduced-sandbox warning on .deb install, got linux_sandbox=${JSON.stringify(caps.linux_sandbox)}`,
    );
    console.log('[SMOKE] linux_sandbox_capabilities ok reduced=false');
  } else if (expectShellWrap === 'skipped') {
    assert.equal(
      caps.linux_sandbox?.reduced,
      true,
      `Expected linux_sandbox.reduced=true on AppImage, got ${JSON.stringify(caps.linux_sandbox)}`,
    );
    assert.equal(
      caps.linux_sandbox?.reason,
      'userns_restricted',
      `Expected linux_sandbox.reason=userns_restricted, got ${JSON.stringify(caps.linux_sandbox)}`,
    );
    assert.equal(
      caps.linux_sandbox?.package_kind,
      'appimage',
      `Expected linux_sandbox.package_kind=appimage, got ${JSON.stringify(caps.linux_sandbox)}`,
    );
    assert.ok(
      typeof caps.linux_sandbox?.fix_url === 'string' && caps.linux_sandbox.fix_url.startsWith('https://'),
      `Expected linux_sandbox.fix_url, got ${JSON.stringify(caps.linux_sandbox)}`,
    );
    const agentLog = readTail(path.join(userDataDir, 'logs', 'agent.log'), 64000);
    const combined = `${agentLog}\n${combinedOutput}`;
    const wantLog = '[SANDBOX] event=reduced_sandbox_warning reason=userns_restricted package=appimage';
    assert.ok(
      combined.includes(wantLog),
      `Expected reduced-sandbox warning log "${wantLog}" not found in agent.log / output`,
    );
    console.log(`[SMOKE] linux_sandbox_capabilities ok reduced=true reason=${caps.linux_sandbox.reason} package=${caps.linux_sandbox.package_kind}`);
  }
}

async function main() {
  const args = parseArgs(process.argv.slice(2), {
    stringFlags: { '--expect-shell-wrap': 'expectShellWrap' },
  });
  if (args.expectShellWrap && args.expectShellWrap !== 'ok' && args.expectShellWrap !== 'skipped') {
    throw new Error(`Invalid --expect-shell-wrap value: ${args.expectShellWrap} (want "ok" or "skipped")`);
  }
  verifyInstalledResources(args.exe);

  const userDataDir = fs.mkdtempSync(path.join(os.tmpdir(), 'aw-smoke-'));
  const docsDir = path.join(userDataDir, 'workspace-docs');
  const repoDir = path.join(docsDir, '_users', 'default', 'Chats', 'smoke-proj', 'app');
  fs.mkdirSync(repoDir, { recursive: true });
  execFileSync('git', ['init', '-q'], { cwd: repoDir, windowsHide: true });
  fs.writeFileSync(path.join(repoDir, 'hello.txt'), 'hello smoke\n', 'utf8');

  // Pre-plant a fake older AgentWorks CLI containing the Go module marker so
  // startup proves the packaged app overwrites an existing CLI on this OS.
  const { target: cliTarget } = bundledCLITarget(os.homedir(), { platform: process.platform, env: process.env });
  fs.mkdirSync(path.dirname(cliTarget), { recursive: true });
  const stubContent = Buffer.concat([Buffer.from('#!/bin/sh\n# stale-agentworks-cli\n'), CLI_MODULE_MARKER, Buffer.from('\n')]);
  try { fs.unlinkSync(cliTarget); } catch {}
  fs.writeFileSync(cliTarget, stubContent, { mode: 0o755 });

  let combinedOutput = '';
  const appendOutput = (chunk) => {
    combinedOutput += chunk.toString('utf8');
    if (combinedOutput.length > 64000) combinedOutput = combinedOutput.slice(-64000);
  };

  const child = spawn(args.exe, args.extraArgs, {
    env: {
      ...process.env,
      RUNLOOP_USER_DATA_DIR: userDataDir,
      RUNLOOP_DOCS_DIR: docsDir,
      CLI_UPDATE_ENABLED: 'false',
      ELECTRON_ENABLE_LOGGING: '1',
    },
    detached: process.platform !== 'win32',
    stdio: ['ignore', 'pipe', 'pipe'],
    windowsHide: true,
  });
  child.stdout.on('data', appendOutput);
  child.stderr.on('data', appendOutput);

  try {
    const deadline = Date.now() + args.timeoutMs;
    let agentPort = 45678;
    let workspacePort = 45679;
    let vaultPort = 45680;
    let vaultOk = false;
    let workspaceOk = false;
    let agentOk = false;

    while (Date.now() < deadline) {
      if (child.exitCode !== null) {
        throw new Error(`AgentWorks exited prematurely with code ${child.exitCode}`);
      }
      try {
        const cfg = JSON.parse(fs.readFileSync(path.join(userDataDir, 'config.json'), 'utf8'));
        if (cfg.localPorts?.agent) agentPort = cfg.localPorts.agent;
        if (cfg.localPorts?.vault) vaultPort = cfg.localPorts.vault;
      } catch {}
      const wsMatch = combinedOutput.match(/Workspace server started on dynamic port:\s*(\d+)/);
      if (wsMatch) workspacePort = Number(wsMatch[1]);

      vaultOk = await pollOk(`http://127.0.0.1:${vaultPort}/healthz`);
      workspaceOk = await pollOk(`http://127.0.0.1:${workspacePort}/health`);
      agentOk = await pollOk(`http://127.0.0.1:${agentPort}/api/health`);
      if (vaultOk && workspaceOk && agentOk) break;
      await sleep(500);
    }

    assert.ok(vaultOk, `Vault did not become healthy on http://127.0.0.1:${vaultPort}/healthz`);
    assert.ok(workspaceOk, `Workspace server did not become healthy on http://127.0.0.1:${workspacePort}/health`);
    assert.ok(agentOk, `Agent server did not become healthy on http://127.0.0.1:${agentPort}/api/health`);
    console.log(`[SMOKE] launch_and_health ok agent=${agentPort} workspace=${workspacePort} vault=${vaultPort}`);

    const rootRes = await httpRequest(`http://127.0.0.1:${agentPort}/`);
    assert.equal(rootRes.status, 200, `Frontend root returned HTTP ${rootRes.status}`);
    assert.ok(rootRes.body.includes('id="root"'), 'Frontend HTML missing root container');
    console.log(`[SMOKE] frontend_root ok status=200 bytes=${rootRes.body.length}`);

    verifyVaultStateAndACLs(userDataDir);
    await verifyOpenInEditor(agentPort, repoDir);
    verifyInstalledCLIAndLocalTransport(args.exe, cliTarget, stubContent);
    verifyClaudeSDKBridgeLoad(args.exe, userDataDir, { expectShellWrap: args.expectShellWrap });
    await verifyLinuxSandboxCapabilities(agentPort, userDataDir, combinedOutput, { expectShellWrap: args.expectShellWrap });
    verifyTray(userDataDir, combinedOutput);
    console.log(`[SMOKE] ALL CHECKS PASSED platform=${process.platform}`);
  } catch (err) {
    console.error('[SMOKE] FAILURE:', err && err.stack ? err.stack : err);
    console.error('--- main.log ---\n' + readTail(path.join(userDataDir, 'logs', 'main.log')));
    console.error('--- vault.log ---\n' + readTail(path.join(userDataDir, 'logs', 'vault.log')));
    console.error('--- workspace.log ---\n' + readTail(path.join(userDataDir, 'logs', 'workspace.log')));
    console.error('--- agent.log ---\n' + readTail(path.join(userDataDir, 'logs', 'agent.log')));
    console.error('--- stdout/stderr ---\n' + combinedOutput.slice(-6000));
    process.exitCode = 1;
  } finally {
    await stopProcessTree(child);
    await sleep(500);
    try {
      fs.rmSync(userDataDir, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
    } catch {}
  }
}

main();
