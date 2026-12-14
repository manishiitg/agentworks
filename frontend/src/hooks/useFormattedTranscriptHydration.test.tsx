// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useChatStore } from '../stores/useChatStore'
import { hydrateTabEvents } from '../utils/sessionRestore'
import { isTransientHydrationError, useFormattedTranscriptHydration } from './useFormattedTranscriptHydration'

vi.mock('../utils/sessionRestore', () => ({
  hydrateTabEvents: vi.fn(),
}))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

const hydrateMock = vi.mocked(hydrateTabEvents)

function makeHttpError(status: number) {
  return Object.assign(new Error(`Request failed with status code ${status}`), {
    isAxiosError: true,
    response: { status },
  })
}

async function flushMicrotasks() {
  await act(async () => {
    await Promise.resolve()
    await Promise.resolve()
  })
}

describe('useFormattedTranscriptHydration (#7977)', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    hydrateMock.mockReset()
    useChatStore.setState({
      tabEvents: {},
      tabEventIndices: {},
      tabHistoryLoaded: {},
    })
  })

  afterEach(() => {
    vi.restoreAllMocks()
    vi.useRealTimers()
  })

  function mountHook(sessionId: string) {
    let latest: ReturnType<typeof useFormattedTranscriptHydration> = { error: undefined, retry: () => {} }
    function Probe() {
      latest = useFormattedTranscriptHydration(sessionId, true, 'Crew/test', true)
      return null
    }
    const host = document.createElement('div')
    const root = createRoot(host)
    return {
      async mount() {
        await act(async () => { root.render(<Probe />) })
      },
      async unmount() {
        await act(async () => { root.unmount() })
      },
      current: () => latest,
    }
  }

  it('classifies transient vs non-transient errors', () => {
    expect(isTransientHydrationError(makeHttpError(502))).toBe(true)
    expect(isTransientHydrationError(makeHttpError(504))).toBe(true)
    expect(isTransientHydrationError({ isAxiosError: true, code: 'ECONNABORTED' })).toBe(true)
    expect(isTransientHydrationError(new TypeError('Failed to fetch'))).toBe(true)
    expect(isTransientHydrationError(makeHttpError(403))).toBe(false)
    expect(isTransientHydrationError(makeHttpError(404))).toBe(false)
    expect(isTransientHydrationError(new Error('Chat account changed; operation cancelled'))).toBe(false)
  })

  it('auto-retries once on transient 502 and avoids showing an error when retry succeeds', async () => {
    const sid = 'paired-mac-test-1'
    hydrateMock
      .mockRejectedValueOnce(makeHttpError(502))
      .mockResolvedValueOnce({ status: 'running' })

    const harness = mountHook(sid)
    try {
      await harness.mount()
      await flushMicrotasks()
      expect(hydrateMock).toHaveBeenCalledTimes(1)
      expect(harness.current().error).toBeUndefined()

      await act(async () => {
        await vi.advanceTimersByTimeAsync(1500)
      })
      await flushMicrotasks()
      expect(hydrateMock).toHaveBeenCalledTimes(2)
      expect(harness.current().error).toBeUndefined()
    } finally {
      await harness.unmount()
    }
  })

  it('shows the banner after two 502s and clears it automatically when live events advance on a warm tab', async () => {
    const sid = 'paired-mac-test-2'
    useChatStore.setState({
      tabEvents: { [sid]: [{ id: 'ev-1', type: 'assistant_message', sequence: 100 }] },
      tabEventIndices: { [sid]: 100 },
      tabHistoryLoaded: { [sid]: true },
    })
    hydrateMock
      .mockRejectedValueOnce(makeHttpError(502))
      .mockRejectedValueOnce(makeHttpError(502))

    const harness = mountHook(sid)
    try {
      await harness.mount()
      await flushMicrotasks()
      await act(async () => {
        await vi.advanceTimersByTimeAsync(1500)
      })
      await flushMicrotasks()

      expect(hydrateMock).toHaveBeenCalledTimes(2)
      expect(harness.current().error).toBe('Could not load this conversation. Try again.')

      // Local optimistic user bubble must not falsely clear the failure banner.
      await act(async () => {
        useChatStore.setState({
          tabEvents: {
            [sid]: [
              { id: 'ev-1', type: 'assistant_message', sequence: 100 },
              { id: 'user-message-local-1', type: 'user_message' },
            ],
          },
        })
      })
      expect(harness.current().error).toBe('Could not load this conversation. Try again.')

      // Once live polling/SSE advances the cursor, clear the stale failure banner.
      await act(async () => {
        useChatStore.setState({
          tabEventIndices: { [sid]: 105 },
        })
      })
      expect(harness.current().error).toBeUndefined()
    } finally {
      await harness.unmount()
    }
  })

  it('does not auto-retry non-transient errors and recovers on manual retry or online event', async () => {
    const sid = 'session-non-transient'
    hydrateMock
      .mockRejectedValueOnce(makeHttpError(403))
      .mockResolvedValueOnce({ status: 'inactive' })

    const harness = mountHook(sid)
    try {
      await harness.mount()
      await flushMicrotasks()
      await act(async () => {
        await vi.advanceTimersByTimeAsync(3000)
      })
      expect(hydrateMock).toHaveBeenCalledTimes(1)
      expect(harness.current().error).toBe('Could not load this conversation. Try again.')

      await act(async () => {
        window.dispatchEvent(new Event('online'))
      })
      await flushMicrotasks()
      expect(hydrateMock).toHaveBeenCalledTimes(2)
      expect(harness.current().error).toBeUndefined()
    } finally {
      await harness.unmount()
    }
  })

  it('re-hydrates a failed cold empty tab when live events start arriving', async () => {
    const sid = 'session-cold-recovery'
    hydrateMock
      .mockRejectedValueOnce(makeHttpError(502))
      .mockRejectedValueOnce(makeHttpError(502))
      .mockResolvedValueOnce({ status: 'running' })

    const harness = mountHook(sid)
    try {
      await harness.mount()
      await flushMicrotasks()
      await act(async () => {
        await vi.advanceTimersByTimeAsync(1500)
      })
      await flushMicrotasks()
      expect(harness.current().error).toBe('Could not load this conversation. Try again.')

      await act(async () => {
        useChatStore.setState({
          tabEvents: { [sid]: [{ id: 'ev-live-1', type: 'assistant_message', sequence: 10 }] },
          tabEventIndices: { [sid]: 10 },
        })
      })
      await flushMicrotasks()
      expect(hydrateMock).toHaveBeenCalledTimes(3)
      expect(harness.current().error).toBeUndefined()
    } finally {
      await harness.unmount()
    }
  })

  it('ignores chat account identity changes without showing an error', async () => {
    const sid = 'session-identity-change'
    hydrateMock.mockRejectedValueOnce(new Error('Chat account changed; operation cancelled'))

    const harness = mountHook(sid)
    try {
      await harness.mount()
      await flushMicrotasks()
      expect(hydrateMock).toHaveBeenCalledTimes(1)
      expect(harness.current().error).toBeUndefined()
    } finally {
      await harness.unmount()
    }
  })
})
