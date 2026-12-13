// @vitest-environment happy-dom
import React, { Profiler, act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { PollingEvent } from '../services/api-types'
import { TerminalEventTranscript } from './TerminalEventTranscript'
import { WorkingStatus } from './chat/WorkingStatus'
import { ChatDiagram } from './ui/ChatDiagram'
import { NativeBackgroundTaskLine } from './events/NativeBackgroundTaskLine'
import { useChatDisplayStore } from '../stores/useChatDisplayStore'
import * as describeToolStepMod from '../utils/describeToolStep'

const loadingIndicatorRenderSpy = vi.fn()

vi.mock('react-virtuoso', () => ({
  Virtuoso: ({
    data,
    itemContent,
    computeItemKey,
    firstItemIndex = 0,
  }: {
    data: { key: string }[]
    firstItemIndex?: number
    itemContent: (index: number, item: { key: string }) => React.ReactNode
    computeItemKey: (index: number, item: { key: string }) => string
  }) => (
    <div data-testid="mock-virtuoso" data-first-item-index={String(firstItemIndex)}>
      {data.map((item, index) => (
        <React.Fragment key={computeItemKey(index, item)}>
          {itemContent(firstItemIndex + index, item)}
        </React.Fragment>
      ))}
    </div>
  ),
}))

vi.mock('./useTranscriptScroll', async original => ({
  ...(await original<typeof import('./useTranscriptScroll')>()),
  useTranscriptScroll: () => ({
    following: true,
    settled: true,
    positioned: true,
    scrollerRef: vi.fn(),
    layoutChanged: vi.fn(),
    heightChanged: vi.fn(),
    jumpToLatest: vi.fn(),
    jumpToKey: vi.fn(),
    preserveDisclosure: vi.fn(),
    preserveReadingPosition: vi.fn(),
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
    loadingIndicatorRenderSpy.mockClear()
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
})
