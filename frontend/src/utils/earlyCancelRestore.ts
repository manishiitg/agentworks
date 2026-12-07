import type { PollingEvent } from '../services/api-types'
import { composerTextFromSentMessage } from './chatMessageContent'

export type RecentSubmittedPrompt = {
  text: string
  at: number
}

export type EarlyCancelTarget = {
  text: string
  /** Durable server user_message event id when known (sequence > 0, non-provisional). */
  eventId?: string
  /** Durable server sequence (> 0) when known. */
  sequence?: number
}

export type EarlyCancelTakeBackOutcome =
  | 'rewound'
  | 'cancelled'
  | 'aborted_progress'
  | 'aborted_changed'
  | 'failed'
  | 'timed_out'

export type EarlyCancelTakeBackOptions = {
  target: EarlyCancelTarget
  getEvents: () => PollingEvent[] | undefined
  rewind: (eventId: string) => Promise<unknown>
  onRewound: (eventId: string) => void
  waitForCancel?: Promise<unknown>
  isCancelled?: () => boolean
  retryDelaysMs?: readonly number[]
  sleep?: (ms: number) => Promise<void>
}

const RECENT_SUBMIT_FALLBACK_MS = 15_000
const DEFAULT_REWIND_RETRY_DELAYS_MS = [0, 100, 180, 280, 400, 550] as const

const PROGRESS_EVENT_TYPES = new Set([
  'tool_call_start',
  'tool_call_end',
  'tool_call_error',
  'coding_agent_question',
  'request_human_feedback',
  'blocking_human_feedback',
  'plan_approval',
  'conversation_end',
  'conversation_error',
  'agent_error',
])

const TEXT_EVENT_TYPES = new Set([
  'llm_generation_end',
  'unified_completion',
  'assistant_message',
])

const NON_PROSE_CHUNK_SOURCES = new Set([
  'terminal',
  'prompt_accepted',
])

const asRecord = (value: unknown): Record<string, unknown> | undefined =>
  value && typeof value === 'object' ? (value as Record<string, unknown>) : undefined

function eventPayload(event: PollingEvent): Record<string, unknown> {
  const outer = asRecord(event.data)
  return asRecord(outer?.data) || outer || {}
}

function firstText(...values: unknown[]): string {
  for (const value of values) {
    if (typeof value === 'string' && value.trim()) return value.trim()
  }
  return ''
}

function isChildExecutionEvent(payload: Record<string, unknown>): boolean {
  const meta = asRecord(payload.metadata)
  return meta?.execution_kind === 'background_agent' || meta?.is_subagent === true
}

function isNonHumanUserMessage(content: string, payload: Record<string, unknown>): boolean {
  const meta = asRecord(payload.metadata)
  if (meta?.is_automated === true || meta?.auto_notification === true || meta?.synthetic === true) return true
  if (meta?.source === 'team_pair') return true
  if (content.startsWith('[AUTO-NOTIFICATION]') || content.startsWith('[Agent message from ')) return true
  if (/^\[CONVERSATION CONTINUITY\]/i.test(content)) return true
  return false
}

function hasVisibleAssistantOutput(event: PollingEvent, payload: Record<string, unknown>): boolean {
  const meta = asRecord(payload.metadata)
  if (event.type === 'streaming_chunk') {
    if (payload.is_thinking === true || payload.chunk_type === 'thinking') return false
    const sourceRaw = typeof payload.source === 'string'
      ? payload.source
      : typeof meta?.source === 'string'
        ? meta.source
        : ''
    if (sourceRaw && NON_PROSE_CHUNK_SOURCES.has(sourceRaw.trim().toLowerCase())) return false
    return Boolean(firstText(payload.content, payload.delta, payload.text))
  }
  if (TEXT_EVENT_TYPES.has(event.type || '')) {
    return Boolean(firstText(payload.content, payload.final_result, payload.result, payload.text, meta?.partial_response))
  }
  return false
}

function isDurableUserMessage(event: PollingEvent): boolean {
  return Boolean(
    event.id &&
    !event.id.startsWith('user-message-') &&
    typeof event.sequence === 'number' &&
    event.sequence > 0,
  )
}

function readRewindErrorCode(cause: unknown): string {
  const record = asRecord(cause)
  const response = asRecord(record?.response)
  const data = asRecord(response?.data)
  const nestedError = asRecord(data?.error)
  if (typeof nestedError?.code === 'string') return nestedError.code
  if (typeof record?.code === 'string') return record.code
  return ''
}

