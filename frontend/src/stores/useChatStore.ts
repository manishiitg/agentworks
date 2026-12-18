import { carryWorkTabPins } from './workTabPins'
import { getChatAccessNotice } from '../services/chatAccess'
import { remoteSessionConnection, setRemoteSessionProjectLookup } from '../utils/remoteSessions'
import { randomUUID } from '../utils/randomUUID'
import { getWorkspaceScopedStorageKey } from './useWorkspaceConnectionStore'
import { captureChatIdentity, isChatIdentityCurrent, assertChatIdentityCurrent, invalidateChatIdentity, getAccountChatStorageKey, readPersistedChatOwner } from '../utils/chatIdentity'
import { sessionStreamingState } from '../utils/sessionStreamingState'
import { create } from 'zustand'
import { persist } from 'zustand/middleware'
import { replaceEqualDeep } from '@tanstack/react-query'
import type { PollingEvent, ExtendedLLMConfiguration, SessionStatusResponse, ActiveSessionInfo, RuntimeSnapshot, SSEEventMessage, SSEStatusMessage, WorkflowScheduleSummary } from '../services/api-types'
import { SSEConnection } from '../services/sse'
import { reportClientEvent } from '../services/clientEvents'
import type { SSEMessageState } from '../../shared/session/sse'
import { shouldShowEventByMode } from '../components/events/eventModeUtils'
import type { StoreActions } from './types'
import type { FileContextItem } from './types'
import type { WorkflowPhase } from '../constants/workflow'
import { useAppStore } from './useAppStore'
import { agentApi } from '../services/api'
import { useMCPStore } from './useMCPStore'
import { useLLMStore } from './useLLMStore'
import { MAX_EVENTS_TO_PROCESS, CLEANUP_THRESHOLD } from '../constants/events'
import { logger } from '../utils/logger'
import { retainEventsWithinCap } from '../utils/eventRetention'
import { appendStreamingText, looksLikeTerminalScreenText, splitStreamingStatusAndText } from '../utils/streamingStatus'
import { coalesceThinkingDeltas } from '../utils/thinkingDeltas'
import { notifyReviewThreadsChanged } from '../utils/reviewThreadSignals'

/**
 * Per-chunk metadata carried by streaming_chunk events. `source` is the
 * backend's authoritative classification (transcript | content | terminal) and
 * is preferred over the looksLikeTerminalScreenText heuristic whenever present —
 * the field exists precisely so a no-terminal UI does not have to guess.
 */
export interface StreamingChunkMeta {
  isDelta?: boolean
  source?: string
  chatUIStreamMode?: string
}

/** True when the backend positively identifies this chunk as a raw pane frame. */
const isTerminalSourceChunk = (meta?: StreamingChunkMeta): boolean =>
  typeof meta?.source === 'string' && meta.source.trim().toLowerCase() === 'terminal'
import { createHydrationGate, HydrationBackstopError, type HydrationGateSnapshot } from '../utils/hydrationGate'
import { createBufferedPersistStorage } from '../utils/bufferedPersistStorage'
import { retainEventInSessionWorkingSet } from '../utils/sessionEventWorkingSet'
import { autoNotificationDedupKey } from '../utils/internalChatEvents'
import { durableStreamStartCursor } from '../utils/forwardCursor'
import { markViewSwitchStart, noteViewSwitchActivation } from '../utils/chatDeliveryTelemetry'
import { reconcileDurableUserEchoes } from '../utils/clientMessageIdentity'
import { intermediateUpdateFromTranscriptChunk, isTranscriptChunkUpdate, normalizeTranscriptChunkEvents } from '../utils/transcriptChunkUpdates'
import { liveToolOutputCallID } from '../utils/terminalEventTranscript'

// Active sessions cache TTL (30 seconds - shorter than polling interval to allow force refresh)
const ACTIVE_SESSIONS_CACHE_TTL = 30000
const STALE_STREAMING_GRACE_MS = 10000

// getActiveSessions(true) is called from many independent places (composer
// busy-transition effect, GlobalActivityMonitor's 5s tick, several ChatArea
// turn-lifecycle points) with no coordination between them. Without this
// guard, two calls close together fire two independent HTTP requests that
// can resolve out of order -- and since each resolution unconditionally
// re-runs reconcileSessionTabStreamingState against whatever payload IT got,
// a response that started later but arrives first, followed shortly by one
// that started earlier but arrives second, flips isStreaming back and forth
// on every such pair. Confirmed live: the composer spinner's state genuinely
// oscillating true/false within single-digit milliseconds, not merely
// re-rendering, with paired "cleared stale streaming state" / "marked ...
// streaming to match a backend-active session" log lines from opposite
// reconciliation branches firing back-to-back for the same tab. Sharing one
// in-flight promise across concurrent callers makes at most one request (and
// therefore one reconciliation pass) outstanding at a time.
let pendingActiveSessionsFetch: Promise<ActiveSessionInfo[]> | null = null
let eventPollInFlight = false

// This gate must exist before Zustand creates the persisted store. Browser
// localStorage hydration can finish synchronously during create(), so the
// callback cannot safely touch useChatStore or module bindings declared later.
const CHAT_STORE_HYDRATION_BACKSTOP_MS = 10_000
const chatStoreHydrationGate = createHydrationGate({
  backstopMs: CHAT_STORE_HYDRATION_BACKSTOP_MS,
  backstopMessage: `Chat-store hydration did not finish within ${CHAT_STORE_HYDRATION_BACKSTOP_MS}ms`,
})
let chatStoreHydrationBackstopReported = false

// Streaming inactivity auto-clear timers (per sessionId)
// When no new chunk arrives for STREAMING_INACTIVITY_MS, streaming text is auto-cleared,
// unless the turn is still running (see sessionTurnRunning).
const _streamingInactivityTimers: Record<string, ReturnType<typeof setTimeout>> = {}
const _executionStreamingInactivityTimers: Record<string, ReturnType<typeof setTimeout>> = {}
const STREAMING_INACTIVITY_MS = 60000

// A long tool call is a silent stretch of a turn that is still running: clearing the streamed text
// then made the reply vanish and jump back in when the turn ended. Only an idle session is cleared.
function sessionTurnRunning(sessionId: string): boolean {
  return Object.values(useChatStore.getState().chatTabs).some(tab => tab.sessionId === sessionId && tab.isStreaming)
}

function armStreamingInactivityClear(sessionId: string) {
  if (_streamingInactivityTimers[sessionId]) clearTimeout(_streamingInactivityTimers[sessionId])
  _streamingInactivityTimers[sessionId] = setTimeout(() => {
    delete _streamingInactivityTimers[sessionId]
    if (sessionTurnRunning(sessionId)) {
      armStreamingInactivityClear(sessionId)
      return
    }
    if (useChatStore.getState().streamingText[sessionId]) {
      useChatStore.getState().clearStreamingText(sessionId)
    }
  }, STREAMING_INACTIVITY_MS)
}

// Per-mode event counts type — kept for backwards compat with persisted state
export type PerModeEventCounts = { micro: number }
// `tree` remains only so persisted state and older callers deserialize safely;
// normalizeEventViewMode always migrates it to the formatted product surface.
export type EventViewMode = 'formatted' | 'terminal' | 'tree'

export type ExecutionStreamingActivity = {
  sessionId: string
  executionId: string
  text: string
  status?: string
  lastChunkIndex: number
  updatedAt: number
}

export function normalizeEventViewMode(viewMode?: string | null): EventViewMode {
  // Chat is the sole app view; discard saved terminal/tree preferences.
  void viewMode
  return 'formatted'
}

type ScriptedExecutionData = {
  step_id?: string
  fix_iteration?: number
}

const getScriptedExecutionData = (event: PollingEvent): ScriptedExecutionData | undefined => {
  if (event.type !== 'learn_code_script_execution') return undefined
  const wrapper = event.data as { data?: ScriptedExecutionData } | undefined
  return wrapper?.data || event.data as ScriptedExecutionData | undefined
}

// Helper to compute visible event counts (full recomputation — use sparingly)
const computePerModeCounts = (events: PollingEvent[]): PerModeEventCounts => {
  return {
    micro: events.filter(e => e.type && shouldShowEventByMode(e.type)).length,
  }
}

// Incremental helper: count only new events and add to existing counts
const incrementPerModeCounts = (
  existing: PerModeEventCounts,
  newEvents: PollingEvent[]
): PerModeEventCounts => {
  let microDelta = 0
  for (const e of newEvents) {
    if (e.type && shouldShowEventByMode(e.type)) microDelta++
  }
  return {
    micro: existing.micro + microDelta,
  }
}
// Event memory management constants - use shared constants
const MAX_EVENTS = MAX_EVENTS_TO_PROCESS
export const MAX_RETAINED_EVENT_TEXT_CHARS = 120_000
const MAX_COMPLETED_STREAMING_TEXT_CHARS = 60_000
// Cap the number, total events, and estimated text chars of idle background sessions that
// keep full tabEvents in RAM. Active, streaming, SSE-connected, or provisional sessions are
// always pinned (#8288, #8690).
export const MAX_RETAINED_INACTIVE_SESSIONS = 8
export const MAX_RETAINED_INACTIVE_EVENTS = 2_500
export const MAX_RETAINED_INACTIVE_TEXT_CHARS = 8_000_000
const ADD_EVENTS_EVICT_THROTTLE_MS = 5_000
const RETAINED_EVENT_LARGE_TEXT_FIELDS = [
  'content',
  'result',
  'output',
  'tool_output',
  'stdout',
  'stderr',
  'diff',
  'text',
] as const

// Monotonic last-access order and cached char estimates for LRU/budget eviction of inactive sessions.
const sessionLastAccessedAt = new Map<string, number>()
const sessionEstimatedTextChars = new Map<string, number>()
let sessionAccessSeq = 0
let lastAddEventsEvictionCheckAt = 0

function touchSessionAccess(sessionId: string | null | undefined): void {
  if (!sessionId) return
  sessionLastAccessedAt.set(sessionId, ++sessionAccessSeq)
}

function estimateEventTextChars(event: PollingEvent): number {
  let chars = 256
  const agentEvent = event.data as { data?: Record<string, unknown> } | undefined
  const payload = agentEvent?.data
  if (!payload || typeof payload !== 'object') return chars
  for (const field of RETAINED_EVENT_LARGE_TEXT_FIELDS) {
    const value = payload[field]
    if (typeof value === 'string') chars += value.length
  }
  if (typeof payload.arguments === 'string') chars += payload.arguments.length
  if (typeof payload.tool_input === 'string') chars += payload.tool_input.length
  return chars
}

function estimateSessionEventsChars(events: readonly PollingEvent[] | undefined): number {
  if (!events || events.length === 0) return 0
  let total = 0
  for (const event of events) total += estimateEventTextChars(event)
  return total
}

function getSessionEstimatedChars(
  sessionId: string,
  events: readonly PollingEvent[] | undefined,
  completedStreaming?: string,
  terminalText?: string,
): number {
  let eventChars = sessionEstimatedTextChars.get(sessionId)
  if (eventChars === undefined) {
    eventChars = estimateSessionEventsChars(events)
    if (events && events.length > 0) sessionEstimatedTextChars.set(sessionId, eventChars)
  }
  return eventChars + (completedStreaming?.length ?? 0) + (terminalText?.length ?? 0)
}

function isProvisionalSessionEvent(event: PollingEvent): boolean {
  const outer = event.data as { data?: { metadata?: { provisional?: unknown } } } | undefined
  return outer?.data?.metadata?.provisional === true
}

const truncateRetainedText = (value: string, fieldName: string): string => {
  if (value.length <= MAX_RETAINED_EVENT_TEXT_CHARS) return value

  const headChars = Math.floor(MAX_RETAINED_EVENT_TEXT_CHARS * 0.6)
  const tailChars = MAX_RETAINED_EVENT_TEXT_CHARS - headChars
  const omitted = value.length - MAX_RETAINED_EVENT_TEXT_CHARS
  return `${value.slice(0, headChars)}\n\n[Truncated ${omitted.toLocaleString()} chars from ${fieldName} to keep the UI responsive. Load older events or inspect backend logs for the full payload.]\n\n${value.slice(-tailChars)}`
}

const trimLargeRetainedEventFields = (event: PollingEvent): PollingEvent => {
  const agentEvent = event.data as { data?: Record<string, unknown> } | undefined
  const payload = agentEvent?.data
  if (!payload || typeof payload !== 'object') return event

  const updates: Record<string, string> = {}
  for (const field of RETAINED_EVENT_LARGE_TEXT_FIELDS) {
    const value = payload[field]
    if (typeof value === 'string' && value.length > MAX_RETAINED_EVENT_TEXT_CHARS) {
      updates[field] = truncateRetainedText(value, field)
    }
  }

  if (Object.keys(updates).length === 0) return event

  return {
    ...event,
    data: {
      ...agentEvent,
      data: {
        ...payload,
        ...updates,
        metadata: {
          ...((payload.metadata && typeof payload.metadata === 'object') ? payload.metadata as Record<string, unknown> : {}),
          frontend_retained_payload_truncated: true,
        },
      },
    },
  }
}

const trimLargeRetainedEvents = (events: PollingEvent[]): PollingEvent[] => {
  return events.map(trimLargeRetainedEventFields)
}

const capCompletedStreamingText = (value: string): string => {
  if (value.length <= MAX_COMPLETED_STREAMING_TEXT_CHARS) return value
  const omitted = value.length - MAX_COMPLETED_STREAMING_TEXT_CHARS
  return `[Trimmed ${omitted.toLocaleString()} chars of older streaming text to keep the UI responsive.]\n\n${value.slice(-MAX_COMPLETED_STREAMING_TEXT_CHARS)}`
}

// Persistent event ID index — avoids O(n) Set rebuild on every addTabEvents call.
// Lives outside zustand state so mutating it doesn't trigger re-renders.
const tabEventIdSets = new Map<string, Set<string>>()

// Per-session set of auto-notification identities already in the timeline.
// The live transport can surface one steered [AUTO-NOTIFICATION] completion as
// several distinct-ID user_message events within the session window; the ID
// index above cannot catch those, so they each drew their own duplicate
// "Automation update" row. Keyed by content (autoNotificationDedupKey), which
// is idempotent for a status card and distinct across real re-runs. Shares
// tabEventIdSets' lifecycle: rebuilt on setTabEvents, deleted on clear/close.
const tabAutoNotificationKeys = new Map<string, Set<string>>()

function collectAutoNotificationKeys(events: PollingEvent[]): Set<string> {
  const keys = new Set<string>()
  for (const event of events) {
    const key = autoNotificationDedupKey(event)
    if (key) keys.add(key)
  }
  return keys
}

// --- Micro-batching for addTabEvents ---
// Instead of updating zustand state on every SSE event (10-50/sec),
// buffer events and flush at most every BATCH_INTERVAL_MS.
// This reduces render cascades (ChatArea → EventHierarchy) by ~10-50x.
const BATCH_INTERVAL_MS = 200 // 200ms for the active session — keeps UI responsive
const BACKGROUND_BATCH_INTERVAL_MS = 1000 // 1s for background sessions — only badge count needs updating
const _eventBatchBuffers = new Map<string, PollingEvent[]>()
const _eventBatchTimers = new Map<string, ReturnType<typeof setTimeout>>()

function _flushEventBatch(sessionId: string) {
  _eventBatchTimers.delete(sessionId)
  const buffer = _eventBatchBuffers.get(sessionId)
  if (!buffer || buffer.length === 0) return
  _eventBatchBuffers.delete(sessionId)
  useChatStore.getState()._addTabEventsImmediate(sessionId, buffer)
  notifyReviewThreadsChanged(sessionId, buffer)
}

function clearPendingEventBatch(sessionId: string) {
  const timer = _eventBatchTimers.get(sessionId)
  if (timer) clearTimeout(timer)
  _eventBatchTimers.delete(sessionId)
  _eventBatchBuffers.delete(sessionId)
}

/** Sent when the server says a chat's saved model changed (its "Next reply: A → B" line), so the chat box re-reads it. */
export const chatModelChangedEvent = 'agentworks:chat-model-changed'

function addTabEventsBatched(sessionId: string, events: PollingEvent[]) {
  // A model changed by a tool or another agent: the chat box's model comes from the server's per-chat list, which
  // otherwise refreshes only on window focus, so it kept showing the old model (owner, 5 Dec).
  if (typeof window !== 'undefined' && events.some(e => e.type === 'chat_model_changed')) window.dispatchEvent(new CustomEvent(chatModelChangedEvent, { detail: { sessionId } }))
  // Check if any event is "important" (completion, error, human feedback) — flush immediately
  const hasImportant = events.some(e => {
    const t = e.type
    return t === 'unified_completion' || t === 'conversation_end' || t === 'llm_generation_end' ||
      t === 'agent_error' || t === 'conversation_error' ||
      t === 'orchestrator_agent_error' || t === 'workflow_error' ||
      t === 'request_human_feedback' || t === 'blocking_human_feedback' ||
      t === 'plan_approval' || t === 'pre_validation_completed' ||
      t === 'batch_execution_canceled' || t === 'context_cancelled' ||
      t === 'orchestrator_end' || t === 'agent_end' ||
      t === 'user_message' || t === 'conversation_resumed'
  })

  const existing = _eventBatchBuffers.get(sessionId)
  if (existing) {
    existing.push(...events)
  } else {
    _eventBatchBuffers.set(sessionId, [...events])
  }

  if (hasImportant) {
    // Flush immediately for important events regardless of active/background
    const timer = _eventBatchTimers.get(sessionId)
    if (timer) clearTimeout(timer)
    _flushEventBatch(sessionId)
  } else if (!_eventBatchTimers.has(sessionId)) {
    // Use slower flush for background sessions — they only need badge count updates
    const state = useChatStore.getState()
    const activeSessionId = state.activeTabId ? state.chatTabs[state.activeTabId]?.sessionId : null
    const interval = sessionId === activeSessionId ? BATCH_INTERVAL_MS : BACKGROUND_BATCH_INTERVAL_MS
    _eventBatchTimers.set(sessionId, setTimeout(() => _flushEventBatch(sessionId), interval))
  }
}

// Tab session status type
export interface TabSessionStatus {
  status: string | null
  agentMode: string | null
  lastActivity: string | null
}

// Tab-specific configuration (all settings that should be per-tab)
export interface ChatTabConfig {
  /** Auto-notification IDs already placed in this conversation’s durable message queue. */
  mcpOAuthNotificationIDs?: string[]
  conversationAcknowledged?: boolean
  pendingCommand?: string // Product command chip; inputText holds just its arguments.
  inlineSkillName?: string
  requestedSkillId?: string  // One explicit native skill in this draft, not a Crew attachment
  planMode?: boolean  // The Plan switch (#3699): each message plans first in the program's own plan mode
  planAwaitingStart?: boolean  // A Codex/Cursor plan reply is waiting for "Start the work"
  goalMode?: boolean  // The Goal mode (#4604): the next message is sent as the coding app's own /goal
  composerRevision?: number  // Store-owned revision survives composer remounts
  inputText: string  // Chat input text
  useCodeExecutionMode: boolean  // Code execution mode toggle
  selectedServers: string[]  // Selected MCP servers
  selectedSkills: string[]  // Selected skills to include in chat
  llmConfig: ExtendedLLMConfiguration  // LLM configuration (provider, model, etc.)
  fileContext: FileContextItem[]  // Files/folders in context
  browserMode?: 'none' | 'extension' | 'headless' | 'cdp'  // Browser choice; absent uses the server default
  enableBrowserAccess?: boolean  // Enable/disable browser automation tool (auto-enables workspace when true)
  useCdp?: boolean  // Whether CDP mode is enabled (connect to local Chrome)
  cdpPort?: number  // CDP port (default 9222)
  workflowContext: Array<{
    presetId: string
    label: string
    workspacePath: string
    target?: string
    projectId?: string
    projectName?: string
    agentId?: string
  }>  // Projects, workflows, or agents selected via # in chat input
  restoredConversationPath?: string  // Durable conversation file for UI-restored tabs
  restoredConversationSummary?: string  // Compact recent context from a restored workflow-builder conversation
  restoredConversationTitle?: string  // Display title for pending resumed conversation
  restoredConversationWorkshopModeLabel?: string  // Builder/Optimizer/Run label for pending resumed workflow conversation
  restoredConversationRuntimeLabel?: string  // Provider/model display for pending resumed conversation
  restoredConversationNativeResume?: boolean  // Whether restore should use the CLI path instead of visible file-context fallback
  queuedMessages: string[]  // Queue of messages to send one by one when chat completes
  pendingSubmission?: { id: string; message: string; sessionId: string; targetTabId?: string; status?: 'pending' | 'uncertain'; deliveryMode?: 'steer' | 'queue' }
  queuedSubmission?: { id: string; messages: string[]; sessionId: string; queueIndex?: number; queuePrefix?: string[]; accepted?: boolean }
  queueError?: string
  isQueueProcessing?: boolean  // Lock to prevent multiple ChatArea instances from double-processing the queue
  autoRun?: boolean  // Automatically run the chat when tab is loaded
}

const stripRestoreOnlyTabConfig = (config: ChatTabConfig): ChatTabConfig => {
  const nextConfig: ChatTabConfig = { ...config }
  delete nextConfig.conversationAcknowledged
  delete nextConfig.pendingSubmission
  delete nextConfig.queuedSubmission
  delete nextConfig.queueError
  nextConfig.queuedMessages = []
  nextConfig.isQueueProcessing = false
  const restoredPath = nextConfig.restoredConversationPath?.trim()
  if (restoredPath) {
    nextConfig.fileContext = (nextConfig.fileContext || []).filter(item => item.path !== restoredPath)
  }
  delete nextConfig.restoredConversationPath
  delete nextConfig.restoredConversationSummary
  delete nextConfig.restoredConversationTitle
  delete nextConfig.restoredConversationWorkshopModeLabel
  delete nextConfig.restoredConversationRuntimeLabel
  delete nextConfig.restoredConversationNativeResume
  return nextConfig
}

const persistDurableTabConfig = (config: ChatTabConfig): ChatTabConfig => ({ ...config, isQueueProcessing: false })

