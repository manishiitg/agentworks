import type { PollingEvent } from '../services/api-types'
import { stripNextSteps } from './nextSteps'

// A coding agent's plan, shortened for the one-line plan card (#3711). The full text opens in the plan pane.
export type PlanSummary = { title: string; steps: number; peek: string; body: string }

const PLAN_QUESTION = /^approve this plan\?\s*\n?/i
const PLAN_FENCE = /(`{3,}|~{3,})agentworks-plan[ \t]*\n([\s\S]*?)\n\1(?=[ \t]*(?:\n|$))/

/** The plan text inside a plan approval question ("Approve this plan?\n<plan>"). */
export function planFromQuestion(question: string): string {
  return question.replace(PLAN_QUESTION, '').trim()
}

function planEventText(event: PollingEvent): string {
  const outer = event.data as Record<string, unknown> | undefined
  const data = ((outer?.data as Record<string, unknown> | undefined) || outer) as Record<string, unknown> | undefined
  for (const key of ['content', 'final_result', 'result', 'text']) {
    const value = data?.[key]
    if (typeof value === 'string' && value.trim()) {
      const cleaned = stripNextSteps(value).trim()
      const fenced = PLAN_FENCE.exec(cleaned)
      return (fenced ? fenced[2] : cleaned).trim()
    }
  }
  return ''
}

/** The latest assistant reply since the person's last message, used by PlanReadyBar to preview or open the plan.
 * Returns the stored event object itself so Zustand selectors remain referentially stable. */
export function latestPlanReplyEvent(events: PollingEvent[] | undefined): PollingEvent | undefined {
  if (!events) return
  for (let i = events.length - 1; i >= 0; i--) {
    const event = events[i]
    if (event.type === 'user_message') return
    if (event.type !== 'unified_completion' && event.type !== 'llm_generation_end' && event.type !== 'assistant_message') continue
    if (planEventText(event)) return event
  }
}

export function planReplyText(event: PollingEvent | undefined): string {
  return event ? planEventText(event) : ''
}

const stripInlineMarkdown = (line: string) => line
  .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
  .replace(/`([^`]*)`/g, '$1')
  .replace(/\*\*(.+?)\*\*/g, '$1')

const clean = (line: string) => stripInlineMarkdown(line.replace(/^#+\s*/, '')).replace(/^plan:\s*/i, '').trim()

export function summarizePlan(text: string): PlanSummary {
  const body = text.trim()
  const lines = body.split('\n').map(line => line.trim()).filter(Boolean)
  const heading = lines.find(line => /^#{1,6}\s/.test(line))
  const titleLine = heading || lines[0] || ''
  const title = clean(titleLine) || 'Plan'
  const numbered = lines.filter(line => /^\d+[.)]\s/.test(line)).length
  const bullets = lines.filter(line => /^[-*]\s/.test(line)).length
  const peekLine = lines.find(line => line !== titleLine && !/^#{1,6}\s/.test(line)) || ''
  const peek = stripInlineMarkdown(peekLine.replace(/^[-*]\s+|^\d+[.)]\s+/, '')).replace(/\*\*/g, '').replace(/`/g, '')
  return { title, steps: numbered || bullets, peek, body }
}
