// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import type { PollingEvent } from '../services/api-types'
import { TerminalEventTranscript } from './TerminalEventTranscript'
import { useChatDisplayStore } from '../stores/useChatDisplayStore'
import { UsageLimitRecoveryNotice, limitCountdown } from './chat/UsageLimitRecoveryNotice'
import { useQueuedMessageControlsStore } from '../stores/useQueuedMessageControlsStore'
import { NativeBackgroundTaskLine } from './events/NativeBackgroundTaskLine'

vi.mock('react-virtuoso', () => ({ Virtuoso: ({ data, itemContent, computeItemKey, firstItemIndex = 0 }: {
  data: { key: string }[]; firstItemIndex?: number
  itemContent: (index: number, item: { key: string }) => React.ReactNode
  computeItemKey: (index: number, item: { key: string }) => string
}) => <>{data.map((item, index) => <React.Fragment key={computeItemKey(index, item)}>{itemContent(firstItemIndex + index, item)}</React.Fragment>)}</> }))
vi.mock('./useTranscriptScroll', async original => ({
  ...await original<typeof import('./useTranscriptScroll')>(),
  useTranscriptScroll: () => ({ following: true, settled: true, scrollerRef: vi.fn(), layoutChanged: vi.fn(), heightChanged: vi.fn(), jumpToLatest: vi.fn(), jumpToKey: vi.fn(), preserveDisclosure: vi.fn(), preserveReadingPosition: vi.fn() }),
}))
vi.mock('./events/EventDispatcher', () => ({ EventDispatcher: () => null }))
vi.mock('./ui/MarkdownRenderer', () => ({ ConversationMarkdownRenderer: ({ content }: { content: string }) => <span>{content}</span> }))
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

// PLAT-746-995: Codex reasoning hidden between tool batches left a ladder
// of separate count rows between two replies. Exercise the real chat pipeline.
it('shows one 5 steps row across hidden thinking and preserves visible boundaries and the growing tool disclosure', async () => {
  let sequence = 0
  const event = (id: string, type: string, fields: Record<string, unknown>): PollingEvent => ({
    id, type, sequence: ++sequence, session_id: 'steps-chat', timestamp: '2026-11-14T12:00:00Z', data: { type, data: fields },
  } as PollingEvent)
  const calls = (ids: string[]) => ids.flatMap(id => [
    event(id, 'tool_call_start', { tool_call_id: id, tool_name: 'exec_command', tool_params: { arguments: '{"cmd":"echo ok"}' } }),
    event(`${id}-end`, 'tool_call_end', { tool_call_id: id, tool_name: 'exec_command', result: 'ok' }),
  ])
  const before = event('before', 'llm_generation_end', { content: 'First reply' })
  const first = calls(['a', 'b'])
  const thought = event('thought', 'conversation_thinking', { thinking: 'A supplied reasoning summary' })
  const middle = calls(['c'])
  const empty = event('empty', 'conversation_thinking', { thinking: '', metadata: { presentation: 'assistant_update' } })
  const status = event('status', 'status_line', { content: 'Working' })
  const last = calls(['d', 'e'])
  const after = event('after', 'llm_generation_end', { content: 'Second reply' })
  const events = [before, ...first, thought, ...middle, empty, status, ...last, after]
  const original = JSON.stringify(events)
  const host = document.createElement('div'), root = createRoot(host)
  const render = (rows = events) => act(async () => root.render(<TerminalEventTranscript terminal={null} events={rows.map((row, index) => ({ ...row, sequence: index + 1 }))} searchable scrollKey="combined-steps-regression" />))
  try {
    useChatDisplayStore.setState({ showThinking: false, showTools: false })
    await render()
    expect([...host.querySelectorAll('[data-testid="terminal-work-summary"]')].map(row => row.textContent)).toEqual(['Ran 5 commands'])
    // Historical completed calls must not advertise live tool activity to a theme.
    expect(host.querySelector('[data-theme-tools-running="true"]')).toBeNull()
    expect(host.querySelector('[data-theme-tools-running="false"]')).toBeTruthy()
    expect(host.textContent).toContain('First reply')
    expect(host.textContent).toContain('Second reply')
    expect(host.querySelector('[data-theme-chat-row] [data-theme-message-role="assistant"]')).toBeTruthy()
    await act(async () => useChatDisplayStore.setState({ showThinking: true }))
    expect([...host.querySelectorAll('[data-testid="terminal-work-summary"]')].map(row => row.textContent)).toEqual(['Ran 2 commands', 'Ran 3 commands'])
    expect(host.textContent).toContain('A supplied reasoning summary')
    // A real message between tools must still break the run with thinking off.
    await act(async () => useChatDisplayStore.setState({ showThinking: false }))
    await render([before, ...first, event('message', 'user_message', { content: 'Please check this' }), ...middle, ...last, after])
    expect(host.querySelectorAll('[data-testid="terminal-work-summary"]')).toHaveLength(2)
    expect(host.querySelector('[data-theme-chat-row] [data-theme-message-role="user"] [data-theme-message-body]')).toBeTruthy()
    await act(async () => useChatDisplayStore.setState({ showTools: true }))
    await render([before, ...first])
    const button = host.querySelector<HTMLButtonElement>('[data-testid="terminal-tool-call-group"] button')!
    await act(async () => button.click())
    expect(button.getAttribute('aria-expanded')).toBe('true')
    await render()
    expect(host.querySelectorAll('[data-testid="terminal-tool-call-group"]')).toHaveLength(1)
    expect(host.querySelector('[data-theme-surface="tool"][data-theme-tool-state="ok"]')).toBeTruthy()
    const grown = host.querySelector('[data-testid="terminal-tool-call-group"] button')!
    expect(grown.textContent).toBe('Ran 5 commands')
    expect(grown.getAttribute('aria-expanded')).toBe('true')
    expect(JSON.stringify(events)).toBe(original)
  } finally {
    await act(async () => root.unmount())
    useChatDisplayStore.setState({ showThinking: false, showTools: false })
  }
})