// Generalized ChatTab interface (works for multi-agent and workflow modes)
export interface ChatTab {
  tabId: string  // Unique ID: `chat_${timestamp}` or `phase_${phaseId}_${timestamp}`
  name: string  // Display name (e.g., "Chat 1", "Planning", "Execution")
  sessionId: string | null  // Chat session ID if exists
  isStreaming: boolean  // Whether this tab's execution is currently running
  lastStreamingStartedAt?: number  // Timestamp for the current/last foreground turn
  isCompleted: boolean  // Whether this tab's execution has completed
  hasUnreadCompletion?: boolean  // Finished while another tab was selected; cleared when opened
  hasRunningBgAgents: boolean  // Whether background agents are still running for this session
  isSyntheticTurn: boolean  // Whether current running turn is an auto-notification that should not queue user input
  canSteer: boolean  // Whether the backend currently has a live agent that can accept steer injection
  hideToolCalls: boolean  // Whether to hide tool_call_start/end events in this tab
  viewMode: EventViewMode
  config: ChatTabConfig  // Tab-specific configuration
  createdAt: number  // Timestamp for ordering
  lastAccessedAt?: number  // Timestamp for MRU switchers
  lastViewedEventCount: number  // @deprecated - use lastViewedEventCounts instead
  lastViewedEventCounts: PerModeEventCounts  // Per-mode event counts for accurate badge calculation
  // Mode-specific metadata
  metadata?: {
    phaseId?: string  // For workflow mode: phase ID
    phaseName?: string  // For workflow mode: phase name
    workshopMode?: 'workshop' | 'run' // Prompt/tool policy pinned to this workflow chat
    mode?: 'workflow' | 'multi-agent'  // Which mode this tab belongs to
    presetQueryId?: string  // For workflow mode: preset query ID (workflow identifier)
    isRestored?: boolean  // True when restored from history (inline history panel or page refresh)
    isRestoringSession?: boolean  // True while session events are being loaded from backend
    isViewOnly?: boolean // True when tab is in view-only mode (e.g. shared session or bot connector)
    stepInspections?: { items: import('../services/api-types').ExecutionInspectionTarget[]; activeId: string | null }
    isExecutionRun?: boolean // Execution diagnostics use JSON history, not the interactive chat journal.
    isAutomationConversation?: boolean // A schedule's own conversation, opened as a chat; closing it only closes the tab.
    isScheduledRun?: boolean // True when tab is observing a scheduled-run session (read-only live view)
    scheduledJobName?: string // Display name of the scheduled job, surfaced in the view-only banner
    isBotRun?: boolean // True when tab is observing a bot-triggered session (read-only live view)
    botPlatform?: string // Display label for the bot platform, e.g. Slack or WhatsApp
    workspaceReturnAt?: number // Ephemeral explicit server return; supersedes automatic latest-chat selection on entry.
    readOnlyRestoredAt?: number // Timestamp for an explicit user-opened Schedule/Bot restore
    viewOnlyWriter?: string // Whose chat a view-only tab shows (another person's thread with a shared agent)
    externalTransport?: boolean // Its page feeds the transcript and sends messages (a shared agent's chat); no server stream
    // Generic product-agent binding. These fields are durable so a project can
    // recover its normal AgentWorks session after a refresh without maintaining
    // a second product-specific conversation store.
    agentProfileId?: string
    agentProfileVersion?: number
    agentProfileWorkspace?: string
    agentProfileFilesPath?: string
    agentProfileProjectId?: string
    agentProfileProjectTitle?: string
    // Permanent product home tab. Sending from it creates a separate chat,
    // matching AgentWorks' Builder -> Chat tab workflow.
    agentProfileBuilder?: boolean
    agentProfileWorkspaceDescription?: string
    // Stable product-domain identity used by the server conversation registry.
    // Singleton products omit it; keyed products use a project/resource id.
    agentProfileConversationKey?: string
    // Project main is a role pointer; the physical conversation key stays fixed.
    agentProfileTabOwnerID?: string
    agentProfileTabOwnerName?: string
    agentProfileTabCanWrite?: boolean
    agentProfileCoOwnerRead?: boolean
    agentProfileIsDefaultAgent?: boolean
    // Where the person put this side tab in the strip, as the server saved it (1 is first; 0/absent = not placed).
    agentProfileTabPosition?: number
    // Pinned side tabs stay on the strip (the server saved it; absent means pinned).
    agentProfileTabPinned?: boolean
    // Server-issued logical conversation identity. This remains stable even
    // if a future runtime migration rotates the underlying agent session.
    agentProfileConversationId?: string
    // Opts a product into the narrow /agent-profiles/{id}/query contract.
    // Kept on the product-owned tab so ChatArea remains product-agnostic.
    agentProfileChatContract?: 'profile-v1'
    // The product user's chosen coding-agent runtime, as one of the profile's
    // declared provider_options ids. Sent as `engine` on every profile query.
    agentProfileConnectionID?: string
    // The provider and account the server recorded for this chat when it was opened: what the chat runs on
    // when the project names no account (Models shows it).
    agentProfileChatLocation?: 'mac'
    /** The tab's agent runs in this online project on the server (#4121); its chat requests go through connection. */
    /** Remote project (online server or SSH machine) this agent tab runs in (#4121, #6730). */
    agentProfileOnlineProject?: { id: string; name: string; connection: string; kind?: 'online' | 'ssh' | 'mac'; machineName?: string; folder?: string; space?: string }
    agentProfileChatProvider?: string
    agentProfileChatConnectionID?: string
    // True only for an explicit caller-owned chat-model registry choice.
    agentProfileChatModelOverride?: boolean
    // Server-rendered compact agent/model name, never used to select a runtime.
    agentProfileChatModelLabel?: string
    /** The server says this chat's model can't be used; the message box asks for another. */
    agentProfileModelUnavailable?: boolean
    agentProfileCanOpenModels?: boolean
    agentProfileEngine?: string
    // A model within that engine's provider (the composer's switcher). Sent as
    // `model_id` on every profile query; empty keeps the option's own model.
    agentProfileModelID?: string
    // A reasoning level from the engine's declared reasoning_efforts (the
    // composer's ReasoningEffortControl). Sent as `reasoning_effort` on every
    // profile query; empty keeps the engine's own default.
    agentProfileReasoningEffort?: string
    // Product-owned MCP selection is isolated from the old global chat
    // default. Existing tabs without this marker are migrated to no servers;
    // right-side Setup marks the project selection explicit.
    agentProfileMCPSelectionInitialized?: boolean
    // A project-level runtime selection changed after this native session was
    // launched. The next message must take the full query path once so the
    // shared runner can relaunch the CLI with the saved provider/model.
    agentProfileRuntimeDirty?: boolean
    userInteractiveContinuation?: boolean // Observed run promoted to an interactive chat without changing session ID
  }
}

// Helper function to get default tab config from current global state
// Uses mode-specific configs for LLM and server selections
const getDefaultTabConfig = (mode: 'workflow' | 'multi-agent' = 'multi-agent'): ChatTabConfig => {
  const mcpStore = useMCPStore?.getState?.()
  const llmStore = useLLMStore?.getState?.()
  const appStore = useAppStore?.getState?.()

  // Get mode-specific server selection (multi-agent uses chat settings)
  const isWorkflowMode = mode === 'workflow'

  const selectedServers = isWorkflowMode
    ? (mcpStore?.workflowSelectedServers || [])
    : (mcpStore?.chatSelectedServers || [])

  // Get mode-specific LLM config (multi-agent uses chat settings)
  const llmConfig = isWorkflowMode
    ? (llmStore?.workflowPrimaryConfig || llmStore?.primaryConfig)
    : (llmStore?.chatPrimaryConfig || llmStore?.primaryConfig)

  return {
    inputText: '',
    // Default to false (simple mode) - user can toggle to true (code exec mode) via ChatInput
    useCodeExecutionMode: false,
    selectedServers,
    workflowContext: [],
    llmConfig: llmConfig || {
      provider: 'codex-cli',
      model_id: 'codex-cli',
    },
    // CRITICAL: Don't copy global chatFileContext - chat tabs should have independent file context
    // Workflow mode uses global chatFileContext, but chat mode uses tab-specific fileContext
    fileContext: [],
    browserMode: appStore?.lastBrowserMode,
    enableBrowserAccess: appStore?.lastBrowserMode === undefined ? undefined : appStore.lastBrowserMode !== 'none',
    selectedSkills: appStore?.lastSelectedSkills ?? [],
    queuedMessages: [],
    autoRun: false,
  }
}

// Helper function to cleanup old events while protecting the latest turn and important history
const cleanupOldEvents = (events: PollingEvent[], sessionId?: string): PollingEvent[] => {
  if (events.length <= MAX_EVENTS) return events
  const { events: retained, latestTurnKept, droppedDiagnosticNative } = retainEventsWithinCap(events, MAX_EVENTS)
  logger.debug(
    'Memory',
    `[EVENT_RETENTION] event=cleanup session=${sessionId || 'unknown'} before=${events.length} after=${retained.length} latest_turn=${latestTurnKept} dropped_diagnostic_native=${droppedDiagnosticNative}`,
  )
  return trimLargeRetainedEvents(retained)
}

export interface ChatState extends StoreActions {
  // Chat streaming state
  isStreaming: boolean
  lastEventIndex: number
  pollingInterval: NodeJS.Timeout | null
  
  // Event tracking removed - using tabEvents only (keyed by sessionId)
  // Per-tab event storage (keyed by session ID)
  tabEvents: Record<string, PollingEvent[]>  // sessionId -> events
  tabEventIndices: Record<string, number>  // sessionId -> lastEventIndex
  tabHasMoreOlderEvents: Record<string, boolean>  // sessionId -> hasMoreOlderEvents (from initial fetch)
  // Cursor for durable conversation-history paging. The live event stream has
  // its own index; this cursor only applies to the formatted transcript's
  // older, persisted conversation pages.
  tabHistoryPagination: Record<string, { hasMore: boolean; nextOffset: number; compact?: boolean }>
  // sessionId -> the first history load finished (rows, empty or error). Not persisted.
  tabHistoryLoaded: Record<string, boolean>
  // Stash for the latest human message around Terminal view mode. This
  // remains as a fallback for optimistic input while Tree catches up from
  // poll-based backfill.
  pinnedHumanByTerminalMode: Record<string, PollingEvent>
  
  // User message state
  currentUserMessage: string
  showUserMessage: boolean
  
  // Session state
  sessionId: string | null
  hasActiveChat: boolean
  
  // Chat UI state
  autoScroll: boolean
  eventViewModePreference: EventViewMode
  terminalCenterOpen: boolean
  
  // Response state
  finalResponse: string
  isCompleted: boolean
  
  // Loading states
  isLoadingHistory: boolean
  isApprovingWorkflow: boolean
  // Restore ownership is session-scoped. A single global boolean made an
  // unrelated workflow switch replace the active chat with a restore screen.
  // Counts make overlapping hydrations for the same session race-safe.
  restoringWorkflowSessions: Record<string, number>
  
  // Session management
  sessionState: 'loading' | 'active' | 'completed' | 'not_found' | 'error'
  isCheckingActiveSessions: boolean
  
  // Workflow execution state (not preset management)
  currentWorkflowPhase: WorkflowPhase
  currentWorkflowQueryId: string | null
  
  // Toast notifications
  toasts: Array<{ id: string; message: string; type: 'success' | 'info' | 'error' | 'warning' }>
  
  // Multi-tab chat state (generalized for both chat and workflow modes)
  chatTabs: Record<string, ChatTab>  // tabId -> tab
  activeTabId: string | null  // Currently selected tab
  // Volatile per-tab viewed event counts kept out of chatTabs so 200ms event
  // batches never clone chatTabs, re-render ChatInput, or re-serialize storage.
  tabLastViewedCounts: Record<string, PerModeEventCounts>
  
  // Tab session status (fetched from backend)
  tabSessionStatus: Record<string, TabSessionStatus>  // tabId -> status
  
  // Active sessions cache (shared across all components)
  activeSessionsCache: ActiveSessionInfo[]
  // Chats running on a machine or online, by session, as their own place last reported them (#7026).
  elsewhereSessions: Record<string, ActiveSessionInfo>
  // Latest runtime snapshots delivered by SSE or durable restore (covers chats outside activeSessionsCache too).
  sessionRuntimeStates: Record<string, RuntimeSnapshot>
  setSessionRuntimeState: (sessionId: string, runtimeState?: RuntimeSnapshot) => void
  activeSessionsCacheTimestamp: number | null
  activeSessionsPollingInterval: NodeJS.Timeout | null
  // Workflow schedule header counts, refreshed as a side effect of
  // getActiveSessions() (both come from the combined /api/header-summary poll)
  workflowScheduleSummary: WorkflowScheduleSummary | null

  // Streaming text accumulation (per session)
  // Only tracks parent agent streaming - sub-agent streaming routed to delegationStreamingText
  streamingGeneration: Record<string, { id: string; sequence: number; nativeBlock?: boolean }>
  setStreamingGeneration: (sessionId: string, id?: string, sequence?: number, nativeBlock?: boolean) => void
  streamingText: Record<string, string>  // sessionId → accumulated streaming text (response content only)
  streamingChatUIMode: Record<string, 'progressive' | 'complete'>
  streamingStatus: Record<string, string>  // sessionId → latest status/heartbeat message (⏳/⚠️ messages)
  streamingTerminalText: Record<string, string>  // sessionId → latest live terminal/screen snapshot
  streamingTerminalActive: Record<string, boolean>  // sessionId → true while live terminal snapshots are arriving
  terminalOutputOpen: Record<string, boolean>  // sessionId → user-controlled terminal panel open state
  lastStreamingChunkIndex: Record<string, number>  // sessionId → last processed chunk_index (dedup guard)
  lastStreamingTerminalChunkIndex: Record<string, number>  // sessionId → last terminal snapshot chunk_index
  completedStreamingText: Record<string, string>  // sessionId → preserved streaming text after generation completes

  // Sub-agent streaming text accumulation (per delegation)
  delegationStreamingText: Record<string, string>  // delegationId → accumulated streaming text
  lastDelegationChunkIndex: Record<string, number>  // delegationId → last processed chunk_index (dedup guard)

  // Workflow/background execution streaming text accumulation (per execution)
  executionStreaming: Record<string, ExecutionStreamingActivity> // executionId → live streaming state

  // Actions
  setIsStreaming: (streaming: boolean) => void
  // Computed: Derive isStreaming from polling status
  // Use this selector: useChatStore(state => state.getIsStreaming())
  getIsStreaming: () => boolean
  setLastEventIndex: (index: number) => void
  setPollingInterval: (interval: NodeJS.Timeout | null) => void
  
  // Polling management actions
  startPolling: (onPoll: () => Promise<void>) => void
  stopPolling: () => void
  updatePollingState: () => void  // Auto-start/stop based on active sessions
  
  // Event actions removed - using tabEvents only
      // Per-tab event actions (now keyed by sessionId instead of observerId)
      getTabEvents: (sessionId: string) => PollingEvent[]
      addTabEvent: (sessionId: string, event: PollingEvent) => void
      addTabEvents: (sessionId: string, events: PollingEvent[]) => void
      _addTabEventsImmediate: (sessionId: string, events: PollingEvent[]) => void
      setTabEvents: (sessionId: string, events: PollingEvent[]) => void
      patchTabEvents: (sessionId: string, patch: (events: PollingEvent[]) => PollingEvent[]) => void
      clearTabEvents: (sessionId: string) => void
      cleanupTabEvents: (sessionId: string, keepCount: number) => void
      cleanupOrphanedTabEvents: () => void
      evictInactiveSessionEvents: (
        maxInactive?: number,
        maxInactiveEvents?: number,
        maxInactiveChars?: number,
      ) => number
      getTabLastEventIndex: (sessionId: string) => number
      setTabLastEventIndex: (sessionId: string, index: number) => void
      getTabHasMoreOlderEvents: (sessionId: string) => boolean
      setTabHasMoreOlderEvents: (sessionId: string, hasMore: boolean) => void
      markTabHistoryLoaded: (sessionId: string) => void
      getTabHistoryPagination: (sessionId: string) => { hasMore: boolean; nextOffset: number; compact?: boolean } | undefined
      setTabHistoryPagination: (sessionId: string, pagination: { hasMore: boolean; nextOffset: number; compact?: boolean } | null) => void
  
  // User message actions
  setCurrentUserMessage: (message: string) => void
  setShowUserMessage: (show: boolean) => void
  
  // Session actions
  setSessionId: (id: string | null) => void
  setHasActiveChat: (active: boolean) => void
  
  // UI actions
  setAutoScroll: (autoScroll: boolean) => void
  setEventViewModePreference: (viewMode: EventViewMode) => void
  setTerminalCenterOpen: (open: boolean) => void
  toggleTerminalCenterOpen: () => void
  
  // Response actions
  setFinalResponse: (response: string) => void
  setIsCompleted: (completed: boolean) => void
  
  // Loading actions
  setIsLoadingHistory: (loading: boolean) => void
  setIsApprovingWorkflow: (loading: boolean) => void
  beginWorkflowSessionRestore: (sessionId: string) => void
  endWorkflowSessionRestore: (sessionId: string) => void
  
  // Session management actions
  setSessionState: (state: 'loading' | 'active' | 'completed' | 'not_found' | 'error') => void
  setIsCheckingActiveSessions: (checking: boolean) => void
  
  // Workflow execution actions
  setCurrentWorkflowPhase: (phase: WorkflowPhase) => void
  setCurrentWorkflowQueryId: (id: string | null) => void
  
  // Toast actions
  addToast: (message: string, type: 'success' | 'info' | 'error' | 'warning') => void
  removeToast: (id: string) => void
  clearToasts: () => void
  
  // Tab management actions
  createChatTab: (name: string, metadata?: ChatTab['metadata'], existingObserverId?: string, options?: { activate?: boolean }) => Promise<string>  // Returns tabId
  switchTab: (tabId: string) => void
  closeTab: (tabId: string, stopSession?: boolean, keepEvents?: boolean) => Promise<void>
  getTab: (tabId: string) => ChatTab | undefined
  getActiveTab: () => ChatTab | undefined
  getTabsByMode: (mode: 'multi-agent' | 'workflow') => ChatTab[]
  getTabsByPhaseId: (phaseId: string, presetQueryId?: string) => ChatTab[]  // Find workflow tabs by phaseId (optionally scoped to preset)
  setTabStreaming: (tabId: string, isStreaming: boolean, options?: { silent?: boolean }) => void
  setTabCompleted: (tabId: string, isCompleted: boolean, options?: { silent?: boolean }) => void
  setTabHasRunningBgAgents: (tabId: string, hasRunningBgAgents: boolean, options?: { silent?: boolean }) => void
  setTabSyntheticTurn: (tabId: string, isSyntheticTurn: boolean) => void
  setTabCanSteer: (tabId: string, canSteer: boolean) => void
  updateTabSessionId: (tabId: string, sessionId: string) => void
  renameTab: (tabId: string, name: string) => void
  /** Show the finished-reply dot again until the person next opens the agent (left menu "Mark as unread"). */
  markTabUnread: (tabId: string) => void
  setTabHideToolCalls: (tabId: string, hideToolCalls: boolean) => void
  setTabViewMode: (tabId: string, viewMode: EventViewMode) => void
  getTabConfig: (tabId: string) => ChatTabConfig | undefined
  setTabConfig: (tabId: string, configUpdate: Partial<ChatTabConfig>) => void
  setTabMetadata: (tabId: string, metadataUpdate: Partial<NonNullable<ChatTab['metadata']>>) => void
  getTabStreamingStatus: (tabId: string) => boolean
  
  // Tab session status actions
  fetchTabSessionStatus: (tabId: string) => Promise<void>
  fetchAllTabSessionStatuses: (tabIds: string[]) => Promise<void>
  getTabSessionStatus: (tabId: string) => TabSessionStatus | undefined
  
  // Active sessions cache actions
  getActiveSessions: (forceRefresh?: boolean) => Promise<ActiveSessionInfo[]>
  /** Each other place's own chats, as it last reported them; changed names the places just read. */
  setElsewhereSessions: (byConnection: Record<string, ActiveSessionInfo[]>, changed: string[]) => void
  getActiveSessionIds: () => Set<string>
  startActiveSessionsPolling: () => void
  stopActiveSessionsPolling: () => void
  
  // Streaming text actions
  appendStreamingChunk: (sessionId: string, chunkIndex: number, chunk: string, meta?: StreamingChunkMeta) => void
  // Applies pieces queued by appendStreamingChunk now (all sessions when none is named).
  flushStreamingChunks: (sessionId?: string) => void
  setStreamingTerminalSnapshot: (sessionId: string, chunkIndex: number, chunk: string) => void
  setStreamingTerminalActive: (sessionId: string, active: boolean) => void
  setTerminalOutputOpen: (sessionId: string, open: boolean) => void
  toggleTerminalOutputOpen: (sessionId: string) => void
  clearStreamingText: (sessionId: string) => void
  // Turns the text streamed so far into its own reply row dated just before `beforeIso`, and empties the live buffer.
  // The live buffer renders below every row, so a message sent mid-answer sat above text that was already on screen.
  clearStreamingTerminal: (sessionId: string) => void
  clearStreamingStatus: (sessionId: string) => void

  // Delegation streaming text actions
  appendDelegationStreamingChunk: (delegationId: string, chunkIndex: number, chunk: string) => void
  clearDelegationStreamingText: (delegationId: string) => void

  // Workflow/background execution streaming text actions
  appendExecutionStreamingChunk: (sessionId: string, executionId: string, chunkIndex: number, chunk: string) => void
  clearExecutionStreamingText: (executionId: string) => void
  clearExecutionStreamingStatus: (executionId: string) => void

  // SSE connection management
  sseConnections: Record<string, SSEConnection>  // sessionId -> SSEConnection
  /** Per session: whether its stream is live or being reconnected (reconnect bar). */
  sseLink: Record<string, 'live' | 'reconnecting'>
  /** Per session: the server's state for the latest sent message (Mac Crews). */
  messageStates: Record<string, SSEMessageState>
  connectSSE: (sessionId: string, onMessage: (msg: SSEEventMessage) => void, onStatus: (msg: SSEStatusMessage) => void, onError?: () => void, durableChat?: boolean) => void
  disconnectSSE: (sessionId: string) => void
  disconnectAllSSE: () => void

