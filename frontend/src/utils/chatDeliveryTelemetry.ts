import { randomUUID } from './randomUUID'
import type { PollingEvent } from '../services/api-types'

export type ChatDeliveryTelemetryPhase =
  | 'send_decision'
  | 'send_staged'
  | 'receipt_shown'
  | 'submitted'
  | 'api_acknowledged'
  | 'api_failed'
  | 'sse_received'
  | 'poll_received'
  | 'catchup_received'
  | 'processed'
  | 'painted'
  | 'tab_reorder'
  | 'tab_mark'
  | 'view_switch'
  | 'terminal_ready'

export type ChatDeliveryTelemetryEvent = {
  sequence: number
  phase: ChatDeliveryTelemetryPhase
  session_id: string
  event_id?: string
  event_type?: string
  transport?: string
  tab_id?: string
  target_tab_id?: string
  client_time: string
  performance_ms: number
  server_event_time?: string
  submission_id?: string
  elapsed_ms?: number
  delivery_status?: string
  provider?: string
  delivery_source?: string
  server_received_at?: string
  cli_accepted_at?: string
  server_to_cli_ms?: number
}

export type ChatDeliveryTelemetryBatch = {
  page_id: string
  events: ChatDeliveryTelemetryEvent[]
}

type TelemetryTransport = (batch: ChatDeliveryTelemetryBatch) => Promise<void>

const CHAT_DELIVERY_EVENT_TYPES = new Set([
  'user_message',
  'conversation_thinking',
  'llm_generation_end',
  'unified_completion',
  'conversation_error',
  'agent_error',
])
const MAX_EVENTS_PER_OBSERVATION = 20
const MAX_QUEUED_EVENTS = 500
const MAX_SEEN_MILESTONES = 5000
const queue: ChatDeliveryTelemetryEvent[] = []
const seenMilestones = new Set<string>()
let timer: number | undefined
let sequence = 0
let pageID = ''
let telemetryTransport: TelemetryTransport | undefined

function getPageID(): string {
  if (!pageID) {
    pageID = randomUUID()
  }
  return pageID
}

export function configureChatDeliveryTelemetryTransport(transport: TelemetryTransport): void {
  telemetryTransport = transport
}

export function isChatDeliveryTelemetryEvent(event: Pick<PollingEvent, 'type'>): boolean {
  return typeof event.type === 'string' && CHAT_DELIVERY_EVENT_TYPES.has(event.type)
}

/** Events emitted before this chat view opened are restores/replays, not live streaming delivery. */
export function paintedTelemetryTransport(
  eventTimestamp: string | undefined,
  sessionOpenedAtMs: number,
): 'react' | 'react_restore' {
  if (!eventTimestamp || !sessionOpenedAtMs) return 'react'
  const eventMs = Date.parse(eventTimestamp)
  if (!Number.isFinite(eventMs)) return 'react'
  return eventMs < sessionOpenedAtMs - 500 ? 'react_restore' : 'react'
}

function milestoneGroup(phase: ChatDeliveryTelemetryPhase): string {
  if (phase === 'sse_received' || phase === 'poll_received' || phase === 'catchup_received') {
    return 'received'
  }
  return phase
}

function shouldRecordMilestone(
  phase: ChatDeliveryTelemetryPhase,
  sessionId: string,
  event: PollingEvent,
): boolean {
  // Legacy events without IDs cannot be safely deduplicated without inspecting
  // content, which this content-free diagnostic intentionally never does.
  if (!event.id) return true
  const key = `${milestoneGroup(phase)}:${sessionId}:${event.id}`
  if (seenMilestones.has(key)) return false
  seenMilestones.add(key)
  if (seenMilestones.size > MAX_SEEN_MILESTONES) {
    const oldest = seenMilestones.values().next().value
    if (oldest) seenMilestones.delete(oldest)
  }
  return true
}