it('groups ended shells by server kind and absorbs only their exact adjacent tool wrappers (PLAT-746-995)', async () => {
  const event = (id: string, type: string, fields: Record<string, unknown>): PollingEvent => ({
    id, type, session_id: 'shell-chat', timestamp: '2026-11-14T12:00:00Z', data: { type, data: fields },
  } as PollingEvent)
  const shell = (id: string, state: string) => [
    event(`${id}-tool`, 'tool_call_end', { tool_call_id: id, tool_name: 'exec_command', result: 'private tool output' }),
    event(id, 'coding_agent_native_activity', { record: { kind: 'background_command', work_id: `work-${id}`, tool_id: id, state, command_label: `check ${id}`, started_at: '0001-01-01T00:00:00Z', ended_at: '0001-01-01T00:00:00Z' } }),
  ]
  const rows = [...shell('one', 'finished'), ...shell('two', 'failed'), ...shell('three', 'stopped'), ...shell('four', 'interrupted')]
  const host = document.createElement('div'), root = createRoot(host)
  const render = (events = rows) => act(async () => root.render(<TerminalEventTranscript terminal={null} events={events.map((row, index) => ({ ...row, sequence: index + 1 }))} searchable scrollKey="shell-groups-regression" />))
  try {
    useChatDisplayStore.setState({ showThinking: false, showTools: false })
    await render()
    expect(host.querySelectorAll('[data-testid="compact-shell-group"]')).toHaveLength(1)
    expect(host.textContent).toContain('4 commands ran in the background')
    expect(host.querySelector('[data-testid="terminal-work-summary"]')).toBeNull()
    const button = host.querySelector<HTMLButtonElement>('[data-testid="compact-shell-group"] button')!
    await act(async () => button.click())
    for (const line of ['A background command finished', "A background command didn't finish", 'A background command was stopped', 'A background command was interrupted']) expect(host.textContent).toContain(line)
    expect(host.textContent).not.toContain('check one')
    expect(host.textContent).not.toContain('private tool output')
    expect(host.textContent).not.toContain('restart')
    await act(async () => useChatDisplayStore.setState({ showTools: true }))
    expect(host.querySelector('[data-testid="terminal-tool-call-group"]')).toBeNull()
    expect(host.textContent).toContain('Ran a command')
    // Owner, 20 Nov: with Tool calls on, the exact command is the row's tooltip, not part of the line.
    expect(host.textContent).not.toContain('check one')
    expect(host.querySelector('[title="check one"]')).not.toBeNull()
    // A running shell is shown only in the line above the message box (owner, 26 Nov): no chat line while it runs.
    const running = event('running', 'coding_agent_native_activity', { record: { kind: 'background_command', work_id: 'running', state: 'started', command_label: 'cd /workspace/project && npm run check', name: '/workspace/project' } })
    await act(async () => useChatDisplayStore.setState({ showTools: false }))
    await act(async () => root.render(<NativeBackgroundTaskLine record={((running.data as { data: { record: Record<string, unknown> } }).data.record)} />))
    expect(host.querySelector('[data-testid="native-background-task-line"]')).toBeNull()
    // Once it ends, its line follows the existing Tool calls toggle (#2874).
    const ended = { ...((running.data as { data: { record: Record<string, unknown> } }).data.record), state: 'finished', ended_at: new Date().toISOString() }
    await act(async () => root.render(<NativeBackgroundTaskLine record={ended} />))
    expect(host.textContent).toContain('A background command finished')
    expect(host.textContent).not.toContain('/workspace/project')
    expect(host.querySelector('[data-testid="native-background-task-line"]')?.getAttribute('title')).toBeNull()
    await act(async () => useChatDisplayStore.setState({ showTools: true }))
    expect(host.textContent).not.toContain('npm run check')
    expect(host.querySelector('[data-testid="native-background-task-line"]')?.getAttribute('title')).toBe('cd /workspace/project && npm run check')
    // A single ended shell uses the compact summary path as well.
    await render(shell('one', 'finished'))
    expect(host.textContent).toContain('A background command finished')
    expect(host.textContent).not.toContain('check one')
    await act(async () => useChatDisplayStore.setState({ showTools: false }))
    expect(host.textContent).not.toContain('check one')
    // An unrelated tool is still shown and breaks the shell run.
    await act(async () => useChatDisplayStore.setState({ showTools: false }))
    await render([...rows.slice(0, 2), event('other', 'tool_call_end', { tool_call_id: 'unrelated', tool_name: 'read_file', result: 'ok' }), ...rows.slice(2)])
    expect(host.querySelector('[data-testid="terminal-work-summary"]')?.textContent).toBe('Read 1 file, ran 1 command')
    expect(host.textContent).toContain('3 commands ran in the background')
  } finally {
    await act(async () => root.unmount())
    useChatDisplayStore.setState({ showThinking: false, showTools: false })
  }
})

