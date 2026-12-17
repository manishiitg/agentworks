const { test } = require('node:test');
const assert = require('node:assert/strict');
const { mkdtempSync, writeFileSync, rmSync } = require('node:fs');
const { tmpdir } = require('node:os');
const { join } = require('node:path');
const { spawn } = require('node:child_process');
const { createHelperTracker } = require('./claude_sdk_bridge.cjs');

test('PLAT-746-1008 explicit skill occupies the last text block without losing images or arguments', () => {
  const { sdkUserContent } = require('./claude_sdk_bridge.cjs');
  assert.equal(sdkUserContent({ skill_name: 'review', text: 'Inspect this change\n/another is an argument' }), '/review\nInspect this change\n/another is an argument');
  const blocks = sdkUserContent({ skill_name: 'review', text: 'Inspect this image', images: [{ mediaType: 'image/png', data: 'pixels' }] });
  assert.equal(blocks[0].type, 'image');
  assert.deepEqual(blocks.at(-1), { type: 'text', text: '/review\nInspect this image' });
});

test('#3189 an attached PDF is a document block and images stay image blocks', () => {
  const { sdkUserContent } = require('./claude_sdk_bridge.cjs');
  const blocks = sdkUserContent({ text: 'Summarise these', images: [{ mediaType: 'application/pdf', data: 'pdf' }, { mediaType: 'image/png', data: 'pixels' }] });
  assert.deepEqual(blocks[0], { type: 'text', text: 'Summarise these' });
  assert.deepEqual(blocks[1], { type: 'document', source: { type: 'base64', media_type: 'application/pdf', data: 'pdf' } });
  assert.equal(blocks[2].type, 'image');
});

test('PLAT-872 native helper bookends ignore shell/ambient tasks and late runs', () => {
  const events = [], tracker = createHelperTracker(event => events.push(event.helper));
  const system = (subtype, extra) => tracker.observe({ type: 'system', subtype, ...extra });
  system('background_tasks_changed', { tasks: [
    { task_id: 'shell', task_type: 'local_bash' },
    { task_id: 'watcher', task_type: 'local_agent', ambient: true },
    { task_id: 'helper', run_id: '1', task_type: 'local_agent', description: 'Check parser' },
  ] });
  assert.equal(tracker.running(), true);
  system('task_notification', { task_id: 'helper', run_id: '1', status: 'completed' });
  system('background_tasks_changed', { tasks: [{ task_id: 'helper', run_id: '1' }] });
  assert.equal(tracker.running(), false);
  system('task_started', { task_id: 'helper', run_id: '2', task_type: 'local_agent' });
  system('task_notification', { task_id: 'helper', run_id: '1', status: 'failed' });
  assert.equal(tracker.running(), true);
  system('task_progress', { task_id: 'helper', run_id: '2' });
  system('task_notification', { task_id: 'helper', run_id: '2', status: 'stopped' });
  assert.deepEqual(events.map(event => event.state), ['started', 'finished', 'started', 'progress', 'interrupted']);
});

test('PLAT-872 async Agent without run_in_background survives parent result, accepts steer, and delivers completion', { timeout: 5000 }, async t => {
  const folder = mkdtempSync(join(tmpdir(), 'sdk-helper-'));
  t.after(() => rmSync(folder, { recursive: true, force: true }));
  // Same official query interface and native messages; no model or credentials.
  writeFileSync(join(folder, 'sdk.mjs'), `
export function query({ prompt, options }) {
  if (options.thinking?.type !== 'adaptive' || options.thinking?.display !== 'summarized' || options.extraArgs?.['thinking-display'] !== 'summarized') throw new Error('thinking summaries not requested');
  const iterator = (async function* () {
    const first = await prompt.next();
    yield { type: 'system', subtype: 'init', session_id: 'native-test' };
    yield { type: 'stream_event', event: { type: 'content_block_delta', delta: { type: 'thinking_delta', thinking: 'Checking the parser.' } } };
    yield { type: 'assistant', message: { content: [{ type: 'tool_use', id: 'agent-tool', name: 'Agent', input: { description: 'Check parser' } }] } };
    yield { type: 'system', subtype: 'task_started', task_type: 'local_agent', task_id: 'helper', run_id: '1', tool_use_id: 'agent-tool', description: 'Check parser' };
    yield { type: 'result', result: 'Helper is working', user_message_uuids: [first.value.uuid] };
    const steer = await prompt.next();
    if (steer.done) throw new Error('parent closed before helper completion');
    yield { type: 'user', uuid: steer.value.uuid };
    yield { type: 'system', subtype: 'task_notification', task_id: 'helper', run_id: '1', status: 'completed' };
    yield { type: 'result', result: 'Parser reviewed with your steer', user_message_uuids: [steer.value.uuid] };
  })();
  iterator.close = () => {};
  return iterator;
}`);
  const child = spawn(process.execPath, [join(__dirname, 'claude_sdk_bridge.cjs'), join(folder, 'sdk.mjs'), 'unused'], { stdio: ['pipe', 'pipe', 'pipe'], env: { ...process.env, AGENTWORKS_CLI_LAUNCH: '' } });
  t.after(() => child.kill());
  const events = []; let pending = '', stderr = '';
  child.stderr.on('data', data => stderr += data);
  child.stdout.on('data', data => {
    pending += data;
    while (pending.includes('\n')) {
      const end = pending.indexOf('\n'), line = pending.slice(0, end); pending = pending.slice(end + 1);
      const event = JSON.parse(line); events.push(event);
      if (event.type === 'result' && event.result === 'Helper is working') {
        assert.equal(event.sdk_continues, true);
        child.stdin.write(JSON.stringify({ type: 'steer', id: 'new-direction', text: 'Also check errors' }) + '\n');
      }
    }
  });
  const finished = new Promise((resolve, reject) => { child.once('error', reject); child.once('exit', code => code === 0 ? resolve() : reject(new Error(stderr || 'bridge failed'))); });
  child.stdin.write(JSON.stringify({ type: 'prompt', text: 'Delegate parser review' }) + '\n');
  await finished;
  assert.ok(events.some(event => event.type === 'stream_event' && event.event?.delta?.thinking === 'Checking the parser.'));
  assert.deepEqual(events.filter(event => event.type === 'sdk_helper').map(event => event.helper.state), ['started', 'finished']);
  assert.ok(events.some(event => event.type === 'sdk_control_result' && event.id === 'new-direction' && !event.is_error));
  const result = events.filter(event => event.type === 'result').at(-1);
  assert.equal(result.result, 'Parser reviewed with your steer');
  assert.equal(result.sdk_continues, false);
  assert.notEqual(result.sdk_parked_turn, true);
});

test('PLAT-746-899 Claude wakes itself after its background command; the host adopts that turn', { timeout: 5000 }, async t => {
  const folder = mkdtempSync(join(tmpdir(), 'sdk-wake-'));
  t.after(() => rmSync(folder, { recursive: true, force: true }));
  // The official SDK starts a turn on its own when a background task finishes (seen live 12 Nov).
  writeFileSync(join(folder, 'sdk.mjs'), `
export function query({ prompt }) {
  const iterator = (async function* () {
    const first = await prompt.next();
    yield { type: 'system', subtype: 'init', session_id: 'native-test' };
    yield { type: 'assistant', message: { content: [{ type: 'tool_use', id: 'bg-tool', name: 'Bash', input: { command: 'sleep 25', run_in_background: true } }] } };
    yield { type: 'system', subtype: 'background_tasks_changed', tasks: [{ task_id: 'bg', run_id: '1', tool_use_id: 'bg-tool' }] };
    yield { type: 'result', result: 'Started it', user_message_uuids: [first.value.uuid] };
    yield { type: 'system', subtype: 'task_notification', task_id: 'bg', run_id: '1', status: 'completed' };
    yield { type: 'system', subtype: 'background_tasks_changed', tasks: [] };
    yield { type: 'assistant', message: { content: [{ type: 'text', text: 'Its output was DONE' }] } };
    await new Promise(resolve => setTimeout(resolve, 200));
    yield { type: 'result', result: 'Its output was DONE' };
  })();
  iterator.close = () => {};
  return iterator;
}`);
  const child = spawn(process.execPath, [join(__dirname, 'claude_sdk_bridge.cjs'), join(folder, 'sdk.mjs'), 'unused'], { stdio: ['pipe', 'pipe', 'pipe'], env: { ...process.env, AGENTWORKS_CLI_LAUNCH: '' } });
  t.after(() => child.kill());
  const events = []; let pending = '', stderr = '';
  child.stderr.on('data', data => stderr += data);
  child.stdout.on('data', data => {
    pending += data;
    while (pending.includes('\n')) {
      const end = pending.indexOf('\n'), line = pending.slice(0, end); pending = pending.slice(end + 1);
      const event = JSON.parse(line); events.push(event);
      // The host sees Claude's own turn start and adopts it, as the Go session does.
      if (event.type === 'assistant' && event.sdk_parked_turn) child.stdin.write(JSON.stringify({ type: 'adopt' }) + '\n');
    }
  });
  const finished = new Promise((resolve, reject) => { child.once('error', reject); child.once('exit', code => code === 0 ? resolve() : reject(new Error(stderr || 'bridge failed'))); });
  child.stdin.write(JSON.stringify({ type: 'prompt', text: 'Run sleep 25 in the background' }) + '\n');
  await finished;
  const results = events.filter(event => event.type === 'result');
  assert.equal(results[0].sdk_parked, true);
  // Adopted: the wake's result is the host's turn (not dropped as a parked turn), and with no task left the session ends.
  assert.equal(results.at(-1).result, 'Its output was DONE');
  assert.notEqual(results.at(-1).sdk_parked_turn, true);
  assert.equal(results.at(-1).sdk_parked, undefined);
});

// PLAT-746-941: preserve per-task reports; a shell command has no invented
// model count and must not change the existing foreground hold decision.
test('background task progress retains only its own usage and real bookends', () => {
  const updates = [], tasks = createHelperTracker(event => updates.push(event.helper), true);
  const send = (subtype, task_id, extra = {}) => tasks.observe({ type: 'system', subtype, task_id, run_id: '1', ...extra });
  tasks.observe({ type: 'assistant', message: { content: [{ type: 'tool_use', id: 'shell-tool', name: 'Bash', input: { command: 'deploy.sh verify', run_in_background: true } }] } });
  send('task_started', 'shell', { task_type: 'local_bash', tool_use_id: 'shell-tool' });
  assert.equal(tasks.running(), false);
  send('task_started', 'agent-a', { task_type: 'local_agent' });
  send('task_started', 'agent-b', { task_type: 'local_agent' });
  send('task_progress', 'agent-a', { usage: { total_tokens: 18400, duration_ms: 134000 } });
  send('task_progress', 'agent-b', { usage: { total_tokens: 500, duration_ms: 1000 } });
  send('task_notification', 'agent-a', { status: 'completed', usage: { total_tokens: 24100, duration_ms: 182000 } });
  send('task_notification', 'shell', { status: 'completed' });
  assert.equal(updates.findLast(task => task.task_id === 'agent-a').total_tokens, 24100);
  assert.equal(updates.findLast(task => task.task_id === 'agent-b').total_tokens, 500);
  assert.equal(updates.findLast(task => task.task_id === 'shell').total_tokens, undefined);
  assert.equal(updates.findLast(task => task.task_id === 'shell').state, 'finished');
  assert.equal(tasks.running(), true); // agent-b, not the finished shell
});

