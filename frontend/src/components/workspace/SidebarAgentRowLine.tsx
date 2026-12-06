import { Cog, GripVertical } from 'lucide-react'
import type { ComponentProps } from 'react'
import { AgentInTeamMark, type AgentTeamShare } from '../chat/AgentInTeamMark'
import { AgentMark, AgentPlaceMark, AgentSetupMark, shortAgo } from '../chat/AgentIcon'
import { CodingCliIcon } from '../chat/CodingCliIcon'
import type { AgentMenuState } from '../chat/agentMenuState'
import type { SessionActiveWatches } from '../../utils/slackWaits'
import { SidebarWatchMarks } from './SidebarWatchMarks'
import { sidebarAgentRowClass } from './sidebarAgentLayout'
import { TID } from '../../testids'

/** A teammate's initial, like the Team panel's person mark. */
export function PersonInitial({ name }: { name: string }) {
  return <span aria-hidden="true" title={`${name}'s agent`} className="grid h-4 w-4 shrink-0 place-items-center rounded-full bg-primary text-[9px] font-bold text-primary-foreground">{name.trim().charAt(0).toUpperCase() || '?'}</span>
}

/** The theme hooks every agent row carries, on its outer box. */
export const agentRowThemeProps = (state: AgentMenuState, active: boolean) =>
  ({ 'data-theme-row': 'agent', 'data-theme-agent-state': state || 'quiet', 'data-theme-agent-selected': active ? 'true' : 'false' })

/** Up to this age the last-active time always shows; older only on hover (owner, 20 Nov). */
export const RECENT_AGO_MS = 3 * 60 * 60_000

/** One agent row for every project in the left menu, open or not, so a row looks and behaves the same
 * after switching projects. Each list passes what it knows; a mark it does not know is simply left out. */
export function AgentRowLine({ agentId, projectId, name, title, workerFor, person, inTeam, setup, place, status, pairJoin, watches, lastAt, provider, state, asking, active = false, grip = false, onClick }: {
  agentId?: string
  projectId?: string
  name: string
  title?: string
  /** A worker chat: the chat its questions go to. Always shown, since it says what the chat is (owner, 4 Dec). */
  workerFor?: string
  person?: string
  inTeam?: { on?: boolean; share?: AgentTeamShare }
  setup?: ComponentProps<typeof AgentSetupMark>['setup']
  place?: 'mac' | 'server'
  status?: string
  /** Teammate Chat together joinability (#4952, #6031) or owner's own live Pair session (#5968). */
  pairJoin?: 'live' | 'joined' | 'offline' | 'hosting'
  /** Active Slack/Gmail/Google/GitHub watches on this chat (#5723): shown at rest while live. */
  watches?: SessionActiveWatches
  /** When it was last active; left out while it shows a mark or status. */
  lastAt?: string
  /** Its coding program, shown on hover (owner, 20 Nov). */
  provider?: string
  state: AgentMenuState
  asking?: boolean
  active?: boolean
  grip?: boolean
  onClick: () => void
}) {
  const ago = shortAgo(lastAt)
  return <button type="button" role="listitem" data-testid={TID.SIDEBAR_AGENT} data-id={agentId} data-project-id={projectId} data-status={state || 'idle'} data-selected={active ? 'true' : undefined} title={title || undefined} aria-current={active ? 'page' : undefined} onClick={onClick}
    className={`group ${sidebarAgentRowClass} gap-2 focus:outline-none focus-visible:ring-2 focus-visible:ring-ring max-md:pr-11 ${active ? 'bg-foreground/[0.06] font-medium text-foreground' : 'text-foreground/90 hover:bg-muted hover:text-foreground'}`}>
    {grip && <GripVertical aria-hidden="true" className="h-3 w-3 shrink-0 cursor-grab text-muted-foreground" />}
    {person && <PersonInitial name={person} />}
    {workerFor && <span role="img" aria-label={`Worker for ${workerFor}`} title={`Worker for ${workerFor}: its questions go to ${workerFor}, not to you`} className={`inline-flex shrink-0 transition-colors ${active ? 'text-muted-foreground' : 'text-muted-foreground/55 group-hover:text-muted-foreground'}`}><Cog aria-hidden="true" className="h-2.5 w-2.5" strokeWidth={1.7} /></span>}
    <span className="block min-w-0 truncate">{name}</span>
    {/* Passive metadata (Team mark, schedule clock, coding CLI icon, idle age) reveals on hover/focus so names stay calm at rest (owner, 29 Nov). */}
    {inTeam && <AgentInTeamMark on={inTeam.on} share={inTeam.share} className="hidden group-hover:inline-flex group-focus-within:inline-flex" />}
    <AgentSetupMark setup={setup} className="hidden group-hover:inline-flex group-focus-within:inline-flex" />
    {/* Where it runs (owner, 15 Nov); terminal sessions keep their program mark. */}
    <AgentPlaceMark place={place} />
    {status && !pairJoin && <span className="shrink-0 text-[10px] text-muted-foreground">{status}</span>}
    <span className="flex-1" />
    {pairJoin && <span title={pairJoin === 'hosting' ? 'Pairing live with teammates' : pairJoin === 'joined' ? (active ? 'Pairing: you are in this chat' : 'Paired: you joined this chat — click to open') : pairJoin === 'live' ? (active ? 'Pairing: you are in this chat' : 'Pairing: click to join and message directly') : 'Pairing: owner offline'} className={`shrink-0 rounded-full px-1.5 py-0.5 text-[10px] font-medium leading-none ${pairJoin === 'hosting' ? 'border border-emerald-500/35 bg-emerald-500/10 text-emerald-700 dark:text-emerald-400' : pairJoin === 'joined' ? (active ? 'border border-primary/40 bg-primary/10 text-primary' : 'border border-border bg-muted/70 text-muted-foreground') : pairJoin === 'live' ? (active ? 'border border-primary/40 bg-primary/10 text-primary' : 'border border-emerald-500/35 bg-emerald-500/10 text-emerald-700 dark:text-emerald-400') : 'bg-muted text-muted-foreground'}`}>{pairJoin === 'hosting' ? 'Pairing' : pairJoin === 'joined' ? (active ? 'In chat' : 'Paired') : pairJoin === 'live' ? (active ? 'In chat' : 'Join') : 'Offline'}</span>}
    <CodingCliIcon provider={provider} className="hidden shrink-0 items-center group-hover:inline-flex group-focus-within:inline-flex" />
    {ago && <span className="hidden shrink-0 text-[11px] text-muted-foreground group-hover:inline group-focus-within:inline">{ago}</span>}
    <SidebarWatchMarks watches={watches} />
    <AgentMark state={state} asking={asking} dot />
  </button>
}
