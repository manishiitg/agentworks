// @vitest-environment happy-dom
import React, { act, useCallback, useState } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import type { PollingEvent, SessionBackgroundWorkItem, TerminalSnapshot } from '../services/api-types'
import { TerminalEventTranscript } from './TerminalEventTranscript'
import { ChatAgentsStrip } from './chat/ChatAgents'
import { useChatDisplayStore } from '../stores/useChatDisplayStore'

let mockBackgroundWorkItems: SessionBackgroundWorkItem[] = []

vi.mock('../hooks/useSessionBackgroundWork', () => ({
  useSessionBackgroundWork: () => ({
    active: mockBackgroundWorkItems.length > 0,
    items: mockBackgroundWorkItems,
    now: Date.now(),
    isStopping: () => false,
    stopItem: vi.fn(),
  }),
}))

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

function makeEvent(id: string, sequence: number, type: string, fields: Record<string, unknown>, timestamp = '2026-12-06T10:00:00Z'): PollingEvent {
  return {
    id,
    type,
    sequence,
    session_id: 'bg-dedup-session',
    timestamp,
    data: { type, data: fields },
  } as PollingEvent
}

afterEach(() => {
  mockBackgroundWorkItems = []
  localStorage.clear()
  useChatDisplayStore.setState({ showThinking: false, showTools: false })
})

// #5506: One running background task must show once (the pinned card above the composer),
// dropping both the live wait step row and the background-only footer line while pinned.
it('shows a running background task only in the pinned strip and falls back when dismissed (#5506)', async () => {
  mockBackgroundWorkItems = [{
    id: 'claude-task:b1',
    kind: 'claude_task',
    label: 'Run build & tests',
    started_at: new Date(Date.now() - 51_000).toISOString(),
    can_stop: true,
    status: 'npm test',
  }]
  const events: PollingEvent[] = [
    makeEvent('u1', 1, 'user_message', { content: 'Run the tests' }),
    makeEvent('t1-start', 2, 'tool_call_start', {
      tool_call_id: 'call-bash',
      tool_name: 'Bash',
      tool_params: { arguments: '{"command":"npm test","description":"Run build & tests","run_in_background":true}' },
    }),
    makeEvent('t1-end', 3, 'tool_call_end', {
      tool_call_id: 'call-bash',
      tool_name: 'Bash',
      result: 'started b1',
    }),
    makeEvent('t2-start', 4, 'tool_call_start', {
      tool_call_id: 'call-wait',
      tool_name: 'mcp__api-bridge__wait_for_background_tasks',
      tool_params: { arguments: '{}' },
    }, new Date(Date.now() - 51_000).toISOString()),
  ]
  const terminal = {
    terminal_id: 'main:bg-dedup-session',
    owner_id: 'main:bg-dedup-session',
    execution_kind: 'main_agent',
    session_id: 'bg-dedup-session',
    status: { status_meta: { context_used_tokens: 25_000, context_window_tokens: 200_000 } },
  } as unknown as TerminalSnapshot

  function Harness() {
    const [pinnedSessionId, setPinnedSessionId] = useState<string | null>(null)
    const onPinnedChange = useCallback((pinned: boolean, sessionId: string) => {
      setPinnedSessionId(current => (pinned ? sessionId : current === sessionId ? null : current))
    }, [])
    return (
      <>
        <TerminalEventTranscript
          terminal={terminal}
          events={events}
          searchable
          scrollKey="bg-dedup-harness"
          runtimeActivity={{ state: 'running', label: 'background running' }}
          hasPinnedBackgroundTask={pinnedSessionId === 'bg-dedup-session'}
        />
        <ChatAgentsStrip
          sessionId="bg-dedup-session"
          tabId="tab-1"
          helpers={[]}
          onPinnedChange={onPinnedChange}
        />
      </>
    )
  }

  const host = document.createElement('div')
  const root = createRoot(host)
  try {
    useChatDisplayStore.setState({ showThinking: false, showTools: false })
    await act(async () => { root.render(<Harness />) })

    // Pinned card owns the task.
    const pinnedLines = host.querySelectorAll('[data-testid="chat-work-line"]')
    expect(pinnedLines).toHaveLength(1)
    expect(pinnedLines[0].textContent).toContain('Run build & tests')

    // Live wait step row is dropped; prior completed Bash step remains non-running.
    expect(host.querySelector('[data-theme-tools-running="true"]')).toBeNull()
    expect(host.textContent).not.toContain('Waiting for a background command')
    expect(host.querySelector('[data-testid="terminal-work-summary"]')?.textContent).toBe('Ran 1 command')

    // Footer drops "Background agent running…" while preserving the context meter.
    const footer = host.querySelector('[data-testid="transcript-activity-footer"]')
    expect(footer?.textContent).not.toContain('Background agent running')
    expect(host.querySelector('[data-testid="transcript-context-meter"]')).not.toBeNull()

    // Dismissing the pinned card restores the fallback indicators so the user is never left blind.
    const dismiss = host.querySelector<HTMLButtonElement>('button[aria-label*="Remove"]')!
    await act(async () => { dismiss.click() })
    expect(host.querySelector('[data-testid="chat-work-line"]')).toBeNull()
    expect(host.querySelector('[data-theme-tools-running="true"]')?.textContent).toContain('Waiting for a background command')
    expect(host.querySelector('[data-testid="transcript-activity-footer"]')?.textContent).toContain('Background agent running…')
  } finally {
    await act(async () => root.unmount())
  }
})