// Ordinary CLI-managed Bash ids must not become extra background rows.
test('shell rows require explicit background or an observed timeout', () => {
  for (const mode of ['ordinary', 'explicit', 'auto']) {
    const updates = [], tracker = createHelperTracker(e => updates.push(e.helper), true);
    tracker.observe({ type: 'assistant', message: { content: [{ type: 'tool_use', id: 'bash', name: 'Bash', input: { command: 'deploy.sh verify', run_in_background: mode === 'explicit' } }] } });
    tracker.observe({ type: 'user', toolUseResult: { backgroundTaskId: 'bg', ...(mode === 'auto' ? { timedOutAfterMs: 1000 } : {}) }, message: { content: [{ type: 'tool_result', tool_use_id: 'bash' }] } });
    tracker.observe({ type: 'system', subtype: 'task_started', task_type: 'local_bash', tool_use_id: 'bash', task_id: 'bg', run_id: '1' });
    tracker.observe({ type: 'system', subtype: 'task_notification', task_type: 'local_bash', tool_use_id: 'bash', task_id: 'bg', run_id: '1', status: 'completed' });
    assert.equal(updates.length, mode === 'ordinary' ? 0 : 2);
    for (const task of updates) { assert.equal(task.command, 'deploy.sh verify'); assert.equal(task.background_mode, mode); }
    assert.equal(tracker.running(), false);
  }
});

test('helper type and description follow task-owned live progress without a poller', () => {
  const updates = [], tracker = createHelperTracker(e => updates.push(e.helper), true);
  tracker.observe({ type: 'assistant', message: { content: [{ type: 'tool_use', id: 'explore-tool', name: 'Agent', input: { subagent_type: 'Explore', description: 'Find routing code', run_in_background: true } }] } });
  tracker.observe({ type: 'system', subtype: 'task_started', task_id: 'explore', tool_use_id: 'explore-tool', task_type: 'local_agent', run_id: '1' });
  tracker.observe({ type: 'system', subtype: 'task_progress', task_id: 'explore', tool_use_id: 'explore-tool', run_id: '1', description: 'Grepping coding.go', usage: { total_tokens: 154200, duration_ms: 288000 } });
  const latest = updates.at(-1);
  assert.equal(latest.helper_type, 'Explore');
  assert.equal(latest.helper_description, 'Find routing code');
  assert.equal(latest.current_step, 'Grepping coding.go');
  assert.equal(latest.total_tokens, 154200);
});

test('PLAT-746-941 task-free warm turns reuse one query and Stop closes its input', { timeout: 5000 }, async t => {
  const folder = mkdtempSync(join(tmpdir(), 'sdk-warm-'));
  t.after(() => rmSync(folder, { recursive: true, force: true }));
  writeFileSync(join(folder, 'sdk.mjs'), `
let queries = 0;
export function query({ prompt }) {
  if (++queries !== 1) throw new Error('reopened the query');
  const iterator = (async function* () {
    yield { type: 'system', subtype: 'init', session_id: 'same-native-session' };
    for await (const message of prompt) {
      yield { type: 'result', result: message.message.content, user_message_uuids: [message.uuid] };
    }
  })();
  iterator.close = () => {};
  return iterator;
}`);
  const child = spawn(process.execPath, [join(__dirname, 'claude_sdk_bridge.cjs'), join(folder, 'sdk.mjs'), 'unused'], { stdio: ['pipe', 'pipe', 'pipe'], env: { ...process.env, AGENTWORKS_CLI_LAUNCH: '' } });
  t.after(() => child.kill());
  const events = []; let pending = '', stderr = '';
  const send = request => child.stdin.write(JSON.stringify(request) + '\n');
  child.stderr.on('data', data => stderr += data);
  child.stdout.on('data', data => {
    pending += data;
    while (pending.includes('\n')) {
      const end = pending.indexOf('\n'), line = pending.slice(0, end); pending = pending.slice(end + 1);
      const event = JSON.parse(line); events.push(event);
      if (event.type === 'result') {
        if (event.result === 'first') send({ type: 'prompt', text: 'second', keep_warm: true });
        else send({ type: 'stop_background', id: 'stop' });
      }
    }
  });
  const finished = new Promise((resolve, reject) => { child.once('error', reject); child.once('exit', code => code === 0 ? resolve() : reject(new Error(stderr || 'bridge failed'))); });
  send({ type: 'prompt', text: 'first', keep_warm: true });
  await finished;
  assert.equal(events.filter(event => event.type === 'system' && event.subtype === 'init').length, 1);
  assert.deepEqual(events.filter(event => event.type === 'result').map(event => event.result), ['first', 'second']);
  for (const result of events.filter(event => event.type === 'result')) {
    assert.equal(result.sdk_continues, false);
    assert.equal(result.sdk_parked, true);
    assert.ok(result.sdk_warm_memory.bridge_rss_bytes > 0);
  }
  assert.ok(events.some(event => event.type === 'sdk_control_result' && event.id === 'stop'));
});

// Also: only the person's own text is marked human; auto mode reads a human message as consent (SDK 0.3.337).
test('PLAT-746-1000 native images reach prompt and steer but never echo into host events; only person-typed input is human', { timeout: 5000 }, async t => {
  const folder = mkdtempSync(join(tmpdir(), 'sdk-images-'));
  t.after(() => rmSync(folder, { recursive: true, force: true }));
  const data = Buffer.from('native-image-fixture').toString('base64');
  writeFileSync(join(folder, 'sdk.mjs'), `
export function query({ prompt }) {
  const iterator = (async function* () {
    for (const [expected, human] of [['Inspect this file', true], ['A follow-up', false]]) {
      const next = await prompt.next();
      if ((next.value.origin?.kind === 'human') !== human) throw new Error('wrong origin for ' + expected);
      const content = next.value.message.content;
      if (!Array.isArray(content) || content[0]?.text !== expected || content[1]?.type !== 'image' || content[1]?.source?.type !== 'base64' || content[1]?.source?.media_type !== 'image/png' || content[1]?.source?.data !== '${data}') throw new Error('native image content lost');
      yield { type: 'user', uuid: next.value.uuid, message: next.value.message };
    }
    yield { type: 'result', result: 'Images received' };
  })();
  iterator.close = () => {};
  return iterator;
}`);
  const child = spawn(process.execPath, [join(__dirname, 'claude_sdk_bridge.cjs'), join(folder, 'sdk.mjs'), 'unused'], { stdio: ['pipe', 'pipe', 'pipe'], env: { ...process.env, AGENTWORKS_CLI_LAUNCH: '' } });
  t.after(() => child.kill());
  const events = []; let pending = '', stderr = '', raw = '', sent = false;
  child.stderr.on('data', value => stderr += value);
  child.stdout.on('data', value => {
    raw += value; pending += value;
    while (pending.includes('\n')) {
      const end = pending.indexOf('\n'), event = JSON.parse(pending.slice(0, end)); pending = pending.slice(end + 1); events.push(event);
      if (event.type === 'user' && !sent) {
        sent = true;
        child.stdin.write(JSON.stringify({ type: 'steer', id: 'image-steer', text: 'A follow-up', images: [{ mediaType: 'image/png', data }] }) + '\n');
      }
    }
  });
  const finished = new Promise((resolve, reject) => { child.once('error', reject); child.once('exit', code => code === 0 ? resolve() : reject(new Error(stderr || 'bridge failed'))); });
  child.stdin.write(JSON.stringify({ type: 'prompt', text: 'Inspect this file', person: true, images: [{ mediaType: 'image/png', data }] }) + '\n');
  await finished;
  assert.equal(raw.includes(data), false, 'image bytes leaked through the user echo');
  assert.ok(events.some(event => event.type === 'sdk_control_result' && event.id === 'image-steer' && !event.is_error));
  assert.ok(events.some(event => event.type === 'result' && event.result === 'Images received'));
});

test('PLAT-746-1000 a kept SDK prompt iterator releases delivered image blocks', { timeout: 8000 }, async t => {
  const folder = mkdtempSync(join(tmpdir(), 'sdk-image-retention-'));
  t.after(() => rmSync(folder, { recursive: true, force: true }));
  writeFileSync(join(folder, 'sdk.mjs'), String.raw`
const tick = () => new Promise(resolve => setImmediate(resolve));
export function query({ prompt }) {
  let written = 0, firstID, secondID, imageRef;
  const transport = { write(serialized) {
    const message = JSON.parse(serialized);
    if (++written === 1) {
      if (message.message.content[1]?.source?.data?.length !== 1048576) throw new Error('image not written');
      firstID = message.uuid;
    } else {
      if (message.message.content !== 'Second warm turn') throw new Error('warm text changed');
      secondID = message.uuid;
    }
  } };
  // Mirror installed Agent SDK 0.3.311 streamInput: serialize/write each
  // yielded message, with no pending-message cache beyond that write.
  const pump = (async () => {
    for await (let message of prompt) {
      if (!imageRef) imageRef = new WeakRef(message.message.content[1]);
      await Promise.resolve(transport.write(JSON.stringify(message) + '\n'));
    }
  })();
  const iterator = (async function* () {
    while (written < 1) await tick();
    yield { type: 'user', uuid: firstID };
    yield { type: 'result', result: 'First image delivered', user_message_uuids: [firstID] };
    // Resume the input iterator and collect while the same native session is
    // parked, BEFORE a second prompt can overwrite its previous message.
    for (let i = 0; i < 8; i++) { await tick(); global.gc(); }
    await tick();
    if (imageRef.deref() !== undefined) throw new Error('delivered image retained while parked');
    yield { type: 'system', subtype: 'image_release_checked' };
    while (written < 2) await tick();
    yield { type: 'result', result: 'Second warm turn finished', user_message_uuids: [secondID] };
  })();
  iterator.close = () => {};
  return iterator;
}`);
  const child = spawn(process.execPath, ['--expose-gc', join(__dirname, 'claude_sdk_bridge.cjs'), join(folder, 'sdk.mjs'), 'unused'], { stdio: ['pipe', 'pipe', 'pipe'], env: { ...process.env, AGENTWORKS_CLI_LAUNCH: '' } });
  t.after(() => child.kill());
  let pending = '', stderr = '', released = false, finishedWarm = false;
  child.stderr.on('data', data => stderr += data);
  // The exit verdict reports the bridge error even if it closes a large write.
  child.stdin.on('error', () => {});
  child.stdout.on('data', data => {
    pending += data;
    while (pending.includes('\n')) {
      const end = pending.indexOf('\n'), event = JSON.parse(pending.slice(0, end)); pending = pending.slice(end + 1);
      if (event.type === 'system' && event.subtype === 'image_release_checked') {
        released = true;
        child.stdin.write(JSON.stringify({ type: 'prompt', keep_warm: true, text: 'Second warm turn' }) + '\n');
      }
      if (event.type === 'result' && event.result === 'Second warm turn finished') finishedWarm = true;
    }
  });
  const finished = new Promise((resolve, reject) => { child.once('error', reject); child.once('exit', code => code === 0 ? resolve() : reject(new Error(stderr || 'bridge failed'))); });
  child.stdin.write(JSON.stringify({ type: 'prompt', keep_warm: true, text: 'Inspect the image', images: [{ mediaType: 'image/png', data: 'A'.repeat(1048576) }] }) + '\n');
  await finished;
  assert.equal(released, true, 'image blocks were not released before the next warm prompt');
  assert.equal(finishedWarm, true, 'the same kept session failed its next turn');
});