  // Helper methods
  resetTabChat: (tabId: string, nextSessionId?: string) => void
  resetChatState: () => void
  // Clears browser-local state when the authenticated account changes. This
  // deliberately does not stop backend sessions, which may belong to the
  // account that just signed out.
  discardChatStateForAccountChange: () => void
  isAtBottom: (element: HTMLDivElement) => boolean
}


export const STREAMING_FIRST_CHUNK_FLUSH_MS = 16
export const STREAMING_COALESCE_FLUSH_MS = 65

type PendingStreamingChunk = { chunkIndex: number; chunk: string; meta?: StreamingChunkMeta }
const _pendingStreamingChunks: Record<string, PendingStreamingChunk[]> = {}
const _streamingPerfStats: Record<string, { chunks: number; flushes: number }> = {}
let _streamingFlushHandle: ReturnType<typeof setTimeout> | null = null
let _streamingFlushDelayMs = STREAMING_COALESCE_FLUSH_MS

function clearPendingStreamingChunksForSession(sessionId: string): void {
  delete _pendingStreamingChunks[sessionId]
  delete _streamingPerfStats[sessionId]
  if (_streamingInactivityTimers[sessionId]) {
    clearTimeout(_streamingInactivityTimers[sessionId])
    delete _streamingInactivityTimers[sessionId]
  }
}

function purgeSessionSideState(sessionId: string): void {
  clearPendingEventBatch(sessionId)
  tabEventIdSets.delete(sessionId)
  tabAutoNotificationKeys.delete(sessionId)
  sessionLastAccessedAt.delete(sessionId)
  sessionEstimatedTextChars.delete(sessionId)
  clearPendingStreamingChunksForSession(sessionId)
}

function clearAllRuntimeTimersAndBuffers(state: Pick<ChatState, 'sseConnections' | 'pollingInterval' | 'activeSessionsPollingInterval'>): void {
  Object.values(state.sseConnections).forEach((conn) => conn.close())
  if (state.pollingInterval !== null) clearInterval(state.pollingInterval)
  if (state.activeSessionsPollingInterval !== null) clearInterval(state.activeSessionsPollingInterval)
  if (_streamingFlushHandle !== null) {
    clearTimeout(_streamingFlushHandle)
    _streamingFlushHandle = null
  }
  _streamingFlushDelayMs = STREAMING_COALESCE_FLUSH_MS
  for (const key of Object.keys(_pendingStreamingChunks)) delete _pendingStreamingChunks[key]
  for (const key of Object.keys(_streamingPerfStats)) delete _streamingPerfStats[key]
  Object.values(_streamingInactivityTimers).forEach((timer) => clearTimeout(timer))
  Object.keys(_streamingInactivityTimers).forEach((key) => delete _streamingInactivityTimers[key])
  Object.values(_executionStreamingInactivityTimers).forEach((timer) => clearTimeout(timer))
  Object.keys(_executionStreamingInactivityTimers).forEach((key) => delete _executionStreamingInactivityTimers[key])
  for (const sessionId of [..._eventBatchTimers.keys(), ..._eventBatchBuffers.keys()]) {
    clearPendingEventBatch(sessionId)
  }
  tabEventIdSets.clear()
  tabAutoNotificationKeys.clear()
  sessionLastAccessedAt.clear()
  sessionEstimatedTextChars.clear()
  sessionAccessSeq = 0
  lastAddEventsEvictionCheckAt = 0
  eventPollInFlight = false
  previousDurableChatTabs = null
  previousDurableActiveTabId = undefined
  previousDurableViewMode = undefined
  previousDurableChatState = null
}

function scheduleStreamingFlush(delayMs: number) {
  if (_streamingFlushHandle !== null) {
    if (delayMs >= _streamingFlushDelayMs) return
    clearTimeout(_streamingFlushHandle)
    _streamingFlushHandle = null
  }
  // setTimeout (not requestAnimationFrame) so hidden tabs still apply pieces and tests
  // can drive fake timers. First chunk flushes in 16 ms; active streams coalesce at 65 ms
  // (~15 fps) so Markdown re-parses and Virtuoso live-row measurements drop ~4x (#7898).
  _streamingFlushDelayMs = delayMs
  _streamingFlushHandle = setTimeout(() => {
    _streamingFlushHandle = null
    _streamingFlushDelayMs = STREAMING_COALESCE_FLUSH_MS
    useChatStore.getState().flushStreamingChunks()
  }, delayMs)
}

// applyStreamingChunk is the per-piece update, applied in order by flushStreamingChunks.
function applyStreamingChunk(state: ChatState, sessionId: string, chunkIndex: number, chunk: string, meta?: StreamingChunkMeta): Partial<ChatState> {
          let lastIndex = state.lastStreamingChunkIndex[sessionId] ?? -1
          let currentText = state.streamingText[sessionId] || ''
          let clearCompleted = false

          // Auto-reset if we see chunk 0 or 1 (start of new generation)
          if (chunkIndex === 0 || chunkIndex === 1) {
             lastIndex = -1
             currentText = ''
             clearCompleted = true
          }

          // Deduplicate: skip chunks already processed (handles concurrent poll overlap)
          if (chunkIndex >= 0 && chunkIndex <= lastIndex) {
            return {}
          }

          // Build completedStreamingText update if needed
          const completedUpdate = clearCompleted
            ? (() => { const c = { ...state.completedStreamingText }; delete c[sessionId]; return c })()
            : state.completedStreamingText

          // Route heartbeat/provider/tool progress messages to streamingStatus instead of streamingText.
          // Mixed chunks are split so raw markers like "api-bridge - execute_shell_command (MCP)"
          // cannot leak into the visible assistant markdown.
          const nativeDelta = meta?.chatUIStreamMode === 'progressive'
          const { statusText, text } = nativeDelta ? { statusText: null, text: chunk } : splitStreamingStatusAndText(chunk)
          // Trust the backend's own classification when it sent one; only fall
          // back to sniffing the text when the field is absent.
          const isTerminalScreenText = isTerminalSourceChunk(meta) || (!nativeDelta && looksLikeTerminalScreenText(text || chunk))
          const safeText = isTerminalScreenText ? '' : text
          const effectiveStatusText = statusText || (isTerminalScreenText ? 'Agent is working' : null)
          if (effectiveStatusText && !safeText) {
            return {
              streamingStatus: {
                ...state.streamingStatus,
                [sessionId]: effectiveStatusText
              },
              lastStreamingChunkIndex: {
                ...state.lastStreamingChunkIndex,
                [sessionId]: chunkIndex
              },
              ...(clearCompleted ? { completedStreamingText: completedUpdate } : {})
            }
          }

          // Clear status once real content arrives
          const newStreamingStatus = { ...state.streamingStatus }
          if (effectiveStatusText) {
            newStreamingStatus[sessionId] = effectiveStatusText
          } else {
            delete newStreamingStatus[sessionId]
          }

          const nextStreamingText = { ...state.streamingText }
          const nextText = nativeDelta ? currentText + safeText : appendStreamingText(currentText, safeText, meta?.isDelta)
          if (nextText) {
            nextStreamingText[sessionId] = nextText
          } else {
            delete nextStreamingText[sessionId]
          }

          return {
            streamingChatUIMode: {
              ...state.streamingChatUIMode,
              [sessionId]: meta?.chatUIStreamMode === 'progressive' || (!clearCompleted && state.streamingChatUIMode[sessionId] === 'progressive') ? 'progressive' : 'complete',
            },
            streamingText: nextStreamingText,
            streamingStatus: newStreamingStatus,
            lastStreamingChunkIndex: {
              ...state.lastStreamingChunkIndex,
              [sessionId]: chunkIndex
            },
            ...(clearCompleted ? { completedStreamingText: completedUpdate } : {})
          }
}

type DurableChatState = Pick<ChatState, 'chatTabs' | 'activeTabId' | 'eventViewModePreference'>

let previousDurableChatTabs: ChatState['chatTabs'] | null = null
let previousDurableActiveTabId: string | null | undefined
let previousDurableViewMode: EventViewMode | undefined
let previousDurableChatState: DurableChatState | null = null

/**
 * Keeps volatile stream/event updates out of persistence. Zustand invokes
 * partialize for every set, so unchanged durable input must return the exact
 * same object for the buffered adapter to skip serialization entirely.
 */
const selectDurableChatState = (state: ChatState): DurableChatState => {
  const normalizedViewMode = normalizeEventViewMode(state.eventViewModePreference)
  if (
    previousDurableChatState &&
    state.chatTabs === previousDurableChatTabs &&
    state.activeTabId === previousDurableActiveTabId &&
    normalizedViewMode === previousDurableViewMode
  ) {
    return previousDurableChatState
  }

  const chatTabs = Object.fromEntries(
    Object.entries(state.chatTabs)
      .filter(([, tab]) => {
        // Explicit product decision: a tab, once opened, is closed only by the
        // user -- including a view-only Schedule lane whose run has finished,
        // and (as of the workflow-builder tab simplification) a builder tab
        // too, no matter how old it is. This snapshot forces isStreaming
        // false, so a restored tab looks dead (not live) on reload -- that's
        // accepted, not a bug; the tab still exists as a closable record
        // until the user closes it. See shouldDisplayWorkflowTab in
        // workflowRuntimeTabProjection.ts for the matching live-display side
        // of this decision.
        return tab.metadata?.mode === 'workflow' || tab.metadata?.mode === 'multi-agent'
      })
      .map(([tabId, tab]) => [
        tabId,
        {
          tabId: tab.tabId,
          name: tab.name,
          sessionId: tab.sessionId,
          isStreaming: false,
          isCompleted: false,
          hasUnreadCompletion: false,
          hasRunningBgAgents: false,
          isSyntheticTurn: false,
          canSteer: false,
          hideToolCalls: tab.hideToolCalls ?? true,
          viewMode: normalizeEventViewMode(tab.viewMode),
          config: persistDurableTabConfig(tab.config),
          createdAt: tab.createdAt,
          lastAccessedAt: tab.lastAccessedAt || tab.createdAt,
          lastViewedEventCount: 0,
          lastViewedEventCounts: { micro: 0 },
          metadata: tab.metadata,
        },
      ]),
  )
  const activeTab = state.activeTabId ? state.chatTabs[state.activeTabId] : null
  const activeTabId = activeTab?.metadata?.mode === 'workflow' || activeTab?.metadata?.mode === 'multi-agent'
    ? state.activeTabId
    : null

  previousDurableChatTabs = state.chatTabs
  previousDurableActiveTabId = state.activeTabId
  previousDurableViewMode = normalizedViewMode
  previousDurableChatState = {
    chatTabs,
    activeTabId,
    eventViewModePreference: normalizedViewMode,
  }
  return previousDurableChatState
}

const legacyPersistedOwner = readPersistedChatOwner()
const chatPersistStorage = (() => {
  try {
    return typeof globalThis.localStorage === 'undefined'
      ? undefined
      : createBufferedPersistStorage<DurableChatState>(globalThis.localStorage)
  } catch (error) {
    console.error('[ChatStore] Browser storage is unavailable', error)
    return undefined
  }
})()

/** Every path that changes the open chat marks the opened chat seen and stamps the one being left.
 * Paths that only set activeTabId kept an old last-opened time, so a reply the person watched came
 * back as an unread dot once they left, and an opened chat's dot returned after they left it. */
export const seenOnOpen = (chatTabs: Record<string, ChatTab>, fromTabId: string | null, toTabId: string, now: number): Record<string, ChatTab> => {
  const patch: Record<string, ChatTab> = {}
  const from = fromTabId && fromTabId !== toTabId ? chatTabs[fromTabId] : undefined
  if (from) patch[from.tabId] = { ...from, lastAccessedAt: now }
  const to = chatTabs[toTabId]
  if (to) patch[toTabId] = { ...to, lastAccessedAt: now, hasUnreadCompletion: false }
  return patch
}

// Exported for direct unit testing — this reconciliation is easier to verify
// as a pure function than through the full getActiveSessions() network path.
export const reconcileSessionTabStreamingState = (
  state: ChatState,
  activeSessions: ActiveSessionInfo[],
  now: number,
  // The connection these sessions run on (a machine or an online server); none for this window's own.
  connection?: string
): Partial<ChatState> => {
  const activeSessionById = new Map(activeSessions.map(session => [session.session_id, session]))
  let nextChatTabs: Record<string, ChatTab> | null = null
  let nextTabSessionStatus: Record<string, TabSessionStatus> | null = null
  let clearedCount = 0
  let healedCount = 0

  for (const [tabId, tab] of Object.entries(state.chatTabs)) {
    if (!tab.sessionId) continue
    const activeSession = activeSessionById.get(tab.sessionId)
    // One place's list says nothing about a chat that runs in another (#7026).
    if (!activeSession && (connection ? remoteSessionConnection(tab.sessionId) !== connection : state.elsewhereSessions?.[tab.sessionId])) continue
    const activity = activeSession ? sessionStreamingState(activeSession) : undefined

    // A background tab may have no live chat event reader. Recover its unseen reply from the
    // server's completed turn, not from a disappearing session or a stale streaming flag.
    // Pure agent-to-agent turns stay silent (no new green dot) while still preserving any older
    // unread reply recorded in last_notifiable_completed_at (#6732).
    const silentCompletion = activity?.silentCompletion === true
    const completedTimestamp = silentCompletion
      ? activeSession?.runtime_state?.last_notifiable_completed_at || ''
      : activeSession?.runtime_state?.completed_at || activeSession?.last_activity || ''
    const completedAt = Date.parse(completedTimestamp)
    const completedUnseen = state.activeTabId !== tabId && activity?.status === 'completed' &&
      !activity.hasRunningBgAgents && Number.isFinite(completedAt) &&
      completedAt > (tab.lastAccessedAt || 0) &&
      (silentCompletion || completedAt >= (tab.lastStreamingStartedAt || 0))
    if (completedUnseen && !tab.hasUnreadCompletion) {
      if (!nextChatTabs) nextChatTabs = { ...state.chatTabs }
      nextChatTabs[tabId] = { ...tab, hasUnreadCompletion: true }
    }

    // Recover externally started work or a dead SSE stream using the same
    // foreground/background decision as event polling. Raw status=running
    // alone can describe an idle retained CLI or background-only work; forcing
    // foreground streaming then makes each SSE status tick undo this recovery.
    if (
      activity && (activity.isStreaming || activity.hasRunningBgAgents) &&
      (tab.isStreaming !== activity.isStreaming || tab.hasRunningBgAgents !== activity.hasRunningBgAgents)
    ) {
      if (!nextChatTabs) nextChatTabs = { ...state.chatTabs }
      nextChatTabs[tabId] = {
        ...tab,
        isStreaming: activity.isStreaming,
        hasUnreadCompletion: silentCompletion ? tab.hasUnreadCompletion : false,
        isCompleted: false,
        lastStreamingStartedAt: activity.isStreaming ? (tab.lastStreamingStartedAt ?? now) : undefined,
        hasRunningBgAgents: activity.hasRunningBgAgents,
        isSyntheticTurn: activity.isSyntheticTurn,
        canSteer: activity.canSteer,
      }
      healedCount += 1
      continue
    }

    if (activity?.isActive) continue
    if (!tab.isStreaming && !tab.hasRunningBgAgents && !tab.canSteer && !tab.isSyntheticTurn) continue

    const streamingAge = tab.lastStreamingStartedAt ? now - tab.lastStreamingStartedAt : Number.POSITIVE_INFINITY
    if (tab.isStreaming && streamingAge < STALE_STREAMING_GRACE_MS) continue

    if (!nextChatTabs) nextChatTabs = { ...state.chatTabs }
    nextChatTabs[tabId] = {
      ...(nextChatTabs[tabId] || tab),
      isStreaming: false,
      lastStreamingStartedAt: undefined,
      hasRunningBgAgents: false,
      isSyntheticTurn: false,
      canSteer: false,
    }

    if (state.tabSessionStatus[tabId]) {
      if (!nextTabSessionStatus) nextTabSessionStatus = { ...state.tabSessionStatus }
      nextTabSessionStatus[tabId] = {
        status: null,
        agentMode: null,
        lastActivity: null,
      }
    }

    clearedCount += 1
  }

  if (clearedCount > 0) {
    logger.debug('SessionStore', `Cleared stale streaming state for ${clearedCount} tab(s) with no active backend session`)
  }
  if (healedCount > 0) {
    logger.debug('SessionStore', `Recovered activity for ${healedCount} tab(s) to match a backend-active session (dead SSE / externally-triggered turn recovery)`)
  }

  return {
    ...(nextChatTabs ? { chatTabs: nextChatTabs } : {}),
    ...(nextTabSessionStatus ? { tabSessionStatus: nextTabSessionStatus } : {}),
  }
}

