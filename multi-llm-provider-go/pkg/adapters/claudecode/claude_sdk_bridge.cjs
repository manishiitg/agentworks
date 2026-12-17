// Thin transport for the official Anthropic Agent SDK. Policy and accounting stay in Go.
const { createInterface } = require('node:readline');
const { pathToFileURL } = require('node:url');
const { randomUUID } = require('node:crypto');
const { spawn } = require('node:child_process');
const { rmSync, writeFileSync, readdirSync, existsSync, statSync, openSync, readSync, closeSync } = require('node:fs');
const { isAbsolute, join, resolve } = require('node:path');
// Native user echoes may include image bytes. They stay inside the SDK's own
// conversation, never in the host event stream or its JSON/history buffers.
const emit = value => process.stdout.write(JSON.stringify(value, (key, entry) =>
  key === 'source' && entry?.type === 'base64' && typeof entry.data === 'string'
    ? { ...entry, data: '[native image omitted]' } : entry) + '\n');

// #3189: an attached PDF goes to Claude as a document block; every other native attachment is an image.
const nativeBlock = item => ({ type: item.mediaType === 'application/pdf' ? 'document' : 'image', source: { type: 'base64', media_type: item.mediaType, data: item.data } });
function sdkUserContent(request) {
  const images = request.images || [];
  // Exactly one host-admitted explicit skill. Claude expands a leading slash
  // in the final text block; other slash text remains that skill's arguments.
  // This requests native expansion, never reports it as executed.
  if (request.skill_name) {
    const text = `/${request.skill_name}${request.text ? '\n' + request.text : ''}`;
    if (!images.length) return text;
    return [...images.map(nativeBlock), { type: 'text', text }];
  }
  if (!images.length) return request.text;
  return [...(request.text ? [{ type: 'text', text: request.text }] : []),
    ...images.map(nativeBlock)];
}
function takeSDKContent(input) {
  const content = input.content;
  // Only the SDK consumer owns the yielded content; our waiting queue and
  // generator bookkeeping retain no image data after this delivery.
  input.content = undefined;
  return content;
}
let nativeErrorReported = false;
// The SDK warns that canUseTool is shadowed when a turn starts in Full access (bypassPermissions). The bridge keeps
// the callback on purpose: a later turn of the same kept session may switch to a mode that asks. The warning only
// reached the person inside unrelated error text (stderr), so it is dropped; other warnings pass through.
const emitWarningNative = process.emitWarning;
process.emitWarning = (warning, ...rest) => {
  const code = typeof rest[0] === 'object' ? rest[0]?.code : rest[1];
  if (code === 'CLAUDE_SDK_CAN_USE_TOOL_SHADOWED') return;
  return emitWarningNative.call(process, warning, ...rest);
};
// The tail of Claude Code's own stderr, for the host log when a run fails before any result (a start that
// exits at once otherwise leaves only "Error" to go on).
let nativeStderrTail = '';
const keepStderr = child => child?.stderr?.on('data', chunk => { nativeStderrTail = (nativeStderrTail + chunk).slice(-4000); });
// One line for the host log: never prompt text (the launch command carries the system prompt) or token-like values.
const failureLine = (text, limit) => String(text || '').replace(/(sk-ant-[\w-]+|[A-Za-z0-9_\-+/=]{40,})/g, '[redacted]')
  .split('\n').map(line => line.trim()).filter(Boolean).join(' | ').slice(-limit);
const deny = () => ({ behavior: 'deny', message: 'The request was cancelled. Use the chat or account setup to continue.' });

// Native Agent launches can be asynchronous without a run_in_background input.
// Track their real task bookends (including resumed runs), never prose/tool output.
function createHelperTracker(publish, includeShell = false) {
  const tools = new Map(), helpers = new Map(), shells = new Map(), helperTools = new Map();
  // nestedTools: Agent calls made inside a subagent. backgrounded: foreground calls already moved aside.
  // otherTools: top-level non-Bash/non-Agent foreground tools currently executing (e.g. MCP calls).
  const nestedTools = new Set(), backgrounded = new Set(), otherTools = new Set(), otherToolWaiters = new Set();
  const notifyOtherToolsClear = () => {
    if (otherTools.size > 0) return;
    for (const resolve of otherToolWaiters) resolve(true);
    otherToolWaiters.clear();
  };
  const isHelper = event => event.task_type === 'local_agent' || ['Agent', 'Task'].includes(tools.get(event.tool_use_id));
  const observe = event => {
    if (event.type === 'assistant') {
      for (const block of event.message?.content || []) {
        if (block.type === 'tool_use' && ['Agent', 'Task'].includes(block.name)) {
          tools.set(block.id, block.name);
          if (event.parent_tool_use_id) nestedTools.add(block.id);
          helperTools.set(block.id, { helper_type: typeof block.input?.subagent_type === 'string' ? block.input.subagent_type : '',
            helper_description: typeof block.input?.description === 'string' ? block.input.description : '',
            helper_mode: block.input?.run_in_background === true ? 'async' : 'foreground' });
        } else if (block.type === 'tool_use' && block.name === 'Bash') {
          if (!event.parent_tool_use_id) {
            shells.set(block.id, {
              command: typeof block.input?.command === 'string' ? block.input.command : '',
              description: typeof block.input?.description === 'string' ? block.input.description : '',
              mode: block.input?.run_in_background === true ? 'explicit' : '',
              done: false,
            });
          }
        } else if (block.type === 'tool_use' && !event.parent_tool_use_id && block.id &&
            !['AskUserQuestion', 'ExitPlanMode', 'EnterPlanMode'].includes(block.name)) {
          otherTools.add(block.id);
        }
      }
    }
    if (event.type === 'user' && Array.isArray(event.message?.content)) {
      const result = event.tool_use_result ?? event.toolUseResult;
      const timedOut = Boolean(result && Object.hasOwn(result, 'timedOutAfterMs'));
      for (const block of event.message.content) {
        if (block?.type !== 'tool_result') continue;
        if (otherTools.delete(block.tool_use_id)) notifyOtherToolsClear();
        const shell = shells.get(block.tool_use_id);
        if (shell) {
          shell.done = true;
          if (!shell.mode && timedOut) shell.mode = 'auto';
        }
      }
    }
    if (event.type === 'result') {
      for (const shell of shells.values()) shell.done = true;
      if (otherTools.size) { otherTools.clear(); notifyOtherToolsClear(); }
    }
    if (event.type !== 'system') return;
    const entries = event.subtype === 'background_tasks_changed' ? (event.tasks || []) :
      ['task_started', 'task_progress', 'task_notification'].includes(event.subtype) ? [event] : [];
    for (const entry of entries) {
      if (!entry.task_id || entry.ambient || entry.skip_transcript) continue;
      const previous = helpers.get(entry.task_id);
      if (previous?.run_id && entry.run_id && entry.run_id < previous.run_id) continue;
      const shell = shells.get(entry.tool_use_id || previous?.tool_use_id);
      if (!previous && !isHelper(entry) && !(includeShell && entry.task_type === 'local_bash' && shell?.mode)) continue;
      const helperInfo = helperTools.get(entry.tool_use_id || previous?.tool_use_id) || {};
      const usage = entry.usage;
      const measured = usage && Number.isSafeInteger(usage.total_tokens) && usage.total_tokens >= 0 ? { total_tokens: usage.total_tokens } : {};
      // Helpers report time in usage; a shell command's task_notification has its own duration_ms (SDK 0.3.334).
      const ran = usage?.duration_ms ?? entry.duration_ms;
      const duration = Number.isSafeInteger(ran) && ran >= 0 ? { duration_ms: ran } : {};
      if (event.subtype === 'task_progress') {
        if (previous?.state === 'started') {
          const updated = { ...previous, ...measured, ...duration, ...(typeof entry.description === 'string' && entry.description ? { current_step: entry.description } : {}), updated_at: Date.now() };
          helpers.set(entry.task_id, updated);
          publish({ type: 'sdk_helper', helper: { ...updated, state: 'progress' } });
        }
        continue;
      }
      const sameRun = previous && previous.run_id === (entry.run_id || '');
      const state = event.subtype === 'task_notification' ?
        ({ completed: 'finished', failed: 'failed', stopped: 'interrupted' }[entry.status]) : 'started';
      if (!state || (sameRun && previous.state !== 'started' && state === 'started')) continue;
      const helper = { ...(sameRun ? previous : {}), ...helperInfo, ...measured, ...duration,
        ...(shell?.mode ? { command: shell.command, background_mode: shell.mode } : {}),
        kind: (sameRun && previous.kind) || (isHelper(entry) ? 'helper' : 'background_command'), updated_at: Date.now(), task_id: entry.task_id, run_id: entry.run_id || '',
        tool_use_id: entry.tool_use_id || (sameRun ? previous.tool_use_id : '') || '',
        description: entry.description || (sameRun ? previous.description : '') || 'Helper agent',
        started_at: sameRun ? previous.started_at : Date.now(), state };
      helpers.set(entry.task_id, helper);
      if (!sameRun || previous.state !== state) publish({ type: 'sdk_helper', helper });
    }
  };
  // Top-level foreground subagents still running: a priority-now steer would cancel them (#3128).
  const foreground = () => [...helpers.values()].filter(helper => helper.state === 'started' && helper.kind === 'helper' &&
    helper.helper_mode === 'foreground' && helper.tool_use_id && !nestedTools.has(helper.tool_use_id) &&
    !backgrounded.has(helper.tool_use_id)).map(helper => helper.tool_use_id);
  // Top-level foreground Bash commands still running: moving them aside unblocks mid-turn steer (#7099).
  const foregroundCommands = () => [...shells.entries()]
    .filter(([id, shell]) => !shell.done && !shell.mode && !backgrounded.has(id))
    .map(([id]) => id);
  const markCommandBackgrounded = id => {
    backgrounded.add(id);
    const shell = shells.get(id);
    if (shell) {
      if (!shell.mode) shell.mode = 'backgrounded';
      shell.done = true;
    }
  };
  const unmarkCommandBackgrounded = id => {
    backgrounded.delete(id);
    const shell = shells.get(id);
    if (shell && shell.mode === 'backgrounded') {
      shell.mode = '';
      shell.done = false;
    }
  };
  const waitForOtherForegroundTools = (timeoutMs = 5000) => {
    if (otherTools.size === 0) return Promise.resolve(true);
    return new Promise(resolve => {
      const done = cleared => { clearTimeout(timer); otherToolWaiters.delete(done); resolve(cleared); };
      const timer = setTimeout(() => done(false), timeoutMs);
      otherToolWaiters.add(done);
    });
  };
  return { observe, foreground, foregroundCommands, markBackgrounded: id => backgrounded.add(id),
    markCommandBackgrounded, unmarkCommandBackgrounded,
    hasOtherForegroundTools: () => otherTools.size > 0, waitForOtherForegroundTools,
    running: () => [...helpers.values()].some(helper => helper.state === 'started' && helper.kind !== 'background_command') };
}

