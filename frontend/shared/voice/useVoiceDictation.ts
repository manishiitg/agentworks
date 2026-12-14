import { useCallback, useEffect, useRef, useState } from 'react'
import { ensurePcmWorklet, startPcmCapture, type PcmCapture } from './pcmCapture'

export type VoiceDictationState = 'idle' | 'starting' | 'listening' | 'finishing' | 'error'

export type VoiceStopOptions = {
  /** Extra milliseconds to keep capturing audio after stop() is called before
   *  flushing and sending {"action":"finish"}. Used on hold-to-talk releases so
   *  the last syllable isn't clipped when a key or finger lifts slightly early. */
  tailMs?: number
}

/** One Voice Vocabulary change (#7978) the server made to a transcript.
 *  Offsets are UTF-16 indexes (JavaScript string positions). */
export type VoiceMark = {
  from: string
  to: string
  start: number
  end: number
  kind: 'listed' | 'sounds_like'
}

type VoiceStreamMessage = {
  type: 'partial' | 'final' | 'error'
  text?: string
  end_of_utterance?: boolean
  error?: string
  replacements?: VoiceMark[]
}

function shiftMarks(marks: VoiceMark[] | undefined, by: number): VoiceMark[] {
  return (marks || []).map((m) => ({ ...m, start: m.start + by, end: m.end + by }))
}

export type VoiceDictationOptions = {
  /** Full ws(s):// URL of a voicestt stream endpoint, auth and any profile
   *  query already applied. Called at start, so a rotated token is picked up. */
  streamUrl: () => string
  /** Every transcript update: partials as the engine revises them, and
   *  finals when its endpoint rule fires (a pause) or on stop. */
  onText?: (text: string, final: boolean) => void
  /** Fired once, synchronously, when a NEW session starts (before mic
   *  permission is requested) — the caller's cue to reset whatever baseline
   *  it diffs partials against. */
  onStart?: () => void
  /** Called on every animation frame with live 0..1 mic amplitude so UI meters
   *  can update DOM styles directly without triggering 60 Hz React re-renders (#7574). */
  onLevel?: (level: number) => void
  /** Opt in to reactive `level` React state updates; off by default to avoid
   *  60 Hz component/composer re-renders when callers use `onLevel` or ignore level. */
  reactiveLevel?: boolean
  /** How long stop() waits for the server's committed transcript. */
  finishTimeoutMs?: number
}

/**
 * Push-to-talk mic dictation against the shared AgentWorks speech engine
 * (agent_go/pkg/voicestt, served as /api/voice/stream by the agent server for
 * AgentWorks and every product on it). One hook for every composer.
 *
 * Audio: AudioWorklet PCM16 at 16kHz, sent as binary WebSocket frames.
 * Text: `liveText` is the in-flight partial; `transcript` is everything the
 * engine has committed so far plus that partial, so a caller that only wants
 * the whole utterance reads it once `stop()` resolves.
 *
 * `level` is a live 0..1 mic amplitude, polled from an AnalyserNode on the
 * SAME stream the recognizer receives — not a decorative animation. A silent
 * or wrong input device shows a flat level with real chunks still arriving,
 * which is the one signal that tells "recording but hearing nothing" apart
 * from "not recording at all" (a live mic test showed 66s of connected,
 * chunk-receiving silence with no way to tell from the UI alone).
 *
 * `stop()` asks the server to flush, WAITS for the committed transcript, and
 * only then closes — closing first (as an earlier version did) raced the
 * flush and could drop the last phrase.
 */
