import { ArrowLeftRight, Lock, Users } from 'lucide-react'

/** Server-backed Team state for one of the viewer's own agents (display only, never an access gate). */
export interface AgentTeamShare {
  /** Paired or shared: anything other than Private. */
  inTeam: boolean
  /** Who works in this chat (#8197, Pair): chosen or whole_team; only_me has no pair mark. */
  audience?: string
  /** Chosen people's names, from the server's row (the same field as the header chip). */
  people?: string[]
  /** Let the Team ask it (Share): the whole Team and their agents can ask this agent. */
  shared?: boolean
}

export interface AgentShareDisplay {
  headerLabel: string
  shortLabel: string
  tooltip: string
  tone: 'team-visible' | 'only-me'
  hidden: boolean
  paired: boolean
  shared: boolean
}

export function agentTeamShareFromRow(row?: {
  mine?: boolean
  in_team?: boolean
  audience?: string
  people?: { name?: string }[]
  shared?: boolean
}): AgentTeamShare | undefined {
  const audience = row?.audience || 'only_me'
  const shared = Boolean(row?.shared)
  if (row?.mine !== true || (audience === 'only_me' && !shared)) return undefined
  return { inTeam: true, audience, shared, people: (row.people || []).map(person => person.name || '').filter(Boolean) }
}

/** Two separate choices (owner, 15 Dec 10:03): Pair (who works in this chat) and Share (the Team can ask it). Private
 *  agents show no mark; a paired agent says who it works with, a shared one that the Team can ask it. */
export function describeAgentShare(share?: AgentTeamShare): AgentShareDisplay | null {
  if (!share?.inTeam) return null
  const paired = share.audience === 'chosen' || share.audience === 'whole_team'
  const shared = Boolean(share.shared)
  if (!paired && !shared) return null
  const pairLine = !paired ? '' : share.audience === 'whole_team' ? 'Paired with the whole Team'
    : share.people?.length ? `Paired with ${share.people.join(', ')}` : 'Paired with the people you chose'
  const label = paired ? 'Paired' : 'Team can ask'
  return {
    headerLabel: label,
    shortLabel: label,
    tooltip: [pairLine, shared ? 'The Team can ask it' : ''].filter(Boolean).join(' · '),
    tone: 'team-visible',
    hidden: false,
    paired,
    shared,
  }
}

/** An own Private agent in a project whose Team is on: the header still shows its button; the left menu stays clean. */
export const onlyMeShare: AgentShareDisplay = {
  headerLabel: 'Private',
  shortLabel: 'Private',
  tooltip: 'Only you see it. Pair or share it from here.',
  tone: 'only-me',
  hidden: true,
  paired: false,
  shared: false,
}

/** Private is a lock; a paired agent shows the pair icon, a shared one the team icon. */
export function AgentShareIcon({ info, className = 'h-3.5 w-3.5 shrink-0' }: { info: AgentShareDisplay; className?: string }) {
  if (info.tone === 'only-me') return <Lock aria-hidden="true" className={className} />
  if (info.paired) return <ArrowLeftRight aria-hidden="true" className={className} />
  return <Users aria-hidden="true" className={className} />
}

/** Only display the server's own-row state; this is not an access gate. Private stays clean; the left menu shows the
 * pair icon and/or the share (team) icon (owner, 15 Dec 10:03). */
export function AgentInTeamMark({ on, share, className = 'inline-flex' }: { on?: boolean; share?: AgentTeamShare; connection?: string; className?: string }) {
  const info = describeAgentShare(share ?? (on ? { inTeam: true, shared: true } : undefined))
  if (!info) return null
  return (
    <span role="img" title={info.tooltip} aria-label={info.tooltip} className={`${className} shrink-0 items-center gap-0.5 text-muted-foreground`}>
      {info.paired && <ArrowLeftRight aria-hidden="true" className="h-3 w-3 shrink-0" strokeWidth={1.75} />}
      {info.shared && <Users aria-hidden="true" className="h-3 w-3 shrink-0 text-success/80" strokeWidth={1.75} />}
    </span>
  )
}
