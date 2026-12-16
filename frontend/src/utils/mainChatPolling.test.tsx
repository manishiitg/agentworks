// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { agentApi, authApi } from '../services/api'
import { liveFeed, type LiveFeedKind, type LiveFeedNotice } from '../services/liveFeed'
import type { ChatContextView } from '../services/api-types'
import { invalidateChatIdentity } from './chatIdentity'
import { COLD_PROBE_RETRY_DELAYS_MS, fetchChatContextShared, useChatContextView } from '../products/work/useChatContextView'
import { SharedTokenUsageChip, SharedTokenUsageNotice } from '../components/providers/SharedTokenUsageNotice'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

describe('main chat polling and fetch deduplication (#4227)', () => {
  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
    invalidateChatIdentity()
  })

  it('deduplicates concurrent and fresh fetchChatContextShared calls and invalidates on identity change', async () => {
    const view: ChatContextView = {
      session_id: 'sess-context-1',
      used_tokens: 1200,
    } as ChatContextView
    const spy = vi.spyOn(agentApi, 'getChatContext').mockResolvedValue(view)

    const [first, second] = await Promise.all([
      fetchChatContextShared('sess-context-1'),
      fetchChatContextShared('sess-context-1'),
    ])
    expect(first).toBe(view)
    expect(second).toBe(view)
    expect(spy).toHaveBeenCalledTimes(1)

    const third = await fetchChatContextShared('sess-context-1')
    expect(third).toBe(view)
    expect(spy).toHaveBeenCalledTimes(1)

    invalidateChatIdentity()
    await fetchChatContextShared('sess-context-1')
    expect(spy).toHaveBeenCalledTimes(2)
  })

  it('does not fetch shared token usage when chat runs on the user own account (accountProvider === null)', async () => {
    const spy = vi.spyOn(authApi, 'getMyTokenUsage').mockResolvedValue({
      day_resets_at: '2026-11-27T00:00:00Z',
      week_resets_at: '2026-12-01T00:00:00Z',
    } as never)

    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <>
            <SharedTokenUsageChip accountProvider={null} sessionId="own-session" />
            <SharedTokenUsageNotice accountProvider={null} />
          </>
        )
      })
      expect(spy).not.toHaveBeenCalled()
      expect(host.textContent).toContain('Your own account')
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('auto-refreshes an idle chat once a cold background usage probe finishes and deduplicates across mounts', async () => {
    vi.useFakeTimers()
    const empty: ChatContextView = { session_id: 'sess-cold-1', used_tokens: 188000, limits: [], can_compact: false, can_new_chat: false }
    const ready: ChatContextView = {
      session_id: 'sess-cold-1',
      used_tokens: 188000,
      limits: [
        { label: '7d', used_percent: 17 },
        { label: '5h', used_percent: 13 },
      ],
      can_compact: false,
      can_new_chat: false,
    }
    const spy = vi.spyOn(agentApi, 'getChatContext')
      .mockResolvedValueOnce(empty)
      .mockResolvedValueOnce({ ...empty })
      .mockResolvedValueOnce(ready)

    function ProbeReader({ sessionId }: { sessionId: string }) {
      const view = useChatContextView(sessionId, false, true)
      return <span>{(view?.limits ?? []).map(l => `${l.label}:${l.used_percent}`).join(',') || 'empty'}</span>
    }

    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <>
            <ProbeReader sessionId="sess-cold-1" />
            <ProbeReader sessionId="sess-cold-1" />
          </>
        )
      })
      expect(spy).toHaveBeenCalledTimes(1)
      expect(host.textContent).toBe('emptyempty')

      await act(async () => { await vi.advanceTimersByTimeAsync(COLD_PROBE_RETRY_DELAYS_MS[0]) })
      expect(spy).toHaveBeenCalledTimes(2)
      expect(host.textContent).toBe('emptyempty')

      await act(async () => { await vi.advanceTimersByTimeAsync(COLD_PROBE_RETRY_DELAYS_MS[1]) })
      expect(spy).toHaveBeenCalledTimes(3)
      expect(host.textContent).toBe('7d:17,5h:137d:17,5h:13')

      // No further polling once limits are populated.
      await act(async () => { await vi.advanceTimersByTimeAsync(60_000) })
      expect(spy).toHaveBeenCalledTimes(3)
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('caps idle cold-probe retries and skips retrying when limits_note explains why limits are empty', async () => {
    vi.useFakeTimers()
    const spy = vi.spyOn(agentApi, 'getChatContext').mockImplementation(async (sessionId: string): Promise<ChatContextView> => {
      if (sessionId === 'sess-note') {
        return { session_id: sessionId, limits: [], limits_note: 'API key account', can_compact: false, can_new_chat: false }
      }
      return { session_id: sessionId, limits: [], can_compact: false, can_new_chat: false }
    })

    function ProbeReader({ sessionId }: { sessionId: string }) {
      useChatContextView(sessionId, false, true)
      return null
    }

    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => { root.render(<ProbeReader sessionId="sess-empty" />) })
      expect(spy).toHaveBeenCalledTimes(1)

      for (const delay of COLD_PROBE_RETRY_DELAYS_MS) {
        await act(async () => { await vi.advanceTimersByTimeAsync(delay) })
      }
      expect(spy).toHaveBeenCalledTimes(1 + COLD_PROBE_RETRY_DELAYS_MS.length)

      // No further retries once the cap is reached.
      await act(async () => { await vi.advanceTimersByTimeAsync(60_000) })
      expect(spy).toHaveBeenCalledTimes(1 + COLD_PROBE_RETRY_DELAYS_MS.length)

      spy.mockClear()
      await act(async () => { root.render(<ProbeReader sessionId="sess-note" />) })
      expect(spy).toHaveBeenCalledTimes(1)
      await act(async () => { await vi.advanceTimersByTimeAsync(60_000) })
      expect(spy).toHaveBeenCalledTimes(1)
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('syncs mounted useChatContextView subscribers on shared refreshes and account_limits livefeed notices', async () => {
    const initialA: ChatContextView = {
      session_id: 'sess-sync-a',
      used_tokens: 40_000,
      window_tokens: 1_000_000,
      limits: [{ label: '5h', used_percent: 12 }],
      can_compact: false,
      can_new_chat: false,
    }
    const updatedA: ChatContextView = {
      session_id: 'sess-sync-a',
      used_tokens: 68_000,
      window_tokens: 1_000_000,
      limits: [{ label: '5h', used_percent: 37 }],
      can_compact: false,
      can_new_chat: false,
    }
    const initialB: ChatContextView = {
      session_id: 'sess-sync-b',
      used_tokens: 12_000,
      window_tokens: 1_000_000,
      limits: [{ label: '5h', used_percent: 12 }],
      can_compact: false,
      can_new_chat: false,
    }
    const updatedB: ChatContextView = {
      session_id: 'sess-sync-b',
      used_tokens: 12_000,
      window_tokens: 1_000_000,
      limits: [{ label: '5h', used_percent: 37 }],
      can_compact: false,
      can_new_chat: false,
    }

    let emitAccountLimits: ((notice?: LiveFeedNotice) => void) | undefined
    vi.spyOn(liveFeed, 'subscribe').mockImplementation((kinds: readonly LiveFeedKind[], _workflow, onChange) => {
      if (kinds.includes('account_limits')) emitAccountLimits = onChange
      return () => {
        if (emitAccountLimits === onChange) emitAccountLimits = undefined
      }
    })

    let aCalls = 0
    let bCalls = 0
    const spy = vi.spyOn(agentApi, 'getChatContext').mockImplementation(async (sid: string) => {
      if (sid === 'sess-sync-a') {
        aCalls += 1
        return aCalls === 1 ? initialA : updatedA
      }
      bCalls += 1
      return bCalls === 1 ? initialB : updatedB
    })

    function Reader({ sessionId, busy = false }: { sessionId: string; busy?: boolean }) {
      const view = useChatContextView(sessionId, busy, true)
      return <span>{view ? `${view.used_tokens}:${view.limits?.[0]?.used_percent ?? 0}` : 'none'}</span>
    }

    // Warm thread B's cache before the account_limits notice arrives.
    const cachedB = await fetchChatContextShared('sess-sync-b')
    expect(cachedB.limits?.[0]?.used_percent).toBe(12)

    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <>
            <Reader sessionId="sess-sync-a" busy={false} />
            <Reader sessionId="sess-sync-a" busy={true} />
          </>
        )
      })
      expect(host.textContent).toBe('40000:1240000:12')
      expect(emitAccountLimits).toBeDefined()

      // An account_limits livefeed notice refreshes thread A and broadcasts to both idle + busy mounts.
      await act(async () => {
        emitAccountLimits?.({ kind: 'account_limits', project: '', workflow: '' })
        await Promise.resolve()
        await Promise.resolve()
      })
      expect(host.textContent).toBe('68000:3768000:37')

      // Thread B's previously cached snapshot is now invalidated by the account_limits notice.
      const freshB = await fetchChatContextShared('sess-sync-b')
      expect(freshB.limits?.[0]?.used_percent).toBe(37)
      expect(spy).toHaveBeenCalledTimes(4)
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('queues one trailing refresh when a forced revision arrives while a fetch is already in flight', async () => {
    let resolveFirst!: (view: ChatContextView) => void
    const firstPromise = new Promise<ChatContextView>(resolve => { resolveFirst = resolve })
    const secondView: ChatContextView = {
      session_id: 'sess-inflight',
      used_tokens: 95_000,
      window_tokens: 1_000_000,
      can_compact: false,
      can_new_chat: false,
    }
    const spy = vi.spyOn(agentApi, 'getChatContext')
      .mockReturnValueOnce(firstPromise)
      .mockResolvedValueOnce(secondView)

    const p1 = fetchChatContextShared('sess-inflight', true, 'rev:ev-1')
    // Same reasonKey deduplicates with no follow-up.
    const pSame = fetchChatContextShared('sess-inflight', true, 'rev:ev-1')
    expect(pSame).toBe(p1)
    // A newer event arriving mid-flight schedules one trailing fetch.
    const p2 = fetchChatContextShared('sess-inflight', true, 'rev:ev-2')
    expect(p2).toBe(p1)
    expect(spy).toHaveBeenCalledTimes(1)

    resolveFirst({
      session_id: 'sess-inflight',
      used_tokens: 50_000,
      window_tokens: 1_000_000,
      can_compact: false,
      can_new_chat: false,
    })
    await p1
    await Promise.resolve()
    await Promise.resolve()

    expect(spy).toHaveBeenCalledTimes(2)
    const latest = await fetchChatContextShared('sess-inflight')
    expect(latest.used_tokens).toBe(95_000)
  })
})
