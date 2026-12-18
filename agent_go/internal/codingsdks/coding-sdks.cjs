// The certified SDK contract and provisioning step for every installation.
// Import checks never create an agent or make a model request.
const fs = require('node:fs');
const path = require('node:path');
const { spawnSync } = require('node:child_process');
class SetupError extends Error {}

const sdks = [
  { provider: 'claude-code', label: 'Claude', package: '@anthropic-ai/claude-agent-sdk', version: '0.3.352', entry: 'sdk.mjs', exported: 'query', variable: 'CLAUDE_AGENT_SDK_PATH' },
  { provider: 'cursor-cli', label: 'Cursor', package: '@cursor/sdk', version: '1.6.1', entry: 'dist/cjs/index.js', exported: 'Agent', variable: 'CURSOR_SDK_PATH' },
];
// Bun runs the claude.ai link helper beside Claude chats on a Mac or Linux server (#8241). Optional: without it a chat
// simply is not linked (reason=no_bun), so a failed Bun install never fails setup.
const bun = { package: 'bun', version: '1.4.5' };
const probe = `
  const fs = await import('node:fs');
  const {pathToFileURL} = await import('node:url');
  const [entry, exported, metadata, version] = process.argv.slice(1);
  if (metadata && JSON.parse(fs.readFileSync(metadata, 'utf8')).version !== version) process.exit(1);
  const sdk = await import(pathToFileURL(entry).href);
  if (typeof (sdk[exported] ?? sdk.default?.[exported]) !== 'function') process.exit(1);
`;
function healthy(sdk, entry, metadata = '') {
  return spawnSync(process.execPath, ['--input-type=module', '-e', probe, entry, sdk.exported, metadata, sdk.version],
    { encoding: 'utf8', timeout: 45000, windowsHide: true }).status === 0;
}
function npmCommand() {
  // npm.cmd cannot be exec'd directly on Windows. Run its Node entry instead,
  // without a command shell (prefixes can contain spaces and metacharacters).
  const dirs = [...(process.env.PATH || process.env.Path || '').split(path.delimiter), path.dirname(process.execPath)];
  for (const dir of dirs) {
    const candidate = path.join(dir, 'node_modules', 'npm', 'bin', 'npm-cli.js');
    if (fs.existsSync(candidate)) return [process.execPath, [candidate]];
    if (process.platform !== 'win32') {
      try {
        const real = fs.realpathSync(path.join(dir, 'npm'));
        if (path.basename(real) === 'npm-cli.js') return [process.execPath, [real]];
        return [path.join(dir, 'npm'), []];
      } catch { /* next PATH entry */ }
    }
  }
  if (process.platform !== 'win32') return ['npm', []];
  throw new SetupError('Node.js and npm are needed. Install Node.js, then open AgentWorks again.');
}
function managedEntry(sdk) {
  const commands = sdk.provider === 'claude-code' ? ['claude'] : ['cursor-agent', 'agent'];
  const extensions = process.platform === 'win32' ? ['', '.cmd', '.exe'] : [''];
  for (const dir of (process.env.PATH || process.env.Path || '').split(path.delimiter)) {
    if (!commands.some(name => extensions.some(extension => fs.existsSync(path.join(dir, name + extension))))) continue;
    const root = process.platform === 'win32' ? path.join(dir, 'node_modules', sdk.package) : path.resolve(dir, '..', 'lib', 'node_modules', sdk.package);
    const entry = path.join(root, sdk.entry);
    return healthy(sdk, entry, path.join(root, 'package.json')) ? entry : '';
  }
  return '';
}
function cleanStagingDirs(modulesDir, pkgName) {
  // A killed npm install can leave dot-prefixed temp directories that cause ENOTEMPTY on retry.
  const parts = pkgName.split('/');
  const parent = parts.length === 2 ? path.join(modulesDir, parts[0]) : modulesDir;
  const base = parts[parts.length - 1];
  try {
    for (const entry of fs.readdirSync(parent)) {
      if (entry.startsWith(`.${base}-`)) {
        fs.rmSync(path.join(parent, entry), { recursive: true, force: true });
      }
    }
  } catch { /* parent may not exist yet */ }
}
function main(args) {
  const option = name => { const i = args.indexOf(name); return i < 0 ? '' : args[i + 1] || ''; };
  const prefix = option('--prefix');
  const provider = option('--provider');
  if (!path.isAbsolute(prefix) || (provider && !sdks.some(s => s.provider === provider))) throw new Error('Invalid SDK setup destination.');
  const modules = path.join(prefix, process.platform === 'win32' ? '' : 'lib', 'node_modules');
  const result = {
    entries: {},
    sources: {},
    ready: [],
    errors: [],
    node: process.execPath,
    npm: 'not needed',
    reason: '',
    npm_exit_code: null,
    npm_signal: '',
    bun: '',
  };
  let npm, globalRoot;
  const runNpm = (npmArgs, timeoutMs) => {
    npm ||= npmCommand();
    result.npm = npm[1][0] || npm[0];
    return spawnSync(npm[0], [...npm[1], ...npmArgs], { encoding: 'utf8', timeout: timeoutMs, windowsHide: true });
  };
  for (const sdk of sdks.filter(s => !provider || s.provider === provider)) {
    try {
      let entry = process.env[sdk.variable];
      let source = '';
      if (entry) {
        entry = path.resolve(entry);
        if (!healthy(sdk, entry)) {
          result.reason = 'override_invalid';
          throw new SetupError('The configured component could not be loaded.');
        }
        source = 'override';
      } else {
        const root = path.join(modules, sdk.package);
        entry = path.join(root, sdk.entry);
        let found = !args.includes('--force') && healthy(sdk, entry, path.join(root, 'package.json'));
        if (found) source = 'prefix';
        if (!found && args.includes('--prefer-global') && !args.includes('--force')) {
          const managed = managedEntry(sdk);
          if (managed) { entry = managed; found = true; source = 'managed'; }
        }
        if (!found && args.includes('--prefer-global') && !args.includes('--force')) {
          if (globalRoot === undefined) {
            const probe = runNpm(['root', '--global'], 30000);
            globalRoot = probe.status === 0 ? probe.stdout.trim() : '';
          }
          if (globalRoot) {
            const globalPackage = path.join(globalRoot, sdk.package);
            const globalEntry = path.join(globalPackage, sdk.entry);
            if (healthy(sdk, globalEntry, path.join(globalPackage, 'package.json'))) {
              entry = globalEntry;
              found = true;
              source = 'global';
            }
          }
        }
        if (!found) {
          if (args.includes('--check-only')) {
            result.reason = 'check_only_missing';
            throw new SetupError('A required component is missing. Update the app and try again.');
          }
          cleanStagingDirs(modules, sdk.package);
          const install = runNpm(['install', '--global', '--prefix', prefix, '--include=optional', '--no-audit', '--no-fund',
            '--allow-scripts=@anthropic-ai/claude-agent-sdk,@anthropic-ai/claude-code,esbuild', `${sdk.package}@${sdk.version}`], 600000);
          const ready = healthy(sdk, entry, path.join(root, 'package.json'));
          if (install.error && install.error.code === 'ETIMEDOUT') {
            if (!ready) {
              result.reason = 'npm_timeout';
              result.npm_signal = install.signal || '';
              throw new SetupError('Still being set up. Try again in a minute.');
            }
          } else if (install.status !== 0) {
            result.reason = 'npm_exit';
            result.npm_exit_code = install.status;
            result.npm_signal = install.signal || '';
            throw new SetupError('Setup could not finish. Check your internet connection and try again.');
          } else if (!ready) {
            result.reason = 'probe_failed';
            throw new SetupError('Setup could not finish. Check your internet connection and try again.');
          }
          source = 'installed';
        }
      }
      result.entries[sdk.variable] = entry;
      result.sources[sdk.provider] = source;
      result.ready.push(sdk.label);
      // The SDK can be global, managed or overridden. Bun always belongs to
      // the app prefix; never install beside a third-party SDK.
      if (sdk.provider === 'claude-code' && (process.platform === 'darwin' || process.platform === 'linux') && !args.includes('--check-only')) {
        try {
          const bunBin = path.join(prefix, 'bin', 'bun');
          const bunReady = () => spawnSync(bunBin, ['--version'], { encoding: 'utf8', timeout: 15000 }).stdout?.trim() === bun.version;
          if (!args.includes('--force') && bunReady()) result.bun = 'present';
          else {
            cleanStagingDirs(modules, bun.package);
            runNpm(['install', '--global', '--prefix', prefix, '--include=optional', '--no-audit', '--no-fund', '--allow-scripts=bun', `${bun.package}@${bun.version}`], 180000);
            result.bun = bunReady() ? 'installed' : 'failed';
          }
        } catch { result.bun = 'failed'; } // Only the optional link needs Bun.
      }
    } catch (error) {
      if (!result.reason) result.reason = error instanceof SetupError ? 'setup_error' : 'unexpected_error';
      // npm output may contain proxy credentials. Never print it or a stack.
      result.errors.push(`${sdk.label}: ${error instanceof SetupError ? error.message : 'Setup could not finish. Update the app and try again.'}`);
    }
  }
  console.log(JSON.stringify(result));
  process.exitCode = result.errors.length ? 1 : 0;
}
if (require.main === module) {
  try { main(process.argv.slice(2)); }
  catch { console.error('AI component setup could not start. Update AgentWorks and try again.'); process.exitCode = 1; }
}
