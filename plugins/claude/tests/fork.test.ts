import { expect, test } from 'claude-code/testing';

// #4145: a forked chat's agent read the original's name in the copied history and attached under
// it. The fork learns it is a copy from the session ID kept with the conversation, and the model is
// told on the next prompt not to take the original's name.
test('a fork tells the model it is a separate chat; the same chat resumed is told nothing', async ($, on) => {
  let session = 'session-2';
  let kept: any = { session: 'session-1' };
  const writes: any[] = [];
  const toasts: string[] = [];
  on('session.id', () => ({ value: session }));
  on('state.get', () => ({ value: { value: kept, version: 1 } }));
  on('state.set', ($, e) => { writes.push(e); kept = e.value; return { value: { isSet: true, version: 2 } }; });
  on('process.run', ($, e) => ({ value: { exitCode: 0, stdout: JSON.stringify(e).includes('"fork"') ? '{"original":"ai-work","own":"ai-work-2"}\n' : '', stderr: '' } }));
  on('ui.toast', ($, e) => { toasts.push(JSON.stringify(e)); return { value: undefined }; });
  on('env.get', () => ({ value: '0' }));
  on('command.register', () => ({ value: undefined }));
  on('ui.invalidate', () => ({ value: undefined }));
  on('session.start', ($, e) => e);
  on('prompt.submit', ($, e) => ({ text: e.text, context: e.context }));
  await $.session.start({ cwd: '/tmp' });
  expect(toasts.join()).toContain('copy of ai-work');
  expect(writes.at(-1)?.lasts).toBe('transcript');
  const first: any = await $.prompt.submit({ text: 'continue', origin: { kind: 'sdk' } } as any);
  expect((first.context || []).join('\n')).toContain('Do not attach this chat as ai-work');
  const second: any = await $.prompt.submit({ text: 'next', origin: { kind: 'sdk' } } as any);
  expect((second.context || []).join('\n')).not.toContain('ai-work');
  // The same chat resumed keeps its own ID: no notice.
  session = 'session-2';
  const resumed: any = await $.prompt.submit({ text: 'again', origin: { kind: 'composer' } } as any);
  expect((resumed.context || []).join('\n')).not.toContain('ai-work');
});