/**
 * Returns the just-sent human prompt (and its durable event identity when
 * available) if the user cancelled early (Esc / Stop) before the agent emitted
 * any visible reply text or ran any tool call.
 * Returns null once the agent has started responding or calling tools.
 */
export function findRestorableEarlyCancel(
  events: PollingEvent[] | undefined,
  recentSubmit?: RecentSubmittedPrompt | null,
  nowMs = Date.now(),
): EarlyCancelTarget | null {
  const fallbackText = recentSubmit && recentSubmit.text.trim() && (nowMs - recentSubmit.at) <= RECENT_SUBMIT_FALLBACK_MS
    ? recentSubmit.text
    : null

  if (!events || events.length === 0) return fallbackText ? { text: fallbackText } : null

  for (let i = events.length - 1; i >= 0; i -= 1) {
    const event = events[i]
    const payload = eventPayload(event)

    if (event.type === 'user_message') {
      const rawContent = firstText(payload.content, asRecord(event.data)?.content, payload.text, payload.message)
      if (!rawContent) continue
      if (isNonHumanUserMessage(rawContent, payload)) continue
      const meta = asRecord(payload.metadata)
      const displayContent = composerTextFromSentMessage(typeof meta?.display_content === 'string' && meta.display_content.trim()
        ? meta.display_content
        : rawContent)
      return isDurableUserMessage(event)
        ? { text: displayContent, eventId: event.id, sequence: event.sequence }
        : { text: displayContent }
    }

    if (isChildExecutionEvent(payload)) continue

    // If a fresh submit just happened moments ago and its user_message echo hasn't
    // reached tabEvents yet, ignore events from before that submit.
    if (fallbackText && recentSubmit) {
      const eventTime = event.timestamp ? Date.parse(event.timestamp) : NaN
      if (Number.isFinite(eventTime) && eventTime < recentSubmit.at - 1000) {
        return { text: fallbackText }
      }
    }

    if (PROGRESS_EVENT_TYPES.has(event.type || '')) return null
    if (hasVisibleAssistantOutput(event, payload)) return null
  }

  return fallbackText ? { text: fallbackText } : null
}

/**
 * Convenience wrapper returning only the prompt text for an early cancel.
 */
export function restorableEarlyCancelPrompt(
  events: PollingEvent[] | undefined,
  recentSubmit?: RecentSubmittedPrompt | null,
  nowMs = Date.now(),
): string | null {
  return findRestorableEarlyCancel(events, recentSubmit, nowMs)?.text ?? null
}

const defaultSleep = (ms: number) => new Promise<void>(resolve => { setTimeout(resolve, ms) })

/**
 * Rewinds the cancelled user message (and trailing Stopped row) on the server
 * once the cancelled turn releases the session lane (#5145). Re-checks live
 * events before every attempt so a reply or tool call that arrived before the
 * cancel took effect is never silently discarded.
 */
export async function takeBackEarlyCancelOnServer({
  target,
  getEvents,
  rewind,
  onRewound,
  waitForCancel,
  isCancelled,
  retryDelaysMs = DEFAULT_REWIND_RETRY_DELAYS_MS,
  sleep = defaultSleep,
}: EarlyCancelTakeBackOptions): Promise<EarlyCancelTakeBackOutcome> {
  if (waitForCancel) {
    try {
      await waitForCancel
    } catch {
      // Cancel is best-effort; still check whether the turn stopped cleanly.
    }
  }

  for (const delay of retryDelaysMs) {
    if (delay > 0) await sleep(delay)
    if (isCancelled?.()) return 'cancelled'

    const current = findRestorableEarlyCancel(getEvents(), null)
    if (!current) return 'aborted_progress'

    if (target.eventId) {
      if (current.eventId !== target.eventId) return 'aborted_changed'
    } else {
      if (current.text !== target.text) return 'aborted_changed'
      if (!current.eventId) continue
    }

    const eventId = current.eventId
    if (!eventId) continue

    try {
      await rewind(eventId)
      if (isCancelled?.()) return 'cancelled'
      onRewound(eventId)
      return 'rewound'
    } catch (cause) {
      if (readRewindErrorCode(cause) === 'turn_running') continue
      return 'failed'
    }
  }

  return 'timed_out'
}