export const useChatStore = create<ChatState>()(
    persist(
      (set, get) => ({
      // Initial state
      isStreaming: false,
      lastEventIndex: -1,
      pinnedHumanByTerminalMode: {},
      pollingInterval: null,
      tabEvents: {},
      tabEventIndices: {},
      tabHasMoreOlderEvents: {},
      tabHistoryPagination: {},
      tabHistoryLoaded: {},
      currentUserMessage: '',
      showUserMessage: true,
      sessionId: null,
      hasActiveChat: false,
      autoScroll: true,
    eventViewModePreference: 'formatted',
      terminalCenterOpen: false,
      finalResponse: '',
      isCompleted: false,
      isLoadingHistory: false,
      isApprovingWorkflow: false,
      restoringWorkflowSessions: {},
      sessionState: 'loading',
      isCheckingActiveSessions: false,
      currentWorkflowPhase: 'planning' as WorkflowPhase,
      currentWorkflowQueryId: null,
      toasts: [],
      chatTabs: {},
      activeTabId: null,
      tabLastViewedCounts: {},
      tabSessionStatus: {},
      
      // Active sessions cache (shared across all components)
      activeSessionsCache: [],
      elsewhereSessions: {},
      sessionRuntimeStates: {},
      activeSessionsCacheTimestamp: null,
      activeSessionsPollingInterval: null,
      workflowScheduleSummary: null,
      
      // Streaming text accumulation (per session)
      streamingText: {},
      streamingGeneration: {},
      streamingChatUIMode: {},
      streamingStatus: {},
      streamingTerminalText: {},
      streamingTerminalActive: {},
      terminalOutputOpen: {},
      lastStreamingChunkIndex: {},
      lastStreamingTerminalChunkIndex: {},
      completedStreamingText: {},

      // Sub-agent streaming text accumulation (per delegation)
      delegationStreamingText: {},
      lastDelegationChunkIndex: {},

      // Workflow/background execution streaming text accumulation (per execution)
      executionStreaming: {},

      // SSE connections (not persisted)
      sseConnections: {},
      sseLink: {},
      messageStates: {},

      // Actions
      setIsStreaming: (streaming) => {
        set({ isStreaming: streaming })
      },
      
      // Computed getter for isStreaming (derived from polling status)
      // This ensures isStreaming reflects actual polling state
      getIsStreaming: () => {
        const state = get()
        // Derive from polling status: if polling is active and not completed, we're streaming
        // Exception: if manually set to false (e.g., human feedback pause), respect that
        return state.pollingInterval !== null && !state.isCompleted && state.isStreaming !== false
      },

      setLastEventIndex: (index) => {
        set({ lastEventIndex: index })
      },

      setPollingInterval: (interval) => {
        set({ pollingInterval: interval })
        // Auto-update isStreaming based on polling status
        const state = get()
        const derivedStreaming = interval !== null && !state.isCompleted
        if (state.isStreaming !== derivedStreaming && state.isStreaming !== false) {
          // Only auto-update if not manually paused (isStreaming === false means paused)
          set({ isStreaming: derivedStreaming })
        }
      },
      
      // Start polling with a callback function
      startPolling: (onPoll) => {
        const state = get()
        // Don't start if already polling
        if (state.pollingInterval) {
          logger.debug('ChatStore', 'Polling already active, skipping start')
          return
        }
        
        logger.debug('ChatStore', 'Starting polling interval')
        const interval = setInterval(() => {
          // A slow server must not build an overlapping recovery queue.
          // Share this guard across stop/start cycles as well as one interval.
          if (eventPollInFlight) return
          eventPollInFlight = true
          void Promise.resolve().then(onPoll).catch(error => {
            logger.error('ChatStore', 'Error in polling callback:', error)
          }).finally(() => { eventPollInFlight = false })
        }, 1000)  // Live text uses SSE; this only schedules stalled-stream recovery.
        
        set({ pollingInterval: interval })
      },
      
      // Stop polling
      stopPolling: () => {
        const state = get()
        if (state.pollingInterval) {
          logger.debug('ChatStore', 'Stopping polling interval')
          clearInterval(state.pollingInterval)
          set({ pollingInterval: null })
        }
      },
      
      // Update polling state based on active (streaming) sessions
      // This should be called when tab streaming status changes
      updatePollingState: () => {
        const state = get()
        const activeTabs = Object.values(state.chatTabs).filter(tab => tab.isStreaming)
        
        // If there are active sessions and no polling, start it
        if (activeTabs.length > 0 && !state.pollingInterval) {
          logger.debug('ChatStore', `Found ${activeTabs.length} active session(s), but polling not started yet. Call startPolling() with your poll callback.`)
          // Note: We can't start polling here because we need the poll callback
          // The component should call startPolling with the callback
        }
        // If there are no active sessions but polling is running, stop it
        else if (activeTabs.length === 0 && state.pollingInterval) {
          logger.debug('ChatStore', 'No active sessions, stopping polling')
          state.stopPolling()
        }
      },
      

      // Event actions
      // Deprecated: setTotalEvents and setLastEventCount removed - use tabEvents instead

      // Deprecated: setEvents, addEvent, clearEvents removed - use tabEvents instead
      
      // Per-tab event actions (now keyed by sessionId)
      getTabEvents: (sessionId: string) => {
        const state = get()
        return state.tabEvents[sessionId] || []
      },
      
      addTabEvent: (sessionId: string, event: PollingEvent) => {
        set((state) => {
          if (!retainEventInSessionWorkingSet(sessionId, event)) return state
          const currentEvents = state.tabEvents[sessionId] || []
          const newEvents = [...currentEvents, trimLargeRetainedEventFields(event)]
          
          // Trigger cleanup if threshold exceeded
          let finalEvents = newEvents
          if (newEvents.length >= CLEANUP_THRESHOLD) {
            finalEvents = cleanupOldEvents(newEvents, sessionId)
          }
          
          return {
            tabEvents: {
              ...state.tabEvents,
              [sessionId]: finalEvents
            },
            // Deprecated: totalEvents removed
          }
        })
      },
      
      // Public API: micro-batched — buffers events and flushes every 100ms
      // to reduce render cascades from 10-50/sec to ~10/sec
      addTabEvents: (sessionId: string, events: PollingEvent[]) => {
        addTabEventsBatched(sessionId, events)
      },

      // Internal: immediate store update (called by the batch flush)
      _addTabEventsImmediate: (sessionId: string, incomingEvents: PollingEvent[]) => {
        touchSessionAccess(sessionId)
        set((state) => {
          let currentEvents = state.tabEvents[sessionId] || []

          // Use persistent event ID index (O(1) lookup instead of rebuilding Set each call)
          let idSet = tabEventIdSets.get(sessionId)
          if (!idSet) {
            // First call for this session — build from existing events
            idSet = new Set(currentEvents.map(e => e.id).filter(Boolean) as string[])
            tabEventIdSets.set(sessionId, idSet)
          }
          // A durable user_message replaces the provisional bubble with the
          // same client id instead of being dropped as a duplicate, so it lands
          // at its own position (after a reply the CLI was still writing).
          const reconciled = reconcileDurableUserEchoes(currentEvents, incomingEvents)
          if (reconciled.replacedIds.length > 0) {
            currentEvents = reconciled.current
            for (const id of reconciled.replacedIds) idSet.delete(id)
          }
          // Store narration in its rendered form so the live copy
          // (`<chunk>-update`) and the durable raw chunk share one id: the
          // durable row replaces the live one in place instead of landing
          // beside it as a second item with the same key.
          let events: PollingEvent[] = []
          const eventsBeforeNarration = currentEvents
          for (const raw of reconciled.incoming) {
            const event = intermediateUpdateFromTranscriptChunk(raw) || raw
            // A command's live output carries its whole current tail: keep only
            // the newest per command, or a long-running command fills memory (#3131).
            const outputCall = liveToolOutputCallID(event)
            if (outputCall) {
              const stale = (existing: PollingEvent) => liveToolOutputCallID(existing) === outputCall
              if (currentEvents.some(stale)) {
                for (const existing of currentEvents) if (stale(existing) && existing.id) idSet.delete(existing.id)
                currentEvents = currentEvents.filter(existing => !stale(existing))
              }
              events = events.filter(existing => !stale(existing))
            }
            if (isTranscriptChunkUpdate(event) && idSet.has(event.id!)) {
              const at = currentEvents.findIndex(existing => existing.id === event.id)
              if (at >= 0 && currentEvents[at].sequence === undefined && event.sequence !== undefined) {
                currentEvents = [...currentEvents.slice(0, at), event, ...currentEvents.slice(at + 1)]
              }
              continue
            }
            events.push(event)
          }
          let autoNotifKeys = tabAutoNotificationKeys.get(sessionId)
          if (!autoNotifKeys) {
            autoNotifKeys = collectAutoNotificationKeys(currentEvents)
            tabAutoNotificationKeys.set(sessionId, autoNotifKeys)
          }

          // Filter out events that already exist
          const uniqueNewEvents = events.filter(event => retainEventInSessionWorkingSet(sessionId, event)).filter(event => {
            // An auto-notification is an idempotent status card: the same
            // steered completion can arrive as several distinct-ID events, so
            // collapse by content even when the ID index would let it through.
            const autoNotifKey = autoNotificationDedupKey(event)
            if (autoNotifKey) {
              if (autoNotifKeys!.has(autoNotifKey)) return false
              autoNotifKeys!.add(autoNotifKey)
            }
            if (!event.id) {
              logger.warn('EventStore', 'Event without ID detected:', event)
              return true
            }
            if (idSet!.has(event.id)) {
              return false
            }
            idSet!.add(event.id)
            return true
          })
            .map(trimLargeRetainedEventFields)

          // PERF: Skip state update entirely when no new events — avoids creating a new
          // array reference which would cascade re-renders through ChatArea → EventHierarchy.
          if (uniqueNewEvents.length === 0) {
            return currentEvents === eventsBeforeNarration
              ? state
              : { tabEvents: { ...state.tabEvents, [sessionId]: currentEvents } }
          }

          // When a new learn_code_script_execution starts (fix_iteration=0), purge all
          // previous scripted events for that step so stale ✗ failed events don't linger.
          let baseEvents = currentEvents
          for (const ev of uniqueNewEvents) {
            const scriptedData = getScriptedExecutionData(ev)
            if (scriptedData?.fix_iteration === 0) {
              const stepId = scriptedData.step_id
              console.log('[FIX_LEARN_CODE_UI] store_reset_step_history', {
                sessionId,
                eventId: ev.id,
                stepId,
                currentEventCount: currentEvents.length,
              })
              baseEvents = baseEvents.filter(
                e => getScriptedExecutionData(e)?.step_id !== stepId
              )
              // Rebuild idSet after removal so dedup stays consistent
              idSet = new Set(baseEvents.map(e => e.id).filter(Boolean) as string[])
              tabEventIdSets.set(sessionId, idSet)
            }
          }

          // Token-streamed thinking fragments (Cursor, is_delta) join the
          // thinking event before them instead of becoming one card each.
          const newEvents = coalesceThinkingDeltas([...baseEvents, ...uniqueNewEvents])

          // For scripted steps, keep only the final result event per step_id.
          // A step goes through multiple fix iterations; intermediate failures should
          // not linger once a later attempt succeeds. Keep the event with the highest
          // fix_iteration — that is always the latest (and definitive) result.
          const lcLastIterByStep = new Map<string, number>()
          for (const ev of newEvents) {
            const scriptedData = getScriptedExecutionData(ev)
            if (scriptedData) {
              const sid = scriptedData.step_id
              const iter = scriptedData.fix_iteration ?? 0
              if (sid && (lcLastIterByStep.get(sid) ?? -1) < iter) lcLastIterByStep.set(sid, iter)
            }
          }
          const deduped = newEvents.filter(ev => {
            const scriptedData = getScriptedExecutionData(ev)
            if (!scriptedData) return true
            const sid = scriptedData.step_id
            const iter = scriptedData.fix_iteration ?? 0
            if (!sid) return true
            return iter === lcLastIterByStep.get(sid)
          })

          for (const ev of uniqueNewEvents) {
            const scriptedData = getScriptedExecutionData(ev)
            if (!scriptedData) continue
            console.log('[FIX_LEARN_CODE_UI] store_add_event', {
              sessionId,
              eventId: ev.id,
              stepId: scriptedData.step_id ?? null,
              fixIteration: scriptedData.fix_iteration ?? null,
              latestFixIterationForStep: scriptedData.step_id ? (lcLastIterByStep.get(scriptedData.step_id) ?? null) : null,
              keptAfterDedup: deduped.some(e => e.id === ev.id),
              finalEventCount: deduped.length,
            })
          }
          // Trigger cleanup if threshold exceeded
          let finalEvents = deduped
          let didCleanup = false
          if (deduped.length >= CLEANUP_THRESHOLD) {
            finalEvents = cleanupOldEvents(deduped, sessionId)
            didCleanup = true
            // Rebuild ID index after cleanup discards events
            tabEventIdSets.set(sessionId, new Set(finalEvents.map(e => e.id).filter(Boolean) as string[]))
            tabAutoNotificationKeys.set(sessionId, collectAutoNotificationKeys(finalEvents))
            sessionEstimatedTextChars.set(sessionId, estimateSessionEventsChars(finalEvents))
          } else {
            const prevChars = sessionEstimatedTextChars.get(sessionId)
            if (prevChars === undefined) {
              sessionEstimatedTextChars.set(sessionId, estimateSessionEventsChars(finalEvents))
            } else {
              let addedChars = 0
              for (const ev of uniqueNewEvents) addedChars += estimateEventTextChars(ev)
              sessionEstimatedTextChars.set(sessionId, prevChars + addedChars)
            }
          }
          // Update lastViewedEventCounts for the ACTIVE tab if it owns this session.
          // Events arriving on the active tab are visible to the user in real-time,
          // so they shouldn't show as "new" in the badge.
          const updates: Partial<ChatState> = {
            tabEvents: {
              ...state.tabEvents,
              [sessionId]: finalEvents
            },
          }

          const activeTab = state.activeTabId ? state.chatTabs[state.activeTabId] : null
          if (activeTab && activeTab.sessionId === sessionId) {
            // Incremental count: only scan new events instead of the entire array.
            // Stored in volatile tabLastViewedCounts rather than mutating chatTabs so
            // 200ms event flushes do not re-render ChatInput or trigger persist JSON.stringify.
            const prevCounts = state.tabLastViewedCounts[activeTab.tabId] ?? activeTab.lastViewedEventCounts
            const newCounts = didCleanup
              ? computePerModeCounts(finalEvents)
              : incrementPerModeCounts(prevCounts, uniqueNewEvents)
            updates.tabLastViewedCounts = {
              ...state.tabLastViewedCounts,
              [activeTab.tabId]: newCounts,
            }
          }

          return updates
        })
        const now = Date.now()
        if (now - lastAddEventsEvictionCheckAt >= ADD_EVENTS_EVICT_THROTTLE_MS) {
          lastAddEventsEvictionCheckAt = now
          get().evictInactiveSessionEvents()
        }
      },

      setTabEvents: (sessionId: string, events: PollingEvent[]) => {
        touchSessionAccess(sessionId)
        clearPendingEventBatch(sessionId)
        const retainedEvents = trimLargeRetainedEvents(
          coalesceThinkingDeltas(normalizeTranscriptChunkEvents(events).filter(event => retainEventInSessionWorkingSet(sessionId, event))),
        )
        set((state) => {
          // Trigger cleanup if threshold exceeded
          let finalEvents = retainedEvents
          if (retainedEvents.length >= CLEANUP_THRESHOLD) {
            finalEvents = cleanupOldEvents(retainedEvents, sessionId)
          }
          // Index only rows still in memory, not every row in a large restore.
          tabEventIdSets.set(sessionId, new Set(finalEvents.map(e => e.id).filter(Boolean) as string[]))
          tabAutoNotificationKeys.set(sessionId, collectAutoNotificationKeys(finalEvents))
          sessionEstimatedTextChars.set(sessionId, estimateSessionEventsChars(finalEvents))

          // Also update volatile tabLastViewedCounts for any tab owning this session
          // so restored/hydrated events don't show as "new" in the badge without cloning chatTabs.
          let nextViewedCounts = state.tabLastViewedCounts
          let countsComputed: PerModeEventCounts | null = null
          for (const [tabId, tab] of Object.entries(state.chatTabs)) {
            if (tab.sessionId === sessionId) {
              if (!countsComputed) countsComputed = computePerModeCounts(finalEvents)
              if (nextViewedCounts === state.tabLastViewedCounts) nextViewedCounts = { ...state.tabLastViewedCounts }
              nextViewedCounts[tabId] = countsComputed
            }
          }

          return {
            tabEvents: {
              ...state.tabEvents,
              [sessionId]: finalEvents
            },
            ...(nextViewedCounts !== state.tabLastViewedCounts ? { tabLastViewedCounts: nextViewedCounts } : {}),
          }
        })
        get().evictInactiveSessionEvents()
      },

      // Metadata-only upgrade of committed rows WITHOUT dropping the
      // micro-batch buffer (unlike setTabEvents, which clears it via
      // clearPendingEventBatch). Durability receipts use this so a tool
      // event buffered in the same window still flushes afterwards.
      // The patch maps 1:1 (same rows, upgraded metadata) across both
      // the committed array and any pending buffer; it never grows the
      // timeline, so no cleanup/badge bookkeeping runs here. Indexes
      // rebuild like setTabEvents since the array ref is replaced.
      patchTabEvents: (sessionId: string, patch: (events: PollingEvent[]) => PollingEvent[]) => {
        const buffered = _eventBatchBuffers.get(sessionId)
        if (buffered) _eventBatchBuffers.set(sessionId, patch(buffered))
        let patched: PollingEvent[] | undefined
        set((state) => {
          const current = state.tabEvents[sessionId]
          if (!current) return state
          patched = patch(current)
          return {
            tabEvents: {
              ...state.tabEvents,
              [sessionId]: patched
            }
          }
        })
        if (patched) {
          tabEventIdSets.set(sessionId, new Set(patched.map(e => e.id).filter(Boolean) as string[]))
          tabAutoNotificationKeys.set(sessionId, collectAutoNotificationKeys(patched))
          sessionEstimatedTextChars.set(sessionId, estimateSessionEventsChars(patched))
        }
      },

      clearTabEvents: (sessionId: string) => {
        purgeSessionSideState(sessionId)
        set((state) => {
          const newTabEvents = { ...state.tabEvents }
          delete newTabEvents[sessionId]
          const newTabEventIndices = { ...state.tabEventIndices }
          delete newTabEventIndices[sessionId]
          const newTabHistoryLoaded = { ...state.tabHistoryLoaded }
          delete newTabHistoryLoaded[sessionId]
          const newTabHasMoreOlderEvents = { ...state.tabHasMoreOlderEvents }
          delete newTabHasMoreOlderEvents[sessionId]
          const newTabHistoryPagination = { ...state.tabHistoryPagination }
          delete newTabHistoryPagination[sessionId]
          const newStreamingText = { ...state.streamingText }
          delete newStreamingText[sessionId]
          const newStreamingGeneration = { ...state.streamingGeneration }
          delete newStreamingGeneration[sessionId]
          const newChatUIMode = { ...state.streamingChatUIMode }
          delete newChatUIMode[sessionId]
          const newStreamingStatus = { ...state.streamingStatus }
          delete newStreamingStatus[sessionId]
          const newStreamingTerminalText = { ...state.streamingTerminalText }
          delete newStreamingTerminalText[sessionId]
          const newStreamingTerminalActive = { ...state.streamingTerminalActive }
          delete newStreamingTerminalActive[sessionId]
          const newTerminalOutputOpen = { ...state.terminalOutputOpen }
          delete newTerminalOutputOpen[sessionId]
          const newLastStreamingTerminalChunkIndex = { ...state.lastStreamingTerminalChunkIndex }
          delete newLastStreamingTerminalChunkIndex[sessionId]
          const newLastStreamingChunkIndex = { ...state.lastStreamingChunkIndex }
          delete newLastStreamingChunkIndex[sessionId]
          const newCompletedStreamingText = { ...state.completedStreamingText }
          delete newCompletedStreamingText[sessionId]
          const newSseLink = { ...state.sseLink }
          delete newSseLink[sessionId]
          const newMessageStates = { ...state.messageStates }
          delete newMessageStates[sessionId]
          const newExecutionStreaming = { ...state.executionStreaming }
          for (const [executionId, activity] of Object.entries(newExecutionStreaming)) {
            if (activity.sessionId === sessionId) {
              if (_executionStreamingInactivityTimers[executionId]) {
                clearTimeout(_executionStreamingInactivityTimers[executionId])
                delete _executionStreamingInactivityTimers[executionId]
              }
              delete newExecutionStreaming[executionId]
            }
          }

          return {
            tabEvents: newTabEvents,
            tabEventIndices: newTabEventIndices,
            tabHistoryLoaded: newTabHistoryLoaded,
            tabHasMoreOlderEvents: newTabHasMoreOlderEvents,
            tabHistoryPagination: newTabHistoryPagination,
            streamingText: newStreamingText,
            streamingGeneration: newStreamingGeneration,
            streamingChatUIMode: newChatUIMode,
            streamingStatus: newStreamingStatus,
            streamingTerminalText: newStreamingTerminalText,
            streamingTerminalActive: newStreamingTerminalActive,
            terminalOutputOpen: newTerminalOutputOpen,
            lastStreamingChunkIndex: newLastStreamingChunkIndex,
            lastStreamingTerminalChunkIndex: newLastStreamingTerminalChunkIndex,
            completedStreamingText: newCompletedStreamingText,
            sseLink: newSseLink,
            messageStates: newMessageStates,
            executionStreaming: newExecutionStreaming
          }
        })
      },

      cleanupTabEvents: (sessionId: string, keepCount: number) => {
        set((state) => {
          const events = state.tabEvents[sessionId]

          if (!events || events.length <= keepCount) {
            return state // No cleanup needed
          }

          // Keep only recent events and important events using the utility
          const cleaned = cleanupOldEvents(events, sessionId)

          logger.debug('ChatStore', `Cleaned up events for ${sessionId}: ${events.length} -> ${cleaned.length}`)

          return {
            tabEvents: {
              ...state.tabEvents,
              [sessionId]: cleaned
            }
          }
        })
      },

      // Remove tabEvents/tabEventIndices entries for session IDs that no tab references
      // This prevents memory leaks when tabs are reused with new session IDs
      cleanupOrphanedTabEvents: () => {
        const state = get()
        const activeSessionIds = new Set(
          Object.values(state.chatTabs)
            .map(tab => tab.sessionId)
            .filter(Boolean)
        )

        const candidateSessions = new Set<string>([
          ...Object.keys(state.tabEvents),
          ...Object.keys(state.completedStreamingText),
          ...Object.keys(state.streamingText),
          ...Object.keys(state.streamingTerminalText),
          ...Object.keys(state.streamingStatus),
          ...Object.keys(state.streamingGeneration),
          ...Object.keys(state.sseLink),
          ...Object.keys(state.messageStates),
          ...Object.keys(state.executionStreaming),
        ])

        let orphanCount = 0
        const newTabEvents = { ...state.tabEvents }
        const newTabEventIndices = { ...state.tabEventIndices }
        const newTabHasMore = { ...state.tabHasMoreOlderEvents }
        const newTabHistoryPagination = { ...state.tabHistoryPagination }
        const newTabHistoryLoaded = { ...state.tabHistoryLoaded }
        const newCompletedStreaming = { ...state.completedStreamingText }
        const newStreamingText = { ...state.streamingText }
        const newStreamingTerminalText = { ...state.streamingTerminalText }
        const newStreamingStatus = { ...state.streamingStatus }
        const newStreamingGeneration = { ...state.streamingGeneration }
        const newSseLink = { ...state.sseLink }
        const newMessageStates = { ...state.messageStates }
        const newExecutionStreaming = { ...state.executionStreaming }

        for (const sessionId of candidateSessions) {
          if (!activeSessionIds.has(sessionId)) {
            delete newTabEvents[sessionId]
            delete newTabEventIndices[sessionId]
            delete newTabHasMore[sessionId]
            delete newTabHistoryPagination[sessionId]
            delete newTabHistoryLoaded[sessionId]
            delete newCompletedStreaming[sessionId]
            delete newStreamingText[sessionId]
            delete newStreamingTerminalText[sessionId]
            delete newStreamingStatus[sessionId]
            delete newStreamingGeneration[sessionId]
            delete newSseLink[sessionId]
            delete newMessageStates[sessionId]
            delete newExecutionStreaming[sessionId]
            purgeSessionSideState(sessionId)
            orphanCount++
          }
        }

        if (orphanCount > 0) {
          logger.debug('ChatStore', `Cleaned up ${orphanCount} orphaned tabEvent entries`)
          set({
            tabEvents: newTabEvents,
            tabEventIndices: newTabEventIndices,
            tabHasMoreOlderEvents: newTabHasMore,
            tabHistoryPagination: newTabHistoryPagination,
            tabHistoryLoaded: newTabHistoryLoaded,
            completedStreamingText: newCompletedStreaming,
            streamingText: newStreamingText,
            streamingTerminalText: newStreamingTerminalText,
            streamingStatus: newStreamingStatus,
            streamingGeneration: newStreamingGeneration,
            sseLink: newSseLink,
            messageStates: newMessageStates,
            executionStreaming: newExecutionStreaming,
          })
        }
      },

      // Bound renderer JS heap over multi-hour sessions by evicting cached event arrays
      // for the oldest idle background sessions while keeping active, streaming, live-SSE,
      // and provisional sessions pinned. Enforces session-count, total inactive event-count,
      // and total inactive text-char budgets so switching among <=8 heavy tabs still stays
      // bounded. Evicted tabs rehydrate cleanly on revisit (#8288, #8690).
      evictInactiveSessionEvents: (
        maxInactive: number = MAX_RETAINED_INACTIVE_SESSIONS,
        maxInactiveEvents: number = MAX_RETAINED_INACTIVE_EVENTS,
        maxInactiveChars: number = MAX_RETAINED_INACTIVE_TEXT_CHARS,
      ) => {
        const sessionLimit = Math.max(0, maxInactive)
        const eventLimit = Math.max(0, maxInactiveEvents)
        const charLimit = Math.max(0, maxInactiveChars)
        const state = get()
        const retainedSessions = new Set<string>([
          ...Object.keys(state.tabEvents),
          ...Object.keys(state.completedStreamingText),
          ...Object.keys(state.streamingTerminalText),
        ])
        if (retainedSessions.size === 0) return 0

        const pinned = new Set<string>()
        if (state.sessionId) pinned.add(state.sessionId)
        const activeSessionId = state.activeTabId ? state.chatTabs[state.activeTabId]?.sessionId : undefined
        if (activeSessionId) pinned.add(activeSessionId)
        for (const tab of Object.values(state.chatTabs)) {
          if (tab.sessionId && (tab.isStreaming || tab.hasRunningBgAgents || tab.isSyntheticTurn)) {
            pinned.add(tab.sessionId)
          }
        }
        for (const sid of Object.keys(state.sseConnections)) pinned.add(sid)
        for (const sid of Object.keys(state.streamingText)) {
          if (state.streamingText[sid]) pinned.add(sid)
        }
        for (const sid of Object.keys(state.streamingStatus)) {
          if (state.streamingStatus[sid]) pinned.add(sid)
        }
        for (const [sid, active] of Object.entries(state.streamingTerminalActive)) {
          if (active) pinned.add(sid)
        }
        for (const [sid, pending] of Object.entries(_pendingStreamingChunks)) {
          if (pending && pending.length > 0) pinned.add(sid)
        }
        for (const [sid, buffered] of _eventBatchBuffers.entries()) {
          if (buffered.length > 0) pinned.add(sid)
        }
        for (const [sid, events] of Object.entries(state.tabEvents)) {
          if (!pinned.has(sid) && events.some(isProvisionalSessionEvent)) {
            pinned.add(sid)
          }
        }

        const evictable: Array<{ sid: string; eventCount: number; chars: number }> = []
        let inactiveEventsTotal = 0
        let inactiveCharsTotal = 0
        for (const sid of retainedSessions) {
          if (pinned.has(sid)) continue
          const events = state.tabEvents[sid]
          const eventCount = events?.length ?? 0
          const chars = getSessionEstimatedChars(
            sid,
            events,
            state.completedStreamingText[sid],
            state.streamingTerminalText[sid],
          )
          evictable.push({ sid, eventCount, chars })
          inactiveEventsTotal += eventCount
          inactiveCharsTotal += chars
        }

        const overSessions = evictable.length > sessionLimit
        const overEvents = inactiveEventsTotal > eventLimit
        const overChars = inactiveCharsTotal > charLimit
        if (!overSessions && !overEvents && !overChars) return 0

        evictable.sort((a, b) => (sessionLastAccessedAt.get(a.sid) ?? 0) - (sessionLastAccessedAt.get(b.sid) ?? 0))
        const toEvict: string[] = []
        let remainingCount = evictable.length
        let remainingEvents = inactiveEventsTotal
        let remainingChars = inactiveCharsTotal
        for (const item of evictable) {
          if (remainingCount <= sessionLimit && remainingEvents <= eventLimit && remainingChars <= charLimit) {
            break
          }
          toEvict.push(item.sid)
          remainingCount -= 1
          remainingEvents -= item.eventCount
          remainingChars -= item.chars
        }
        if (toEvict.length === 0) return 0

        let totalEventsBefore = 0
        for (const events of Object.values(state.tabEvents)) totalEventsBefore += events.length

        const newTabEvents = { ...state.tabEvents }
        const newTabEventIndices = { ...state.tabEventIndices }
        const newTabHasMore = { ...state.tabHasMoreOlderEvents }
        const newTabHistoryPagination = { ...state.tabHistoryPagination }
        const newTabHistoryLoaded = { ...state.tabHistoryLoaded }
        const newCompletedStreaming = { ...state.completedStreamingText }
        const newStreamingTerminalText = { ...state.streamingTerminalText }
        const newLastStreamingChunkIndex = { ...state.lastStreamingChunkIndex }
        const newLastStreamingTerminalChunkIndex = { ...state.lastStreamingTerminalChunkIndex }
        const newMessageStates = { ...state.messageStates }

        let evictedEvents = 0
        for (const sid of toEvict) {
          evictedEvents += newTabEvents[sid]?.length ?? 0
          delete newTabEvents[sid]
          delete newTabEventIndices[sid]
          delete newTabHasMore[sid]
          delete newTabHistoryPagination[sid]
          delete newTabHistoryLoaded[sid]
          delete newCompletedStreaming[sid]
          delete newStreamingTerminalText[sid]
          delete newLastStreamingChunkIndex[sid]
          delete newLastStreamingTerminalChunkIndex[sid]
          delete newMessageStates[sid]
          purgeSessionSideState(sid)
        }

        const totalEventsAfter = Math.max(0, totalEventsBefore - evictedEvents)
        const retainedCount = retainedSessions.size - toEvict.length
        const reasons: string[] = []
        if (overSessions) reasons.push('sessions')
        if (overEvents) reasons.push('events')
        if (overChars) reasons.push('chars')
        set({
          tabEvents: newTabEvents,
          tabEventIndices: newTabEventIndices,
          tabHasMoreOlderEvents: newTabHasMore,
          tabHistoryPagination: newTabHistoryPagination,
          tabHistoryLoaded: newTabHistoryLoaded,
          completedStreamingText: newCompletedStreaming,
          streamingTerminalText: newStreamingTerminalText,
          lastStreamingChunkIndex: newLastStreamingChunkIndex,
          lastStreamingTerminalChunkIndex: newLastStreamingTerminalChunkIndex,
          messageStates: newMessageStates,
        })
        console.info(
          `[CHAT_STORE_MEM] event=evict_inactive_sessions evicted=${toEvict.length} retained=${retainedCount} total_events_before=${totalEventsBefore} total_events_after=${totalEventsAfter} inactive_chars_before=${inactiveCharsTotal} inactive_chars_after=${Math.max(0, remainingChars)} reason=${reasons.join('+')}`,
        )
        return toEvict.length
      },

      getTabLastEventIndex: (sessionId: string) => {
        const state = get()
        return state.tabEventIndices[sessionId] ?? -1
      },
      
      setTabLastEventIndex: (sessionId: string, index: number) => {
        // PERF: skip state update when index hasn't changed (avoids unnecessary re-renders)
        if (get().tabEventIndices[sessionId] === index) return
        set((state) => ({
          tabEventIndices: {
            ...state.tabEventIndices,
            [sessionId]: index
          }
        }))
      },
      
      getTabHasMoreOlderEvents: (sessionId: string) => {
        const state = get()
        return state.tabHasMoreOlderEvents[sessionId] ?? false
      },
      
      setTabHasMoreOlderEvents: (sessionId: string, hasMore: boolean) => {
        if (get().tabHasMoreOlderEvents[sessionId] === hasMore) return
        set((state) => ({
          tabHasMoreOlderEvents: {
            ...state.tabHasMoreOlderEvents,
            [sessionId]: hasMore
          }
        }))
      },

      markTabHistoryLoaded: (sessionId) => {
        if (get().tabHistoryLoaded[sessionId]) return
        set((state) => ({ tabHistoryLoaded: { ...state.tabHistoryLoaded, [sessionId]: true } }))
      },
      getTabHistoryPagination: (sessionId: string) => get().tabHistoryPagination[sessionId],

      setTabHistoryPagination: (sessionId, pagination) => {
        const current = get().tabHistoryPagination[sessionId]
        if (
          (pagination === null && current === undefined) ||
          (pagination !== null && current?.hasMore === pagination.hasMore && current?.nextOffset === pagination.nextOffset && current?.compact === pagination.compact)
        ) return
        set((state) => {
          const next = { ...state.tabHistoryPagination }
          if (pagination === null) {
            delete next[sessionId]
          } else {
            next[sessionId] = pagination
          }
          return { tabHistoryPagination: next }
        })
      },

      // User message actions
      setCurrentUserMessage: (message) => {
        set({ currentUserMessage: message })
      },

      setShowUserMessage: (show) => {
        set({ showUserMessage: show })
      },

      // Session actions
      setSessionId: (id) => {
        set({ sessionId: id })
      },

      setHasActiveChat: (active) => {
        set({ hasActiveChat: active })
      },

      // UI actions
      setAutoScroll: (autoScroll) => {
        set({ autoScroll })
      },

      setEventViewModePreference: (viewMode) => {
        set({ eventViewModePreference: normalizeEventViewMode(viewMode) })
      },

      setTerminalCenterOpen: (open) => {
        set({ terminalCenterOpen: open })
      },

      toggleTerminalCenterOpen: () => {
        set((state) => ({ terminalCenterOpen: !state.terminalCenterOpen }))
      },

      // Response actions
      setFinalResponse: (response) => {
        set({ finalResponse: response })
      },

      setIsCompleted: (completed) => {
        set({ isCompleted: completed })
        // Auto-update isStreaming: if completed, stop streaming
        if (completed) {
          const state = get()
          if (state.isStreaming) {
            set({ isStreaming: false })
          }
        }
      },

      // Loading actions
      setIsLoadingHistory: (loading) => {
        set({ isLoadingHistory: loading })
      },

      setIsApprovingWorkflow: (loading) => {
        set({ isApprovingWorkflow: loading })
      },

      beginWorkflowSessionRestore: (sessionId) => {
        if (!sessionId) return
        set((state) => ({
          restoringWorkflowSessions: {
            ...state.restoringWorkflowSessions,
            [sessionId]: (state.restoringWorkflowSessions[sessionId] ?? 0) + 1,
          },
        }))
      },

      endWorkflowSessionRestore: (sessionId) => {
        if (!sessionId) return
        set((state) => {
          const current = state.restoringWorkflowSessions[sessionId] ?? 0
          if (current <= 1) {
            const next = { ...state.restoringWorkflowSessions }
            delete next[sessionId]
            return { restoringWorkflowSessions: next }
          }
          return {
            restoringWorkflowSessions: {
              ...state.restoringWorkflowSessions,
              [sessionId]: current - 1,
            },
          }
        })
      },

      // Session management actions
      setSessionState: (state) => {
        set({ sessionState: state })
      },

      setIsCheckingActiveSessions: (checking) => {
        set({ isCheckingActiveSessions: checking })
      },

      // Workflow execution actions
      setCurrentWorkflowPhase: (phase) => {
        set({ currentWorkflowPhase: phase })
      },

      setCurrentWorkflowQueryId: (id) => {
        set({ currentWorkflowQueryId: id })
      },

      // Toast actions
      addToast: (message, type) => {
        const id = `${Date.now()}-${Math.random().toString(36).slice(2, 8)}`
        set((state) => ({
          toasts: [...state.toasts, { id, message, type }]
        }))
      },

      removeToast: (id) => {
        set((state) => ({
          toasts: state.toasts.filter(toast => toast.id !== id)
        }))
      },

      clearToasts: () => {
        set({ toasts: [] })
      },

      setStreamingGeneration: (sessionId, id, sequence, nativeBlock) => set(state => {
        if (id && typeof sequence === 'number' && sequence > 0) {
          const current = state.streamingGeneration[sessionId]
          if (current?.id === id && current.sequence === sequence && current.nativeBlock === nativeBlock) return state
          return { streamingGeneration: { ...state.streamingGeneration, [sessionId]: { id, sequence, nativeBlock } } }
        }
        if (!state.streamingGeneration[sessionId]) return state
        const next = { ...state.streamingGeneration }; delete next[sessionId]
        return { streamingGeneration: next }
      }),

      // Streaming text actions
      // Only parent agent streaming is processed - sub-agent streaming is filtered out in ChatArea
      appendStreamingChunk: (sessionId: string, chunkIndex: number, chunk: string, meta?: StreamingChunkMeta) => {
        if (typeof chunk !== 'string' || !chunk) return
        touchSessionAccess(sessionId)

        // Reset the inactivity auto-clear timer.
        armStreamingInactivityClear(sessionId)

        // Coalesce rapid streaming chunks so the live Markdown row and Virtuoso
        // measurements don't re-run at 60 Hz during active generation (#7898).
        // First chunk of a turn still flushes in 16 ms; ongoing chunks coalesce at 65 ms.
        ;(_pendingStreamingChunks[sessionId] ||= []).push({ chunkIndex, chunk, meta })
        const stats = (_streamingPerfStats[sessionId] ||= { chunks: 0, flushes: 0 })
        stats.chunks += 1
        const isFirstChunk = !get().streamingText[sessionId] || chunkIndex === 0 || chunkIndex === 1
        scheduleStreamingFlush(isFirstChunk ? STREAMING_FIRST_CHUNK_FLUSH_MS : STREAMING_COALESCE_FLUSH_MS)
      },

      flushStreamingChunks: (sessionId?: string) => {
        const sessions = sessionId ? [sessionId] : Object.keys(_pendingStreamingChunks)
        const work = sessions
          .map(id => [id, _pendingStreamingChunks[id]] as const)
          .filter(([, pending]) => pending && pending.length > 0)
        for (const [id] of work) delete _pendingStreamingChunks[id]
        if (work.length === 0) return
        set((initial) => {
          // Mutate shallow-cloned working maps once per batch instead of cloning full ChatState per chunk.
          const working: ChatState = {
            ...initial,
            streamingText: { ...initial.streamingText },
            streamingStatus: { ...initial.streamingStatus },
            streamingChatUIMode: { ...initial.streamingChatUIMode },
            lastStreamingChunkIndex: { ...initial.lastStreamingChunkIndex },
            completedStreamingText: { ...initial.completedStreamingText },
          }
          let changed = false
          for (const [id, pending] of work) {
            let sessionChanged = false
            for (const piece of pending!) {
              const patch = applyStreamingChunk(working, id, piece.chunkIndex, piece.chunk, piece.meta)
              if (Object.keys(patch).length === 0) continue
              changed = true
              sessionChanged = true
              if (patch.streamingText) working.streamingText = patch.streamingText
              if (patch.streamingStatus) working.streamingStatus = patch.streamingStatus
              if (patch.streamingChatUIMode) working.streamingChatUIMode = patch.streamingChatUIMode
              if (patch.lastStreamingChunkIndex) working.lastStreamingChunkIndex = patch.lastStreamingChunkIndex
              if (patch.completedStreamingText) working.completedStreamingText = patch.completedStreamingText
            }
            if (sessionChanged && _streamingPerfStats[id]) {
              _streamingPerfStats[id].flushes += 1
            }
          }
          if (!changed) return initial
          return {
            streamingText: working.streamingText,
            streamingStatus: working.streamingStatus,
            streamingChatUIMode: working.streamingChatUIMode,
            lastStreamingChunkIndex: working.lastStreamingChunkIndex,
            completedStreamingText: working.completedStreamingText,
          }
        })
      },

      setStreamingTerminalSnapshot: (sessionId: string, chunkIndex: number, chunk: string) => {
        if (typeof chunk !== 'string' || !chunk) return

        set((state) => {
          const lastIndex = state.lastStreamingTerminalChunkIndex[sessionId] ?? -1
          if (chunkIndex >= 0 && chunkIndex <= lastIndex) {
            return state
          }
          const newStreamingStatus = { ...state.streamingStatus }
          delete newStreamingStatus[sessionId]
          return {
            streamingTerminalText: {
              ...state.streamingTerminalText,
              [sessionId]: chunk
            },
            streamingTerminalActive: {
              ...state.streamingTerminalActive,
              [sessionId]: true
            },
            streamingStatus: newStreamingStatus,
            lastStreamingTerminalChunkIndex: {
              ...state.lastStreamingTerminalChunkIndex,
              [sessionId]: chunkIndex
            }
          }
        })
      },

      setStreamingTerminalActive: (sessionId: string, active: boolean) => {
        set((state) => {
          const nextStreamingTerminalActive = { ...state.streamingTerminalActive }
          if (active) {
            nextStreamingTerminalActive[sessionId] = true
          } else {
            delete nextStreamingTerminalActive[sessionId]
          }
          return { streamingTerminalActive: nextStreamingTerminalActive }
        })
      },

      setTerminalOutputOpen: (sessionId: string, open: boolean) => {
        set((state) => {
          if (!sessionId || state.terminalOutputOpen[sessionId] === open) return state
          return {
            terminalOutputOpen: {
              ...state.terminalOutputOpen,
              [sessionId]: open,
            },
          }
        })
      },

      toggleTerminalOutputOpen: (sessionId: string) => {
        set((state) => {
          if (!sessionId) return state
          const current = state.terminalOutputOpen[sessionId] ?? true
          return {
            terminalOutputOpen: {
              ...state.terminalOutputOpen,
              [sessionId]: !current,
            },
          }
        })
      },

      clearStreamingText: (sessionId: string) => {
        useChatStore.getState().flushStreamingChunks(sessionId)
        const streamPerf = _streamingPerfStats[sessionId]
        delete _streamingPerfStats[sessionId]
        if (streamPerf && streamPerf.flushes > 0) {
          console.info(
            `[MESSAGE_LIST_PERF] event=stream_coalesce chunks=${streamPerf.chunks} flushes=${streamPerf.flushes} coalesce_ms=${STREAMING_COALESCE_FLUSH_MS}`
          )
        }
        // Cancel any pending inactivity timer
        if (_streamingInactivityTimers[sessionId]) {
          clearTimeout(_streamingInactivityTimers[sessionId])
          delete _streamingInactivityTimers[sessionId]
        }
        set((state) => {
          const newChatUIMode = { ...state.streamingChatUIMode }
          delete newChatUIMode[sessionId]
          const newStreamingText = { ...state.streamingText }
          const currentText = newStreamingText[sessionId]
          delete newStreamingText[sessionId]
          const newStreamingStatus = { ...state.streamingStatus }
          delete newStreamingStatus[sessionId]
          const newLastIdx = { ...state.lastStreamingChunkIndex }
          delete newLastIdx[sessionId]
          // Preserve completed streaming text so it stays visible after generation ends.
          // APPEND to existing (don't replace) so multiple thinking rounds accumulate.
          const newCompletedStreamingText = { ...state.completedStreamingText }
          if (currentText) {
            const existing = newCompletedStreamingText[sessionId]
            const nextCompletedText = existing
              ? existing + '\n\n---\n\n' + currentText
              : currentText
            newCompletedStreamingText[sessionId] = capCompletedStreamingText(nextCompletedText)
          }
          return {
            streamingText: newStreamingText,
            streamingChatUIMode: newChatUIMode,
            streamingStatus: newStreamingStatus,
            lastStreamingChunkIndex: newLastIdx,
            completedStreamingText: newCompletedStreamingText
          }
        })
      },

      clearStreamingTerminal: (sessionId: string) => {
        set((state) => {
          const newStreamingTerminalText = { ...state.streamingTerminalText }
          delete newStreamingTerminalText[sessionId]
          const newStreamingTerminalActive = { ...state.streamingTerminalActive }
          delete newStreamingTerminalActive[sessionId]
          const newLastTerminalIdx = { ...state.lastStreamingTerminalChunkIndex }
          delete newLastTerminalIdx[sessionId]
          return {
            streamingTerminalText: newStreamingTerminalText,
            streamingTerminalActive: newStreamingTerminalActive,
            lastStreamingTerminalChunkIndex: newLastTerminalIdx
          }
        })
      },

      clearStreamingStatus: (sessionId: string) => {
        set((state) => {
          const newStreamingStatus = { ...state.streamingStatus }
          delete newStreamingStatus[sessionId]
          return { streamingStatus: newStreamingStatus }
        })
      },

      // Delegation streaming text actions
      appendDelegationStreamingChunk: (delegationId: string, chunkIndex: number, chunk: string) => {
        if (typeof chunk !== 'string' || !chunk) return
        set((state) => {
          let lastIndex = state.lastDelegationChunkIndex[delegationId] ?? -1
          let currentText = state.delegationStreamingText[delegationId] || ''

          // Auto-reset if we see chunk 0 or 1 (start of new generation)
          if (chunkIndex === 0 || chunkIndex === 1) {
            lastIndex = -1
            currentText = ''
          }

          // Deduplicate: skip chunks already processed
          if (chunkIndex >= 0 && chunkIndex <= lastIndex) {
            return state
          }

          return {
            delegationStreamingText: {
              ...state.delegationStreamingText,
              [delegationId]: currentText + chunk
            },
            lastDelegationChunkIndex: {
              ...state.lastDelegationChunkIndex,
              [delegationId]: chunkIndex
            }
          }
        })
      },

      clearDelegationStreamingText: (delegationId: string) => {
        set((state) => {
          const newText = { ...state.delegationStreamingText }
          delete newText[delegationId]
          const newIdx = { ...state.lastDelegationChunkIndex }
          delete newIdx[delegationId]
          return { delegationStreamingText: newText, lastDelegationChunkIndex: newIdx }
        })
      },

      appendExecutionStreamingChunk: (sessionId: string, executionId: string, chunkIndex: number, chunk: string) => {
        if (typeof chunk !== 'string' || !chunk || !executionId) return

        if (_executionStreamingInactivityTimers[executionId]) {
          clearTimeout(_executionStreamingInactivityTimers[executionId])
        }
        _executionStreamingInactivityTimers[executionId] = setTimeout(() => {
          const current = useChatStore.getState().executionStreaming[executionId]
          if (current?.text || current?.status) {
            useChatStore.getState().clearExecutionStreamingText(executionId)
          }
          delete _executionStreamingInactivityTimers[executionId]
        }, STREAMING_INACTIVITY_MS)

        set((state) => {
          const existing = state.executionStreaming[executionId]
          let lastIndex = existing?.lastChunkIndex ?? -1
          let currentText = existing?.text || ''

          if (chunkIndex === 0 || chunkIndex === 1) {
            lastIndex = -1
            currentText = ''
          }

          if (chunkIndex >= 0 && chunkIndex <= lastIndex) {
            return state
          }

          const { statusText, text } = splitStreamingStatusAndText(chunk)
          const isTerminalScreenText = looksLikeTerminalScreenText(text || chunk)
          const safeText = isTerminalScreenText ? '' : text
          const effectiveStatusText = statusText || (isTerminalScreenText ? 'Agent is working' : undefined)
          const next: ExecutionStreamingActivity = {
            sessionId,
            executionId,
            text: currentText + safeText,
            status: effectiveStatusText,
            lastChunkIndex: chunkIndex,
            updatedAt: Date.now(),
          }

          return {
            executionStreaming: {
              ...state.executionStreaming,
              [executionId]: next,
            },
          }
        })
      },

      clearExecutionStreamingText: (executionId: string) => {
        if (_executionStreamingInactivityTimers[executionId]) {
          clearTimeout(_executionStreamingInactivityTimers[executionId])
          delete _executionStreamingInactivityTimers[executionId]
        }
        set((state) => {
          const next = { ...state.executionStreaming }
          delete next[executionId]
          return { executionStreaming: next }
        })
      },

      clearExecutionStreamingStatus: (executionId: string) => {
        set((state) => {
          const current = state.executionStreaming[executionId]
          if (!current?.status) return state
          return {
            executionStreaming: {
              ...state.executionStreaming,
              [executionId]: { ...current, status: undefined, updatedAt: Date.now() },
            },
          }
        })
      },

      // SSE connection management
      connectSSE: (sessionId, onMessage, onStatus, onError, durableChat = true) => {
        if (getChatAccessNotice(sessionId)) return
        const identity = captureChatIdentity()
        const state = get()
        // Close existing connection for this session if any
        if (state.sseConnections[sessionId]) {
          state.sseConnections[sessionId].close()
        }
        const storedLastIndex = state.tabEventIndices[sessionId] ?? 0
        const lastIndex = durableChat
          ? durableStreamStartCursor(storedLastIndex, state.tabEvents[sessionId] || [])
          : (storedLastIndex < 0 ? 0 : storedLastIndex)
        const conn = new SSEConnection(sessionId, lastIndex, {
          onMessage: message => { if (isChatIdentityCurrent(identity)) onMessage(message) },
          onStatusUpdate: message => { if (isChatIdentityCurrent(identity)) onStatus(message) },
          onForbidden: () => { if (isChatIdentityCurrent(identity) && get().sseConnections[sessionId] === conn) get().disconnectSSE(sessionId) },
          onError: () => {
            if (!isChatIdentityCurrent(identity)) return
            // Fallback to polling on persistent SSE errors
            logger.warn('ChatStore', `SSE fallback triggered for session ${sessionId}, falling back to polling`)
            // Remove the failed SSE connection
            set((s) => {
              const conns = { ...s.sseConnections }
              delete conns[sessionId]
              const link = { ...s.sseLink }
              delete link[sessionId]
              return { sseConnections: conns, sseLink: link }
            })
            onError?.()
          },
          onOpen: () => {
            logger.debug('ChatStore', `SSE connected for session ${sessionId}`)
          },
          onConnection: link => {
            if (!isChatIdentityCurrent(identity) || get().sseLink[sessionId] === link) return
            set(s => ({ sseLink: { ...s.sseLink, [sessionId]: link } }))
          },
          onDiagnostic: (kind, detail) => reportClientEvent(kind, { conversation: sessionId, detail }),
          onMessageState: message => {
            if (isChatIdentityCurrent(identity)) set(s => ({ messageStates: { ...s.messageStates, [sessionId]: message } }))
          },
          // The cursor fell behind the server's cache: show its snapshot instead of appending.
          onSnapshot: snapshot => {
            if (!isChatIdentityCurrent(identity)) return
            get().setTabEvents(sessionId, snapshot.events as PollingEvent[])
            get().setTabLastEventIndex(sessionId, snapshot.last_seq)
            if (snapshot.session_status || snapshot.state?.state === 'idle') {
              onStatus({
                session_status: snapshot.session_status ?? 'inactive',
                display_status: snapshot.display_status ?? 'idle',
                runtime_state: snapshot.runtime_state,
              })
            }
          },
          onPresence: msg => {
            if (!isChatIdentityCurrent(identity)) return
            window.dispatchEvent(new CustomEvent('agentworks:chat-presence', { detail: { sessionId, people: Array.isArray(msg?.people) ? msg.people : [] } }))
          },
        }, durableChat)
        set((s) => ({
          sseConnections: { ...s.sseConnections, [sessionId]: conn },
        }))
      },

      disconnectSSE: (sessionId) => {
        const state = get()
        const conn = state.sseConnections[sessionId]
        if (conn) {
          conn.close()
          set((s) => {
            const conns = { ...s.sseConnections }
            delete conns[sessionId]
            const link = { ...s.sseLink }
            delete link[sessionId]
            return { sseConnections: conns, sseLink: link }
          })
        }
      },

      disconnectAllSSE: () => {
        const state = get()
        Object.values(state.sseConnections).forEach((conn) => conn.close())
        set({ sseConnections: {}, sseLink: {} })
      },

      // Reset a single tab's chat session without touching other tabs (used by prototype "New Chat")
      resetTabChat: (tabId: string, nextSessionId?: string) => {
        const state = get()
        const tab = state.chatTabs[tabId]
        if (!tab) return

        const oldSessionId = tab.sessionId
        const newSessionId = nextSessionId || randomUUID()

        // Stop any streaming + close SSE for this tab
        if (oldSessionId) {
          if (state.sseConnections[oldSessionId]) state.sseConnections[oldSessionId].close()
          purgeSessionSideState(oldSessionId)
        }

        // Clear per-session data and assign a new session ID
        set((s) => {
          const newTabEvents = { ...s.tabEvents }
          const newTabEventIndices = { ...s.tabEventIndices }
          const newTabHistoryLoaded = { ...s.tabHistoryLoaded }
          const newTabHasMore = { ...s.tabHasMoreOlderEvents }
          const newTabHistoryPagination = { ...s.tabHistoryPagination }
          const newStreamingText = { ...s.streamingText }
          const newStreamingGeneration = { ...s.streamingGeneration }
          const newStreamingChatUIMode = { ...s.streamingChatUIMode }
          const newStreamingStatus = { ...s.streamingStatus }
          const newStreamingTerminalText = { ...s.streamingTerminalText }
          const newStreamingTerminalActive = { ...s.streamingTerminalActive }
          const newTerminalOutputOpen = { ...s.terminalOutputOpen }
          const newLastStreamingChunkIndex = { ...s.lastStreamingChunkIndex }
          const newLastStreamingTerminalChunkIndex = { ...s.lastStreamingTerminalChunkIndex }
          const newCompletedStreamingText = { ...s.completedStreamingText }
          const newExecutionStreaming = { ...s.executionStreaming }
          const newSSE = { ...s.sseConnections }
          const newSseLink = { ...s.sseLink }
          const newMessageStates = { ...s.messageStates }
          if (oldSessionId) {
            delete newTabEvents[oldSessionId]
            delete newTabEventIndices[oldSessionId]
            delete newTabHistoryLoaded[oldSessionId]
            delete newTabHasMore[oldSessionId]
            delete newTabHistoryPagination[oldSessionId]
            delete newStreamingText[oldSessionId]
            delete newStreamingGeneration[oldSessionId]
            delete newStreamingChatUIMode[oldSessionId]
            delete newStreamingStatus[oldSessionId]
            delete newStreamingTerminalText[oldSessionId]
            delete newStreamingTerminalActive[oldSessionId]
            delete newTerminalOutputOpen[oldSessionId]
            delete newLastStreamingChunkIndex[oldSessionId]
            delete newLastStreamingTerminalChunkIndex[oldSessionId]
            delete newCompletedStreamingText[oldSessionId]
            for (const [executionId, activity] of Object.entries(newExecutionStreaming)) {
              if (activity.sessionId === oldSessionId) {
                if (_executionStreamingInactivityTimers[executionId]) {
                  clearTimeout(_executionStreamingInactivityTimers[executionId])
                  delete _executionStreamingInactivityTimers[executionId]
                }
                delete newExecutionStreaming[executionId]
              }
            }
            delete newSSE[oldSessionId]
            delete newSseLink[oldSessionId]
            delete newMessageStates[oldSessionId]
          }
          return {
            chatTabs: {
              ...s.chatTabs,
              [tabId]: {
                ...tab,
                sessionId: newSessionId,
                isStreaming: false,
                lastStreamingStartedAt: undefined,
                // A new chat keeps the view the person was in: forcing the terminal view on every multi-agent tab sent Code's New chat
                // to the raw terminal (2026-10-03).
                viewMode: tab.viewMode,
                config: stripRestoreOnlyTabConfig(tab.config),
              },
            },
            tabEvents: newTabEvents,
            tabEventIndices: newTabEventIndices,
            tabHistoryLoaded: newTabHistoryLoaded,
            tabHasMoreOlderEvents: newTabHasMore,
            tabHistoryPagination: newTabHistoryPagination,
            streamingText: newStreamingText,
            streamingGeneration: newStreamingGeneration,
            streamingChatUIMode: newStreamingChatUIMode,
            streamingStatus: newStreamingStatus,
            streamingTerminalText: newStreamingTerminalText,
            streamingTerminalActive: newStreamingTerminalActive,
            terminalOutputOpen: newTerminalOutputOpen,
            lastStreamingChunkIndex: newLastStreamingChunkIndex,
            lastStreamingTerminalChunkIndex: newLastStreamingTerminalChunkIndex,
            completedStreamingText: newCompletedStreamingText,
            executionStreaming: newExecutionStreaming,
            sseConnections: newSSE,
            sseLink: newSseLink,
            messageStates: newMessageStates,
          }
        })
      },

      // Helper methods
      resetChatState: () => {
        const state = get()

        clearAllRuntimeTimersAndBuffers(state)

        // Close all tabs and stop sessions
        Object.values(state.chatTabs).forEach(async (tab) => {
          try {
            if (tab.isStreaming && tab.sessionId) {
              await agentApi.stopSession(tab.sessionId)
            }
          } catch (error) {
            logger.error('ChatStore', `Error cleaning up tab ${tab.tabId}:`, error)
          }
        })
        
        set({
          isStreaming: false,
          lastEventIndex: -1,
          pollingInterval: null,
          activeSessionsPollingInterval: null,
          pinnedHumanByTerminalMode: {},
          // Deprecated fields removed
          currentUserMessage: '',
          showUserMessage: true,
          sessionId: null,
          hasActiveChat: false,
          autoScroll: true,
          finalResponse: '',
          isCompleted: false,
          isLoadingHistory: false,
          isApprovingWorkflow: false,
          restoringWorkflowSessions: {},
          sessionState: 'loading',
          isCheckingActiveSessions: false,
          currentWorkflowPhase: 'planning' as WorkflowPhase,
          currentWorkflowQueryId: null,
          toasts: [],
          chatTabs: {},
          activeTabId: null,
          tabLastViewedCounts: {},
          tabEvents: {},
          tabHistoryLoaded: {},
          tabEventIndices: {},
          tabHasMoreOlderEvents: {},
          tabHistoryPagination: {},
          tabSessionStatus: {},
          streamingText: {},
          streamingGeneration: {},
          streamingChatUIMode: {},
          streamingStatus: {},
          streamingTerminalText: {},
          streamingTerminalActive: {},
          terminalOutputOpen: {},
          lastStreamingChunkIndex: {},
          lastStreamingTerminalChunkIndex: {},
          completedStreamingText: {},
          delegationStreamingText: {},
          lastDelegationChunkIndex: {},
          executionStreaming: {},
          sseConnections: {},
          sseLink: {},
          messageStates: {},
        })

        // Clear the requiresNewChat flag after successful chat reset
        useAppStore.getState().clearRequiresNewChat()
      },

      discardChatStateForAccountChange: () => {
        invalidateChatIdentity()
        useMCPStore?.getState?.()?.reset?.()
        pendingActiveSessionsFetch = null
        const state = get()

        // A browser can be handed from one account to another. Close only the
        // local observers and timers — never call stopSession here, because a
        // tab restored from storage can belong to the user who just signed
        // out and their work must continue independently.
        clearAllRuntimeTimersAndBuffers(state)

        // Explicit discard removes this owner's cache. switchChatAccount
        // temporarily suppresses persistence during this reset so changing
        // accounts preserves the departing owner's saved tabs.
        useChatStore.persist.clearStorage()
        set({
          isStreaming: false,
          lastEventIndex: -1,
          pollingInterval: null,
          pinnedHumanByTerminalMode: {},
          currentUserMessage: '',
          showUserMessage: true,
          sessionId: null,
          hasActiveChat: false,
          autoScroll: true,
          finalResponse: '',
          isCompleted: false,
          isLoadingHistory: false,
          isApprovingWorkflow: false,
          restoringWorkflowSessions: {},
          sessionState: 'loading',
          isCheckingActiveSessions: false,
          currentWorkflowPhase: 'planning' as WorkflowPhase,
          currentWorkflowQueryId: null,
          toasts: [],
          chatTabs: {},
          activeTabId: null,
          tabLastViewedCounts: {},
          tabEvents: {},
          tabHistoryLoaded: {},
          tabEventIndices: {},
          tabHasMoreOlderEvents: {},
          tabHistoryPagination: {},
          tabSessionStatus: {},
          activeSessionsCache: [],
          elsewhereSessions: {},
          sessionRuntimeStates: {},
          activeSessionsCacheTimestamp: null,
          activeSessionsPollingInterval: null,
          workflowScheduleSummary: null,
          streamingText: {},
          streamingGeneration: {},
          streamingChatUIMode: {},
          streamingStatus: {},
          streamingTerminalText: {},
          streamingTerminalActive: {},
          terminalOutputOpen: {},
          lastStreamingChunkIndex: {},
          lastStreamingTerminalChunkIndex: {},
          completedStreamingText: {},
          delegationStreamingText: {},
          lastDelegationChunkIndex: {},
          executionStreaming: {},
          sseConnections: {},
          sseLink: {},
          messageStates: {},
        })
        useAppStore.getState().clearRequiresNewChat()
      },

      isAtBottom: (element) => {
        const threshold = 150 // Generous threshold so scrolling back down re-enables auto-scroll easily
        const isAtBottom = element.scrollTop + element.clientHeight >= element.scrollHeight - threshold

        return isAtBottom;
      },

      // Generic actions
      reset: () => {
        get().resetChatState()
      },

      setLoading: (loading) => {
        set({ isLoadingHistory: loading })
      },

      setError: (error) => {
        if (error) {
          get().addToast(error, 'error')
        }
      },
      
      // Tab management actions
      createChatTab: async (name: string, metadata?: ChatTab['metadata'], existingObserverId?: string, options?: { activate?: boolean }) => {
        const identity = captureChatIdentity()
        // Generate unique tab ID
        const timestamp = Date.now()
        const mode = metadata?.mode || 'multi-agent'

        if (mode === 'multi-agent' && !metadata?.agentProfileId) {
          throw new Error('Profile-less AgentWorks Chat has been removed; multi-agent tabs must be owned by a product profile')
        }

        // Product agent profiles have one tab per durable product conversation.
        // The conversation key is authoritative when present; workspace paths
        // and profile versions may change without creating a second chat.
        if (
          mode === 'multi-agent' &&
          metadata &&
          !metadata.agentProfileBuilder &&
          !metadata?.isViewOnly &&
          !metadata?.isScheduledRun &&
          !metadata?.isBotRun
        ) {
          const existing = Object.values(get().chatTabs).find(t =>
            t.metadata?.mode === 'multi-agent' &&
            // A product's permanent Builder is a blank launch surface, never
            // the durable conversation being created or restored. Reusing it
            // here would merge agentProfileBuilder:false into the Builder and
            // unpin it, then restoration would create a duplicate chat tab.
            t.metadata?.agentProfileBuilder !== true &&
            t.metadata?.isViewOnly !== true &&
            t.metadata?.isScheduledRun !== true &&
            t.metadata?.isBotRun !== true &&
            t.metadata?.agentProfileId === metadata.agentProfileId &&
            (metadata.agentProfileConversationKey
              ? (
                  t.metadata?.agentProfileConversationKey === metadata.agentProfileConversationKey ||
                  (!t.metadata?.agentProfileConversationKey && (
                    metadata.agentProfileProjectId
                      ? t.metadata?.agentProfileProjectId === metadata.agentProfileProjectId
                      : true
                  ))
                )
              : metadata.agentProfileWorkspace
                ? t.metadata?.agentProfileWorkspace === metadata.agentProfileWorkspace
                : true)
          )
          if (existing) {
            // Product manifests can opt an existing durable tab into a newer
            // chat contract. Merge the declarative binding on reuse so users
            // keep their existing conversation when a product is upgraded.
            set(state => ({
              chatTabs: {
                ...state.chatTabs,
                [existing.tabId]: {
                  ...state.chatTabs[existing.tabId],
                  metadata: { ...state.chatTabs[existing.tabId].metadata, ...metadata },
                },
              },
            }))
            // Restore binds the single tab to a specific backend session.
            if (existingObserverId && existingObserverId !== existing.sessionId) {
              get().updateTabSessionId(existing.tabId, existingObserverId)
            }
            if (options?.activate !== false) {
              set(state => ({
                activeTabId: existing.tabId,
                chatTabs: { ...state.chatTabs, ...seenOnOpen(state.chatTabs, state.activeTabId, existing.tabId, Date.now()) },
              }))
            }
            logger.debug('TabStore', `Reusing single multi-agent tab ${existing.tabId} (single-tab invariant)`)
            return existing.tabId
          }
        }

        const tabIdBase = mode === 'workflow' && metadata?.phaseId
          ? `phase_${metadata.phaseId}_${timestamp}`
          : `chat_${timestamp}`
        // Two independent lanes (for example Schedule + a product chat)
        // can be created in the same millisecond. Preserve the readable ID
        // shape while guaranteeing that the second tab cannot overwrite the
        // first in the chatTabs record.
        let tabId = tabIdBase
        let tabIdSuffix = 1
        while (get().chatTabs[tabId]) {
          tabId = `${tabIdBase}_${tabIdSuffix}`
          tabIdSuffix += 1
        }
        
        // Generate session ID for the new tab if not provided
        let sessionIdForTab: string | null = null
        
        if (existingObserverId) {
          // If existingObserverId is provided, treat it as sessionId
          sessionIdForTab = existingObserverId
          logger.debug('TabStore', `Using existing session ID for tab ${tabId}: ${sessionIdForTab}`)
        } else {
          // Generate new session ID
          sessionIdForTab = randomUUID()
          logger.debug('TabStore', `Generated new session ID for tab ${tabId}: ${sessionIdForTab}`)
        }
        
        assertChatIdentityCurrent(identity)
        // Get default config from current global state (mode-specific)
        const defaultConfig = getDefaultTabConfig(mode)
        if (metadata?.agentProfileId) {
          defaultConfig.selectedServers = ['NO_SERVERS']
          defaultConfig.selectedSkills = []
        }
        
        // Validate session ID before creating tab
        if (!sessionIdForTab || sessionIdForTab.trim() === '') {
          logger.error('TabStore', `Cannot create tab ${tabId} - sessionId is empty!`)
          throw new Error('Session ID is required but was not provided or is empty')
        }
        
        // Create tab with session ID
        const tab: ChatTab = {
          tabId,
          name,
          sessionId: sessionIdForTab,
          isStreaming: false,
          isCompleted: false,
          hasRunningBgAgents: false,
          isSyntheticTurn: false,
          canSteer: false,
          hideToolCalls: true,
          viewMode: normalizeEventViewMode(get().eventViewModePreference),
          config: defaultConfig, // Initialize with default config from global state
          createdAt: timestamp,
          lastAccessedAt: timestamp,
          lastViewedEventCount: 0, // @deprecated - kept for backwards compat
          lastViewedEventCounts: { micro: 0 }, // Initialize all modes to 0
          metadata
        }
        
        logger.debug('TabStore', `Creating tab with session ID:`, {
          tabId,
          name,
          sessionId: sessionIdForTab,
          hasSessionId: !!sessionIdForTab
        })
        
        set((state) => {
          const chatTabs = { ...state.chatTabs, [tabId]: tab }
          if (options?.activate === false) return { chatTabs }
          return { chatTabs: { ...chatTabs, ...seenOnOpen(chatTabs, state.activeTabId, tabId, timestamp) }, activeTabId: tabId }
        })
        
        // Verify the tab was stored correctly
        const storedTab = get().chatTabs[tabId]
        if (!storedTab) {
          logger.error('TabStore', `Tab ${tabId} was not stored in state!`)
          throw new Error('Failed to store tab in state')
        }
        if (!storedTab.sessionId) {
          logger.error('TabStore', `Tab ${tabId} stored but has no sessionId!`, storedTab)
          throw new Error('Tab stored without session ID')
        }
        
        logger.debug('TabStore', `Tab ${tabId} created and stored successfully with session ID: ${storedTab.sessionId}`)
        return tabId
      },
      
      switchTab: (tabId: string) => {
        const beforeSwitch = get()
        if (beforeSwitch.activeTabId !== tabId) noteViewSwitchActivation(beforeSwitch.chatTabs[tabId]?.metadata?.agentProfileConversationKey)
        // Touch previous active session first, then target session, so LRU keeps recent chats hot.
        if (beforeSwitch.activeTabId) touchSessionAccess(beforeSwitch.chatTabs[beforeSwitch.activeTabId]?.sessionId)
        touchSessionAccess(beforeSwitch.chatTabs[tabId]?.sessionId)
        // Use single atomic set() to avoid race conditions with stale state
        set((state) => {
          if (!state.chatTabs[tabId]) {
            logger.warn('TabStore', `Tab ${tabId} not found`)
            return state
          }

          const updates: Record<string, ChatTab> = {}
          let newTabEvents = state.tabEvents
          let newTabEventIndices = state.tabEventIndices
          let newTabHasMore = state.tabHasMoreOlderEvents
          let newTabHistoryPagination = state.tabHistoryPagination

          // Update previous active tab's lastViewedEventCounts before switching
          if (state.activeTabId && state.activeTabId !== tabId) {
            const previousTab = state.chatTabs[state.activeTabId]
            if (previousTab?.sessionId) {
              const events = state.tabEvents[previousTab.sessionId] || []
              const countsUnchanged =
                previousTab.lastViewedEventCount === events.length &&
                previousTab.lastViewedEventCounts !== undefined
              updates[state.activeTabId] = {
                ...previousTab,
                lastAccessedAt: Date.now(),
                lastViewedEventCount: events.length, // @deprecated - kept for compat
                lastViewedEventCounts: countsUnchanged
                  ? previousTab.lastViewedEventCounts
                  : computePerModeCounts(events),
              }
            }
          }

          // Update new tab's lastViewedEventCounts
          const newTab = state.chatTabs[tabId]
          if (newTab?.sessionId) {
            const events = state.tabEvents[newTab.sessionId] || []
            const countsUnchanged =
              newTab.lastViewedEventCount === events.length &&
              newTab.lastViewedEventCounts !== undefined
            updates[tabId] = {
              ...newTab,
              lastAccessedAt: Date.now(),
              hasUnreadCompletion: false,
              lastViewedEventCount: events.length, // @deprecated - kept for compat
              lastViewedEventCounts: countsUnchanged
                ? newTab.lastViewedEventCounts
                : computePerModeCounts(events),
            }
          } else if (newTab) {
            updates[tabId] = {
              ...newTab,
              lastAccessedAt: Date.now(),
              hasUnreadCompletion: false,
            }
          }

          // Clean up orphaned tab events (sessions no longer referenced by any tab)
          // without cloning state.chatTabs on every switch (#7609).
          const tabEventSessionIds = Object.keys(newTabEvents)
          let referencedSessionIds: Set<string> | null = null
          if (tabEventSessionIds.length > 0) {
            referencedSessionIds = new Set<string>()
            for (const key in state.chatTabs) {
              const sid = state.chatTabs[key]?.sessionId
              if (sid) referencedSessionIds.add(sid)
            }
          }
          let newTabHistoryLoaded = state.tabHistoryLoaded
          let newCompletedStreaming = state.completedStreamingText
          let newStreamingText = state.streamingText
          let newStreamingTerminalText = state.streamingTerminalText
          let newStreamingStatus = state.streamingStatus
          let newStreamingGeneration = state.streamingGeneration
          let newSseLink = state.sseLink
          let newMessageStates = state.messageStates
          let newExecutionStreaming = state.executionStreaming
          for (const sessionId of tabEventSessionIds) {
            if (referencedSessionIds && !referencedSessionIds.has(sessionId)) {
              if (newTabEvents === state.tabEvents) {
                newTabEvents = { ...newTabEvents }
                newTabEventIndices = { ...newTabEventIndices }
                newTabHasMore = { ...newTabHasMore }
                newTabHistoryPagination = { ...newTabHistoryPagination }
                newTabHistoryLoaded = { ...newTabHistoryLoaded }
                newCompletedStreaming = { ...newCompletedStreaming }
                newStreamingText = { ...newStreamingText }
                newStreamingTerminalText = { ...newStreamingTerminalText }
                newStreamingStatus = { ...newStreamingStatus }
                newStreamingGeneration = { ...newStreamingGeneration }
                newSseLink = { ...newSseLink }
                newMessageStates = { ...newMessageStates }
                newExecutionStreaming = { ...newExecutionStreaming }
              }
              purgeSessionSideState(sessionId)
              delete newTabEvents[sessionId]
              delete newTabEventIndices[sessionId]
              delete newTabHasMore[sessionId]
              delete newTabHistoryPagination[sessionId]
              delete newTabHistoryLoaded[sessionId]
              delete newCompletedStreaming[sessionId]
              delete newStreamingText[sessionId]
              delete newStreamingTerminalText[sessionId]
              delete newStreamingStatus[sessionId]
              delete newStreamingGeneration[sessionId]
              delete newSseLink[sessionId]
              delete newMessageStates[sessionId]
              delete newExecutionStreaming[sessionId]
              logger.debug('TabStore', `Cleaned up orphaned events for session ${sessionId}`)
            }
          }

          return {
            activeTabId: tabId,
            chatTabs: { ...state.chatTabs, ...updates },
            tabEvents: newTabEvents,
            tabEventIndices: newTabEventIndices,
            tabHistoryLoaded: newTabHistoryLoaded,
            tabHasMoreOlderEvents: newTabHasMore,
            tabHistoryPagination: newTabHistoryPagination,
            completedStreamingText: newCompletedStreaming,
            streamingText: newStreamingText,
            streamingTerminalText: newStreamingTerminalText,
            streamingStatus: newStreamingStatus,
            streamingGeneration: newStreamingGeneration,
            sseLink: newSseLink,
            messageStates: newMessageStates,
            executionStreaming: newExecutionStreaming,
          }
        })
        get().evictInactiveSessionEvents()
      },
      
      closeTab: async (tabId: string, stopSession: boolean = true, keepEvents: boolean = false) => {
        const identity = captureChatIdentity()
        let state = get()
        const tab = state.chatTabs[tabId]

        if (!tab) {
          logger.warn('TabStore', `Tab ${tabId} not found`)
          return
        }

        // A terminal close stops the chat and its background work even between
        // foreground turns. Explicit view-only close/minimize keeps it running.
        if (stopSession && tab.sessionId && !tab.metadata?.externalTransport) {
          try {
            await agentApi.stopSession(tab.sessionId)
          } catch (error) {
            logger.error('SessionStore', `Failed to stop session ${tab.sessionId}:`, error)
          }
        }

        if (!isChatIdentityCurrent(identity)) return
        // Other tabs and this tab's binding may change while stop is in flight.
        state = get()
        if (state.chatTabs[tabId]?.sessionId !== tab.sessionId) return

        // Dismiss session so it won't be auto-restored on page refresh (fire-and-forget)
        // Skip dismiss for workflow tabs — their sessions should remain restorable via DB
        // A tab its page feeds (a shared agent's chat) has no server session to dismiss. Nor has a teammate's chat
        // you only watch: its session is theirs, and the server refuses the dismiss (log noise on every project open).
        if (tab.sessionId && tab.metadata?.mode !== 'workflow' && !tab.metadata?.externalTransport && tab.metadata?.agentProfileTabCanWrite !== false) {
          logger.info('SessionStore', `Dismissing session ${tab.sessionId} (stopSession=${stopSession})`)
          agentApi.dismissSession(tab.sessionId).catch(error => {
            logger.error('SessionStore', `Failed to dismiss session ${tab.sessionId}:`, error)
          })
        } else if (!tab.sessionId) {
          logger.info('SessionStore', `Tab ${tabId} has no sessionId, skipping dismiss`)
        }

        // Check if any OTHER tab shares this sessionId (e.g., duplicate workflow tabs)
        // If so, don't disconnect SSE or clean up session-keyed resources — the other tab needs them
        const otherTabUsesSession = tab.sessionId && Object.values(state.chatTabs).some(
          t => t.tabId !== tabId && t.sessionId === tab.sessionId
        )

        // Disconnect SSE connection for this session (only if no other tab shares it)
        if (tab.sessionId && !otherTabUsesSession && state.sseConnections[tab.sessionId]) {
          state.sseConnections[tab.sessionId].close()
        }

        // Clear tab's events (by sessionId) unless keepEvents is true (e.g., for background workflows)
        let newTabEvents = state.tabEvents
        let newTabEventIndices = state.tabEventIndices
        if (!keepEvents && tab.sessionId && !otherTabUsesSession) {
          newTabEvents = { ...state.tabEvents }
          delete newTabEvents[tab.sessionId]
          newTabEventIndices = { ...state.tabEventIndices }
          delete newTabEventIndices[tab.sessionId]
        }

        // Remove tab
        let newTabs = { ...state.chatTabs }
        delete newTabs[tabId]

        // Switch to another tab if this was active
        let newActiveTabId = state.activeTabId
        if (state.activeTabId === tabId) {
          const remainingTabs = Object.values(newTabs).sort((a, b) => b.createdAt - a.createdAt)
          newActiveTabId = remainingTabs.length > 0 ? remainingTabs[0].tabId : null
          if (newActiveTabId) newTabs = { ...newTabs, ...seenOnOpen(newTabs, null, newActiveTabId, Date.now()) }
        }

        // Clean up all resources associated with this tab
        const updates: Partial<ChatState> = {
          chatTabs: newTabs,
          activeTabId: newActiveTabId,
          tabEvents: newTabEvents,
          tabEventIndices: newTabEventIndices
        }

        // Clean up SSE connection entry (only if no other tab shares the session)
        if (tab.sessionId && !otherTabUsesSession && state.sseConnections[tab.sessionId]) {
          const newConns = { ...state.sseConnections }
          delete newConns[tab.sessionId]
          updates.sseConnections = newConns
        }

        // Clean up session-keyed resources (only if no other tab shares the session)
        if (tab.sessionId && !otherTabUsesSession) {
          if (!keepEvents) {
            purgeSessionSideState(tab.sessionId)
          } else {
            clearPendingStreamingChunksForSession(tab.sessionId)
          }

          const newStreamingText = { ...state.streamingText }
          delete newStreamingText[tab.sessionId]
          updates.streamingText = newStreamingText

          const newStreamingGeneration = { ...state.streamingGeneration }
          delete newStreamingGeneration[tab.sessionId]
          updates.streamingGeneration = newStreamingGeneration

          const newStreamingChatUIMode = { ...state.streamingChatUIMode }
          delete newStreamingChatUIMode[tab.sessionId]
          updates.streamingChatUIMode = newStreamingChatUIMode

          const newStreamingTerminalText = { ...state.streamingTerminalText }
          delete newStreamingTerminalText[tab.sessionId]
          updates.streamingTerminalText = newStreamingTerminalText

          const newStreamingTerminalActive = { ...state.streamingTerminalActive }
          delete newStreamingTerminalActive[tab.sessionId]
          updates.streamingTerminalActive = newStreamingTerminalActive

          const newTerminalOutputOpen = { ...state.terminalOutputOpen }
          delete newTerminalOutputOpen[tab.sessionId]
          updates.terminalOutputOpen = newTerminalOutputOpen

          const newLastChunkIndex = { ...state.lastStreamingChunkIndex }
          delete newLastChunkIndex[tab.sessionId]
          updates.lastStreamingChunkIndex = newLastChunkIndex

          const newLastTerminalChunkIndex = { ...state.lastStreamingTerminalChunkIndex }
          delete newLastTerminalChunkIndex[tab.sessionId]
          updates.lastStreamingTerminalChunkIndex = newLastTerminalChunkIndex

          const newStreamingStatus = { ...state.streamingStatus }
          delete newStreamingStatus[tab.sessionId]
          updates.streamingStatus = newStreamingStatus

          const newCompletedStreamingText = { ...state.completedStreamingText }
          delete newCompletedStreamingText[tab.sessionId]
          updates.completedStreamingText = newCompletedStreamingText

          const newSseLink = { ...state.sseLink }
          delete newSseLink[tab.sessionId]
          updates.sseLink = newSseLink

          const newMessageStates = { ...state.messageStates }
          delete newMessageStates[tab.sessionId]
          updates.messageStates = newMessageStates

          const newExecutionStreaming = { ...state.executionStreaming }
          for (const [executionId, activity] of Object.entries(newExecutionStreaming)) {
            if (activity.sessionId === tab.sessionId) {
              if (_executionStreamingInactivityTimers[executionId]) {
                clearTimeout(_executionStreamingInactivityTimers[executionId])
                delete _executionStreamingInactivityTimers[executionId]
              }
              delete newExecutionStreaming[executionId]
            }
          }
          updates.executionStreaming = newExecutionStreaming

          if (!keepEvents) {
            const newHistoryLoaded = { ...state.tabHistoryLoaded }
            delete newHistoryLoaded[tab.sessionId]
            updates.tabHistoryLoaded = newHistoryLoaded
          }

          const newHasMore = { ...state.tabHasMoreOlderEvents }
          delete newHasMore[tab.sessionId]
          updates.tabHasMoreOlderEvents = newHasMore

          const newHistoryPagination = { ...state.tabHistoryPagination }
          delete newHistoryPagination[tab.sessionId]
          updates.tabHistoryPagination = newHistoryPagination
        }

        // Clean up tab session status and volatile viewed counts (keyed by tabId)
        const newTabSessionStatus = { ...state.tabSessionStatus }
        delete newTabSessionStatus[tabId]
        updates.tabSessionStatus = newTabSessionStatus
        if (state.tabLastViewedCounts[tabId]) {
          const newLastViewed = { ...state.tabLastViewedCounts }
          delete newLastViewed[tabId]
          updates.tabLastViewedCounts = newLastViewed
        }

        set(updates)
      },
      
      getTab: (tabId: string) => {
        return get().chatTabs[tabId]
      },
      
      getActiveTab: () => {
        const state = get()
        if (!state.activeTabId) return undefined
        return state.chatTabs[state.activeTabId]
      },
      
      getTabsByMode: (mode: 'multi-agent' | 'workflow') => {
        const state = get()
        return Object.values(state.chatTabs).filter(tab => tab.metadata?.mode === mode)
      },
      
      getTabsByPhaseId: (phaseId: string, presetQueryId?: string) => {
        const state = get()
        return Object.values(state.chatTabs).filter(
          tab => tab.metadata?.mode === 'workflow' &&
            tab.metadata?.phaseId === phaseId &&
            (!presetQueryId || tab.metadata?.presetQueryId === presetQueryId)
        )
      },
      
      setTabStreaming: (tabId: string, isStreaming: boolean, options?: { silent?: boolean }) => {
        const tab = get().chatTabs[tabId]
        if (!tab || tab.isStreaming === isStreaming) return
        const silent = options?.silent === true

        set((state) => ({
          chatTabs: {
            ...state.chatTabs,
            [tabId]: {
              ...state.chatTabs[tabId],
              isStreaming,
              hasUnreadCompletion: silent
                ? tab.hasUnreadCompletion
                : isStreaming
                  ? false
                  : (!tab.hasRunningBgAgents && state.activeTabId !== tabId
                      ? true
                      : tab.hasUnreadCompletion),
              lastStreamingStartedAt: isStreaming ? Date.now() : undefined,
            }
          }
        }))
      },

      setTabCompleted: (tabId: string, isCompleted: boolean, options?: { silent?: boolean }) => {
        const tab = get().chatTabs[tabId]
        if (!tab) return
        const newStreaming = isCompleted ? false : tab.isStreaming
        if (tab.isCompleted === isCompleted && tab.isStreaming === newStreaming) return
        const silent = options?.silent === true

        set((state) => ({
          chatTabs: {
            ...state.chatTabs,
            [tabId]: {
              ...state.chatTabs[tabId],
              isCompleted,
              isStreaming: newStreaming,
              hasUnreadCompletion: silent
                ? tab.hasUnreadCompletion
                : !isCompleted
                  ? false
                  : (state.activeTabId !== tabId && (tab.isStreaming || tab.hasRunningBgAgents)
                      ? true
                      : tab.hasUnreadCompletion),
              lastStreamingStartedAt: newStreaming ? state.chatTabs[tabId].lastStreamingStartedAt : undefined,
            }
          }
        }))
      },

      setTabHasRunningBgAgents: (tabId: string, hasRunningBgAgents: boolean, options?: { silent?: boolean }) => {
        const tab = get().chatTabs[tabId]
        if (!tab || tab.hasRunningBgAgents === hasRunningBgAgents) return
        const silent = options?.silent === true

        set((state) => ({
          chatTabs: {
            ...state.chatTabs,
            [tabId]: {
              ...state.chatTabs[tabId],
              hasRunningBgAgents,
              hasUnreadCompletion: silent
                ? tab.hasUnreadCompletion
                : hasRunningBgAgents
                  ? false
                  : (!tab.isStreaming && state.activeTabId !== tabId
                      ? true
                      : tab.hasUnreadCompletion),
            }
          }
        }))
      },

      setTabSyntheticTurn: (tabId: string, isSyntheticTurn: boolean) => {
        const tab = get().chatTabs[tabId]
        if (!tab || tab.isSyntheticTurn === isSyntheticTurn) return

        set((state) => ({
          chatTabs: {
            ...state.chatTabs,
            [tabId]: { ...state.chatTabs[tabId], isSyntheticTurn }
          }
        }))
      },

      setTabCanSteer: (tabId: string, canSteer: boolean) => {
        const tab = get().chatTabs[tabId]
        if (!tab || tab.canSteer === canSteer) return

        set((state) => ({
          chatTabs: {
            ...state.chatTabs,
            [tabId]: { ...state.chatTabs[tabId], canSteer }
          }
        }))
      },

      updateTabSessionId: (tabId: string, newSessionId: string) => {
        const state = get()
        const tab = state.chatTabs[tabId]
        if (!tab) return

        const oldSessionId = tab.sessionId

        // If sessionId hasn't changed, nothing to do
        if (oldSessionId === newSessionId) return

        // Flush/drop pending micro-batched events and side indices for the old session ID so
        // buffered events never flush into the retired session key.
        const isWorkflowTab = tab.metadata?.mode === 'workflow'
        const shouldMigrateEvents =
          !isWorkflowTab ||
          tab.metadata?.phaseId === 'workflow-builder' ||
          !!tab.config?.restoredConversationPath
        if (oldSessionId) {
          if (shouldMigrateEvents) {
            const buffered = _eventBatchBuffers.get(oldSessionId)
            clearPendingEventBatch(oldSessionId)
            const oldIds = tabEventIdSets.get(oldSessionId)
            if (oldIds) {
              tabEventIdSets.set(newSessionId, oldIds)
              tabEventIdSets.delete(oldSessionId)
            }
            const oldNotifs = tabAutoNotificationKeys.get(oldSessionId)
            if (oldNotifs) {
              tabAutoNotificationKeys.set(newSessionId, oldNotifs)
              tabAutoNotificationKeys.delete(oldSessionId)
            }
            clearPendingStreamingChunksForSession(oldSessionId)
            if (buffered?.length) addTabEventsBatched(newSessionId, buffered)
          } else {
            purgeSessionSideState(oldSessionId)
          }
        }

        set((state) => {
          const updates: Partial<ChatState> = {
            chatTabs: {
              ...state.chatTabs,
              [tabId]: {
                ...tab,
                sessionId: newSessionId
              }
            }
          }

          // For non-workflow tabs: migrate events to preserve chat history.
          // For restored workflow-builder chat tabs, also migrate because the
          // optimistic user message contains the restored conversation file context.
          // Other workflow tabs still discard old events because re-runs should start fresh.
          if (oldSessionId && state.tabEvents[oldSessionId]) {
            if (shouldMigrateEvents) {
              // Migrate events to preserve conversation history for chat/multi-agent
              const oldEvents = state.tabEvents[oldSessionId]
              const oldEventIndex = state.tabEventIndices[oldSessionId]
              const oldHasMore = state.tabHasMoreOlderEvents[oldSessionId]
              const oldHistoryPagination = state.tabHistoryPagination[oldSessionId]
              const oldHistoryLoaded = state.tabHistoryLoaded[oldSessionId]

              updates.tabEvents = {
                ...state.tabEvents,
                [newSessionId]: oldEvents
              }
              if (oldEventIndex !== undefined) {
                updates.tabEventIndices = {
                  ...state.tabEventIndices,
                  [newSessionId]: oldEventIndex
                }
              }
              if (oldHasMore !== undefined) {
                updates.tabHasMoreOlderEvents = {
                  ...state.tabHasMoreOlderEvents,
                  [newSessionId]: oldHasMore
                }
              }
              if (oldHistoryPagination !== undefined) {
                updates.tabHistoryPagination = {
                  ...state.tabHistoryPagination,
                  [newSessionId]: oldHistoryPagination,
                }
              }
              if (oldHistoryLoaded !== undefined) {
                updates.tabHistoryLoaded = {
                  ...state.tabHistoryLoaded,
                  [newSessionId]: oldHistoryLoaded,
                }
              }
            }

            // Clean up old sessionId entries (always, for both modes)
            const newTabEvents = { ...(updates.tabEvents || state.tabEvents) }
            delete newTabEvents[oldSessionId]
            updates.tabEvents = newTabEvents

            const newTabEventIndices = { ...(updates.tabEventIndices || state.tabEventIndices) }
            delete newTabEventIndices[oldSessionId]
            updates.tabEventIndices = newTabEventIndices

            const newTabHasMore = { ...(updates.tabHasMoreOlderEvents || state.tabHasMoreOlderEvents) }
            delete newTabHasMore[oldSessionId]
            updates.tabHasMoreOlderEvents = newTabHasMore

            const newHistoryPagination = { ...(updates.tabHistoryPagination || state.tabHistoryPagination) }
            delete newHistoryPagination[oldSessionId]
            updates.tabHistoryPagination = newHistoryPagination

            const newHistoryLoaded = { ...(updates.tabHistoryLoaded || state.tabHistoryLoaded) }
            delete newHistoryLoaded[oldSessionId]
            updates.tabHistoryLoaded = newHistoryLoaded
          }

          if (oldSessionId) {
            state.sseConnections[oldSessionId]?.close()
            const newSseConnections = { ...state.sseConnections }
            delete newSseConnections[oldSessionId]
            updates.sseConnections = newSseConnections

            const newCompletedStreaming = { ...state.completedStreamingText }
            delete newCompletedStreaming[oldSessionId]
            updates.completedStreamingText = newCompletedStreaming

            const newStreamingText = { ...state.streamingText }
            delete newStreamingText[oldSessionId]
            updates.streamingText = newStreamingText

            const newStreamingTerminalText = { ...state.streamingTerminalText }
            delete newStreamingTerminalText[oldSessionId]
            updates.streamingTerminalText = newStreamingTerminalText

            const newStreamingStatus = { ...state.streamingStatus }
            delete newStreamingStatus[oldSessionId]
            updates.streamingStatus = newStreamingStatus

            const newStreamingGeneration = { ...state.streamingGeneration }
            delete newStreamingGeneration[oldSessionId]
            updates.streamingGeneration = newStreamingGeneration

            const newSseLink = { ...state.sseLink }
            delete newSseLink[oldSessionId]
            updates.sseLink = newSseLink

            const newMessageStates = { ...state.messageStates }
            delete newMessageStates[oldSessionId]
            updates.messageStates = newMessageStates

            const newExecutionStreaming = { ...state.executionStreaming }
            delete newExecutionStreaming[oldSessionId]
            updates.executionStreaming = newExecutionStreaming

            purgeSessionSideState(oldSessionId)
          }

          return updates
        })
        const now = Date.now()
        if (now - lastAddEventsEvictionCheckAt >= ADD_EVENTS_EVICT_THROTTLE_MS) {
          lastAddEventsEvictionCheckAt = now
          get().evictInactiveSessionEvents()
        }
      },

      markTabUnread: (tabId: string) => {
        set(state => {
          const tab = state.chatTabs[tabId]
          if (!tab || tab.hasUnreadCompletion) return state
          return { chatTabs: { ...state.chatTabs, [tabId]: { ...tab, hasUnreadCompletion: true } } }
        })
      },
      renameTab: (tabId: string, name: string) => {
        const normalized = name.replace(/\s+/g, ' ').trim()
        if (!normalized) return
        set(state => {
          const tab = state.chatTabs[tabId]
          if (!tab) return state
          return {
            chatTabs: {
              ...state.chatTabs,
              [tabId]: { ...tab, name: normalized },
            },
          }
        })
      },
      
      // updateTabObserverId removed - observers no longer used
      

      setTabHideToolCalls: (tabId: string, hideToolCalls: boolean) => {
        set((state) => {
          const tab = state.chatTabs[tabId]
          if (!tab || tab.hideToolCalls === hideToolCalls) return state
          return {
            chatTabs: {
              ...state.chatTabs,
              [tabId]: {
                ...tab,
                hideToolCalls
              }
            }
          }
        })
      },

      setTabViewMode: (tabId: string, viewMode: EventViewMode) => {
        const state = get()
        const tab = state.chatTabs[tabId]
        if (!tab) return
        const nextMode = normalizeEventViewMode(viewMode)
        console.info('[CHAT_VIEW]', { tab: tabId, view: 'chat', reason: viewMode === 'terminal' ? 'removed_terminal_preference' : 'selected' })
        void state
        void tab
        if (normalizeEventViewMode(tab.viewMode) !== nextMode) markViewSwitchStart()

        set((state) => ({
          eventViewModePreference: nextMode,
          chatTabs: {
            ...state.chatTabs,
            [tabId]: {
              ...state.chatTabs[tabId],
              viewMode: nextMode
            }
          }
        }))
      },

      getTabConfig: (tabId: string) => {
        const state = get()
        const tab = state.chatTabs[tabId]
        return tab?.config
      },
      
      setTabConfig: (tabId: string, configUpdate: Partial<ChatTabConfig>) => {
        const state = get()
        const tab = state.chatTabs[tabId]
        if (!tab || Object.entries(configUpdate).every(([key, value]) =>
          Object.is(tab.config[key as keyof ChatTabConfig], value))) return

        set((state) => {
          const freshTab = state.chatTabs[tabId]
          if (!freshTab) return state
          const chatTabs = {
            ...state.chatTabs,
            [tabId]: {
              ...freshTab,
              config: {
                ...freshTab.config,
                ...configUpdate,
                composerRevision: (['inputText', 'fileContext', 'requestedSkillId', 'pendingCommand'] as const).some(key => key in configUpdate && configUpdate[key] !== freshTab.config[key]) ? (freshTab.config.composerRevision ?? 0) + 1 : (freshTab.config.composerRevision ?? 0)
              }
            }
          }
          carryWorkTabPins(state.chatTabs, chatTabs)
          return { chatTabs }
        })

        // Sync last-used settings to AppStore so new tabs inherit them.
        // Only sync for multi-agent tabs — workflow tabs have different settings.
        const tabMode = tab.metadata?.mode
        if (tabMode === 'multi-agent') {
          type SyncUpdate = {
            lastSelectedSkills?: string[]
            lastBrowserMode?: 'none' | 'extension' | 'headless' | 'cdp'
          }
          const sync: SyncUpdate = {}
          if (configUpdate.selectedSkills !== undefined) sync.lastSelectedSkills = configUpdate.selectedSkills
          if (configUpdate.browserMode !== undefined) sync.lastBrowserMode = configUpdate.browserMode
          if (Object.keys(sync).length > 0) {
            console.log('[TabSettings] Syncing to AppStore:', sync)
            useAppStore.getState().syncLastTabSettings(sync)
          }
        }
      },
      
      setTabMetadata: (tabId: string, metadataUpdate: Partial<NonNullable<ChatTab['metadata']>>) => {
        set((state) => {
          const tab = state.chatTabs[tabId]
          if (!tab) return state
          const currentMeta = tab.metadata
          const unchanged = Object.entries(metadataUpdate).every(([key, value]) =>
            Object.is(currentMeta?.[key as keyof NonNullable<ChatTab['metadata']>], value),
          )
          if (unchanged) return state
          return {
            chatTabs: {
              ...state.chatTabs,
              [tabId]: {
                ...tab,
                metadata: {
                  ...currentMeta,
                  ...metadataUpdate
                }
              }
            }
          }
        })
      },
      
      getTabStreamingStatus: (tabId: string) => {
        const state = get()
        const tab = state.chatTabs[tabId]
        if (!tab || tab.isCompleted) return false
        // isStreaming is the authoritative flag — set to true on submit, false on completion/stop.
        // Don't gate on pollingInterval: in SSE mode pollingInterval is always null, but
        // isStreaming is still correctly maintained via SSE status updates.
        return tab.isStreaming === true
      },
      
      // Tab session status actions
      fetchTabSessionStatus: async (tabId: string) => {
        const identity = captureChatIdentity()
        const state = get()
        const tab = state.chatTabs[tabId]
        
        if (!tab || !tab.sessionId) {
          logger.warn('SessionStore', `Cannot fetch session status - tab ${tabId} has no session ID`)
          return
        }
        
        try {
          let status: TabSessionStatus = {
            status: null,
            agentMode: null,
            lastActivity: null
          }
          
          if (tab.sessionId) {
            // Check if this session is in the active sessions list before calling getSessionStatus
            // Use cached active sessions to avoid unnecessary API calls
            try {
              const { getActiveSessions } = get()
              const activeSessions = await getActiveSessions()
              if (!isChatIdentityCurrent(identity)) return
              const activeSessionIds = new Set(activeSessions.map(s => s.session_id))
              
              // Only call getSessionStatus if the session is active
              if (activeSessionIds.has(tab.sessionId)) {
                try {
                  // Get session status
                  const sessionStatus: SessionStatusResponse = await agentApi.getSessionStatus(tab.sessionId)
                  status = {
                    status: sessionStatus.status || null,
                    agentMode: sessionStatus.agent_mode || null,
                    lastActivity: sessionStatus.last_activity || null
                  }
                } catch (sessionError: unknown) {
                  // Handle 404 or other session status errors gracefully
                  const axiosError = sessionError as { response?: { status?: number }; message?: string }
                  if (axiosError?.response?.status === 404) {
                    // Session not found
                    status = {
                      status: null,
                      agentMode: null,
                      lastActivity: null
                    }
                  }
                }
              }
            } catch {
              if (!isChatIdentityCurrent(identity)) return
              // If active sessions check fails, fall back to calling getSessionStatus
              try {
                const sessionStatus: SessionStatusResponse = await agentApi.getSessionStatus(tab.sessionId)
                status = {
                  status: sessionStatus.status || null,
                  agentMode: sessionStatus.agent_mode || null,
                  lastActivity: sessionStatus.last_activity || null
                }
              } catch (sessionError: unknown) {
                // Handle 404 or other session status errors gracefully
                const axiosError = sessionError as { response?: { status?: number }; message?: string }
                if (axiosError?.response?.status === 404) {
                  // Session not found
                  status = {
                    status: null,
                    agentMode: null,
                    lastActivity: null
                  }
                }
              }
            }
          }
          
          if (!isChatIdentityCurrent(identity)) return
          // Update status in store
          set((state) => ({
            tabSessionStatus: {
              ...state.tabSessionStatus,
              [tabId]: status
            }
          }))
        } catch (error: unknown) {
          // Handle session status errors gracefully
          const axiosError = error as { response?: { status?: number }; message?: string }
          if (axiosError?.response?.status === 404) {
            // Session not found - it may have been cleaned up
            logger.debug('SessionStore', `Session ${tab.sessionId} not found (404) for tab ${tabId}`)
          } else {
            logger.warn('SessionStore', `Failed to fetch session status for tab ${tabId}:`, axiosError.message || 'Unknown error')
          }
          
          if (!isChatIdentityCurrent(identity)) return
          // Set status to null on error
          set((state) => ({
            tabSessionStatus: {
              ...state.tabSessionStatus,
              [tabId]: {
                status: null,
                agentMode: null,
                lastActivity: null
              }
            }
          }))
        }
      },
      
      fetchAllTabSessionStatuses: async (tabIds: string[]) => {
        const identity = captureChatIdentity()
        // First check if there are any active sessions using cache
        try {
          const { getActiveSessions } = get()
          const activeSessions = await getActiveSessions()
          if (!isChatIdentityCurrent(identity)) return
          const activeSessionIds = new Set(activeSessions.map(s => s.session_id))
          
          // If no active sessions, skip all status calls (no need to poll)
          if (activeSessionIds.size === 0) {
            logger.debug('SessionStore', 'No active sessions found, skipping status fetch')
            return
          }
          
          // Filter tabs: only fetch status for tabs that either:
          // 1. Have a sessionId that matches an active session, OR
          // 2. Don't have a sessionId yet (need to check observer to get it)
          const state = get()
          const tabsToFetch = tabIds.filter(tabId => {
            const tab = state.chatTabs[tabId]
            if (!tab) return false
            
            // If tab has sessionId, only fetch if it's in active sessions
            if (tab.sessionId) {
              return activeSessionIds.has(tab.sessionId)
            }
            
            // If tab doesn't have sessionId yet, we still need to check observer
            // to see if it has a session (it might be newly created)
            return true
          })
          
          if (tabsToFetch.length === 0) {
            logger.debug('SessionStore', 'No tabs with active sessions to fetch status for')
            return
          }

          logger.debug('SessionStore', `Fetching status for ${tabsToFetch.length} tabs (${activeSessionIds.size} active sessions)`)
          
          // Fetch status for tabs in parallel
          const { fetchTabSessionStatus } = get()
          const promises = tabsToFetch.map(tabId => fetchTabSessionStatus(tabId))
          await Promise.all(promises)
        } catch (error) {
          if (!isChatIdentityCurrent(identity)) return
          logger.warn('SessionStore', 'Failed to check active sessions, falling back to fetching all tab statuses:', error)
          // Fallback: fetch status for all tabs if active sessions check fails
          const { fetchTabSessionStatus } = get()
          const promises = tabIds.map(tabId => fetchTabSessionStatus(tabId))
          await Promise.all(promises)
        }
      },
      
      getTabSessionStatus: (tabId: string) => {
        return get().tabSessionStatus[tabId]
      },
      
      // Active sessions cache actions
      getActiveSessions: async (forceRefresh = false): Promise<ActiveSessionInfo[]> => {
        const identity = captureChatIdentity()
        const state = get()
        const now = Date.now()

        // Return cached data if it's still fresh and not forcing refresh
        if (!forceRefresh &&
            state.activeSessionsCacheTimestamp !== null &&
            (now - state.activeSessionsCacheTimestamp) < ACTIVE_SESSIONS_CACHE_TTL) {
          return state.activeSessionsCache
        }

        // Share one in-flight request across concurrent callers instead of
        // firing a fresh HTTP request (and a fresh reconciliation pass) per
        // caller -- see pendingActiveSessionsFetch's own comment for why
        // overlapping, out-of-order responses here directly caused the
        // composer's isStreaming state to oscillate.
        if (pendingActiveSessionsFetch) {
          return pendingActiveSessionsFetch
        }

        // Fetch fresh data. Combined endpoint: also carries the workflow
        // schedule header counts, so ModePresetBar no longer needs its own poll.
        const fetchPromise = (async (): Promise<ActiveSessionInfo[]> => {
          try {
            const response = await agentApi.getHeaderSummary()
            if (!isChatIdentityCurrent(identity)) return []
            const activeSessions = response.active_sessions || []
            const resolvedAt = Date.now()

            set((currentState) => {
              const nextSessions = replaceEqualDeep(currentState.activeSessionsCache, activeSessions)
              const nextSummary = replaceEqualDeep(currentState.workflowScheduleSummary, response.schedule_summary ?? null)
              const reconciled = reconcileSessionTabStreamingState(currentState, nextSessions, resolvedAt)
              return {
                activeSessionsCache: nextSessions,
                activeSessionsCacheTimestamp: resolvedAt,
                workflowScheduleSummary: nextSummary,
                ...reconciled,
              }
            })

            return activeSessions
          } catch (error) {
            if (!isChatIdentityCurrent(identity)) return []
            logger.error('SessionStore', 'Failed to fetch active sessions:', error)
            // Return cached data even if stale on error
            return get().activeSessionsCache
          } finally {
            if (isChatIdentityCurrent(identity)) pendingActiveSessionsFetch = null
          }
        })()

        pendingActiveSessionsFetch = fetchPromise
        return fetchPromise
      },
      
      setElsewhereSessions: (byConnection: Record<string, ActiveSessionInfo[]>, changed: string[]) => {
        set(currentState => {
          const all = Object.fromEntries(Object.values(byConnection).flat().map(session => [session.session_id, session]))
          let patch: Partial<ChatState> = { elsewhereSessions: replaceEqualDeep(currentState.elsewhereSessions, all) }
          for (const connection of changed) {
            patch = { ...patch, ...reconcileSessionTabStreamingState({ ...currentState, ...patch }, byConnection[connection] || [], Date.now(), connection) }
          }
          return patch
        })
      },

      setSessionRuntimeState: (sessionId: string, runtimeState?: RuntimeSnapshot) => {
        if (!sessionId || !runtimeState) return
        set(currentState => {
          const prev = currentState.sessionRuntimeStates[sessionId]
          const next = replaceEqualDeep(prev, runtimeState)
          if (next === prev) return currentState
          return {
            sessionRuntimeStates: {
              ...currentState.sessionRuntimeStates,
              [sessionId]: next,
            },
          }
        })
      },

      getActiveSessionIds: (): Set<string> => {
        const state = get()
        return new Set(state.activeSessionsCache.map(s => s.session_id))
      },
      
      startActiveSessionsPolling: () => {
        const state = get()
        
        // Don't start if already polling
        if (state.activeSessionsPollingInterval !== null) {
          return
        }
        
        // Initial fetch
        const { getActiveSessions } = get()
        getActiveSessions(true).catch(error => {
          logger.error('Polling', 'Failed to fetch active sessions on polling start:', error)
        })
        
        // Safety-net poll every 60 seconds for surfaces without
        // GlobalActivityMonitor mounted (it already force-refreshes this same
        // data every 5s). Not forced: if the 5s poll already ran within the
        // cache TTL, this tick reuses that cached data instead of firing a
        // redundant duplicate network request.
        const interval = setInterval(() => {
          const { getActiveSessions } = get()
          getActiveSessions().catch(error => {
            logger.error('Polling', 'Failed to fetch active sessions during polling:', error)
          })
        }, 60000)
        
        set({ activeSessionsPollingInterval: interval })
      },
      
      stopActiveSessionsPolling: () => {
        const state = get()
        if (state.activeSessionsPollingInterval !== null) {
          clearInterval(state.activeSessionsPollingInterval)
          set({ activeSessionsPollingInterval: null })
        }
      },
      
      }),
      {
        name: getAccountChatStorageKey(readPersistedChatOwner()),
        storage: chatPersistStorage,
        partialize: selectDurableChatState,
        onRehydrateStorage: () => (_state, error) => {
          // Defer until create() has assigned useChatStore. This also makes tab
          // cleanup/migration part of the hydration contract seen by all callers.
          queueMicrotask(() => finalizeChatStoreHydration(error))
        }
      }
    )
)

