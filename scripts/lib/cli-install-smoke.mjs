import crypto from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';

export const DEFAULT_PROVIDERS = ['codex-cli', 'claude-code', 'pi-cli'];

export const VALID_SCENARIOS = new Set([
  'mac-pkg-node',
  'mac-no-node',
  'mac-homebrew-node',
  'linux-no-node',
  'windows-clean',
]);

export function parseSmokeCliArgs(argv) {
  const out = {
    agentServer: '',
    scenario: '',
    providers: [...DEFAULT_PROVIDERS],
    startupTimeoutMs: 90_000,
    installTimeoutMs: 360_000,
    managedNodeTimeoutMs: 180_000,
  };

  for (let i = 0; i < argv.length; i += 1) {
    const raw = argv[i];
    const eq = raw.indexOf('=');
    const flag = eq > 0 ? raw.slice(0, eq) : raw;
    const val = eq > 0 ? raw.slice(eq + 1) : (argv[++i] || '');

    switch (flag) {
      case '--agent-server':
        out.agentServer = val;
        break;
      case '--scenario':
        out.scenario = val;
        break;
      case '--providers':
        out.providers = val
          .split(',')
          .map((s) => s.trim())
          .filter(Boolean);
        break;
      case '--startup-timeout-ms':
        out.startupTimeoutMs = Number(val);
        break;
      case '--install-timeout-ms':
        out.installTimeoutMs = Number(val);
        break;
      case '--managed-node-timeout-ms':
        out.managedNodeTimeoutMs = Number(val);
        break;
      default:
        throw new Error(`Unknown argument: ${raw}`);
    }
  }

  if (!out.agentServer) {
    throw new Error('Missing required argument: --agent-server');
  }
  if (!VALID_SCENARIOS.has(out.scenario)) {
    throw new Error(
      `Invalid --scenario ${JSON.stringify(out.scenario)}; expected one of: ${[...VALID_SCENARIOS].join(', ')}`,
    );
  }
  if (out.providers.length === 0) {
    throw new Error('--providers must contain at least one provider ID');
  }
  for (const key of ['startupTimeoutMs', 'installTimeoutMs', 'managedNodeTimeoutMs']) {
    if (!Number.isFinite(out[key]) || out[key] <= 0) {
      throw new Error(`Invalid timeout ${key}=${out[key]}`);
    }
  }
  return out;
}

function normalizeDir(dir, platform) {
  const trimmed = String(dir || '').trim();
  if (!trimmed) return '';
  if (platform === 'win32') {
    return path.win32.normalize(trimmed).replace(/[\\/]+$/, '').toLowerCase();
  }
  return path.posix.normalize(trimmed).replace(/\/+$/, '');
}

export function stripPathEntries(pathValue, excludedDirs, platform = process.platform) {
  const sep = platform === 'win32' ? ';' : ':';
  const excluded = new Set(excludedDirs.map((d) => normalizeDir(d, platform)).filter(Boolean));
  return String(pathValue || '')
    .split(sep)
    .filter((entry) => {
      const norm = normalizeDir(entry, platform);
      return Boolean(norm) && !excluded.has(norm);
    })
    .join(sep);
}

export function getEnvCaseInsensitive(env, name) {
  const upper = name.toUpperCase();
  for (const [k, v] of Object.entries(env || {})) {
    if (k.toUpperCase() === upper) return v;
  }
  return undefined;
}

export function deleteEnvCaseInsensitive(env, name) {
  const upper = name.toUpperCase();
  for (const k of Object.keys(env)) {
    if (k.toUpperCase() === upper) {
      delete env[k];
    }
  }
}

export function setEnvCaseInsensitive(env, name, value) {
  deleteEnvCaseInsensitive(env, name);
  env[name] = value;
}

