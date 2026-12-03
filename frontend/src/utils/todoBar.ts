import type { PollingEvent } from '../services/api-types'
import { codingAgentPlan, type CodingAgentPlan, type CodingAgentPlanItem } from '../../shared/session/transcript/codingAgentPlan'

/** The chat's live to-do list as the bar above the message box shows it (Track steps, owner 2 Dec). */
export type TodoBarState = {
  plan: CodingAgentPlan
  done: number
  total: number
  /** The step in progress, or the first one not started. */
  current?: CodingAgentPlanItem
  /** The turn that made the list was stopped (Stop or Esc) with steps left. */
  stopped: boolean
}

function userText(event: PollingEvent): string {
  const outer = event.data as Record<string, unknown> | undefined
  const data = (outer?.data && typeof outer.data === 'object' ? outer.data : outer) as Record<string, unknown> | undefined
  return typeof data?.content === 'string' ? data.content.trim() : ''
}

/** Sent by the bar's Continue: the agent finishes the open steps of its own list. */
export const TODO_CONTINUE_MESSAGE = 'Continue with the open steps on your to-do list.'

// Messages the app sends on its own (a continue nudge, another agent's message) start with a bracketed marker and,
// like Continue, keep the list on screen. A finished list leaves with anything else the person sends; an unfinished
// one stays (the person may be answering the agent's question mid-list, #5547) until the agent writes a new list.
const keepsList = (event: PollingEvent) => {
  const text = userText(event)
  return text.startsWith('[') || text.startsWith(TODO_CONTINUE_MESSAGE)
}

/** The newest to-do list in the chat, or undefined when there is none or the person has moved on since. */
export function latestTodo(events: PollingEvent[] | undefined): TodoBarState | undefined {
  if (!events?.length) return undefined
  // Only a Stop after the newest message counts: an older one belongs to a turn already continued.
  let stopped = false
  let afterMessage = false
  let personMessage = false
  for (let i = events.length - 1; i >= 0; i--) {
    const event = events[i]
    if (event.type === 'user_message') {
      personMessage ||= !keepsList(event)
      afterMessage = true
      continue
    }
    if (event.type === 'context_cancelled') { stopped ||= !afterMessage; continue }
    if (event.type !== 'coding_agent_plan') continue
    const plan = codingAgentPlan(event)
    if (!plan || !plan.items.length) return undefined
    const done = plan.items.filter(item => item.status === 'completed').length
    if (personMessage && done === plan.items.length) return undefined
    const current = plan.items.find(item => item.status === 'running') || plan.items.find(item => item.status === 'pending')
    return { plan, done, total: plan.items.length, current, stopped: stopped && done < plan.items.length }
  }
  return undefined
}