export function useVoiceDictation(options: VoiceDictationOptions) {
  const { streamUrl, onText, onStart, onLevel, reactiveLevel = false, finishTimeoutMs = 4000 } = options
  const [state, setState] = useState<VoiceDictationState>('idle')
  const [error, setError] = useState<string | null>(null)
  const [level, setLevel] = useState(0)
  const levelRef = useRef(0)
  const onLevelRef = useRef(onLevel)
  onLevelRef.current = onLevel
  const reactiveLevelRef = useRef(reactiveLevel)
  reactiveLevelRef.current = reactiveLevel
  const [liveText, setLiveText] = useState('')
  const [transcript, setTranscript] = useState('')
  // Where the server changed words in `transcript` (committed + live partial).
  const [marks, setMarks] = useState<VoiceMark[]>([])
  const committedMarksRef = useRef<VoiceMark[]>([])
  const wsRef = useRef<WebSocket | null>(null)
  const audioCtxRef = useRef<AudioContext | null>(null)
  const analyserSourceRef = useRef<MediaStreamAudioSourceNode | null>(null)
  const mediaStreamRef = useRef<MediaStream | null>(null)
  const captureRef = useRef<PcmCapture | null>(null)
  const analyserFrameRef = useRef<number | null>(null)
  const committedRef = useRef('')
  const finishWaiterRef = useRef<((text: string) => void) | null>(null)
  const tailTimerRef = useRef<number | null>(null)
  const abortTailRef = useRef<((text: string) => void) | null>(null)
  const stopPromiseRef = useRef<Promise<string> | null>(null)
  const stateRef = useRef<VoiceDictationState>('idle')
  const sessionSeqRef = useRef(0)
  const mounted = useRef(true)
  const setStateBoth = useCallback((next: VoiceDictationState) => { stateRef.current = next; setState(next) }, [])

  const clearTailTimer = useCallback(() => {
    if (tailTimerRef.current !== null) {
      window.clearTimeout(tailTimerRef.current)
      tailTimerRef.current = null
    }
  }, [])

  const closeAudioContext = useCallback(() => {
    const ctx = audioCtxRef.current
    audioCtxRef.current = null
    if (ctx && ctx.state !== 'closed' && typeof ctx.close === 'function') {
      void ctx.close()
    }
  }, [])

  const stopCapture = useCallback((flush = false, destroyContext = false) => {
    if (analyserFrameRef.current !== null) {
      cancelAnimationFrame(analyserFrameRef.current)
      analyserFrameRef.current = null
    }
    levelRef.current = 0
    onLevelRef.current?.(0)
    if (reactiveLevelRef.current) setLevel(0)
    try { analyserSourceRef.current?.disconnect() } catch { /* already disconnected */ }
    analyserSourceRef.current = null
    captureRef.current?.stop(flush)
    captureRef.current = null
    mediaStreamRef.current?.getTracks().forEach((track) => track.stop())
    mediaStreamRef.current = null
    if (destroyContext) {
      closeAudioContext()
    } else if (audioCtxRef.current && audioCtxRef.current.state === 'running' && typeof audioCtxRef.current.suspend === 'function') {
      // Keep the AudioContext warm (with its AudioWorklet already registered)
      // so the next press skips cold context + addModule startup. The mic is
      // already released via MediaStreamTrack.stop() above.
      void audioCtxRef.current.suspend()
    }
  }, [closeAudioContext])

  const closeSocket = useCallback(() => {
    if (wsRef.current && wsRef.current.readyState <= WebSocket.OPEN) {
      wsRef.current.close()
    }
    wsRef.current = null
  }, [])

  // Leaving a composer must release its microphone and close the cached
  // AudioContext, including when the browser's permission prompt is still open.
  // Also drop an idle cached AudioContext if audio hardware changes (e.g.
  // AirPods connected/disconnected) so the next press picks up the new rate.
  useEffect(() => {
    mounted.current = true
    const mediaDevices = typeof navigator !== 'undefined' ? navigator.mediaDevices : undefined
    const onDeviceChange = () => {
      if (stateRef.current === 'idle' || stateRef.current === 'error') {
        closeAudioContext()
      }
    }
    mediaDevices?.addEventListener?.('devicechange', onDeviceChange)
    return () => {
      mounted.current = false
      mediaDevices?.removeEventListener?.('devicechange', onDeviceChange)
      clearTailTimer()
      stopCapture(false, true)
      closeSocket()
      abortTailRef.current?.('')
      abortTailRef.current = null
      finishWaiterRef.current?.('')
      finishWaiterRef.current = null
      stopPromiseRef.current = null
    }
  }, [stopCapture, closeSocket, clearTailTimer, closeAudioContext])

  const start = useCallback(async () => {
    if (stateRef.current === 'starting' || stateRef.current === 'listening' || stateRef.current === 'finishing') return
    const seq = ++sessionSeqRef.current
    onStart?.()
    setStateBoth('starting')
    setError(null)
    setLiveText('')
    setTranscript('')
    setMarks([])
    committedRef.current = ''
    committedMarksRef.current = []
    try {
      // Everything that can start now, starts now, in parallel: reuse the warm
      // AudioContext when still open (else create synchronously inside the
      // user activation so it is not born suspended), ensure the worklet module
      // is loaded, open the socket, and request the microphone.
      // The device's own rate: a 16 kHz context made the browser drop audio (a third of the
      // samples arrived), so capture converts to 16 kHz itself (pcmCapture).
      let audioCtx = audioCtxRef.current
      if (!audioCtx || audioCtx.state === 'closed') {
        audioCtx = new AudioContext()
        audioCtxRef.current = audioCtx
      }
      const workletReady = ensurePcmWorklet(audioCtx)
      workletReady.catch(() => {})

      const ws = new WebSocket(streamUrl())
      ws.binaryType = 'arraybuffer'
      wsRef.current = ws
      const socketOpen = new Promise<void>((resolve, reject) => {
        ws.onopen = () => resolve()
        ws.onerror = () => reject(new Error('voice service is not reachable'))
      })
      // If the mic prompt fails first, the socket's later rejection has no
      // awaiter; mark it observed so it cannot surface as an unhandled one.
      socketOpen.catch(() => {})

      ws.onmessage = (event) => {
        if (wsRef.current !== ws) return
        let msg: VoiceStreamMessage
        try {
          msg = JSON.parse(event.data as string)
        } catch {
          return
        }
        if (msg.type === 'error') {
          setError(msg.error || 'transcription error')
          return
        }
        const text = msg.text ?? ''
        // joinPhrases puts one space between phrases.
        const offset = committedRef.current && text ? committedRef.current.length + 1 : 0
        if (msg.type === 'final') {
          committedRef.current = joinPhrases(committedRef.current, text)
          committedMarksRef.current = [...committedMarksRef.current, ...shiftMarks(msg.replacements, offset)]
          setLiveText('')
          setTranscript(committedRef.current)
          setMarks(committedMarksRef.current)
          if (text) onText?.(text, true)
          if (finishWaiterRef.current) {
            const resolve = finishWaiterRef.current
            finishWaiterRef.current = null
            resolve(committedRef.current)
          }
          return
        }
        if (!text) return
        setLiveText(text)
        setTranscript(joinPhrases(committedRef.current, text))
        setMarks([...committedMarksRef.current, ...shiftMarks(msg.replacements, offset)])
        onText?.(text, false)
      }
      ws.onclose = () => {
        if (wsRef.current === ws) {
          wsRef.current = null
          clearTailTimer()
          if (abortTailRef.current) {
            const resolve = abortTailRef.current
            abortTailRef.current = null
            stopCapture(false)
            resolve(committedRef.current)
          }
          if (finishWaiterRef.current) {
            const resolve = finishWaiterRef.current
            finishWaiterRef.current = null
            resolve(committedRef.current)
          }
          setStateBoth('idle')
        }
      }

      const stream = await navigator.mediaDevices.getUserMedia({ audio: true })
      if (!mounted.current || sessionSeqRef.current !== seq) { stream.getTracks().forEach(track => track.stop()); return }
      mediaStreamRef.current = stream
      await workletReady
      if (!mounted.current || sessionSeqRef.current !== seq) { stopCapture(); closeSocket(); return }

      // Start capturing right away so any audio arriving while the socket
      // finishes connecting or CoreAudio finishes spinning up is buffered and
      // sent instead of dropped.
      const preOpenChunks: ArrayBuffer[] = []
      const flushPreOpen = () => {
        if (ws.readyState !== WebSocket.OPEN || preOpenChunks.length === 0) return
        for (const buffered of preOpenChunks) ws.send(buffered)
        preOpenChunks.length = 0
      }
      const capture = await startPcmCapture(audioCtx, stream, (pcm16) => {
        if (ws.readyState === WebSocket.OPEN) {
          flushPreOpen()
          ws.send(pcm16)
        } else if (ws.readyState === WebSocket.CONNECTING && preOpenChunks.length < 25) {
          preOpenChunks.push(pcm16)
        }
      })
      if (!mounted.current || sessionSeqRef.current !== seq) { capture.stop(false); stopCapture(false); closeSocket(); return }
      captureRef.current = capture

      // Wait until BOTH the WebSocket is open AND the AudioWorklet is actually
      // delivering live audio frames before flipping the banner to "Listening…".
      // Without this, CoreAudio/mic warmup (350–600 ms) happens after the UI
      // tells the user to speak, clipping their opening words.
      await Promise.all([socketOpen, capture.ready ?? Promise.resolve()])
      if (!mounted.current || sessionSeqRef.current !== seq) { stopCapture(false); closeSocket(); return }
      flushPreOpen()

      // Peak deviation from silence, normalized — cheap and responsive for a
      // simple "is sound arriving" indicator.
      const analyser = audioCtx.createAnalyser()
      analyser.fftSize = 512
      const analyserSource = audioCtx.createMediaStreamSource(stream)
      analyserSource.connect(analyser)
      analyserSourceRef.current = analyserSource
      const timeDomain = new Uint8Array(analyser.frequencyBinCount)
      const tickLevel = () => {
        analyser.getByteTimeDomainData(timeDomain)
        let peak = 0
        for (const v of timeDomain) peak = Math.max(peak, Math.abs(v - 128))
        const nextLevel = Math.min(1, peak / 96)
        levelRef.current = nextLevel
        onLevelRef.current?.(nextLevel)
        if (reactiveLevelRef.current) setLevel(nextLevel)
        analyserFrameRef.current = requestAnimationFrame(tickLevel)
      }
      tickLevel()

      setStateBoth('listening')
    } catch (err) {
      if (sessionSeqRef.current !== seq) return
      stopCapture(false)
      closeSocket()
      if (!mounted.current) return
      setError(err instanceof Error ? err.message : 'microphone access failed')
      setStateBoth('error')
    }
  }, [streamUrl, onText, onStart, stopCapture, closeSocket, clearTailTimer, setStateBoth])

  /** Stops the mic (after an optional capture tail), flushes any buffered PCM
   *  and the server, and resolves with the whole committed transcript. */
  const stop = useCallback((stopOptions?: VoiceStopOptions): Promise<string> => {
    if (stopPromiseRef.current) return stopPromiseRef.current
    const ws = wsRef.current
    if (!ws || ws.readyState !== WebSocket.OPEN) {
      stopCapture(false)
      closeSocket()
      setStateBoth('idle')
      return Promise.resolve(committedRef.current)
    }
    const seq = sessionSeqRef.current
    const tailMs = Math.max(0, stopOptions?.tailMs ?? 0)
    setStateBoth('finishing')

    const promise = new Promise<string>((resolve) => {
      const flushAndFinish = () => {
        abortTailRef.current = null
        clearTailTimer()
        if (!mounted.current || sessionSeqRef.current !== seq) {
          stopCapture(false)
          resolve('')
          return
        }
        // Flush any remaining partial PCM chunk into the open WebSocket before
        // sending the finish marker so the last ~0–160 ms isn't discarded.
        stopCapture(true)
        if (wsRef.current !== ws || ws.readyState !== WebSocket.OPEN) {
          resolve(committedRef.current)
          return
        }
        const timer = window.setTimeout(() => {
          if (finishWaiterRef.current) {
            finishWaiterRef.current = null
            resolve(committedRef.current)
          }
        }, finishTimeoutMs)
        finishWaiterRef.current = (text) => {
          window.clearTimeout(timer)
          resolve(text)
        }
        ws.send(JSON.stringify({ action: 'finish' }))
      }

      if (tailMs > 0) {
        abortTailRef.current = resolve
        tailTimerRef.current = window.setTimeout(flushAndFinish, tailMs)
      } else {
        flushAndFinish()
      }
    }).finally(() => {
      clearTailTimer()
      abortTailRef.current = null
      if (stopPromiseRef.current === promise) stopPromiseRef.current = null
      if (sessionSeqRef.current === seq) {
        closeSocket()
        setLiveText('')
        setStateBoth('idle')
      }
    })

    stopPromiseRef.current = promise
    return promise
  }, [stopCapture, closeSocket, clearTailTimer, finishTimeoutMs, setStateBoth])

  /** Aborts the active recording without flushing or delivering any text. */
  const cancel = useCallback(() => {
    sessionSeqRef.current += 1
    clearTailTimer()
    const tailAbort = abortTailRef.current
    abortTailRef.current = null
    const waiter = finishWaiterRef.current
    finishWaiterRef.current = null
    stopPromiseRef.current = null
    stopCapture(false)
    closeSocket()
    committedRef.current = ''
    setLiveText('')
    setTranscript('')
    setError(null)
    setStateBoth('idle')
    tailAbort?.('')
    waiter?.('')
  }, [stopCapture, closeSocket, clearTailTimer, setStateBoth])

  /** Keep (#7978): puts the heard words back for one underlined change and
   *  tells the server to leave that phrase alone for the rest of this
   *  recording. `never` is only reported here; the caller saves it. */
  const keepMark = useCallback((mark: VoiceMark, never = false) => {
    const committed = committedRef.current
    const same = (m: VoiceMark) => m.start === mark.start && m.end === mark.end
    if (mark.end <= committed.length && committed.slice(mark.start, mark.end) === mark.to) {
      const next = committed.slice(0, mark.start) + mark.from + committed.slice(mark.end)
      const delta = mark.from.length - mark.to.length
      committedRef.current = next
      committedMarksRef.current = committedMarksRef.current
        .filter(m => !same(m))
        .map(m => (m.start >= mark.end ? { ...m, start: m.start + delta, end: m.end + delta } : m))
      setTranscript(prev => (prev.startsWith(committed) ? next + prev.slice(committed.length) : next))
      setMarks(committedMarksRef.current)
    } else {
      // In the live phrase: the server's next update already leaves it alone.
      setMarks(prev => prev.filter(m => !same(m)))
    }
    const ws = wsRef.current
    if (ws && ws.readyState === WebSocket.OPEN) {
      ws.send(JSON.stringify({ action: 'vocab_keep', text: mark.from, kind: mark.kind, never }))
    }
  }, [])

  const clearError = useCallback(() => {
    setError(null)
    if (stateRef.current === 'error') setStateBoth('idle')
  }, [setStateBoth])

  return { state, error, level, liveText, transcript, marks, keepMark, start, stop, cancel, clearError }
}

function joinPhrases(base: string, text: string): string {
  if (!base) return text
  if (!text) return base
  return `${base} ${text}`
}