/** The project a chat's requests belong to. One chat can have two tabs: its own project's, and a Team's copy of a
 * teammate's agent in another project. The open tab decides, then the chat's own project (#7038: a Team copy kept from
 * before switching accounts sent the chat's requests to this Mac, which doesn't have it). */
export function sessionProjectId(sessionId: string, chatTabs: Record<string, ChatTab>, activeTabId?: string | null): string | undefined {
  const tabs = Object.values(chatTabs).filter(item => item.sessionId === sessionId)
  const tab = tabs.find(item => item.tabId === activeTabId)
    ?? tabs.find(item => !item.metadata?.agentProfileConversationKey?.includes(':team:'))
    ?? tabs[0]
  return tab?.metadata?.agentProfileOnlineProject?.id || tab?.metadata?.agentProfileProjectId
}

// A server project opened in place (#3383): its chats' requests and streams follow the project's server.
// Your own online agent's tab sits in this Mac project but its chat belongs to its server project, so a request
// naming this Mac project never follows that chat to the server (#4520: the Mac's agent list then failed).
setRemoteSessionProjectLookup(sessionId => {
  const { chatTabs, activeTabId } = useChatStore.getState()
  return sessionProjectId(sessionId, chatTabs, activeTabId)
})

if (chatPersistStorage) {
  const flushDurableChatState = () => chatPersistStorage.flush()
  const flushDurableChatStateWhenHidden = () => {
    if (globalThis.document?.visibilityState === 'hidden') flushDurableChatState()
  }
  globalThis.addEventListener?.('pagehide', flushDurableChatState)
  globalThis.addEventListener?.('beforeunload', flushDurableChatState)
  globalThis.document?.addEventListener('visibilitychange', flushDurableChatStateWhenHidden)
} else {
  queueMicrotask(() => finalizeChatStoreHydration())
}