// #3049: with no visible step row, native updates touched because every
// Markdown root trims its last paragraph margin. Preserve paragraph rhythm,
// not separate message bubbles, through the live -> committed handover.
it('keeps adjacent native updates readable before and after their live block commits', async () => {
  const block = (id: string, content: string, sequence: number): PollingEvent => ({
    id, type: 'streaming_chunk', generation_id: `start-${id}`, generation_start_sequence: sequence, sequence,
    session_id: 'paragraph-chat', timestamp: '2026-11-17T12:00:00Z',
    data: { data: { content, source: 'transcript', is_delta: false, metadata: { assistant_block_id: id, assistant_block_phase: 'end' } } },
  } as PollingEvent)
  const first = block('first-block', 'Preparing the changes.', 1)
  const second = block('second-block', 'Checking the result.', 2)
  const host = document.createElement('div'), root = createRoot(host)
  const render = (completed: boolean) => act(async () => root.render(<TerminalEventTranscript
    terminal={null} searchable scrollKey="paragraph-rhythm"
    events={completed ? [first, second] : [first]}
    streamingGeneration={completed ? undefined : { id: 'start-second-block', sequence: 2, nativeBlock: true }}
    streamingText={completed ? '' : 'Checking the result.'}
  />))
  try {
    useChatDisplayStore.setState({ showThinking: false, showTools: false })
    await render(false)
    const before = [...host.querySelectorAll('[data-theme-message-role="assistant"]')]
    const beforeText = before.map(row => row.textContent)
    const beforeClasses = before.map(row => row.className)
    expect(beforeText).toEqual(['Preparing the changes.', 'Checking the result.'])
    // These carriers intentionally share normal paragraph spacing, not my-4
    // message framing; the live carrier must not jump when committed.
    expect(before.every(row => row.classList.contains('pb-2') && !row.classList.contains('my-4'))).toBe(true)
    await render(true)
    const after = [...host.querySelectorAll('[data-theme-message-role="assistant"]')]
    expect(after.map(row => row.textContent)).toEqual(beforeText)
    expect(after.map(row => row.className)).toEqual(beforeClasses)
    expect(host.querySelectorAll('[data-testid="terminal-clear-assistant-header"]')).toHaveLength(1)
    expect(host.querySelector('[data-testid="terminal-work-summary"]')).toBeNull()
  } finally {
    await act(async () => root.unmount())
    useChatDisplayStore.setState({ showThinking: false, showTools: false })
  }
})

