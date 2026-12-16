import { captureChatIdentity, assertChatIdentityCurrent } from './chatIdentity'
import { useChatStore } from '../stores/useChatStore'
import { useModeStore } from '../stores/useModeStore'
import { agentApi } from '../services/api'
import type { PollingEvent } from '../services/api-types'
import { truncateTabTitle } from './textUtils'
import { applyLiveInputConfirmations, resolveLiveInputConfirmations, splitLiveInputConfirmations } from './liveInputReceipt'
import { durableStreamStartCursor } from './forwardCursor'
import { keepUnechoedProvisionals, pendingQueuedProvisionals } from './clientMessageIdentity'
import type { LiveInputConfirmationUpdate } from './liveInputReceipt'
import axios from 'axios'
import { replaceEqualDeep } from '@tanstack/react-query'

const TAG = '[SessionRestore]'

type RuntimeSessionState = {
  status: string
  hasRunningBackgroundAgents?: boolean
  isSyntheticTurn?: boolean
  canSteer?: boolean
  restoredEvents?: PollingEvent[]
}

function isForegroundStreaming(state: RuntimeSessionState): boolean {
  if (state.status !== 'running') return false
  // Background-only work should not lock the composer after restore.
  // Synthetic auto-notification turns are activity, but they should not queue user input.
  return !state.isSyntheticTurn && (!state.hasRunningBackgroundAgents || !!state.canSteer)
}

/**
 * Per-session async lock to prevent duplicate restores.
 * If restoreSession is called concurrently for the same session,
 * subsequent calls return the existing Promise.
 */
const restoreInProgress = new Map<string, Promise<string>>()
const hydrateRequestVersions = new Map<string, number>()

/**
 * Apply session status (completed/streaming/restored) to a tab.
 */
function applySessionStatus(tabId: string, state: RuntimeSessionState): void {
  const chatStore = useChatStore.getState()
  const isDone = state.status === 'completed' || state.status === 'stopped'
  const isError = state.status === 'error'
  chatStore.setTabCompleted(tabId, isDone)
  chatStore.setTabStreaming(tabId, isDone || isError ? false : isForegroundStreaming(state))
  chatStore.setTabHasRunningBgAgents(tabId, !!state.hasRunningBackgroundAgents)
  chatStore.setTabSyntheticTurn(tabId, !!state.isSyntheticTurn)
  chatStore.setTabCanSteer(tabId, !!state.canSteer)
  if (isDone || isError) {
    chatStore.setTabMetadata(tabId, { isRestored: true })
  }
}

/**
 * Unified session restoration function.
 * Handles all restore flows: auto-restore, page-refresh hydration, and inline history selection.
 *
 * Returns the tabId for the restored session.
 */
export async function restoreSession(
  sessionId: string,
  options?: {
    title?: string
    source?: string
    skipConfigRestore?: boolean
    workspacePath?: string
  }
): Promise<string> {
  // Async lock: if already restoring this session, return the existing promise
  const restoreKey = `${captureChatIdentity()}:${sessionId}`
  const existing = restoreInProgress.get(restoreKey)
  if (existing) {
    console.log(`${TAG} Dedup hit for ${sessionId} (source=${options?.source}), returning existing promise`)
    return existing
  }

  const promise = doRestoreSession(sessionId, options)
  restoreInProgress.set(restoreKey, promise)

  try {
    return await promise
  } finally {
    restoreInProgress.delete(restoreKey)
  }
}

