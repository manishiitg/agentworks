// A forked chat copies the conversation, so its agent may read the original's AgentWorks name
// there and attach under it (#3357, #4145). The chat's own session ID is kept with the
// conversation (`lasts: "transcript"`): a fork or a branch brings it back under a new ID, which
// is how this chat learns it is a copy. It then tells the person once, and the model on the next
// prompt, that this copy is a separate chat. Nothing here attaches, detaches or renames.
let notice = { session: '', context: '' };

// The person's own prompts: typed at the terminal, the desktop app's or a phone's.
const PERSON = new Set(['composer', 'sdk', 'bridge']);

export async function checkFork($) {
  try {
    const session = await $.session.id();
    const { value } = await $.state.get({ plugin: 'agentworks', key: 'chat' });
    const from = value && typeof value.session === 'string' ? value.session : '';
    if (from && from !== session && notice.session !== session) {
      const result = await $.process.run(['agentworks', 'plugin', 'fork', 'claude', '--from', from], { timeoutMs: 2500 });
      const names = forkNames(result.exitCode === 0 ? result.stdout : '');
      if (names.original) {
        notice = { session, context: forkContext(names) };
        $.ui.toast('This chat is a copy of ' + names.original + '. In AgentWorks it stays a separate chat'
          + (names.own ? ', named ' + names.own : '') + '.', { place: 'bar', key: 'fork', timeoutMs: 20000 });
      }
    }
    if (from !== session) await $.state.set({ plugin: 'agentworks', key: 'chat' }, { session }, { lasts: 'transcript' });
  } catch { /* A fork that is not recognised falls back to the bridge refusing the original's name. */ }
}

// The CLI prints one JSON object; anything else (an older CLI, diagnostics) is ignored.
export function forkNames(stdout) {
  try {
    const v = JSON.parse(String(stdout).trim());
    const name = (s) => typeof s === 'string' && /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test(s) ? s : '';
    return { original: name(v && v.original), own: name(v && v.own) };
  } catch { return { original: '', own: '' }; }
}

export function forkContext({ original, own }) {
  return 'AgentWorks: this chat is a copy (fork) of the chat connected as agent:' + original
    + '. It is a separate chat with its own AgentWorks name' + (own ? ' (agent:' + own + ')' : '')
    + '. Do not attach this chat as ' + original + ' or move that name here, even if the earlier conversation used it. '
    + 'If the person wants this chat under another name, ask them which one.';
}

async function onPrompt($, e, next) {
  if (!PERSON.has(e.origin && e.origin.kind)) return next(e);
  await checkFork($); // a branch inside a running process brings the old ID back here
  const session = await $.session.id().catch(() => '');
  if (!notice.context || notice.session !== session) return next(e);
  const context = notice.context;
  notice = { ...notice, context: '' };
  return next({ ...e, context: [...(e.context || []), context] });
}

export function registerFork(on) {
  on('prompt.submit', onPrompt);
}
