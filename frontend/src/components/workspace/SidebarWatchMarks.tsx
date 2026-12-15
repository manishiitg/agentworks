import { GitPullRequest, Hash } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { conditionTriggersApi, CONDITION_TRIGGERS_CHANGED_EVENT, type HeldReplyDraft } from '../../api/conditionTriggers'
import { useProjectRefusalStop } from '../../hooks/useProjectRefusalStop'
import { liveFeedForProject } from '../../services/liveFeed'
import { activeWatchSourceLabel, indexActiveWatches, type ActiveWatchSource, type SessionActiveWatches } from '../../utils/slackWaits'

export interface SessionPendingDrafts {
  count: number
  label: string
}

/** Group pending held reply drafts by session_id for left-menu Needs-you indicators (#7102). */
export function indexPendingDrafts(drafts: HeldReplyDraft[]): Map<string, SessionPendingDrafts> {
  const bySession = new Map<string, SessionPendingDrafts>()
  for (const draft of drafts) {
    if (draft.status !== 'pending' || !draft.session_id) continue
    const label = draft.label?.trim() || draft.target_id?.trim() || (draft.source === 'slack' ? 'Slack' : 'GitHub')
    const current = bySession.get(draft.session_id)
    if (current) {
      current.count += 1
      if (!current.label && label) current.label = label
    } else {
      bySession.set(draft.session_id, { count: 1, label })
    }
  }
  return bySession
}

const EMPTY_PENDING_DRAFTS = new Map<string, SessionPendingDrafts>()

/**
 * One project-level read of pending held reply drafts for the left menu (#7102). Re-read only when the server says
 * Needs-you changed (every draft write publishes it; a live-feed resync covers reconnects) or a Watcher changed here.
 * No timer or focus reads: they re-posted the list every minute per project for nothing.
 */
export function useProjectPendingDrafts(projectId: string): Map<string, SessionPendingDrafts> {
  const [bySession, setBySession] = useState<Map<string, SessionPendingDrafts>>(EMPTY_PENDING_DRAFTS)
  useEffect(() => {
    setBySession(EMPTY_PENDING_DRAFTS)
    if (!projectId || typeof conditionTriggersApi.listDrafts !== 'function') return
    let live = true
    const load = () => {
      void conditionTriggersApi.listDrafts(projectId, '', 'pending')
        .then(res => { if (live) setBySession(indexPendingDrafts(res?.drafts || [])) })
        .catch(() => undefined)
    }
    load()
    const onChanged = (event: Event) => {
      const detail = (event as CustomEvent<{ projectId?: string }>).detail
      if (!detail?.projectId || detail.projectId === projectId) load()
    }
    const unsubscribeFeed = liveFeedForProject(projectId).subscribe(['needs_you'], null, () => load(), projectId)
    window.addEventListener(CONDITION_TRIGGERS_CHANGED_EVENT, onChanged)
    return () => {
      live = false
      unsubscribeFeed()
      window.removeEventListener(CONDITION_TRIGGERS_CHANGED_EVENT, onChanged)
    }
  }, [projectId])
  return bySession
}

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

/**
 * One lightweight project-level read of active watches for the left menu, refreshed every minute while visible.
 * A project the server refuses (403: the person can no longer open it) is not asked again until its access or Team
 * changes (useProjectRefusalStop); it was re-asked every minute per project before.
 */
export function useProjectActiveWatches(projectId: string) {
  const [index, setIndex] = useState(EMPTY_INDEX)
  const loadRef = useRef(() => {})
  const { stopped, noteRefusal } = useProjectRefusalStop(projectId, () => loadRef.current(), 'active_watches')
  const noteRef = useRef(noteRefusal)
  noteRef.current = noteRefusal
  useEffect(() => {
    setIndex(EMPTY_INDEX)
    if (!projectId) return
    let live = true
    const load = () => {
      void conditionTriggersApi.list(projectId, 'work')
        .then(res => { if (live) setIndex(indexActiveWatches(res.triggers || [])) })
        .catch(err => { noteRef.current(err) })
    }
    loadRef.current = load
    const poll = () => { if (document.visibilityState !== 'hidden' && !stopped.current) load() }
    load()
    const timer = window.setInterval(poll, 60_000)
    const onChanged = (event: Event) => {
      const detail = (event as CustomEvent<{ projectId?: string }>).detail
      if (!detail?.projectId || detail.projectId === projectId) load()
    }
    window.addEventListener('focus', poll)
    window.addEventListener(CONDITION_TRIGGERS_CHANGED_EVENT, onChanged)
    return () => {
      live = false
      loadRef.current = () => {}
      window.clearInterval(timer)
      window.removeEventListener('focus', poll)
      window.removeEventListener(CONDITION_TRIGGERS_CHANGED_EVENT, onChanged)
    }
  }, [projectId, stopped])
  return index
}
