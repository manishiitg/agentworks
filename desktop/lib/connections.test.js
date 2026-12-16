const { test } = require('node:test');
const { once } = require('node:events');
const assert = require('node:assert/strict');
const { connectionRequest, installDesktopConnections } = require('./connections');

test('saved remote sessions are available only to the app top frame, never dashboard frames or popups', () => {
  const frame = { url: 'http://127.0.0.1:18743/crew' };
  const contents = { id: 4, mainFrame: frame };
  const origin = 'http://127.0.0.1:18743';
  const request = { webContentsId: 4, frame, resourceType: 'xhr', url: origin + '/api/connections/abc/api/events' };
  assert.equal(connectionRequest(request, contents, origin), true);
  for (const change of [
    { frame: { url: frame.url } }, // same-origin iframe, different frame
    { webContentsId: 5 }, { resourceType: 'mainFrame' }, { resourceType: 'subFrame' },
    { url: 'https://example.com/api/connections/abc/api/events' },
    { url: origin + '/api/auth/me' },
  ]) assert.equal(connectionRequest({ ...request, ...change }, contents, origin), false);
  // #3807: a socket gets proof only for an account's sign-in window on a connected server.
  const ws = origin.replace('http:', 'ws:');
  const signIn = { ...request, resourceType: 'webSocket', url: ws + '/api/connections/abc/api/provider-setup/sessions/s1/stream' };
  assert.equal(connectionRequest(signIn, contents, origin), true);
  for (const url of [signIn.url.replace('/stream', ''), ws + '/api/connections/abc/api/events'])
    assert.equal(connectionRequest({ ...signIn, url }, contents, origin), false);
  assert.equal(connectionRequest({ ...signIn, frame: { url: frame.url } }, contents, origin), false);

  let beforeHeaders;
  installDesktopConnections({ session: { webRequest: { onBeforeSendHeaders: (_, cb) => { beforeHeaders = cb; } } },
    ipcMain: { on() {}, handle() {} }, getWindow: () => ({ webContents: contents }), getOrigin: () => origin, secret: 'app-proof' });
  beforeHeaders({ ...request, frame: { url: frame.url }, requestHeaders: { 'x-agentworks-desktop': 'forged' } }, result => {
    assert.equal(Object.keys(result.requestHeaders).length, 0);
  });
  beforeHeaders({ ...request, requestHeaders: {} }, result => {
    assert.equal(result.requestHeaders['X-AgentWorks-Desktop'], 'app-proof');
  });
});

// #2831: WebSocket requests were never given the app's proof, even from
// its own top frame. Do not grant it to a dashboard, another port or sockets.
test('project Terminal websocket gets proof only in the live app top frame', () => {
  const origin = 'http://127.0.0.1:18743';
  const frame = { url: origin + '/crew' }, contents = { id: 4, mainFrame: frame };
  const request = { webContentsId: 4, frame, resourceType: 'webSocket', url: 'ws://127.0.0.1:18743/api/connections/saved/api/agent-profiles/work/projects/project/shell/stream' };
  assert.equal(connectionRequest(request, contents, origin), true);
  // #3383: a server project's live browser view streams the same way; its other browser routes do not.
  const browser = request.url.replace('/agent-profiles/work/projects/project/shell/stream', '/browser/live/session/stream');
  assert.equal(connectionRequest({ ...request, url: browser }, contents, origin), true);
  for (const change of [
    { url: browser.replace('/stream', '/recording') },
    { url: browser.replace('/session/', '/a/b/') },
    { frame: { url: frame.url } }, { webContentsId: 5 },
    { url: request.url.replace(':18743', ':18744') },
    { url: 'ws://127.0.0.1:18743/api/connections/saved/api/other/socket' },
    { url: request.url.replace('ws:', 'wss:') },
  ]) assert.equal(connectionRequest({ ...request, ...change }, contents, origin), false);
  let beforeHeaders, filter;
  installDesktopConnections({ session: { webRequest: { onBeforeSendHeaders: (urls, cb) => { filter = urls; beforeHeaders = cb; } } },
    ipcMain: { on() {}, handle() {} }, getWindow: () => ({ webContents: contents }), getOrigin: () => origin, secret: 'app-proof' });
  assert.ok(filter.urls.includes('ws://127.0.0.1/*'));
  beforeHeaders({ ...request, requestHeaders: {} }, result => assert.equal(result.requestHeaders['X-AgentWorks-Desktop'], 'app-proof'));
  beforeHeaders({ ...request, frame: { url: frame.url }, requestHeaders: { 'X-AgentWorks-Desktop': 'forged' } }, result => assert.equal(result.requestHeaders['X-AgentWorks-Desktop'], undefined));
});

