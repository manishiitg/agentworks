import { Lock, Users } from 'lucide-react'

/** Server-backed Team sharing state for one of the viewer's own agents (display only, never an access gate). */
export interface AgentTeamShare {
  inTeam: boolean
  /** The agent's one sharing choice (#8197): chosen or whole_team (only_me has no mark). */
  audience?: string
  /** Chosen people's names, from the server's row (the same field as the header chip). */
  people?: string[]
}

export interface AgentShareDisplay {
  headerLabel: string
  shortLabel: string
  tooltip: string
  tone: 'team-visible' | 'only-me'
  hidden: boolean
}

export function agentTeamShareFromRow(row?: {
  mine?: boolean
  in_team?: boolean
  audience?: string
  people?: { name?: string }[]
}): AgentTeamShare | undefined {
  const audience = row?.audience || (row?.in_team ? 'whole_team' : 'only_me')
  if (row?.mine !== true || audience === 'only_me') return undefined
  return { inTeam: true, audience, people: (row.people || []).map(person => person.name || '').filter(Boolean) }
}

/** Sharing is one switch, Team or Private (owner, 12 Dec, #7509): Team is listed and readable by teammates, so only
 *  shared agents show a mark or header pill. The readable state is Team (#8179, owner 14 Dec; Shared means people can
 *  also message it). */
export function describeAgentShare(share?: AgentTeamShare): AgentShareDisplay | null {
  if (!share?.inTeam) return null
  const chosen = share.audience === 'chosen'
  return {
    headerLabel: chosen ? 'Shared' : 'Whole Team',
    shortLabel: chosen ? 'Shared' : 'Whole Team',
    tooltip: chosen ? (share.people?.length ? `Shared with ${share.people.join(', ')}` : 'Shared with the people you chose') : 'Shared with the whole Team',
    tone: 'team-visible',
    hidden: false,
  }
}

/** An own agent kept Private in a project whose Team is on: the header still shows its sharing button (owner,
 *  28 Nov: "show only me when its on team"); the left menu stays clean. */
export const onlyMeShare: AgentShareDisplay = {
  headerLabel: 'Private',
  shortLabel: 'Private',
  tooltip: 'Only you see it. Share it from here.',
  tone: 'only-me',
  hidden: true,
}

/** Team is one people icon; Private is a lock. */
export function AgentShareIcon({ info, className = 'h-3.5 w-3.5 shrink-0' }: { info: AgentShareDisplay; className?: string }) {
  if (info.tone === 'only-me') return <Lock aria-hidden="true" className={className} />
  return <Users aria-hidden="true" className={className} />
}

/** Only display the server's admitted own-row sharing state; this is not an access gate.
 * Only me stays clean; a shared agent (Chosen people or Whole Team) shows the one people icon in the left menu.
 * Sharing is pairing (#8197, owner 09:28), so this replaces the separate paired-chat icon.
 */
export function AgentInTeamMark({ on, share, className = 'inline-flex' }: { on?: boolean; share?: AgentTeamShare; connection?: string; className?: string }) {
  const info = describeAgentShare(share ?? (on ? { inTeam: true } : undefined))
  if (!info) return null
  return (
    <span role="img" title={info.tooltip} aria-label={info.tooltip} className={`${className} shrink-0 items-center text-muted-foreground`}>
      <Users aria-hidden="true" className="h-3 w-3 shrink-0" strokeWidth={1.75} />
    </span>
  )
}
