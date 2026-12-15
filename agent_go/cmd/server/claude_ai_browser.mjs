// claude.ai /browser SSE adapter (#8241): attaches to an existing Claude session
// running elsewhere via @anthropic-ai/claude-agent-sdk/browser. Runs as a small
// stdio JSON-lines helper (Bun preferred, Node fallback) so the claude.ai OAuth
// token arrives on stdin only and is never written to disk, args, env, or logs.
import { randomUUID } from 'node:crypto';
import { join } from 'node:path';
import { createInterface } from 'node:readline';
import { pathToFileURL } from 'node:url';

const send = value => process.stdout.write(JSON.stringify(value) + '\n');
const log = (event, fields = {}) => send({ type: 'log', event, ...fields });

function createAsyncQueue() {
  const buffer = [];
  const waiters = [];
  let closed = false;
  return {
    push(item) {
      if (closed) return;
      if (waiters.length) waiters.shift()({ value: item, done: false });
      else buffer.push(item);
    },
    close() {
      if (closed) return;
      closed = true;
      while (waiters.length) waiters.shift()({ value: undefined, done: true });
    },
    [Symbol.asyncIterator]() {
      return {
        next() {
          if (buffer.length) return Promise.resolve({ value: buffer.shift(), done: false });
          if (closed) return Promise.resolve({ value: undefined, done: true });
          return new Promise(resolve => waiters.push(resolve));
        },
      };
    },
  };
}

export function browserEndpoints(baseUrl, sessionId) {
  const clean = String(baseUrl || 'https://api.anthropic.com').replace(/\/+$/, '');
  const encoded = encodeURIComponent(sessionId);
  return {
    streamUrl: `${clean}/v1/code/sessions/${encoded}/events/stream`,
    sendUrl: `${clean}/v1/code/sessions/${encoded}/events`,
  };
}

export function buildHeaders(token) {
  return {
    Authorization: `Bearer ${token}`,
    'anthropic-version': '2023-06-01',
    'anthropic-beta': 'ccr-byoc-2025-07-29',
    'anthropic-client-platform': 'agentworks',
  };
}