test('PLAT-746-992 cached SDK suggestions arrive after result, skip first/unscoped/near-limit and never send themselves', { timeout: 5000 }, async t => {
  const folder = mkdtempSync(join(tmpdir(), 'sdk-next-prompt-'));
  t.after(() => rmSync(folder, { recursive: true, force: true }));
  writeFileSync(join(folder, 'sdk.mjs'), `
export function query({prompt,options}) {
  if (options.promptSuggestions !== true) throw new Error('native prediction option missing');
  let enabled = false;
  const iterator = (async function*(){
    for (let turn=1; turn<=4; turn++) {
      const input = await prompt.next();
      if (input.done) throw new Error('input closed early');
      if (input.value.message.content !== 'explicit input '+turn) throw new Error('prediction sent as input');
      yield {type:'result',result:'done '+turn,sample_enabled:enabled,user_message_uuids:[input.value.uuid]};
      if (enabled) yield {type:'prompt_suggestion',suggestion:'Check the diff',uuid:'suggestion-'+turn,session_id:'native'};
      if (turn===3) yield {type:'rate_limit_event',rate_limit_info:{status:'allowed_warning',rateLimitType:'five_hour',utilization:0.95}};
    }
  })();
  iterator.applyFlagSettings = async settings => {enabled=settings.promptSuggestionEnabled;};
  iterator.close = () => {};
  return iterator;
}`);
  const child=spawn(process.execPath,[join(__dirname,'claude_sdk_bridge.cjs'),join(folder,'sdk.mjs'),'unused'],{stdio:['pipe','pipe','pipe'],env:{...process.env,AGENTWORKS_CLI_LAUNCH:''}});
  t.after(()=>child.kill());
  const events=[];let pending='',stderr='';
  const send=turn=>child.stdin.write(JSON.stringify({type:'prompt',text:'explicit input '+turn,keep_warm:true,next_prompt_capable:true,next_prompt:turn>1&&turn!==3,next_prompt_turn:turn===3?'':'host-'+turn})+'\n');
  child.stderr.on('data',data=>stderr+=data);
  child.stdout.on('data',data=>{pending+=data;while(pending.includes('\n')){
    const end=pending.indexOf('\n'),event=JSON.parse(pending.slice(0,end));pending=pending.slice(end+1);events.push(event);
    if(event.type==='result'&&event.result==='done 1')send(2);
    if(event.type==='prompt_suggestion')send(3);
    if(event.type==='rate_limit_event')send(4);
  }});
  const finished=new Promise((resolve,reject)=>{child.once('error',reject);child.once('exit',code=>code===0?resolve():reject(new Error(stderr||'bridge failed')))});
  send(1);await finished;
  const results=events.filter(event=>event.type==='result');
  assert.deepEqual(results.map(event=>event.sample_enabled),[false,true,false,false]);
  const suggestions=events.filter(event=>event.type==='prompt_suggestion');
  assert.equal(suggestions.length,1);
  assert.equal(suggestions[0].sdk_prompt_turn,'host-2');
  assert.ok(events.indexOf(suggestions[0])>events.indexOf(results[1]));
});

test('warm turn setters await acknowledgements and patch only effortLevel', async () => {
  const { applySDKTurnSettings } = require('./claude_sdk_bridge.cjs');
  const calls = [], flags = { promptSuggestionEnabled: true };
  const run = {
    async setModel(value) { await Promise.resolve(); calls.push(['model', value]); },
    async setPermissionMode(value) { await Promise.resolve(); calls.push(['permission', value]); },
    async applyFlagSettings(value) { await Promise.resolve(); Object.assign(flags, value); calls.push(['flags', value]); },
  };
  const current = { model: 'one', permission_mode: 'dontAsk', effort: 'high' };
  const wanted = { model: 'two', permission_mode: 'plan', effort: null };
  await applySDKTurnSettings(run, current, wanted);
  assert.deepEqual(calls, [['model', 'two'], ['permission', 'plan'], ['flags', { effortLevel: null }]]);
  assert.deepEqual(current, wanted);
  assert.equal(flags.promptSuggestionEnabled, true);
  await applySDKTurnSettings(run, current, wanted);
  assert.equal(calls.length, 3);
  await assert.rejects(applySDKTurnSettings({ setModel: async () => { throw new Error('refused'); } }, current, { ...wanted, model: 'refused' }));
  assert.equal(current.model, 'two');
});

test('warm bridge applies changed controls before input and refuses input after a rejected setter', { timeout: 5000 }, async t => {
  const folder = mkdtempSync(join(tmpdir(), 'sdk-turn-controls-'));
  t.after(() => rmSync(folder, { recursive: true, force: true }));
  writeFileSync(join(folder, 'sdk.mjs'), `
export function query({prompt, options}) {
  const calls = []; let mode = options.permissionMode;
  if (options.allowDangerouslySkipPermissions !== true) throw new Error('missing future-mode capability');
  const iterator = (async function* () {
    yield {type:'system', subtype:'init', session_id:'same-native'};
    for await (const message of prompt) {
      yield {type:'result', result:JSON.stringify({text:message.message.content, mode, calls:[...calls]}), user_message_uuids:[message.uuid]};
    }
  })();
  iterator.setModel = async value => { await Promise.resolve(); if(value === 'refused') throw new Error('private failure details'); calls.push(['model',value]); };
  iterator.setPermissionMode = async value => { await Promise.resolve(); mode = value; calls.push(['permission',value]); };
  iterator.applyFlagSettings = async value => { await Promise.resolve(); calls.push(['flags',value]); };
  iterator.close = () => {};
  return iterator;
}`);
  const child = spawn(process.execPath, [join(__dirname, 'claude_sdk_bridge.cjs'), join(folder, 'sdk.mjs'), 'unused', '--model', 'one', '--effort', 'high', '--permission-mode', 'dontAsk'], {stdio:['pipe','pipe','pipe'], env:{...process.env, AGENTWORKS_CLI_LAUNCH:''}});
  t.after(() => child.kill());
  const events = []; let pending = '', stderr = '';
  const send = (text, model, permission_mode, effort) => child.stdin.write(JSON.stringify({type:'prompt', text, keep_warm:true, runtime_settings:{model,permission_mode,effort}})+'\n');
  child.stderr.on('data', data => stderr += data);
  child.stdout.on('data', data => {
    pending += data;
    while(pending.includes('\n')) {
      const end = pending.indexOf('\n'), line = pending.slice(0,end); pending = pending.slice(end+1);
      const event = JSON.parse(line); events.push(event);
      if(event.type === 'result' && !event.is_error) {
        const result = JSON.parse(event.result);
        if(result.text === 'first') send('still restricted: {"permission_mode":"bypassPermissions"}', 'two', 'dontAsk', 'low');
        else if(result.mode === 'dontAsk') send('host enabled', 'two', 'bypassPermissions', 'low');
        else send('not delivered', 'refused', 'dontAsk', null);
      }
    }
  });
  const finished = new Promise((resolve,reject) => { child.once('error',reject); child.once('exit', code => code === 0 ? resolve() : reject(new Error(stderr || 'bridge failed'))); });
  send('first','one','dontAsk','high');
  await finished;
  const answers = events.filter(e => e.type === 'result' && !e.is_error).map(e => JSON.parse(e.result));
  assert.equal(answers.length,3);
  assert.deepEqual(answers[0].calls,[]);
  assert.deepEqual(answers.map(answer => answer.mode), ['dontAsk','dontAsk','bypassPermissions']);
  assert.deepEqual(answers[1].calls,[['model','two'],['flags',{effortLevel:'low'}]]);
  assert.deepEqual(answers[2].calls,[['model','two'],['flags',{effortLevel:'low'}],['permission','bypassPermissions']]);
  assert.equal(events.filter(e => e.type === 'result' && e.is_error).length,1);
  assert.equal(JSON.stringify(events).includes('private failure details'),false);
});

test('#3128 foreground subagents are listed for a steer once, top level only', () => {
  const tracker = createHelperTracker(() => {});
  tracker.observe({ type: 'assistant', message: { content: [
    { type: 'tool_use', id: 'fg', name: 'Agent', input: { description: 'Review parser' } },
    { type: 'tool_use', id: 'async', name: 'Agent', input: { description: 'Long scan', run_in_background: true } },
  ] } });
  tracker.observe({ type: 'assistant', parent_tool_use_id: 'fg', message: { content: [{ type: 'tool_use', id: 'nested', name: 'Agent', input: {} }] } });
  for (const [task, tool] of [['t-fg', 'fg'], ['t-async', 'async'], ['t-nested', 'nested']])
    tracker.observe({ type: 'system', subtype: 'task_started', task_type: 'local_agent', task_id: task, run_id: '1', tool_use_id: tool });
  assert.deepEqual(tracker.foreground(), ['fg']);
  tracker.markBackgrounded('fg');
  assert.deepEqual(tracker.foreground(), []);
});

test('#3128 moving subagents aside is bounded and best effort', async () => {
  const { moveForegroundHelpersAside } = require('./claude_sdk_bridge.cjs');
  const calls = [];
  const run = { backgroundTasks: async id => { calls.push(id); if (id === 'bad') throw new Error('disabled'); return id === 'ok'; } };
  assert.deepEqual(await moveForegroundHelpersAside(run, ['ok', 'gone', 'bad']), { moved: 1, unmatched: 1, failed: 1, timed_out: false });
  assert.deepEqual(calls, ['ok', 'gone', 'bad']);
  const started = Date.now();
  const stuck = await moveForegroundHelpersAside({ backgroundTasks: () => new Promise(() => {}) }, ['slow'], 50);
  assert.equal(stuck.timed_out, true);
  assert.ok(Date.now() - started < 2000);
  assert.deepEqual(await moveForegroundHelpersAside({}, ['old-sdk']), { moved: 0, unmatched: 0, failed: 1, timed_out: false });
});