// Before a priority-now steer, ask the SDK to move each foreground subagent to
// the background so it survives the steer (as T3 Code does). Best effort and
// bounded: the steer goes in after timeoutMs whatever the SDK answered. Counts
// only; the host logs them.
async function moveForegroundHelpersAside(run, toolUseIds, timeoutMs = 5000) {
  const report = { moved: 0, unmatched: 0, failed: 0, timed_out: false };
  if (typeof run?.backgroundTasks !== 'function') return { ...report, failed: toolUseIds.length };
  let timer;
  const moves = Promise.allSettled(toolUseIds.map(id => Promise.resolve().then(() => run.backgroundTasks(id))
    .then(moved => { if (moved) report.moved++; else report.unmatched++; }, () => { report.failed++; })));
  const timeout = new Promise(resolve => { timer = setTimeout(() => { report.timed_out = true; resolve(); }, timeoutMs); });
  await Promise.race([moves, timeout]);
  clearTimeout(timer);
  return { ...report };
}

// Claude's ScheduleWakeup reports no task: its tool result is the only sign
// Claude will start a turn on its own later. Returns the pending wake's epoch
// ms (0: none or stopped) once a ScheduleWakeup call returns, else undefined.
// A hook that runs longer than `delayMs` shows as a step until it ends; quick hooks stay out of the chat.
// Claude sends hook_started/hook_response only with includeHookEvents (and always for SessionStart).
function createSlowHookTracker(emit, { delayMs = 3000, now = () => Date.now(), setTimer = setTimeout, clearTimer = clearTimeout } = {}) {
  const running = new Map();
  const describe = event => ({ hook_id: String(event.hook_id), hook_name: event.hook_name || '', hook_event: event.hook_event || '' });
  return {
    observe(event) {
      if (event?.type !== 'system' || !event.hook_id) return false;
      if (event.subtype === 'hook_started') {
        const entry = { ...describe(event), started: now(), shown: false };
        entry.timer = setTimer(() => { entry.shown = true; emit({ type: 'sdk_hook', hook_phase: 'start', ...describe(entry) }); }, delayMs);
        running.set(entry.hook_id, entry);
        return true;
      }
      if (event.subtype === 'hook_response') {
        const entry = running.get(String(event.hook_id));
        running.delete(String(event.hook_id));
        if (!entry) return true;
        clearTimer(entry.timer);
        if (entry.shown) {
          const failed = event.outcome === 'error';
          emit({ type: 'sdk_hook', hook_phase: 'end', ...describe(entry), hook_outcome: event.outcome || 'success',
            hook_seconds: Math.round((now() - entry.started) / 1000),
            hook_error: failed ? String(event.stderr || event.output || '').trim().slice(-500) : '' });
        }
        return true;
      }
      return event.subtype === 'hook_progress';
    },
    // A turn that ends (or is stopped) closes any hook still shown.
    close(outcome = 'cancelled') {
      for (const entry of running.values()) {
        clearTimer(entry.timer);
        if (entry.shown) emit({ type: 'sdk_hook', hook_phase: 'end', ...describe(entry), hook_outcome: outcome, hook_seconds: Math.round((now() - entry.started) / 1000), hook_error: '' });
      }
      running.clear();
    },
  };
}

function createScheduledWakeTracker() {
  const calls = new Set();
  return event => {
    if (event.parent_tool_use_id) return undefined;
    if (event.type === 'assistant') {
      for (const block of event.message?.content || []) if (block?.type === 'tool_use' && block.name === 'ScheduleWakeup') calls.add(block.id);
      return undefined;
    }
    if (event.type !== 'user' || !Array.isArray(event.message?.content)) return undefined;
    const returned = event.message.content.filter(block => block?.type === 'tool_result' && calls.delete(block.tool_use_id));
    if (!returned.length) return undefined;
    const result = event.tool_use_result ?? event.toolUseResult;
    const at = returned.length === 1 && !returned[0].is_error && result && typeof result.scheduledFor === 'number' ? result.scheduledFor : 0;
    return at > 0 ? at : 0;
  };
}

// Live output of Claude's own background shell commands (#3131). The SDK
// withholds such a command's output until Claude reads it; the command writes
// it to its task output file, which the bridge follows while the task runs and
// reports in bounded chunks: at most one per poll, holding the newest
// TASK_OUTPUT_CHUNK_MAX bytes. Best effort: Claude's file layout is private, so
// a file that cannot be found only means no live output; the final result is
// still Claude's own.
const TASK_OUTPUT_POLL_MS = 1000, TASK_OUTPUT_READ_MAX = 64 * 1024, TASK_OUTPUT_CHUNK_MAX = 8 * 1024;
const TASK_OUTPUT_MAX_TAILS = 16, TASK_OUTPUT_LOCATE_TRIES = 30;
function taskOutputPathFromResult(text) {
  const match = /Output is being written to:?\s*(\S+\.output)/.exec(typeof text === 'string' ? text : '');
  return match ? match[1] : '';
}
function toolResultText(content) {
  if (typeof content === 'string') return content;
  return Array.isArray(content) ? content.map(block => typeof block?.text === 'string' ? block.text : '').join('\n') : '';
}
// Claude Code's per-user temp folder (as T3 Code finds it): CLAUDE_CODE_TMPDIR,
// else /tmp on macOS and the usual temp variables elsewhere.
function claudeTaskOutputRoot(env = process.env, platform = process.platform) {
  const uid = process.getuid?.();
  if (uid === undefined) return '';
  const fallback = platform === 'darwin' ? '/tmp' : env.TMPDIR || env.TMP || env.TEMP || '/tmp';
  return resolve(process.cwd(), env.CLAUDE_CODE_TMPDIR?.trim() || fallback, `claude-${uid}`);
}
function locateTaskOutput(root, sessionId, taskId) {
  if (!root || !sessionId || !taskId || /[\\/]/.test(sessionId + taskId)) return '';
  let projects = [];
  try { projects = readdirSync(root); } catch { return ''; }
  for (const project of projects) {
    const candidate = join(root, project, sessionId, 'tasks', `${taskId}.output`);
    if (existsSync(candidate)) return candidate;
  }
  return '';
}
function createTaskOutputTail(publish, { pollMs = TASK_OUTPUT_POLL_MS, root = claudeTaskOutputRoot() } = {}) {
  const shells = new Set(), paths = new Map(), taskTool = new Map(), tails = new Map();
  let sessionId = '';
  const send = (tail, text, extra = {}) => publish({ type: 'sdk_task_output', task_output: { task_id: tail.taskId, tool_use_id: tail.toolId, text, ...(tail.dropped ? { dropped: true } : {}), ...extra } });
  const read = tail => {
    if (!tail.path) {
      tail.path = paths.get(tail.toolId) || locateTaskOutput(root, sessionId, tail.taskId);
      if (!tail.path) return '';
    }
    let size;
    try { size = statSync(tail.path).size; } catch { return ''; }
    if (size < tail.offset) { tail.offset = 0; tail.decoder = new TextDecoder(); }
    if (size === tail.offset) return '';
    const start = size - tail.offset > TASK_OUTPUT_READ_MAX ? size - TASK_OUTPUT_READ_MAX : tail.offset;
    const bytes = Buffer.alloc(size - start);
    let fd;
    try { fd = openSync(tail.path, 'r'); readSync(fd, bytes, 0, bytes.length, start); } catch { return ''; } finally { if (fd !== undefined) closeSync(fd); }
    let first = 0;
    if (start > tail.offset) {
      // Skipped output: start on a whole character and say so.
      tail.dropped = true; tail.decoder = new TextDecoder();
      while (first < bytes.length && (bytes[first] & 0xc0) === 0x80) first++;
    }
    tail.offset = size;
    return tail.decoder.decode(bytes.subarray(first), { stream: true });
  };
  const flush = (tail, text) => {
    if (Buffer.byteLength(text) > TASK_OUTPUT_CHUNK_MAX) {
      const buffer = Buffer.from(text);
      let cut = buffer.length - TASK_OUTPUT_CHUNK_MAX;
      while (cut < buffer.length && (buffer[cut] & 0xc0) === 0x80) cut++;
      text = buffer.subarray(cut).toString(); tail.dropped = true;
    }
    if (text) { send(tail, text); tail.dropped = false; }
  };
  const poll = tail => {
    if (!tail.path && ++tail.tries > TASK_OUTPUT_LOCATE_TRIES) { clearInterval(tail.timer); tail.timer = undefined; return; }
    flush(tail, read(tail));
  };
  const start = (taskId, toolId) => {
    if (!taskId || !toolId || tails.has(taskId) || tails.size >= TASK_OUTPUT_MAX_TAILS) return;
    const tail = { taskId, toolId, path: paths.get(toolId) || '', offset: 0, tries: 0, dropped: false, decoder: new TextDecoder() };
    tail.timer = setInterval(() => poll(tail), pollMs);
    tail.timer.unref?.();
    tails.set(taskId, tail);
    // The host learns at once that this command runs on its own and can be stopped.
    send(tail, '');
  };
  const finish = (taskId, outputFile) => {
    const tail = tails.get(taskId);
    if (!tail) return;
    tails.delete(taskId);
    clearInterval(tail.timer);
    if (!tail.path && typeof outputFile === 'string') tail.path = outputFile;
    flush(tail, read(tail) + tail.decoder.decode());
    send(tail, '', { done: true });
  };
  const observe = event => {
    if (typeof event.session_id === 'string' && event.session_id) sessionId = event.session_id;
    if (event.type === 'assistant' && !event.parent_tool_use_id) {
      for (const block of event.message?.content || []) {
        if (block?.type === 'tool_use' && block.name === 'Bash' && block.input?.run_in_background === true) shells.add(block.id);
      }
    }
    if (event.type === 'user' && Array.isArray(event.message?.content)) {
      const result = event.tool_use_result ?? event.toolUseResult;
      for (const block of event.message.content) {
        if (block?.type !== 'tool_result' || !shells.has(block.tool_use_id)) continue;
        const path = taskOutputPathFromResult(toolResultText(block.content));
        if (path) paths.set(block.tool_use_id, path);
        const taskId = typeof result?.backgroundTaskId === 'string' ? result.backgroundTaskId : '';
        if (taskId) { taskTool.set(taskId, block.tool_use_id); start(taskId, block.tool_use_id); }
        for (const tail of tails.values()) if (tail.toolId === block.tool_use_id && !tail.path && path) tail.path = path;
      }
    }
    if (event.type !== 'system') return;
    if (event.subtype === 'task_started' && shells.has(event.tool_use_id)) {
      taskTool.set(event.task_id, event.tool_use_id);
      start(event.task_id, event.tool_use_id);
    }
    if (event.subtype === 'background_tasks_changed') {
      for (const task of event.tasks || []) if (shells.has(task.tool_use_id)) start(task.task_id, task.tool_use_id);
    }
    if (event.subtype === 'task_notification') finish(event.task_id, event.output_file);
  };
  const close = () => { for (const tail of tails.values()) clearInterval(tail.timer); tails.clear(); };
  return { observe, close, trackShell: id => { if (id) shells.add(id); }, untrackShell: id => { shells.delete(id); }, running: () => [...tails.keys()] };
}