function normalizeHydratedChatStore(): void {
  const state = useChatStore.getState()
  const freshTabs: Record<string, ChatTab> = {}
  let migratedTabConfig = false

  for (const [tabId, tab] of Object.entries(state.chatTabs)) {
    let nextTab = tab
    if (tab.config && tab.config.browserMode === undefined) {
      nextTab = {
        ...tab,
        config: {
          ...tab.config,
          browserMode: tab.config.enableBrowserAccess
            ? (tab.config.useCdp ? 'cdp' : 'headless')
            : 'none',
        },
      }
      migratedTabConfig = true
    }
    if (nextTab.config?.isQueueProcessing) {
      nextTab = { ...nextTab, config: { ...nextTab.config, isQueueProcessing: false } }
      migratedTabConfig = true
    }
    freshTabs[tabId] = nextTab
  }

  const tabsChanged = migratedTabConfig
  const activeTabIsValid = !!state.activeTabId && !!freshTabs[state.activeTabId]
  let activeTabId = state.activeTabId
  if (!activeTabIsValid) {
    const oldestTab = Object.values(freshTabs)
      .sort((a, b) => (a.createdAt || 0) - (b.createdAt || 0))[0]
    activeTabId = oldestTab?.tabId ?? null
  }

  if (tabsChanged || activeTabId !== state.activeTabId) {
    useChatStore.setState({
      ...(tabsChanged ? { chatTabs: freshTabs } : {}),
      ...(activeTabId !== state.activeTabId ? { activeTabId } : {}),
    })
  }
}

