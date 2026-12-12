import type { ChatTab } from '../../stores/useChatStore'
import { teamAgentForTab, type TeamTabState } from './teamApi'

// Catch up asks a few things, then sends one plain request to the person's own agent (owner, 12 Dec, #7405): which
// Teams, who, since when and what to focus on. The agent answers in its chat from the Team's search; nothing here
// reads Team work itself.

export const CATCH_UP_SINCE = [
  ['since_last', 'Since my last catch up'],
  ['today', 'Today'],
  ['week', 'This week'],
] as const
export const CATCH_UP_FOCUS = [
  ['needs_me', 'What needs me'],
  ['everything', 'Everything'],
  ['blockers', 'Blockers'],
  ['decisions', 'Decisions'],
] as const
export type CatchUpSince = typeof CATCH_UP_SINCE[number][0]
export type CatchUpFocus = typeof CATCH_UP_FOCUS[number][0]

export type CatchUpChoice = {
  teams: string[]
  allTeams: boolean
  people: string[]
  since: CatchUpSince
  focus: CatchUpFocus
  extra: string
}

const sinceWords: Record<CatchUpSince, string> = {
  since_last: "since my last catch up (if you can't tell when that was, the last 24 hours)",
  today: 'today (my local day)',
  week: 'this week',
}
const focusWords: Record<CatchUpFocus, string> = {
  needs_me: "what needs my attention, what changed and what's next",
  everything: 'everything that happened, grouped by Team',
  blockers: 'what is blocked, who can unblock it and what is still unknown',
  decisions: 'the decisions made, who made them and why',
}

const names = (list: string[]) => list.length < 2 ? list.join('') : `${list.slice(0, -1).join(', ')} and ${list[list.length - 1]}`

/** The message the agent gets; the sheet shows it before sending. */
export function catchUpPrompt(c: CatchUpChoice) {
  const teams = c.allTeams ? 'all my Teams' : `the ${names(c.teams)} Team${c.teams.length > 1 ? 's' : ''}`
  const scope = c.people.length ? `${names(c.people)}'s work in ${teams}` : teams
  const extra = c.extra.trim() ? ` ${c.extra.trim().replace(/([^.!?])$/, '$1.')}` : ''
  return `Catch me up on ${scope}, ${sinceWords[c.since]}: ${focusWords[c.focus]}.${extra}\n` +
    "Use the Team's shared work (team_sync search), give each point its source and time, and say what you couldn't check."
}

// Since and focus are kept for next time, per viewer in this browser; Teams and people follow where Catch up opened.
const KEY = 'agentworks.catchUp.v1'
export function savedCatchUpChoice(): Pick<CatchUpChoice, 'since' | 'focus'> {
  try {
    const raw = JSON.parse(localStorage.getItem(KEY) || '{}')
    return {
      since: CATCH_UP_SINCE.some(([v]) => v === raw.since) ? raw.since : 'since_last',
      focus: CATCH_UP_FOCUS.some(([v]) => v === raw.focus) ? raw.focus : 'needs_me',
    }
  } catch { return { since: 'since_last', focus: 'needs_me' } }
}
export function saveCatchUpChoice(c: Pick<CatchUpChoice, 'since' | 'focus'>) {
  try { localStorage.setItem(KEY, JSON.stringify({ since: c.since, focus: c.focus })) } catch { /* private window: not kept */ }
}

/** Whether teammates can read this own agent's chat (shared, chat not Summaries-only or private): the Catch up warning. */
export function teamCanReadChat(state: TeamTabState, tab: ChatTab) {
  const agent = teamAgentForTab(state, tab.metadata?.agentProfileConversationKey, tab.metadata?.agentProfileIsDefaultAgent === true, true)
  return Boolean(agent?.in_team && (agent.chat_share === '' || agent.chat_share === 'write'))
}
