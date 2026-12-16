// @vitest-environment happy-dom
import React, { Profiler, act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { PollingEvent } from '../services/api-types'
import { TerminalEventTranscript, reuseTranscriptRenderItems } from './TerminalEventTranscript'
import { WorkingStatus } from './chat/WorkingStatus'
import { ChatDiagram } from './ui/ChatDiagram'
import { NativeBackgroundTaskLine } from './events/NativeBackgroundTaskLine'
import { useChatDisplayStore } from '../stores/useChatDisplayStore'
import { useChatStore, STREAMING_COALESCE_FLUSH_MS, STREAMING_FIRST_CHUNK_FLUSH_MS } from '../stores/useChatStore'
import * as describeToolStepMod from '../utils/describeToolStep'

const loadingIndicatorRenderSpy = vi.fn()
const virtuosoContextRefs: unknown[] = []
const virtuosoItemContentRefs: unknown[] = []
const virtuosoDataSnapshots: { key: string }[][] = []
let latestAtBottomStateChange: ((atBottom: boolean) => void) | undefined
let latestRangeChanged: ((range: { startIndex: number; endIndex: number }) => void) | undefined

vi.mock('react-virtuoso', () => ({
  Virtuoso: ({
    data,
    context,
    components,
    itemContent,
    computeItemKey,
    atBottomStateChange,
    rangeChanged,
    firstItemIndex = 0,
  }: {
    data: { key: string }[]
    context?: unknown
    components?: { Footer?: React.ComponentType<{ context?: unknown }> }
    firstItemIndex?: number
    itemContent: (index: number, item: { key: string }) => React.ReactNode
    computeItemKey: (index: number, item: { key: string }) => string
    atBottomStateChange?: (atBottom: boolean) => void
    rangeChanged?: (range: { startIndex: number; endIndex: number }) => void
  }) => {
    virtuosoContextRefs.push(context)
    virtuosoItemContentRefs.push(itemContent)
    virtuosoDataSnapshots.push(data)
    latestAtBottomStateChange = atBottomStateChange
    latestRangeChanged = rangeChanged
    const Footer = components?.Footer
    return (
      <div data-testid="mock-virtuoso" data-first-item-index={String(firstItemIndex)}>
        {data.map((item, index) => (
          <React.Fragment key={computeItemKey(index, item)}>
            {itemContent(firstItemIndex + index, item)}
          </React.Fragment>
        ))}
        {Footer && <Footer context={context} />}
      </div>
    )
  },
}))

const mockScrollFns = {
  scrollerRef: vi.fn(),
  layoutChanged: vi.fn(),
  heightChanged: vi.fn(),
  jumpToLatest: vi.fn(),
  jumpToKey: vi.fn(),
  preserveDisclosure: vi.fn(),
  preserveReadingPosition: vi.fn(),
}

vi.mock('./useTranscriptScroll', async original => ({
  ...(await original<typeof import('./useTranscriptScroll')>()),
  useTranscriptScroll: () => ({
    following: true,
    settled: true,
    positioned: true,
    ...mockScrollFns,
  }),
}))

vi.mock('./events/EventDispatcher', () => ({ EventDispatcher: () => null }))
vi.mock('./ui/MarkdownRenderer', () => ({
  ConversationMarkdownRenderer: ({ content }: { content: string }) => <span>{content}</span>,
}))
vi.mock('./ui/LoadingIndicator', () => ({
  LoadingIndicator: (props: { className?: string; 'data-testid'?: string }) => {
    loadingIndicatorRenderSpy()
    return <span data-testid={props['data-testid']} className={props.className} />
  },
}))
vi.mock('../utils/describeToolStep', async original => {
  const mod = await original<typeof import('../utils/describeToolStep')>()
  return {
    ...mod,
    describeToolStep: vi.fn(mod.describeToolStep),
  }
})

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

function makeEvent(id: string, type: string, fields: Record<string, unknown>, sequence: number, timestamp = '2026-12-13T10:00:00.000Z'): PollingEvent {
  return {
    id,
    type,
    sequence,
    session_id: 'perf-chat',
    timestamp,
    data: { type, data: fields },
  } as PollingEvent
}

describe('message_list timer and nested-update regressions (#7593)', () => {
  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
    loadingIndicatorRenderSpy.mockClear()
    virtuosoContextRefs.length = 0
    virtuosoItemContentRefs.length = 0
    virtuosoDataSnapshots.length = 0
    latestAtBottomStateChange = undefined
    latestRangeChanged = undefined
    vi.mocked(describeToolStepMod.describeToolStep).mockClear()
    useChatDisplayStore.setState({ showThinking: false, showTools: false })
  })

  it('uses CSS dots for live ThinkingBatch with zero timer renders over 5s', async () => {
    vi.useFakeTimers()
    const phases: string[] = []
    const host = document.createElement('div')
    const root = createRoot(host)
    const events: PollingEvent[] = [
      makeEvent('u1', 'user_message', { content: 'Audit perf' }, 1),
      makeEvent('t1', 'conversation_thinking', { thinking: '**Checking logs**\nInspecting events' }, 2),
    ]

    try {
      await act(async () => {
        root.render(
          <Profiler id="message_list" onRender={(_id, phase) => phases.push(phase)}>
            <TerminalEventTranscript terminal={null} events={events} scrollKey="perf-thinking-css" />
          </Profiler>,
        )
      })

      expect(host.querySelector('.aw-thinking-dots')).not.toBeNull()
      const rendersAfterMount = phases.length
      expect(phases).not.toContain('nested-update')

      await act(async () => {
        vi.advanceTimersByTime(5_000)
      })

      expect(phases.length).toBe(rendersAfterMount)
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('appends and prepends transcript rows without render-time nested-update churn', async () => {
    const phases: string[] = []
    const host = document.createElement('div')
    const root = createRoot(host)
    const initial: PollingEvent[] = [
      makeEvent('m1', 'user_message', { content: 'First' }, 10),
      makeEvent('m2', 'llm_generation_end', { content: 'Reply one' }, 11),
    ]

    try {
      await act(async () => {
        root.render(
          <Profiler id="message_list" onRender={(_id, phase) => phases.push(phase)}>
            <TerminalEventTranscript terminal={null} events={initial} scrollKey="perf-pagination" />
          </Profiler>,
        )
      })
      expect(host.querySelector('[data-testid="mock-virtuoso"]')?.getAttribute('data-first-item-index')).toBe('1000000')

      // Append a new reply at the tail: firstItemIndex stays stable with zero nested updates.
      const appended: PollingEvent[] = [
        ...initial,
        makeEvent('m3', 'user_message', { content: 'Second' }, 12),
      ]
      await act(async () => {
        root.render(
          <Profiler id="message_list" onRender={(_id, phase) => phases.push(phase)}>
            <TerminalEventTranscript terminal={null} events={appended} scrollKey="perf-pagination" />
          </Profiler>,
        )
      })
      expect(host.querySelector('[data-testid="mock-virtuoso"]')?.getAttribute('data-first-item-index')).toBe('1000000')

      // Prepend two older messages: firstItemIndex decrements by 2 in the same render, still zero nested updates.
      const prepended: PollingEvent[] = [
        makeEvent('m-1', 'user_message', { content: 'Older 1' }, 1),
        makeEvent('m0', 'llm_generation_end', { content: 'Older 2' }, 2),
        ...appended,
      ]
      await act(async () => {
        root.render(
          <Profiler id="message_list" onRender={(_id, phase) => phases.push(phase)}>
            <TerminalEventTranscript terminal={null} events={prepended} scrollKey="perf-pagination" />
          </Profiler>,
        )
      })
      expect(host.querySelector('[data-testid="mock-virtuoso"]')?.getAttribute('data-first-item-index')).toBe('999998')
      expect(phases).not.toContain('nested-update')
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('isolates 1s elapsed ticks in StepsHeadline without re-running describeToolStep', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-13T10:00:05.000Z'))
    const host = document.createElement('div')
    const root = createRoot(host)
    const events: PollingEvent[] = [
      makeEvent('u1', 'user_message', { content: 'Run tests' }, 1, '2026-12-13T10:00:00.000Z'),
      makeEvent(
        'tc1',
        'tool_call_start',
        { tool_call_id: 'tc1', tool_name: 'exec_command', tool_params: { arguments: '{"cmd":"npm test"}' } },
        2,
        '2026-12-13T10:00:00.000Z',
      ),
    ]

    try {
      await act(async () => {
        root.render(
          <TerminalEventTranscript
            terminal={null}
            events={events}
            runtimeActivity={{ state: 'running', label: 'running' }}
            scrollKey="perf-steps-elapsed"
          />,
        )
      })

      expect(host.textContent).toContain('· 5s')
      const callsAfterMount = vi.mocked(describeToolStepMod.describeToolStep).mock.calls.length
      expect(callsAfterMount).toBeGreaterThan(0)

      await act(async () => {
        vi.advanceTimersByTime(4_000)
      })

      expect(host.textContent).toContain('· 9s')
      expect(vi.mocked(describeToolStepMod.describeToolStep).mock.calls.length).toBe(callsAfterMount)
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('isolates 1s elapsed ticks in WorkingStatus without re-rendering LoadingIndicator', async () => {
    vi.useFakeTimers()
    const base = Date.parse('2026-12-13T10:00:10.000Z')
    vi.setSystemTime(base)
    const host = document.createElement('div')
    const root = createRoot(host)

    try {
      await act(async () => {
        root.render(<WorkingStatus startedAt={base - 5_000} lastOutputAt={base} />)
      })

      expect(host.textContent).toContain('0s since update')
      const indicatorCalls = loadingIndicatorRenderSpy.mock.calls.length
      expect(indicatorCalls).toBe(1)

      // Advance 3s (< WORKING_WORD_INTERVAL_MS of 3500ms): elapsed leaf ticks 3x, parent WorkingStatus stays still.
      await act(async () => {
        vi.advanceTimersByTime(3_000)
      })

      expect(host.textContent).toContain('3s since update')
      expect(loadingIndicatorRenderSpy.mock.calls.length).toBe(indicatorCalls)
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('mounts ChatDiagram without synchronous useLayoutEffect nested-update renders', async () => {
    const phases: string[] = []
    const host = document.createElement('div')
    const root = createRoot(host)
    const originalClientWidth = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'clientWidth')
    Object.defineProperty(HTMLElement.prototype, 'clientWidth', {
      configurable: true,
      get() {
        return (this as HTMLElement).hasAttribute('data-diagram-viewport') ? 720 : 0
      },
    })

    try {
      await act(async () => {
        root.render(
          <Profiler id="message_list" onRender={(_id, phase) => phases.push(phase)}>
            <ChatDiagram
              spec={{
                type: 'diagram',
                title: 'Passive measurement check',
                direction: 'horizontal',
                nodes: [
                  { id: 'a', title: 'Step A' },
                  { id: 'b', title: 'Step B' },
                  { id: 'c', title: 'Step C' },
                  { id: 'd', title: 'Step D' },
                ],
                edges: [
                  { from: 'a', to: 'b' },
                  { from: 'b', to: 'c' },
                  { from: 'c', to: 'd' },
                ],
              }}
            />
          </Profiler>,
        )
      })

      expect(host.querySelector('[data-diagram-direction]')?.getAttribute('data-diagram-direction')).toBe('vertical')
      expect(phases).not.toContain('nested-update')
    } finally {
      await act(async () => root.unmount())
      if (originalClientWidth) Object.defineProperty(HTMLElement.prototype, 'clientWidth', originalClientWidth)
    }
  })

  it('schedules zero timers for hidden running background_command rows', async () => {
    vi.useFakeTimers()
    const host = document.createElement('div')
    const root = createRoot(host)

    try {
      await act(async () => {
        root.render(
          <NativeBackgroundTaskLine
            record={{
              kind: 'background_command',
              work_id: 'bg-1',
              state: 'started',
              started_at: '2026-12-13T10:00:00.000Z',
            }}
          />,
        )
      })

      expect(host.querySelector('[data-testid="native-background-task-line"]')).toBeNull()
      expect(vi.getTimerCount()).toBe(0)
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('keeps Virtuoso context and itemContent stable across volatile footer updates and logs [MESSAGE_LIST_PERF] (#7898)', async () => {
    const phases: string[] = []
    const infoSpy = vi.spyOn(console, 'info').mockImplementation(() => {})
    const host = document.createElement('div')
    const root = createRoot(host)
    const events: PollingEvent[] = [
      makeEvent('u1', 'user_message', { content: 'Check logs' }, 1, '2026-12-14T10:00:00.000Z'),
      makeEvent(
        'tp1',
        'turn_phase',
        {
          phase: 'running',
          text: 'Working',
          since: '2026-12-14T10:00:00.000Z',
          turn_started_at: '2026-12-14T10:00:00.000Z',
          last_activity_at: '2026-12-14T10:00:02.000Z',
        },
        2,
        '2026-12-14T10:00:02.000Z',
      ),
    ]

    try {
      await act(async () => {
        root.render(
          <Profiler id="message_list" onRender={(_id, phase) => phases.push(phase)}>
            <TerminalEventTranscript
              terminal={{
                session_id: 'perf-chat',
                status: { status_meta: { context_used_tokens: 10_000, context_window_tokens: 200_000 } },
              } as never}
              events={events}
              runtimeActivity={{ state: 'running', label: 'running' }}
              scrollKey="perf-footer-stable"
            />
          </Profiler>,
        )
      })
      expect(host.querySelector('[data-testid="transcript-context-meter"]')?.textContent).toContain('5%')

      // Volatile footer updates (usage, fresh runtimeActivity object with same values) must update the footer
      // without changing Virtuoso's context or itemContent reference.
      await act(async () => {
        root.render(
          <Profiler id="message_list" onRender={(_id, phase) => phases.push(phase)}>
            <TerminalEventTranscript
              terminal={{
                session_id: 'perf-chat',
                status: { status_meta: { context_used_tokens: 40_000, context_window_tokens: 200_000 } },
              } as never}
              events={events}
              runtimeActivity={{ state: 'running', label: 'running' }}
              scrollKey="perf-footer-stable"
            />
          </Profiler>,
        )
      })
      expect(host.querySelector('[data-testid="transcript-context-meter"]')?.textContent).toContain('20%')
      expect(new Set(virtuosoContextRefs).size).toBe(1)
      expect(new Set(virtuosoItemContentRefs).size).toBe(1)

      // Ending the turn emits the turn_footer_summary log showing 0 Virtuoso context invalidations.
      await act(async () => {
        root.render(
          <Profiler id="message_list" onRender={(_id, phase) => phases.push(phase)}>
            <TerminalEventTranscript
              terminal={{
                session_id: 'perf-chat',
                status: { status_meta: { context_used_tokens: 40_000, context_window_tokens: 200_000 } },
              } as never}
              events={events}
              runtimeActivity={{ state: 'ready', label: 'ready' }}
              scrollKey="perf-footer-stable"
            />
          </Profiler>,
        )
      })
      expect(new Set(virtuosoContextRefs).size).toBe(1)
      expect(phases).not.toContain('nested-update')

      const perfLogs = infoSpy.mock.calls
        .map(args => String(args[0] ?? ''))
        .filter(line => line.startsWith('[MESSAGE_LIST_PERF]'))
      expect(perfLogs.some(line => /event=turn_footer_summary footer_updates=[1-9]\d* virtuoso_context_changes=0/.test(line))).toBe(true)
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('coalesces active streaming chunks at 65ms while flushing the first chunk in 16ms (#7898)', () => {
    vi.useFakeTimers()
    const infoSpy = vi.spyOn(console, 'info').mockImplementation(() => {})
    const sid = 'perf-stream-coalesce'
    const store = useChatStore.getState()
    store.clearStreamingText(sid)

    try {
      store.appendStreamingChunk(sid, 1, 'Hello')
      vi.advanceTimersByTime(STREAMING_FIRST_CHUNK_FLUSH_MS)
      expect(useChatStore.getState().streamingText[sid]).toBe('Hello')

      // Rapid chunks during active prose stream coalesce into a single 65ms flush instead of 16ms flushes.
      store.appendStreamingChunk(sid, 2, ' world')
      vi.advanceTimersByTime(16)
      expect(useChatStore.getState().streamingText[sid]).toBe('Hello')

      store.appendStreamingChunk(sid, 3, ' from')
      store.appendStreamingChunk(sid, 4, ' batched')
      store.appendStreamingChunk(sid, 5, ' stream')
      vi.advanceTimersByTime(STREAMING_COALESCE_FLUSH_MS - 16)
      expect(useChatStore.getState().streamingText[sid]).toBe('Hello world from batched stream')

      store.clearStreamingText(sid)
      const perfLogs = infoSpy.mock.calls
        .map(args => String(args[0] ?? ''))
        .filter(line => line.startsWith('[MESSAGE_LIST_PERF]'))
      expect(perfLogs).toContain(
        `[MESSAGE_LIST_PERF] event=stream_coalesce chunks=5 flushes=2 coalesce_ms=${STREAMING_COALESCE_FLUSH_MS}`,
      )
    } finally {
      store.clearStreamingText(sid)
    }
  })

  it('preserves prefix row identity, skips re-rendering historical tool rows on tail append, and logs [MESSAGE_LIST_PERF] event=row_sharing (#8293)', async () => {
    const infoSpy = vi.spyOn(console, 'info').mockImplementation(() => {})
    const host = document.createElement('div')
    const root = createRoot(host)

    const u1 = makeEvent('u1', 'user_message', { content: 'First turn' }, 1, '2026-12-15T10:00:00.000Z')
    const tcStart = makeEvent('tc1-start', 'tool_call_start', { tool_call_id: 'tc1', tool_name: 'read_file', tool_params: { arguments: '{"path":"README.md"}' } }, 2, '2026-12-15T10:00:01.000Z')
    const tcEnd = makeEvent('tc1-end', 'tool_call_end', { tool_call_id: 'tc1', tool_name: 'read_file', result: 'ok' }, 3, '2026-12-15T10:00:02.000Z')
    const a1 = makeEvent('a1', 'unified_completion', { final_result: 'Read README.' }, 4, '2026-12-15T10:00:03.000Z')
    const u2 = makeEvent('u2', 'user_message', { content: 'Second turn' }, 5, '2026-12-15T10:00:10.000Z')

    // Direct helper check: unchanged prefix rows keep exact object identity.
    const rowA = { kind: 'event' as const, key: 'u1', event: u1 }
    const rowB = { kind: 'tools' as const, key: 'tc1', events: [tcStart, tcEnd], toolCount: 1 }
    const shared = reuseTranscriptRenderItems(
      [rowA, rowB],
      [
        { kind: 'event', key: 'u1', event: u1 },
        { kind: 'tools', key: 'tc1', events: [tcStart, tcEnd], toolCount: 1 },
        { kind: 'event', key: 'a1', event: a1 },
      ],
    )
    expect(shared.items[0]).toBe(rowA)
    expect(shared.items[1]).toBe(rowB)
    expect(shared.reused).toBe(2)
    expect(shared.rebuilt).toBe(1)

    try {
      const initialEvents = [u1, tcStart, tcEnd, a1]
      await act(async () => {
        root.render(
          <TerminalEventTranscript
            terminal={{ session_id: 'perf-chat' } as never}
            events={initialEvents}
            runtimeActivity={{ state: 'running', label: 'running' }}
            scrollKey="perf-row-sharing"
          />,
        )
      })
      const initialSnapshot = virtuosoDataSnapshots.at(-1)!
      expect(initialSnapshot.length).toBeGreaterThanOrEqual(3)
      vi.mocked(describeToolStepMod.describeToolStep).mockClear()

      // Append a new tail event: all unchanged prefix rows must retain exact object identity
      // and the memoized historical ToolBatch must not re-run describeToolStep.
      const nextEvents = [...initialEvents, u2]
      await act(async () => {
        root.render(
          <TerminalEventTranscript
            terminal={{ session_id: 'perf-chat' } as never}
            events={nextEvents}
            runtimeActivity={{ state: 'ready', label: 'ready' }}
            scrollKey="perf-row-sharing"
          />,
        )
      })
      const nextSnapshot = virtuosoDataSnapshots.at(-1)!
      expect(nextSnapshot.length).toBe(initialSnapshot.length + 1)
      for (let i = 0; i < initialSnapshot.length; i++) {
        expect(nextSnapshot[i]).toBe(initialSnapshot[i])
      }
      expect(describeToolStepMod.describeToolStep).not.toHaveBeenCalled()

      const perfLogs = infoSpy.mock.calls
        .map(args => String(args[0] ?? ''))
        .filter(line => line.includes('[MESSAGE_LIST_PERF] event=row_sharing'))
      expect(perfLogs.some(line => /reused=[2-9]\d* rebuilt=1/.test(line))).toBe(true)
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('coalesces Virtuoso atBottomStateChange via requestAnimationFrame without nested-updates (#8293)', async () => {
    vi.useFakeTimers()
    const phases: string[] = []
    const host = document.createElement('div')
    const root = createRoot(host)
    const events: PollingEvent[] = [
      makeEvent('u1', 'user_message', { content: 'Stream test' }, 1, '2026-12-15T10:00:00.000Z'),
    ]

    try {
      await act(async () => {
        root.render(
          <Profiler id="message_list" onRender={(_id, phase) => phases.push(phase)}>
            <TerminalEventTranscript
              terminal={{ session_id: 'perf-chat' } as never}
              events={events}
              scrollKey="perf-at-bottom-raf"
            />
          </Profiler>,
        )
      })
      expect(latestAtBottomStateChange).toBeTypeOf('function')
      phases.length = 0

      // Rapid false -> true bounce within one layout frame coalesces to no state change on rAF.
      await act(async () => {
        latestAtBottomStateChange!(false)
        latestAtBottomStateChange!(true)
        vi.advanceTimersByTime(20)
      })
      expect(phases).toEqual([])
      expect(phases).not.toContain('nested-update')
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('keeps Virtuoso itemContent referentially stable across event-only streaming appends (#8517)', async () => {
    const host = document.createElement('div')
    const root = createRoot(host)
    const u1 = makeEvent('u1', 'user_message', { content: 'First' }, 1, '2026-12-16T10:00:00.000Z')
    const tc1Start = makeEvent('tc1-s', 'tool_call_start', { tool_call_id: 'tc1', tool_name: 'read_file', tool_params: { arguments: '{"path":"a.ts"}' } }, 2, '2026-12-16T10:00:01.000Z')
    const tc1End = makeEvent('tc1-e', 'tool_call_end', { tool_call_id: 'tc1', tool_name: 'read_file', result: 'ok' }, 3, '2026-12-16T10:00:02.000Z')
    const tc2Start = makeEvent('tc2-s', 'tool_call_start', { tool_call_id: 'tc2', tool_name: 'read_file', tool_params: { arguments: '{"path":"b.ts"}' } }, 4, '2026-12-16T10:00:03.000Z')

    try {
      const runtime = { state: 'running' as const, label: 'running' }
      await act(async () => {
        root.render(
          <TerminalEventTranscript
            terminal={null}
            events={[u1, tc1Start]}
            runtimeActivity={runtime}
            scrollKey="perf-item-content-stable"
          />,
        )
      })
      const firstItemContent = virtuosoItemContentRefs.at(-1)
      expect(firstItemContent).toBeTypeOf('function')

      await act(async () => {
        root.render(
          <TerminalEventTranscript
            terminal={null}
            events={[u1, tc1Start, tc1End]}
            runtimeActivity={runtime}
            scrollKey="perf-item-content-stable"
          />,
        )
      })
      expect(virtuosoItemContentRefs.at(-1)).toBe(firstItemContent)

      await act(async () => {
        root.render(
          <TerminalEventTranscript
            terminal={null}
            events={[u1, tc1Start, tc1End, tc2Start]}
            runtimeActivity={runtime}
            scrollKey="perf-item-content-stable"
          />,
        )
      })
      expect(virtuosoItemContentRefs.at(-1)).toBe(firstItemContent)
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('skips hidden ChatTurnRail rangeChanged measurements and logs rail_measure_summary (#8517)', async () => {
    vi.useFakeTimers()
    const infoSpy = vi.spyOn(console, 'info').mockImplementation(() => {})
    const phases: string[] = []
    const host = document.createElement('div')
    const root = createRoot(host)
    const events: PollingEvent[] = [
      makeEvent('u1', 'user_message', { content: 'Turn 1' }, 1, '2026-12-16T10:00:00.000Z'),
      makeEvent('a1', 'unified_completion', { final_result: 'Reply 1' }, 2, '2026-12-16T10:00:01.000Z'),
      makeEvent('u2', 'user_message', { content: 'Turn 2' }, 3, '2026-12-16T10:00:02.000Z'),
      makeEvent('a2', 'unified_completion', { final_result: 'Reply 2' }, 4, '2026-12-16T10:00:03.000Z'),
      makeEvent('u3', 'user_message', { content: 'Turn 3' }, 5, '2026-12-16T10:00:04.000Z'),
      makeEvent('a3', 'unified_completion', { final_result: 'Reply 3' }, 6, '2026-12-16T10:00:05.000Z'),
    ]

    try {
      await act(async () => {
        root.render(
          <Profiler id="message_list" onRender={(_id, phase) => phases.push(phase)}>
            <TerminalEventTranscript
              terminal={null}
              events={events}
              searchable
              scrollKey="perf-hidden-rail"
            />
          </Profiler>,
        )
        vi.advanceTimersByTime(50)
      })
      expect(latestRangeChanged).toBeTypeOf('function')
      phases.length = 0

      // Rail is hidden (neither scrolling nor edge-hovered): rangeChanged must skip
      // DOM measurements and produce zero transcript re-renders.
      await act(async () => {
        latestRangeChanged!({ startIndex: 1_000_000, endIndex: 1_000_002 })
        latestRangeChanged!({ startIndex: 1_000_001, endIndex: 1_000_004 })
        latestRangeChanged!({ startIndex: 1_000_002, endIndex: 1_000_005 })
        vi.advanceTimersByTime(50)
      })
      expect(phases).toEqual([])
    } finally {
      await act(async () => root.unmount())
    }

    const railLogs = infoSpy.mock.calls
      .map(args => String(args[0] ?? ''))
      .filter(line => line.includes('[MESSAGE_LIST_PERF] event=rail_measure_summary'))
    expect(railLogs.some(line => line.includes('measured=0 skipped_hidden=3 item_content_rebuilds=0'))).toBe(true)
  })
})