function finalizeChatStoreHydration(error?: unknown): void {
  const gateIsPending = chatStoreHydrationGate.snapshot().status === 'pending'
  if (error !== undefined) {
    if (gateIsPending) {
      const result = chatStoreHydrationGate.settle(error)
      console.error('[ChatStore] Failed to hydrate persisted chat state', result.error)
    } else {
      console.error('[ChatStore] Persisted chat state failed after hydration backstop', error)
    }
    return
  }

  try {
    // A backstop releases callers but does not cancel Zustand hydration. Always
    // normalize the eventual persisted state, even if the gate already settled.
    normalizeHydratedChatStore()
    if (gateIsPending) chatStoreHydrationGate.settle()
  } catch (normalizationError) {
    if (gateIsPending) {
      const result = chatStoreHydrationGate.settle(normalizationError)
      console.error('[ChatStore] Failed to normalize hydrated chat state', result.error)
    } else {
      console.error('[ChatStore] Failed to normalize late hydrated chat state', normalizationError)
    }
  }
}

/** Returns a promise that resolves once useChatStore has rehydrated from localStorage. */
export async function waitForChatStoreHydration(): Promise<void> {
  const result = await chatStoreHydrationGate.wait()
  if (
    result.status === 'failed' &&
    result.error instanceof HydrationBackstopError &&
    !chatStoreHydrationBackstopReported
  ) {
    chatStoreHydrationBackstopReported = true
    console.error('[ChatStore] Hydration backstop released blocked callers', result.error)
  }
}

