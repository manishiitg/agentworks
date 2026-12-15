import { useState } from 'react'
import { reportClientEvent } from '../../services/clientEvents'
import { teamFailure, teamRequest, type TeamTabAgent, type TeamTarget } from './teamApi'

/** The inviter's own agents in this project that they can share (owner, 12 Dec, #7510). */
export const shareableAgents = (agents: TeamTabAgent[] = []) => agents.filter(agent => agent.mine && agent.kind !== 'terminal' && agent.can_change)

/** All ticked to start (owner, 12 Dec: chats in a Team project are Team-visible by default). */
export function useInviteShareTicks(agents: TeamTabAgent[]) {
  const [unticked, setUnticked] = useState<Record<string, true>>({})
  const ticked = (agent: TeamTabAgent) => !unticked[agent.key]
  const toggle = (agent: TeamTabAgent) => setUnticked(current => {
    const next = { ...current }
    if (next[agent.key]) delete next[agent.key]; else next[agent.key] = true
    return next
  })
  return { agents, ticked, toggle }
}

/** Saves the ticks with the agents' own Share call (POST /agent-rule) and reports the counts to the server's log. */
export async function applyInviteShares(target: TeamTarget, agents: TeamTabAgent[], ticked: (agent: TeamTabAgent) => boolean, project = target.project): Promise<string> {
  let applied = 0, failure = ''
  for (const agent of agents) {
    const team = ticked(agent)
    // A tick is Share, "Let the Team ask it" (#8197): a true/false choice, separate from Pair (who works in the chat).
    if (team === Boolean(agent.shared)) continue
    try { await teamRequest(target, '/agent-rule', 'POST', { agent_key: agent.key, share: team }); applied++ }
    catch (cause) { failure = failure || `${agent.name}: ${teamFailure(cause).message}` }
  }
  const unticked = agents.filter(agent => !ticked(agent)).length
  reportClientEvent('team_invite_share', { project, detail: `applied=${applied},unticked=${unticked},failed=${failure ? 1 : 0}` })
  return failure
}