// Await each native acknowledgement before the next user input can be yielded.
// Patch only our effort key; prompt-suggestion eligibility belongs to its own control.
function sdkReportedPermissionMode(event) {
  return event?.type === 'system' && (event.subtype === 'status' || event.subtype === 'init') && typeof event.permissionMode === 'string' ? event.permissionMode : '';
}

// The mode an approved ExitPlanMode returns to, or '' when nothing changes.
function exitPlanMode(tool, result, mode) {
  return tool === 'ExitPlanMode' && result?.behavior === 'allow' && mode && mode !== 'plan' ? mode : '';
}

async function applySDKTurnSettings(run, current, wanted) {
  if (!wanted) return [];
  const changed = [];
  for (const [key, method] of [['model', 'setModel'], ['permission_mode', 'setPermissionMode']]) {
    if (wanted[key] !== current[key]) {
      if (typeof run?.[method] !== 'function') throw new Error('unsupported_turn_setting');
      const asked = wanted[key] || (key === 'model' ? undefined : 'default');
      let reply;
      try { reply = await run[method](asked); }
      catch (error) {
        // Settings that block a mode (a company's disableAutoMode, say) refuse the switch: say why.
        if (key === 'permission_mode') error.refusedMode = String(error?.message || 'refused');
        throw error;
      }
      // Agent SDK 0.3.332+ answers setPermissionMode with the mode now in effect,
      // which differs when settings (for example a company's) refuse the one asked for.
      current[key] = key === 'permission_mode' && typeof reply?.mode === 'string' && reply.mode ? reply.mode : wanted[key];
      changed.push(key);
    }
  }
  const effort = wanted.effort || null;
  if (effort !== current.effort) {
    if (typeof run?.applyFlagSettings !== 'function') throw new Error('unsupported_turn_setting');
    await run.applyFlagSettings({ effortLevel: effort });
    current.effort = effort;
    changed.push("effort");
  }
  return changed;
}

// claude.ai link (#8241): the chat shows on claude.ai and the Claude app. Go sets AGENTWORKS_CLAUDE_AI_LINK (this
// chat's state file) only for a chat on the person's own claude.ai login; this bridge starts the Bun helper and maps
// the chat both ways. A link problem is logged and never stops the chat.
const claudeAILinkKeychainName = configDir => configDir
  ? `Claude Code-credentials-${require('node:crypto').createHash('sha256').update(configDir).digest('hex').slice(0, 8)}`
  : 'Claude Code-credentials';