/** Exposes hydration failures to diagnostics without making callers poll. */
export function getChatStoreHydrationSnapshot(): HydrationGateSnapshot {
  return chatStoreHydrationGate.snapshot()
}

/** Save the departing user's tabs, clear memory, then hydrate only the new owner. */
export function switchChatAccount(owner: string | null, forceRefresh = false): void {
  const name = getAccountChatStorageKey(owner)
  if (!forceRefresh && useChatStore.persist.getOptions().name === name) return
  chatPersistStorage?.flush()
  // Reset must not overwrite the saved layout of either account.
  const storage = useChatStore.persist.getOptions().storage
  if (storage) useChatStore.persist.setOptions({ storage: { ...storage, setItem: () => {}, removeItem: () => {} } })
  try { useChatStore.getState().discardChatStateForAccountChange() }
  finally { useChatStore.persist.setOptions({ name, storage }) }
  // This store uses synchronous localStorage; rehydration completes before any
  // new account operation can dispatch. No unowned legacy cache is migrated.
  void useChatStore.persist.rehydrate()
}

/** Called only after the server verifies the persisted account (or single-user mode). */
export function migrateLegacyChatStateForVerifiedAccount(owner: string | null): boolean {
  if (owner !== legacyPersistedOwner) return false
  const destination = getAccountChatStorageKey(owner)
  const legacyKey = getWorkspaceScopedStorageKey('chat-store')
  try {
    const storage = globalThis.localStorage
    if (!storage || storage.getItem(destination)) return false
    const raw = storage.getItem(legacyKey)
    if (!raw) return false
    const saved = JSON.parse(raw)
    if (!saved?.state?.chatTabs || typeof saved.state.chatTabs !== 'object') return false
    chatPersistStorage?.flush()
    storage.setItem(destination, raw)
    storage.removeItem(legacyKey)
    if (useChatStore.persist.getOptions().name === destination) {
      switchChatAccount(owner, true)
    }
    return true
  } catch (error) {
    console.error('[ChatStore] Could not migrate verified account chat tabs', error)
    return false
  }
}

// Editing the chat store in Vite dev cannot safely hot-swap via Fast Refresh: every direct
// importer is a React component boundary (App, UpdateAvailableBar, ChatArea),
// so propagating HMR replaces the singleton store with an empty one while recreating root lazy()
// trees, triggering React 19 removeChildFromContainer crashes across open tabs. Self-accept and
// reload cleanly instead of propagating split-brain Fast Refresh.
if (import.meta.hot) {
  import.meta.hot.accept(() => {
    if (typeof window !== 'undefined') window.location.reload()
  })
}
