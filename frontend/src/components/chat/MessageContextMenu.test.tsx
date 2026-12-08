// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { PollingEvent } from '../../services/api-types'
import { TerminalEventTranscript } from '../TerminalEventTranscript'
import { CHAT_INSERT_QUOTE_EVENT, type InsertQuoteDetail } from './ReplyQuote'
import { markdownToPlainText } from './MessageContextMenu'
import type { MessageEditActions } from './EditResendMessage'

vi.mock('react-virtuoso', () => ({
  Virtuoso: ({ data, itemContent, computeItemKey, firstItemIndex = 0 }: {
    data: { key: string }[]
    firstItemIndex?: number
    itemContent: (index: number, item: { key: string }) => React.ReactNode
    computeItemKey: (index: number, item: { key: string }) => string
  }) => <>{data.map((item, index) => <React.Fragment key={computeItemKey(index, item)}>{itemContent(firstItemIndex + index, item)}</React.Fragment>)}</>,
}))
vi.mock('../useTranscriptScroll', async original => ({
  ...await original<typeof import('../useTranscriptScroll')>(),
  useTranscriptScroll: () => ({
    following: true,
    settled: true,
    positioned: true,
    scrollerRef: vi.fn(),
    layoutChanged: vi.fn(),
    heightChanged: vi.fn(),
    jumpToLatest: vi.fn(),
    jumpToKey: vi.fn(),
    pause: vi.fn(),
    preserveDisclosure: vi.fn(),
    preserveReadingPosition: vi.fn(),
  }),
}))
vi.mock('../events/EventDispatcher', () => ({ EventDispatcher: () => null }))
vi.mock('../ui/MarkdownRenderer', () => ({
  ConversationMarkdownRenderer: ({ content }: { content: string }) => <span>{content}</span>,
}))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

function makeEvent(id: string, sequence: number, type: string, fields: Record<string, unknown>): PollingEvent {
  return {
    id,
    type,
    sequence,
    session_id: 'ctx-menu-chat',
    timestamp: '2026-12-08T04:00:00Z',
    data: { type, data: fields },
  } as PollingEvent
}

const sampleEvents: PollingEvent[] = [
  makeEvent('u-1', 1, 'user_message', { content: 'Check the **deploy** logs' }),
  makeEvent('a-1', 2, 'unified_completion', { final_result: '## Status\nAll **checks** passed in [docs](https://example.com).' }),
]

afterEach(() => {
  vi.restoreAllMocks()
})