it('drops a wait-only batch while pinned and renders it again once the wait completes (#5506)', async () => {
  const baseEvents: PollingEvent[] = [
    makeEvent('u1', 1, 'user_message', { content: 'Check status' }),
    makeEvent('r1', 2, 'llm_generation_end', { content: 'Waiting on the background build.' }),
    makeEvent('w1-start', 3, 'tool_call_start', {
      tool_call_id: 'call-wait-only',
      tool_name: 'mcp__api-bridge__wait_for_background_tasks',
      tool_params: { arguments: '{}' },
    }),
  ]
  const host = document.createElement('div')
  const root = createRoot(host)
  try {
    await act(async () => {
      root.render(
        <TerminalEventTranscript
          terminal={null}
          events={baseEvents}
          searchable
          scrollKey="bg-dedup-wait-only"
          runtimeActivity={{ state: 'running', label: 'waiting for background agents' }}
          hasPinnedBackgroundTask
        />,
      )
    })
    expect(host.querySelector('[data-testid="terminal-work-summary"]')).toBeNull()
    expect(host.querySelector('[data-theme-tools-running="true"]')).toBeNull()
    expect(host.querySelector('[data-testid="transcript-activity-footer"]')?.textContent).not.toContain('waiting for background agents')

    // Once the wait finishes, it appears in completed history even if another task is still pinned.
    const completedEvents: PollingEvent[] = [
      ...baseEvents,
      makeEvent('w1-end', 4, 'tool_call_end', {
        tool_call_id: 'call-wait-only',
        tool_name: 'mcp__api-bridge__wait_for_background_tasks',
        result: '{"finished":["b1"]}',
      }),
    ]
    await act(async () => {
      root.render(
        <TerminalEventTranscript
          terminal={null}
          events={completedEvents}
          searchable
          scrollKey="bg-dedup-wait-only"
          runtimeActivity={{ state: 'running', label: 'background running' }}
          hasPinnedBackgroundTask
        />,
      )
    })
    expect(host.querySelector('[data-testid="terminal-work-summary"]')?.textContent).toBe('Waited for a background command')
    expect(host.querySelector('[data-theme-tools-running="true"]')).toBeNull()
  } finally {
    await act(async () => root.unmount())
  }
})

it('keeps foreground working status and unrelated live tools while suppressing quiet background-wait repeats (#5506)', async () => {
  const quietPhase = makeEvent('p1', 2, 'turn_phase', {
    phase: 'quiet',
    text: 'Waiting for: a background command · 2 min',
    waiting_for: 'a background command',
    quiet_minutes: 2,
    since: '2026-12-06T10:00:00Z',
  })
  const waitOnlyEvents: PollingEvent[] = [
    makeEvent('u1', 1, 'user_message', { content: 'Wait for background' }),
    quietPhase,
    makeEvent('w-start', 3, 'tool_call_start', {
      tool_call_id: 'call-task-output',
      tool_name: 'TaskOutput',
      tool_params: { arguments: '{"task_id":"b1"}' },
    }),
  ]
  const host = document.createElement('div')
  const root = createRoot(host)
  try {
    // Wait-only running tool is omitted so no live step row is shown, yet quiet phase still softens instead of repeating.
    await act(async () => {
      root.render(
        <TerminalEventTranscript
          terminal={null}
          events={waitOnlyEvents}
          searchable
          scrollKey="bg-dedup-foreground"
          runtimeActivity={{ state: 'running', label: 'running' }}
          hasPinnedBackgroundTask
        />,
      )
    })
    expect(host.querySelector('[data-theme-tools-running="true"]')).toBeNull()
    expect(host.textContent).not.toContain('Waiting for a background command')
    const footer = host.querySelector('[data-testid="transcript-activity-footer"]')
    expect(footer?.textContent).toContain('Still working · no update for 2 min')
    expect(footer?.textContent).not.toContain('Waiting for: a background command')

    // An unrelated running Read step alongside TaskOutput stays live while TaskOutput stays omitted.
    const mixedEvents: PollingEvent[] = [
      ...waitOnlyEvents,
      makeEvent('r-start', 4, 'tool_call_start', {
        tool_call_id: 'call-read',
        tool_name: 'Read',
        tool_params: { arguments: '{"file_path":"/repo/src/foo.ts"}' },
      }),
    ]
    await act(async () => {
      root.render(
        <TerminalEventTranscript
          terminal={null}
          events={mixedEvents}
          searchable
          scrollKey="bg-dedup-foreground"
          runtimeActivity={{ state: 'running', label: 'running' }}
          hasPinnedBackgroundTask
        />,
      )
    })
    const liveRow = host.querySelector('[data-theme-tools-running="true"]')
    expect(liveRow?.textContent).toContain('Reading foo.ts…')
    expect(host.textContent).not.toContain('Waiting for a background command')
  } finally {
    await act(async () => root.unmount())
  }
})
