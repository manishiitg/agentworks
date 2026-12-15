import type { PollingEvent } from '../services/api-types'
import { isProvisionalUserMessage } from './clientMessageIdentity'

// Summary and next steps (owner, 26 Nov, like Claude Desktop's card), for every coding app. The agent ends a reply
// with a ```next block of one JSON line (chat_reply_style.go, chatNextStepsNote; keep the format in step):
// {"summary": "...", "question": "...", "options": ["...", "..."]}.
//
// The backend is the primary source of truth (runtime_state.next_card in agent_go/cmd/server/next_card_waiting.go).
// parseNextSteps/currentNextStepsEvent stay as a compatibility fallback only when runtime_state.next_card is absent
// (for example older Mac binaries over paired-mac relay or offline relay caches).

export type NextOption = { text: string; goal?: string; plan?: string }
// priority: a card is 'high' unless the agent marks it 'low' (#8210); only a high card counts as needing you
// (left-menu Pick, Mobile Needs you).
// for: the teammate this question was sent to (#8206); the server sends it to them, the card only says so.
export type NextSteps = { summary: string; question: string; options: NextOption[]; priority?: 'high' | 'low'; for?: string }

const str = (value: unknown) => (typeof value === 'string' ? value.trim() : '')

function nextOption(item: unknown): NextOption | undefined {
  if (typeof item === 'string') return item.trim() ? { text: item.trim() } : undefined
  if (!item || typeof item !== 'object' || Array.isArray(item)) return
  const value = item as Record<string, unknown>
  const goal = str(value.goal), plan = str(value.plan), label = str(value.label)
  if (goal) return { text: label || goal, goal }
  if (plan) return { text: label || plan, plan }
  return label ? { text: label } : undefined
}

// Closed ```next ... ``` blocks (never crossing a closing fence so multiple blocks in one
// multi-pass/steered reply stay independent) and an open trailing block while still streaming.
const CLOSED_NEXT_BLOCK = /\n?```next[ \t]*\r?\n((?:(?!```)[\s\S])*?)\r?\n?```[ \t]*/g
const TRAILING_NEXT_BLOCK = /\n?```next[ \t]*\r?\n((?:(?!```)[\s\S])*?)\r?\n?```[ \t]*$/
const OPEN_NEXT_BLOCK = /\n?```next[ \t]*(\r?\n(?:(?!```)[\s\S])*)?$/

/** The reply's text without its next-steps block(s) (also while a block is still streaming in). */
export function stripNextSteps(text: string): string {
  if (!text || !text.includes('```next')) return text
  const withoutClosed = text.replace(/\s+$/, '').replace(CLOSED_NEXT_BLOCK, '')
  const withoutOpen = withoutClosed.replace(OPEN_NEXT_BLOCK, '')
  return withoutOpen.replace(/\n{3,}/g, '\n\n').replace(/\s+$/, '')
}

/** Compatibility fallback parser for replies when backend runtime_state.next_card is unavailable. */
export function parseNextSteps(text: string): NextSteps | undefined {
  const match = TRAILING_NEXT_BLOCK.exec((text || '').replace(/\s+$/, ''))
  if (!match) return
  try {
    const value = JSON.parse(match[1].trim()) as Record<string, unknown>
    const options = Array.isArray(value.options)
      ? value.options.map(nextOption).filter((item): item is NextOption => Boolean(item)).slice(0, 3)
      : []
    const question = typeof value.question === 'string' ? value.question.trim() : ''
    const summary = typeof value.summary === 'string' ? value.summary.trim() : ''
    if (!question || !options.length) return
    const priority = str(value.priority).toLowerCase() === 'low' ? 'low' : 'high'
    return { summary, question, options, priority }
  } catch {
    return
  }
}

function completionText(event: PollingEvent): string {
  const outer = event.data as Record<string, unknown> | undefined
  const data = ((outer?.data as Record<string, unknown> | undefined) || outer) as Record<string, unknown> | undefined
  for (const key of ['content', 'final_result', 'result']) {
    const value = data?.[key]
    if (typeof value === 'string' && value.trim()) return value
  }
  return ''
}

function eventMetadata(event: PollingEvent): Record<string, unknown> | undefined {
  const outer = event.data as Record<string, unknown> | undefined
  const data = ((outer?.data as Record<string, unknown> | undefined) || outer) as Record<string, unknown> | undefined
  const meta = data?.metadata
  return meta && typeof meta === 'object' && !Array.isArray(meta) ? (meta as Record<string, unknown>) : undefined
}

function isNonPersonUserMessageEvent(event: PollingEvent): boolean {
  if (event.type !== 'user_message') return false
  const meta = eventMetadata(event)
  if (!meta) return false
  if (meta.source === 'agent_message' || meta.source === 'app_restart') return true
  if (meta.source === 'queued_batch') return meta.combined_person_input !== true
  return typeof meta.system_notice_kind === 'string' && meta.system_notice_kind.trim().length > 0
}

function precedingUserMessageIsNonPerson(events: PollingEvent[], idx: number): boolean {
  for (let j = idx - 1; j >= 0; j--) {
    const ev = events[j]
    if (ev.type === 'user_message') return isNonPersonUserMessageEvent(ev)
    if ((ev.type === 'unified_completion' || ev.type === 'llm_generation_end') && completionText(ev)) return false
  }
  return false
}

/** Compatibility fallback scanner when backend runtime_state.next_card is absent (older Mac / offline relay). */
export function currentNextStepsEvent(events: PollingEvent[] | undefined): PollingEvent | undefined {
  if (!events) return
  for (let i = events.length - 1; i >= 0; i--) {
    const event = events[i]
    if (event.type === 'user_message') {
      if (isProvisionalUserMessage(event)) return undefined
      if (isNonPersonUserMessageEvent(event)) continue
      return undefined
    }
    if (event.type !== 'unified_completion' && event.type !== 'llm_generation_end') continue
    const text = completionText(event)
    if (!text) continue
    if (parseNextSteps(text)) return event
    const replyToAgent = typeof (event as { reply_to_agent_message_id?: unknown }).reply_to_agent_message_id === 'string'
      ? (event as { reply_to_agent_message_id?: string }).reply_to_agent_message_id!.trim()
      : ''
    if (replyToAgent || precedingUserMessageIsNonPerson(events, i)) continue
    return undefined
  }
  return undefined
}

export function nextStepsOf(event: PollingEvent | undefined): NextSteps | undefined {
  return event ? parseNextSteps(completionText(event)) : undefined
}

/** Whether a session without runtime_state.next_card may fall back to parsing tabEvents (older Mac / offline relay). */
export function canFallbackParseNextSteps(
  sessionId: string | null | undefined,
  runtimeState: { next_card?: unknown; next_card_waiting?: boolean } | undefined,
): boolean {
  if (!sessionId || runtimeState?.next_card) return false
  return runtimeState === undefined || runtimeState.next_card_waiting === true || sessionId.startsWith('paired-mac-')
}
