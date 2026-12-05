import { CalendarCheck, FileText, GitPullRequest, Hash, Mail } from 'lucide-react'
import { useEffect, useState } from 'react'
import { conditionTriggersApi } from '../../api/conditionTriggers'
import { activeWatchSourceLabel, indexActiveWatches, type ActiveWatchSource, type SessionActiveWatches } from '../../utils/slackWaits'

const MAX_VISIBLE_ICONS = 3

function watchIcon(source: ActiveWatchSource) {
  switch (source) {
    case 'slack': return <Hash aria-hidden="true" className="h-3 w-3 text-pink-600 dark:text-pink-400" />
    case 'gmail': return <Mail aria-hidden="true" className="h-3 w-3 text-red-600 dark:text-red-400" />
    case 'google_drive': return <FileText aria-hidden="true" className="h-3 w-3 text-blue-600 dark:text-blue-400" />
    case 'google_calendar': return <CalendarCheck aria-hidden="true" className="h-3 w-3 text-emerald-600 dark:text-emerald-400" />
    case 'github': return <GitPullRequest aria-hidden="true" className="h-3 w-3 text-foreground/80" />
  }
}

/** Tiny active watch icons on a left-menu chat row (#5723): visible at rest while active, capped at 3 + +N. */
export function SidebarWatchMarks({ watches }: { watches?: SessionActiveWatches }) {
  if (!watches || !watches.marks.length) return null
  const shown = watches.marks.slice(0, MAX_VISIBLE_ICONS)
  const overflow = watches.marks.length - shown.length
  const ariaLabel = `Active watches: ${watches.marks.map(m => activeWatchSourceLabel(m.source)).join(', ')}`
  return (
    <span
      data-testid="sidebar-watch-marks"
      aria-label={ariaLabel}
      title={watches.tooltip || ariaLabel}
      className={`inline-flex shrink-0 items-center gap-0.5 rounded-full border px-1 py-0.5 ${watches.hasError ? 'border-destructive/40 bg-destructive/10' : 'border-border/80 bg-muted/80'}`}
    >
      {shown.map(mark => (
        <span key={mark.source} data-watch-icon={mark.source} className="relative inline-flex h-3 w-3 items-center justify-center">
          {watchIcon(mark.source)}
          {mark.error && <span aria-hidden="true" className="absolute -right-0.5 -top-0.5 h-1.5 w-1.5 rounded-full bg-destructive ring-1 ring-background" />}
        </span>
      ))}
      {overflow > 0 && <span className="pl-0.5 text-[9.5px] font-semibold leading-none text-muted-foreground">+{overflow}</span>}
    </span>
  )
}

const EMPTY_INDEX = {
  bySession: new Map<string, SessionActiveWatches>(),
  byChatKey: new Map<string, SessionActiveWatches>(),
  byChatId: new Map<string, SessionActiveWatches>(),
}

/** One lightweight project-level read of active watches for the left menu, refreshed every minute while visible. */
export function useProjectActiveWatches(projectId: string) {
  const [index, setIndex] = useState(EMPTY_INDEX)
  useEffect(() => {
    setIndex(EMPTY_INDEX)
    if (!projectId) return
    let live = true
    const load = () => {
      void conditionTriggersApi.list(projectId, 'work')
        .then(res => { if (live) setIndex(indexActiveWatches(res.triggers || [])) })
        .catch(() => undefined)
    }
    load()
    const timer = window.setInterval(() => { if (document.visibilityState !== 'hidden') load() }, 60_000)
    window.addEventListener('focus', load)
    return () => { live = false; window.clearInterval(timer); window.removeEventListener('focus', load) }
  }, [projectId])
  return index
}