// The chat's own claude.ai login: its CLAUDE_CONFIG_DIR credentials file, else the macOS Keychain item Claude Code
// keeps. On a Linux server Claude Code keeps the default login in ~/.claude/.credentials.json (owner, 16 Dec: the link
// runs on online servers too). Only the access token is used; it goes to the helper on stdin and nowhere else.
function readClaudeAILoginToken(env, { readFile = require('node:fs').readFileSync, execFile = require('node:child_process').execFile, platform = process.platform } = {}) {
  const parse = raw => { try { return JSON.parse(raw)?.claudeAiOauth?.accessToken || ''; } catch { return ''; } };
  const fromFile = dir => { try { return parse(readFile(join(dir, '.credentials.json'), 'utf8')); } catch { return ''; } };
  const configDir = env.CLAUDE_CONFIG_DIR || '';
  if (configDir) { const token = fromFile(configDir); if (token) return Promise.resolve(token); }
  if (platform !== 'darwin') return Promise.resolve(configDir ? '' : fromFile(join(env.HOME || require('node:os').homedir(), '.claude')));
  return new Promise(done => execFile('security', ['find-generic-password', '-s', claudeAILinkKeychainName(configDir), '-w'],
    { timeout: 5000, encoding: 'utf8' }, (error, stdout) => done(error ? '' : parse(stdout))));
}
// Bun from the coding SDK install (<prefix>/bin/bun beside <prefix>/lib/node_modules/...), else Bun on PATH.
function findBun(sdkEntry, env, exists = existsSync) {
  const runtime = env.AGENTWORKS_CLAUDE_BUN;
  if (runtime && isAbsolute(runtime) && exists(runtime)) return runtime;
  const prefix = resolve(sdkEntry, '..', '..', '..', '..', '..');
  const bundled = join(prefix, 'bin', 'bun');
  if (exists(bundled)) return bundled;
  for (const dir of String(env.PATH || '').split(':').filter(Boolean)) { const candidate = join(dir, 'bun'); if (exists(candidate)) return candidate; }
  return '';
}
// Why a chat may not link even though Go turned it on: it runs on an API key or through a proxy, not the login.
function claudeAILinkRefusal(env) {
  if (env.ANTHROPIC_API_KEY || env.ANTHROPIC_AUTH_TOKEN) return 'api_key';
  if (env.ANTHROPIC_BASE_URL || env.CLAUDE_CODE_USE_BEDROCK || env.CLAUDE_CODE_USE_VERTEX) return 'proxy';
  if (env.CLAUDE_CODE_OAUTH_TOKEN) return 'shared_org';
  return '';
}
// A permission answer from claude.ai, as the SDK's canUseTool result.
function claudeAIPermissionResult(response, input) {
  const answer = response?.response;
  if (response?.subtype === 'success' && answer?.behavior === 'allow') return { behavior: 'allow', updatedInput: answer.updatedInput ?? input };
  return { behavior: 'deny', message: answer?.message || 'Declined on claude.ai.' };
}
// Strip AgentWorks' internal per-turn prompt framing ([AGENTWORKS SESSION]...[/AGENTWORKS SESSION],
// [USER MESSAGE], Files in context, and Turn context / Chat settings footers) before mirroring a user
// message to claude.ai, so claude.ai and the phone show only what the person actually wrote (#8241).
function sanitizeClaudeAIUserText(text) {
  if (typeof text !== 'string') return '';
  let s = text;
  // Leading wrappers come in any order (live 15 Dec: Instructions Changed, then [Current User Message], then the
  // session block), so strip them until none is left.
  const leading = [
    /^\s*\[AGENTWORKS CONVERSATION CONTINUITY\][\s\S]*?\[\/AGENTWORKS CONVERSATION CONTINUITY\]\s*/i,
    /^\s*\[AgentWorks Instructions Changed\][\s\S]*?(?=\[AGENTWORKS SESSION\]|\[USER MESSAGE\]|\[Current User Message\])/i,
    /^\s*\[AGENTWORKS SESSION\][\s\S]*?\[\/AGENTWORKS SESSION\]\s*/i,
    /^\s*\[(?:USER MESSAGE|Current User Message)\]\s*/i,
  ];
  for (let before = ''; before !== s;) {
    before = s;
    for (const pattern of leading) s = s.replace(pattern, '');
  }
  s = s.replace(/\n*(?:📁\s*Files in context:[^\n]*\n*)*⚙️\s*(?:Chat settings|Turn context):[\s\S]*$/i, '');
  s = s.replace(/\n*📁\s*Files in context:[^\n]*$/i, '');
  return attributeClaudeAIUserText(s.trim());
}
// Messages from a paired teammate, a teammate's ask or another agent arrive wrapped in instructions for the model.
// On claude.ai show who sent it and what they wrote, not the instructions. Plain text: claude.ai does not render
// Markdown in user bubbles (#8241).
function attributeClaudeAIUserText(s) {
  const between = text => {
    const m = /<<<BEGIN>>>\n?([\s\S]*?)\n?<<<END>>>/.exec(text);
    return m ? m[1].trim() : text.trim();
  };
  // AgentWorks' own "plan not done" nudge (agent_continue_plan.go) is not something the person typed: show it as
  // AgentWorks' note with its open steps, without the instructions to the model.
  if (s.startsWith('[AGENT_CONTINUE]')) {
    const steps = s.replace(/^\[AGENT_CONTINUE\]\s*/, '').replace(/\n\nContinue with them\.[\s\S]*$/, '').trim();
    return `AgentWorks: ${steps.charAt(0).toLowerCase()}${steps.slice(1)}`;
  }
  let m = /^\[Teammate message from (.+?) in your shared chat[^\]\n]*\]\s*/.exec(s);
  if (m) return `${m[1]}: ${s.slice(m[0].length).trim()}`;
  m = /^\[(.+?) is asking, not [^\]\n]*\]/.exec(s);
  if (m && s.includes('<<<BEGIN>>>')) return `${m[1]}: ${between(s)}`;
  m = /^\[Agent message from ([^\s.,]+)[\s\S]*?\]\n\n/.exec(s);
  if (m) return `Message from agent ${m[1]}: ${between(s.slice(m[0].length))}`;
  return s;
}
// AgentWorks renders a reply's trailing ```next block as a question card; claude.ai shows it as raw JSON.
// Mirror it as the plain question with its answers as a list, or drop it when it is not readable JSON (#8241).
function claudeAIAssistantText(text) {
  return text.replace(/\n*```next[ \t]*\n([\s\S]*?)\n```[ \t]*(?=\n|$)/g, (_, body) => {
    let card;
    try { card = JSON.parse(body.trim()); } catch { return ''; }
    const question = typeof card?.question === 'string' ? card.question.trim() : '';
    const answers = (Array.isArray(card?.options) ? card.options : [])
      .map(option => (typeof option === 'string' ? option : option?.label || ''))
      .filter(Boolean);
    if (!question) return '';
    return `\n\n**${question}**${answers.map(answer => `\n- ${answer}`).join('')}`;
  }).replace(/\n*```next[ \t]*\n(?![\s\S]*\n```)[\s\S]*$/, '').trimEnd(); // a reply cut off inside its card
}
// The chat's earlier messages for a claude.ai session created for a chat that already has history (#8241): the
// person's messages and Claude's text replies, cleaned like live ones, without tool calls, results or images. The
// last `limit` messages only, and none already queued to go live.
function claudeAIHistory(messages, { limit = 30, skip = new Set() } = {}) {
  const out = [];
  for (const m of messages || []) {
    if (!m || m.parent_tool_use_id || (m.type !== 'user' && m.type !== 'assistant') || skip.has(m.uuid)) continue;
    const content = m.message?.content;
    let text = '';
    if (typeof content === 'string') text = content;
    else if (Array.isArray(content)) {
      if (content.some(block => block?.type === 'tool_result')) continue;
      text = content.filter(block => block?.type === 'text').map(block => block.text || '').join('\n');
    }
    if (!text.trim()) continue;
    const event = { type: m.type, uuid: m.uuid, session_id: m.session_id, parent_tool_use_id: null,
      message: { role: m.type, content: [{ type: 'text', text }] } };
    const cleaned = claudeAIOutbound(event);
    const kept = cleaned && claudeAIMessageText(cleaned.message?.content).text.trim();
    if (kept) out.push(cleaned);
  }
  return out.slice(-limit);
}
function claudeAILinkSavedSession(statePath, readFile = require('node:fs').readFileSync) {
  try { return String(JSON.parse(readFile(statePath, 'utf8')).session_id || ''); } catch { return ''; }
}
// What goes to claude.ai: SDK messages as the SDK sent them, without partial stream events, this bridge's own
// fields (sdk_*), or internal AgentWorks prompt wrappers on user bubbles. When SDK 0.3.347 omits `effort` on
// system/init even when launched with --effort, fill it from the chat's active effort so claude.ai sees it (#8241).
function claudeAIOutbound(event, { effort, permissionMode } = {}) {
  if (!event || event.type === 'stream_event' || event.type === 'prompt_suggestion' || event.type === 'rate_limit_event') return null;
  if (event.type === 'system' && event.subtype === 'thinking_tokens') return null; // dozens per turn, nothing to show
  const out = {};
  for (const [key, value] of Object.entries(event)) if (!key.startsWith('sdk_')) out[key] = value;
  if (out.type === 'system' && out.subtype === 'init' && out.effort == null && typeof effort === 'string' && effort) {
    out.effort = effort;
  }
  // claude.ai's footer shows the mode Claude reports; the bridge passes the mode the chat really runs in (#8241).
  if (out.type === 'system' && (out.subtype === 'init' || out.subtype === 'status') && typeof out.permissionMode === 'string' && typeof permissionMode === 'string' && permissionMode) {
    out.permissionMode = permissionMode;
  }
  if (out.type === 'assistant' && !out.parent_tool_use_id && Array.isArray(out.message?.content)) {
    out.message = { ...out.message, content: out.message.content.map(block => (
      block?.type === 'text' && typeof block.text === 'string' ? { ...block, text: claudeAIAssistantText(block.text) } : block
    )) };
  }
  if (out.type === 'user' && !out.parent_tool_use_id && out.message) {
    const content = out.message.content;
    if (typeof content === 'string') {
      const cleaned = sanitizeClaudeAIUserText(content);
      if (!cleaned) return null;
      out.message = { ...out.message, content: cleaned };
    } else if (Array.isArray(content)) {
      const nextBlocks = [];
      for (const block of content) {
        if (block?.type === 'text') {
          const cleaned = sanitizeClaudeAIUserText(block.text || '');
          if (cleaned) nextBlocks.push({ ...block, text: cleaned });
        } else if (block) {
          nextBlocks.push(block);
        }
      }
      if (!nextBlocks.length) return null;
      out.message = { ...out.message, content: nextBlocks };
    }
  }
  return out;
}
// The text of a user message's content (a string or text blocks) and how many images it carries.
function claudeAIMessageText(content) {
  if (typeof content === 'string') return { text: content, images: 0 };
  const blocks = Array.isArray(content) ? content : [];
  return { text: blocks.filter(block => block?.type === 'text').map(block => block.text || '').join('\n'), images: blocks.filter(block => block?.type === 'image').length };
}
// The standby writes what was typed on claude.ai beside the link state; the chat's own link reads it once.
function claudeAIRememberTyped(statePath, text, fs = require('node:fs')) {
  if (!statePath || !text) return;
  let saved = [];
  try { saved = JSON.parse(fs.readFileSync(`${statePath}.typed`, 'utf8')); } catch {}
  if (!Array.isArray(saved)) saved = [];
  saved.push(text);
  try { fs.writeFileSync(`${statePath}.typed`, JSON.stringify(saved.slice(-20)), { mode: 0o600 }); } catch {}
}
function claudeAITypedWhileStandby(statePath, fs = require('node:fs')) {
  if (!statePath) return [];
  try {
    const saved = JSON.parse(fs.readFileSync(`${statePath}.typed`, 'utf8'));
    fs.rmSync(`${statePath}.typed`, { force: true });
    return Array.isArray(saved) ? saved.filter(text => typeof text === 'string' && text.trim()).map(text => text.trim()) : [];
  } catch { return []; }
}
// Standby (#8241): keeps a linked chat reachable on claude.ai and in the Claude app while no Claude process runs for
// it (after a restart, or once the chat went idle). It holds the session only: a message typed there goes to the
// host, which starts the chat's turn like one typed in AgentWorks; the chat's own process then takes the session
// over and this one stops (closed reason=opened_elsewhere).
async function claudeAIStandby({ sdkEntry, statePath, cwd, title }) {
  const link = createClaudeAILink({ statePath, sdkEntry, env: process.env, cwd, standby: true,
    emitLog: record => emit({ type: 'sdk_link', link: { ...record, standby: true } }) });
  if (!link) return;
  const done = new Promise(resolve => link.on('exit', resolve));
  link.on('inbound', message => {
    if (message.kind === 'message') {
      const { text, images } = claudeAIMessageText(message.message?.content);
      if (!text.trim()) return;
      claudeAIRememberTyped(statePath, text.trim());
      emit({ type: 'sdk_link_inbound', link: { kind: 'message', text, images } });
    } else if (message.kind === 'set_model') {
      emit({ type: 'sdk_link_inbound', link: { kind: 'set_model', model: String(message.model || '') } });
    } else if (message.kind === 'rename') {
      const name = String(message.title || '').trim().slice(0, 80);
      if (name) emit({ type: 'sdk_link_inbound', link: { kind: 'rename', title: name } });
    }
  });
  process.stdin.on('end', () => void link.close('standby_stopped'));
  createInterface({ input: process.stdin }).on('line', line => {
    let request; try { request = JSON.parse(line); } catch { return; }
    if (request.type === 'title') link.title(request.title);
  });
  await link.start({ title, metadata: { dir: cwd } });
  link.state('idle');
  await done;
}
// Mirror Bridge (#8814): syncs a paired AgentWorks chat into a paired teammate's own claude.ai and Claude phone app.
// Never runs Claude locally: receives outbound transcript events from the AgentWorks host on stdin, and forwards
// inbound messages typed on the teammate's claude.ai back to the host for live pair_access enforcement.
async function claudeAIMirror({ sdkEntry, statePath, cwd, title }) {
  const link = createClaudeAILink({ statePath, sdkEntry, env: process.env, cwd, standby: false,
    emitLog: record => emit({ type: 'sdk_link', link: { ...record, mirror: true } }) });
  if (!link) return;
  const done = new Promise(resolve => link.on('exit', resolve));
  link.on('inbound', message => {
    if (message.kind === 'message') {
      const { text, images } = claudeAIMessageText(message.message?.content);
      if (!text.trim()) return;
      emit({ type: 'sdk_link_inbound', link: { kind: 'message', text, images } });
    }
  });
  process.stdin.on('end', () => void link.close('mirror_stopped'));
  createInterface({ input: process.stdin }).on('line', line => {
    let request; try { request = JSON.parse(line); } catch { return; }
    switch (request.type) {
      case 'write': {
        const role = request.role === 'user' ? 'user' : 'assistant';
        const text = String(request.text || '').trim();
        if (!text) break;
        const uuid = typeof request.uuid === 'string' && request.uuid ? request.uuid : `aw-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`;
        const content = role === 'user' ? text : [{ type: 'text', text }];
        link.message({ type: role, uuid, message: { role, content } });
        break;
      }
      case 'state':
        if (request.state === 'running' || request.state === 'idle') link.state(request.state);
        break;
      case 'result':
        link.result();
        break;
      case 'title':
        link.title(request.title);
        break;
      case 'close':
        void link.close(typeof request.reason === 'string' && request.reason ? request.reason : 'mirror_stopped');
        break;
    }
  });
  await link.start({ title, metadata: { dir: cwd } });
  link.state('idle');
  await done;
}
function createClaudeAILink({ statePath, sdkEntry, env, cwd, emitLog, standby = false, deps = {} }) {
  const spawnHelper = deps.spawn || spawn, readToken = deps.readToken || (() => readClaudeAILoginToken(env)), bunPath = deps.bun ?? findBun(sdkEntry, env);
  const log = (event, fields = {}) => emitLog({ event, ...fields });
  const off = reason => { log('disabled', { reason }); return null; };
  if (!statePath) return null;
  const refused = claudeAILinkRefusal(env);
  if (refused) return off(refused);
  if (!bunPath) return off('no_bun');
  const handlers = { permission: () => {}, interrupt: () => {}, inbound: () => {}, exit: () => {} };
  const pendingAsks = new Set();
  // A message typed on claude.ai comes back as this chat's prompt; claude.ai already shows it, so its echo is not
  // written again.
  const typedThere = [];
  const preStartQueue = [];
  let child, started = false, stopped = false, lastState = '';
  const write = value => {
    if (stopped) return;
    if (!child) {
      if (preStartQueue.length < 500) preStartQueue.push(value);
      return;
    }
    if (child.stdin.writable) child.stdin.write(JSON.stringify(value) + '\n');
  };
  const start = async ({ title, metadata, model, history }) => {
    if (started) return; started = true;
    const token = await readToken();
    if (stopped) return;
    if (!token) { stopped = true; preStartQueue.length = 0; return void off('no_token'); }
    // A chat linked for the first time gets its earlier messages, so the phone has the context (#8241).
    let backlog = [];
    if (history?.sessionId && !claudeAILinkSavedSession(statePath)) {
      try {
        const sdk = deps.sdk || await import(pathToFileURL(sdkEntry).href);
        const queued = new Set([...preStartQueue.map(item => item?.message?.uuid), history.skipUuid].filter(Boolean));
        backlog = claudeAIHistory(await sdk.getSessionMessages(history.sessionId, history.dir ? { dir: history.dir } : {}), { skip: queued });
        log('history', { messages: backlog.length });
      } catch (error) { log('history', { messages: 0, error: error?.name || 'Error' }); }
      if (stopped) return;
    }
    try {
      // Only what the helper needs: never the chat's secrets or other environment values.
      // The SDK's own debug trail (every claude.ai control request and its answer, including ones it handles itself)
      // goes to a private file beside the link state, not the server log: it can hold message text (#8241).
      const debugFile = statePath ? statePath.replace(/\.json$/, '') + '.debug.log' : '';
      if (debugFile) log('debug_log', { file: debugFile.split('/').pop() });
      child = spawnHelper(bunPath, [join(__dirname, 'claude_ai_link.mjs'), ...(debugFile ? [`--debug-file=${debugFile}`] : [])], { stdio: ['pipe', 'pipe', 'ignore'],
        env: { PATH: env.PATH || '', HOME: env.HOME || '', TMPDIR: env.TMPDIR || '' } });
    } catch (error) { stopped = true; preStartQueue.length = 0; return void off('helper_spawn'); }
    child.on('error', () => { if (!stopped) { stopped = true; log('helper_exit', { reason: 'spawn_error' }); } });
    child.on('exit', code => { if (!stopped) { stopped = true; log('helper_exit', { code: code ?? -1 }); } for (const id of pendingAsks) handlers.permission(id, null); pendingAsks.clear(); handlers.exit(); });
    createInterface({ input: child.stdout }).on('line', line => {
      let message; try { message = JSON.parse(line); } catch { return; }
      if (message.type === 'log') { const { type, event, ...fields } = message; log(event, fields); }
      else if (message.type === 'need_token') void readToken().then(fresh => write({ type: 'token', token: fresh }));
      else if (message.type === 'permission_response') { if (pendingAsks.delete(message.request_id)) handlers.permission(message.request_id, message.response); }
      else if (message.type === 'inbound') {
        log('inbound', { kind: message.kind, ...(message.source ? { source: message.source } : {}) });
        if (message.kind === 'interrupt') handlers.interrupt(message.source);
        else {
          if (message.kind === 'message') { const text = claudeAIMessageText(message.message?.content).text.trim(); if (text) { typedThere.push(text); if (typedThere.length > 20) typedThere.shift(); } }
          handlers.inbound(message);
        }
      }
      else if (message.type === 'stopped') { stopped = true; log('closed', { reason: message.reason, ...(message.sign_in ? { sign_in: true } : {}) }); }
    });
    write({ type: 'start', token, sdk_dir: resolve(sdkEntry, '..'), base_url: 'https://api.anthropic.com', state_path: statePath,
      title: title || 'AgentWorks chat', cwd, metadata, ...(model ? { model } : {}), ...(standby ? { standby: true } : {}), claude_code_version: env.CLAUDE_CODE_VERSION || '' });
    // Messages typed on claude.ai while the standby held the session come back as this chat's prompt: not echoed.
    if (!standby) {
      for (const text of claudeAITypedWhileStandby(statePath)) { typedThere.push(text); if (typedThere.length > 20) typedThere.shift(); }
    }
    for (const message of backlog) write({ type: 'write', message });
    // Flush events (including system/init and initial running state) queued while reading the login token.
    for (const queued of preStartQueue.splice(0)) write(queued);
  };
  return {
    start,
    on(name, handler) { handlers[name] = handler; },
    message(event, opts) {
      const out = claudeAIOutbound(event, opts);
      if (!out) return;
      if (out.type === 'user' && !out.parent_tool_use_id && typedThere.length) {
        const index = typedThere.indexOf(claudeAIMessageText(out.message?.content).text.trim());
        if (index >= 0) { typedThere.splice(index, 1); return; }
      }
      write({ type: 'write', message: out });
    },
    metadata(meta) { if (meta && typeof meta === 'object') write({ type: 'metadata', metadata: meta }); },
    // The chat was renamed in AgentWorks: claude.ai and the Claude app show the new name (#8241).
    title(name) {
      const clean = String(name || '').trim().slice(0, 80);
      if (!clean || !started) return;
      write({ type: 'title', title: clean });
    },
    state(state) { if (state !== lastState) { lastState = state; write({ type: 'state', state }); } },
    result() { write({ type: 'result' }); },
    ask(requestId, toolName, input, toolUseId) { pendingAsks.add(requestId); write({ type: 'permission', request_id: requestId, tool_name: toolName, input, tool_use_id: toolUseId }); },
    // The ask was answered in AgentWorks (or dropped): claude.ai's prompt goes away.
    cancel(requestId, by) { if (pendingAsks.delete(requestId)) { write({ type: 'permission_cancel', request_id: requestId }); if (by) log('approval_answered', { by }); } },
    close(reason = 'closed') {
      if (stopped) return Promise.resolve();
      if (!child) { stopped = true; preStartQueue.length = 0; return Promise.resolve(); }
      write({ type: 'close', reason });
      return new Promise(done => { const timer = setTimeout(done, 3000); child.once('exit', () => { clearTimeout(timer); done(); }); });
    },
  };
}

