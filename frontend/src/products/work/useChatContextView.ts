import { useCallback, useEffect, useState } from 'react'
import { cancelWakeRefresh, scheduleWakeRefresh } from '../../utils/wakeStagger'
import { useChatStore } from '../../stores/useChatStore'
import { useAuthStore } from '../../stores/useAuthStore'
import { agentApi } from '../../services/api'
import type { ChatContextView, PollingEvent } from '../../services/api-types'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'

const CONTEXT_REVISION_EVENT_TYPES = new Set([
  'status_line',
  'token_usage',
  'context_compaction',
  'unified_completion',
  'conversation_end',
  'conversation_error',
  'message_limit_notice',
])

// State arrays in useChatStore.tabEvents[sessionId] are replaced immutably when
// new events arrive. WeakMap-indexing by array identity lets all simultaneous
// useChatContextView subscribers share one scan per event array and skip scanning
// completely on unrelated store mutations (draft typing, other tabs, streaming) (#7901).
const contextRevisionByEvents = new WeakMap<readonly PollingEvent[], string | undefined>()
let contextRevisionScanCount = 0
let contextRevisionSkippedCount = 0

export function selectChatContextRevision(events: readonly PollingEvent[] | undefined): string | undefined {
  if (!events || events.length === 0) return undefined
  if (contextRevisionByEvents.has(events)) {
    contextRevisionSkippedCount += 1
    if (contextRevisionSkippedCount === 100 || (contextRevisionSkippedCount > 100 && contextRevisionSkippedCount % 500 === 0)) {
      console.info(
        `[RIGHT_PANEL_PERF] event=context_revision_selector scans=${contextRevisionScanCount} skipped_scans=${contextRevisionSkippedCount}`
      )
    }
    return contextRevisionByEvents.get(events)
  }
  contextRevisionScanCount += 1
  let found: string | undefined
  for (let i = events.length - 1; i >= 0; i--) {
    const event = events[i]
    if (CONTEXT_REVISION_EVENT_TYPES.has(event.type || '')) {
      found = event.id
      break
    }
  }
  contextRevisionByEvents.set(events, found)
  return found
}

export function getChatContextRevisionPerfStatsForTest() {
  return { scans: contextRevisionScanCount, skippedScans: contextRevisionSkippedCount }
}

export function resetChatContextRevisionPerfStatsForTest() {
  contextRevisionScanCount = 0
  contextRevisionSkippedCount = 0
}

const CHAT_CONTEXT_DEDUPE_MS = 3_000
/**
 * Cold background plan-usage probes return empty limits on the first read and
 * populate the server cache a few seconds later (~2-3s for Claude, ~5-6s for agy/muse,
 * up to ~15s on slower cold starts like Codex app-server or Cursor updates).
 * Bounded retries (3.5s -> 9.5s -> 17.5s) let an idle chat show the bars without
 * switching tabs while stopping immediately once limits or limits_note arrive.
 */
export const COLD_PROBE_RETRY_DELAYS_MS = [3_500, 6_000, 8_000] as const
const contextCache = new Map<string, { at: number; view: ChatContextView }>()
const contextInFlight = new Map<string, Promise<ChatContextView>>()
let contextCacheIdentity = captureChatIdentity()

function ensureCurrentContextCache(): number {
  const identity = captureChatIdentity()
  if (identity !== contextCacheIdentity) {
    contextCacheIdentity = identity
    contextCache.clear()
    contextInFlight.clear()
  }
  return identity
}

/** A teammate's Mac chat open on this screen (Pair or a Team agent): its context options belong to its owner, and the
 * server relays this read to the viewer's own Mac, which refuses it. Such a tab never asks. */
export function isTeammateMacChat(sessionId: string): boolean {
  if (!sessionId.startsWith('paired-mac-')) return false
  const viewer = useAuthStore.getState().user?.id
  const tab = Object.values(useChatStore.getState().chatTabs).find(item => item.sessionId === sessionId)
  const owner = tab?.metadata?.agentProfileTabOwnerID
  return Boolean(viewer && owner && owner !== viewer)
}

