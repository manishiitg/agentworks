import { Lock, Users } from 'lucide-react'
import type { TeamPairState } from '../../products/work/teamApi'

/** Server-backed Team sharing state for one of the viewer's own agents (display only, never an access gate). */
export interface AgentTeamShare {
  inTeam: boolean
  audience?: 'whole_team' | 'chosen'
  chosenPeople?: string[]
}

export interface AgentShareDisplay {
  label: 'Private' | 'Team'
  tooltip: string
}

export function agentTeamShareFromRow(row?: {
  mine?: boolean
  in_team?: boolean
  audience?: 'whole_team' | 'chosen'
  chosen_people?: { name: string }[]
}): AgentTeamShare | undefined {
  if (row?.mine !== true || !row.in_team) return undefined
  return { inTeam: true, audience: row.audience, chosenPeople: row.chosen_people?.map(person => person.name).filter(Boolean) }
}

/** Sharing is Private or Team (owner, 10 Dec, #6870). A Private agent's left-menu row stays clean, so it has no display here. */
export function describeAgentShare(share?: AgentTeamShare): AgentShareDisplay | null {
  if (!share?.inTeam) return null
  if (share.audience === 'chosen') return { label: 'Team', tooltip: `Team: shared with ${(share.chosenPeople || []).join(', ') || 'nobody yet'}` }
  return { label: 'Team', tooltip: 'Team: teammates can read this chat and ask this agent' }
}

/** Your own agent kept Private while the project's Team is on: the header's pill still says so. */
export const privateShare: AgentShareDisplay = { label: 'Private', tooltip: 'Private: only you' }

/** "Pairing with Riya" while your chat is open to a teammate to type in; '' otherwise. */
export function pairingLabel(pair?: TeamPairState | null): string {
  if (!pair?.active) return ''
  if (pair.scope === 'whole_team') return 'Pairing with everyone'
  const names = (pair.people || []).map(person => person.name).filter(Boolean)
  return names.length ? `Pairing with ${names[0]}${names.length > 1 ? ` +${names.length - 1}` : ''}` : 'Pairing'
}

export function AgentShareIcon({ info, className = 'h-3.5 w-3.5 shrink-0' }: { info: AgentShareDisplay; className?: string }) {
  return info.label === 'Private' ? <Lock aria-hidden="true" className={className} /> : <Users aria-hidden="true" className={className} />
}

/** Only display the server's admitted own-row sharing state; this is not an access gate. Shown on hover in the left menu
 * (#4889, #6638). */
export function AgentInTeamMark({ on, share, className = 'inline-flex' }: { on?: boolean; share?: AgentTeamShare; className?: string }) {
  const info = describeAgentShare(share ?? (on ? { inTeam: true } : undefined))
  if (!info) return null
  return (
    <span role="img" title={info.tooltip} aria-label={info.tooltip} className={`${className} shrink-0 items-center text-muted-foreground`}>
      <Users aria-hidden="true" className="h-3 w-3 shrink-0" />
    </span>
  )
}
