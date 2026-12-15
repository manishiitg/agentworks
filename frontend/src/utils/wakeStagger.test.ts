// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cancelWakeRefresh, resetWakeStaggerForTests, scheduleWakeRefresh, WAKE_COALESCE_WINDOW_MS } from './wakeStagger'

describe('wakeStagger (#8306)', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    resetWakeStaggerForTests()
    Object.defineProperty(document, 'hidden', { configurable: true, get: () => false })
  })

  afterEach(() => {
    resetWakeStaggerForTests()
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('staggers background wake refreshes into delay buckets, coalesces duplicates, and logs [WAKE_PERF]', () => {
    const order: string[] = []
    const infoSpy = vi.spyOn(console, 'info').mockImplementation(() => {})

    scheduleWakeRefresh('crew-panel', () => order.push('crew-panel'), 140)
    // Duplicate focus event right after visibilitychange for the same key is coalesced.
    scheduleWakeRefresh('crew-panel', () => order.push('crew-panel-dup'), 140)
    scheduleWakeRefresh('connected-work', () => order.push('connected-work'), 200)
    scheduleWakeRefresh('shared-token-usage', () => order.push('shared-token-usage'), 320)

    // Frame 0 stays completely clear for active chat transcript catch-up.
    expect(order).toEqual([])

    vi.advanceTimersByTime(139)
    expect(order).toEqual([])

    vi.advanceTimersByTime(1)
    expect(order).toEqual(['crew-panel'])

    vi.advanceTimersByTime(60)
    expect(order).toEqual(['crew-panel', 'connected-work'])

    vi.advanceTimersByTime(120)
    expect(order).toEqual(['crew-panel', 'connected-work', 'shared-token-usage'])

    // Burst summary flushes after max_delay_ms + 50 ms.
    vi.advanceTimersByTime(60)
    const perfLogs = infoSpy.mock.calls
      .map(args => String(args[0] ?? ''))
      .filter(line => line.startsWith('[WAKE_PERF]'))
    expect(perfLogs).toEqual([
      '[WAKE_PERF] event=wake_burst staggered=3 coalesced=1 max_delay_ms=320',
    ])
  })

  it('skips firing if the document becomes hidden before the staggered slot or if cancelled', () => {
    let hidden = false
    Object.defineProperty(document, 'hidden', { configurable: true, get: () => hidden })
    const a = vi.fn()
    const b = vi.fn()

    scheduleWakeRefresh('a', a, 160)
    const cancelB = scheduleWakeRefresh('b', b, 240)
    cancelB()
    hidden = true

    vi.advanceTimersByTime(400)
    expect(a).not.toHaveBeenCalled()
    expect(b).not.toHaveBeenCalled()
  })

  it('coalesces a second trigger for the same key within WAKE_COALESCE_WINDOW_MS and allows it afterward', () => {
    const fn = vi.fn()
    scheduleWakeRefresh('chat-context', fn, 160)
    vi.advanceTimersByTime(160)
    expect(fn).toHaveBeenCalledTimes(1)

    // Within 500 ms window -> coalesced.
    vi.advanceTimersByTime(100)
    scheduleWakeRefresh('chat-context', fn, 160)
    vi.advanceTimersByTime(200)
    expect(fn).toHaveBeenCalledTimes(1)

    // After the coalesce window expires -> schedules normally again.
    vi.advanceTimersByTime(WAKE_COALESCE_WINDOW_MS)
    scheduleWakeRefresh('chat-context', fn, 160)
    vi.advanceTimersByTime(160)
    expect(fn).toHaveBeenCalledTimes(2)
  })

  it('supports explicit cancelWakeRefresh by key', () => {
    const fn = vi.fn()
    scheduleWakeRefresh('slack-waits', fn, 240)
    cancelWakeRefresh('slack-waits')
    vi.advanceTimersByTime(300)
    expect(fn).not.toHaveBeenCalled()
  })
})