test('#3128 ScheduleWakeup results report the pending wake time', () => {
  const { createScheduledWakeTracker } = require('./claude_sdk_bridge.cjs');
  const track = createScheduledWakeTracker();
  const call = id => track({ type: 'assistant', message: { content: [{ type: 'tool_use', id, name: 'ScheduleWakeup', input: { delaySeconds: 600 } }] } });
  const result = (id, toolUseResult, extra = {}) => track({ type: 'user', message: { content: [{ type: 'tool_result', tool_use_id: id, ...extra }] }, tool_use_result: toolUseResult });
  assert.equal(call('w1'), undefined);
  assert.equal(result('other', { scheduledFor: 5 }), undefined);
  assert.equal(result('w1', { scheduledFor: 1234567, clampedDelaySeconds: 600 }), 1234567);
  call('w2');
  assert.equal(result('w2', { scheduledFor: 0, stopped: true }), 0);
  call('w3');
  assert.equal(result('w3', 'error text', { is_error: true }), 0);
  assert.equal(track({ type: 'assistant', parent_tool_use_id: 'agent', message: { content: [{ type: 'tool_use', id: 'w4', name: 'ScheduleWakeup' }] } }), undefined);
  assert.equal(result('w4', { scheduledFor: 99 }), undefined);
});

test('#3128 a steer first moves a running foreground subagent to the background', { timeout: 10000 }, async t => {
  const folder = mkdtempSync(join(tmpdir(), 'sdk-steer-bg-'));
  t.after(() => rmSync(folder, { recursive: true, force: true }));
  writeFileSync(join(folder, 'sdk.mjs'), `
export function query({ prompt }) {
  const moved = [];
  const iterator = (async function* () {
    const first = await prompt.next();
    yield { type: 'system', subtype: 'init', session_id: 'native-test' };
    yield { type: 'assistant', message: { content: [{ type: 'tool_use', id: 'agent-tool', name: 'Agent', input: { description: 'Check parser' } }] } };
    yield { type: 'system', subtype: 'task_started', task_type: 'local_agent', task_id: 'helper', run_id: '1', tool_use_id: 'agent-tool', description: 'Check parser' };
    const steer = await prompt.next();
    if (steer.done || steer.value.priority !== 'now') throw new Error('steer missing');
    yield { type: 'user', uuid: steer.value.uuid };
    yield { type: 'system', subtype: 'task_notification', task_id: 'helper', run_id: '1', status: 'completed' };
    yield { type: 'result', result: 'moved before steer: ' + moved.join(','), user_message_uuids: [first.value.uuid, steer.value.uuid] };
  })();
  iterator.backgroundTasks = async id => { moved.push(id); return true; };
  iterator.close = () => {};
  return iterator;
}`);
  const child = spawn(process.execPath, [join(__dirname, 'claude_sdk_bridge.cjs'), join(folder, 'sdk.mjs'), 'unused'], { stdio: ['pipe', 'pipe', 'pipe'], env: { ...process.env, AGENTWORKS_CLI_LAUNCH: '' } });
  t.after(() => child.kill());
  const events = []; let pending = '', stderr = '';
  child.stderr.on('data', data => stderr += data);
  child.stdout.on('data', data => {
    pending += data;
    while (pending.includes('\n')) {
      const end = pending.indexOf('\n'), line = pending.slice(0, end); pending = pending.slice(end + 1);
      const event = JSON.parse(line); events.push(event);
      if (event.type === 'sdk_helper' && event.helper.state === 'started')
        child.stdin.write(JSON.stringify({ type: 'steer', id: 'redirect', text: 'Also check errors' }) + '\n');
    }
  });
  const finished = new Promise((resolve, reject) => { child.once('error', reject); child.once('exit', code => code === 0 ? resolve() : reject(new Error(stderr || 'bridge failed'))); });
  child.stdin.write(JSON.stringify({ type: 'prompt', text: 'Delegate parser review' }) + '\n');
  await finished;
  const report = events.find(event => event.type === 'sdk_steer_background');
  assert.deepEqual(report?.steer_background, { moved: 1, unmatched: 0, failed: 0, timed_out: false });
  assert.ok(events.indexOf(report) < events.findIndex(event => event.type === 'sdk_control_result' && event.id === 'redirect'));
  assert.equal(events.filter(event => event.type === 'result').at(-1).result, 'moved before steer: agent-tool');
});

test('#3128 the bridge reports Claude\'s ScheduleWakeup to the host', { timeout: 5000 }, async t => {
  const folder = mkdtempSync(join(tmpdir(), 'sdk-sched-'));
  t.after(() => rmSync(folder, { recursive: true, force: true }));
  writeFileSync(join(folder, 'sdk.mjs'), `
export function query({ prompt }) {
  const iterator = (async function* () {
    const first = await prompt.next();
    yield { type: 'system', subtype: 'init', session_id: 'native-test' };
    yield { type: 'assistant', message: { content: [{ type: 'tool_use', id: 'wake-tool', name: 'ScheduleWakeup', input: { delaySeconds: 900, reason: 'check the deploy', prompt: 'check' } }] } };
    yield { type: 'user', message: { content: [{ type: 'tool_result', tool_use_id: 'wake-tool', content: 'scheduled' }] }, tool_use_result: { scheduledFor: 1800000000000, clampedDelaySeconds: 900, wasClamped: false } };
    yield { type: 'result', result: 'I will check back', user_message_uuids: [first.value.uuid] };
  })();
  iterator.close = () => {};
  return iterator;
}`);
  const child = spawn(process.execPath, [join(__dirname, 'claude_sdk_bridge.cjs'), join(folder, 'sdk.mjs'), 'unused'], { stdio: ['pipe', 'pipe', 'pipe'], env: { ...process.env, AGENTWORKS_CLI_LAUNCH: '' } });
  t.after(() => child.kill());
  let output = '', stderr = '';
  child.stdout.on('data', data => output += data);
  child.stderr.on('data', data => stderr += data);
  const finished = new Promise((resolve, reject) => { child.once('error', reject); child.once('exit', code => code === 0 ? resolve() : reject(new Error(stderr || 'bridge failed'))); });
  child.stdin.write(JSON.stringify({ type: 'prompt', text: 'Check the deploy in 15 minutes' }) + '\n');
  await finished;
  const events = output.trim().split('\n').map(line => JSON.parse(line));
  assert.deepEqual(events.filter(event => event.type === 'sdk_scheduled_wake').map(event => event.scheduled_for), [1800000000000]);
});

test('#3131 a background command\'s output file is followed in bounded chunks until its task ends', { timeout: 5000 }, async t => {
  const { createTaskOutputTail, taskOutputPathFromResult } = require('./claude_sdk_bridge.cjs');
  const { appendFileSync } = require('node:fs');
  const folder = mkdtempSync(join(tmpdir(), 'sdk-task-output-'));
  const file = join(folder, 'bash_1.output');
  writeFileSync(file, '');
  const events = [];
  const tail = createTaskOutputTail(event => { assert.equal(event.type, 'sdk_task_output'); events.push(event.task_output); }, { pollMs: 20, root: '' });
  t.after(() => { tail.close(); rmSync(folder, { recursive: true, force: true }); });
  const waitFor = async ok => { for (let i = 0; i < 200 && !ok(); i++) await new Promise(resolve => setTimeout(resolve, 10)); assert.ok(ok()); };

  assert.equal(taskOutputPathFromResult(`Command running in background with ID: bash_1. Output is being written to: ${file}`), file);
  // A foreground command is never followed.
  tail.observe({ type: 'assistant', message: { content: [{ type: 'tool_use', id: 'tool-0', name: 'Bash', input: { command: 'ls' } }] } });
  tail.observe({ type: 'system', subtype: 'task_started', task_id: 'bash_0', tool_use_id: 'tool-0' });
  assert.deepEqual(events, []);

  tail.observe({ type: 'assistant', message: { content: [{ type: 'tool_use', id: 'tool-1', name: 'Bash', input: { command: 'npm run dev', run_in_background: true } }] } });
  tail.observe({ type: 'user', tool_use_result: { backgroundTaskId: 'bash_1' }, message: { content: [{ type: 'tool_result', tool_use_id: 'tool-1',
    content: `Command running in background with ID: bash_1. Output is being written to: ${file}` }] } });
  assert.deepEqual(events[0], { task_id: 'bash_1', tool_use_id: 'tool-1', text: '' }, 'the host learns at once that it runs on its own');
  assert.deepEqual(tail.running(), ['bash_1']);

  appendFileSync(file, 'ready on port 3000\n');
  await waitFor(() => events.some(event => event.text === 'ready on port 3000\n'));
  appendFileSync(file, 'x'.repeat(100 * 1024) + 'END');
  await waitFor(() => events.some(event => event.text.endsWith('END')));
  const big = events.find(event => event.text.endsWith('END'));
  assert.ok(Buffer.byteLength(big.text) <= 8 * 1024 && big.dropped, 'a burst keeps only its newest tail');

  appendFileSync(file, 'bye\n');
  tail.observe({ type: 'system', subtype: 'task_notification', task_id: 'bash_1', status: 'completed', output_file: file });
  assert.equal(events.at(-2).text, 'bye\n', 'the last output is read when the task ends');
  assert.equal(events.at(-1).done, true);
  assert.deepEqual(tail.running(), []);
  const count = events.length;
  appendFileSync(file, 'after\n');
  await new Promise(resolve => setTimeout(resolve, 60));
  assert.equal(events.length, count, 'nothing is read after the task ended');
});

test('/plan: an approved plan returns the session to the chat mode; anything else changes nothing', () => {
  const { exitPlanMode } = require('./claude_sdk_bridge.cjs');
  assert.equal(exitPlanMode('ExitPlanMode', { behavior: 'allow' }, 'dontAsk'), 'dontAsk');
  assert.equal(exitPlanMode('ExitPlanMode', { behavior: 'deny' }, 'dontAsk'), '');
  assert.equal(exitPlanMode('Bash', { behavior: 'allow' }, 'dontAsk'), '');
  assert.equal(exitPlanMode('ExitPlanMode', { behavior: 'allow' }, ''), '');
  assert.equal(exitPlanMode('ExitPlanMode', { behavior: 'allow' }, 'plan'), '');
});

