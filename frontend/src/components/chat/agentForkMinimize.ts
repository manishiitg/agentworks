import { useCallback, useEffect, useRef, useState, type CSSProperties } from 'react'

export const AGENT_COPIES_MINIMIZED_EVENT = 'agentworks:fork-minimized'

const MINIMIZE_MS = 260

function findAgentCopiesAnchor(): HTMLElement | null {
  const candidates = [
    document.querySelector<HTMLElement>('[data-agent-copies-anchor="menu"]'),
    document.querySelector<HTMLElement>('[data-agent-copies-anchor="header"]'),
  ].filter((el): el is HTMLElement => Boolean(el))
  for (const el of candidates) {
    const rect = el.getBoundingClientRect()
    if (rect.width > 0 && rect.height > 0 && rect.bottom > 0 && rect.top < window.innerHeight) {
      return el
    }
  }
  for (const el of candidates) {
    const rect = el.getBoundingClientRect()
    if (rect.width > 0 && rect.height > 0) return el
  }
  return null
}

/** Shrinks a running fork dialog toward the visible Agent copies indicator and highlights where it landed (#6001). */
export function useForkDialogMinimize(onDone: () => void) {
  const dialogRef = useRef<HTMLElement | null>(null)
  const timerRef = useRef<number | null>(null)
  const onDoneRef = useRef(onDone)
  onDoneRef.current = onDone
  const [minimizing, setMinimizing] = useState(false)
  const [minimizeStyle, setMinimizeStyle] = useState<CSSProperties | undefined>(undefined)

  const reset = useCallback(() => {
    if (timerRef.current !== null) {
      window.clearTimeout(timerRef.current)
      timerRef.current = null
    }
    setMinimizing(false)
    setMinimizeStyle(undefined)
  }, [])

  useEffect(() => reset, [reset])

  const minimize = useCallback(() => {
    if (minimizing) return
    const reduced = typeof window !== 'undefined' && window.matchMedia?.('(prefers-reduced-motion: reduce)').matches
    const fromEl = dialogRef.current
    const anchor = reduced || !fromEl ? null : findAgentCopiesAnchor()
    if (!fromEl || !anchor) {
      reset()
      onDoneRef.current()
      window.dispatchEvent(new Event(AGENT_COPIES_MINIMIZED_EVENT))
      return
    }
    const from = fromEl.getBoundingClientRect()
    const to = anchor.getBoundingClientRect()
    const dx = (to.left + to.width / 2) - (from.left + from.width / 2)
    const dy = (to.top + to.height / 2) - (from.top + from.height / 2)
    const scale = Math.max(0.14, Math.min(0.28, to.width / Math.max(from.width, 1)))
    setMinimizing(true)
    setMinimizeStyle({
      transform: `translate3d(${dx}px, ${dy}px, 0) scale(${scale})`,
      opacity: 0,
      transition: `transform ${MINIMIZE_MS}ms cubic-bezier(0.22, 1, 0.36, 1), opacity ${MINIMIZE_MS - 40}ms ease-out`,
    })
    timerRef.current = window.setTimeout(() => {
      timerRef.current = null
      setMinimizing(false)
      setMinimizeStyle(undefined)
      onDoneRef.current()
      window.dispatchEvent(new Event(AGENT_COPIES_MINIMIZED_EVENT))
    }, MINIMIZE_MS + 10)
  }, [minimizing, reset])

  return { dialogRef, minimizing, minimizeStyle, minimize, reset }
}
