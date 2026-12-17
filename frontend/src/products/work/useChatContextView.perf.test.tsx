// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  fetchChatContextShared,
  getChatContextEventPerfStatsForTest,
  resetChatContextEventPerfStatsForTest,
  useChatContextView,
} from './useChatContextView'
import { chatContextChangedEvent } from './ChatContextItems'
import { agentApi } from '../../services/api'
import type { ChatContextView } from '../../services/api-types'
import { useChatStore } from '../../stores/useChatStore'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

function makeView(sessionId: string, usedTokens: number): ChatContextView {
  return {
    session_id: sessionId,
    used_tokens: usedTokens,
    can_compact: false,
    can_new_chat: true,
  } as ChatContextView
}

describe('useChatContextView single-listener fan-out and synchronous cache switch (#8300)', () => {
  let host: HTMLDivElement
  let root: Root

  beforeEach(() => {
    resetChatContextEventPerfStatsForTest()
    useChatStore.setState({ chatTabs: {}, tabEvents: {} })
    host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    host.remove()
    vi.restoreAllMocks()
    resetChatContextEventPerfStatsForTest()
  })

  it('notifies N mounted subscribers linearly (O(N), not N^2) on chat-context-changed and skips identical repeats', async () => {
    const initial = makeView('sess-fanout', 10_000)
    vi.spyOn(agentApi, 'getChatContext').mockResolvedValue(initial)
    const infoSpy = vi.spyOn(console, 'info').mockImplementation(() => {})
    const seen: Record<number, number[]> = { 0: [], 1: [], 2: [], 3: [], 4: [] }

    function Subscriber({ index, sessionId }: { index: number; sessionId: string }) {
      const view = useChatContextView(sessionId)
      if (view) seen[index].push(view.used_tokens ?? 0)
      return React.createElement('span', { 'data-sub': index }, String(view?.used_tokens ?? ''))
    }

    await act(async () => {
      root.render(
        React.createElement(
          'div',
          null,
          [0, 1, 2, 3, 4].map(index =>
            React.createElement(Subscriber, { key: index, index, sessionId: 'sess-fanout' }),
          ),
        ),
      )
      await Promise.resolve()
      await Promise.resolve()
    })

    expect(getChatContextEventPerfStatsForTest().windowListenerAttached).toBe(true)
    const updated = makeView('sess-fanout', 42_000)

    await act(async () => {
      window.dispatchEvent(new CustomEvent(chatContextChangedEvent, { detail: updated }))
    })

    const statsAfterFirst = getChatContextEventPerfStatsForTest()
    expect(statsAfterFirst.dispatches).toBe(1)
    expect(statsAfterFirst.notifications).toBe(5)
    expect(
      infoSpy.mock.calls.some(args =>
        String(args[0] ?? '').includes('[CHAT_CONTEXT_PERF] event=context_changed_fanout subscribers=5 dispatches=1'),
      ),
    ).toBe(true)

    // Re-dispatching the exact same view reference (e.g. after fetchChatContextShared already notified)
    // must short-circuit with zero additional subscriber fan-out.
    await act(async () => {
      window.dispatchEvent(new CustomEvent(chatContextChangedEvent, { detail: updated }))
    })
    const statsAfterDup = getChatContextEventPerfStatsForTest()
    expect(statsAfterDup.notifications).toBe(5)
    expect(statsAfterDup.skippedDuplicates).toBeGreaterThanOrEqual(1)

    // Unmounting all subscribers detaches the shared window listener.
    await act(async () => root.unmount())
    expect(getChatContextEventPerfStatsForTest().windowListenerAttached).toBe(false)
    root = createRoot(host)
  })

  it('reads cached ChatContextView synchronously on sessionId switch without flashing null', async () => {
    const viewA = makeView('sess-a', 11_000)
    const viewB = makeView('sess-b', 22_000)
    vi.spyOn(agentApi, 'getChatContext').mockImplementation(async (sid: string) =>
      sid === 'sess-a' ? viewA : viewB,
    )
    await fetchChatContextShared('sess-a', true)
    await fetchChatContextShared('sess-b', true)

    const observedTokens: Array<number | null> = []
    function Viewer({ sessionId }: { sessionId: string }) {
      const view = useChatContextView(sessionId)
      observedTokens.push(view?.used_tokens ?? null)
      return React.createElement('span', null, String(view?.used_tokens ?? 'none'))
    }

    await act(async () => {
      root.render(React.createElement(Viewer, { sessionId: 'sess-a' }))
    })
    expect(observedTokens[0]).toBe(11_000)

    observedTokens.length = 0
    await act(async () => {
      root.render(React.createElement(Viewer, { sessionId: 'sess-b' }))
    })
    // First render after switching to cached sess-b must already show 22_000 (never null or 11_000).
    expect(observedTokens[0]).toBe(22_000)
  })
})