function flush(): void {
  timer = undefined
  const events = queue.splice(0, 100)
  if (events.length === 0) return
  const transport = telemetryTransport
  if (transport) {
    void transport({ page_id: getPageID(), events }).catch(() => {
      // Diagnostics must never delay, retry, or alter chat delivery.
    })
  }
  if (queue.length > 0) timer = window.setTimeout(flush, 100)
}

type ChatSubmissionTelemetryDetails = {
  tabId?: string
  /** The server's message id, so a screenshot can be matched to the server's [DELIVERY] line. */
  eventId?: string
  observedPerformanceMS?: number
  elapsedMS?: number
  deliveryStatus?: string
  provider?: string
  deliverySource?: string
  /** Where a send went: server, server:new, blocked:init, blocked:no-target (send_decision). */
  transport?: string
  serverReceivedAt?: string
  cliAcceptedAt?: string
  serverToCLIMS?: number
}

/** Record content-free send-to-CLI milestones correlated by submission ID. */
export function recordChatSubmissionTelemetry(
  phase: Extract<ChatDeliveryTelemetryPhase, 'send_decision' | 'send_staged' | 'receipt_shown' | 'submitted' | 'api_acknowledged' | 'api_failed'>,
  sessionId: string,
  submissionId: string,
  details: ChatSubmissionTelemetryDetails = {},
): void {
  if (typeof window === 'undefined' || !sessionId || !submissionId) return
  const key = `${phase}:${sessionId}:${submissionId}`
  if (seenMilestones.has(key)) return
  seenMilestones.add(key)
  if (queue.length >= MAX_QUEUED_EVENTS) queue.shift()
  queue.push({
    sequence: ++sequence,
    phase,
    session_id: sessionId,
    event_id: details.eventId,
    event_type: 'chat_submission',
    transport: details.transport,
    tab_id: details.tabId,
    client_time: new Date().toISOString(),
    performance_ms: Math.round((details.observedPerformanceMS ?? performance.now()) * 1000) / 1000,
    submission_id: submissionId,
    elapsed_ms: details.elapsedMS === undefined ? undefined : Math.round(details.elapsedMS * 1000) / 1000,
    delivery_status: details.deliveryStatus,
    provider: details.provider,
    delivery_source: details.deliverySource,
    server_received_at: details.serverReceivedAt,
    cli_accepted_at: details.cliAcceptedAt,
    server_to_cli_ms: details.serverToCLIMS,
  })
  if (timer === undefined) timer = window.setTimeout(flush, 100)
}

/** Drag/drop diagnostics share the existing bounded, content-free transport.
 * IDs only: never chat names, messages, paths or drag payload contents. */
export function recordTabReorderTelemetry(sessionId: string, attemptId: string, status: 'start' | 'drop' | 'cancel' | 'saved' | 'failed' | 'no_change', sourceTabId: string, targetTabId?: string) {
  if (typeof window === 'undefined' || !sessionId) return
  if (queue.length >= MAX_QUEUED_EVENTS) queue.shift()
  queue.push({ sequence: ++sequence, phase: 'tab_reorder', session_id: sessionId, submission_id: attemptId,
    event_type: 'chat_tab', tab_id: sourceTabId, target_tab_id: targetTabId, delivery_status: status,
    client_time: new Date().toISOString(), performance_ms: Math.round(performance.now() * 1000) / 1000 })
  if (timer === undefined) timer = window.setTimeout(flush, 100)
}

/** Why a chat tab shows working (the signal keeping it on), when it turns on and when it is still on after a minute,
 * so a mark that never goes away names its cause in the server log. IDs and signal names only. */
const lastTabMark = new Map<string, number>()
export function recordTabMarkTelemetry(sessionId: string, tabId: string, status: 'on' | 'still_on', reason: string) {
  if (typeof window === 'undefined' || !sessionId) return
  // The pill, the left menu, the rail and the board each show the same tab's mark: one line per change.
  const key = `${tabId}:${status}:${reason}`, now = Date.now()
  if (now - (lastTabMark.get(key) ?? 0) < 5_000) return
  lastTabMark.set(key, now)
  if (queue.length >= MAX_QUEUED_EVENTS) queue.shift()
  queue.push({ sequence: ++sequence, phase: 'tab_mark', session_id: sessionId, event_type: 'chat_tab', tab_id: tabId, transport: reason,
    delivery_status: status, client_time: new Date().toISOString(), performance_ms: Math.round(performance.now() * 1000) / 1000 })
  if (timer === undefined) timer = window.setTimeout(flush, 100)
}