test('#3699 a mode Claude reports (it entered plan mode itself) is tracked so the next turn resets it', async () => {
  const { sdkReportedPermissionMode, applySDKTurnSettings } = require('./claude_sdk_bridge.cjs');
  assert.equal(sdkReportedPermissionMode({ type: 'system', subtype: 'status', status: null, permissionMode: 'plan' }), 'plan');
  assert.equal(sdkReportedPermissionMode({ type: 'system', subtype: 'status', status: 'compacting' }), '');
  assert.equal(sdkReportedPermissionMode({ type: 'assistant', permissionMode: 'plan' }), '');
  const current = { model: 'm', permission_mode: 'dontAsk', effort: null };
  current.permission_mode = sdkReportedPermissionMode({ type: 'system', subtype: 'status', permissionMode: 'plan' });
  const calls = [];
  const run = { setModel: async () => {}, setPermissionMode: async mode => calls.push(mode), applyFlagSettings: async () => {} };
  assert.deepEqual(await applySDKTurnSettings(run, current, { model: 'm', permission_mode: 'dontAsk', effort: null }), ['permission_mode']);
  assert.deepEqual(calls, ['dontAsk']);
});

test('a mode the settings refuse is kept as the mode in effect (Agent SDK 0.3.332 setPermissionMode reply)', async () => {
  const { applySDKTurnSettings } = require('./claude_sdk_bridge.cjs');
  const run = { setModel: async () => {}, setPermissionMode: async () => ({ mode: 'default' }), applyFlagSettings: async () => {} };
  const current = { model: 'm', permission_mode: 'default', effort: null };
  assert.deepEqual(await applySDKTurnSettings(run, current, { model: 'm', permission_mode: 'auto', effort: null }), ['permission_mode']);
  assert.equal(current.permission_mode, 'default');
  const older = { setModel: async () => {}, setPermissionMode: async () => undefined, applyFlagSettings: async () => {} };
  await applySDKTurnSettings(older, current, { model: 'm', permission_mode: 'plan', effort: null });
  assert.equal(current.permission_mode, 'plan');
  const refusing = { setModel: async () => {}, setPermissionMode: async () => { throw new Error('Cannot set permission mode to auto: auto mode disabled by settings'); }, applyFlagSettings: async () => {} };
  const refused = await applySDKTurnSettings(refusing, current, { model: 'm', permission_mode: 'auto', effort: null }).catch(error => error);
  assert.equal(refused.refusedMode, 'Cannot set permission mode to auto: auto mode disabled by settings');
  assert.equal(current.permission_mode, 'plan');
});

test('a hook that runs past the delay shows as a step until it ends; quick hooks stay hidden', () => {
  const { createSlowHookTracker } = require('./claude_sdk_bridge.cjs');
  const events = [], timers = new Map();
  let clock = 0, nextTimer = 0;
  const tracker = createSlowHookTracker(event => events.push(event), {
    delayMs: 3000, now: () => clock,
    setTimer: (fn, ms) => { const id = ++nextTimer; timers.set(id, { fn, at: clock + ms }); return id; },
    clearTimer: id => timers.delete(id),
  });
  const tick = ms => { clock += ms; for (const [id, t] of [...timers]) if (t.at <= clock) { timers.delete(id); t.fn(); } };
  const started = id => ({ type: 'system', subtype: 'hook_started', hook_id: id, hook_name: 'PreToolUse:Bash', hook_event: 'PreToolUse' });
  // Quick: ends before the delay, nothing shown, the raw lines are swallowed.
  assert.equal(tracker.observe(started('quick')), true);
  tick(1000);
  assert.equal(tracker.observe({ type: 'system', subtype: 'hook_response', hook_id: 'quick', outcome: 'success' }), true);
  tick(5000);
  assert.deepEqual(events, []);
  // Slow and failing: shown at 3 s, closed with its error.
  tracker.observe(started('slow'));
  tick(3000);
  assert.deepEqual(events, [{ type: 'sdk_hook', hook_phase: 'start', hook_id: 'slow', hook_name: 'PreToolUse:Bash', hook_event: 'PreToolUse' }]);
  tick(5000);
  tracker.observe({ type: 'system', subtype: 'hook_response', hook_id: 'slow', outcome: 'error', stderr: 'lint failed\n' });
  assert.deepEqual(events[1], { type: 'sdk_hook', hook_phase: 'end', hook_id: 'slow', hook_name: 'PreToolUse:Bash', hook_event: 'PreToolUse', hook_outcome: 'error', hook_seconds: 8, hook_error: 'lint failed' });
  // A turn that ends closes a hook still shown.
  tracker.observe(started('stuck'));
  tick(4000);
  tracker.close();
  assert.equal(events.at(-1).hook_phase, 'end');
  assert.equal(events.at(-1).hook_outcome, 'cancelled');
  assert.equal(tracker.observe({ type: 'assistant' }), false);
});

// A Linux start failed in 460 ms and the log said only "Error": the host log now gets the error and Claude's stderr.
test('a run that fails before any result reports its error and stderr tail for the host log', { timeout: 5000 }, async t => {
  const folder = mkdtempSync(join(tmpdir(), 'sdk-failure-'));
  t.after(() => rmSync(folder, { recursive: true, force: true }));
  writeFileSync(join(folder, 'sdk.mjs'), `
export function query({ options }) {
  const iterator = (async function* () {
    const child = options.spawnClaudeCodeProcess({ command: process.execPath, args: ['-e', 'console.error("fatal: cannot start sk-ant-secret123")'], cwd: process.cwd(), env: process.env });
    await new Promise(resolve => child.once('close', resolve));
    throw Object.assign(new Error('Claude Code process exited with code 1\\nCommand: claude --append-system-prompt secret prompt'), { code: 'EXIT_1' });
  })();
  iterator.close = () => {};
  return iterator;
}`);
  const child = spawn(process.execPath, [join(__dirname, 'claude_sdk_bridge.cjs'), join(folder, 'sdk.mjs'), 'unused'], { stdio: ['pipe', 'pipe', 'pipe'], env: { ...process.env, AGENTWORKS_CLI_LAUNCH: '' } });
  t.after(() => child.kill());
  let raw = '', stderr = '';
  child.stdout.on('data', value => raw += value);
  child.stderr.on('data', value => stderr += value);
  const finished = new Promise(resolve => child.once('exit', resolve));
  child.stdin.write(JSON.stringify({ type: 'prompt', text: 'hi' }) + '\n');
  await finished;
  const result = raw.split('\n').filter(Boolean).map(line => JSON.parse(line)).find(event => event.type === 'result');
  assert.equal(result?.sdk_failure?.message, 'Claude Code process exited with code 1');
  assert.equal(result.sdk_failure.code, 'EXIT_1');
  assert.match(result.sdk_failure.stderr_tail, /fatal: cannot start \[redacted\]/);
  assert.equal(raw.includes('secret prompt'), false);
  assert.match(stderr, /fatal: cannot start \[redacted\]/);
  assert.equal(stderr.includes('sk-ant-secret123'), false);
  assert.equal(stderr.includes('secret prompt'), false);
});

// #8717: startup/resume error results arrive with num_turns=0 and no user_message_uuids before the prompt;
// dropping them as before_prompt hid the error text, broke resume recovery, and left Go with bare exit status 1.
test('#8717 startup or resume error result before prompt is delivered to the active turn', { timeout: 5000 }, async t => {
  const folder = mkdtempSync(join(tmpdir(), 'sdk-resume-err-'));
  t.after(() => rmSync(folder, { recursive: true, force: true }));
  writeFileSync(join(folder, 'sdk.mjs'), `
export function query() {
  const iterator = (async function* () {
    yield { type: 'result', subtype: 'error_during_execution', is_error: true, result: 'No conversation found with session ID: stale-123', errors: ['No conversation found with session ID: stale-123'], num_turns: 0 };
    throw new Error('Claude Code process exited with code 1');
  })();
  iterator.close = () => {};
  return iterator;
}`);
  const child = spawn(process.execPath, [join(__dirname, 'claude_sdk_bridge.cjs'), join(folder, 'sdk.mjs'), 'unused'], { stdio: ['pipe', 'pipe', 'pipe'], env: { ...process.env, AGENTWORKS_CLI_LAUNCH: '' } });
  t.after(() => child.kill());
  let raw = '';
  child.stdout.on('data', value => raw += value);
  const finished = new Promise(resolve => child.once('exit', resolve));
  child.stdin.write(JSON.stringify({ type: 'prompt', text: 'continue' }) + '\n');
  await finished;
  const results = raw.split('\n').filter(Boolean).map(line => JSON.parse(line)).filter(event => event.type === 'result');
  assert.equal(results.length, 1);
  assert.equal(results[0].is_error, true);
  assert.equal(results[0].sdk_parked_turn, undefined);
  assert.equal(results[0].sdk_dropped_reason, undefined);
  assert.match(results[0].result, /No conversation found with session ID: stale-123/);
});

// After an app restart a resumed session closed a killed background task and sent its own empty result before taking
// the prompt; the bridge took it as the answer and the turn failed with "no text output" (SDK 0.3.339, seen live).
test('a resumed session result sent before the prompt is not the turn answer; the shadowed canUseTool warning is quiet', { timeout: 5000 }, async t => {
  const folder = mkdtempSync(join(tmpdir(), 'sdk-resume-'));
  t.after(() => rmSync(folder, { recursive: true, force: true }));
  writeFileSync(join(folder, 'sdk.mjs'), `
export function query({ prompt }) {
  process.emitWarning('canUseTool will not be invoked', { code: 'CLAUDE_SDK_CAN_USE_TOOL_SHADOWED' });
  const iterator = (async function* () {
    yield { type: 'system', subtype: 'task_notification', task_id: 'bg1', status: 'stopped', reason: 'unfinished_at_resume' };
    yield { type: 'result', subtype: 'success', is_error: false, result: '', num_turns: 0 };
    const next = await prompt.next();
    yield { type: 'user', uuid: next.value.uuid, message: next.value.message };
    yield { type: 'assistant', message: { content: [{ type: 'text', text: 'back' }] } };
    yield { type: 'result', subtype: 'success', is_error: false, result: 'back', num_turns: 1, user_message_uuids: [next.value.uuid] };
  })();
  iterator.close = () => {};
  return iterator;
}`);
  const child = spawn(process.execPath, [join(__dirname, 'claude_sdk_bridge.cjs'), join(folder, 'sdk.mjs'), 'unused'], { stdio: ['pipe', 'pipe', 'pipe'], env: { ...process.env, AGENTWORKS_CLI_LAUNCH: '' } });
  t.after(() => child.kill());
  let raw = '', stderr = '';
  child.stdout.on('data', value => raw += value);
  child.stderr.on('data', value => stderr += value);
  const finished = new Promise(resolve => child.once('exit', resolve));
  child.stdin.write(JSON.stringify({ type: 'prompt', text: '[App restarted] Continue' }) + '\n');
  await finished;
  const results = raw.split('\n').filter(Boolean).map(line => JSON.parse(line)).filter(event => event.type === 'result');
  assert.equal(results.length, 2);
  assert.equal(results[0].sdk_parked_turn, true);
  assert.equal(results[0].sdk_dropped_reason, 'before_prompt');
  assert.equal(results[1].result, 'back');
  assert.equal(results[1].sdk_parked_turn, undefined);
  assert.equal(stderr.includes('CAN_USE_TOOL_SHADOWED'), false);
});

