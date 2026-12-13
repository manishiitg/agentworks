// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { useVoiceDictation } from './useVoiceDictation'

const pcmFixture = vi.hoisted(() => ({
  onChunk: null as ((pcm16: ArrayBuffer) => void) | null,
  captureStop: vi.fn(),
}))

vi.mock('./pcmCapture', () => ({
  ensurePcmWorklet: vi.fn(async () => {}),
  startPcmCapture: vi.fn(async (_ctx: unknown, _stream: unknown, onChunk: (pcm16: ArrayBuffer) => void) => {
    pcmFixture.onChunk = onChunk
    return {
      stop: (flush = true) => {
        pcmFixture.captureStop(flush)
        if (flush) onChunk(new Uint8Array([1, 2, 3, 4]).buffer)
      },
    }
  }),
}))

class FakeWebSocket {
  static CONNECTING = 0
  static OPEN = 1
  static CLOSING = 2
  static CLOSED = 3
  static instances: FakeWebSocket[] = []

  readyState = FakeWebSocket.CONNECTING
  binaryType = 'blob'
  sent: Array<string | ArrayBuffer> = []
  onopen: (() => void) | null = null
  onerror: (() => void) | null = null
  onmessage: ((ev: { data: string }) => void) | null = null
  onclose: (() => void) | null = null

  constructor(public url: string) {
    FakeWebSocket.instances.push(this)
    queueMicrotask(() => {
      this.readyState = FakeWebSocket.OPEN
      this.onopen?.()
    })
  }

  send(data: string | ArrayBuffer) {
    this.sent.push(data)
  }

  close() {
    if (this.readyState === FakeWebSocket.CLOSED) return
    this.readyState = FakeWebSocket.CLOSED
    this.onclose?.()
  }

  receive(msg: object) {
    this.onmessage?.({ data: JSON.stringify(msg) })
  }
}

class FakeAudioContext {
  state = 'running'
  createAnalyser() {
    return {
      fftSize: 512,
      frequencyBinCount: 256,
      getByteTimeDomainData: (arr: Uint8Array) => arr.fill(128),
    }
  }
  createMediaStreamSource() {
    return { connect: vi.fn() }
  }
  close = vi.fn(async () => { this.state = 'closed' })
}

let host: HTMLDivElement
let root: ReturnType<typeof createRoot>
let latest: ReturnType<typeof useVoiceDictation>

function Harness() {
  latest = useVoiceDictation({ streamUrl: () => 'ws://localhost/api/voice/stream' })
  return null
}

beforeEach(async () => {
  FakeWebSocket.instances = []
  pcmFixture.onChunk = null
  pcmFixture.captureStop.mockReset()

  vi.stubGlobal('WebSocket', FakeWebSocket)
  vi.stubGlobal('AudioContext', FakeAudioContext)
  vi.stubGlobal('requestAnimationFrame', () => 1)
  vi.stubGlobal('cancelAnimationFrame', () => {})
  Object.defineProperty(navigator, 'mediaDevices', {
    configurable: true,
    value: {
      getUserMedia: vi.fn(async () => ({
        getTracks: () => [{ stop: vi.fn() }],
      })),
    },
  })

  host = document.createElement('div')
  document.body.appendChild(host)
  root = createRoot(host)
  await act(async () => { root.render(<Harness />) })
})

afterEach(() => {
  act(() => root?.unmount())
  host?.remove()
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

it('flushes buffered PCM before sending finish on immediate stop()', async () => {
  await act(async () => { await latest.start() })
  const ws = FakeWebSocket.instances[0]
  expect(latest.state).toBe('listening')

  let stopPromise!: Promise<string>
  await act(async () => {
    stopPromise = latest.stop()
  })

  expect(pcmFixture.captureStop).toHaveBeenCalledWith(true)
  expect(ws.sent).toHaveLength(2)
  expect(ws.sent[0]).toBeInstanceOf(ArrayBuffer)
  expect(ws.sent[1]).toBe(JSON.stringify({ action: 'finish' }))

  await act(async () => {
    ws.receive({ type: 'final', text: 'all done', end_of_utterance: true })
  })
  expect(await stopPromise).toBe('all done')
  expect(latest.state).toBe('idle')
})

it('keeps capturing for tailMs on hold-release stop({ tailMs: 250 }) before flushing and finishing', async () => {
  vi.useFakeTimers()
  await act(async () => { await latest.start() })
  const ws = FakeWebSocket.instances[0]

  let stopPromise!: Promise<string>
  await act(async () => {
    stopPromise = latest.stop({ tailMs: 250 })
  })

  // State switches immediately to finishing, while mic keeps capturing during the tail.
  expect(latest.state).toBe('finishing')
  expect(pcmFixture.captureStop).not.toHaveBeenCalled()
  expect(ws.sent).toHaveLength(0)

  // Audio arriving during the 250 ms tail still streams to the socket.
  pcmFixture.onChunk?.(new Uint8Array([9, 9]).buffer)
  expect(ws.sent).toHaveLength(1)

  await act(async () => { vi.advanceTimersByTime(249) })
  expect(pcmFixture.captureStop).not.toHaveBeenCalled()

  // At 250 ms, capture flushes the remaining partial buffer and sends finish.
  await act(async () => { vi.advanceTimersByTime(1) })
  expect(pcmFixture.captureStop).toHaveBeenCalledWith(true)
  expect(ws.sent).toHaveLength(3)
  expect(ws.sent[1]).toBeInstanceOf(ArrayBuffer)
  expect(ws.sent[2]).toBe(JSON.stringify({ action: 'finish' }))

  await act(async () => {
    ws.receive({ type: 'final', text: 'caught last word', end_of_utterance: true })
  })
  expect(await stopPromise).toBe('caught last word')
  expect(latest.state).toBe('idle')
})

it('aborts a pending release tail cleanly on cancel() without flushing or sending finish', async () => {
  vi.useFakeTimers()
  await act(async () => { await latest.start() })
  const ws = FakeWebSocket.instances[0]

  let stopPromise!: Promise<string>
  await act(async () => {
    stopPromise = latest.stop({ tailMs: 250 })
  })
  expect(latest.state).toBe('finishing')

  await act(async () => {
    vi.advanceTimersByTime(100)
    latest.cancel()
  })

  expect(pcmFixture.captureStop).toHaveBeenCalledWith(false)
  expect(ws.sent).toHaveLength(0)
  expect(await stopPromise).toBe('')
  expect(latest.state).toBe('idle')

  // Advancing past the original tail window does nothing.
  await act(async () => { vi.advanceTimersByTime(300) })
  expect(ws.sent).toHaveLength(0)
})

it('streams 60Hz mic level updates via onLevel without re-rendering React (#7574)', async () => {
  const rafQueue: Array<FrameRequestCallback> = []
  vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => {
    rafQueue.push(cb)
    return rafQueue.length
  })

  let renders = 0
  const levels: number[] = []
  let handle!: ReturnType<typeof useVoiceDictation>
  function LevelHarness() {
    renders += 1
    handle = useVoiceDictation({
      streamUrl: () => 'ws://localhost/api/voice/stream',
      onLevel: value => levels.push(value),
    })
    return null
  }

  await act(async () => { root.render(<LevelHarness />) })
  await act(async () => { await handle.start() })

  const rendersAfterStart = renders
  for (let i = 0; i < 60; i++) {
    rafQueue.shift()?.(i * 16)
  }

  expect(levels.length).toBeGreaterThanOrEqual(60)
  expect(renders).toBe(rendersAfterStart)
})
