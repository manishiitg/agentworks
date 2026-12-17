import { useCallback, useEffect, useState } from 'react'
import { cancelWakeRefresh, scheduleWakeRefresh } from '../../utils/wakeStagger'
import { useChatStore } from '../../stores/useChatStore'
import { useAuthStore } from '../../stores/useAuthStore'
import { agentApi } from '../../services/api'
import { liveFeed } from '../../services/liveFeed'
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
const ACCOUNT_LIMITS_REFRESH_MIN_MS = 1_500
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
const contextInFlightReason = new Map<string, string>()
const contextNeedsFollowUp = new Map<string, { identity: number; sessionId: string; reasonKey: string }>()
/**
 * Reads the server refused with 404. One refused because the chat is someone else's is final for this sign-in; any
 * other (a chat not saved in the person's list yet) is asked again when a turn reports usage, else once a minute.
 * Without this, a teammate watching a chat asked on every event and every 30 s, and was refused each time.
 */
const CONTEXT_REFUSED_RETRY_MS = 60_000
const contextRefused = new Map<string, { at: number; final: boolean }>()
const contextListeners = new Map<string, Set<(view: ChatContextView) => void>>()
let contextCacheIdentity = captureChatIdentity()
let lastAccountLimitsNoticeAt = 0
let contextChangedWindowListenerAttached = false
let contextChangedEventDispatches = 0
let contextChangedNotifications = 0
let contextChangedSkippedDuplicates = 0

function handleSharedContextChangedEvent(event: Event) {
  const next = (event as CustomEvent<ChatContextView>).detail
  const sessionId = next?.session_id
  if (!sessionId) return
  if (!contextListeners.has(sessionId) && !contextCache.has(`${contextCacheIdentity}:${sessionId}`)) return
  contextChangedEventDispatches += 1
  const identity = ensureCurrentContextCache()
  setContextCacheAndNotify(identity, sessionId, next, 'window_event')
}

function attachSharedContextChangedListener() {
  if (contextChangedWindowListenerAttached || typeof window === 'undefined') return
  window.addEventListener('agentworks:chat-context-changed', handleSharedContextChangedEvent)
  contextChangedWindowListenerAttached = true
}

function detachSharedContextChangedListenerIfIdle() {
  if (!contextChangedWindowListenerAttached || contextListeners.size > 0 || typeof window === 'undefined') return
  window.removeEventListener('agentworks:chat-context-changed', handleSharedContextChangedEvent)
  contextChangedWindowListenerAttached = false
}

export function getChatContextEventPerfStatsForTest() {
  return {
    dispatches: contextChangedEventDispatches,
    notifications: contextChangedNotifications,
    skippedDuplicates: contextChangedSkippedDuplicates,
    windowListenerAttached: contextChangedWindowListenerAttached,
  }
}

export function resetChatContextEventPerfStatsForTest() {
  contextChangedEventDispatches = 0
  contextChangedNotifications = 0
  contextChangedSkippedDuplicates = 0
  contextCache.clear()
  contextInFlight.clear()
  contextInFlightReason.clear()
  contextNeedsFollowUp.clear()
  contextRefused.clear()
}

type AccountLimitsFeedEntry = {
  refs: number
  unsubscribe: () => void
  lastRun: number
  trailing: ReturnType<typeof setTimeout> | null
  sessions: Set<string>
}
const accountLimitsFeeds = new Map<string, AccountLimitsFeedEntry>()

function ensureCurrentContextCache(): number {
  const identity = captureChatIdentity()
  if (identity !== contextCacheIdentity) {
    contextCacheIdentity = identity
    contextCache.clear()
    contextInFlight.clear()
    contextInFlightReason.clear()
    contextNeedsFollowUp.clear()
    contextRefused.clear()
    lastAccountLimitsNoticeAt = 0
  }
  return identity
}

function setContextCacheAndNotify(
  identity: number,
  sessionId: string,
  view: ChatContextView,
  source: 'fetch' | 'window_event' = 'fetch',
) {
  if (!isChatIdentityCurrent(identity)) return
  const key = `${identity}:${sessionId}`
  const previous = contextCache.get(key)
  contextCache.set(key, { at: Date.now(), view })
  contextRefused.delete(key)
  if (previous && previous.view === view) {
    contextChangedSkippedDuplicates += 1
    return
  }
  const listeners = contextListeners.get(sessionId)
  if (!listeners || listeners.size === 0) return
  for (const listener of listeners) {
    listener(view)
  }
  if (source === 'window_event') {
    contextChangedNotifications += listeners.size
    console.info(
      `[CHAT_CONTEXT_PERF] event=context_changed_fanout subscribers=${listeners.size} dispatches=${contextChangedEventDispatches} skipped_duplicates=${contextChangedSkippedDuplicates}`,
    )
  }
}