// PLAT-746-207: a restart must never stamp the retired port or the startup gap.
test('connection proof follows the live server and is absent during restart', () => {
  let origin = 'http://127.0.0.1:18743', beforeHeaders;
  const frame = { url: origin + '/projects' }, contents = { id: 4, mainFrame: frame };
  installDesktopConnections({ session: { webRequest: { onBeforeSendHeaders: (_, cb) => { beforeHeaders = cb; } } },
    ipcMain: { on() {}, handle() {} }, getWindow: () => ({ webContents: contents }), getOrigin: () => origin, secret: 'app-proof' });
  const request = url => new Promise(resolve => beforeHeaders({ webContentsId: 4, frame, resourceType: 'xhr', url,
    requestHeaders: { 'X-AgentWorks-Desktop': 'forged' } }, value => resolve(value.requestHeaders['X-AgentWorks-Desktop'])));
  return (async () => {
    const retired = origin + '/api/desktop-connections';
    assert.equal(await request(retired), 'app-proof');
    origin = null;
    assert.equal(await request(retired), undefined);
    origin = 'http://127.0.0.1:18744'; frame.url = origin + '/projects';
    assert.equal(await request(retired), undefined);
    assert.equal(await request(origin + '/api/desktop-connections'), 'app-proof');
  })();
});

// Inspect the real initial child environment with ps, not just process.env after cleanup.
test('desktop bootstrap goes over fd 3 and is absent from process lists and workspace children', async () => {
  const { withoutDesktopBootstrap, spawnWithBootstrap } = require('./connections');
  const { spawnSync } = require('node:child_process');
  const env = { PATH: process.env.PATH, AUTH_SECRET: 'inherited-auth', AGENTWORKS_DESKTOP_SECRET: 'inherited', AGENTWORKS_DESKTOP_HOST: 'stale' };
  const workspaceEnv = withoutDesktopBootstrap(env);
  const workspace = spawnSync(process.execPath, ['-e', "process.exit(Object.keys(process.env).some(k => k.startsWith('AGENTWORKS_DESKTOP_') || k === 'AUTH_SECRET') ? 1 : 0)"], { env: workspaceEnv });
  assert.equal(workspace.status, 0);
  const payload = { secret: 'proof-canary-917', host: '127.0.0.1:49152', auth_secret: 'auth-canary-582' };
  const child = spawnWithBootstrap(process.execPath, ['-e', `
    const fs = require('node:fs');
    const data = JSON.parse(fs.readFileSync(3, 'utf8')); fs.closeSync(3);
    if (!data.secret || !data.auth_secret || data.host !== '127.0.0.1:49152') process.exit(1);
    process.stdout.write('ready\\n'); setInterval(() => {}, 1000);
  `], { env }, payload);
  try {
    const [ready] = await once(child.stdout, 'data');
    assert.match(ready.toString(), /ready/);
    const listing = spawnSync('ps', ['eww', '-p', String(child.pid)], { encoding: 'utf8' });
    assert.equal(listing.status, 0);
    for (const value of ['AGENTWORKS_DESKTOP_', 'AUTH_SECRET=', payload.secret, payload.auth_secret, 'inherited-auth']) {
      assert.equal(listing.stdout.includes(value), false, 'bootstrap exposed by ps');
    }
  } finally { child.kill(); await once(child, 'exit'); }
});