/** Why NextStepsCard did not appear on screen while the server reported next_card_waiting=true (or why a mounted
 * card slot was detached/collapsed/offscreen). Content-free: IDs, event types, counts and flags only. */
const lastNextCardDiag = new Map<string, number>()
export function recordNextCardDiagnostic(
  sessionId: string,
  tabId: string,
  status: string,
  reason: string,
  detail: string,
  eventId?: string,
): void {
  if (typeof window === 'undefined' || !sessionId) return
  const key = `${sessionId}:${status}:${reason}:${detail}`, now = Date.now()
  if (now - (lastNextCardDiag.get(key) ?? 0) < 15_000) return
  lastNextCardDiag.set(key, now)
  if (lastNextCardDiag.size > 200) lastNextCardDiag.clear()
  if (queue.length >= MAX_QUEUED_EVENTS) queue.shift()
  queue.push({
    sequence: ++sequence,
    phase: 'tab_mark',
    session_id: sessionId,
    event_id: eventId,
    event_type: 'next_card',
    tab_id: tabId,
    transport: reason,
    delivery_status: status,
    delivery_source: detail,
    client_time: new Date().toISOString(),
    performance_ms: Math.round(performance.now() * 1000) / 1000,
  })
  if (timer === undefined) timer = window.setTimeout(flush, 100)
}

let viewSwitchStartedAt = 0
let viewSwitchWanted = ''
let viewSwitchAdmittedAt = 0
let viewSwitchID = ''
let viewSwitchActivatedBy = ''
/** A click that is not painted within this long is dropped, not timed against an unrelated later switch. */
const VIEW_SWITCH_EXPIRES_MS = 15_000
/** The moment a person selects an agent or switches chat/terminal view; the paint after it is timed against this.
 * `wantedConversation` is the conversation key the click asked for, so the log shows whether another chat (Main) painted first. */
export function markViewSwitchStart(wantedConversation = ''): void {
  viewSwitchStartedAt = typeof performance !== 'undefined' ? performance.now() : 0
  viewSwitchID = `${getPageID()}:${Math.round(viewSwitchStartedAt)}`
  viewSwitchWanted = wantedConversation
  viewSwitchAdmittedAt = 0
  viewSwitchActivatedBy = ''
}
/** Code that selects a chat while a click is pending: the first such caller is named in the log (function names only),
 * so a chat shown before the one asked for can be traced to what selected it (PLAT-746-840). */