test('#7099 steer auto-backgrounds a running foreground Bash command and lists it in sdk_background', { timeout: 10000 }, async t => {
  const folder = mkdtempSync(join(tmpdir(), 'sdk-steer-bash-'));
  t.after(() => rmSync(folder, { recursive: true, force: true }));
  writeFileSync(join(folder, 'sdk.mjs'), `
export function query({ prompt }) {
  const moved = [];
  let releaseBash;
  const bashMoved = new Promise(resolve => { releaseBash = resolve; });
  const iterator = (async function* () {
    const first = await prompt.next();
    yield { type: 'system', subtype: 'init', session_id: 'native-test' };
    yield { type: 'assistant', message: { content: [{ type: 'tool_use', id: 'bash-1', name: 'Bash', input: { command: 'tail -f build.log', description: 'Follow build log' } }] } };
    await bashMoved;
    yield { type: 'system', subtype: 'background_tasks_changed', tasks: [{ task_id: 'b-1', run_id: '1', tool_use_id: 'bash-1', description: 'Follow build log' }] };
    yield { type: 'user', message: { content: [{ type: 'tool_result', tool_use_id: 'bash-1', content: 'Command running in background' }] }, tool_use_result: { backgroundTaskId: 'b-1' } };
    const steer = await prompt.next();
    if (steer.done || steer.value.priority !== 'now') throw new Error('steer missing');
    yield { type: 'user', uuid: steer.value.uuid };
    yield { type: 'result', result: 'steered after bg: ' + moved.join(','), user_message_uuids: [first.value.uuid, steer.value.uuid] };
  })();
  iterator.backgroundTasks = async id => { moved.push(id); releaseBash(); return true; };
  iterator.close = () => {};
  return iterator;
}`);
  const child = spawn(process.execPath, [join(__dirname, 'claude_sdk_bridge.cjs'), join(folder, 'sdk.mjs'), 'unused'], { stdio: ['pipe', 'pipe', 'pipe'], env: { ...process.env, AGENTWORKS_CLI_LAUNCH: '' } });
  t.after(() => child.kill());
  const events = []; let pending = '', stderr = '', steered = false, released = false;
  child.stderr.on('data', data => stderr += data);
  child.stdout.on('data', data => {
    pending += data;
    while (pending.includes('\n')) {
      const end = pending.indexOf('\n'), line = pending.slice(0, end); pending = pending.slice(end + 1);
      const event = JSON.parse(line); events.push(event);
      if (!steered && event.type === 'assistant') {
        steered = true;
        child.stdin.write(JSON.stringify({ type: 'steer', id: 'steer-1', text: 'Continue with the PR' }) + '\n');
      }
      if (!released && event.type === 'result') {
        released = true;
        child.stdin.write(JSON.stringify({ type: 'release', keep: false }) + '\n');
      }
    }
  });
  const finished = new Promise((resolve, reject) => { child.once('error', reject); child.once('exit', code => code === 0 ? resolve() : reject(new Error(stderr || 'bridge failed'))); });
  child.stdin.write(JSON.stringify({ type: 'prompt', text: 'Tail the build log' }) + '\n');
  await finished;
  const steerBg = events.find(e => e.type === 'sdk_steer_background' && e.steer_background_kind === 'command');
  assert.deepEqual(steerBg?.steer_background, { moved: 1, unmatched: 0, failed: 0, timed_out: false });
  assert.deepEqual(steerBg?.moved_commands, ['tail -f build.log']);
  const bgList = events.find(e => e.type === 'sdk_background' && e.background?.some(task => task.task_id === 'b-1'));
  assert.ok(bgList, 'expected moved Bash command to appear in sdk_background');
  assert.equal(bgList.background[0].command, 'tail -f build.log');
  const ack = events.find(e => e.type === 'sdk_control_result' && e.id === 'steer-1');
  assert.equal(ack?.is_error, undefined);
  const res = events.find(e => e.type === 'result');
  assert.equal(res?.result, 'steered after bg: bash-1');
  assert.equal(res?.sdk_continues, false);
  assert.equal(res?.sdk_parked, true);
});

test('#7099 steer returns queue_required without sending when Bash cannot be backgrounded', { timeout: 10000 }, async t => {
  const folder = mkdtempSync(join(tmpdir(), 'sdk-steer-busy-'));
  t.after(() => rmSync(folder, { recursive: true, force: true }));
  writeFileSync(join(folder, 'sdk.mjs'), `
export function query({ prompt }) {
  let done;
  const finish = new Promise(resolve => { done = resolve; });
  const iterator = (async function* () {
    const first = await prompt.next();
    yield { type: 'system', subtype: 'init', session_id: 'native-test' };
    yield { type: 'assistant', message: { content: [{ type: 'tool_use', id: 'bash-busy', name: 'Bash', input: { command: 'sleep 60' } }] } };
    await finish;
    yield { type: 'result', result: 'finished without steer', user_message_uuids: [first.value.uuid] };
  })();
  iterator.backgroundTasks = async () => { setTimeout(done, 20); throw new Error('disabled'); };
  iterator.close = () => {};
  return iterator;
}`);
  const child = spawn(process.execPath, [join(__dirname, 'claude_sdk_bridge.cjs'), join(folder, 'sdk.mjs'), 'unused'], { stdio: ['pipe', 'pipe', 'pipe'], env: { ...process.env, AGENTWORKS_CLI_LAUNCH: '' } });
  t.after(() => child.kill());
  const events = []; let pending = '', stderr = '', steered = false;
  child.stderr.on('data', data => stderr += data);
  child.stdout.on('data', data => {
    pending += data;
    while (pending.includes('\n')) {
      const end = pending.indexOf('\n'), line = pending.slice(0, end); pending = pending.slice(end + 1);
      const event = JSON.parse(line); events.push(event);
      if (!steered && event.type === 'assistant') {
        steered = true;
        child.stdin.write(JSON.stringify({ type: 'steer', id: 'steer-busy', text: 'Next step' }) + '\n');
      }
    }
  });
  const finished = new Promise((resolve, reject) => { child.once('error', reject); child.once('exit', code => code === 0 ? resolve() : reject(new Error(stderr || 'bridge failed'))); });
  child.stdin.write(JSON.stringify({ type: 'prompt', text: 'Run slow command' }) + '\n');
  await finished;
  const ack = events.find(e => e.type === 'sdk_control_result' && e.id === 'steer-busy');
  assert.equal(ack?.is_error, true);
  assert.equal(ack?.queue_required, true);
  assert.equal(ack?.control_error, 'foreground_tool_busy');
});

test('#7099 explicit background_task moves a foreground Bash command and reports not_found when unmatched', { timeout: 10000 }, async t => {
  const folder = mkdtempSync(join(tmpdir(), 'sdk-explicit-bg-'));
  t.after(() => rmSync(folder, { recursive: true, force: true }));
  writeFileSync(join(folder, 'sdk.mjs'), `
export function query({ prompt }) {
  let movedResolve;
  const movedReady = new Promise(resolve => { movedResolve = resolve; });
  const iterator = (async function* () {
    const first = await prompt.next();
    yield { type: 'system', subtype: 'init', session_id: 'native-test' };
    yield { type: 'assistant', message: { content: [{ type: 'tool_use', id: 'bash-2', name: 'Bash', input: { command: 'npm test' } }] } };
    await movedReady;
    yield { type: 'system', subtype: 'background_tasks_changed', tasks: [{ task_id: 'b-2', run_id: '1', tool_use_id: 'bash-2', description: 'npm test' }] };
    yield { type: 'user', message: { content: [{ type: 'tool_result', tool_use_id: 'bash-2', content: 'Command running in background' }] }, tool_use_result: { backgroundTaskId: 'b-2' } };
    yield { type: 'result', result: 'backgrounded', user_message_uuids: [first.value.uuid] };
  })();
  iterator.backgroundTasks = async id => {
    if (id === 'bash-2') { movedResolve(); return true; }
    return false;
  };
  iterator.close = () => {};
  return iterator;
}`);
  const child = spawn(process.execPath, [join(__dirname, 'claude_sdk_bridge.cjs'), join(folder, 'sdk.mjs'), 'unused'], { stdio: ['pipe', 'pipe', 'pipe'], env: { ...process.env, AGENTWORKS_CLI_LAUNCH: '' } });
  t.after(() => child.kill());
  const events = []; let pending = '', stderr = '', sent = false, released = false;
  child.stderr.on('data', data => stderr += data);
  child.stdout.on('data', data => {
    pending += data;
    while (pending.includes('\n')) {
      const end = pending.indexOf('\n'), line = pending.slice(0, end); pending = pending.slice(end + 1);
      const event = JSON.parse(line); events.push(event);
      if (!sent && event.type === 'assistant') {
        sent = true;
        child.stdin.write(JSON.stringify({ type: 'background_task', id: 'bg-missing', tool_use_id: 'nope' }) + '\n');
        child.stdin.write(JSON.stringify({ type: 'background_task', id: 'bg-ok', tool_use_id: 'bash-2' }) + '\n');
      }
      if (!released && event.type === 'result') {
        released = true;
        child.stdin.write(JSON.stringify({ type: 'release', keep: false }) + '\n');
      }
    }
  });
  const finished = new Promise((resolve, reject) => { child.once('error', reject); child.once('exit', code => code === 0 ? resolve() : reject(new Error(stderr || 'bridge failed'))); });
  child.stdin.write(JSON.stringify({ type: 'prompt', text: 'Run tests' }) + '\n');
  await finished;
  const miss = events.find(e => e.type === 'sdk_control_result' && e.id === 'bg-missing');
  assert.equal(miss?.is_error, true);
  assert.equal(miss?.control_error, 'not_found');
  const ok = events.find(e => e.type === 'sdk_control_result' && e.id === 'bg-ok');
  assert.equal(ok?.is_error, undefined);
  const bgList = events.find(e => e.type === 'sdk_background' && e.background?.some(task => task.task_id === 'b-2'));
  assert.ok(bgList, 'expected explicit background_task command in sdk_background');
});