/** Shared deduplicated read of /api/chat-context so ChatModeMenu, ContextRing, and ComposerModelChips do not double-fetch. */
export function fetchChatContextShared(sessionId: string, force = false): Promise<ChatContextView> {
  if (isTeammateMacChat(sessionId)) return Promise.reject(new Error('teammate_chat'))
  const identity = ensureCurrentContextCache()
  const key = `${identity}:${sessionId}`
  const cached = contextCache.get(key)
  if (!force && cached && Date.now() - cached.at < CHAT_CONTEXT_DEDUPE_MS) {
    return Promise.resolve(cached.view)
  }
  const pending = contextInFlight.get(key)
  if (pending) return pending
  const promise = agentApi.getChatContext(sessionId).then(view => {
    if (isChatIdentityCurrent(identity)) contextCache.set(key, { at: Date.now(), view })
    return view
  }).finally(() => {
    if (contextInFlight.get(key) === promise) contextInFlight.delete(key)
  })
  contextInFlight.set(key, promise)
  return promise
}

// Display refresh only: the server remains the source for context and account
// usage. A compaction can happen without the foreground turn ending.
export function useChatContextView(sessionId: string, busy = false, enabled = true) {
  const revision = useChatStore(state => {
    if (!enabled || !sessionId) return undefined
    return selectChatContextRevision(state.tabEvents[sessionId])
  })
  const [view, setView] = useState<ChatContextView | null>(() => {
    if (!enabled || !sessionId) return null
    const identity = ensureCurrentContextCache()
    return contextCache.get(`${identity}:${sessionId}`)?.view ?? null
  })
  const [coldRetry, setColdRetry] = useState<{ sessionId: string; count: number }>({ sessionId, count: 0 })
  const retryCount = coldRetry.sessionId === sessionId ? coldRetry.count : 0

  const refresh = useCallback((force = false, isCancelled?: () => boolean) => {
    if (!enabled || !sessionId || document.visibilityState === 'hidden') return
    const identity = captureChatIdentity()
    void fetchChatContextShared(sessionId, force).then(next => {
      if (!isCancelled?.() && isChatIdentityCurrent(identity)) setView(next)
    }).catch(() => undefined)
  }, [enabled, sessionId])

  useEffect(() => {
    if (!enabled || !sessionId) return
    let cancelled = false
    const isCancelled = () => cancelled
    refresh(false, isCancelled)
    const changed = (event: Event) => {
      const next = (event as CustomEvent<ChatContextView>).detail
      if (next?.session_id === sessionId) {
        const identity = ensureCurrentContextCache()
        contextCache.set(`${identity}:${sessionId}`, { at: Date.now(), view: next })
        setView(next)
      }
    }
    const wakeKey = `chat-context:${sessionId}`
    const onVisibility = () => {
      if (document.visibilityState === 'hidden') {
        cancelWakeRefresh(wakeKey)
        return
      }
      scheduleWakeRefresh(wakeKey, () => refresh(false, isCancelled), 160)
    }
    const interval = busy ? window.setInterval(() => refresh(true, isCancelled), 30000) : undefined
    window.addEventListener('agentworks:chat-context-changed', changed)
    document.addEventListener('visibilitychange', onVisibility)
    return () => {
      cancelled = true
      cancelWakeRefresh(wakeKey)
      if (interval !== undefined) window.clearInterval(interval)
      window.removeEventListener('agentworks:chat-context-changed', changed)
      document.removeEventListener('visibilitychange', onVisibility)
    }
  }, [sessionId, busy, enabled, refresh])

  // Trigger a refresh when a relevant context/usage event lands without tearing down the interval or listeners.
  useEffect(() => {
    if (!enabled || !sessionId || !revision) return
    let cancelled = false
    refresh(true, () => cancelled)
    return () => { cancelled = true }
  }, [enabled, sessionId, revision, refresh])

  // Idle chats do not poll on an interval; if the first read returned empty limits
  // while the server's background usage probe was still running, re-check briefly.
  useEffect(() => {
    if (!enabled || !sessionId || busy) return
    if (view?.session_id !== sessionId) return
    if ((view.limits && view.limits.length > 0) || view.limits_note) return
    if (retryCount >= COLD_PROBE_RETRY_DELAYS_MS.length) return
    let cancelled = false
    const delay = COLD_PROBE_RETRY_DELAYS_MS[retryCount]
    const timer = window.setTimeout(() => {
      if (cancelled || document.visibilityState === 'hidden') return
      const identity = captureChatIdentity()
      void fetchChatContextShared(sessionId, false).then(next => {
        if (cancelled || !isChatIdentityCurrent(identity)) return
        setView(next)
        setColdRetry({ sessionId, count: retryCount + 1 })
      }).catch(() => {
        if (!cancelled) setColdRetry({ sessionId, count: retryCount + 1 })
      })
    }, delay)
    return () => {
      cancelled = true
      window.clearTimeout(timer)
    }
  }, [enabled, sessionId, busy, view, retryCount])

  return view?.session_id === sessionId ? view : null
}
