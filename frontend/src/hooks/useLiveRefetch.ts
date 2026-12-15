import { useEffect, useRef, useState } from 'react'
import { liveFeed, type LiveFeedKind, type LiveFeedNotice, type LiveFeedStatus } from '../services/liveFeed'
import { cancelWakeRefresh, scheduleWakeRefresh } from '../utils/wakeStagger'

export interface LiveRefetchOptions {
  // Notice kinds that should trigger a refetch.
  kinds: readonly LiveFeedKind[]
  // Workflow the panel shows (any path inside it); null = every workflow.
  workflow?: string | null
  project?: string | null
  // Explicit remote/SSH connection to subscribe to instead of falling back to the local feed (#7913).
  connection?: string | null
  // Ignore global `sessions` notices with an empty project so unrelated chat chatter does not wake every panel.
  ignoreUnscopedSessions?: boolean
  // Multi-project readers can limit a burst to the affected projects.
  refetchProjects?: (projects: ReadonlySet<string>) => void
  scopeKey?: string
  // Refresh after external edits when the person returns to this view.
  refreshOnFocus?: boolean
  // Timer used only while the live feed is unavailable (the old poll rate).
  // 0 = no timer.
  fallbackMs: number
  // Slow check while the feed is live, for writes the server cannot see.
  // 0 = no timer.
  safetyMs?: number
  // Coalesce bursts: at most one refetch per this many ms (trailing call kept).
  minIntervalMs?: number
  // Optional stagger delay (ms) after visibilitychange/focus wake so background
  // panels yield Frame 0 to active chat catch-up (#8306). Defaults to 0.
  wakeDelayMs?: number
  enabled?: boolean
}

const DEFAULT_SAFETY_MS = 5 * 60_000

export function useLiveFeedStatus(project?: string | null, enabled = true, connection?: string | null): LiveFeedStatus {
  const feed = enabled ? (liveFeed.forConnection?.(connection, project) ?? liveFeed.forProject?.(project) ?? liveFeed) : liveFeed
  const [status, setStatus] = useState<LiveFeedStatus>(() => feed.getStatus())
  useEffect(() => {
    if (!enabled) return
    setStatus(feed.getStatus())
    return feed.onStatus(setStatus)
  }, [feed, enabled])
  return status
}

/**
 * Calls `refetch` when the live feed reports a matching change, instead of on
 * a fixed timer. Never refetches while the tab is hidden: a change seen then
 * is replayed once when the tab becomes visible. Falls back to `fallbackMs`
 * polling whenever the feed is not live.
 */
export function useLiveRefetch(refetch: () => void, options: LiveRefetchOptions): void {
  const { kinds, workflow = null, project = null, connection = null, ignoreUnscopedSessions = false, scopeKey, refreshOnFocus = false, fallbackMs, safetyMs = DEFAULT_SAFETY_MS, minIntervalMs = 0, wakeDelayMs = 0, enabled = true } = options
  const refetchRef = useRef(refetch)
  refetchRef.current = refetch
  const scoped = useRef(options.refetchProjects)
  scoped.current = options.refetchProjects
  const status = useLiveFeedStatus(project, enabled, connection)
  const statusRef = useRef(status)
  statusRef.current = status
  const kindsKey = kinds.join(',')

  useEffect(() => {
    if (!enabled) return
    let dirtyWhileHidden = false
    // undefined: no notices yet; null: one notice invalidates the whole list.
    let pending: Set<string> | null | undefined
    let lastRun = 0
    let trailing: ReturnType<typeof setTimeout> | null = null

    const run = () => {
      if (document.hidden) {
        dirtyWhileHidden = true
        return
      }
      const wait = lastRun + minIntervalMs - Date.now()
      if (wait > 0) {
        trailing ??= setTimeout(() => { trailing = null; run() }, wait)
        return
      }
      // A due trailing timer can still be queued when visibility returns.
      if (trailing) { clearTimeout(trailing); trailing = null }
      lastRun = Date.now()
      const projects = pending
      pending = undefined
      if (projects && scoped.current) scoped.current(projects)
      else refetchRef.current()
    }

    const onNotice = (notice?: LiveFeedNotice) => {
      if (ignoreUnscopedSessions && notice?.kind === 'sessions' && !notice.project) return
      if (scoped.current && notice?.project && pending !== null) {
        pending ??= new Set()
        pending.add(notice.project)
      } else pending = null
      run()
    }
    const feed = liveFeed.forConnection?.(connection, project) ?? liveFeed
    const unsubscribe = feed.subscribe(kindsKey.split(',') as LiveFeedKind[], workflow, onNotice, project)
    let lastVisibleRunAt = 0
    const wakeKey = `live-refetch:${kindsKey}:${connection ?? ''}:${project ?? ''}:${scopeKey ?? ''}`
    const runAfterWake = () => {
      if (wakeDelayMs > 0) {
        scheduleWakeRefresh(wakeKey, run, wakeDelayMs)
      } else {
        run()
      }
    }
    const onVisible = () => {
      if (document.hidden) {
        if (wakeDelayMs > 0) cancelWakeRefresh(wakeKey)
        return
      }
      if (dirtyWhileHidden || refreshOnFocus || statusRef.current !== 'live') {
        dirtyWhileHidden = false
        if (refreshOnFocus || statusRef.current !== 'live') pending = null
        lastVisibleRunAt = Date.now()
        runAfterWake()
      }
    }
    const onFocus = () => {
      // Returning to a tab fires visibilitychange immediately followed by window focus; avoid double-fetching (#5776).
      if (Date.now() - lastVisibleRunAt < 500) return
      pending = null
      runAfterWake()
    }
    if (refreshOnFocus) window.addEventListener('focus', onFocus)
    document.addEventListener('visibilitychange', onVisible)
    return () => {
      unsubscribe()
      if (wakeDelayMs > 0) cancelWakeRefresh(wakeKey)
      window.removeEventListener('focus', onFocus)
      document.removeEventListener('visibilitychange', onVisible)
      if (trailing) clearTimeout(trailing)
    }
  }, [enabled, kindsKey, workflow, project, connection, ignoreUnscopedSessions, scopeKey, refreshOnFocus, minIntervalMs, wakeDelayMs])

  // Timer: the old poll rate while the feed is down, a slow safety check
  // while it is live. Hidden tabs skip ticks.
  const intervalMs = status === 'live' ? safetyMs : fallbackMs
  useEffect(() => {
    if (!enabled || intervalMs <= 0) return
    const tick = () => { if (!document.hidden) refetchRef.current() }
    const timer = window.setInterval(tick, intervalMs)
    return () => { window.clearInterval(timer) }
  }, [enabled, intervalMs])
}