test('#8241 claude.ai link: API keys and proxies never link, and claude.ai gets SDK messages without bridge fields', () => {
  const { createClaudeAILink, claudeAIOutbound } = require('./claude_sdk_bridge.cjs');
  const logs = [];
  const make = env => createClaudeAILink({ statePath: '/state.json', sdkEntry: '/p/lib/node_modules/@anthropic-ai/claude-agent-sdk/sdk.mjs', env, cwd: '/w', emitLog: record => logs.push(record), deps: { bun: '/bun' } });
  assert.equal(make({ ANTHROPIC_API_KEY: 'x' }), null);
  assert.equal(make({ ANTHROPIC_BASE_URL: 'https://proxy.example.com' }), null);
  assert.equal(createClaudeAILink({ statePath: '/state.json', sdkEntry: '/p/sdk.mjs', env: {}, cwd: '/w', emitLog: record => logs.push(record), deps: { bun: '' } }), null);
  assert.deepEqual(logs.map(record => record.reason), ['api_key', 'proxy', 'no_bun']);
  assert.equal(createClaudeAILink({ statePath: '', sdkEntry: '/p/sdk.mjs', env: {}, cwd: '/w', emitLog: () => {}, deps: { bun: '/bun' } }), null);
  assert.equal(claudeAIOutbound({ type: 'stream_event', event: {} }), null);
  assert.deepEqual(claudeAIOutbound({ type: 'result', result: 'done', sdk_continues: false, sdk_hold: {} }), { type: 'result', result: 'done' });
});

test('#8241 claude.ai link: the first answer wins and the other side\'s prompt goes away', async () => {
  const { createClaudeAILink, claudeAIPermissionResult } = require('./claude_sdk_bridge.cjs');
  const { PassThrough } = require('node:stream');
  const { EventEmitter } = require('node:events');
  const sent = [];
  const helper = Object.assign(new EventEmitter(), { stdin: new PassThrough(), stdout: new PassThrough() });
  helper.stdin.on('data', chunk => String(chunk).split('\n').filter(Boolean).forEach(line => sent.push(JSON.parse(line))));
  const link = createClaudeAILink({ statePath: '/state.json', sdkEntry: '/p/sdk.mjs', env: {}, cwd: '/w', emitLog: () => {},
    deps: { bun: '/bun', spawn: () => helper, readToken: async () => 'login-token' } });
  const answered = [];
  link.on('permission', (id, response) => answered.push([id, response]));
  await link.start({ title: 'Test', metadata: { dir: '/w' } });
  link.ask('a', 'Write', { file_path: 'x' });
  link.ask('b', 'Bash', { command: 'ls' });
  helper.stdout.write(JSON.stringify({ type: 'permission_response', request_id: 'a', response: { subtype: 'success', response: { behavior: 'allow' } } }) + '\n');
  helper.stdout.write(JSON.stringify({ type: 'permission_response', request_id: 'zzz', response: {} }) + '\n');
  await new Promise(resolve => setImmediate(resolve));
  link.cancel('a', 'agentworks'); // already answered on claude.ai: nothing to dismiss
  link.cancel('b', 'agentworks'); // answered in AgentWorks first: claude.ai's prompt is dismissed
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(answered.map(([id]) => id), ['a']);
  assert.equal(sent[0].type, 'start');
  assert.equal(sent[0].token, 'login-token');
  assert.deepEqual(sent.filter(message => message.type === 'permission_cancel').map(message => message.request_id), ['b']);
  assert.deepEqual(claudeAIPermissionResult(answered[0][1], { file_path: 'x' }), { behavior: 'allow', updatedInput: { file_path: 'x' } });
  assert.equal(claudeAIPermissionResult({ subtype: 'success', response: { behavior: 'deny' } }, {}).behavior, 'deny');
});

test('#8241 claude.ai link helper: close codes and refused credentials', async () => {
  const { closeAction, credentialsRefusal, retryDelay } = await import('./claude_ai_link.mjs');
  assert.equal(closeAction(401).action, 'recredential');
  assert.equal(closeAction(4094).action, 'recredential');
  assert.deepEqual(closeAction(4090), { action: 'stop', reason: 'opened_elsewhere' });
  assert.equal(closeAction(4092).action, 'retry');
  assert.equal(closeAction(404).action, 'stop');
  assert.deepEqual([0, 1, 2, 3, 9].map(retryDelay), [5000, 30000, 120000, 300000, 300000]);
  assert.equal(credentialsRefusal({ terminal: true, reason: 'session_stale_relogin' }).sign_in, true);
  assert.equal(credentialsRefusal({ terminal: true, reason: 'request_rejected', status: 404, sessionNotBridge: true }).forget, true);
  assert.equal(credentialsRefusal(null).retry, true);
  // A session claude.ai no longer has is forgotten, so the standby stops restarting for it every 30 s.
  assert.deepEqual(credentialsRefusal({ terminal: true, reason: 'request_rejected', status: 404 }), { reason: 'session_gone', forget: true });
  assert.equal(credentialsRefusal({ terminal: true, reason: 'request_rejected', status: 403 }).forget, undefined);
});

test('#8241 claude.ai link: a message typed on claude.ai reaches the host once and its echo is not written back', async () => {
  const { createClaudeAILink } = require('./claude_sdk_bridge.cjs');
  const { PassThrough } = require('node:stream');
  const { EventEmitter } = require('node:events');
  const sent = [], inbound = [];
  const helper = Object.assign(new EventEmitter(), { stdin: new PassThrough(), stdout: new PassThrough() });
  helper.stdin.on('data', chunk => String(chunk).split('\n').filter(Boolean).forEach(line => sent.push(JSON.parse(line))));
  const link = createClaudeAILink({ statePath: '/state.json', sdkEntry: '/p/sdk.mjs', env: {}, cwd: '/w', emitLog: () => {},
    deps: { bun: '/bun', spawn: () => helper, readToken: async () => 'login-token' } });
  link.on('inbound', message => inbound.push(message));
  await link.start({ title: 'Test' });
  helper.stdout.write(JSON.stringify({ type: 'inbound', kind: 'message', message: { role: 'user', content: [{ type: 'text', text: 'from the phone' }] } }) + '\n');
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(inbound.length, 1);
  link.message({ type: 'user', message: { role: 'user', content: 'from the phone' } }); // the chat's prompt, replayed
  link.message({ type: 'user', message: { role: 'user', content: 'typed in AgentWorks' } });
  const writes = sent.filter(message => message.type === 'write').map(message => message.message.message.content);
  assert.deepEqual(writes, ['typed in AgentWorks']);
});

test('#8241 claude.ai link: closing an idle warm chat passes chat_idle and logs closed reason=chat_idle', async () => {
  const { createClaudeAILink } = require('./claude_sdk_bridge.cjs');
  const { PassThrough } = require('node:stream');
  const { EventEmitter } = require('node:events');
  const sent = [], logs = [];
  const helper = Object.assign(new EventEmitter(), { stdin: new PassThrough(), stdout: new PassThrough() });
  helper.stdin.on('data', chunk => String(chunk).split('\n').filter(Boolean).forEach(line => {
    const msg = JSON.parse(line);
    sent.push(msg);
    if (msg.type === 'close') {
      helper.stdout.write(JSON.stringify({ type: 'stopped', reason: msg.reason || 'closed' }) + '\n');
      setImmediate(() => helper.emit('exit', 0));
    }
  }));
  const link = createClaudeAILink({ statePath: '/state.json', sdkEntry: '/p/sdk.mjs', env: {}, cwd: '/w', emitLog: record => logs.push(record),
    deps: { bun: '/bun', spawn: () => helper, readToken: async () => 'login-token' } });
  await link.start({ title: 'Idle test' });
  await link.close('chat_idle');
  assert.deepEqual(sent.find(message => message.type === 'close'), { type: 'close', reason: 'chat_idle' });
  assert.deepEqual(logs.find(record => record.event === 'closed'), { event: 'closed', reason: 'chat_idle' });
});

test('#8241 claude.ai link: outbound user messages strip AgentWorks session framing and keep images', () => {
  const { claudeAIOutbound, sanitizeClaudeAIUserText } = require('./claude_sdk_bridge.cjs');
  const wrapped = '[AGENTWORKS SESSION]\nWhere the files in this message are on this computer.\n- "a" is at "/b"\n[/AGENTWORKS SESSION]\n\n[USER MESSAGE]\nPlease check the header\n\n📁 Files in context: Crew/x/uploads/a.png\n\n⚙️ Turn context: Current local time: Tuesday\nTeam update: foo';
  assert.equal(sanitizeClaudeAIUserText(wrapped), 'Please check the header');
  const imgBlock = { type: 'image', source: { type: 'base64', media_type: 'image/png', data: 'abc' } };
  const out = claudeAIOutbound({
    type: 'user',
    parent_tool_use_id: null,
    message: { role: 'user', content: [imgBlock, { type: 'text', text: wrapped }] },
  });
  assert.deepEqual(out.message.content, [imgBlock, { type: 'text', text: 'Please check the header' }]);
  // Wrapper-only text with an image keeps the image and drops the empty wrapper text block.
  const imgOnly = claudeAIOutbound({
    type: 'user',
    parent_tool_use_id: null,
    message: { role: 'user', content: [imgBlock, { type: 'text', text: '[AGENTWORKS SESSION]\nfoo\n[/AGENTWORKS SESSION]\n\n⚙️ Turn context: now' }] },
  });
  assert.deepEqual(imgOnly.message.content, [imgBlock]);
  // Continuity wrapper + Current User Message also strips cleanly.
  const continuity = '[AGENTWORKS CONVERSATION CONTINUITY]\nprior history\n[/AGENTWORKS CONVERSATION CONTINUITY]\n\n[USER MESSAGE]\nShip it';
  assert.equal(sanitizeClaudeAIUserText(continuity), 'Ship it');
});

test('#8241 claude.ai link: a reply\'s next card mirrors as a plain question, not raw JSON', () => {
  const { claudeAIOutbound } = require('./claude_sdk_bridge.cjs');
  const reply = text => claudeAIOutbound({ type: 'assistant', parent_tool_use_id: null, message: { role: 'assistant', content: [{ type: 'text', text }] } }).message.content[0].text;
  const card = 'Done.\n\n```next\n{"summary":"s","question":"What next?","options":["Check logs",{"goal":"g","label":"Restart"}]}\n```\n';
  assert.equal(reply(card), 'Done.\n\n**What next?**\n- Check logs\n- Restart');
  assert.equal(reply('Done.\n\n```next\nnot json\n```'), 'Done.');
  // Live 15 Dec: a reply interrupted inside its card mirrored `{"summary":"Six ways…` as raw text.
  assert.equal(reply('Done.\n\n```next\n{"summary":"Six ways to build'), 'Done.');
});

