import { ArrowLeftRight, Users } from 'lucide-react'

/** Display only. Pairing and sharing are independent; neither is inferred from list membership. */
export interface AgentTeamShare {
  paired: boolean
  shared: boolean
  tooltip: string
}

export function agentTeamShareFromRow(row?: {
  mine?: boolean
  audience?: string
  people?: { name?: string }[]
  shared?: boolean
}): AgentTeamShare | undefined {
  if (!row?.mine) return undefined
  const paired = row.audience === 'chosen' || row.audience === 'whole_team'
  const shared = Boolean(row.shared)
  if (!paired && !shared) return undefined
  const people = row.people?.map(person => person.name).filter(Boolean).join(', ')
  const pairLine = !paired ? '' : row.audience === 'whole_team' ? 'Paired with the whole Team'
    : people ? `Paired with ${people}` : 'Paired with the people you chose'
  return { paired, shared, tooltip: [pairLine, shared ? 'The Team can ask it' : ''].filter(Boolean).join(' · ') }
}

export function AgentInTeamMark({ share, className = 'inline-flex' }: { share?: AgentTeamShare; className?: string }) {
  if (!share) return null
  return (
    <span role="img" title={share.tooltip} aria-label={share.tooltip} className={`${className} shrink-0 items-center gap-0.5 text-muted-foreground`}>
      {share.paired && <ArrowLeftRight aria-hidden="true" className="h-3 w-3 shrink-0" strokeWidth={1.75} />}
      {!share.paired && share.shared && <Users aria-hidden="true" className="h-3 w-3 shrink-0" strokeWidth={1.75} />}
    </span>
  )
}
