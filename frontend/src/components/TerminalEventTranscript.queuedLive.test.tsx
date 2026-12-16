// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { PollingEvent } from '../services/api-types'
import { TerminalEventTranscript } from './TerminalEventTranscript'
import { useChatDisplayStore } from '../stores/useChatDisplayStore'
import { useQueuedMessageControlsStore } from '../stores/useQueuedMessageControlsStore'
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
    session_id: 'queued-live-session',
    timestamp,
    data: { type, data: fields },
  } as PollingEvent
}

afterEach(() => {
  vi.restoreAllMocks()
  localStorage.clear()
  useChatDisplayStore.setState({ showThinking: false, showTools: false })
  useQueuedMessageControlsStore.getState().set('queued-live-session', undefined)
})

describe('Running command stays live while a follow-up message is queued (#8630)', () => {
  it('keeps the active running command headline visible instead of collapsing to "Ran N commands"', async () => {
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    useChatDisplayStore.setState({ showThinking: false, showTools: false })

    const startTs = new Date(Date.now() - 40_000).toISOString()
    const runningTs = new Date(Date.now() - 35_000).toISOString()
    const queuedTs = new Date(Date.now() - 5_000).toISOString()
    const runningActivity = { state: 'running' as const, label: 'running', turnStartedAt: Date.now() - 40_000 }

    const events: PollingEvent[] = [
      makeEvent('u1', 1, 'user_message', { content: 'Run the test suite' }, startTs),
      makeEvent('t1-start', 2, 'tool_call_start', {
        tool_call_id: 'exec-1',
        tool_name: 'exec_command',
        server_name: 'codex-cli',
        tool_params: { arguments: '{"cmd":"git status"}' },
      }, startTs),
      makeEvent('t1-end', 3, 'tool_call_end', {
        tool_call_id: 'exec-1',
        tool_name: 'exec_command',
        server_name: 'codex-cli',
        result: 'ok',
      }, startTs),
      makeEvent('t2-start', 4, 'tool_call_start', {
        tool_call_id: 'exec-2',
        tool_name: 'exec_command',
        server_name: 'codex-cli',
        tool_params: { arguments: '{"cmd":"./deploy.sh nightly-tests"}' },
      }, runningTs),
      makeEvent('u-queued', 5, 'user_message', {
        content: 'Review the remaining onboarding bugs',
        metadata: {
          client_message_id: 'queued-msg-1',
          provisional: true,
          delivery_status: 'queued_for_turn',
          queue_position: 2,
        },
      }, queuedTs),
    ]

    await act(async () => {
      root.render(
        <TerminalEventTranscript
          events={events}
          terminal={null}
          runtimeActivity={runningActivity}
        />,
      )
    })

    const summary = host.querySelector('[data-testid="terminal-work-summary"]')
    expect(summary).not.toBeNull()
    expect(summary?.getAttribute('data-theme-tools-running')).toBe('true')
    expect(summary?.textContent).toContain('Running ./deploy.sh nightly-tests')
    expect(summary?.textContent).not.toContain('Ran 2 commands')

    // Once that queued message starts/is delivered, an older unclosed command is no longer treated as live.
    const startedEvents = events.map(event => event.id === 'u-queued'
      ? makeEvent('u-queued', 5, 'user_message', {
          content: 'Review the remaining onboarding bugs',
          metadata: {
            client_message_id: 'queued-msg-1',
            confirmation: 'confirmed',
            delivery_status: 'next_turn_started',
          },
        }, queuedTs)
      : event)

    await act(async () => {
      root.render(
        <TerminalEventTranscript
          events={startedEvents}
          terminal={null}
          runtimeActivity={runningActivity}
        />,
      )
    })

    const settledSummary = host.querySelector('[data-testid="terminal-work-summary"]')
    expect(settledSummary?.getAttribute('data-theme-tools-running')).toBe('false')
    expect(settledSummary?.textContent).toContain('Ran 2 commands')

    await act(async () => { root.unmount() })
    host.remove()
  })

  it('keeps Move to background and Ctrl+B active for a 35s foreground Bash when a message is queued', async () => {
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    useChatDisplayStore.setState({ showThinking: false, showTools: true })
    const bgSpy = vi.spyOn(agentApi, 'backgroundSessionCommand').mockResolvedValue({ backgrounded: true, tool_call_id: 'toolu_bash_q' })

    const overDelayTs = new Date(Date.now() - 35_000).toISOString()
    const queuedTs = new Date(Date.now() - 5_000).toISOString()
    const runningActivity = { state: 'running' as const, label: 'running', turnStartedAt: Date.now() - 35_000 }

    useQueuedMessageControlsStore.getState().set('queued-live-session', {
      messages: {
        'queued-store-1': {
          message_id: 'srv-q1',
          client_message_id: 'queued-store-1',
          content: 'Next request',
          started: false,
          queue_position: 1,
        } as never,
      },
      busyMessageId: null,
      canEdit: true,
      editable: true,
      act: vi.fn(),
    })

    const events: PollingEvent[] = [
      makeEvent('u1', 1, 'user_message', { content: 'Run checks' }, overDelayTs),
      makeEvent('t1', 2, 'tool_call_start', {
        tool_call_id: 'toolu_bash_q',
        tool_name: 'Bash',
        server_name: 'claude-code',
        tool_params: { arguments: '{"command":"./scripts/verify.sh"}' },
      }, overDelayTs),
      makeEvent('u-q', 3, 'user_message', {
        content: 'Next request',
        metadata: { client_message_id: 'queued-store-1' },
      }, queuedTs),
    ]

    await act(async () => {
      root.render(
        <TerminalEventTranscript
          events={events}
          terminal={null}
          runtimeActivity={runningActivity}
          canBackgroundCommand
        />,
      )
    })

    const group = host.querySelector('[data-testid="terminal-tool-call-group"]')
    expect(group?.getAttribute('data-theme-tools-running')).toBe('true')
    expect(group?.textContent).toContain('Running ./scripts/verify.sh')
    expect(host.querySelector('[data-testid="move-to-background-button"]')).not.toBeNull()

    await act(async () => {
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'b', ctrlKey: true, bubbles: true }))
    })
    expect(bgSpy).toHaveBeenCalledWith('queued-live-session', 'toolu_bash_q')

    await act(async () => { root.unmount() })
    host.remove()
  })
})