// PLAT-746-213: Vite and the agent listen on different origins in the local launcher.
test('development window selects connections on Vite and sends proof only to its backend', async () => {
  const origin = 'http://127.0.0.1:18743', appOrigin = 'http://127.0.0.1:51733';
  const frame = { url: appOrigin + '/crew' }, contents = { id: 4, mainFrame: frame };
  let beforeHeaders, getConnection, getApiOrigin, openConnection, loaded;
  let proof = 'app-proof';
  installDesktopConnections({ session: { webRequest: { onBeforeSendHeaders: (_, cb) => { beforeHeaders = cb; } } },
    ipcMain: { on: (name, cb) => { if (name === 'get-desktop-connection') getConnection = cb; else if (name === 'get-desktop-api-origin') getApiOrigin = cb; }, handle: (_, cb) => { openConnection = cb; } },
    getWindow: () => ({ webContents: contents, loadURL: async url => { loaded = url; } }),
    getOrigin: () => origin, getAppOrigin: () => appOrigin, getSecret: async () => { if (!proof) throw new Error('backend stopped'); return proof; } });
  const event = { sender: contents, senderFrame: frame };
  getConnection(event);
  assert.equal(event.returnValue, 'local');
  getApiOrigin(event);
  assert.equal(event.returnValue, origin);
  const iframe = { sender: contents, senderFrame: { url: frame.url } };
  getApiOrigin(iframe);
  assert.equal(iframe.returnValue, null);
  // Exercise the real preload: its isolated world has no page runtime config.
  let bridge;
  require('node:vm').runInNewContext(require('node:fs').readFileSync(require.resolve('../preload'), 'utf8'), {
    require: () => ({
      contextBridge: { exposeInMainWorld: (_name, value) => { bridge = value; } },
      ipcRenderer: { sendSync: name => {
        if (name === 'get-walkthrough-dismissals') return [];
        const e = { sender: contents, senderFrame: frame };
        (name === 'get-desktop-api-origin' ? getApiOrigin : getConnection)(e);
        return e.returnValue;
      } },
    }),
    process: { platform: "darwin" },
    window: { location: { origin: appOrigin } },
  });
  assert.equal(bridge.getDesktopApiBaseUrl(), origin);
  assert.equal(bridge.getApiBaseUrl(), appOrigin);
  const request = { webContentsId: 4, frame, resourceType: 'xhr', requestHeaders: {} };
  for (const [url, expected] of [[origin + '/api/desktop-connections', 'app-proof'], [appOrigin + '/api/desktop-connections', undefined], ['http://127.0.0.1:18744/api/desktop-connections', undefined]]) {
    const result = await new Promise(resolve => beforeHeaders({ ...request, url }, resolve));
    assert.equal(result.requestHeaders['X-AgentWorks-Desktop'], expected);
  }
  beforeHeaders({ ...request, frame: { url: frame.url }, url: origin + '/api/desktop-connections' }, result => assert.equal(result.requestHeaders['X-AgentWorks-Desktop'], undefined));
  proof = 'restarted-proof';
  const restarted = await new Promise(resolve => beforeHeaders({ ...request, url: origin + '/api/desktop-connections' }, resolve));
  assert.equal(restarted.requestHeaders['X-AgentWorks-Desktop'], proof);
  proof = '';
  const stopped = await new Promise(resolve => beforeHeaders({ ...request, url: origin + '/api/desktop-connections' }, resolve));
  assert.equal(stopped.cancel, true);
  await openConnection(event, 'a'.repeat(32), '/projects/example');
  assert.equal(loaded, appOrigin + '/projects/example');
  // PLAT-746-820: switching to a member copy retains the agent/panel link.
  await openConnection(event, 'local', '/projects/member-local?view=files&agent=agent-stable');
  assert.equal(loaded, appOrigin + '/projects/member-local?view=files&agent=agent-stable');
  // #3749: the start page ('/') must open, or the window stays on another server's connection.
  await openConnection(event, 'local', '/')
  assert.equal(loaded, appOrigin + '/');
  for (const path of ['//example.com/projects', '/projects/../private', '/projects/member-local?redirect=https://example.com']) {
    await assert.rejects(openConnection(event, 'local', path), /Unknown project/);
  }

});

