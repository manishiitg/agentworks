// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { useVoiceDictation } from './useVoiceDictation'

const pcmFixture = vi.hoisted(() => ({
  onChunk: null as ((pcm16: ArrayBuffer) => void) | null,
  captureStop: vi.fn(),
  deferReady: false,
  resolveReady: null as (() => void) | null,
}))

vi.mock('./pcmCapture', () => ({
  ensurePcmWorklet: vi.fn(async () => {}),
  startPcmCapture: vi.fn(async (_ctx: unknown, _stream: unknown, onChunk: (pcm16: ArrayBuffer) => void) => {
    pcmFixture.onChunk = onChunk
    let ready = Promise.resolve()
    if (pcmFixture.deferReady) {
      ready = new Promise<void>((resolve) => {
        pcmFixture.resolveReady = resolve
      })
    }
    return {
      ready,
      stop: (flush = true) => {
        pcmFixture.resolveReady?.()
        pcmFixture.resolveReady = null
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
  static manualOpen = false

  readyState = FakeWebSocket.CONNECTING
  binaryType = 'blob'
  sent: Array<string | ArrayBuffer> = []
  onopen: (() => void) | null = null
  onerror: (() => void) | null = null
  onmessage: ((ev: { data: string }) => void) | null = null
  onclose: (() => void) | null = null

  constructor(public url: string) {
    FakeWebSocket.instances.push(this)
    if (!FakeWebSocket.manualOpen) {
      queueMicrotask(() => this.open())
    }
  }

  open() {
    if (this.readyState !== FakeWebSocket.CONNECTING) return
    this.readyState = FakeWebSocket.OPEN
    this.onopen?.()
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
  static instances: FakeAudioContext[] = []
  state = 'running'
  constructor() {
    FakeAudioContext.instances.push(this)
  }
  createAnalyser() {
    return {
      fftSize: 512,
      frequencyBinCount: 256,
      getByteTimeDomainData: (arr: Uint8Array) => arr.fill(128),
    }
  }
  createMediaStreamSource() {
    return { connect: vi.fn(), disconnect: vi.fn() }
  }
  suspend = vi.fn(async () => { this.state = 'suspended' })
  resume = vi.fn(async () => { this.state = 'running' })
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
  FakeWebSocket.manualOpen = false
  FakeAudioContext.instances = []
  pcmFixture.onChunk = null
  pcmFixture.deferReady = false
  pcmFixture.resolveReady = null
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

it('stays in starting until capture.ready resolves and flushes pre-open chunks once WebSocket opens', async () => {
  FakeWebSocket.manualOpen = true
  pcmFixture.deferReady = true

  let startPromise!: Promise<void>
  await act(async () => {
    startPromise = latest.start()
    await Promise.resolve()
    await Promise.resolve()
  })

  // Capture has started, but neither WS nor mic ready has settled -> still "starting".
  expect(latest.state).toBe('starting')
  expect(pcmFixture.onChunk).not.toBeNull()

  // Audio arriving while WS is still CONNECTING is buffered instead of dropped.
  const earlyChunk = new Uint8Array([7, 8, 9, 10]).buffer
  pcmFixture.onChunk?.(earlyChunk)
  const ws = FakeWebSocket.instances[0]
  expect(ws.sent).toHaveLength(0)

  // Opening the socket alone isn't enough while capture.ready is still pending.
  await act(async () => {
    ws.open()
    await Promise.resolve()
  })
  expect(latest.state).toBe('starting')

  // Once live audio arrives (capture.ready resolves), early chunks flush and state enters listening.
  await act(async () => {
    pcmFixture.resolveReady?.()
    await startPromise
  })
  expect(latest.state).toBe('listening')
  expect(ws.sent).toEqual([earlyChunk])
})

it('reuses a warm suspended AudioContext across sessions and closes it on unmount', async () => {
  await act(async () => { await latest.start() })
  expect(FakeAudioContext.instances).toHaveLength(1)
  const ctx = FakeAudioContext.instances[0]

  await act(async () => { latest.cancel() })
  expect(ctx.suspend).toHaveBeenCalledTimes(1)
  expect(ctx.close).not.toHaveBeenCalled()

  // Second press reuses the same AudioContext instead of paying cold AudioContext + worklet setup.
  await act(async () => { await latest.start() })
  expect(FakeAudioContext.instances).toHaveLength(1)

  await act(async () => { root.unmount() })
  expect(ctx.close).toHaveBeenCalledTimes(1)
})

// Voice Vocabulary (#7978): the server's replacement spans are per message;
// the hook re-bases them onto the joined transcript the banner draws.
it('re-bases vocabulary marks from each phrase onto the joined transcript', async () => {
  await act(async () => { await latest.start() })
  const ws = FakeWebSocket.instances[0]
  await act(async () => {
    ws.receive({ type: 'final', text: 'ask Ishaan', replacements: [{ from: 'ishan', to: 'Ishaan', start: 4, end: 10, kind: 'listed' }] })
    ws.receive({ type: 'partial', text: 'about Fluxboard', replacements: [{ from: 'flux bored', to: 'Fluxboard', start: 6, end: 15, kind: 'sounds_like' }] })
  })
  expect(latest.transcript).toBe('ask Ishaan about Fluxboard')
  expect(latest.marks.map((m) => latest.transcript.slice(m.start, m.end))).toEqual(['Ishaan', 'Fluxboard'])
  expect(latest.marks.map((m) => m.kind)).toEqual(['listed', 'sounds_like'])
})

it('Keep on an underlined word puts back what was heard and tells the server', async () => {
  await act(async () => { await latest.start() })
  const ws = FakeWebSocket.instances[0]
  await act(async () => {
    ws.receive({ type: 'final', text: 'ask Sorabh', replacements: [{ from: 'sorab', to: 'Sorabh', start: 4, end: 10, kind: 'listed' }] })
    ws.receive({ type: 'final', text: 'about Fluxboard', replacements: [{ from: 'flux bored', to: 'Fluxboard', start: 6, end: 15, kind: 'sounds_like' }] })
  })
  const sentBefore = ws.sent.length
  await act(async () => { latest.keepMark(latest.marks[0]) })
  expect(latest.transcript).toBe('ask sorab about Fluxboard')
  // The later mark moved with the shorter word.
  expect(latest.marks.map((m) => latest.transcript.slice(m.start, m.end))).toEqual(['Fluxboard'])
  expect(ws.sent.slice(sentBefore)).toEqual([JSON.stringify({ action: 'vocab_keep', text: 'sorab', kind: 'listed', never: false })])
})