// #3071: a reset time is not proof the queue armed recovery. Render the same
// server projection the real composer publishes; a click alone cannot claim cancellation.
it('promises auto-resume only for the exact server-armed failure and respects cancel capability', async () => {
  const host = document.createElement('div'), root = createRoot(host)
  let cancellations = 0
  const controls = { messages: {}, canEdit: true, editable: false, busyMessageId: null, act: () => {}, cancelRecovery: async () => { cancellations += 1 } }
  const publish = (state: 'scheduled' | 'not_scheduled', can_cancel = false, event_id = 'failed') => act(async () => {
    useQueuedMessageControlsStore.getState().set('quota-chat', { ...controls, recovery: { state, event_id, can_cancel, retry_at: '2026-11-17T18:10:00Z', message_id: 'recovery-row' } })
  })
  try {
    await publish('not_scheduled')
    await act(async () => root.render(<UsageLimitRecoveryNotice sessionId="quota-chat" eventId="failed" />))
    expect(host.textContent).toContain('No automatic continuation')
    await publish('scheduled')
    expect(host.textContent).toContain('Continues automatically')
    // The card counts down to the reset (owner, 15 Dec); a passed reset shows its time instead.
    expect([limitCountdown(85 * 60000), limitCountdown(4 * 60000 + 1), limitCountdown(-1)]).toEqual(['1 h 25 min', '5 min', ''])
    expect(host.querySelector('button')).toBeNull()
    await publish('scheduled', true)
    await act(async () => host.querySelector<HTMLButtonElement>('button')!.click())
    expect(cancellations).toBe(1)
    expect(host.textContent).toContain('Continues automatically')
    await publish('not_scheduled')
    expect(host.textContent).not.toContain('Continues automatically')
    await publish('scheduled', true, 'another-failure')
    expect(host.textContent).toBe('')
  } finally {
    await act(async () => root.unmount())
    useQueuedMessageControlsStore.getState().set('quota-chat', undefined)
  }
})