// PLAT-856-561: split development never connected the Mac notification stream.
// Exercise the real private-socket reader, login and SSE client over real sockets.
test('split desktop gets notifications again after its backend restarts with fresh proof', { timeout: 15000 }, async t => {
  const http = require('node:http'), net = require('node:net');
  const fs = require('node:fs'), os = require('node:os'), path = require('node:path');
  const { startNotifyStream, developmentNotifyHeaders } = require('./notify');
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'aw-notify-'));
  fs.chmodSync(directory, 0o700);
  const socketPath = path.join(directory, 'desktop.sock');
  const appOrigin = 'http://127.0.0.1:51733';
  let origin, server, response, epoch = 1, signIns = 0, proofs = 0, streams = 0;
  const delivered = [], logs = [];
  const proof = () => String(epoch).repeat(64);
  const ipc = net.createServer(connection => {
    let body = '';
    connection.on('data', chunk => { body += chunk; });
    connection.on('end', () => {
      assert.equal(JSON.parse(body).app_origin, appOrigin);
      proofs++;
      connection.end(JSON.stringify({ api_origin: origin, app_origin: appOrigin, secret: proof() }));
    });
  });
  ipc.listen(socketPath); await once(ipc, 'listening'); fs.chmodSync(socketPath, 0o600);
  let stop;
  t.after(async () => {
    stop?.(); server?.closeAllConnections();
    if (server?.listening) await new Promise(resolve => server.close(resolve));
    await new Promise(resolve => ipc.close(resolve));
    fs.rmSync(directory, { recursive: true, force: true });
  });
  const start = async () => {
    server = http.createServer((req, res) => {
      if (req.url === '/api/auth/login') {
        signIns++; req.resume();
        res.end(JSON.stringify({ token: `local-session-${epoch}` })); return;
      }
      assert.equal(req.url, '/api/desktop/notify-stream');
      assert.equal(req.headers.origin, appOrigin);
      assert.equal(req.headers['x-agentworks-desktop'], proof());
      assert.equal(req.headers.authorization, `Bearer local-session-${epoch}`);
      streams++; response = res;
      res.writeHead(200, { 'Content-Type': 'text/event-stream' });
      const event = `event: notify\ndata: ${JSON.stringify({ title: `Finished ${epoch}`, event: 'finished' })}\n\n`;
      res.write('event: ready\ndata: {}\n\n' + event.slice(0, 20));
      setImmediate(() => res.write(event.slice(20)));
    });
    server.listen(0, '127.0.0.1'); await once(server, 'listening');
    origin = `http://127.0.0.1:${server.address().port}`;
  };
  const waitFor = async count => {
    const deadline = Date.now() + 10000;
    while (delivered.length < count && Date.now() < deadline) await new Promise(resolve => setTimeout(resolve, 20));
    assert.equal(delivered.length, count, logs.join('\n'));
  };
  await start();
  stop = startNotifyStream({ getOrigin: () => origin,
    getHeaders: apiOrigin => developmentNotifyHeaders(socketPath, apiOrigin, appOrigin),
    show: message => delivered.push(message.title), log: line => logs.push(line) });
  await waitFor(1);
  origin = null; response.destroy(); server.closeAllConnections();
  await new Promise(resolve => server.close(resolve));
  epoch++; await start(); await waitFor(2);
  assert.deepEqual(delivered, ['Finished 1', 'Finished 2']);
  assert.equal(signIns, 2); assert.equal(proofs, 2); assert.equal(streams, 2);
  assert.ok(logs.some(line => line.includes('stream=retry')));
  assert.ok(logs.every(line => !line.includes('local-session-') && !line.includes(proof())));
  stop();
});

// #3383: a notification for a Crew, on this Mac or a server, opens it in the window without reloading it.
test('a notification click opens a Crew in place while the window is on this Mac', async () => {
  const sent = [], loaded = [];
  const contents = { id: 1, mainFrame: {}, send: (name, value) => sent.push([name, value]) };
  const api = installDesktopConnections({ session: { webRequest: { onBeforeSendHeaders: () => {} } }, ipcMain: { on: () => {}, handle: () => {} },
    getWindow: () => ({ webContents: contents, loadURL: async url => { loaded.push(url); } }), getOrigin: () => 'http://127.0.0.1:1', secret: 'proof' });
  const server = '0123456789abcdef0123456789abcdef';
  await api.open(server, '/projects/remote-crew?agent=helper');
  assert.deepEqual(sent, [['open-project-in-place', { connection: server, route: '/projects/remote-crew?agent=helper' }]]);
  assert.deepEqual(loaded, []);
  // Other pages still switch the window to that server.
  await api.open(server, '/');
  assert.deepEqual(loaded, ['http://127.0.0.1:1/']);
});

test('Brain cannot switch the main window away from the desktop', async () => {
  const origin = 'http://127.0.0.1:18743';
  const frame = { url: origin + '/projects' };
  const contents = { mainFrame: frame };
  const event = { sender: contents, senderFrame: frame };
  let open, loaded;
  installDesktopConnections({ session: { webRequest: { onBeforeSendHeaders() {} } },
    ipcMain: { on() {}, handle(name, fn) { if (name === 'open-desktop-connection') open = fn; } },
    getWindow: () => ({ webContents: contents, loadURL(url) { loaded = url; } }), getOrigin: () => origin });
  const id = 'a'.repeat(32);
  await assert.rejects(open(event, 'local', '/brain'), /Unknown project/);
  await assert.rejects(open(event, id, '/brain?agent=x'), /Unknown project/);
  await assert.rejects(open({ ...event, senderFrame: { ...frame } }, id, '/brain'), /main app window/);
  await assert.rejects(open(event, id, '/brain'), /Unknown project/);
  assert.equal(loaded, undefined);
  await open(event, id, '/projects/example');
  assert.equal(loaded, origin + '/projects/example');
});
