import type { PollingEvent } from '../services/api-types'
import { isProvisionalUserMessage } from './clientMessageIdentity'

// Summary and next steps (owner, 26 Nov, like Claude Desktop's card), for every coding app. The agent ends a reply
// with a ```next block of one JSON line (chat_reply_style.go, chatNextStepsNote; keep the format in step):
// {"summary": "...", "question": "...", "options": ["...", "..."]}. The reply's text never shows the block; the
// message box shows it as a card with one-click answers. An answer may instead start a goal or a plan (owner, 28 Nov):
// {"goal": "when the work is done", "label": "..."} or {"plan": "what to plan", "label": "..."}; label is what is sent
// where the app has no goal or plan mode.

export type NextOption = { text: string; goal?: string; plan?: string }
export type NextSteps = { summary: string; question: string; options: NextOption[] }

const str = (value: unknown) => typeof value === 'string' ? value.trim() : ''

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

export function parseNextSteps(text: string): NextSteps | undefined {
  const match = TRAILING_NEXT_BLOCK.exec((text || '').replace(/\s+$/, ''))
  if (!match) return
  try {
    const value = JSON.parse(match[1].trim()) as Record<string, unknown>
    const options = Array.isArray(value.options) ? value.options.map(nextOption).filter((item): item is NextOption => Boolean(item)).slice(0, 3) : []
    const question = typeof value.question === 'string' ? value.question.trim() : ''
    const summary = typeof value.summary === 'string' ? value.summary.trim() : ''
    if (!question || !options.length) return
    return { summary, question, options }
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

/** The reply that carries the card: the chat's last reply, only when it finished after the person's last message.
 * Returns the stored event itself so the store does not re-render the message box on every update. */
export function currentNextStepsEvent(events: PollingEvent[] | undefined): PollingEvent | undefined {
  if (!events) return
  let candidate: PollingEvent | undefined
  for (let i = events.length - 1; i >= 0; i--) {
    const event = events[i]
    if (event.type === 'user_message') {
      // An unechoed provisional user message means the person has sent a newer
      // message that has not produced a durable turn yet; any completion later
      // in tabEvents belongs to the previous turn finishing late (#5326).
      if (isProvisionalUserMessage(event)) return undefined
      return candidate
    }
    if (candidate) continue
    if (event.type !== 'unified_completion' && event.type !== 'llm_generation_end') continue
    const text = completionText(event)
    if (!text) continue
    if (!parseNextSteps(text)) return undefined
    candidate = event
  }
  return candidate
}

export function nextStepsOf(event: PollingEvent | undefined): NextSteps | undefined {
  return event ? parseNextSteps(completionText(event)) : undefined
}

export type NextStepsDiagnosis = {
  reason: 'no_events' | 'provisional_user' | 'user_after_reply' | 'no_next_block' | 'empty_completion' | 'no_completion' | 'matched'
  eventId?: string
  detail: string
}

/** Explains why currentNextStepsEvent matched or returned undefined, using content-free metadata only. */
export function diagnoseNextSteps(events: PollingEvent[] | undefined): NextStepsDiagnosis {
  if (!events || events.length === 0) return { reason: 'no_events', detail: 'count=0' }
  const tail = events.slice(-8).map(e => e.type || '?').join(',')
  let candidate: PollingEvent | undefined
  let sawEmptyCompletion = false
  for (let i = events.length - 1; i >= 0; i--) {
    const event = events[i]
    if (event.type === 'user_message') {
      if (isProvisionalUserMessage(event)) {
        return { reason: 'provisional_user', eventId: event.id, detail: `idx=${i}/${events.length} tail=${tail}` }
      }
      if (!candidate) {
        return { reason: 'user_after_reply', eventId: event.id, detail: `idx=${i}/${events.length} tail=${tail}` }
      }
      return { reason: 'matched', eventId: candidate.id, detail: `count=${events.length} tail=${tail}` }
    }
    if (candidate) continue
    if (event.type !== 'unified_completion' && event.type !== 'llm_generation_end') continue
    const text = completionText(event)
    if (!text) {
      sawEmptyCompletion = true
      continue
    }
    if (!parseNextSteps(text)) {
      return {
        reason: 'no_next_block',
        eventId: event.id,
        detail: `type=${event.type} len=${text.length} fence=${text.includes('```next')} idx=${i}/${events.length} tail=${tail}`,
      }
    }
    candidate = event
  }
  if (candidate) return { reason: 'matched', eventId: candidate.id, detail: `count=${events.length} tail=${tail}` }
  return { reason: sawEmptyCompletion ? 'empty_completion' : 'no_completion', detail: `count=${events.length} tail=${tail}` }
}
