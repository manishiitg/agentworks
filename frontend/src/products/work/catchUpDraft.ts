// Shared markers and defaults for Catch up requests and Team resource discovery cards (#8102, #8829).

export const BUILT_IN_CATCH_UP_PROMPT =
  'Focus on decisions made, meaningful progress, blockers, and anything that needs my attention. Keep it concise — not a raw activity log — and include dates and sources.'

/** A catch-up or resource-discovery request starts with this marker and a short label (#8102), so the chat shows
 * it as one collapsed card with "Preparing…" while the agent works, instead of the whole request. */
export const CATCH_UP_MARKER = '[CATCH-UP]'

/** The label and the full request of a catch-up message, or undefined for any other message. */
export function catchUpRequest(content: string): { label: string; detail: string } | undefined {
  const text = content.trimStart()
  if (!text.startsWith(CATCH_UP_MARKER)) return undefined
  const [first, ...rest] = text.split('\n')
  return { label: first.slice(CATCH_UP_MARKER.length).trim() || 'Catch me up', detail: rest.join('\n').trim() }
}

/** One-click welcome Catch up request from JoinWelcome (#8829, replaces retired CatchUpSheet). */
export function joinWelcomeCatchUpPrompt(teamName: string): string {
  return `${CATCH_UP_MARKER} Catch me up on ${teamName}\n` +
    `Catch me up on what I should know about the ${teamName} Team: how it works, recent decisions, current progress, blockers and who knows what.\n` +
    `Use team_sync action=search, brain_search (for Team and Organization Knowledge Bases), and team_sync action=context. Give each point its source and date, say what you couldn't check, and keep private results out of shared chats.`
}