// #4859: one-click fallback switch renders ready accounts for owners, invokes switchAndContinue, and refuses non-owners.
it('offers one-click fallback account switching on limit hit and respects can_switch refusal', async () => {
  const host = document.createElement('div'), root = createRoot(host)
  const switched: string[] = []
  const base = {
    messages: {}, canEdit: true, editable: false, busyMessageId: null, act: () => {},
    switchAndContinue: async (account: { connection_id: string }) => { switched.push(account.connection_id) },
  }
  try {
    await act(async () => {
      useQueuedMessageControlsStore.getState().set('quota-switch', {
        ...base,
        recovery: {
          state: 'scheduled', event_id: 'ev-1', can_cancel: true, can_switch: true,
          fallback_accounts: [
            { engine: 'claude-code', provider: 'claude-code', connection_id: 'acc-personal', display_name: 'Claude Personal', accent_color: '#059669', same_provider: true, quota_summary: '5h 18%' },
            { engine: 'codex-cli', provider: 'codex-cli', connection_id: 'acc-codex', display_name: 'Codex Team', accent_color: '#2563eb', same_provider: false, quota_summary: '5h 12%' },
          ],
        },
      })
      root.render(<UsageLimitRecoveryNotice sessionId="quota-switch" eventId="ev-1" />)
    })
    const primary = host.querySelector<HTMLButtonElement>('[data-testid="limit-recovery-continue"]')
    expect(primary?.textContent).toContain('Continue on Claude Personal')
    expect(primary?.textContent).toContain('5h 18%')
    expect(host.querySelector('[data-testid="limit-recovery-other"]')).not.toBeNull()
    await act(async () => primary!.click())
    expect(switched).toEqual(['acc-personal'])
    expect(host.textContent).toContain('Switched to Claude Personal')

    // Non-owner refusal: no switch button, clear explanation.
    await act(async () => {
      root.unmount()
    })
    const root2 = createRoot(host)
    try {
      await act(async () => {
        useQueuedMessageControlsStore.getState().set('quota-refuse', {
          ...base,
          recovery: { state: 'scheduled', event_id: 'ev-2', can_cancel: false, can_switch: false },
        })
        root2.render(<UsageLimitRecoveryNotice sessionId="quota-refuse" eventId="ev-2" />)
      })
      expect(host.querySelector('[data-testid="limit-recovery-continue"]')).toBeNull()
      expect(host.textContent).toContain("Only this chat's owner can switch its account")
    } finally {
      await act(async () => root2.unmount())
      useQueuedMessageControlsStore.getState().set('quota-refuse', undefined)
    }

    // Loaded fallback choices on a non-scheduled limit card stay visible after routine queue polls omit fallbacks=1.
    const root3 = createRoot(host)
    let fallbackLoads = 0
    try {
      const loadFallbacks = async () => {
        fallbackLoads += 1
        return {
          state: 'not_scheduled' as const,
          can_cancel: false,
          can_switch: true,
          fallback_accounts: [
            { engine: 'agy-cli', provider: 'agy-cli', connection_id: 'agy-personal', display_name: 'Antigravity CLI · personal', same_provider: false, quota_summary: '7d 27% · 5h 13%' },
            { engine: 'agy-cli', provider: 'agy-cli', connection_id: 'global:agy-cli', display_name: 'Antigravity CLI · This Mac', same_provider: false },
          ],
        }
      }
      await act(async () => {
        useQueuedMessageControlsStore.getState().set('quota-poll', {
          ...base,
          loadFallbacks,
          recovery: { state: 'not_scheduled', can_cancel: false },
        })
        root3.render(<UsageLimitRecoveryNotice sessionId="quota-poll" eventId="ev-3" />)
      })
      expect(fallbackLoads).toBe(1)
      expect(host.querySelector('[data-testid="limit-recovery-continue"]')?.textContent).toContain('Continue on Antigravity CLI · personal')
      // Routine queue poll updates recovery without can_switch / fallback_accounts.
      await act(async () => {
        useQueuedMessageControlsStore.getState().set('quota-poll', {
          ...base,
          loadFallbacks,
          recovery: { state: 'not_scheduled', can_cancel: false },
        })
      })
      expect(fallbackLoads).toBe(1)
      expect(host.querySelector('[data-testid="limit-recovery-continue"]')?.textContent).toContain('Continue on Antigravity CLI · personal')
      expect(host.querySelector('[data-testid="limit-recovery-other"]')).not.toBeNull()
    } finally {
      await act(async () => root3.unmount())
      useQueuedMessageControlsStore.getState().set('quota-poll', undefined)
    }

    // #8272: when loadFallbacks returns a fresh 'scheduled' status while controls.recovery is still
    // the stale pre-failure 'not_scheduled', show the countdown immediately instead of "No automatic
    // continuation is scheduled.", and ask which model before switching to a different CLI.
    const root4 = createRoot(host)
    const crossCliCalls: Array<{ connectionId: string; modelId?: string; modelLabel?: string }> = []
    try {
      const loadFallbacks = async () => ({
        state: 'scheduled' as const,
        event_id: 'ev-4',
        retry_at: new Date(Date.now() + 10 * 60000).toISOString(),
        can_cancel: true,
        can_switch: true,
        fallback_accounts: [
          { engine: 'agy-cli', provider: 'agy-cli', connection_id: 'agy-personal', model_id: 'gemini-4-neon-high', display_name: 'Antigravity CLI · personal', same_provider: false, quota_summary: '5h 2%' },
        ],
      })
      await act(async () => {
        useQueuedMessageControlsStore.getState().set('quota-cross-cli', {
          ...base,
          loadFallbacks,
          switchAndContinue: async (account, opts) => {
            const detail = typeof opts === 'object' ? opts : undefined
            crossCliCalls.push({ connectionId: account.connection_id, modelId: detail?.modelId, modelLabel: detail?.modelLabel })
          },
          recovery: { state: 'not_scheduled', can_cancel: false },
        })
        root4.render(<UsageLimitRecoveryNotice sessionId="quota-cross-cli" eventId="ev-4" />)
      })
      expect(host.textContent).toContain('Continues automatically')
      expect(host.textContent).not.toContain('No automatic continuation')
      const continueBtn = host.querySelector<HTMLButtonElement>('[data-testid="limit-recovery-continue"]')
      expect(continueBtn?.textContent).toContain('Continue on Antigravity CLI · personal')
      await act(async () => continueBtn!.click())
      // Cross-CLI switch asks for a model first instead of switching immediately.
      expect(crossCliCalls).toEqual([])
      expect(host.querySelector('[data-testid="limit-recovery-model-picker"]')).not.toBeNull()
      const confirmBtn = host.querySelector<HTMLButtonElement>('[data-testid="limit-recovery-confirm"]')
      await act(async () => confirmBtn!.click())
      expect(crossCliCalls).toEqual([{ connectionId: 'agy-personal', modelId: 'gemini-4-neon-high', modelLabel: 'gemini-4-neon-high' }])
      expect(host.textContent).toContain('Switched to Antigravity CLI · personal · gemini-4-neon-high')
    } finally {
      await act(async () => root4.unmount())
      useQueuedMessageControlsStore.getState().set('quota-cross-cli', undefined)
    }
  } finally {
    useQueuedMessageControlsStore.getState().set('quota-switch', undefined)
  }
})