async function main() {
  const lines = createInterface({ input: process.stdin });
  let sdk, queryHandle, headers, sessionId = '', closed = false;
  let promptQueue = createAsyncQueue();
  let abortController = new AbortController();
  const pendingPermissions = new Map();

  const stop = reason => {
    if (closed) return;
    closed = true;
    try { abortController.abort(); } catch {}
    promptQueue.close();
    for (const [reqId, entry] of pendingPermissions.entries()) {
      pendingPermissions.delete(reqId);
      try { entry.resolve({ behavior: 'deny', message: 'Session closed.' }); } catch {}
    }
    send({ type: 'closed', reason: reason || 'closed' });
    process.exit(0);
  };

  const startSession = async req => {
    sessionId = req.session_id || '';
    if (!sessionId || !req.sdk_dir || !req.token) {
      return stop('missing_start_args');
    }
    try {
      sdk = await import(pathToFileURL(join(req.sdk_dir, 'browser-sdk.js')).href);
    } catch (error) {
      log('import_failed', { session: sessionId, error: error?.name || 'Error' });
      return stop('sdk_import_failed');
    }
    headers = buildHeaders(req.token);
    const { streamUrl, sendUrl } = browserEndpoints(req.base_url, sessionId);
    const fromSequenceNum = Number.isSafeInteger(req.from_sequence_num) && req.from_sequence_num > 0
      ? req.from_sequence_num
      : undefined;

    log('browser_attach', { session: sessionId, from_seq: fromSequenceNum || 0 });
    try {
      queryHandle = sdk.query({
        prompt: promptQueue,
        abortController,
        canUseTool: (toolName, input, opts = {}) => {
          const requestId = randomUUID();
          return new Promise(resolve => {
            const onAbort = () => {
              if (!pendingPermissions.has(requestId)) return;
              pendingPermissions.delete(requestId);
              send({ type: 'permission_cancelled', request_id: requestId, reason: 'aborted' });
              resolve({ behavior: 'deny', message: 'Cancelled elsewhere.' });
            };
            pendingPermissions.set(requestId, { resolve, input, signal: opts.signal, onAbort });
            opts.signal?.addEventListener('abort', onAbort, { once: true });
            send({
              type: 'permission_request',
              request_id: requestId,
              tool_name: toolName,
              input: input || {},
              tool_use_id: opts.toolUseID || '',
              blocked_path: opts.blockedPath || '',
              suggestions: Array.isArray(opts.suggestions) ? opts.suggestions : [],
            });
          });
        },
        sse: {
          streamUrl,
          sendUrl,
          sessionId,
          headers,
          fromSequenceNum,
          onCatchUpTruncated: () => {
            const seq = sdk.getSseLastSequenceNum?.(queryHandle) || 0;
            log('catch_up_truncated', { session: sessionId, last_seq: seq });
            send({ type: 'catch_up_truncated', last_sequence_num: seq });
          },
          onDeliveryUpdate: update => {
            if (!update?.event_id) return;
            send({
              type: 'delivery_update',
              event_id: update.event_id,
              status: update.status || '',
              timestamp: update.timestamp || '',
            });
          },
        },
      });
    } catch (error) {
      log('query_start_failed', { session: sessionId, error: error?.name || 'Error' });
      return stop('query_start_failed');
    }

    send({ type: 'ready', session_id: sessionId });
    try {
      for await (const message of queryHandle) {
        if (closed) break;
        const sequenceNum = sdk.getSseLastSequenceNum?.(queryHandle);
        const ccrEvent = sdk.getCcrEvent?.(queryHandle, message);
        send({
          type: 'sdk_message',
          sequence_num: Number.isSafeInteger(sequenceNum) ? sequenceNum : 0,
          ccr_event: ccrEvent || null,
          message,
        });
      }
      if (!closed) stop('stream_ended');
    } catch (error) {
      if (!closed) {
        const status = error?.code ?? error?.status ?? 0;
        log('stream_error', { session: sessionId, status, error: error?.name || 'Error' });
        stop(status === 401 ? 'unauthorized' : `stream_error_${status || 'unknown'}`);
      }
    }
  };

  lines.on('line', async line => {
    let req;
    try { req = JSON.parse(line); } catch { return; }
    try {
      if (req.type === 'start' && !queryHandle) {
        void startSession(req);
        return;
      }
      if (req.type === 'token') {
        if (req.token && headers) headers.Authorization = `Bearer ${req.token}`;
        return;
      }
      if (!queryHandle) return;
      switch (req.type) {
        case 'send': {
          sdk.resumeSseStream?.(queryHandle);
          const uuid = req.uuid || randomUUID();
          promptQueue.push({
            type: 'user',
            uuid,
            message: { role: 'user', content: String(req.text || '') },
            // Typed by the person in AgentWorks. Without this, Claude treats it as a message from another
            // Claude session ("not typed by your user") and often takes no action (#8241).
            origin: { kind: 'human' },
            parent_tool_use_id: null,
            session_id: sessionId,
          });
          send({ type: 'send_queued', id: req.id || '', uuid });
          break;
        }
        case 'permission_response': {
          const entry = pendingPermissions.get(req.request_id);
          if (!entry) {
            send({ type: 'permission_ack', request_id: req.request_id || '', ok: false, reason: 'not_pending' });
            return;
          }
          pendingPermissions.delete(req.request_id);
          if (entry.signal && entry.onAbort) entry.signal.removeEventListener('abort', entry.onAbort);
          const resp = req.response && req.response.behavior === 'allow'
            ? { behavior: 'allow', updatedInput: req.response.updatedInput ?? entry.input ?? {} }
            : { behavior: 'deny', message: req.response?.message || 'Declined in AgentWorks.' };
          entry.resolve(resp);
          send({ type: 'permission_ack', request_id: req.request_id, ok: true });
          break;
        }
        case 'interrupt': {
          try {
            sdk.resumeSseStream?.(queryHandle);
            await queryHandle.interrupt();
            send({ type: 'interrupt_result', id: req.id || '', ok: true });
          } catch (error) {
            send({ type: 'interrupt_result', id: req.id || '', ok: false, error: error?.name || 'Error' });
          }
          break;
        }
        case 'suspend':
          sdk.suspendSseStream?.(queryHandle);
          break;
        case 'resume':
          sdk.resumeSseStream?.(queryHandle);
          break;
        case 'close':
          stop('closed');
          break;
      }
    } catch (error) {
      log('helper_error', { kind: req?.type || '', error: error?.name || 'Error' });
    }
  });

  lines.on('close', () => stop('input_closed'));
}

if (import.meta.main ?? process.argv[1] === new URL(import.meta.url).pathname) {
  void main();
}