export function noteViewSwitchActivation(conversation = ''): void {
  if (!viewSwitchStartedAt || typeof performance === 'undefined') return
  if (performance.now() - viewSwitchStartedAt > VIEW_SWITCH_EXPIRES_MS) return
  // Every selection while the click is pending, in order: the first one alone showed the asked chat, hiding what
  // replaced it with Main afterwards (PLAT-746-840). Anonymous frames show as "?" so a listener is still visible.
  const callers = (new Error().stack || '').split('\n').slice(1)
    .map(line => line.includes(' at ') ? (/at (?:async )?([\w$.]+) \(/.exec(line)?.[1] || '?') : '')
    .filter(name => name && !/^(noteViewSwitchActivation|switchTab|activateTab|set|setState|Object\.\w+)$/.test(name))
  const ms = Math.round(performance.now() - viewSwitchStartedAt)
  const entry = `${conversation === viewSwitchWanted ? 'asked' : 'other'}@${ms}:${callers.slice(0, 5).join('<')}`
  viewSwitchActivatedBy = (viewSwitchActivatedBy ? `${viewSwitchActivatedBy} | ${entry}` : entry).slice(0, 400)
}
/** The route for the pending click passed the server's access check and was activated. */
export function markViewSwitchAdmitted(): void {
  if (viewSwitchStartedAt && !viewSwitchAdmittedAt && typeof performance !== 'undefined') viewSwitchAdmittedAt = performance.now()
}
/** The pending click, unchanged: startedAt is 0 when none was asked for or it is too old to still mean this paint. */
export function readViewSwitch(): { startedAt: number; wanted: string; admittedAt: number; activatedBy: string; switchID: string } {
  const expired = typeof performance !== 'undefined' && performance.now() - viewSwitchStartedAt > VIEW_SWITCH_EXPIRES_MS
  return { startedAt: expired ? 0 : viewSwitchStartedAt, wanted: viewSwitchWanted, admittedAt: viewSwitchAdmittedAt, activatedBy: viewSwitchActivatedBy, switchID: viewSwitchID }
}
/** The click has been timed against the chat it asked for. */
export function clearViewSwitch(): void {
  viewSwitchStartedAt = 0
  viewSwitchWanted = ''
  viewSwitchAdmittedAt = 0
  viewSwitchActivatedBy = ''
}

/** Content-free timings of agent and chat/terminal switches, so a slow switch shows up in the server log with its numbers.
 * view_switch: the click to the first paint of the new view (what = chat or terminal). When the click asked for one agent the
 * status says as_asked or other_first (another chat painted before it) and, after a link was opened, admitNNN (ms to its access check); terminal_ready: one of the terminal's own
 * loads (metadata, metadata_cached, history or first rendered stream_seed). */
export function recordViewTimingTelemetry(phase: 'view_switch' | 'terminal_ready', sessionId: string, tabId: string, what: string, elapsedMs: number, status?: string, source?: string) {
  if (typeof window === 'undefined' || !sessionId) return
  if (queue.length >= MAX_QUEUED_EVENTS) queue.shift()
  queue.push({ sequence: ++sequence, phase, session_id: sessionId, tab_id: tabId, transport: what, elapsed_ms: Math.round(elapsedMs), ...(status ? { delivery_status: status } : {}), ...(source ? { delivery_source: source } : {}),
    client_time: new Date().toISOString(), performance_ms: Math.round(performance.now() * 1000) / 1000 })
  if (timer === undefined) timer = window.setTimeout(flush, 100)
}

/** Record content-free browser milestones for visible chat events. */
export function recordChatDeliveryTelemetry(
  phase: ChatDeliveryTelemetryPhase,
  sessionId: string,
  events: PollingEvent[],
  transport: string,
  tabId?: string,
): void {
  if (typeof window === 'undefined' || !sessionId) return
  // Catch-up can return a 1,500-event durable tail. Timing diagnostics only
  // need the newest relevant milestones; processing every historical event
  // competes with the chat renderer on the browser's main thread.
  const relevantEvents = events
    .filter(isChatDeliveryTelemetryEvent)
    .slice(-MAX_EVENTS_PER_OBSERVATION)
  for (const event of relevantEvents) {
    if (!shouldRecordMilestone(phase, sessionId, event)) continue
    if (queue.length >= MAX_QUEUED_EVENTS) queue.shift()
    queue.push({
      sequence: ++sequence,
      phase,
      session_id: sessionId,
      event_id: event.id || undefined,
      event_type: event.type || undefined,
      transport,
      tab_id: tabId,
      client_time: new Date().toISOString(),
      performance_ms: Math.round(performance.now() * 1000) / 1000,
      server_event_time: event.timestamp || undefined,
    })
  }
  if (queue.length === 0 || timer !== undefined) return
  timer = window.setTimeout(flush, 100)
}

/** Correlation only: requests overlapping admission, not proof they caused it. */
export function admissionWindowHeaders(): Record<string, string> {
  const pending = readViewSwitch()
  return pending.startedAt && !pending.admittedAt ? { 'X-Client-Switch': pending.switchID } : {}
}