export function buildAgentServerEnv({
  scenario,
  baseEnv,
  userDataDir,
  stateRoot,
  docsDir,
  logFile,
  port,
  workspaceUrl = '',
  workspaceApiToken = '',
  homeDir,
  platform = process.platform,
  authSecret = crypto.randomBytes(32).toString('hex'),
}) {
  const env = { ...baseEnv };
  // Never let a CI runner's global NPM_CONFIG_PREFIX mask the host's real npm prefix.
  deleteEnvCaseInsensitive(env, 'NPM_CONFIG_PREFIX');
  deleteEnvCaseInsensitive(env, 'NODE_PATH');

  const currentPath = getEnvCaseInsensitive(env, 'PATH') || '';

  if (scenario === 'mac-pkg-node') {
    const stripped = stripPathEntries(
      currentPath,
      [
        path.posix.join(homeDir, '.local', 'bin'),
        '/opt/homebrew/bin',
        '/opt/homebrew/sbin',
      ],
      'darwin',
    );
    const baseParts = stripped ? stripped.split(':') : [];
    const ordered = ['/usr/local/bin', ...baseParts.filter((p) => p !== '/usr/local/bin')];
    setEnvCaseInsensitive(env, 'PATH', ordered.join(':'));
  } else if (scenario === 'mac-no-node') {
    deleteEnvCaseInsensitive(env, 'NVM_DIR');
    deleteEnvCaseInsensitive(env, 'NVM_BIN');
    setEnvCaseInsensitive(env, 'PATH', '/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin');
  } else if (scenario === 'mac-homebrew-node') {
    const stripped = stripPathEntries(
      currentPath,
      [path.posix.join(homeDir, '.local', 'bin')],
      'darwin',
    );
    const baseParts = stripped ? stripped.split(':') : [];
    const ordered = ['/opt/homebrew/bin', ...baseParts.filter((p) => p !== '/opt/homebrew/bin')];
    setEnvCaseInsensitive(env, 'PATH', ordered.join(':'));
  } else if (scenario === 'linux-no-node') {
    deleteEnvCaseInsensitive(env, 'NVM_DIR');
    deleteEnvCaseInsensitive(env, 'NVM_BIN');
    setEnvCaseInsensitive(env, 'PATH', '/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin');
  } else if (scenario === 'windows-clean') {
    const appData = getEnvCaseInsensitive(env, 'APPDATA') || '';
    const localAppData = getEnvCaseInsensitive(env, 'LOCALAPPDATA') || '';
    const userProfile = getEnvCaseInsensitive(env, 'USERPROFILE') || homeDir || '';
    const excluded = ['C:\\npm\\prefix'];
    if (appData) excluded.push(path.win32.join(appData, 'npm'));
    if (localAppData) {
      excluded.push(
        path.win32.join(localAppData, 'Programs', 'OpenAI', 'Codex', 'bin'),
        path.win32.join(localAppData, 'agy', 'bin'),
        path.win32.join(localAppData, 'Programs', 'muse'),
        path.win32.join(localAppData, 'Programs', 'cursor-agent'),
      );
    }
    if (userProfile) {
      excluded.push(path.win32.join(userProfile, '.local', 'bin'));
    }
    setEnvCaseInsensitive(env, 'PATH', stripPathEntries(currentPath, excluded, 'win32'));
  }

  Object.assign(env, {
    AGENTWORKS_DEPLOYMENT_MODE: 'local',
    MULTI_USER_MODE: 'false',
    AUTH_SECRET: authSecret,
    RUNLOOP_USER_DATA_DIR: userDataDir,
    AGENTWORKS_STATE_ROOT: stateRoot,
    WORKSPACE_DOCS_PATH: docsDir,
    DOCS_DIR: docsDir,
    LOG_FILE: logFile,
    NATIVE_WORKSPACE: 'true',
    CLI_UPDATE_ENABLED: 'false',
    PUBLIC_URL: `http://127.0.0.1:${port}`,
    MCP_AGENT_SERVER_URL: `http://127.0.0.1:${port}`,
    ...(workspaceUrl ? { WORKSPACE_API_URL: workspaceUrl } : {}),
    ...(workspaceApiToken ? { WORKSPACE_API_TOKEN: workspaceApiToken } : {}),
  });

  if (platform === 'win32') {
    const finalPath = getEnvCaseInsensitive(env, 'PATH') || '';
    setEnvCaseInsensitive(env, 'PATH', finalPath);
  }
  return env;
}

export function expectedInstallMethod(provider) {
  return provider === 'pi-cli' ? 'npm' : 'vendor';
}

export function expectedMacNpmPrefixForScenario(scenario) {
  if (scenario === 'mac-pkg-node') {
    return { prefix: 'user', reason: 'global_not_writable' };
  }
  if (scenario === 'mac-homebrew-node') {
    return { prefix: 'global', reason: 'writable' };
  }
  return null;
}

export function parseNpmInstallLog(logText, provider) {
  const escapedProvider = provider.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  const re = new RegExp(
    `\\[PROVIDER_SETUP\\] event=npm_install provider=${escapedProvider} prefix=(\\S+) global="([^"]*)" reason=(\\S+)`,
    'g',
  );
  let last = null;
  for (const match of String(logText || '').matchAll(re)) {
    last = {
      prefix: match[1],
      global: match[2],
      reason: match[3],
      line: match[0],
    };
  }
  return last;
}

export function parseInstallEventLog(logText, provider) {
  const escapedProvider = provider.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  const re = new RegExp(
    `\\[PROVIDER_SETUP\\] event=install provider=${escapedProvider} os=(\\S+) method=(\\S+) ok=(true|false) reason=(\\S+)`,
    'g',
  );
  let last = null;
  for (const match of String(logText || '').matchAll(re)) {
    last = {
      os: match[1],
      method: match[2],
      ok: match[3] === 'true',
      reason: match[4],
      line: match[0],
    };
  }
  return last;
}

export function findInstalledCliBinary({ command, dirs, platform = process.platform }) {
  const candidates = platform === 'win32'
    ? [`${command}.exe`, `${command}.cmd`, `${command}.bat`, command]
    : [command];
  for (const dir of dirs) {
    if (!dir) continue;
    for (const name of candidates) {
      const full = path.join(dir, name);
      try {
        const st = fs.statSync(full);
        if (!st.isFile()) continue;
        if (platform !== 'win32' && process.platform !== 'win32' && (st.mode & 0o111) === 0) continue;
        return full;
      } catch {
        // continue
      }
    }
  }
  return '';
}

export function smokeOsLabel(platform = process.platform) {
  if (platform === 'darwin') return 'darwin';
  if (platform === 'win32') return 'windows';
  return 'linux';
}

export function formatSmokeResult({ provider, os, scenario, ok, reason, extra = {} }) {
  const parts = [
    '[SMOKE] cli_install',
    `provider=${provider}`,
    `os=${os}`,
    `scenario=${scenario}`,
    `ok=${Boolean(ok)}`,
    `reason=${reason}`,
  ];
  for (const [key, value] of Object.entries(extra)) {
    if (value === undefined || value === null || value === '') continue;
    const str = String(value);
    parts.push(`${key}=${/\s/.test(str) ? JSON.stringify(str) : str}`);
  }
  return parts.join(' ');
}
