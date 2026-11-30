import type { PollingEvent } from '../services/api-types'

export type RecentSubmittedPrompt = {
  text: string
  at: number
}

const RECENT_SUBMIT_FALLBACK_MS = 15_000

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
  if (content.startsWith('[AUTO-NOTIFICATION]') || content.startsWith('[Agent message from ')) return true
  if (/^\[CONVERSATION CONTINUITY\]/i.test(content)) return true
  return false
}

function hasVisibleAssistantOutput(event: PollingEvent, payload: Record<string, unknown>): boolean {
  if (event.type === 'streaming_chunk') {
    if (payload.is_thinking === true || payload.chunk_type === 'thinking') return false
    return Boolean(firstText(payload.content, payload.delta, payload.text))
  }
  if (TEXT_EVENT_TYPES.has(event.type || '')) {
    return Boolean(firstText(payload.content, payload.final_result, payload.result, payload.text))
  }
  return false
}

/**
 * Returns the just-sent human prompt if the user cancelled early (Esc / Stop)
 * before the agent emitted any visible reply text or ran any tool call.
 * Returns null once the agent has started responding or calling tools.
 */
export function restorableEarlyCancelPrompt(
  events: PollingEvent[] | undefined,
  recentSubmit?: RecentSubmittedPrompt | null,
  nowMs = Date.now(),
): string | null {
  const fallbackText = recentSubmit && recentSubmit.text.trim() && (nowMs - recentSubmit.at) <= RECENT_SUBMIT_FALLBACK_MS
    ? recentSubmit.text
    : null

  if (!events || events.length === 0) return fallbackText

  for (let i = events.length - 1; i >= 0; i -= 1) {
    const event = events[i]
    const payload = eventPayload(event)

    if (event.type === 'user_message') {
      const rawContent = firstText(payload.content, asRecord(event.data)?.content, payload.text, payload.message)
      if (!rawContent) continue
      if (isNonHumanUserMessage(rawContent, payload)) continue
      const meta = asRecord(payload.metadata)
      const displayContent = typeof meta?.display_content === 'string' && meta.display_content.trim()
        ? meta.display_content
        : rawContent
      return displayContent
    }

    if (isChildExecutionEvent(payload)) continue

    // If a fresh submit just happened moments ago and its user_message echo hasn't
    // reached tabEvents yet, ignore events from before that submit.
    if (fallbackText && recentSubmit) {
      const eventTime = event.timestamp ? Date.parse(event.timestamp) : NaN
      if (Number.isFinite(eventTime) && eventTime < recentSubmit.at - 1000) {
        return fallbackText
      }
    }

    if (PROGRESS_EVENT_TYPES.has(event.type || '')) return null
    if (hasVisibleAssistantOutput(event, payload)) return null
  }

  return fallbackText
}