async function doRestoreSession(
  sessionId: string,
  options?: {
    title?: string
    source?: string
    skipConfigRestore?: boolean
    workspacePath?: string
  }
): Promise<string> {
  const identity = captureChatIdentity()
  const src = options?.source || 'unknown'
  console.log(`${TAG} Start session=${sessionId} source=${src} title=${options?.title ?? '(none)'}`)
  const chatStore = useChatStore.getState()

  // Step 1: Check for existing tab with events already loaded
  const existingTabWithSession = Object.values(chatStore.chatTabs).find(tab => tab.sessionId === sessionId)
  const existingTab = existingTabWithSession
  const existingEvents = existingTab ? chatStore.getTabEvents(sessionId) : []
  const existingEventCount = existingEvents.length
  if (existingTab) {
    if (existingEventCount > 0) {
      console.log(`${TAG} [${src}] Tab ${existingTab.tabId} already has ${existingEventCount} events, refreshing runtime state`)
    } else {
      console.log(`${TAG} [${src}] Tab ${existingTab.tabId} exists but has 0 events, will hydrate`)
    }
  }

  // Chat sessions are in-memory on the backend now — there is no persisted
  // session metadata to fetch. Tab state (title, config) is the frontend's
  // responsibility; session status comes from the polling API.
  const tabMode = 'multi-agent' as const
  useModeStore.getState().setModeCategory('multi-agent')

  let tabId: string
  if (existingTab) {
    tabId = existingTab.tabId
    console.log(`${TAG} [${src}] Reusing existing tab ${tabId}`)
  } else {
    const title = truncateTabTitle(options?.title || 'Chat')
    tabId = await chatStore.createChatTab(
      title,
      { mode: tabMode, isRestored: false },
      sessionId,
    )
    assertChatIdentityCurrent(identity)
    console.log(`${TAG} [${src}] Created tab ${tabId} mode=${tabMode}`)
  }

  // Step 7: Sync runtime state / events
  try {
    const resumeCursor = existingEventCount > 0
      ? durableStreamStartCursor(chatStore.getTabLastEventIndex(sessionId), existingEvents)
      : 0
    if (existingEventCount > 0 && resumeCursor > 0) {
      const runtime = await agentApi.getSessionEvents(sessionId, resumeCursor, {
        durableChat: true,
        workspacePath: options?.workspacePath || existingTab?.metadata?.agentProfileWorkspace,
      })
      assertChatIdentityCurrent(identity)
      applySessionStatus(tabId, {
        status: runtime.session_status || '',
        hasRunningBackgroundAgents: runtime.has_running_background_agents,
        isSyntheticTurn: runtime.is_synthetic_turn,
        canSteer: runtime.can_steer,
      })
      if (runtime.runtime_state) {
        chatStore.setSessionRuntimeState(sessionId, runtime.runtime_state)
      }
      if (runtime.events.length > 0) {
        appendRestoredLiveTail(sessionId, runtime.events)
      }
      const cursor = runtime.latest_sequence ?? runtime.last_processed_index
      // A forward `since` read: has_more means "newer rows", so it must not
      // touch the older-history pager established by the initial restore.
      if (cursor !== undefined) {
        chatStore.setTabLastEventIndex(sessionId, cursor)
      }
      console.log(`${TAG} [${src}] Refreshed runtime state for existing tab ${tabId} from cursor=${resumeCursor}`)
    } else {
      const runtime = await hydrateTabEvents(sessionId, {
        workspacePath: options?.workspacePath || existingTab?.metadata?.agentProfileWorkspace,
        fallbackToChatHistory: true,
      })
      assertChatIdentityCurrent(identity)
      applySessionStatus(tabId, runtime)
      const eventCount = chatStore.getTabEvents(sessionId).length
      console.log(`${TAG} [${src}] Hydrated ${eventCount} events`)
    }
  } catch (err) {
    assertChatIdentityCurrent(identity)
    if (isNotFoundError(err) && existingEventCount > 0) {
      console.log(`${TAG} [${src}] Session ${sessionId} was not found; keeping locally restored events`)
      applySessionStatus(tabId, {
        status: 'completed',
        hasRunningBackgroundAgents: false,
        isSyntheticTurn: false,
        canSteer: false,
      })
    } else {
      console.error(`${TAG} [${src}] Failed to sync runtime state for ${sessionId}:`, err)
    }
  }

  console.log(`${TAG} [${src}] Done session=${sessionId} tab=${tabId}`)
  return tabId
}

function isNotFoundError(error: unknown): boolean {
  // A removed sign-in says nothing about the chat: it is not an empty one (#7033).
  return axios.isAxiosError(error) && error.response?.status === 404 && error.response.data?.reason !== 'connection_removed'
}


// appendTimelineAndApplyConfirmations lands a timeline window and consumes
// its durability receipts in one ordering: rows first, verdicts second,
// against the merged store. The synchronous append keeps row visibility
// immediate so a receipt in this same window matches a row it arrived
// with — the live path and restore share this helper rather than
// maintaining two ingestion orderings. Verdicts apply via patchTabEvents
// so micro-batched events from the same window still flush afterwards.
export function appendTimelineAndApplyConfirmations(sessionId: string, timelineEvents: PollingEvent[], confirmations: LiveInputConfirmationUpdate[]) {
  const chatStore = useChatStore.getState()
  if (timelineEvents.length > 0) chatStore._addTabEventsImmediate(sessionId, timelineEvents)
  if (confirmations.length === 0) return
  // patchTabEvents, not get+set: setTabEvents clears the micro-batch
  // buffer, dropping tool events that arrived in this same window.
  chatStore.patchTabEvents(sessionId, events => applyLiveInputConfirmations(events, confirmations))
}

