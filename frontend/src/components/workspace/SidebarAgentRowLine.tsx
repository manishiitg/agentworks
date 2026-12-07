import { Cog, GripVertical, Users } from 'lucide-react'
import type { ComponentProps } from 'react'
import { AgentInTeamMark, type AgentTeamShare } from '../chat/AgentInTeamMark'
import { AgentMark, AgentPlaceMark, AgentSetupMark, shortAgo } from '../chat/AgentIcon'
import { CodingCliIcon } from '../chat/CodingCliIcon'
import type { AgentMenuState } from '../chat/agentMenuState'
import type { SessionActiveWatches } from '../../utils/slackWaits'
import { SidebarWatchMarks } from './SidebarWatchMarks'
import { sidebarAgentRowClass, sidebarNestedAgentRowClass } from './sidebarAgentLayout'
import { TID } from '../../testids'

/** Calm pair mark for a teammate's paired chat in the left menu (#6037, calmer #6088): a neutral people icon, with a
 * small static green dot while the pairing is live. */
function PairedChatMark({ name, pairJoin, active }: { name: string; pairJoin?: 'live' | 'joined' | 'offline' | 'hosting'; active: boolean }) {
  const tone = active ? 'text-primary' : pairJoin === 'offline' ? 'text-muted-foreground/50' : 'text-muted-foreground/80 group-hover:text-foreground/80'
  const label = pairJoin === 'offline' ? `${name}’s paired chat (offline)` : pairJoin ? `Paired with ${name}` : `${name}’s chat`
  return <span role="img" aria-label={label} title={label} className={`relative inline-flex h-3.5 w-3.5 shrink-0 items-center justify-center transition-colors ${tone}`}>
    <Users aria-hidden="true" className="h-3 w-3" strokeWidth={1.75} />
    {(pairJoin === 'live' || pairJoin === 'joined') && <LiveDot />}
  </span>
}

/** The one green signal for a live pairing: a small static dot in the icon's corner (#6088). */
function LiveDot() {
  return <span aria-hidden="true" className="absolute -bottom-0.5 -right-0.5 h-1.5 w-1.5 rounded-full bg-success ring-1 ring-background" />
}

/** The theme hooks every agent row carries, on its outer box. */
export const agentRowThemeProps = (state: AgentMenuState, active: boolean) =>
  ({ 'data-theme-row': 'agent', 'data-theme-agent-state': state || 'quiet', 'data-theme-agent-selected': active ? 'true' : 'false' })

/** Up to this age the last-active time always shows; older only on hover (owner, 20 Nov). */
export const RECENT_AGO_MS = 3 * 60 * 60_000

/** One agent row for every project in the left menu, open or not, so a row looks and behaves the same
 * after switching projects. Each list passes what it knows; a mark it does not know is simply left out. */
export function AgentRowLine({ agentId, projectId, name, title, workerFor, person, inTeam, setup, place, status, pairJoin, watches, lastAt, provider, state, asking, active = false, nested = false, grip = false, onClick }: {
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
  /** Nested sub-chat under a parent row (#6103): slightly smaller and softer at rest. */
  nested?: boolean
  grip?: boolean
  onClick: () => void
}) {
  const ago = shortAgo(lastAt)
  const rowTitle = title || (person ? (pairJoin ? `${name} · Paired with ${person}` : `${name} · ${person}`) : undefined)
  return <button type="button" role="listitem" data-testid={TID.SIDEBAR_AGENT} data-id={agentId} data-project-id={projectId} data-status={state || 'idle'} data-selected={active ? 'true' : undefined} data-nested={nested ? 'true' : undefined} title={rowTitle} aria-current={active ? 'page' : undefined} onClick={onClick}
    className={`group ${nested ? sidebarNestedAgentRowClass : sidebarAgentRowClass} gap-2 focus:outline-none focus-visible:ring-2 focus-visible:ring-ring max-md:pr-11 ${active ? 'bg-foreground/[0.06] font-medium text-foreground' : nested ? 'text-muted-foreground hover:bg-muted hover:text-foreground' : 'text-foreground/90 hover:bg-muted hover:text-foreground'}`}>
    {grip && <GripVertical aria-hidden="true" className="h-3 w-3 shrink-0 cursor-grab text-muted-foreground" />}
    {/* Every row keeps one clean left text spine (#6103): status, pair and worker marks live in the right-hand column. */}
    <span className="block min-w-0 truncate">{name}</span>
    {/* Passive metadata (Team mark, schedule clock, coding CLI icon, idle age) reveals on hover/focus so names stay calm at rest (owner, 29 Nov). */}
    {inTeam && <AgentInTeamMark on={inTeam.on} share={inTeam.share} className="hidden group-hover:inline-flex group-focus-within:inline-flex" />}
    <AgentSetupMark setup={setup} className="hidden group-hover:inline-flex group-focus-within:inline-flex" />
    {/* Where it runs (owner, 15 Nov); terminal sessions keep their program mark. */}
    <AgentPlaceMark place={place} />
    {status && !pairJoin && <span className="shrink-0 text-[10px] text-muted-foreground">{status}</span>}
    <span className="flex-1" />
    {/* Worker and pairing marks stay visible on the right so chat names align cleanly (#6088, #6103). */}
    {workerFor && <span role="img" aria-label={`Worker for ${workerFor}`} title={`Worker for ${workerFor}: its questions go to ${workerFor}, not to you`} className={`inline-flex shrink-0 transition-colors ${active ? 'text-muted-foreground/80' : 'text-muted-foreground/45 group-hover:text-muted-foreground/80'}`}><Cog aria-hidden="true" className="h-2.5 w-2.5" strokeWidth={1.7} /></span>}
    {person && <PairedChatMark name={person} pairJoin={pairJoin} active={active} />}
    {pairJoin === 'hosting' && <span role="img" aria-label="Pairing live with teammates" title="Pairing live with teammates" className="relative inline-flex h-3.5 w-3.5 shrink-0 items-center justify-center text-muted-foreground/80 transition-colors group-hover:text-foreground"><Users aria-hidden="true" className="h-3 w-3" strokeWidth={1.75} /><LiveDot /></span>}
    {pairJoin === 'live' && !active && <span title="Pairing: click to join and message directly" className="shrink-0 rounded-full border border-border/80 bg-muted/50 px-1.5 py-0.5 text-[10px] font-medium leading-none text-foreground/80 group-hover:bg-muted">Join</span>}
    {pairJoin === 'offline' && <span title="Pairing: owner offline" className="shrink-0 text-[10px] text-muted-foreground/70">Offline</span>}
    <CodingCliIcon provider={provider} className="hidden shrink-0 items-center group-hover:inline-flex group-focus-within:inline-flex" />
    {ago && <span className="hidden shrink-0 text-[11px] text-muted-foreground group-hover:inline group-focus-within:inline">{ago}</span>}
    <SidebarWatchMarks watches={watches} />
    <AgentMark state={state} asking={asking} dot />
  </button>
}
