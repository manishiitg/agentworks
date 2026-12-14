import { Lock, Users, UsersRound } from 'lucide-react'
import { useChatShareWord, type ChatShareWord } from './chatShareWord'

/** Server-backed Team sharing state for one of the viewer's own agents (display only, never an access gate). */
export interface AgentTeamShare {
  inTeam: boolean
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
}): AgentTeamShare | undefined {
  if (row?.mine !== true || !row.in_team) return undefined
  return { inTeam: true }
}

/** Sharing is one switch, Team or Private (owner, 12 Dec, #7509): Team is listed and readable by teammates, so only
 *  shared agents show a mark or header pill. Where company Teams are on the word is Shared (#8127, useChatShareWord). */
export function describeAgentShare(share?: AgentTeamShare, word: ChatShareWord = 'Team'): AgentShareDisplay | null {
  if (!share?.inTeam) return null
  return {
    headerLabel: word,
    shortLabel: word,
    tooltip: word === 'Shared' ? 'Shared: everyone in this project can read its chat and ask it' : 'Team: everyone on the Team can read its chat and ask it',
    tone: 'team-visible',
    hidden: false,
  }
}

/** An own agent kept Private in a project whose Team is on: the header still shows its sharing button (owner,
 *  28 Nov: "show only me when its on team"); the left menu stays clean. */
export const onlyMeShare: AgentShareDisplay = {
  headerLabel: 'Private',
  shortLabel: 'Private',
  tooltip: 'Private: only you',
  tone: 'only-me',
  hidden: true,
}

/** Team is one people icon; Private is a lock. */
export function AgentShareIcon({ info, className = 'h-3.5 w-3.5 shrink-0' }: { info: AgentShareDisplay; className?: string }) {
  if (info.tone === 'only-me') return <Lock aria-hidden="true" className={className} />
  return <Users aria-hidden="true" className={className} />
}

/** Only display the server's admitted own-row sharing state; this is not an access gate.
 * Private agents stay clean; Team agents render a crisp icon revealed on hover in the Calm left menu (#4889, #6638).
 * connection: the server hosting the row's project, whose company Teams setting picks the word (#8127). */
export function AgentInTeamMark({ on, share, connection, className = 'inline-flex' }: { on?: boolean; share?: AgentTeamShare; connection?: string; className?: string }) {
  const word = useChatShareWord(connection)
  const info = describeAgentShare(share ?? (on ? { inTeam: true } : undefined), word)
  if (!info) return null
  return (
    <span role="img" title={info.tooltip} aria-label={info.tooltip} className={`${className} shrink-0 items-center text-muted-foreground`}>
      <UsersRound aria-hidden="true" className="h-3 w-3 shrink-0" />
    </span>
  )
}
