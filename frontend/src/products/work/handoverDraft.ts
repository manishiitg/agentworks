import type { TeamTabView } from './teamApi'

// Hand work to a teammate (#7449, owner approved 12 Dec): the person says what, to whom, what to do and by when; their
// own agent writes the handover from its chat and sends it as a request to that teammate, whose card offers
// Start with my agent / Not now. The receiver always decides; the agent follows it to done and asks the sender to check.

/** The Team panel's person row asks a handover's card in the open chat to show itself (detail.id); the card cancels the
 * event when it is there, so the row can fall back to the person's agents. */
export const OPEN_HANDOVER_EVENT = 'agentworks:open-handover'

export function revealHandover(id?: string): boolean {
  return !!id && !window.dispatchEvent(new CustomEvent(OPEN_HANDOVER_EVENT, { cancelable: true, detail: { id } }))
}

export const HANDOVER_WHAT = [
  ['chat', 'this chat’s work'],
  ['new', 'a new request'],
] as const
export type HandoverWhat = typeof HANDOVER_WHAT[number][0]

export const HANDOVER_ASK = [
  ['fix', 'fix it', ''],
  ['look', 'look into it', 'find the cause, don’t change anything yet'],
  ['review', 'review it', ''],
  ['decide', 'decide', 'make a call and say why'],
] as const
export type HandoverAsk = typeof HANDOVER_ASK[number][0]

export const HANDOVER_WHEN = [
  ['today', 'today'],
  ['week', 'this week'],
  ['no_rush', 'no rush'],
  ['urgent', 'urgent'],
] as const
export type HandoverWhen = typeof HANDOVER_WHEN[number][0]

/** A teammate who can get the handover; line is their agents' purpose, when they set one. */
export type HandoverPerson = { user_id: string; name: string; line?: string }

export type HandoverChoice = {
  what: HandoverWhat
  person: HandoverPerson
  ask: HandoverAsk
  when: HandoverWhen
  note: string
  tracker: boolean
}

const askWords: Record<HandoverAsk, string> = {
  fix: 'fix it',
  look: 'look into it (find the cause; don’t change anything yet)',
  review: 'review it',
  decide: 'decide (make a call and say why)',
}
const whenWords: Record<HandoverWhen, string> = { today: 'today', week: 'this week', no_rush: 'no rush', urgent: 'urgent' }

/** The teammates in this Team (not you, not still invited), each with their shared agents' purpose line. */
export function handoverPeople(view?: Pick<TeamTabView, 'people' | 'agents'>): HandoverPerson[] {
  return (view?.people || []).filter(p => !p.you && p.note !== 'you' && p.note !== 'invited').map(p => {
    const purposes = [...new Set((view?.agents || []).filter(a => a.owner_id === p.user_id && a.in_team && a.purpose?.trim()).map(a => a.purpose.trim()))]
    return { user_id: p.user_id, name: p.name, line: purposes.slice(0, 2).join(' · ') || undefined }
  })
}

/** The message the person's own agent gets; the window shows it before sending. The teammate is addressed by user ID
 * (a stable identity), and named only in the words. */
export function handoverPrompt(c: HandoverChoice) {
  const name = c.person.name
  const note = c.note.trim()
  const source = c.what === 'chat'
    ? 'from this chat'
    : `from what I say here${note ? '' : ' (ask me first what it is)'}`
  return [
    `Hand ${c.what === 'chat' ? 'this chat’s work' : 'a new request'} to my teammate ${name} to ${askWords[c.ask]}, ${whenWords[c.when]}.`,
    ...(note ? [`What they should know: ${note.replace(/([^.!?])$/, '$1.')}`] : []),
    `1. Write the handover ${source}: a title of at most 80 characters, then "What's wrong", "What I found" and "Done when". Say what I'm asking (${askWords[c.ask].replace(/ \(.*\)$/, '')}) and by when (${whenWords[c.when]}). Attach the relevant files and screenshots you have.`,
    c.tracker
      ? '2. If the Team has an issue tracker (team_sync status lists it), open an issue there with the handover and use its link as ref. No tracker: skip this.'
      : '2. Don’t open an issue for it.',
    `3. Send it with your messages send tool: target="person:${c.person.user_id}", the title, ref, files, and buttons=["Start with my agent","Not now"].`,
    '4. Tell me in one line that it was sent.',
    `5. When ${name}'s agent reports back, tell me the status. When it says it's done, ask me "Looks good or still broken?". If still broken, send it back to that agent in the same thread with my note.`,
  ].join('\n')
}