test('#8241 claude.ai link: teammate and agent messages mirror as sender + text, not prompt framing', () => {
  const { sanitizeClaudeAIUserText } = require('./claude_sdk_bridge.cjs');
  assert.equal(sanitizeClaudeAIUserText('[Teammate message from teammate1 in your shared chat — reply directly in this chat]\n\ntesting pairing\n\n⚙️ Chat settings: x'), 'teammate1: testing pairing');
  assert.equal(sanitizeClaudeAIUserText('[teammate@example.com is asking, not user.]\nlimits\n\n[You are an agent.]\n\n<<<BEGIN>>>\nConfirm the list\n<<<END>>>\n\n⚙️ Turn context: now'), 'teammate@example.com: Confirm the list');
  // Live 15 Dec: the plan nudge showed on claude.ai as if the person typed it, instructions to the model included.
  assert.equal(sanitizeClaudeAIUserText('[AGENT_CONTINUE] Your plan still has steps that are not done:\n- Live-test Stop\n\nContinue with them. If you are waiting for a person, say so.'), 'AgentWorks: your plan still has steps that are not done:\n- Live-test Stop');
  // Live 15 Dec: Instructions Changed + [Current User Message] before the session block left the block and label raw.
  assert.equal(sanitizeClaudeAIUserText('[AgentWorks Instructions Changed]\ndiff\n\n[Current User Message]\n[AGENTWORKS SESSION]\nfiles\n[/AGENTWORKS SESSION]\n\n[USER MESSAGE]\n[Teammate message from teammate1 in your shared chat — reply directly in this chat]\n\nTry this\n\n📁 Files in context: a.png\n\n⚙️ Chat settings: x'), 'teammate1: Try this');
  assert.equal(sanitizeClaudeAIUserText('[Agent message from onboarding. Reply address: inbox-1; message: msg-1. Reply with the messages tool (inbox above).]\n\nPR merged.'), 'Message from agent onboarding: PR merged.');
});

test('#8241 claude.ai link: pre-spawn queue preserves system/init and state, and fills effort + permission_mode', async () => {
  const { createClaudeAILink, claudeAIOutbound } = require('./claude_sdk_bridge.cjs');
  const { PassThrough } = require('node:stream');
  const { EventEmitter } = require('node:events');
  const sent = [];
  let resolveToken;
  const tokenPromise = new Promise(resolve => { resolveToken = resolve; });
  const helper = Object.assign(new EventEmitter(), { stdin: new PassThrough(), stdout: new PassThrough() });
  helper.stdin.on('data', chunk => String(chunk).split('\n').filter(Boolean).forEach(line => sent.push(JSON.parse(line))));
  const link = createClaudeAILink({ statePath: '/state.json', sdkEntry: '/p/sdk.mjs', env: {}, cwd: '/w', emitLog: () => {},
    deps: { bun: '/bun', spawn: () => helper, readToken: () => tokenPromise } });
  const starting = link.start({ title: 'Clean title', metadata: { dir: '/w', permission_mode: 'bypassPermissions' }, model: 'claude-opus-4-6' });
  // Events arriving while readToken() is pending must be queued, never dropped.
  link.state('running');
  link.message({ type: 'system', subtype: 'init', model: 'claude-opus-4-6', permissionMode: 'bypassPermissions' }, { effort: 'high' });
  link.metadata({ dir: '/w', permission_mode: 'bypassPermissions', last_served_model: 'claude-opus-4-6' });
  resolveToken('login-token');
  await starting;
  assert.equal(sent[0].type, 'start');
  assert.equal(sent[0].model, 'claude-opus-4-6');
  assert.equal(sent[0].metadata.permission_mode, 'bypassPermissions');
  assert.deepEqual(sent[1], { type: 'state', state: 'running' });
  assert.equal(sent[2].type, 'write');
  assert.equal(sent[2].message.permissionMode, 'bypassPermissions');
  assert.equal(sent[2].message.effort, 'high');
  assert.equal(sent[3].type, 'metadata');
  assert.equal(sent[3].metadata.permission_mode, 'bypassPermissions');
  // Explicit effort on system/init is preserved as-is.
  assert.equal(claudeAIOutbound({ type: 'system', subtype: 'init', effort: 'max' }, { effort: 'high' }).effort, 'max');
});

test('#8241 claude.ai link: a chat linked for the first time copies its earlier messages first, once', async () => {
  const { createClaudeAILink, claudeAIHistory } = require('./claude_sdk_bridge.cjs');
  const { PassThrough } = require('node:stream');
  const { EventEmitter } = require('node:events');
  const transcript = [
    { type: 'user', uuid: 'u1', session_id: 's', parent_tool_use_id: null, message: { role: 'user', content: '[AGENTWORKS SESSION]\nx\n[/AGENTWORKS SESSION]\n\n[USER MESSAGE]\nFix the header\n\n⚙️ Turn context: now' } },
    { type: 'assistant', uuid: 'a1', session_id: 's', parent_tool_use_id: null, message: { role: 'assistant', content: [{ type: 'tool_use', id: 't', name: 'Bash', input: {} }] } },
    { type: 'user', uuid: 'r1', session_id: 's', parent_tool_use_id: null, message: { role: 'user', content: [{ type: 'tool_result', tool_use_id: 't', content: 'ok' }] } },
    { type: 'assistant', uuid: 'a2', session_id: 's', parent_tool_use_id: null, message: { role: 'assistant', content: [{ type: 'text', text: 'Fixed.' }] } },
    { type: 'user', uuid: 'now', session_id: 's', parent_tool_use_id: null, message: { role: 'user', content: 'current prompt' } },
  ];
  // Tool calls and results are left out, prompt framing is cleaned, and the prompt being sent live is skipped.
  assert.deepEqual(claudeAIHistory(transcript, { skip: new Set(['now']) }).map(m => [m.uuid, m.message.content[0].text]), [['u1', 'Fix the header'], ['a2', 'Fixed.']]);
  assert.deepEqual(claudeAIHistory(transcript, { limit: 1 }).map(m => m.uuid), ['now']);

  const run = async statePathContent => {
    const sent = [];
    const helper = Object.assign(new EventEmitter(), { stdin: new PassThrough(), stdout: new PassThrough() });
    helper.stdin.on('data', chunk => String(chunk).split('\n').filter(Boolean).forEach(line => sent.push(JSON.parse(line))));
    const dir = require('node:fs').mkdtempSync(require('node:path').join(require('node:os').tmpdir(), 'link-'));
    const statePath = require('node:path').join(dir, 'state.json');
    if (statePathContent) require('node:fs').writeFileSync(statePath, statePathContent);
    const link = createClaudeAILink({ statePath, sdkEntry: '/p/sdk.mjs', env: {}, cwd: '/w', emitLog: () => {},
      deps: { bun: '/bun', spawn: () => helper, readToken: async () => 'login-token', sdk: { getSessionMessages: async () => transcript } } });
    link.message({ type: 'system', subtype: 'init', session_id: 's', permissionMode: 'default' });
    await link.start({ title: 'Test', history: { sessionId: 's', dir: '/w', skipUuid: 'now' } });
    await new Promise(resolve => setImmediate(resolve));
    return sent.map(m => m.type === 'write' ? m.message.uuid || m.message.subtype : m.type);
  };
  assert.deepEqual(await run(''), ['start', 'u1', 'a2', 'init']);
  // Already linked before: claude.ai has the history, nothing is copied again.
  assert.deepEqual(await run('{"session_id":"cse_1"}'), ['start', 'init']);
});

test('#8241 claude.ai link: the footer shows the mode the chat really runs in', () => {
  const { claudeAIOutbound } = require('./claude_sdk_bridge.cjs');
  // Live 15 Dec: an attended chat with every tool pre-allowed showed "Manual" on claude.ai.
  assert.equal(claudeAIOutbound({ type: 'system', subtype: 'init', permissionMode: 'default' }, { permissionMode: 'auto' }).permissionMode, 'auto');
  assert.equal(claudeAIOutbound({ type: 'system', subtype: 'init', permissionMode: 'plan' }, {}).permissionMode, 'plan');
});

test('#8241 claude.ai link: a message typed while the standby held the session is not echoed back by the chat', async () => {
  const { createClaudeAILink, claudeAIRememberTyped } = require('./claude_sdk_bridge.cjs');
  const { PassThrough } = require('node:stream');
  const { EventEmitter } = require('node:events');
  const fs = require('node:fs'), path = require('node:path'), os = require('node:os');
  const statePath = path.join(fs.mkdtempSync(path.join(os.tmpdir(), 'link-')), 'state.json');
  fs.writeFileSync(statePath, '{"session_id":"cse_1"}');
  claudeAIRememberTyped(statePath, 'sent from the phone');
  const sent = [];
  const helper = Object.assign(new EventEmitter(), { stdin: new PassThrough(), stdout: new PassThrough() });
  helper.stdin.on('data', chunk => String(chunk).split('\n').filter(Boolean).forEach(line => sent.push(JSON.parse(line))));
  const link = createClaudeAILink({ statePath, sdkEntry: '/p/sdk.mjs', env: {}, cwd: '/w', emitLog: () => {},
    deps: { bun: '/bun', spawn: () => helper, readToken: async () => 'login-token' } });
  await link.start({ title: 'Test' });
  link.message({ type: 'user', parent_tool_use_id: null, uuid: 'p', message: { role: 'user', content: '[USER MESSAGE]\nsent from the phone' } });
  link.message({ type: 'user', parent_tool_use_id: null, uuid: 'q', message: { role: 'user', content: 'typed in AgentWorks' } });
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(sent.filter(m => m.type === 'write').map(m => m.message.uuid), ['q']);
  assert.equal(fs.existsSync(`${statePath}.typed`), false);
  assert.equal(sent[0].standby, undefined);
});

test('#8557 a global SDK can use app-owned Bun without Bun on PATH', () => {
  const { findBun } = require('./claude_sdk_bridge.cjs');
  const sdk = join(tmpdir(), 'global', 'lib/node_modules/@anthropic-ai/claude-agent-sdk/sdk.mjs');
  const runtime = join(tmpdir(), 'app prefix', 'bin', 'bun');
  assert.equal(findBun(sdk, { AGENTWORKS_CLAUDE_BUN: runtime, PATH: '' }, p => p === runtime), runtime);
  assert.equal(findBun(sdk, { AGENTWORKS_CLAUDE_BUN: runtime, PATH: '' }, () => false), '');
});

test('#8241 on a Linux server the link reads the default claude.ai login from ~/.claude, never another folder', async () => {
  const { readClaudeAILoginToken } = require('./claude_sdk_bridge.cjs');
  const creds = JSON.stringify({ claudeAiOauth: { accessToken: 'tok' } });
  const files = { '/home/owner/.claude/.credentials.json': creds };
  const readFile = path => { if (files[path]) return files[path]; throw new Error('missing'); };
  assert.equal(await readClaudeAILoginToken({ HOME: '/home/owner' }, { readFile, platform: 'linux' }), 'tok');
  // A chat on its own account folder uses only that folder's login.
  assert.equal(await readClaudeAILoginToken({ HOME: '/home/owner', CLAUDE_CONFIG_DIR: '/accounts/a/.claude' }, { readFile, platform: 'linux' }), '');
});