// appendRestoredLiveTail appends a raw live-tail window the same way the live
// path ingests it: durability receipts never enter the timeline and upgrade
// the merged rows they name. A receipt-only window appends nothing. Without
// receipts the call stays on the micro-batched path exactly as before.
export function appendRestoredLiveTail(sessionId: string, incoming: ReadonlyArray<PollingEvent>) {
  const chatStore = useChatStore.getState()
  const { timelineEvents, confirmations } = splitLiveInputConfirmations(incoming)
  if (confirmations.length === 0) {
    if (timelineEvents.length > 0) chatStore.addTabEvents(sessionId, timelineEvents)
    return
  }
  if (timelineEvents.length > 0) chatStore._addTabEventsImmediate(sessionId, timelineEvents)
  // Rows carry their own identity (client_message_id / message_id), so the
  // shared append+apply consumes this window's receipts directly.
  appendTimelineAndApplyConfirmations(sessionId, [], confirmations)
}

/**
 * An interactive chat tab: not a read-only, scheduled/bot-observed or
 * execution tab. Only these restore through the compact view.
 */
export function isInteractiveChatSession(sessionId: string): boolean {
  const tab = Object.values(useChatStore.getState().chatTabs ?? {}).find(candidate => candidate.sessionId === sessionId)
  const metadata = tab?.metadata
  return Boolean(tab) && !metadata?.isViewOnly && !metadata?.isExecutionRun && !metadata?.isBotRun
}

/** Load the canonical, bounded chat page from SQLite. */
export async function hydrateTabEvents(
  sessionId: string,
  options: Parameters<typeof loadTabEvents>[1] = {},
): Promise<RuntimeSessionState> {
  const identity = captureChatIdentity()
  const requestKey = `${identity}:${sessionId}`
  const observed = Object.values(useChatStore.getState().chatTabs).find(tab => tab.sessionId === sessionId && tab.metadata?.agentProfileTabCanWrite === false)
  const started = performance.now()
  const logLoad = (outcome:string) => {
    if (observed) console.info('[TEAM_VIEW]', {event:'load',session:sessionId,project:observed.metadata?.agentProfileProjectId,outcome,ms:Math.round(performance.now()-started)})
  }
  logLoad('started')
  const pending = loadTabEvents(sessionId, options)
  const version = hydrateRequestVersions.get(requestKey)
  let result:RuntimeSessionState
  try { result = await pending } catch(error) { logLoad('failed'); throw error }
  logLoad('loaded')
  assertChatIdentityCurrent(identity)
  // A failed or superseded request is not proof that this chat is empty.
  if (hydrateRequestVersions.get(requestKey) === version) {
    useChatStore.getState().markTabHistoryLoaded(sessionId)
  }
  return result
}

// A compact page omits older turn details; omission is not deletion. Retain
// already-rendered steps only before a matching durable row. Edit and resend
// truncates the journal suffix without reusing its sequence numbers, so rows
// after the last shared row still get replaced by the authoritative page.
function keepLoadedCompactSteps(page: PollingEvent[], cached: PollingEvent[], oldest: number): PollingEvent[] {
  const idsAtSequence = new Map(page.map(event => [event.sequence, event.id]))
  let confirmedThrough = oldest
  for (const event of cached) {
    if (event.id && event.sequence && idsAtSequence.get(event.sequence) === event.id) {
      confirmedThrough = Math.max(confirmedThrough, event.sequence)
    }
  }
  const steps = cached.filter(event => event.sequence && event.sequence >= oldest &&
    event.sequence < confirmedThrough && !idsAtSequence.has(event.sequence) &&
    (event.type === 'tool_call_start' || event.type === 'tool_call_end' || event.type === 'tool_call_error' ||
      event.type === 'conversation_thinking' || event.type === 'coding_agent_native_activity'))
  return steps.length
    ? [...page, ...steps].sort((a, b) => (a.sequence ?? Infinity) - (b.sequence ?? Infinity))
    : page
}

