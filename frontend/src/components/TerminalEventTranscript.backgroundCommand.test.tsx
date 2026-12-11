// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { PollingEvent } from '../services/api-types'
import { TerminalEventTranscript } from './TerminalEventTranscript'
import { useChatDisplayStore } from '../stores/useChatDisplayStore'
import { agentApi } from '../services/api'

vi.mock('react-virtuoso', () => ({
  Virtuoso: ({ data, itemContent, computeItemKey, firstItemIndex = 0, components, context }: {
    data: { key: string }[]
    firstItemIndex?: number
    itemContent: (index: number, item: { key: string }) => React.ReactNode
    computeItemKey: (index: number, item: { key: string }) => string
    components?: { Footer?: React.ComponentType<{ context?: unknown }> }
    context?: unknown
  }) => {
    const Footer = components?.Footer
    return (
      <>
        {data.map((item, index) => (
          <React.Fragment key={computeItemKey(index, item)}>
            {itemContent(firstItemIndex + index, item)}
          </React.Fragment>
        ))}
        {Footer ? <Footer context={context} /> : null}
      </>
    )
  },
}))

vi.mock('./useTranscriptScroll', async original => ({
  ...await original<typeof import('./useTranscriptScroll')>(),
  useTranscriptScroll: () => ({
    following: true,
    settled: true,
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
vi.mock('./ui/MarkdownRenderer', () => ({ ConversationMarkdownRenderer: ({ content }: { content: string }) => <span>{content}</span> }))
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

function makeEvent(id: string, sequence: number, type: string, fields: Record<string, unknown>, timestamp: string): PollingEvent {
  return {
    id,
    type,
    sequence,
    session_id: 'bg-cmd-session',
    timestamp,
    data: { type, data: fields },
  } as PollingEvent
}

afterEach(() => {
  vi.restoreAllMocks()
  localStorage.clear()
  useChatDisplayStore.setState({ showThinking: false, showTools: true })
})

describe('Move to background action on running commands (#7099)', () => {
  it('shows button only after 5s when canBackgroundCommand is true, calls API, and handles errors', async () => {
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    const bgSpy = vi.spyOn(agentApi, 'backgroundSessionCommand')

    const freshTs = new Date(Date.now() - 1000).toISOString()
    const oldTs = new Date(Date.now() - 8000).toISOString()
    const eventsFor = (ts: string): PollingEvent[] => [
      makeEvent('u1', 1, 'user_message', { content: 'Run the verification suite' }, oldTs),
      makeEvent('t1', 2, 'tool_call_start', {
        tool_call_id: 'toolu_bash_1',
        tool_name: 'Bash',
        tool_params: { arguments: '{"command":"./scripts/verify.sh"}' },
      }, ts),
    ]
    const runningActivity = { state: 'running' as const, label: 'running', turnStartedAt: Date.now() - 8000 }

    // Hidden when canBackgroundCommand is false (non-Claude CLI or teammate view).
    await act(async () => {
      root.render(
        <TerminalEventTranscript
          events={eventsFor(oldTs)}
          terminal={null}
          runtimeActivity={runningActivity}
          canBackgroundCommand={false}
        />,
      )
    })
    expect(host.querySelector('[data-testid="move-to-background-button"]')).toBeNull()

    // Hidden before 5s elapsed.
    await act(async () => {
      root.render(
        <TerminalEventTranscript
          events={eventsFor(freshTs)}
          terminal={null}
          runtimeActivity={runningActivity}
          canBackgroundCommand
        />,
      )
    })
    expect(host.querySelector('[data-testid="move-to-background-button"]')).toBeNull()

    // Visible after 5s elapsed.
    await act(async () => {
      root.render(
        <TerminalEventTranscript
          events={eventsFor(oldTs)}
          terminal={null}
          runtimeActivity={runningActivity}
          canBackgroundCommand
        />,
      )
    })
    const btn = host.querySelector('[data-testid="move-to-background-button"]') as HTMLButtonElement | null
    expect(btn).not.toBeNull()
    expect(btn?.textContent).toContain('Move to background')

    // Click triggers API and shows error + Try again on failure.
    bgSpy.mockRejectedValueOnce(new Error('conflict'))
    await act(async () => { btn?.click() })
    expect(bgSpy).toHaveBeenCalledWith('bg-cmd-session', 'toolu_bash_1')
    expect(host.querySelector('[data-testid="background-command-error"]')?.textContent).toContain('Try again')

    // Ctrl+B triggers backgroundSessionCommand; Cmd+B does not.
    bgSpy.mockResolvedValue({ backgrounded: true, tool_call_id: 'toolu_bash_1' })
    await act(async () => {
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'b', metaKey: true, bubbles: true }))
    })
    expect(bgSpy).toHaveBeenCalledTimes(1)
    await act(async () => {
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'b', ctrlKey: true, bubbles: true }))
    })
    expect(bgSpy).toHaveBeenCalledTimes(2)
    expect(bgSpy).toHaveBeenLastCalledWith('bg-cmd-session', 'toolu_bash_1')

    await act(async () => { root.unmount() })
    host.remove()
  })
})
