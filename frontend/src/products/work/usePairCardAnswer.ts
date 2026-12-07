import { useMemo } from 'react'
import { useAuthStore } from '../../stores/useAuthStore'
import { crewPairAction, teamAgentFor, useTeamTab } from './teamApi'

type PairTabMeta = { agentProfileTabCanWrite?: boolean; agentProfileTabOwnerID?: string; agentProfileProjectId?: string; agentProfileConversationKey?: string }

/** While you pair in a teammate's chat, its question and approval cards are yours to answer too (owner, 7 Dec: ease
 * of use first). Returns the answer sender for the card body, or undefined when you are not pairing in this chat. */
export function usePairCardAnswer(meta?: PairTabMeta): ((body: unknown) => Promise<unknown>) | undefined {
  const viewer = useAuthStore(state => state.user?.id)
  const watching = meta?.agentProfileTabCanWrite === false && meta.agentProfileTabOwnerID !== viewer
  const team = useTeamTab(watching ? meta?.agentProfileProjectId : undefined)
  const agent = watching ? teamAgentFor(team.view?.agents, meta?.agentProfileConversationKey) : undefined
  const target = team.target
  const agentId = agent?.can_pair_write ? agent.id : undefined
  return useMemo(() => (target && agentId ? (body: unknown) => crewPairAction(target, agentId, 'answer', body) : undefined), [target, agentId])
}
