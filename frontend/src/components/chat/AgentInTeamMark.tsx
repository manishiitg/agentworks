import { Lock, MessageSquareLock, Users, UsersRound } from 'lucide-react'

/** Server-backed Team sharing state for one of the viewer's own agents (display only, never an access gate). */
export interface AgentTeamShare {
  inTeam: boolean
  chatShare?: string
}

export interface AgentShareDisplay {
  headerLabel: string
  shortLabel: string
  tooltip: string
  tone: 'team-visible' | 'team-hidden' | 'only-me'
  hidden: boolean
  summaries?: boolean
}

export function agentTeamShareFromRow(row?: {
  mine?: boolean
  in_team?: boolean
  chat_share?: string
}): AgentTeamShare | undefined {
  if (row?.mine !== true || !row.in_team) return undefined
  return {
    inTeam: true,
    // Server omits chat_share (crewChatShareLive = "") when an in-team agent shares its whole chat.
    chatShare: row.chat_share || 'live',
  }
}

/** Private is the default (owner, 26 Nov), so only shared agents show a mark or header pill. */
export function describeAgentShare(share?: AgentTeamShare): AgentShareDisplay | null {
  if (!share?.inTeam) return null
  const summaries = share.chatShare === 'summaries' || share.chatShare === 'summaries_only'
  const hidden = share.chatShare === 'agent' || summaries
  const pairWrite = share.chatShare === 'write'
  const knownChat = Boolean(share.chatShare)
  if (!knownChat) {
    return {
      headerLabel: 'Team',
      shortLabel: 'Team',
      tooltip: 'In team',
      tone: 'team-visible',
      hidden: false,
    }
  }
  if (pairWrite) {
    return {
      headerLabel: 'Team · Chat together',
      shortLabel: 'Chat together',
      tooltip: 'Chat together: everyone on the Team can read and send messages directly in this chat while it is online',
      tone: 'team-visible',
      hidden: false,
    }
  }
  if (summaries) {
    return {
      headerLabel: 'Team · Summaries only',
      shortLabel: 'Summaries only',
      tooltip: 'Summaries only: everyone on the Team can ask it and see summaries, not the full chat',
      tone: 'team-hidden',
      hidden: true,
      summaries: true,
    }
  }
  if (hidden) {
    return {
      headerLabel: 'Team · Private chat',
      shortLabel: 'Private chat',
      tooltip: 'Private chat: everyone on the Team can ask it and hand it work, not read its chat',
      tone: 'team-hidden',
      hidden: true,
    }
  }
  return {
    headerLabel: 'Team',
    shortLabel: 'Team',
    tooltip: 'Team: everyone on the Team can ask it, hand it work and read its chat',
    tone: 'team-visible',
      hidden: false,
  }
}

/** An own agent kept to Only me in a project whose Team is on: the header still shows its sharing button (owner,
 *  28 Nov: "show only me when its on team"); the left menu stays clean. */
export const onlyMeShare: AgentShareDisplay = {
  headerLabel: 'Private',
  shortLabel: 'Private',
  tooltip: 'Private: only you',
  tone: 'only-me',
  hidden: true,
}

/** Shared with the Team, whole chat or summaries only, is one people icon and the words say which (owner, 10 Dec);
 * A lock only on a chat nobody else sees any of (private chat). */
export function AgentShareIcon({ info, className = 'h-3.5 w-3.5 shrink-0' }: { info: AgentShareDisplay; className?: string }) {
  if (info.tone === 'only-me') return <Lock aria-hidden="true" className={className} />
  const locked = info.hidden && !info.summaries
  return locked
    ? <MessageSquareLock aria-hidden="true" className={className} />
    : <Users aria-hidden="true" className={className} />
}

/** Only display the server's admitted own-row sharing state; this is not an access gate.
 * Private (Only me) agents stay clean; shared agents (Whole chat, Summaries only, Private chat,
 * and Chat together) render a crisp icon revealed on hover in the Calm left menu (#4889, #6638). */
export function AgentInTeamMark({ on, share, className = 'inline-flex' }: { on?: boolean; share?: AgentTeamShare; className?: string }) {
  const info = describeAgentShare(share ?? (on ? { inTeam: true } : undefined))
  if (!info) return null
  const locked = info.hidden && !info.summaries
  const icon = locked ? <MessageSquareLock aria-hidden="true" className="h-3 w-3 shrink-0" /> : <UsersRound aria-hidden="true" className="h-3 w-3 shrink-0" />
  return (
    <span role="img" title={info.tooltip} aria-label={info.tooltip} className={`${className} shrink-0 items-center text-muted-foreground`}>
      {icon}
    </span>
  )
}