async function loadTabEvents(
  sessionId: string,
  options: {
    workspacePath?: string
    fallbackToChatHistory?: boolean
    // Kept for callers that explicitly request history. Durable history is
    // now the default for every session, so this no longer changes behavior.
    preferChatHistory?: boolean
    // Restore the bounded, formatted UI trace for every retained chat. It
    // supplies tool calls that structured provider history represents only as
    // function markers; raw terminal frames are never requested.
    includeUiEvents?: boolean
    // Compact restore: the latest turn complete, older turns as messages only.
    // Defaults to on for an interactive chat tab and off for everything else
    // (read-only / scheduled / bot / execution tabs, terminal views, which
    // keep the full durable page). Pass false to force the full page.
    compact?: boolean
    // Force a full tail-page reload even for warm paired-mac sessions.
    forceFullHydrate?: boolean
  } = {},
): Promise<RuntimeSessionState> {
  const identity = captureChatIdentity()
  const chatStore = useChatStore.getState()
  const compact = options.compact ?? isInteractiveChatSession(sessionId)
  const eventsAtStart = chatStore.getTabEvents(sessionId)
  const startingIDs = new Set(eventsAtStart.map(event => event.id).filter(Boolean))
  const requestKey = `${identity}:${sessionId}`
  const requestVersion = (hydrateRequestVersions.get(requestKey) || 0) + 1
  hydrateRequestVersions.set(requestKey, requestVersion)

  // Warm paired-mac sessions already hold a durable transcript and forward
  // cursor: resume incrementally via since=<cursor> instead of re-fetching a
  // full 40-row sync_native_transcript page over the relay tunnel (#6319).
  if (sessionId.startsWith('paired-mac-') && !options.forceFullHydrate && eventsAtStart.length > 0) {
    const resumeCursor = durableStreamStartCursor(chatStore.getTabLastEventIndex(sessionId), eventsAtStart)
    if (resumeCursor > 0) {
      const started = performance.now()
      const runtime = await agentApi.getSessionEvents(sessionId, resumeCursor, {
        durableChat: true,
        workspacePath: options.workspacePath,
      })
      assertChatIdentityCurrent(identity)
      if (hydrateRequestVersions.get(requestKey) !== requestVersion) {
        return {
          status: runtime.session_status || '',
          hasRunningBackgroundAgents: runtime.has_running_background_agents,
          isSyntheticTurn: runtime.is_synthetic_turn,
          canSteer: runtime.can_steer,
        }
      }
      if (runtime.runtime_state) {
        useChatStore.getState().setSessionRuntimeState(sessionId, runtime.runtime_state)
      }
      const added = runtime.events?.length ?? 0
      if (added > 0) {
        appendRestoredLiveTail(sessionId, runtime.events)
      }
      const cursor = runtime.latest_sequence ?? runtime.last_processed_index
      if (cursor !== undefined) {
        useChatStore.getState().setTabLastEventIndex(sessionId, cursor)
      }
      console.info(`${TAG} [PAIRED_MAC_EVENTS] mode=cursor_resume session=${sessionId} since=${resumeCursor} events=${added} ms=${Math.round(performance.now() - started)}`)
      return {
        status: runtime.session_status || '',
        hasRunningBackgroundAgents: runtime.has_running_background_agents,
        isSyntheticTurn: runtime.is_synthetic_turn,
        canSteer: runtime.can_steer,
      }
    }
  }
  let response: Awaited<ReturnType<typeof agentApi.getRecentChatEvents>>
  try {
    response = await (compact
      ? agentApi.getRecentChatEvents(sessionId, options.workspacePath, true)
      : agentApi.getRecentChatEvents(sessionId, options.workspacePath))
  } catch (error) {
    // An observed teammate/co-owner chat returns 200 with an empty page when it
    // simply has no messages yet. A 404 on that read is an actual failure (wrong
    // server, missing session, or denied access) and must surface Retry instead
    // of looking like an empty transcript (#8602).
    const observedPeerTab = Object.values(useChatStore.getState().chatTabs).some(
      tab => tab.sessionId === sessionId && tab.metadata?.agentProfileTabCanWrite === false,
    )
    if (!isNotFoundError(error) || observedPeerTab) throw error
    // A chat that never received a message has no journal rows. That is an
    // empty conversation, not a failed restore: surfacing it as an error kept
    // callers on "Loading conversation…" until their give-up timers fired.
    assertChatIdentityCurrent(identity)
    chatStore.setTabHasMoreOlderEvents(sessionId, false)
    chatStore.setTabHistoryPagination(sessionId, null)
    return {
      status: 'inactive',
      hasRunningBackgroundAgents: false,
      isSyntheticTurn: false,
      canSteer: false,
      restoredEvents: chatStore.getTabEvents(sessionId),
    }
  }
  assertChatIdentityCurrent(identity)
  if (hydrateRequestVersions.get(requestKey) !== requestVersion) {
    return {
      status: response.session_status || '',
      hasRunningBackgroundAgents: response.has_running_background_agents,
      isSyntheticTurn: response.is_synthetic_turn,
      canSteer: response.can_steer,
    }
  }
  if (response.runtime_state) {
    useChatStore.getState().setSessionRuntimeState(sessionId, response.runtime_state)
  }
  const currentStore = useChatStore.getState()
  const eventsNow = currentStore.getTabEvents(sessionId)
  const goalSnapshotSequence = response.native_goal_snapshot?.sequence
  const concurrentEvents = eventsNow.filter(event => event.id && !startingIDs.has(event.id) && !(
    event.type === 'native_goal_updated' && typeof goalSnapshotSequence === 'number' &&
    typeof event.sequence === 'number' && event.sequence <= goalSnapshotSequence
  ))
  const previousPagination = currentStore.tabHistoryPagination?.[sessionId]
  const previousHasMore = currentStore.tabHasMoreOlderEvents?.[sessionId]
  const oldestSequence = response.oldest_sequence
  // Refresh the authoritative tail without throwing away older durable rows
  // already loaded in this browser. Navigation is not a fresh conversation.
  const olderLoaded = oldestSequence
    ? eventsNow.filter(event => typeof event.sequence === 'number' && event.sequence > 0 && event.sequence < oldestSequence)
    : []
  const page = compact && oldestSequence && eventsNow.length > 0
    ? keepLoadedCompactSteps(response.events, eventsNow, oldestSequence)
    : response.events
  // A provisional bubble survives only until its durable row is on the page or in olderLoaded,
  // or until an idle restore proves a stale confirmed provisional is no longer queued (#5326).
  const pendingClientIds = new Set(
    (response.pending_messages ?? [])
      .map(message => message.client_message_id?.trim() || '')
      .filter(Boolean),
  )
  const normalizedStatus = (response.session_status || '').trim().toLowerCase()
  const sessionIdle = normalizedStatus !== 'running' && normalizedStatus !== 'starting'
  const restored = [
    ...olderLoaded,
    ...keepUnechoedProvisionals(page, eventsNow, olderLoaded, { sessionIdle, pendingClientIds }),
  ]

  if (response.native_goal_snapshot) {
    // Projection is not a page row: do not let an old goal's journal sequence
    // rewind history pagination. Concurrent live events are appended below.
    restored.push({ ...response.native_goal_snapshot, id: `native-goal-snapshot:${sessionId}`, sequence: undefined })
  }
  restored.push(...pendingQueuedProvisionals(response.pending_messages, restored, sessionId))
  // Reopening an already populated chat is a refresh, not a new transcript.
  // Compare the contents, not just IDs or the cursor: the journal can update
  // an existing row (for example a message's delivery state).
  const nextEvents = replaceEqualDeep(eventsNow, resolveLiveInputConfirmations(restored))
  if (nextEvents !== eventsNow) chatStore.setTabEvents(sessionId, nextEvents)
  if (concurrentEvents.length > 0) appendRestoredLiveTail(sessionId, concurrentEvents)
  const cursor = response.latest_sequence ?? response.last_processed_index
  if (cursor !== undefined) chatStore.setTabLastEventIndex(sessionId, cursor)
  // Keep the cursor with the rows it describes. The working-set memory limit
  // may still trim history; in that case expose paging from the retained edge.
  const retainedSequences = olderLoaded.length
    ? chatStore.getTabEvents(sessionId).map(event => event.sequence).filter((sequence): sequence is number => typeof sequence === 'number' && sequence > 0)
    : []
  const retainedOldest = retainedSequences.length ? Math.min(...retainedSequences) : oldestSequence
  const loadedOldest = olderLoaded.length ? Math.min(...olderLoaded.map(event => event.sequence!)) : oldestSequence
  const trimmed = Boolean(loadedOldest && retainedOldest && retainedOldest > loadedOldest)
  const hasMore = olderLoaded.length
    ? trimmed || (previousHasMore ?? response.has_more)
    : response.has_more
  const nextOffset = olderLoaded.length && !trimmed && previousPagination?.hasMore
    ? previousPagination.nextOffset
    : retainedOldest
  chatStore.setTabHasMoreOlderEvents(sessionId, hasMore)
  chatStore.setTabHistoryPagination(sessionId, hasMore && nextOffset
    ? { hasMore: true, nextOffset, ...(compact ? { compact: true } : {}) }
    : null)

  return {
    status: response.session_status || '',
    hasRunningBackgroundAgents: response.has_running_background_agents,
    isSyntheticTurn: response.is_synthetic_turn,
    canSteer: response.can_steer,
    restoredEvents: restored,
  }
}
