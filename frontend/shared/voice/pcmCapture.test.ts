// @vitest-environment happy-dom
import { afterEach, expect, it, vi } from 'vitest'
import { PCM_CHUNK_SAMPLES, PCM_SAMPLE_RATE, startPcmCapture } from './pcmCapture'

function makeFakeAudioEnv() {
  let portHandler: ((ev: MessageEvent<Float32Array>) => void) | null = null
  const workletNode = {
    port: {
      get onmessage() { return portHandler },
      set onmessage(fn: ((ev: MessageEvent<Float32Array>) => void) | null) { portHandler = fn },
    },
    connect: vi.fn(),
    disconnect: vi.fn(),
  }
  const sourceNode = { connect: vi.fn(), disconnect: vi.fn() }
  const gainNode = { gain: { value: 1 }, connect: vi.fn(), disconnect: vi.fn() }

  class FakeAudioWorkletNode {
    constructor() { return workletNode }
  }
  vi.stubGlobal('AudioWorkletNode', FakeAudioWorkletNode)
  vi.stubGlobal('URL', {
    createObjectURL: vi.fn(() => 'blob:fake-worklet'),
    revokeObjectURL: vi.fn(),
  })

  const ctx = {
    sampleRate: PCM_SAMPLE_RATE,
    state: 'running',
    destination: {},
    audioWorklet: { addModule: vi.fn(async () => {}) },
    resume: vi.fn(async () => {}),
    createMediaStreamSource: vi.fn(() => sourceNode),
    createGain: vi.fn(() => gainNode),
  } as unknown as AudioContext

  const emitQuantum = (samples: Float32Array) => {
    portHandler?.({ data: samples } as MessageEvent<Float32Array>)
  }

  return { ctx, emitQuantum, sourceNode, workletNode, gainNode }
}

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

it('flushes trailing buffered samples (< 160 ms) on stop() and never double-flushes', async () => {
  const { ctx, emitQuantum } = makeFakeAudioEnv()
  const chunks: ArrayBuffer[] = []

  const capture = await startPcmCapture(ctx, {} as MediaStream, (pcm) => {
    chunks.push(pcm)
  })

  // Emit 640 samples (40 ms at 16 kHz) — less than one full 2560-sample chunk.
  const partial = new Float32Array(640).fill(0.5)
  emitQuantum(partial)
  expect(chunks).toHaveLength(0)

  // Default stop() flushes the partial tail so those 40 ms aren't dropped.
  capture.stop()
  expect(chunks).toHaveLength(1)
  expect(chunks[0].byteLength).toBe(640 * 2)

  // Calling stop() again is a no-op.
  capture.stop()
  expect(chunks).toHaveLength(1)
})

it('discards buffered samples when stop(false) is called on cancel', async () => {
  const { ctx, emitQuantum } = makeFakeAudioEnv()
  const chunks: ArrayBuffer[] = []

  const capture = await startPcmCapture(ctx, {} as MediaStream, (pcm) => {
    chunks.push(pcm)
  })

  emitQuantum(new Float32Array(PCM_CHUNK_SAMPLES + 500).fill(0.25))
  expect(chunks).toHaveLength(1)
  expect(chunks[0].byteLength).toBe(PCM_CHUNK_SAMPLES * 2)

  capture.stop(false)
  expect(chunks).toHaveLength(1)
})

it('holds capture.ready during all-zero warmup quantums and resolves on the first non-zero sample without dropping audio', async () => {
  vi.useFakeTimers()
  const { ctx, emitQuantum } = makeFakeAudioEnv()
  const chunks: ArrayBuffer[] = []

  const capture = await startPcmCapture(ctx, {} as MediaStream, (pcm) => {
    chunks.push(pcm)
  }, { readyTimeoutMs: 700 })

  let isReady = false
  void capture.ready.then(() => { isReady = true })

  // Leading all-zero CoreAudio warmup frames must not mark capture ready yet.
  emitQuantum(new Float32Array(256).fill(0))
  await Promise.resolve()
  expect(isReady).toBe(false)

  // First live (non-zero) audio quantum immediately resolves ready and stays buffered.
  emitQuantum(new Float32Array(256).fill(0.02))
  await Promise.resolve()
  expect(isReady).toBe(true)

  capture.stop(true)
  expect(chunks).toHaveLength(1)
  expect(chunks[0].byteLength).toBe(512 * 2)
})

it('resolves capture.ready after readyTimeoutMs if the mic only emits zeros (muted device)', async () => {
  vi.useFakeTimers()
  const { ctx, emitQuantum } = makeFakeAudioEnv()

  const capture = await startPcmCapture(ctx, {} as MediaStream, () => {}, { readyTimeoutMs: 500 })
  let isReady = false
  void capture.ready.then(() => { isReady = true })

  emitQuantum(new Float32Array(128).fill(0))
  await vi.advanceTimersByTimeAsync(499)
  expect(isReady).toBe(false)

  await vi.advanceTimersByTimeAsync(1)
  expect(isReady).toBe(true)
  capture.stop(false)
})
