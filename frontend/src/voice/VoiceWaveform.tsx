import { forwardRef, useImperativeHandle, useRef } from 'react'

/** Imperative handle: MicButton pushes the live 0..1 mic level every frame. */
export interface VoiceWaveformHandle {
  push: (level: number) => void
}

const BARS = 20
// One new bar per SAMPLE_MS, holding the loudest level seen since the last
// one, so the line scrolls at a steady pace whatever the frame rate.
const SAMPLE_MS = 70
const MIN_SCALE = 0.12

/**
 * VoiceWaveform is the moving line in the Listening banner (#8353): bars rise
 * when the mic hears a voice and lie flat in silence, so a person can see
 * dictation is actually hearing them. It updates the bars' styles directly
 * from the level callback, so the composer never re-renders per frame.
 */
export const VoiceWaveform = forwardRef<VoiceWaveformHandle, { active: boolean }>(
  function VoiceWaveform({ active }, ref) {
    const barsRef = useRef<Array<HTMLSpanElement | null>>([])
    const valuesRef = useRef<number[]>(new Array(BARS).fill(0))
    const peakRef = useRef(0)
    const lastSampleRef = useRef(0)

    useImperativeHandle(ref, () => ({
      push(level: number) {
        peakRef.current = Math.max(peakRef.current, level)
        const now = performance.now()
        if (now - lastSampleRef.current < SAMPLE_MS) return
        lastSampleRef.current = now
        const values = valuesRef.current
        values.shift()
        values.push(peakRef.current)
        peakRef.current = 0
        values.forEach((value, i) => {
          const bar = barsRef.current[i]
          if (bar) bar.style.transform = `scaleY(${Math.max(MIN_SCALE, Math.min(1, value * 1.8))})`
        })
      },
    }), [])

    return (
      <span className="flex h-4 shrink-0 items-center gap-[2px]" aria-hidden="true" data-testid="voice-waveform">
        {valuesRef.current.map((value, i) => (
          <span
            key={i}
            ref={(el) => { barsRef.current[i] = el }}
            className={`block h-full w-[2px] rounded-full transition-[transform,background-color] duration-100 ${
              active ? 'bg-red-500' : 'bg-muted-foreground/40'
            }`}
            style={{ transform: `scaleY(${Math.max(MIN_SCALE, Math.min(1, value * 1.8))})` }}
          />
        ))}
      </span>
    )
  },
)
