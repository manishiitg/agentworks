import { Lock, MessageSquareLock, UserCheck, UserLock, UserRoundCheck, Users, UsersRound } from 'lucide-react'

/** Server-backed Team sharing state for one of the viewer's own agents (display only, never an access gate). */
export interface AgentTeamShare {
  inTeam: boolean
  audience?: 'whole_team' | 'chosen'
  chosenPeople?: string[]
  chatShare?: string
}

export interface AgentShareDisplay {
  headerLabel: string
  shortLabel: string
  tooltip: string
  tone: 'team-visible' | 'team-hidden' | 'chosen' | 'only-me'
  chosen: boolean
  hidden: boolean
}

export function agentTeamShareFromRow(row?: {
  mine?: boolean
  in_team?: boolean
  audience?: 'whole_team' | 'chosen'
  chosen_people?: { name: string }[]
  chat_share?: string
}): AgentTeamShare | undefined {
  if (row?.mine !== true || !row.in_team) return undefined
  return {
    inTeam: true,
    audience: row.audience,
    chosenPeople: row.chosen_people?.map(person => person.name).filter(Boolean),
    chatShare: row.chat_share,
  }
}

/** Private is the default (owner, 26 Nov), so only shared agents show a mark or header pill. */
export function describeAgentShare(share?: AgentTeamShare): AgentShareDisplay | null {
  if (!share?.inTeam) return null
  const hidden = share.chatShare === 'agent'
  const pairWrite = share.chatShare === 'write'
  const knownChat = Boolean(share.chatShare)
  if (share.audience === 'chosen') {
    const names = (share.chosenPeople || []).filter(Boolean)
    const count = names.length
    const who = count ? names.join(', ') : 'nobody selected'
    const shortWho = count === 1 ? names[0] : count > 1 ? `${count} people` : 'Chosen people'
    const compactWho = count === 1 ? names[0] : count > 1 ? `${count} ppl` : 'Chosen'
    const vis = pairWrite ? 'Chat together' : knownChat ? (hidden ? 'Agent only' : 'Full chat') : ''
    return {
      headerLabel: vis ? `${shortWho} · ${vis}` : shortWho,
      shortLabel: pairWrite ? `${compactWho} · together` : hidden ? `${compactWho} · agent only` : compactWho,
      tooltip: vis ? `Shared with ${who} · ${vis}` : `Shared with ${who}`,
      tone: 'chosen',
      chosen: true,
      hidden,
    }
  }
  if (!knownChat) {
    return {
      headerLabel: 'Team',
      shortLabel: 'Team',
      tooltip: 'In team',
      tone: 'team-visible',
      chosen: false,
      hidden: false,
    }
  }
  if (pairWrite) {
    return {
      headerLabel: 'Team · Chat together',
      shortLabel: 'Chat together',
      tooltip: 'Chat together: everyone on the Team can read and send messages directly in this chat while it is online',
      tone: 'team-visible',
      chosen: false,
      hidden: false,
    }
  }
  if (hidden) {
    return {
      headerLabel: 'Team · Agent only',
      shortLabel: 'Agent only',
      tooltip: 'Agent only: everyone on the Team can ask it and hand it work, not read its chat',
      tone: 'team-hidden',
      chosen: false,
      hidden: true,
    }
  }
  return {
    headerLabel: 'Team · Full chat',
    shortLabel: 'Team',
    tooltip: 'Full chat: everyone on the Team can read its chat and use Quick answer',
    tone: 'team-visible',
    chosen: false,
    hidden: false,
  }
}

/** An own agent kept to Only me in a project whose Team is on: the header still shows its sharing button (owner,
 *  28 Nov: "show only me when its on team"); the left menu stays clean. */
export const onlyMeShare: AgentShareDisplay = {
  headerLabel: 'Only me',
  shortLabel: 'Only me',
  tooltip: 'Only me: not shared with the Team',
  tone: 'only-me',
  chosen: false,
  hidden: true,
}

/** Single crisp icon per sharing state: Users (team visible), MessageSquareLock (team hidden),
 * UserCheck (chosen visible), UserLock (chosen hidden). */
export function AgentShareIcon({ info, className = 'h-3.5 w-3.5 shrink-0' }: { info: AgentShareDisplay; className?: string }) {
  if (info.tone === 'only-me') return <Lock aria-hidden="true" className={className} />
  if (info.chosen) {
    return info.hidden
      ? <UserLock aria-hidden="true" className={className} />
      : <UserCheck aria-hidden="true" className={className} />
  }
  return info.hidden
    ? <MessageSquareLock aria-hidden="true" className={className} />
    : <Users aria-hidden="true" className={className} />
}

/** Only display the server's admitted own-row sharing state; this is not an access gate.
 * Private (Only me) agents stay clean; shared agents (Full chat, Chat together, and Agent only)
 * render a crisp icon (revealed on hover in the Calm left menu, owner 29 Nov; #4889). */
export function AgentInTeamMark({ on, share, className = 'inline-flex' }: { on?: boolean; share?: AgentTeamShare; className?: string }) {
  const info = describeAgentShare(share ?? (on ? { inTeam: true } : undefined))
  if (!info) return null
  const icon = info.chosen
    ? (info.hidden ? <UserLock aria-hidden="true" className="h-3 w-3 shrink-0" /> : <UserRoundCheck aria-hidden="true" className="h-3 w-3 shrink-0" />)
    : (info.hidden ? <MessageSquareLock aria-hidden="true" className="h-3 w-3 shrink-0" /> : <UsersRound aria-hidden="true" className="h-3 w-3 shrink-0" />)
  return (
    <span role="img" title={info.tooltip} aria-label={info.tooltip} className={`${className} shrink-0 items-center text-muted-foreground`}>
      {icon}
    </span>
  )
}