// #3132: Codex has no helper row; its helper agent is the spawnAgent step, which opens the same live panel by call id.
it('opens a Codex helper agent from its spawnAgent step', async () => {
  const { agentApi } = await import('../services/api')
  const read = vi.spyOn(agentApi, 'getSessionSubagent').mockResolvedValue({ running: false, transcript: { session_id: 'codex-chat', agent_id: 'codex:child', name: 'Helper', status: 'completed', started_at: '2026-11-18T12:00:00Z', events: [] } } as never)
  const event = (id: string, type: string, fields: Record<string, unknown>, sequence: number): PollingEvent => ({
    id, type, sequence, session_id: 'codex-chat', timestamp: '2026-11-18T12:00:00Z', data: { type, data: fields },
  } as PollingEvent)
  const events = [
    event('s', 'tool_call_start', { tool_call_id: 'call-1', tool_name: 'spawnAgent', tool_params: { arguments: '{"prompt":"look"}' } }, 1),
    event('x', 'tool_call_start', { tool_call_id: 'call-2', tool_name: 'exec_command', tool_params: { arguments: '{"cmd":"ls"}' } }, 2),
  ]
  const host = document.createElement('div'), root = createRoot(host)
  try {
    useChatDisplayStore.setState({ showThinking: true, showTools: true })
    await act(async () => root.render(<TerminalEventTranscript terminal={null} events={events} scrollKey="codex-helper-step" />))
    const group = host.querySelector<HTMLButtonElement>('[data-testid="terminal-tool-call-group"] button')
    if (group) await act(async () => group.click())
    const open = [...host.querySelectorAll('button')].filter(button => button.textContent === 'Open')
    expect(open).toHaveLength(1)
    await act(async () => open[0].click())
    expect(document.querySelector('[data-testid="subagent-chat-panel"]')).toBeTruthy()
    expect(read).toHaveBeenCalledWith('codex-chat', 'call-1')
  } finally {
    await act(async () => root.unmount())
    read.mockRestore()
  }
})

// #3919: Antigravity hands a long command to the background after ten seconds and keeps thinking and writing while it
// runs. The step that has not ended stays the running step (with its timer) while the turn works, even with thinking
// or reply text after it; once the turn is not working it is not advertised as running.
it('keeps a running Antigravity command live when thinking and reply text come after it', async () => {
  let sequence = 0
  const event = (id: string, type: string, fields: Record<string, unknown>): PollingEvent => ({
    id, type, sequence: ++sequence, session_id: 'agy-chat', timestamp: new Date(Date.now() - 90_000).toISOString(), data: { type, data: fields },
  } as PollingEvent)
  const events = [
    event('user', 'user_message', { content: 'run the build' }),
    event('start', 'tool_call_start', { tool_call_id: 'call_1', tool_name: 'sleep 1500 && echo done', server_name: 'agy-cli', tool_params: { arguments: '{"CommandLine":"sleep 1500 && echo done","toolSummary":"Wait for the build"}' } }),
    event('thought', 'conversation_thinking', { thinking: 'The command is still running; I will wait for it.' }),
  ]
  const host = document.createElement('div'), root = createRoot(host)
  const render = (state: 'running' | 'ready', streamingText = '') => act(async () => root.render(<TerminalEventTranscript terminal={null} events={events} searchable scrollKey="agy-running-step" runtimeActivity={{ state, label: state }} streamingText={streamingText} />))
  try {
    useChatDisplayStore.setState({ showThinking: true, showTools: false })
    await render('running')
    expect(host.querySelector('[data-theme-tools-running="true"]')?.textContent).toMatch(/^Running "Wait for the build"….*· 1m/)
    await render('running', 'Waiting for the command to finish before replying.')
    expect(host.querySelector('[data-theme-tools-running="true"]')).toBeTruthy()
    await render('ready')
    expect(host.querySelector('[data-theme-tools-running="true"]')).toBeNull()
  } finally {
    await act(async () => root.unmount())
    useChatDisplayStore.setState({ showThinking: false, showTools: false })
  }
})

