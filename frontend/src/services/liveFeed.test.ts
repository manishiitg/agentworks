// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { connectionLiveFeed, liveFeed, resetLiveFeeds, type LiveFeedNotice } from './liveFeed'
import { clearAuthToken, getAuthToken, setAuthToken } from './api'
import { invalidateChatIdentity } from '../utils/chatIdentity'

function createStreamResponse(headers?: Record<string, string>) {
  let controller!: ReadableStreamDefaultController<Uint8Array>
  const encoder = new TextEncoder()
  const body = new ReadableStream<Uint8Array>({
    start(c) { controller = c },
  })
  return {
    response: {
      ok: true,
      status: 200,
      headers: new Headers(headers),
      body,
    } as Response,
    push(chunk: string) { controller.enqueue(encoder.encode(chunk)) },
    close() { try { controller.close() } catch { /* already closed */ } },
  }
}

describe('liveFeed SSE client (#4732)', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    localStorage.clear()
    setAuthToken('tok-1')
    resetLiveFeeds({ reopen: false })
  })

  afterEach(() => {
    resetLiveFeeds({ reopen: false })
    clearAuthToken()
    vi.restoreAllMocks()
    vi.useRealTimers()
  })

  it('delivers resync and filtered notices while isolating throwing listeners', async () => {
    const stream = createStreamResponse({ 'X-Renewed-Token': 'tok-renewed' })
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(stream.response)
    const errSpy = vi.spyOn(console, 'error').mockImplementation(() => {})

    const received: Array<LiveFeedNotice | undefined> = []
    const unsubBad = liveFeed.subscribe(['sessions'], null, () => { throw new Error('boom') })
    const unsubGood = liveFeed.subscribe(['sessions', 'report'], 'Workflow/alpha', n => received.push(n))
    const unsubOther = liveFeed.subscribe(['report'], 'Workflow/beta', n => received.push(n))

    try {
      await vi.advanceTimersByTimeAsync(0)
      expect(fetchSpy).toHaveBeenCalledTimes(1)
      // Silent token renewal persisted without tearing down the active stream.
      expect(getAuthToken()).toBe('tok-renewed')
      expect(fetchSpy).toHaveBeenCalledTimes(1)

      stream.push('event: resync\ndata: {}\n\n')
      await vi.advanceTimersByTimeAsync(0)
      expect(liveFeed.getStatus()).toBe('live')
      // Good + other both got resync even though unsubBad threw.
      expect(received).toEqual([undefined, undefined])
      expect(errSpy).toHaveBeenCalled()

      stream.push('event: change\ndata: {"kind":"report","workflow":"Workflow/alpha"}\n\n')
      await vi.advanceTimersByTimeAsync(0)
      expect(received).toEqual([undefined, undefined, { kind: 'report', workflow: 'Workflow/alpha' }])
    } finally {
      unsubBad()
      unsubGood()
      unsubOther()
      stream.close()
    }
  })

  it('stops retrying on 401 until a new auth token is stored', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch')
      .mockResolvedValueOnce({ ok: false, status: 401, headers: new Headers(), body: null } as Response)
      .mockImplementation(() => Promise.resolve(createStreamResponse().response))

    const unsub = liveFeed.subscribe(['sessions'], null, () => {})
    try {
      await vi.advanceTimersByTimeAsync(0)
      expect(fetchSpy).toHaveBeenCalledTimes(1)
      expect(liveFeed.getStatus()).toBe('offline')

      // Advance well past fast and slow retry intervals: must not retry with the same rejected token.
      await vi.advanceTimersByTimeAsync(120_000)
      expect(fetchSpy).toHaveBeenCalledTimes(1)

      // New sign-in token automatically resumes the live stream.
      setAuthToken('tok-2')
      await vi.advanceTimersByTimeAsync(0)
      expect(fetchSpy).toHaveBeenCalledTimes(2)
    } finally {
      unsub()
    }
  })

  it('aborts stalled streams after 45s silence watchdog and reconnects', async () => {
    const s1 = createStreamResponse()
    const s2 = createStreamResponse()
    const fetchSpy = vi.spyOn(globalThis, 'fetch')
      .mockResolvedValueOnce(s1.response)
      .mockResolvedValueOnce(s2.response)

    const unsub = liveFeed.subscribe(['sessions'], null, () => {})
    try {
      await vi.advanceTimersByTimeAsync(0)
      s1.push('event: resync\ndata: {}\n\n')
      await vi.advanceTimersByTimeAsync(0)
      expect(liveFeed.getStatus()).toBe('live')

      // Heartbeat at 30s keeps the stream alive.
      await vi.advanceTimersByTimeAsync(30_000)
      s1.push(': heartbeat\n\n')
      await vi.advanceTimersByTimeAsync(0)
      await vi.advanceTimersByTimeAsync(30_000)
      expect(fetchSpy).toHaveBeenCalledTimes(1)

      // Past 45s of silence (checked every 5s) aborts s1 and schedules a reconnect.
      await vi.advanceTimersByTimeAsync(25_000)
      expect(fetchSpy).toHaveBeenCalledTimes(2)
    } finally {
      unsub()
      s1.close()
      s2.close()
    }
  })

  it('reconnects immediately on window online during slow retry and closes on identity invalidation', async () => {
    const s2 = createStreamResponse()
    const fetchSpy = vi.spyOn(globalThis, 'fetch')
      .mockRejectedValueOnce(new Error('net1'))
      .mockRejectedValueOnce(new Error('net2'))
      .mockRejectedValueOnce(new Error('net3'))
      .mockResolvedValueOnce(s2.response)

    const unsub = liveFeed.subscribe(['sessions'], null, () => {})
    try {
      await vi.advanceTimersByTimeAsync(0)
      await vi.advanceTimersByTimeAsync(2_000)
      await vi.advanceTimersByTimeAsync(2_000)
      expect(fetchSpy).toHaveBeenCalledTimes(3)
      expect(liveFeed.getStatus()).toBe('offline')

      // Coming online wakes slow-retry immediately instead of waiting 60s.
      window.dispatchEvent(new Event('online'))
      await vi.advanceTimersByTimeAsync(0)
      expect(fetchSpy).toHaveBeenCalledTimes(4)

      s2.push('event: resync\ndata: {}\n\n')
      await vi.advanceTimersByTimeAsync(0)
      expect(liveFeed.getStatus()).toBe('live')

      // Account change / logout closes active stream immediately.
      invalidateChatIdentity()
      expect(liveFeed.getStatus()).toBe('offline')
    } finally {
      unsub()
      s2.close()
    }
  })

  it('evicts closed connectionLiveFeed instances when last listener unsubscribes', async () => {
    const s1 = createStreamResponse()
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(s1.response)
    const feed1 = connectionLiveFeed('/api/connections/remote-a')
    const unsub = feed1.subscribe(['sessions'], null, () => {})
    await vi.advanceTimersByTimeAsync(0)
    expect(connectionLiveFeed('/api/connections/remote-a')).toBe(feed1)
    unsub()
    s1.close()
    const feed2 = connectionLiveFeed('/api/connections/remote-a')
    expect(feed2).not.toBe(feed1)
    feed2.reset({ reopen: false })
  })

  it('ignores X-Renewed-Token from proxied connectionLiveFeed responses (#5774)', async () => {
    const remoteStream = createStreamResponse({ 'X-Renewed-Token': 'remote-token-should-not-stick' })
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(remoteStream.response)
    const feed = connectionLiveFeed('/api/connections/remote-b')
    const unsub = feed.subscribe(['sessions'], null, () => {})
    try {
      await vi.advanceTimersByTimeAsync(0)
      expect(getAuthToken()).toBe('tok-1')
    } finally {
      unsub()
      remoteStream.close()
    }
  })

  it('reopens primary liveFeed on direct JWT account-to-account token switch (#5774)', async () => {
    const makeJwt = (sub: string) => {
      const header = btoa(JSON.stringify({ alg: 'HS256', typ: 'JWT' })).replace(/=+$/, '')
      const payload = btoa(JSON.stringify({ sub })).replace(/=+$/, '')
      return `${header}.${payload}.sig`
    }
    const jwtA = makeJwt('user-a')
    const jwtB = makeJwt('user-b')
    setAuthToken(jwtA)
    const s1 = createStreamResponse()
    const s2 = createStreamResponse()
    const fetchSpy = vi.spyOn(globalThis, 'fetch')
      .mockResolvedValueOnce(s1.response)
      .mockResolvedValueOnce(s2.response)
    const unsub = liveFeed.subscribe(['sessions'], null, () => {})
    try {
      await vi.advanceTimersByTimeAsync(0)
      expect(fetchSpy).toHaveBeenCalledTimes(1)

      // Same subject renewal keeps the active stream open.
      setAuthToken(makeJwt('user-a'))
      await vi.advanceTimersByTimeAsync(0)
      expect(fetchSpy).toHaveBeenCalledTimes(1)

      // Different subject reopens the stream under the new user.
      setAuthToken(jwtB)
      await vi.advanceTimersByTimeAsync(0)
      expect(fetchSpy).toHaveBeenCalledTimes(2)
    } finally {
      unsub()
      s1.close()
      s2.close()
    }
  })
})