describe('MessageContextMenu', () => {
  it('converts Markdown to clean plain text', () => {
    expect(markdownToPlainText('## Status\nAll **checks** passed in [docs](https://example.com) with `ok`.')).toBe(
      'Status\nAll checks passed in docs with ok.',
    )
  })

  it('opens user message context menu with copy, quote, edit, rewind, fork, and save point', async () => {
    const writeText = vi.fn(async () => {})
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })

    const onFork = vi.fn(async () => {})
    const onRewind = vi.fn(async () => {})
    const messageEdit: MessageEditActions = {
      events: sampleEvents,
      preview: vi.fn(async () => ({ ok: true, provider: 'claude-code', native: true, later_messages: 1, team_copy: false })),
      resend: vi.fn(async () => {}),
      rewind: onRewind,
      putInComposer: vi.fn(),
    }

    const quoted: InsertQuoteDetail[] = []
    const onQuote = (event: Event) => {
      const detail = (event as CustomEvent<InsertQuoteDetail>).detail
      detail.handled = true
      quoted.push(detail)
    }
    window.addEventListener(CHAT_INSERT_QUOTE_EVENT, onQuote)

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <TerminalEventTranscript
            terminal={null}
            events={sampleEvents}
            searchable
            scrollKey="user-context-menu-test"
            quoteTabId="tab-1"
            messageEdit={messageEdit}
            onForkFromMessage={onFork}
          />,
        )
      })

      const userMsg = host.querySelector<HTMLElement>('[data-role="user"]')!
      expect(userMsg).toBeTruthy()

      // Shift+Right-click preserves native menu.
      await act(async () => {
        userMsg.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 80, clientY: 90, shiftKey: true }))
      })
      expect(document.body.querySelector('[data-testid="chat-message-context-menu"]')).toBeNull()

      // Ordinary right-click opens custom menu.
      await act(async () => {
        userMsg.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 80, clientY: 90 }))
      })
      const menu = document.body.querySelector('[data-testid="chat-message-context-menu"]')!
      expect(menu).toBeTruthy()
      expect(menu.querySelector('[data-testid="chat-context-copy"]')).toBeTruthy()
      expect(menu.querySelector('[data-testid="chat-context-copy-markdown"]')).toBeTruthy()
      expect(menu.querySelector('[data-testid="chat-context-attach-context"]')).toBeTruthy()
      expect(menu.querySelector('[data-testid="chat-context-edit"]')).toBeTruthy()
      expect(menu.querySelector('[data-testid="chat-context-rewind"]')).toBeTruthy()
      expect(menu.querySelector('[data-testid="chat-context-fork"]')).toBeTruthy()
      expect(menu.querySelector('[data-testid="chat-context-save-point"]')).toBeTruthy()

      // Attach message as context dispatches quote event.
      await act(async () => {
        menu.querySelector<HTMLButtonElement>('[data-testid="chat-context-attach-context"]')!.click()
      })
      expect(quoted).toEqual([expect.objectContaining({ tabId: 'tab-1', text: 'Check the **deploy** logs' })])
      expect(document.body.querySelector('[data-testid="chat-message-context-menu"]')).toBeNull()

      // Re-open and choose Rewind to here -> confirm rewind.
      await act(async () => {
        userMsg.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 80, clientY: 90 }))
      })
      await act(async () => {
        document.body.querySelector<HTMLButtonElement>('[data-testid="chat-context-rewind"]')!.click()
        await Promise.resolve()
      })
      expect(host.querySelector('[data-testid="rewind-confirm-editor"]')).toBeTruthy()
      await act(async () => {
        host.querySelector<HTMLButtonElement>('[data-testid="rewind-confirm-submit"]')!.click()
        await Promise.resolve()
      })
      expect(onRewind).toHaveBeenCalledWith({ eventId: 'u-1', sequence: 1, revertFiles: false })

      // Re-open and choose Fork from here.
      await act(async () => {
        userMsg.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 80, clientY: 90 }))
      })
      await act(async () => {
        document.body.querySelector<HTMLButtonElement>('[data-testid="chat-context-fork"]')!.click()
        await Promise.resolve()
      })
      expect(onFork).toHaveBeenCalledWith('u-1')
    } finally {
      window.removeEventListener(CHAT_INSERT_QUOTE_EVENT, onQuote)
      await act(async () => root.unmount())
      host.remove()
    }
  })

  it('opens assistant message context menu with copy, markdown copy, quote, fork from turn, and Escape dismiss', async () => {
    const writeText = vi.fn(async () => {})
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })

    const onFork = vi.fn(async () => {})
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <TerminalEventTranscript
            terminal={null}
            events={sampleEvents}
            searchable
            scrollKey="assistant-context-menu-test"
            quoteTabId="tab-1"
            onForkFromMessage={onFork}
          />,
        )
      })

      const assistantMsg = host.querySelector<HTMLElement>('[data-role="assistant"]')!
      expect(assistantMsg).toBeTruthy()

      await act(async () => {
        assistantMsg.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 120, clientY: 140 }))
      })
      const menu = document.body.querySelector('[data-testid="chat-message-context-menu"]')!
      expect(menu).toBeTruthy()
      expect(menu.querySelector('[data-testid="chat-context-edit"]')).toBeNull()
      expect(menu.querySelector('[data-testid="chat-context-rewind"]')).toBeNull()
      expect(menu.querySelector('[data-testid="chat-context-fork"]')).toBeTruthy()

      // Copy message as Markdown writes raw markdown.
      await act(async () => {
        menu.querySelector<HTMLButtonElement>('[data-testid="chat-context-copy-markdown"]')!.click()
        await Promise.resolve()
      })
      expect(writeText).toHaveBeenCalledWith('## Status\nAll **checks** passed in [docs](https://example.com).')

      // Fork from assistant message forks through the owning user turn event ID.
      await act(async () => {
        assistantMsg.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 120, clientY: 140 }))
      })
      await act(async () => {
        document.body.querySelector<HTMLButtonElement>('[data-testid="chat-context-fork"]')!.click()
        await Promise.resolve()
      })
      expect(onFork).toHaveBeenCalledWith('u-1')

      // Escape dismisses open menu.
      await act(async () => {
        assistantMsg.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 120, clientY: 140 }))
      })
      expect(document.body.querySelector('[data-testid="chat-message-context-menu"]')).toBeTruthy()
      await act(async () => {
        document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
      })
      expect(document.body.querySelector('[data-testid="chat-message-context-menu"]')).toBeNull()
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })

  it('hides write actions on read-only transcripts while keeping copy available', async () => {
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <TerminalEventTranscript
            terminal={null}
            events={sampleEvents}
            scrollKey="readonly-context-menu-test"
          />,
        )
      })
      const assistantMsg = host.querySelector<HTMLElement>('[data-role="assistant"]')!
      await act(async () => {
        assistantMsg.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 60, clientY: 60 }))
      })
      const menu = document.body.querySelector('[data-testid="chat-message-context-menu"]')!
      expect(menu.querySelector('[data-testid="chat-context-copy"]')).toBeTruthy()
      expect(menu.querySelector('[data-testid="chat-context-copy-markdown"]')).toBeTruthy()
      expect(menu.querySelector('[data-testid="chat-context-attach-context"]')).toBeNull()
      expect(menu.querySelector('[data-testid="chat-context-fork"]')).toBeNull()
      expect(menu.querySelector('[data-testid="chat-context-save-point"]')).toBeNull()
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })
})