// #7827: a shared project send cleared the input while the saved transcript
// stayed unchanged. Exercise the actual composer and row renderer through ack.
it('keeps a shared send across a stale read, then replaces it once with the attributed question and answer', async () => {
  const { ProjectAgentChat } = await import('../products/work/ProjectAgents')
  const scroll = await import('./useTranscriptScroll')
  const follow = vi.spyOn(scroll, 'followTranscriptLatest')
  const team = await import('../products/work/teamApi')
  const old = [{role:'user',text:'Earlier question'},{role:'assistant',text:'Earlier answer'}]
  let finish!: () => void
  let id = ''
  let fresh = false
  let complete = false
  let modelOnly = false
  const activity = [
    {type:'streaming_chunk',data:{source:'transcript',content:'Checking the totals'}},
    {type:'coding_agent_plan',data:{plan_id:'steps',items:[{id:'one',text:'Read totals',status:'running'}]}},
    {type:'tool_call_start',data:{tool_name:'lookup',tool_call_id:'t1'}},
    {type:'tool_call_end',data:{tool_name:'lookup',tool_call_id:'t1'}},
  ]
  const read = vi.spyOn(team, 'teamRequest').mockImplementation(async (_target, _path, method, body) => {
    if (method === 'POST') {
      id = (body as {submission_id:string}).submission_id
      await new Promise<void>(resolve => {finish = resolve})
      return {delivery_status:complete?'sent':'queued_for_turn'}
    }
    if (modelOnly) return {can_pair_write:true,cursor:2,revision:'four',working:false,queue:[],lines:[...old,
      {role:'user',mine:true,client_id:id+'-earlier',text:'New question',activity},{role:'assistant',text:'Latest answer'},
      {role:'user',sender:'Teammate',at:'2026-01-01T00:00:00Z',text:'New question'},{role:'assistant',text:'Peer answer'},
      {role:'user',text:'New question'},{role:'assistant',text:'New answer'}]}
    const answer = complete ? [{role:'assistant',text:'Latest answer'}] : []
    return {can_pair_write:true,model_id:'example-model', cursor:1, revision:complete?'three':fresh?'two':'one', working:!complete,
      lines:fresh ? [...old,{role:'user',mine:true,client_id:id,text:'New question',activity},...answer] : old}
  })
  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  vi.useFakeTimers()
  try {
    await act(async () => root.render(<ProjectAgentChat target={{project:'example'}} selection={{tab:'example',title:'Shared agent'}}/>))
    expect(host.textContent).toContain('example-model')
    const input = host.querySelector('textarea')!
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype,'value')!.set!.call(input,'New question')
      input.dispatchEvent(new Event('input',{bubbles:true}))
    })
    await act(async () => {input.dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',metaKey:true,bubbles:true,cancelable:true}))})
    expect(host.textContent).toContain('New question')
    expect(follow).toHaveBeenCalledWith(expect.any(String))
    await act(async () => finish())
    expect(host.textContent).toContain('New question')
    fresh = true
    await act(async () => {await vi.advanceTimersByTimeAsync(500)})
    expect(host.textContent?.match(/New question/g)).toHaveLength(1)
    expect(host.textContent).toContain('Checking the totals')
    expect(host.querySelector('[data-testid="todo-bar"]')?.textContent).toContain('Read totals')
    expect(host.querySelector('[data-testid="terminal-work-summary"]')).toBeTruthy()
    complete = true
    await act(async () => {await vi.advanceTimersByTimeAsync(500)})
    expect(host.textContent).toContain('Latest answer')
    expect(host.textContent?.match(/Checking the totals/g)).toHaveLength(1)
    // #7833: a second submission with identical text and no UI receipt
    // must not leave its optimistic copy below the two new saved turns.
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype,'value')!.set!.call(input,'New question')
      input.dispatchEvent(new Event('input',{bubbles:true}))
    })
    await act(async () => {input.dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',bubbles:true,cancelable:true}))})
    modelOnly = true
    await act(async () => finish())
    expect(host.textContent?.match(/New question/g)).toHaveLength(3)
    expect(host.textContent).toContain('Peer answer')
    expect(host.textContent).toContain('New answer')
    // The composer no longer offers Summarize. An acknowledged send leaves a clean draft.
    expect(host.querySelector('[aria-label="Summarize Shared agent"]')).toBeNull()
    expect(host.querySelector('textarea')?.value).toBe('')
  } finally {
    await act(async () => root.unmount())
    follow.mockRestore()
    read.mockRestore()
    vi.useRealTimers()
    host.remove()
  }
}, 20000) // Imports the full chat surface on a cold build host.

