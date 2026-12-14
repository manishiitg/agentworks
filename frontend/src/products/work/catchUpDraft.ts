import type { ChatTab } from '../../stores/useChatStore'
import { teamAgentForTab, type TeamTabState } from './teamApi'

// Catch up is one window with two kinds (owner, 12 Dec, #7405): For me (what needs me, what blocks me, updates on my
// work, across this Team or all my Teams) and What others did (a person or Teams). It sends one plain request to the
// person's own agent, which answers in its chat from the Team's search. Each person may add their own buttons: a name
// and the prompt that says what exactly they want back (saved on the server, /api/catch-up-buttons).

export type CatchUpKind = 'me' | 'others'
export type CatchUpButton = { id: string; kind: CatchUpKind; name: string; prompt: string; custom?: boolean }

export const CATCH_UP_SINCE = [
  ['since_last', 'my last catch up'],
  ['today', 'today'],
  ['week', 'this week'],
] as const
export type CatchUpSince = typeof CATCH_UP_SINCE[number][0]

export const CATCH_UP_BUILT_IN: CatchUpButton[] = [
  { id: 'know_team', kind: 'me', name: 'what I should know about this Team', prompt: 'what I should know about this Team: how it works, the decisions that apply now, the current work and who knows what' },
  { id: 'needs_me', kind: 'me', name: 'what needs me', prompt: 'what needs my attention or a decision from me, and what changed in my work' },
  { id: 'blocked', kind: 'me', name: 'what’s blocking me', prompt: 'what is blocking me or my work, who can unblock it and what is still unknown' },
  { id: 'my_updates', kind: 'me', name: 'updates on my work', prompt: 'updates from others on things I own, asked for or am waiting on' },
  { id: 'did', kind: 'others', name: 'what they did', prompt: 'what they finished and what is still in progress' },
  { id: 'now', kind: 'others', name: 'what they’re doing now', prompt: 'what they are working on right now and how far along it is' },
  { id: 'blockers', kind: 'others', name: 'what’s blocked', prompt: 'what is blocked, who can unblock it and what is still unknown' },
  { id: 'decisions', kind: 'others', name: 'the decisions made', prompt: 'the decisions made, who made them and why' },
]

export type CatchUpChoice = {
  kind: CatchUpKind
  /** For me: the Teams to look at. What others did: the Teams picked as a whole. */
  teams: string[]
  teamProjects?: string[]
  allTeams: boolean
  /** What others did: the people picked (names). */
  people: string[]
  since: CatchUpSince
  button: CatchUpButton
  extra: string
}

const sinceWords: Record<CatchUpSince, string> = {
  since_last: "since my last catch up (if you can't tell when that was, the last 24 hours)",
  today: 'today (my local day)',
  week: 'this week',
}

const names = (list: string[]) => list.length < 2 ? list.join('') : `${list.slice(0, -1).join(', ')} and ${list[list.length - 1]}`
const teamWords = (teams: string[]) => `the ${names(teams)} Team${teams.length > 1 ? 's' : ''}`

/** A catch-up request starts with this marker and a short label (#8102), so the chat shows it as one "Catch me up"
 * card with "Preparing…" while the agent works, instead of the whole request. */
export const CATCH_UP_MARKER = '[CATCH-UP]'

/** The label and the full request of a catch-up message, or undefined for any other message. */
export function catchUpRequest(content: string): { label: string; detail: string } | undefined {
  const text = content.trimStart()
  if (!text.startsWith(CATCH_UP_MARKER)) return undefined
  const [first, ...rest] = text.split('\n')
  return { label: first.slice(CATCH_UP_MARKER.length).trim() || 'Catch me up', detail: rest.join('\n').trim() }
}

/** The message the agent gets; the window shows it before sending. */
export function catchUpPrompt(c: CatchUpChoice) {
  const who = c.kind === 'me' ? [] : [...c.people, ...(c.teams.length ? [teamWords(c.teams)] : [])]
  return `${CATCH_UP_MARKER} Catch me up${who.length ? ' on ' + names(who) : ''}\n${catchUpRequestText(c)}`
}

function catchUpRequestText(c: CatchUpChoice) {
  const extra = c.extra.trim() ? ` ${c.extra.trim().replace(/([^.!?])$/, '$1.')}` : ''
  const ask = `${c.button.prompt.trim().replace(/[.!?]$/, '')}.${extra}`
  if (c.kind === 'me') {
    const scope = c.allTeams ? 'all my Teams' : teamWords(c.teams)
    return `Catch me up on what matters to me in ${scope}, ${sinceWords[c.since]}: ${ask}\n` +
      `Use the Team's shared work (team_sync search${c.allTeams ? ' with project="all"' : ''}), give each point its source and time, and say what you couldn't check. For relevant sources, use team_sync action=context only for the requested Teams; when it returns a team_brain_guide, also check that Team brain (and what changed in it) as the guide says. Keep private results out of shared chats.`
  }
  const who = [...c.people, ...(c.teams.length ? [teamWords(c.teams)] : [])]
  const person = c.teamProjects?.length
    ? ` separately for only the selected Teams (project IDs in order: ${c.teamProjects.join(', ')}). Do not include any other Team`
    : c.people.length ? ' (project="all", person set to each person, so their work in every Team counts)' : ''
  return `What did ${names(who)} do, ${sinceWords[c.since]}? Tell me ${ask}\n` +
    `Use team_sync search${person}, give each point its Team, source and time, and say what you couldn't check. For relevant sources, use team_sync action=context only for the requested Teams; when it returns a team_brain_guide, also check that Team brain (and what changed in it) as the guide says. Keep private results out of shared chats.`
}

/** Repeat on a schedule (owner, 12 Dec: "less UI, more agents"): the person says when in their own words (any time or
 * frequency) and their agent sets it up with its own schedule tool, in that chat. Blank asks the agent to ask. */
export function catchUpSchedulePrompt(when: string, request: string) {
  const timing = when.trim() ? `this often: ${when.trim()}` : 'on a schedule; first ask me how often and at what time'
  return `Set up a schedule with your schedule tool that sends you the catch up request below ${timing}. Use my time zone and ` +
    `deliver it in this chat. Confirm only after it is saved, and tell me how to change or stop it.\n\nCatch up request:\n${request}`
}

// Since and the button are kept for next time, per kind, in this browser; Teams and people follow where it opened.
const KEY = 'agentworks.catchUp.v2'
type Kept = Partial<Record<CatchUpKind, { since?: string; button?: string }>>
export function savedCatchUpChoice(kind: CatchUpKind): { since: CatchUpSince; button?: string } {
  try {
    const kept = (JSON.parse(localStorage.getItem(KEY) || '{}') as Kept)[kind] || {}
    return { since: CATCH_UP_SINCE.some(([v]) => v === kept.since) ? kept.since as CatchUpSince : 'since_last', button: kept.button }
  } catch { return { since: 'since_last' } }
}
export function saveCatchUpChoice(kind: CatchUpKind, since: CatchUpSince, button: string) {
  try {
    const kept = JSON.parse(localStorage.getItem(KEY) || '{}') as Kept
    localStorage.setItem(KEY, JSON.stringify({ ...kept, [kind]: { since, button } }))
  } catch { /* private window: not kept */ }
}

/** Whether teammates can read this own agent's chat (Team, #7509): the Catch up warning. */
export function teamCanReadChat(state: TeamTabState, tab: ChatTab) {
  const agent = teamAgentForTab(state, tab.metadata?.agentProfileConversationKey, tab.metadata?.agentProfileIsDefaultAgent === true, true)
  return Boolean(agent?.in_team)
}
