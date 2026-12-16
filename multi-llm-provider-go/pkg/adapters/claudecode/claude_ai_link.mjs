// claude.ai link helper (#8241): shows an AgentWorks Claude chat on claude.ai through the Agent SDK's
// /bridge export. It runs under Bun (the bridge's writes time out under Node 26) beside claude_sdk_bridge.cjs,
// which talks to it with JSON lines over stdio. It only does network work and never runs tools, so a helper
// failure never stops the chat. The login token arrives on stdin and is never written to disk or logs.
import { readFileSync, writeFileSync, renameSync, mkdirSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { createInterface } from 'node:readline';
import { pathToFileURL } from 'node:url';

const send = value => process.stdout.write(JSON.stringify(value) + '\n');
const log = (event, fields = {}) => send({ type: 'log', event, ...fields });

// Close codes from attachBridgeSession's onClose (see bridge.d.ts).
const RECREDENTIAL = new Set([401, 4094]);
const RETRY = new Set([4091, 4092, 4093]);
const STOP = new Set([403, 404]);
const BACKOFF_MS = [5000, 30000, 120000];
const LATER_MS = 300000;
const TERMINAL_SIGN_IN = new Set(['untrusted_device', 'session_stale_relogin', 'session_security_tier_below_org_policy']);

export function retryDelay(attempt) { return attempt < BACKOFF_MS.length ? BACKOFF_MS[attempt] : LATER_MS; }

// What a close code means for the link: recredential, retry, stop (with a reason), or taken over.
export function closeAction(code) {
  if (RECREDENTIAL.has(code)) return { action: 'recredential' };
  if (RETRY.has(code)) return { action: 'retry' };
  if (code === 4090) return { action: 'stop', reason: 'opened_elsewhere' };
  if (STOP.has(code)) return { action: 'stop', reason: `http_${code}` };
  return { action: 'retry' };
}

// What a fetchRemoteCredentials refusal means: sign in again, forget the saved session, or stop.
export function credentialsRefusal(result) {
  if (!result) return { reason: 'transient', retry: true };
  if (result.terminal === false) return { reason: 'oauth_rejected', sign_in: true };
  if (TERMINAL_SIGN_IN.has(result.reason)) return { reason: result.reason, sign_in: true };
  if (result.reason === 'request_rejected' && result.sessionNotBridge) return { reason: 'session_not_bridge', forget: true };
  // claude.ai no longer has the saved session (deleted there): forget it so the standby stops retrying it every 30 s;
  // the chat links a new session on its next turn.
  if (result.reason === 'request_rejected' && result.status === 404) return { reason: 'session_gone', forget: true };
  return { reason: result.reason || 'refused', status: result.status };
}

export function loadState(path) {
  try {
    const saved = JSON.parse(readFileSync(path, 'utf8'));
    return { session_id: typeof saved.session_id === 'string' ? saved.session_id : '',
      sequence_num: Number.isSafeInteger(saved.sequence_num) ? saved.sequence_num : 0,
      epoch: Number.isSafeInteger(saved.epoch) ? saved.epoch : undefined };
  } catch { return { session_id: '', sequence_num: 0, epoch: undefined }; }
}

export function saveState(path, state) {
  if (!path) return;
  mkdirSync(dirname(path), { recursive: true, mode: 0o700 });
  const tmp = `${path}.${process.pid}.tmp`;
  writeFileSync(tmp, JSON.stringify({ session_id: state.session_id, sequence_num: state.sequence_num, epoch: state.epoch }), { mode: 0o600 });
  renameSync(tmp, path);
}

async function main() {
  const lines = createInterface({ input: process.stdin });
  let start, bridge, handle, token = '', closed = false, retryTimer, refreshTimer, attempt = 0;
  let state = { session_id: '', sequence_num: 0, epoch: undefined };
  const tokenWaiters = [];
  const pending = new Set();
  const outbox = [];

  const freshToken = reason => new Promise(resolve => { tokenWaiters.push(resolve); send({ type: 'need_token', reason }); });
  const persist = () => {
    if (!handle) return;
    state.sequence_num = handle.getSequenceNum();
    state.epoch = handle.getEpoch() ?? state.epoch;
    try { saveState(start.state_path, state); } catch (error) { log('save_failed', { reason: error?.code || 'write' }); }
  };
  const stop = (reason, extra = {}) => {
    if (closed) return;
    closed = true;
    clearTimeout(retryTimer); clearTimeout(refreshTimer);
    // A standby that the chat's own process took over must not write back its older sequence number.
    if (!(start?.standby && reason === 'opened_elsewhere')) persist();
    try { handle?.close(); } catch {}
    send({ type: 'stopped', reason, ...extra });
    process.exit(0);
  };

  const credentials = async () => {
    const creds = await bridge.fetchRemoteCredentials(state.session_id, start.base_url, token, 20000);
    if (creds && creds.terminal === undefined) return creds;
    const refusal = credentialsRefusal(creds);
    log('credentials_refused', { session: state.session_id, reason: refusal.reason, ...(refusal.status ? { status: refusal.status } : {}) });
    if (refusal.reason === 'oauth_rejected') {
      // The login token may simply have been refreshed by Claude Code since: ask once for the current one.
      token = await freshToken('oauth_rejected');
      const again = await bridge.fetchRemoteCredentials(state.session_id, start.base_url, token, 20000);
      if (again && again.terminal === undefined) return again;
      const second = credentialsRefusal(again);
      if (second.retry) return null;
      return { refused: second };
    }
    if (refusal.retry) return null;
    return { refused: refusal };
  };

  const scheduleRefresh = expiresIn => {
    clearTimeout(refreshTimer);
    // Worker credentials last expires_in seconds (about 4 h); renew ten minutes early.
    const ms = Math.max(60, (Number(expiresIn) || 14400) - 600) * 1000;
    refreshTimer = setTimeout(() => void reconnect('refresh'), ms);
    refreshTimer.unref?.();
  };

  const retryLater = why => {
    if (closed) return;
    const delay = retryDelay(attempt++);
    log('reconnect', { session: state.session_id, reason: why, retry_in_ms: delay, attempt });
    clearTimeout(retryTimer);
    retryTimer = setTimeout(() => void (handle ? reconnect(why) : attach(why)), delay);
  };

  const handleRefusal = refused => {
    if (refused.forget) {
      log('closed', { session: state.session_id, reason: refused.reason });
      state = { session_id: '', sequence_num: 0, epoch: undefined };
      try { saveState(start.state_path, state); } catch {}
      return stop(refused.reason);
    }
    return stop(refused.sign_in ? 'sign_in_again' : refused.reason, refused.sign_in ? { sign_in: true } : {});
  };

  const reconnect = async why => {
    if (closed || !handle) return;
    if (why !== 'refresh') token = await freshToken(why);
    const creds = await credentials();
    if (!creds) return retryLater(why);
    if (creds.refused) return handleRefusal(creds.refused);
    try {
      await handle.reconnectTransport({ ingressToken: creds.worker_jwt, apiBaseUrl: creds.api_base_url, epoch: creds.worker_epoch });
      attempt = 0;
      log('reconnect', { session: state.session_id, reason: why, epoch: creds.worker_epoch, result: 'ok' });
      scheduleRefresh(creds.expires_in);
      persist();
    } catch (error) {
      log('reconnect', { session: state.session_id, reason: why, result: 'failed', error: error?.name || 'Error' });
      try { handle.close(); } catch {}
      handle = undefined;
      retryLater(why);
    }
  };

  const onClose = code => {
    if (closed) return;
    const decision = closeAction(code);
    log('closed', { session: state.session_id, code: code ?? 0, action: decision.action, ...(decision.reason ? { reason: decision.reason } : {}) });
    if (decision.action === 'stop') return stop(decision.reason);
    if (decision.action === 'recredential') return void reconnect(`code_${code}`);
    retryLater(`code_${code ?? 0}`);
  };

  const attach = async why => {
    if (closed) return;
    // A standby only holds a session the chat already has; a new one is made by the chat itself.
    if (!state.session_id && start.standby) return stop('no_session');
    if (!state.session_id) {
      const created = await bridge.createCodeSession(start.base_url, token, start.title || 'AgentWorks chat', 20000, undefined, undefined, start.cwd || undefined, start.model || undefined);
      if (typeof created !== 'string') {
        if (created && created.terminal === false) return stop('sign_in_again', { sign_in: true });
        if (!created) return retryLater('create_transient');
        log('credentials_refused', { reason: `create_${created.reason}`, status: created.status });
        return stop(`create_${created.reason}`);
      }
      state = { session_id: created, sequence_num: 0, epoch: undefined };
      log('session_created', { session: created });
      try { saveState(start.state_path, state); } catch (error) { log('save_failed', { reason: error?.code || 'write' }); }
    }
    const creds = await credentials();
    if (!creds) return retryLater('credentials_transient');
    if (creds.refused) return handleRefusal(creds.refused);
    try {
      handle = await bridge.attachBridgeSession({
        sessionId: state.session_id, ingressToken: creds.worker_jwt, apiBaseUrl: creds.api_base_url, epoch: creds.worker_epoch,
        initialSequenceNum: state.sequence_num || undefined, claudeCodeVersion: start.claude_code_version || undefined,
        onInboundMessage: msg => send({ type: 'inbound', kind: 'message', message: msg?.message }),
        onPermissionResponse: res => {
          const response = res?.response;
          const id = response?.request_id;
          if (!id || !pending.has(id)) { log('inbound', { session: state.session_id, kind: 'permission', result: 'unknown_request' }); return false; }
          pending.delete(id);
          send({ type: 'permission_response', request_id: id, response });
        },
        onInterrupt: interrupt => send({ type: 'inbound', kind: 'interrupt', source: interrupt?.source || 'user' }),
        onStopTask: async taskId => { send({ type: 'inbound', kind: 'stop_task', task_id: taskId }); },
        // A model or name picked here becomes the AgentWorks chat's own, as if picked there (#8241).
        onSetModel: model => { send({ type: 'inbound', kind: 'set_model', model: model || '' }); return { ok: true, notices: ['Saved for this chat in AgentWorks. It applies from the next message.'] }; },
        onRenameSession: title => {
          const name = String(title || '').trim();
          if (!name) return { ok: false, error: 'Give the chat a name.' };
          send({ type: 'inbound', kind: 'rename', title: name });
          return { ok: true };
        },
        // AgentWorks chats have no mode or effort setting of their own to save these to: tools already run without
        // asking, and effort is picked in the chat's model menu. Logged so the request shows in the server log.
        onSetPermissionMode: mode => { send({ type: 'inbound', kind: 'set_permission_mode', mode }); return { ok: false, error: 'AgentWorks runs this chat\'s tools without asking. Change how it works in the AgentWorks chat.' }; },
        onSetMaxThinkingTokens: tokens => { send({ type: 'inbound', kind: 'set_thinking', tokens: tokens ?? null }); return { ok: false, error: 'Change effort in the AgentWorks chat\'s model menu.' }; },
        onClose,
      });
    } catch (error) {
      log('attach_failed', { session: state.session_id, reason: why, error: error?.name || 'Error' });
      return retryLater('attach_failed');
    }
    attempt = 0;
    log('attached', { session: state.session_id, epoch: creds.worker_epoch, seq: state.sequence_num, reason: why });
    send({ type: 'attached', session_id: state.session_id });
    scheduleRefresh(creds.expires_in);
    persist();
    if (start.metadata) handle.reportMetadata(start.metadata);
    // A resumed session keeps the title it was created with: set the chat's current name (#8241).
    if (why !== 'new' && start.title) void retitle(start.title);
    while (outbox.length) deliver(outbox.shift());
  };

  // Renames the claude.ai session through the sessions API, as the person's own login (#8241).
  const retitle = async name => {
    const title = String(name || '').trim().slice(0, 80);
    if (!title || !state.session_id) return;
    try {
      const res = await fetch(`${start.base_url}/v1/sessions/${state.session_id}`, { method: 'PATCH',
        headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json', 'anthropic-version': '2023-06-01', 'anthropic-beta': 'ccr-byoc-2025-07-29' },
        body: JSON.stringify({ title }) });
      log('title_set', { session: state.session_id, chars: title.length, status: res.status });
    } catch (error) {
      log('title_set', { session: state.session_id, chars: title.length, error: error?.name || 'Error' });
    }
  };

  const deliver = request => {
    if (!handle) { if (outbox.length < 500) outbox.push(request); return; }
    switch (request.type) {
      case 'write': handle.write(request.message); break;
      case 'state': handle.reportState(request.state); break;
      case 'result': handle.sendResult(); persist(); break;
      case 'metadata': handle.reportMetadata(request.metadata || {}); break;
      case 'title': void retitle(request.title); break;
      case 'permission':
        pending.add(request.request_id);
        handle.sendControlRequest({ type: 'control_request', request_id: request.request_id,
          request: { subtype: 'can_use_tool', tool_name: request.tool_name, input: request.input || {}, ...(request.tool_use_id ? { tool_use_id: request.tool_use_id } : {}) } });
        break;
      case 'permission_cancel':
        if (pending.delete(request.request_id)) handle.sendControlCancelRequest(request.request_id);
        break;
    }
  };

  lines.on('line', async line => {
    let request;
    try { request = JSON.parse(line); } catch { return; }
    try {
      if (request.type === 'start' && !start) {
        start = request; token = request.token || ''; delete start.token;
        state = loadState(start.state_path);
        bridge = await import(pathToFileURL(join(start.sdk_dir, 'bridge.mjs')).href);
        log('runtime', { runtime: 'bun', version: globalThis.Bun?.version || '', resumed: Boolean(state.session_id) });
        await attach(state.session_id ? 'resume' : 'new');
      } else if (request.type === 'token') {
        if (request.token) token = request.token;
        for (const resolve of tokenWaiters.splice(0)) resolve(token);
      } else if (request.type === 'close') {
        if (handle) { try { await handle.flush(); } catch {} }
        stop(typeof request.reason === 'string' && request.reason ? request.reason : 'closed');
      } else if (start) deliver(request);
    } catch (error) {
      log('helper_error', { kind: request?.type || '', error: error?.name || 'Error' });
    }
  });
  lines.on('close', () => { if (handle) handle.flush().catch(() => {}).finally(() => stop('input_closed')); else stop('input_closed'); });
}

if (import.meta.main ?? process.argv[1] === new URL(import.meta.url).pathname) main();