async function main() {
  const [sdkEntry, executable, ...argv] = process.argv.slice(2);
  const { query } = await import(pathToFileURL(sdkEntry).href);
  const options = {
    pathToClaudeCodeExecutable: executable,
    // Startup failures (terms to accept, a conversation to resume that is gone) end with a result
    // that names the reason instead of stderr alone.
    cwd: process.cwd(), // An action Auto-review could not check is refused, not run; the reply stands and the host adds a note,
    // instead of SDK 0.3.337's failed turn and thrown query that would end a kept session.
    env: { ...process.env, CLAUDE_CODE_STARTUP_FAILURE_RESULTS: '1', CLAUDE_CODE_DISABLE_UNCHECKED_ACTIONS_ERROR: '1', CLAUDE_CODE_DISABLE_ACCOUNT_DIALOG: '1' },
    // Where auto mode's safety check is not available, the action comes to canUseTool instead of being refused
    // (SDK 0.3.339). The host never allows on its own: a command or file change goes to the person as an approval
    // card, anything else, or an unattended turn, is denied. One answer covers that one action.
    askWhenAutoModeCannotCheck: true,
    includePartialMessages: true,
    // A host-authorized later turn may select bypass; current permissionMode still governs every call.
    allowDangerouslySkipPermissions: true,
    thinking: { type: 'adaptive', display: 'summarized' },
    // Match the CLI's normal Claude Code instructions and project skills.
    systemPrompt: { type: 'preset', preset: 'claude_code' },
    settingSources: ['user', 'project', 'local'],
    // Hook start/end, so a slow hook shows as a step instead of a turn that looks stuck.
    includeHookEvents: true,
    extraArgs: { 'replay-user-messages': null, 'thinking-display': 'summarized' },
  };
  // A confined chat: this bridge runs outside Landlock and every Claude Code
  // process the SDK starts is exec'd in place by the launcher, so it keeps its
  // own /proc entry (PLAT-872-51). The policy file goes in this bridge's
  // private folder, which no confined CLI can write; the launcher deletes it.
  const launch = process.env.AGENTWORKS_CLI_LAUNCH && JSON.parse(process.env.AGENTWORKS_CLI_LAUNCH);
  delete process.env.AGENTWORKS_CLI_LAUNCH;
  let nativeProcess;
  options.spawnClaudeCodeProcess = ({ command, args, cwd, env, signal }) => {
    if (launch) {
      const policy = join(__dirname, `policy-${randomUUID()}.json`);
      writeFileSync(policy, JSON.stringify(launch.policy), { mode: 0o600, flag: 'wx' });
      try {
        nativeProcess = spawn(launch.runner, ['--config', policy, '--', ...launch.env_args, command, ...args],
          { cwd, env, signal, stdio: ['pipe', 'pipe', 'pipe'] });
      } catch (error) { rmSync(policy, { force: true }); throw error; }
    } else nativeProcess = spawn(command, args, { cwd, env, signal, stdio: ['pipe', 'pipe', 'pipe'] });
    keepStderr(nativeProcess);
    return nativeProcess;
  };
  for (let i = 0; i < argv.length; i++) {
    const flag = argv[i];
    if (flag === '-p' || flag === '--verbose') continue;
    if (flag === '--output-format') { i++; continue; }
    if (flag === '--dangerously-skip-permissions') {
      options.permissionMode = 'bypassPermissions'; options.allowDangerouslySkipPermissions = true; continue;
    }
    if (flag === '--strict-mcp-config') { options.strictMcpConfig = true; continue; }
    const value = argv[++i];
    switch (flag) {
      case '--model': options.model = value; break;
      case '--effort': options.effort = value; break;
      case '--append-system-prompt': options.systemPrompt.append = value; break;
      case '--permission-mode': options.permissionMode = value; if (value === 'bypassPermissions') options.allowDangerouslySkipPermissions = true; break;
      case '--resume': options.resume = value; break;
      case '--session-id': options.sessionId = value; break;
      case '--tools': options.tools = value ? value.split(',') : []; break;
      case '--allowedTools': options.allowedTools = value.split(','); break;
      case '--disallowedTools': options.disallowedTools = [...(options.disallowedTools || []), ...value.split(',')]; break;
      case '--add-dir': (options.additionalDirectories ||= []).push(value); break;
      case '--settings': options.settings = value; break;
      case '--mcp-config': options.extraArgs['mcp-config'] = value; break;
      default: throw new Error(`Unsupported SDK launch flag ${flag}`);
    }
  }
  let run, wake, ended = false, keepWarm = false, linkCloseReason = 'closed';
  let link = null;
  let chatLinkTitle = String(process.env.AGENTWORKS_CLAUDE_AI_LINK_TITLE || '').trim().slice(0, 80);
  let lastLinkTitle = chatLinkTitle;
  const askInputs = new Map();
  const wireLink = instance => {
    if (!instance) return null;
    instance.on('permission', (id, response) => {
      const answer = permissions.get(id);
      if (!answer || !response) return;
      answer(claudeAIPermissionResult(response, askInputs.get(id)));
      emit({ type: 'sdk_permission_cancel', request_id: id });
      emit({ type: 'sdk_link', link: { event: 'approval_answered', by: 'claude_ai' } });
    });
    // A message typed on claude.ai goes to the host, which handles it like one typed in the app (a new turn, or a
    // steer while one runs). A task stopped from claude.ai's task list stops like one stopped from the chat.
    instance.on('inbound', message => {
      if (message.kind === 'message') {
        const { text, images } = claudeAIMessageText(message.message?.content);
        if (text.trim()) emit({ type: 'sdk_link_inbound', link: { kind: 'message', text, images } });
      } else if (message.kind === 'set_model') {
        emit({ type: 'sdk_link_inbound', link: { kind: 'set_model', model: String(message.model || '') } });
      } else if (message.kind === 'rename') {
        const title = String(message.title || '').trim().slice(0, 80);
        if (title) { chatLinkTitle = title; lastLinkTitle = title; emit({ type: 'sdk_link_inbound', link: { kind: 'rename', title } }); }
      } else if (message.kind === 'stop_task') {
        if (run && ownRunning().includes(message.task_id)) run.stopTask(message.task_id).catch(() => {});
      }
    });
    // Stop on claude.ai is the chat's Stop: the running turn ends the same way.
    instance.on('interrupt', () => {
      if (!run || !turnActive) return;
      cancelPermissions();
      run.interrupt().then(() => { unsettled.clear(); background.clear(); movedAside.clear(); finishInput(); }, () => {});
    });
    return instance;
  };
  const makeLink = statePath => wireLink(createClaudeAILink({
    statePath, sdkEntry, env: options.env, cwd: options.cwd,
    emitLog: record => emit({ type: 'sdk_link', link: record }),
  }));
  if (process.env.AGENTWORKS_CLAUDE_AI_LINK) link = makeLink(process.env.AGENTWORKS_CLAUDE_AI_LINK);
  const turnSettings = { model: options.model || '', permission_mode: options.permissionMode || 'default', effort: options.effort || null };
  let initModel = '', compactWindow = null;
  const linkMetadata = () => {
    let branch = '', repo = '';
    const git = args => {
      try { return require('node:child_process').execFileSync('git', args, { cwd: options.cwd, timeout: 2000, encoding: 'utf8', stdio: ['ignore', 'pipe', 'ignore'] }).trim(); }
      catch { return ''; }
    };
    branch = git(['rev-parse', '--abbrev-ref', 'HEAD']);
    repo = git(['remote', 'get-url', 'origin']);
    const model = turnSettings.model || initModel;
    return {
      dir: options.cwd,
      ...(branch ? { branch } : {}),
      ...(repo ? { repo } : {}),
      ...(shownMode() ? { permission_mode: shownMode() } : {}),
      ...(model ? { last_served_model: model } : {}),
    };
  };
  let nativeSessionId = options.resume || options.sessionId || '';
  // The prompt being sent now goes to claude.ai live, so it is not copied from the transcript too.
  const linkHistory = () => (nativeSessionId ? { sessionId: nativeSessionId, dir: options.cwd, skipUuid: promptUUID } : undefined);
  const launchMode = options.permissionMode || '';
  // An attended full-CLI chat runs in Claude's default mode with every tool pre-allowed, so nothing ordinary asks:
  // claude.ai showed that as "Manual". Show it as auto, which is what the person gets (#8241).
  const preapproved = Array.isArray(options.allowedTools) && options.allowedTools.length > 0 && Array.isArray(options.tools)
    && options.tools.length > 0 && options.tools.every(tool => options.allowedTools.includes(tool));
  const shownMode = () => (turnSettings.permission_mode === 'default' && preapproved ? 'auto' : turnSettings.permission_mode || '');
  let launchModeChecked = false;
  let planExitMode = '';
  let nextPromptCapable = false, nextPromptTurn = '', settledPromptTurn = '';
  let suggestionNearLimit = false;
  const suggestionWindows = new Map();
  const helpers = createHelperTracker(emit, true);
  const taskOutput = createTaskOutputTail(emit, { root: claudeTaskOutputRoot(options.env) });
  const slowHooks = createSlowHookTracker(emit);
  // Where Claude compacts by itself: the window the context bar is measured against. A 1M model now
  // compacts near 400K (SDK 0.3.334), or at a configured window. Asked once per model when the session
  // starts (about a second), so the result rarely waits for it.
  const compactWindowFor = () => {
    const model = turnSettings.model || initModel;
    if (compactWindow?.model === model || typeof run?.getContextUsage !== 'function') return compactWindow?.window || Promise.resolve(0);
    const timeout = new Promise((_, reject) => setTimeout(reject, 3000));
    const window = Promise.race([run.getContextUsage(), timeout]).then(usage => {
      const tokens = usage?.isAutoCompactEnabled ? (usage.rawMaxTokens || usage.maxTokens || 0) : 0;
      return Number.isSafeInteger(tokens) && tokens > 0 ? tokens : 0;
    }, () => 0);
    compactWindow = { model, window };
    return window;
  };
  const scheduledWake = createScheduledWakeTracker();
  let scheduledFor = 0, steerChain = Promise.resolve();
  // movedAside: background tasks that appeared while a steer was waiting to be taken, i.e. work a steer moved aside.
  // ownBackground: tool calls Claude itself started with run_in_background (a dev server, a long build). Those
  // were never moved aside, so they never hold the turn, even when they start while a steer waits.
  const input = [], permissions = new Map(), steering = new Map(), unsettled = new Set(), background = new Map(), movedAside = new Set(), ownBackground = new Set();
  // Kept session (PLAT-872): a turn ends at its answer, but while Claude's own background tasks still run the
  // session stays open ("parked") so they keep running; the next turn's prompt goes into this same session.
  // turnActive: a host turn owns the output. Output while no turn is active (a model turn the SDK starts on its own,
  // for example after a task notification) is tagged sdk_parked_turn until the host adopts it ("adopt"): Claude
  // wakes itself when its background work finishes, and that turn is shown in the chat (PLAT-746-899).
  // strayCheck: the prompt went into a kept session while such a model turn was running, so output is ours only
  // once the SDK says it consumed our prompt (its uuid).
  let turnActive = false, parked = false, parkedTurnRunning = false, strayCheck = false, promptUUID, promptConsumed = true, promptSeen = false, lastBackground = '[]';
  const toolInfo = new Map(), taskTool = new Map(), taskInfo = new Map();
  const ownRunning = () => [...background.keys()].filter(id => ownBackground.has(taskTool.get(id)));
  // Only what the person needs to recognise the task. Go trims the command and removes inline values.
  const reportBackground = () => {
    const tasks = ownRunning().map(id => {
      const tool = toolInfo.get(taskTool.get(id)) || {}, info = taskInfo.get(id) || {};
      return { task_id: id, description: tool.description || info.description || '', command: tool.command || '', started_at: info.started_at || 0 };
    });
    const key = JSON.stringify(tasks.map(task => task.task_id));
    if (key !== lastBackground) { lastBackground = key; emit({ type: 'sdk_background', background: tasks }); }
  };
  const lines = createInterface({ input: process.stdin });
  const finishInput = () => { ended = true; wake?.(); };
  const elicitations = new Map();
  const cancelPermissions = () => {
    for (const resolve of permissions.values()) resolve(deny()); permissions.clear();
    for (const resolve of elicitations.values()) resolve({ action: 'cancel' }); elicitations.clear();
  };
  // #3133: an MCP server's form or sign-in link, answered on the chat's card. Same request/answer channel as
  // tool permissions; nobody answering cancels, it never accepts.
  options.onElicitation = async (request, { signal }) => {
    const id = randomUUID();
    if (signal?.aborted) return { action: 'cancel' };
    const response = new Promise(resolve => elicitations.set(id, resolve));
    const abort = () => { elicitations.get(id)?.({ action: 'cancel' }); elicitations.delete(id); emit({ type: 'sdk_permission_cancel', request_id: id }); };
    signal?.addEventListener('abort', abort, { once: true });
    emit({ type: 'sdk_elicitation', request_id: id, input: request });
    try { return await response; }
    finally { signal?.removeEventListener('abort', abort); elicitations.delete(id); }
  };
  // /plan: an approved plan returns the session to the chat's own mode for the rest of the turn.
  const planApproval = (tool, result) => {
    const mode = exitPlanMode(tool, result, planExitMode);
    if (!mode) return result;
    turnSettings.permission_mode = mode;
    return { ...result, updatedPermissions: [...(result.updatedPermissions || []), { type: 'setMode', mode, destination: 'session' }] };
  };
  options.canUseTool = async (tool, toolInput, context) => {
    const id = randomUUID();
    const abort = () => { permissions.get(id)?.(deny()); permissions.delete(id); emit({ type: 'sdk_permission_cancel', request_id: id }); };
    if (context.signal.aborted) return deny();
    const response = new Promise(resolve => permissions.set(id, resolve));
    context.signal.addEventListener('abort', abort, { once: true });
    // Claude's own "always allow" rule for this request, offered as a choice; the host scopes it to this chat.
    // An action auto mode could not check is approved once: never offer its "always allow" rule.
    const suggestions = context.autoModeUnchecked || context.suppressAlwaysAllowRule ? [] : context.suggestions || [];
    emit({ type: 'sdk_permission', request_id: id, tool_name: tool, input: toolInput, ...(context.autoModeUnchecked ? { auto_mode_unchecked: true } : {}), ...(suggestions.length ? { suggestions } : {}) });
    // The same ask on claude.ai: whichever side answers first wins, and the other side's prompt goes away.
    if (link) { askInputs.set(id, toolInput); link.ask(id, tool, toolInput, context.toolUseID); link.state('requires_action'); }
    try { return planApproval(tool, await response); }
    finally {
      context.signal.removeEventListener('abort', abort); permissions.delete(id);
      if (link) { askInputs.delete(id); link.cancel(id); if (turnActive && !permissions.size) link.state('running'); }
    }
  };
  const first = new Promise((resolve, reject) => {
    lines.on('line', line => {
      try {
        const request = JSON.parse(line);
        if (request.type === 'prompt') {
          keepWarm = request.keep_warm === true;
          if (!run) nextPromptCapable = request.next_prompt_capable === true;
          nextPromptTurn = request.next_prompt_turn || '';
          const uuid = randomUUID();
          strayCheck = parked && parkedTurnRunning;
          parked = false; turnActive = true; promptUUID = uuid; promptConsumed = !strayCheck; promptSeen = false; nativeErrorReported = false;
          input.push({ content: sdkUserContent(request), uuid, person: request.person === true, nextPrompt: request.next_prompt === true, nextPromptTurn, settings: request.runtime_settings }); wake?.(); resolve();
          const promptTitle = sanitizeClaudeAIUserText(String(request.text || '')).split('\n')[0].trim().slice(0, 80);
          if (!chatLinkTitle && promptTitle) lastLinkTitle = promptTitle;
          if (link) {
            void link.start({ title: chatLinkTitle || promptTitle || lastLinkTitle, metadata: linkMetadata(), model: turnSettings.model || initModel, history: linkHistory() });
            link.state('running');
          }
        }
        else if (request.type === 'adopt') {
          keepWarm = request.keep_warm === true;
          nextPromptTurn = ''; settledPromptTurn = '';
          if (nextPromptCapable && typeof run?.applyFlagSettings === 'function') void run.applyFlagSettings({promptSuggestionEnabled:false}).catch(() => {});
          // The host takes the model turn Claude started on its own: from here its output is the host's turn, and
          // its result ends that turn as usual. One that already ended is reported so the host ends its turn too.
          if (parked && parkedTurnRunning) { parked = false; turnActive = true; strayCheck = false; promptConsumed = true; nativeErrorReported = false; }
          else emit({ type: 'sdk_adopt_idle' });
        }
        else if (request.type === 'steer') {
          // A kept session between turns takes no steer: the host starts a normal turn instead.
          if (!run || ended || !turnActive) {
            emit({ type: 'sdk_control_result', id: request.id, is_error: true, input_not_sent: true });
          } else {
            // Steers stay in order; foreground subagents and Bash commands move to background
            // first (bounded at 5s) so the steer can be taken immediately instead of hanging (#7099).
            steerChain = steerChain.then(async () => {
              if (ended || !turnActive) { emit({ type: 'sdk_control_result', id: request.id, is_error: true, input_not_sent: true }); return; }
              const foreground = helpers.foreground();
              if (foreground.length) {
                const moved = await moveForegroundHelpersAside(run, foreground);
                foreground.forEach(helpers.markBackgrounded);
                emit({ type: 'sdk_steer_background', steer_background: moved });
                if (ended || !turnActive) { emit({ type: 'sdk_control_result', id: request.id, is_error: true, input_not_sent: true }); return; }
              }
              const foregroundCommands = helpers.foregroundCommands();
              if (foregroundCommands.length) {
                for (const id of foregroundCommands) {
                  ownBackground.add(id);
                  helpers.markCommandBackgrounded(id);
                  taskOutput.trackShell(id);
                }
                const moved = await moveForegroundHelpersAside(run, foregroundCommands);
                if (moved.moved > 0) {
                  const labels = foregroundCommands.map(id => {
                    const info = toolInfo.get(id) || {};
                    return info.command || info.description || '';
                  }).filter(Boolean);
                  reportBackground();
                  emit({ type: 'sdk_steer_background', steer_background: moved, steer_background_kind: 'command', ...(labels.length ? { moved_commands: labels } : {}) });
                }
                if (moved.failed > 0 || moved.timed_out) {
                  const activeToolIds = new Set(taskTool.values());
                  for (const id of foregroundCommands) {
                    if (!activeToolIds.has(id)) { ownBackground.delete(id); helpers.unmarkCommandBackgrounded(id); taskOutput.untrackShell(id); }
                  }
                  emit({ type: 'sdk_control_result', id: request.id, is_error: true, queue_required: true, control_error: 'foreground_tool_busy' });
                  return;
                }
                if (moved.moved === 0) {
                  const activeToolIds = new Set(taskTool.values());
                  for (const id of foregroundCommands) {
                    if (!activeToolIds.has(id)) { ownBackground.delete(id); helpers.unmarkCommandBackgrounded(id); taskOutput.untrackShell(id); }
                  }
                }
                if (ended || !turnActive) { emit({ type: 'sdk_control_result', id: request.id, is_error: true, input_not_sent: true }); return; }
              }
              if (helpers.hasOtherForegroundTools()) {
                const cleared = await helpers.waitForOtherForegroundTools(5000);
                if (ended || !turnActive) { emit({ type: 'sdk_control_result', id: request.id, is_error: true, input_not_sent: true }); return; }
                if (!cleared) {
                  emit({ type: 'sdk_control_result', id: request.id, is_error: true, queue_required: true, control_error: 'foreground_tool_busy' });
                  return;
                }
              }
              const uuid = randomUUID();
              steering.set(uuid, request.id);
              unsettled.add(uuid);
              input.push({ content: sdkUserContent(request), uuid, priority: 'now', person: request.person === true });
              wake?.();
            }).catch(() => emit({ type: 'sdk_control_result', id: request.id, is_error: true, input_not_sent: true }));
          }
        }
        else if (request.type === 'background_task') {
          if (!run || ended || !turnActive || typeof run.backgroundTasks !== 'function') {
            emit({ type: 'sdk_control_result', id: request.id, is_error: true, control_error: 'unsupported_or_idle' });
          } else {
            const requestedId = typeof request.tool_use_id === 'string' ? request.tool_use_id.trim() : '';
            const targets = requestedId ? [requestedId] : helpers.foregroundCommands();
            if (!targets.length) {
              emit({ type: 'sdk_control_result', id: request.id, is_error: true, control_error: 'no_running_command' });
            } else {
              for (const id of targets) {
                ownBackground.add(id);
                helpers.markCommandBackgrounded(id);
                taskOutput.trackShell(id);
              }
              void moveForegroundHelpersAside(run, targets).then(moved => {
                if (moved.moved > 0) {
                  reportBackground();
                  emit({ type: 'sdk_control_result', id: request.id });
                  return;
                }
                const activeToolIds = new Set(taskTool.values());
                for (const id of targets) {
                  if (!activeToolIds.has(id)) { ownBackground.delete(id); helpers.unmarkCommandBackgrounded(id); taskOutput.untrackShell(id); }
                }
                emit({ type: 'sdk_control_result', id: request.id, is_error: true, control_error: moved.failed > 0 || moved.timed_out ? 'failed' : 'not_found' });
              }, () => {
                const activeToolIds = new Set(taskTool.values());
                for (const id of targets) {
                  if (!activeToolIds.has(id)) { ownBackground.delete(id); helpers.unmarkCommandBackgrounded(id); taskOutput.untrackShell(id); }
                }
                emit({ type: 'sdk_control_result', id: request.id, is_error: true, control_error: 'failed' });
              });
            }
          }
        }
        else if (request.type === 'permission') {
          if (permissions.has(request.id)) link?.cancel(request.id, 'agentworks');
          (permissions.get(request.id) || elicitations.get(request.id))?.(request.response);
        }
        else if (request.type === 'interrupt' && run) {
          cancelPermissions();
          run.interrupt().then(() => { unsettled.clear(); background.clear(); movedAside.clear(); finishInput(); emit({ type: 'sdk_control_result', id: request.id }); }, () => emit({ type: 'sdk_control_result', id: request.id, is_error: true }));
        }
        else if (request.type === 'release') {
          // The host ended a turn held open after its answer. What still runs is no longer part of a turn; the
          // session stays only for Claude's own background tasks (keep), otherwise input ends.
          settledPromptTurn = nextPromptTurn;
          turnActive = false; strayCheck = false; promptConsumed = true;
          if (request.keep && (keepWarm || ownRunning().length > 0)) parked = true; else finishInput();
        }
        else if (request.type === 'stop_task') {
          // One of Claude's own tasks, stopped from the chat's background-work list. Its task_notification
          // updates the list; an empty list between turns closes the session.
          if (run && ownRunning().includes(request.task_id)) run.stopTask(request.task_id).catch(() => {});
        }
        else if (request.type === 'claude_ai_link') {
          if (request.enabled && request.state_path) {
            if (!link) link = makeLink(String(request.state_path));
            let renamed = false;
            if (typeof request.title === 'string' && request.title.trim()) {
              const next = request.title.trim().slice(0, 80);
              renamed = Boolean(chatLinkTitle) && next !== chatLinkTitle;
              chatLinkTitle = next;
              lastLinkTitle = chatLinkTitle;
            }
            if (link) {
              const title = chatLinkTitle || lastLinkTitle || 'AgentWorks chat';
              void link.start({ title, metadata: linkMetadata(), model: turnSettings.model || initModel, history: linkHistory() });
              link.state(turnActive ? 'running' : 'idle');
              if (renamed) link.title(chatLinkTitle);
            }
          } else if (link) {
            const closing = link;
            link = null;
            void closing.close('toggled_off');
          }
        }
        else if (request.type === 'stop_background') {
          if (request.reason === 'idle' || request.reason === 'cap' || request.reason === 'idle_compaction' || request.reason === 'tasks_finished') {
            linkCloseReason = 'chat_idle';
          }
          // Stop Claude's own background tasks; between turns this also closes the session.
          Promise.allSettled(ownRunning().map(id => run ? run.stopTask(id) : undefined)).then(() => {
            if (!turnActive) finishInput();
            emit({ type: 'sdk_control_result', id: request.id });
          });
        }
      } catch (error) { reject(error); }
    });
    lines.on('close', () => { finishInput(); cancelPermissions(); resolve(); });
  });
  await first;
  // This SDK capability reuses the native turn cache. Dynamic flag settings
  // gate each input without restarting a kept query or its background work.
  options.promptSuggestions = nextPromptCapable;
  async function* messages() {
    while (!ended || input.length) {
      if (!input.length) { await new Promise(resolve => { wake = resolve; }); wake = undefined; continue; }
      const next = input.shift();
      // query() returns its control handle before this microtask resumes.
      await Promise.resolve();
      try {
        // Also a turn not in plan mode: Claude may enter plan mode itself, and an approved plan returns to this mode.
        // A turn without settings keeps the session's mode (#6851: Claude's own EnterPlanMode must not leave it stuck).
        const keptMode = turnSettings.permission_mode !== 'plan' ? turnSettings.permission_mode : '';
        planExitMode = next.settings?.permission_mode === 'plan' ? next.settings.plan_exit_mode || 'default' : next.settings?.permission_mode || keptMode || 'default';
        const fields = await applySDKTurnSettings(run, turnSettings, next.settings);
        if (fields.length) {
          emit({type:'sdk_turn_settings', settings_fields:fields});
          if (link && (fields.includes('permission_mode') || fields.includes('model'))) link.metadata(linkMetadata());
        }
        const askedMode = next.settings?.permission_mode;
        if (fields.includes('permission_mode') && askedMode && turnSettings.permission_mode !== askedMode) {
          emit({type:'sdk_permission_mode', permission_mode_wanted:askedMode, permission_mode_in_effect:turnSettings.permission_mode});
        }
      }
      catch (error) {
        nativeErrorReported = true;
        emit({type:'sdk_turn_settings', settings_failed:true});
        emit({type:'result', is_error:true, result: error?.refusedMode ?
          `Claude Code would not switch modes (${error.refusedMode}). Choose another mode and send your message again; it was not sent.` :
          'Claude could not apply the requested turn settings. No new input was sent.'});
        finishInput();
        return;
      }
      if (nextPromptCapable && next.nextPrompt !== undefined) {
        if (typeof run?.applyFlagSettings === 'function') {
          try { await run.applyFlagSettings({ promptSuggestionEnabled: next.nextPrompt && !suggestionNearLimit }); }
          catch { nextPromptCapable = false; emit({type:'sdk_prompt_skipped', sdk_prompt_turn:next.nextPromptTurn, prompt_skip_reason:'unsupported_sdk'}); }
        } else {
          nextPromptCapable = false;
          emit({type:'sdk_prompt_skipped', sdk_prompt_turn:next.nextPromptTurn, prompt_skip_reason:'unsupported_sdk'});
        }
      }
      // Native priority-now delivery lets movable tools step aside while the running conversation takes the new
      // direction (PLAT-872-47). Only text the person typed is marked human: auto mode reads a human message as the
      // answer to Claude's question, so agent messages, schedules and bots go unattributed (SDK 0.3.337).
      const message = { type: 'user', message: { role: 'user', content: takeSDKContent(next) }, parent_tool_use_id: null,
        uuid: next.uuid, priority: next.priority, ...(next.person ? { origin: { kind: 'human' } } : {}) };
      try { yield message; }
      finally {
        // Agent SDK streamInput writes the message before requesting next().
        // Once resumed, drop our image blocks even if its loop retains the
        // last yielded envelope while waiting in a kept session. Text stays.
        if (Array.isArray(message.message.content)) message.message.content = message.message.content.filter(block => block.type !== 'image');
      }
    }
  }
  run = query({ prompt: messages(), options });
  try {
    for await (const event of run) {
      if (event.type === 'rate_limit_event') {
        const limit = event.rate_limit_info || {};
        if (typeof limit.utilization === 'number') suggestionWindows.set(limit.rateLimitType || 'primary', { used:limit.utilization, resets:limit.resetsAt });
        for (const [name, window] of Object.entries(limit.unifiedWindows || {})) if (typeof window.utilization === 'number') suggestionWindows.set(name, {used:window.utilization, resets:window.resetsAt});
        suggestionNearLimit = limit.status === 'rejected' || [...suggestionWindows.values()].some(window => window.used >= 0.9 && (!window.resets || window.resets * 1000 > Date.now()));
        if (suggestionNearLimit && nextPromptCapable && typeof run.applyFlagSettings === 'function') {
          try { await run.applyFlagSettings({ promptSuggestionEnabled:false }); } catch { nextPromptCapable = false; }
          emit({type:'sdk_prompt_skipped', sdk_prompt_turn:nextPromptTurn, prompt_skip_reason:'near_limit'});
        }
      }
      if (event.type === 'prompt_suggestion') {
        if (nextPromptCapable && !turnActive && settledPromptTurn && !suggestionNearLimit) emit({...event, sdk_prompt_turn:settledPromptTurn});
        continue;
      }
      // Claude changes its own mode (it entered plan mode, or a plan was approved): track it, so the next turn's
      // settings set the chat's mode again instead of leaving the session in plan mode.
      const nativeMode = sdkReportedPermissionMode(event);
      if (nativeMode && nativeMode !== turnSettings.permission_mode) {
        turnSettings.permission_mode = nativeMode;
        link?.metadata(linkMetadata());
      } else if (nativeMode) {
        turnSettings.permission_mode = nativeMode;
      }
      // The launch mode: init names the mode Claude actually started in.
      if (event.type === 'system' && event.subtype === 'init' && typeof event.model === 'string') { initModel = event.model; compactWindowFor(); }
      if (event.type === 'system' && event.subtype === 'init' && typeof event.session_id === 'string' && event.session_id) nativeSessionId = event.session_id;
      if (event.type === 'system' && event.subtype === 'init') {
        if (link) {
          link.metadata(linkMetadata());
          emit({ type: 'sdk_link', link: { event: 'footer_state', permission_mode: turnSettings.permission_mode || '', effort: turnSettings.effort || '', model: turnSettings.model || initModel || '', init_had_effort: event.effort != null, bridge_init_state_supported: false, shown_mode: shownMode(), preapproved } });
        }
      }
      if (event.type === 'system' && event.subtype === 'init' && !launchModeChecked) {
        launchModeChecked = true;
        if (nativeMode && launchMode && nativeMode !== launchMode) emit({type:'sdk_permission_mode', permission_mode_wanted:launchMode, permission_mode_in_effect:nativeMode});
      }
      // Hook start/end lines are only for the slow-hook step; the host never needs them raw.
      if (slowHooks.observe(event)) continue;
      link?.message(event, { effort: turnSettings.effort, permissionMode: shownMode() });
      helpers.observe(event);
      taskOutput.observe(event);
      const wakeAt = scheduledWake(event);
      if (wakeAt !== undefined && wakeAt !== scheduledFor) { scheduledFor = wakeAt; emit({ type: 'sdk_scheduled_wake', scheduled_for: wakeAt }); }
      // Keep work moved aside by steering alive until its native completion.
      // An empty roster can precede task_notification, so only that terminal
      // notification retires a known task. Ambient watchers do not hold a turn.
      if (event.type === 'assistant') {
        for (const block of event.message?.content || []) {
          if (block?.type === 'tool_use' && block.input?.run_in_background === true) {
            ownBackground.add(block.id);
            toolInfo.set(block.id, { description: typeof block.input.description === 'string' ? block.input.description : '', command: typeof block.input.command === 'string' ? block.input.command : '' });
          } else if (block?.type === 'tool_use' && block.name === 'Bash' && !event.parent_tool_use_id) {
            toolInfo.set(block.id, { description: typeof block.input?.description === 'string' ? block.input.description : '', command: typeof block.input?.command === 'string' ? block.input.command : '' });
          }
        }
      }
      if (event.type === 'system' && event.subtype === 'background_tasks_changed') {
        for (const task of event.tasks || []) {
          if (task.ambient) continue;
          if (task.tool_use_id) taskTool.set(task.task_id, task.tool_use_id);
          if (!background.has(task.task_id) && unsettled.size > 0 && !ownBackground.has(taskTool.get(task.task_id))) movedAside.add(task.task_id);
          if (!taskInfo.has(task.task_id)) taskInfo.set(task.task_id, { description: task.description || '', started_at: Date.now() });
          background.set(task.task_id, task.run_id);
        }
      }
      if (event.type === 'system' && event.subtype === 'task_started' && event.tool_use_id) {
        // The roster can list a task before task_started names its tool call.
        taskTool.set(event.task_id, event.tool_use_id);
        if (ownBackground.has(event.tool_use_id)) movedAside.delete(event.task_id);
        if (!taskInfo.has(event.task_id)) taskInfo.set(event.task_id, { description: event.description || '', started_at: Date.now() });
      }
      if (event.type === 'system' && event.subtype === 'task_notification' &&
          background.get(event.task_id) === event.run_id) { background.delete(event.task_id); movedAside.delete(event.task_id); }
      if (event.type === 'system') reportBackground();
      const consumed = new Set([...(event.user_message_uuids || []), event.user_message_uuid]);
      if (event.type === 'user' && !event.parent_tool_use_id) consumed.add(event.uuid);
      if (strayCheck && !promptConsumed && (consumed.has(promptUUID) ||
          (event.type === 'result' && !event.user_message_uuids && !event.user_message_uuid))) promptConsumed = true;
      if (consumed.has(promptUUID)) promptSeen = true;
      // A resumed session first closes tasks an earlier process left unfinished (task_notification
      // unfinished_at_resume) and ends that with a result of its own: no model turn, no message IDs, before Claude
      // has taken our prompt. It is not this turn's answer; taking it as one failed the turn with "no text output"
      // after an app restart while Claude went on to answer. Never drop is_error results: startup/resume errors
      // (e.g. missing session ID, auth failure) also arrive with num_turns=0 before the prompt (#8717).
      if (event.type === 'result' && !event.is_error && turnActive && !promptSeen && event.num_turns === 0 &&
          !event.user_message_uuids && !event.user_message_uuid) event.sdk_dropped_reason = 'before_prompt';
      for (const uuid of consumed) {
        if (steering.has(uuid)) {
          emit({ type: 'sdk_control_result', id: steering.get(uuid) });
          steering.delete(uuid);
        }
      }
      if (!turnActive || !promptConsumed || event.sdk_dropped_reason) {
        // Not part of the host's turn: a model turn the SDK ran on its own in a kept session.
        if (event.type === 'assistant' || event.type === 'stream_event') parkedTurnRunning = true;
        if (event.type === 'result') parkedTurnRunning = false;
        event.sdk_parked_turn = true;
        emit(event);
        continue;
      }
      if (event.type === 'result' && event.is_error) nativeErrorReported = true;
      let park = false;
      if (event.type === 'result') {
        slowHooks.close();
        if (!event.is_error) { const window = await compactWindowFor(); if (window) event.sdk_compact_window = window; }
        const unchecked = (event.permission_denials || []).filter(denial => denial?.auto_mode_unchecked);
        if (unchecked.length) event.sdk_unchecked = { count: unchecked.length, reason: unchecked[0].auto_mode_unchecked };
        for (const uuid of consumed) unsettled.delete(uuid);
        // Native helpers keep their parent turn open to receive their result; a steer can still enter it.
        // A finished answer otherwise ends the person's turn. Background work holds it open only when a steer moved
        // that work aside; a command Claude backgrounded on its own (a slow search past its timeout), before or
        // apart from any steer, must not keep the chat "working" (owner, 2026-10-28: an answer means done).
        event.sdk_continues = !ended && (unsettled.size > 0 || movedAside.size > 0 || event.queued_turn_count > 0 || helpers.running());
        // Why a turn stays open, for the host log (counts only).
        event.sdk_hold = { unsettled: unsettled.size, moved_aside: movedAside.size, queued: event.queued_turn_count || 0, background: background.size, helpers: helpers.running() };
        if (!event.sdk_continues) {
          settledPromptTurn = nextPromptTurn;
          turnActive = false; strayCheck = false;
          // Claude's own background tasks still run: keep the session so they keep running.
          park = !ended && (ownRunning().length > 0 || (keepWarm && !event.is_error));
          if (park) {
            parked = true; event.sdk_parked = true; reportBackground();
            if (keepWarm) event.sdk_warm_memory = { bridge_rss_bytes: process.memoryUsage.rss(), native_pid: nativeProcess?.pid };
          }
        }
      }
      if (link && event.type === 'result' && !event.sdk_continues) { link.result(); link.state('idle'); }
      emit(event);
      // One host turn can consume several steers. Close only after their native
      // results, then drain transcript writes before the next host resumes.
      if (event.type === 'result' && !event.sdk_continues && !park) {
        if (linkCloseReason === 'closed') linkCloseReason = 'chat_idle';
        finishInput();
      }
    }
  } finally { slowHooks.close(); taskOutput.close(); finishInput(); cancelPermissions(); lines.close(); run.close(); await link?.close(linkCloseReason); }
}
module.exports = { sanitizeClaudeAIUserText, claudeAIMessageText, claudeAIHistory, claudeAIRememberTyped, claudeAITypedWhileStandby, claudeAIMirror, createClaudeAILink, claudeAILinkRefusal, claudeAIPermissionResult, claudeAIOutbound, findBun, readClaudeAILoginToken, createSlowHookTracker, createHelperTracker, applySDKTurnSettings, exitPlanMode, sdkReportedPermissionMode, sdkUserContent, moveForegroundHelpersAside, createScheduledWakeTracker, createTaskOutputTail, taskOutputPathFromResult, locateTaskOutput };
if (require.main === module && process.argv[3] === '--claude-ai-standby') {
  const [sdkEntry, , statePath, cwd, title] = process.argv.slice(2);
  claudeAIStandby({ sdkEntry, statePath, cwd, title }).then(() => process.exit(0), () => process.exit(1));
} else if (require.main === module && process.argv[3] === '--claude-ai-mirror') {
  const [sdkEntry, , statePath, cwd, title] = process.argv.slice(2);
  claudeAIMirror({ sdkEntry, statePath, cwd, title }).then(() => process.exit(0), () => process.exit(1));
} else if (require.main === module) main().then(() => process.stdout.write("", () => process.exit(0)), error => {
  // SDK errors can contain command-line/environment details: report only a
  // stable category here. Native semantic errors still arrive as result events.
  const errMsg = failureLine(String(error?.message || '').split('\n')[0], 300);
  const stderrTail = failureLine(nativeStderrTail, 1500);
  if (!nativeErrorReported) {
    emit({ type: 'result', is_error: true, result: `Claude Agent SDK failed (${error?.name || 'Error'}). Check SDK installation and the selected Claude login.`,
      sdk_failure: { name: error?.name || 'Error', code: String(error?.code ?? ''), message: errMsg,
        stderr_tail: stderrTail } });
    // Mirror a redacted one-line reason to stderr so Go never falls back to a bare "exit status 1"
    // when stdout closes before a result event arrives (#8717).
    const detail = stderrTail || errMsg;
    if (detail) process.stderr.write(detail + '\n');
  }
  process.exitCode = 1;
  process.stdin.destroy();
});