it('changes typing access without another transcript or a personal chat', async () => {
  const { ProjectAgentChat } = await import('../products/work/ProjectAgents')
  const team = await import('../products/work/teamApi')
  const snapshot = { cursor: 1, revision: 'same', working: false }
  const read = vi.spyOn(team, 'teamRequest')
    .mockResolvedValueOnce({ ...snapshot, can_pair_write: false, lines: [{ role: 'assistant', text: 'Shared history' }] })
    .mockResolvedValueOnce({ ...snapshot, can_pair_write: true })
    .mockResolvedValue({ ...snapshot, can_pair_write: false })
  const status = vi.fn()
  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  vi.useFakeTimers()
  try {
    await act(async () => root.render(<ProjectAgentChat onStatus={status} target={{project:'example'}} selection={{tab:'example',title:'Shared agent'}}/>))
    expect(host.querySelector('[data-mode="view"]')).toBeTruthy()
    expect(host.querySelector('textarea')).toBeNull()
    await act(async () => { await vi.advanceTimersByTimeAsync(350) })
    expect(status).toHaveBeenLastCalledWith(expect.objectContaining({ canPairWrite: true }))
    expect(host.querySelector('textarea')).toBeTruthy()
    await act(async () => { await vi.advanceTimersByTimeAsync(350) })
    expect(status).toHaveBeenLastCalledWith(expect.objectContaining({ canPairWrite: false }))
    expect(host.querySelector('textarea')).toBeNull()
    expect(host.textContent).toContain('Shared history')
  } finally {
    await act(async () => root.unmount())
    read.mockRestore()
    vi.useRealTimers()
    host.remove()
  }
}, 20000)

// #7835: the chat visible over a paired Mac tab owns both media requests.
it.each(['linked-server', undefined])('opens project attachments on the displayed server (%s), not the paired Mac', async connection => {
  const { ProjectAgentChat } = await import('../products/work/ProjectAgents')
  const { useChatStore } = await import('../stores/useChatStore')
  const { connectionApiBase, getApiBaseUrl } = await import('../services/api')
  const team = await import('../products/work/teamApi')
  const path = 'Crew/example/uploads/chart.png'
  const read = vi.spyOn(team, 'teamRequest').mockResolvedValue({
    working: false, lines: [{role:'user',text:'Chart\n\n📁 Files in context: ' + path}],
  })
  const fetchImage = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response('image', {headers:{'Content-Type':'image/png'}}))
  const create = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:chart')
  const { activeTabId, chatTabs } = useChatStore.getState()
  const host = document.createElement('div')
  const root = createRoot(host)
  try {
    useChatStore.setState({activeTabId:'background', chatTabs:{...chatTabs, background:{sessionId:'paired-mac-other'} as typeof chatTabs[string]}})
    await act(async () => root.render(<ProjectAgentChat target={{project:'example', connection}} selection={{tab:'example',title:'Shared agent'}}/>))
    const thumbnail = host.querySelector<HTMLImageElement>('img[alt="chart.png"]')
    expect(thumbnail?.src).toBe('blob:chart')
    await act(async () => thumbnail!.click())
    expect(host.querySelector<HTMLImageElement>('[role="dialog"] img')?.src).toBe('blob:chart')
    const base = connection ? connectionApiBase(connection) : getApiBaseUrl()
    const expected = base + '/api/public/file?' + new URLSearchParams({path:btoa(path)})
    expect(fetchImage.mock.calls.map(([url]) => String(url)).filter(url => url.includes('/file?'))).toEqual([expected, expected])
  } finally {
    await act(async () => root.unmount())
    useChatStore.setState({activeTabId, chatTabs})
    read.mockRestore()
    fetchImage.mockRestore()
    create.mockRestore()
  }
}, 20000)
