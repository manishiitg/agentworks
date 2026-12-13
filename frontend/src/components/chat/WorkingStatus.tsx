import { LoadingIndicator } from '../ui/LoadingIndicator'
import { Suspense, lazy, memo, useContext, useEffect, useRef, useState } from 'react'
import { useMobileViewport } from '../../hooks/useMobileViewport'
import { WorkingTipsContext } from './workingTipsContext'
import { WORKING_ACCESSIBLE_LABEL, WORKING_WORDS, WORKING_WORD_INTERVAL_MS, formatElapsed, nextWorkingWordIndex, resolveWorkingLabel } from './workingWords'

// Tip selection and catalog loading are needed only while a turn is Working.
const WorkingTip = lazy(() => import('./WorkingTip'))

function usePrefersReducedMotion(): boolean {
  const [reduced, setReduced] = useState(() => typeof window !== 'undefined' && typeof window.matchMedia === 'function' && window.matchMedia('(prefers-reduced-motion: reduce)').matches)
  useEffect(() => {
    if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return
    const query = window.matchMedia('(prefers-reduced-motion: reduce)')
    const update = () => setReduced(query.matches)
    query.addEventListener?.('change', update)
    return () => query.removeEventListener?.('change', update)
  }, [])
  return reduced
}

// Isolated 1s elapsed-time leaf so WorkingStatus, LoadingIndicator, and
// WorkingTip Suspense boundaries do not re-render every second (#7593).
const WorkingStatusElapsed = memo(function WorkingStatusElapsed({ lastOutputAt }: { lastOutputAt: number }) {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    setNow(Date.now())
    const timer = window.setInterval(() => { if (!document.hidden) setNow(Date.now()) }, 1000)
    return () => window.clearInterval(timer)
  }, [lastOutputAt])
  return <span className="text-muted-foreground">{` · ${formatElapsed(Math.max(0, now - lastOutputAt))} since update`}</span>
})

// One shared "the agent is working" line. Real server status wins; otherwise a friendly word that changes every few
// seconds, with time since the server last observed agent activity. Display only: it never decides anything.
// Announce meaningful server state changes, never the playful words or elapsed clock.
export const WorkingStatus = memo(function WorkingStatus({ realStatus, startedAt, lastOutputAt, phase, className }: { realStatus?: string; startedAt?: number; lastOutputAt?: number; phase?: { phase: string; text: string; since: number }; className?: string }) {
  const reduced = usePrefersReducedMotion()
  const phone = useMobileViewport()
  const tipsAllowed = useContext(WorkingTipsContext)
  const recent = useRef<number[]>([])
  const [word, setWord] = useState(() => ({ index: nextWorkingWordIndex([]) }))
  useEffect(() => {
    if (reduced) return
    const timer = window.setInterval(() => {
      if (document.hidden) return
      setWord((current) => {
        recent.current = [...recent.current, current.index].slice(-16)
        return { index: nextWorkingWordIndex(recent.current) }
      })
    }, WORKING_WORD_INTERVAL_MS)
    return () => window.clearInterval(timer)
  }, [reduced])
  // Only server state decides quiet/waiting. The clock uses the same last
  // output/tool time as server inactivity handling, never the phase start.
  // Any server text wins: a launch not yet running, a retry, or the tool the agent is running right now.
  const notYetRunning = phase !== undefined && phase.text !== ''
  const resolved = resolveWorkingLabel(realStatus, phone ? 'Working' : WORKING_WORDS[reduced ? 0 : word.index])
  const text = notYetRunning ? phase.text : resolved.text
  const accessibleText = notYetRunning ? phase.text : resolved.real ? resolved.text : WORKING_ACCESSIBLE_LABEL
  const showElapsed = phase?.phase !== 'waiting_for_you' && phase?.phase !== 'quiet' && lastOutputAt !== undefined
  const durationTitle = startedAt !== undefined ? `Turn duration: ${formatElapsed(Math.max(0, Date.now() - startedAt))}` : undefined
  return (
    <span className={`inline-flex min-w-0 max-w-full flex-col ${className ?? ''}`} data-testid="working-status">
      <span className="sr-only" role="status" aria-live="polite" aria-atomic="true">{accessibleText}</span>
      <span
        aria-hidden="true"
        className="truncate"
        title={durationTitle}
        onMouseEnter={startedAt !== undefined ? (event) => {
          event.currentTarget.title = `Turn duration: ${formatElapsed(Math.max(0, Date.now() - startedAt))}`
        } : undefined}
      >
        <span className="text-[hsl(var(--working-accent))]">
          <LoadingIndicator className="h-[1em] w-[1em]" data-testid="working-glyph" />{' '}
          <span data-testid="working-word" className="aw-working-shimmer">{text}</span>
        </span>
        {showElapsed ? <WorkingStatusElapsed lastOutputAt={lastOutputAt} /> : null}
      </span>
      {tipsAllowed ? <Suspense fallback={null}><WorkingTip turnKey={startedAt} /></Suspense> : null}
    </span>
  )
})
