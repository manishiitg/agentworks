// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useLiveRefetch } from './useLiveRefetch'
import { connectionLiveFeed, liveFeed, resetLiveFeeds } from '../services/liveFeed'
import { registerRemoteProject, unregisterRemoteProject } from '../utils/remoteSessions'
import { setAuthToken, clearAuthToken } from '../services/api'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

function makeStream() {
  let controller!: ReadableStreamDefaultController<Uint8Array>
  const encoder = new TextEncoder()
  const body = new ReadableStream<Uint8Array>({ start(c) { controller = c } })
  return {
    response: { ok: true, status: 200, headers: new Headers(), body } as Response,
    push(text: string) { controller.enqueue(encoder.encode(text)) },
    close() { try { controller.close() } catch { /* closed */ } },
  }
}

describe('useLiveRefetch (#4732)', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    localStorage.clear()
    setAuthToken('tok-refetch')
    resetLiveFeeds({ reopen: false })
    Object.defineProperty(document, 'hidden', { configurable: true, get: () => false })
  })

  afterEach(() => {
    unregisterRemoteProject('remote-proj-1')
    resetLiveFeeds({ reopen: false })
    clearAuthToken()
    vi.restoreAllMocks()
    vi.useRealTimers()
  })

  it('tracks remote project feed status instead of local liveFeed status for fallback polling', async () => {
    registerRemoteProject('remote-proj-1', 'srv-remote')
    const localStream = makeStream()
    vi.spyOn(globalThis, 'fetch').mockImplementation(url => {
      const target = String(url)
      if (target.includes('/api/connections/srv-remote')) {
        return Promise.resolve({ ok: false, status: 502, headers: new Headers(), body: null } as Response)
      }
      return Promise.resolve(localStream.response)
    })

    // Keep local liveFeed live while remote connection feed fails.
    const unsubLocal = liveFeed.subscribe(['sessions'], null, () => {})
    await vi.advanceTimersByTimeAsync(0)
    localStream.push('event: resync\ndata: {}\n\n')
    await vi.advanceTimersByTimeAsync(0)
    expect(liveFeed.getStatus()).toBe('live')

    const refetch = vi.fn()
    function Probe() {
      useLiveRefetch(refetch, {
        kinds: ['crew_panel'],
        project: 'remote-proj-1',
        fallbackMs: 2_000,
        safetyMs: 0,
      })
      return null
    }
    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => { root.render(<Probe />) })
      await vi.advanceTimersByTimeAsync(2_100)
      // Remote feed is not live, so fallbackMs (2s) MUST run even though local liveFeed is live.
      expect(refetch).toHaveBeenCalledTimes(1)
    } finally {
      await act(async () => root.unmount())
      unsubLocal()
      localStream.close()
      connectionLiveFeed('/api/connections/srv-remote').reset({ reopen: false })
    }
  })

  it('defers hidden-tab notices and fires once on visibilitychange while respecting minIntervalMs', async () => {
    const localStream = makeStream()
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(localStream.response)
    let hidden = true
    Object.defineProperty(document, 'hidden', { configurable: true, get: () => hidden })

    const refetch = vi.fn()
    function Probe() {
      useLiveRefetch(refetch, {
        kinds: ['sessions'],
        fallbackMs: 5_000,
        safetyMs: 0,
        minIntervalMs: 3_000,
        refreshOnFocus: true,
      })
      return null
    }
    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => { root.render(<Probe />) })
      await vi.advanceTimersByTimeAsync(0)
      localStream.push('event: resync\ndata: {}\n\n')
      await vi.advanceTimersByTimeAsync(0)
      // Hidden tab must not refetch immediately.
      expect(refetch).toHaveBeenCalledTimes(0)

      // Returning visible replays once (not twice via duplicate visibilitychange listeners).
      hidden = false
      await act(async () => { document.dispatchEvent(new Event('visibilitychange')) })
      expect(refetch).toHaveBeenCalledTimes(1)
    } finally {
      await act(async () => root.unmount())
      localStream.close()
    }
  })

  it('coalesces scoped notices without turning a burst into a global reload', async () => {
    const stream = makeStream()
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(stream.response)
    const all = vi.fn(), scoped = vi.fn()
    function Probe() {
      useLiveRefetch(all, { kinds: ['sessions'], refetchProjects: scoped, fallbackMs: 0, minIntervalMs: 1000, ignoreUnscopedSessions: true })
      return null
    }
    const root = createRoot(document.createElement('div'))
    try {
      await act(async () => { root.render(<Probe />) })
      await vi.advanceTimersByTimeAsync(0)
      for (const project of ['a', '', 'b', 'c', 'b']) {
        stream.push('event: change\ndata: ' + JSON.stringify({ kind: 'sessions', project }) + '\n\n')
      }
      await vi.advanceTimersByTimeAsync(1001)
      expect(scoped.mock.calls.map(([ids]) => [...ids])).toEqual([['a'], ['b', 'c']])
      expect(all).not.toHaveBeenCalled()
    } finally {
      await act(async () => root.unmount())
      stream.close()
    }
  })

  it('subscribes to explicit connection feed and ignores unscoped sessions notices when configured (#7913)', async () => {
    const localStream = makeStream()
    const sshStream = makeStream()
    vi.spyOn(globalThis, 'fetch').mockImplementation(url => {
      if (String(url).includes('/api/connections/ssh-box/api/live')) {
        return Promise.resolve(sshStream.response)
      }
      return Promise.resolve(localStream.response)
    })

    const unsubLocal = liveFeed.subscribe(['sessions'], null, () => {})
    await vi.advanceTimersByTimeAsync(0)
    localStream.push('event: resync\ndata: {}\n\n')
    await vi.advanceTimersByTimeAsync(0)

    const refetch = vi.fn()
    function Probe() {
      useLiveRefetch(refetch, {
        kinds: ['sessions', 'crew_panel'],
        project: 'ssh-proj',
        connection: 'ssh-box',
        ignoreUnscopedSessions: true,
        fallbackMs: 60_000,
        safetyMs: 0,
      })
      return null
    }
    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => { root.render(<Probe />) })
      await vi.advanceTimersByTimeAsync(0)
      sshStream.push('event: resync\ndata: {}\n\n')
      await vi.advanceTimersByTimeAsync(0)
      expect(refetch).toHaveBeenCalledTimes(1)

      // Local Mac global sessions chatter must NOT wake the SSH connection watcher.
      localStream.push('event: change\ndata: {"kind":"sessions","project":""}\n\n')
      await vi.advanceTimersByTimeAsync(0)
      expect(refetch).toHaveBeenCalledTimes(1)

      // Unscoped sessions on the SSH feed itself is also ignored when ignoreUnscopedSessions=true.
      sshStream.push('event: change\ndata: {"kind":"sessions","project":""}\n\n')
      await vi.advanceTimersByTimeAsync(0)
      expect(refetch).toHaveBeenCalledTimes(1)

      // Project-scoped crew_panel notice on the SSH feed DOES trigger refetch.
      sshStream.push('event: change\ndata: {"kind":"crew_panel","project":"ssh-proj"}\n\n')
      await vi.advanceTimersByTimeAsync(0)
      expect(refetch).toHaveBeenCalledTimes(2)
    } finally {
      await act(async () => root.unmount())
      unsubLocal()
      localStream.close()
      sshStream.close()
      connectionLiveFeed('/api/connections/ssh-box').reset({ reopen: false })
    }
  })

  it('staggers visibilitychange/focus wake refetch when wakeDelayMs is set (#8306)', async () => {
    const localStream = makeStream()
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(localStream.response)
    let hidden = true
    Object.defineProperty(document, 'hidden', { configurable: true, get: () => hidden })

    const refetch = vi.fn()
    function Probe() {
      useLiveRefetch(refetch, {
        kinds: ['crew_panel'],
        project: 'stagger-proj',
        fallbackMs: 15_000,
        safetyMs: 0,
        minIntervalMs: 3_000,
        refreshOnFocus: true,
        wakeDelayMs: 140,
      })
      return null
    }
    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => { root.render(<Probe />) })
      await vi.advanceTimersByTimeAsync(0)
      localStream.push('event: resync\ndata: {}\n\n')
      await vi.advanceTimersByTimeAsync(0)
      expect(refetch).toHaveBeenCalledTimes(0)

      hidden = false
      await act(async () => { document.dispatchEvent(new Event('visibilitychange')) })
      // Must yield Frame 0 to active chat catch-up.
      expect(refetch).toHaveBeenCalledTimes(0)

      await act(async () => { await vi.advanceTimersByTimeAsync(139) })
      expect(refetch).toHaveBeenCalledTimes(0)

      await act(async () => { await vi.advanceTimersByTimeAsync(1) })
      expect(refetch).toHaveBeenCalledTimes(1)
    } finally {
      await act(async () => root.unmount())
      localStream.close()
    }
  })
})
