import { GitPullRequest, Hash } from 'lucide-react'
import { useEffect, useState } from 'react'
import { conditionTriggersApi, CONDITION_TRIGGERS_CHANGED_EVENT } from '../../api/conditionTriggers'
import { activeWatchSourceLabel, indexActiveWatches, type ActiveWatchSource, type SessionActiveWatches } from '../../utils/slackWaits'

const MAX_VISIBLE_ICONS = 3

function watchIcon(source: ActiveWatchSource, hasError: boolean) {
  const tone = hasError ? 'text-destructive/80' : 'text-muted-foreground/70'
  switch (source) {
    case 'slack': return <Hash aria-hidden="true" className={`h-3 w-3 ${tone}`} />
    case 'github': return <GitPullRequest aria-hidden="true" className={`h-3 w-3 ${tone}`} />
  }
}

/** Quiet active watch icons on a left-menu chat row (#5723, #5802): muted monochrome at rest, red dot only on error. */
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
      className="inline-flex shrink-0 items-center gap-1"
    >
      {shown.map(mark => (
        <span key={mark.source} data-watch-icon={mark.source} className="relative inline-flex h-3.5 w-3.5 items-center justify-center">
          {watchIcon(mark.source, mark.error)}
          {mark.error && <span aria-hidden="true" className="absolute -right-0.5 -top-0.5 h-1.5 w-1.5 rounded-full bg-destructive ring-1 ring-background" />}
        </span>
      ))}
      {overflow > 0 && <span className="text-[9.5px] font-medium leading-none text-muted-foreground/75">+{overflow}</span>}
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
    const onChanged = (event: Event) => {
      const detail = (event as CustomEvent<{ projectId?: string }>).detail
      if (!detail?.projectId || detail.projectId === projectId) load()
    }
    window.addEventListener('focus', load)
    window.addEventListener(CONDITION_TRIGGERS_CHANGED_EVENT, onChanged)
    return () => {
      live = false
      window.clearInterval(timer)
      window.removeEventListener('focus', load)
      window.removeEventListener(CONDITION_TRIGGERS_CHANGED_EVENT, onChanged)
    }
  }, [projectId])
  return index
}