function subscribeContextListener(sessionId: string, listener: (view: ChatContextView) => void): () => void {
  let set = contextListeners.get(sessionId)
  if (!set) {
    set = new Set()
    contextListeners.set(sessionId, set)
  }
  set.add(listener)
  attachSharedContextChangedListener()
  return () => {
    set?.delete(listener)
    if (set && set.size === 0) contextListeners.delete(sessionId)
    detachSharedContextChangedListenerIfIdle()
  }
}

function sessionProjectId(sessionId: string): string | null {
  const tab = Object.values(useChatStore.getState().chatTabs).find(item => item.sessionId === sessionId)
  return tab?.metadata?.agentProfileProjectId ?? null
}

function subscribeAccountLimitsFeed(sessionId: string): () => void {
  const project = sessionProjectId(sessionId)
  const feedKey = project ?? ''
  let entry = accountLimitsFeeds.get(feedKey)
  if (!entry) {
    const created: AccountLimitsFeedEntry = {
      refs: 0,
      unsubscribe: () => {},
      lastRun: 0,
      trailing: null,
      sessions: new Set(),
    }
    const triggerRefresh = () => {
      if (document.visibilityState === 'hidden') return
      const now = Date.now()
      const wait = created.lastRun + ACCOUNT_LIMITS_REFRESH_MIN_MS - now
      if (wait > 0) {
        created.trailing ??= setTimeout(() => {
          created.trailing = null
          triggerRefresh()
        }, wait)
        return
      }
      if (created.trailing) {
        clearTimeout(created.trailing)
        created.trailing = null
      }
      created.lastRun = now
      const reasonKey = `account_limits:${lastAccountLimitsNoticeAt}`
      for (const sid of created.sessions) {
        void fetchChatContextShared(sid, true, reasonKey).catch(() => undefined)
      }
    }
    created.unsubscribe = liveFeed.subscribe(['account_limits'], null, notice => {
      if (notice?.kind !== 'account_limits') return
      lastAccountLimitsNoticeAt = Date.now()
      triggerRefresh()
    }, project)
    accountLimitsFeeds.set(feedKey, created)
    entry = created
  }
  entry.refs += 1
  entry.sessions.add(sessionId)
  return () => {
    const current = accountLimitsFeeds.get(feedKey)
    if (!current) return
    current.refs -= 1
    // Only remove sessionId from the feed set when no active hook remains for it.
    if (!contextListeners.has(sessionId)) {
      current.sessions.delete(sessionId)
    }
    if (current.refs <= 0) {
      if (current.trailing) clearTimeout(current.trailing)
      current.unsubscribe()
      accountLimitsFeeds.delete(feedKey)
    }
  }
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

function rememberRefusedContext(identity: number, key: string, failure: unknown) {
  const response = (failure as { response?: { status?: number; data?: { reason?: string } } } | undefined)?.response
  if (response?.status !== 404 || !isChatIdentityCurrent(identity)) return
  contextRefused.set(key, { at: Date.now(), final: response.data?.reason === 'not_owner' })
}

function isContextRefused(key: string, reasonKey: string): boolean {
  const refused = contextRefused.get(key)
  if (!refused) return false
  return refused.final || (!reasonKey.startsWith('rev:') && Date.now() - refused.at < CONTEXT_REFUSED_RETRY_MS)
}

/** Shared deduplicated read of /api/chat-context so ChatModeMenu, ContextRing, ComposerModelChips, and ChatContextSection do not double-fetch and stay in sync. */
export function fetchChatContextShared(sessionId: string, force = false, reasonKey = ''): Promise<ChatContextView> {
  if (isTeammateMacChat(sessionId)) return Promise.reject(new Error('teammate_chat'))
  const identity = ensureCurrentContextCache()
  const key = `${identity}:${sessionId}`
  const cached = contextCache.get(key)
  const staleFromAccountLimits = Boolean(cached && lastAccountLimitsNoticeAt > cached.at)
  if (!force && !staleFromAccountLimits && cached && Date.now() - cached.at < CHAT_CONTEXT_DEDUPE_MS) {
    return Promise.resolve(cached.view)
  }
  const pending = contextInFlight.get(key)
  if (pending) {
    if (force && reasonKey && contextInFlightReason.get(key) !== reasonKey) {
      contextNeedsFollowUp.set(key, { identity, sessionId, reasonKey })
    }
    return pending
  }
  if (isContextRefused(key, reasonKey)) return Promise.reject(new Error('chat_context_refused'))
  contextInFlightReason.set(key, reasonKey)
  const promise = agentApi.getChatContext(sessionId).then(view => {
    setContextCacheAndNotify(identity, sessionId, view)
    return view
  }).catch((failure: unknown) => {
    rememberRefusedContext(identity, key, failure)
    throw failure
  }).finally(() => {
    if (contextInFlight.get(key) === promise) {
      contextInFlight.delete(key)
      contextInFlightReason.delete(key)
      const followUp = contextNeedsFollowUp.get(key)
      if (followUp) {
        contextNeedsFollowUp.delete(key)
        if (isChatIdentityCurrent(followUp.identity) && document.visibilityState !== 'hidden') {
          void fetchChatContextShared(followUp.sessionId, true, followUp.reasonKey).catch(() => undefined)
        }
      }
    }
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
  const cachedViewForSession = enabled && sessionId
    ? (contextCache.get(`${ensureCurrentContextCache()}:${sessionId}`)?.view ?? null)
    : null
  const [view, setView] = useState<ChatContextView | null>(() => cachedViewForSession)
  const resolvedView = !enabled || !sessionId
    ? null
    : view?.session_id === sessionId
      ? view
      : cachedViewForSession
  const [coldRetry, setColdRetry] = useState<{ sessionId: string; count: number }>({ sessionId, count: 0 })
  const retryCount = coldRetry.sessionId === sessionId ? coldRetry.count : 0

  const refresh = useCallback((force = false, isCancelled?: () => boolean, reasonKey = '') => {
    if (!enabled || !sessionId || document.visibilityState === 'hidden') return
    const identity = captureChatIdentity()
    void fetchChatContextShared(sessionId, force, reasonKey).then(next => {
      if (!isCancelled?.() && isChatIdentityCurrent(identity)) {
        setView(prev => (prev === next ? prev : next))
      }
    }).catch(() => undefined)
  }, [enabled, sessionId])

  useEffect(() => {
    if (!enabled || !sessionId) return
    let cancelled = false
    const isCancelled = () => cancelled
    const unsubscribeListener = subscribeContextListener(sessionId, next => {
      if (!cancelled) setView(prev => (prev === next ? prev : next))
    })
    const unsubscribeAccountLimits = subscribeAccountLimitsFeed(sessionId)
    refresh(false, isCancelled)
    const wakeKey = `chat-context:${sessionId}`
    const onVisibility = () => {
      if (document.visibilityState === 'hidden') {
        cancelWakeRefresh(wakeKey)
        return
      }
      scheduleWakeRefresh(wakeKey, () => refresh(false, isCancelled), 160)
    }
    const interval = busy ? window.setInterval(() => refresh(true, isCancelled, `poll:${Date.now()}`), 30000) : undefined
    document.addEventListener('visibilitychange', onVisibility)
    return () => {
      cancelled = true
      unsubscribeListener()
      unsubscribeAccountLimits()
      cancelWakeRefresh(wakeKey)
      if (interval !== undefined) window.clearInterval(interval)
      document.removeEventListener('visibilitychange', onVisibility)
    }
  }, [sessionId, busy, enabled, refresh])

  // Trigger a refresh when a relevant context/usage event lands without tearing down the interval or listeners.
  useEffect(() => {
    if (!enabled || !sessionId || !revision) return
    let cancelled = false
    refresh(true, () => cancelled, `rev:${revision}`)
    return () => { cancelled = true }
  }, [enabled, sessionId, revision, refresh])

  // Idle chats do not poll on an interval; if the first read returned empty limits
  // while the server's background usage probe was still running, re-check briefly.
  useEffect(() => {
    if (!enabled || !sessionId || busy) return
    if (resolvedView?.session_id !== sessionId) return
    if ((resolvedView.limits && resolvedView.limits.length > 0) || resolvedView.limits_note) return
    if (retryCount >= COLD_PROBE_RETRY_DELAYS_MS.length) return
    let cancelled = false
    const delay = COLD_PROBE_RETRY_DELAYS_MS[retryCount]
    const timer = window.setTimeout(() => {
      if (cancelled || document.visibilityState === 'hidden') return
      const identity = captureChatIdentity()
      void fetchChatContextShared(sessionId, false).then(next => {
        if (cancelled || !isChatIdentityCurrent(identity)) return
        setView(prev => (prev === next ? prev : next))
        setColdRetry({ sessionId, count: retryCount + 1 })
      }).catch(() => {
        if (!cancelled) setColdRetry({ sessionId, count: retryCount + 1 })
      })
    }, delay)
    return () => {
      cancelled = true
      window.clearTimeout(timer)
    }
  }, [enabled, sessionId, busy, resolvedView, retryCount])

  return resolvedView
}
