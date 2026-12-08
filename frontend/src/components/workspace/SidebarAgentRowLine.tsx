import { Cog, GripVertical, Users } from 'lucide-react'
import { useEffect, useState, type ComponentProps } from 'react'
import { describeAgentShare, type AgentTeamShare } from '../chat/AgentInTeamMark'
import { AgentMark, AgentPlaceMark, type AgentSetupMark, enabledAgentAutomations, shortAgo } from '../chat/AgentIcon'
import { codingCliName } from '../chat/CodingCliIcon'
import type { AgentMenuState } from '../chat/agentMenuState'
import type { SessionActiveWatches } from '../../utils/slackWaits'
import { SidebarWatchMarks } from './SidebarWatchMarks'
import { sidebarAgentRowClass, sidebarContainsActiveRowClass, sidebarNestedAgentRowClass, sidebarSelectedRowClass } from './sidebarAgentLayout'
import { TID } from '../../testids'
import { minutesUntil } from '../chat/WorkerForwardLine'

/** Pair mark for a teammate's paired chat in the left menu (#6037): a people icon, in the Pairing green while the
 * pairing is live. No dot: in the left menu a dot only means status (green = new reply), owner 7 Dec. */
function PairedChatMark({ name, pairJoin, active }: { name: string; pairJoin?: 'live' | 'joined' | 'offline' | 'hosting'; active: boolean }) {
  const live = pairJoin === 'live' || pairJoin === 'joined'
  const tone = live ? 'text-success/60 group-hover:text-success/80' : active ? 'text-primary' : pairJoin === 'offline' ? 'text-muted-foreground/50' : 'text-muted-foreground/80 group-hover:text-foreground/80'
  const label = pairJoin === 'offline' ? `${name}’s paired chat (offline)` : pairJoin ? `Paired with ${name}` : `${name}’s chat`
  return <span role="img" aria-label={label} title={label} className={`inline-flex h-3.5 w-3.5 shrink-0 items-center justify-center transition-colors ${tone}`}>
    <Users aria-hidden="true" className="h-3 w-3" strokeWidth={1.75} />
  </span>
}

/** A worker's question counts down to its parent (#6139): the row says when it goes, so the person sees it from the menu. */
function ForwardCountdown({ at, parent }: { at: string; parent?: string }) {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 30000)
    return () => window.clearInterval(timer)
  }, [])
  const left = minutesUntil(at, now)
  const to = parent || 'parent'
  const label = left > 0 ? `Goes to ${to} in ${left} min if you don't answer` : `Sending to ${to}`
  return <span data-testid="sidebar-forward-countdown" title={label} aria-label={label} className="shrink-0 rounded-full border border-warning/40 bg-warning/10 px-1.5 py-0.5 text-[10px] font-medium leading-none text-foreground/80">
    {left > 0 ? `→ ${left}m` : '→ now'}
  </span>
}

/** The theme hooks every agent row carries, on its outer box. */
export const agentRowThemeProps = (state: AgentMenuState, active: boolean) =>
  ({ 'data-theme-row': 'agent', 'data-theme-agent-state': state || 'quiet', 'data-theme-agent-selected': active ? 'true' : 'false' })

/** One agent row for every project in the left menu, open or not, so a row looks and behaves the same
 * after switching projects. Each list passes what it knows; a mark it does not know is simply left out. */
export function AgentRowLine({ agentId, projectId, name, title, workerFor, forwardAt, nextPick = false, person, inTeam, setup, place, status, pairJoin, watches, lastAt, provider, state, asking, active = false, containsActive = false, embedded = false, nested = false, grip = false, onClick }: {
  agentId?: string
  projectId?: string
  name: string
  title?: string
  /** A worker chat: the chat its questions go to. Always shown, since it says what the chat is (owner, 4 Dec). */
  workerFor?: string
  /** When this worker's question waiting on the person goes to its parent (server: runtime_state.forward_at). */
  forwardAt?: string
  /** The last reply ends with a next card nobody picked yet. */
  nextPick?: boolean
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
  /** Folded parent row whose hidden nested descendant is the currently active chat (#6184). */
  containsActive?: boolean
  /** True when the outer AgentRow owns the full-width card/hover surface (e.g. wrapping trailing fork controls). */
  embedded?: boolean
  /** Nested sub-chat under a parent row (#6103): slightly smaller and softer at rest. */
  nested?: boolean
  grip?: boolean
  onClick: () => void
}) {
  const ago = shortAgo(lastAt)
  // A calm row (owner, 7 Dec, mockup "agent-row-icons-mockup"): the Team mark, schedule clock, coding program and
  // last-active time live in this one tooltip instead of icons on the row.
  const share = inTeam ? describeAgentShare(inTeam.share ?? (inTeam.on ? { inTeam: true } : undefined)) : null
  const pairLine = person ? (pairJoin === 'offline' ? `${person}’s paired chat (offline)` : pairJoin ? `Paired with ${person}` : `${person}’s chat`) : pairJoin === 'hosting' ? 'Pairing live with teammates' : ''
  const automations = enabledAgentAutomations(setup)
  const program = codingCliName(provider)
  const rowTitle = [
    title ? `${name} · ${title}` : name,
    [share?.tooltip, pairLine].filter(Boolean).join(' · '),
    automations.length ? `${automations.length} ${automations.length === 1 ? 'schedule' : 'schedules'} · ${automations.map(item => `${item.name} ${item.line}`).join(', ')}` : '',
    [program, ago ? (ago === 'now' ? 'active now' : `last active ${ago} ago`) : ''].filter(Boolean).join(' · '),
  ].filter(Boolean).join('\n')
  const rowTone = embedded
    ? active || containsActive
      ? 'font-medium text-foreground'
      : nested
        ? 'text-muted-foreground group-hover:text-foreground'
        : 'text-foreground/90 group-hover:text-foreground'
    : active
      ? sidebarSelectedRowClass
      : containsActive
        ? `${sidebarContainsActiveRowClass} hover:bg-card`
        : nested
          ? 'text-muted-foreground hover:bg-muted hover:text-foreground'
          : 'text-foreground/90 hover:bg-muted hover:text-foreground'
  return <button type="button" role="listitem" data-testid={TID.SIDEBAR_AGENT} data-id={agentId} data-project-id={projectId} data-status={state || 'idle'} data-selected={active ? 'true' : undefined} data-contains-active={!active && containsActive ? 'true' : undefined} data-nested={nested ? 'true' : undefined} title={rowTitle} aria-current={active ? 'page' : undefined} onClick={onClick}
    className={`group ${nested ? sidebarNestedAgentRowClass : sidebarAgentRowClass} gap-2 focus:outline-none focus-visible:ring-2 focus-visible:ring-ring max-md:pr-11 ${rowTone}`}>
    {grip && <GripVertical aria-hidden="true" className="h-3 w-3 shrink-0 cursor-grab text-muted-foreground" />}
    {/* Every row keeps one clean left text spine (#6103): status, pair and worker marks live in the right-hand column. */}
    <span className="block min-w-0 truncate">{name}</span>
    {/* Where it runs (owner, 15 Nov); terminal sessions keep their program mark. */}
    <AgentPlaceMark place={place} />
    {status && !pairJoin && <span className="shrink-0 text-[10px] text-muted-foreground">{status}</span>}
    <span className="flex-1" />
    {/* Worker and pairing marks stay visible on the right so chat names align cleanly (#6088, #6103). */}
    {workerFor && <span role="img" aria-label={`Worker for ${workerFor}`} title={`Worker for ${workerFor}: its questions go to ${workerFor}, not to you`} className={`inline-flex shrink-0 transition-colors ${active ? 'text-muted-foreground/80' : 'text-muted-foreground/45 group-hover:text-muted-foreground/80'}`}><Cog aria-hidden="true" className="h-2.5 w-2.5" strokeWidth={1.7} /></span>}
    {person && <PairedChatMark name={person} pairJoin={pairJoin} active={active} />}
    {pairJoin === 'hosting' && <span role="img" aria-label="Pairing live with teammates" title="Pairing live with teammates" className="inline-flex h-3.5 w-3.5 shrink-0 items-center justify-center text-success/60 transition-colors group-hover:text-success/80"><Users aria-hidden="true" className="h-3 w-3" strokeWidth={1.75} /></span>}
    {pairJoin === 'live' && !active && <span title="Pairing: click to join and message directly" className="shrink-0 rounded-full border border-border/80 bg-muted/50 px-1.5 py-0.5 text-[10px] font-medium leading-none text-foreground/80 group-hover:bg-muted">Join</span>}
    {pairJoin === 'offline' && <span title="Pairing: owner offline" className="shrink-0 text-[10px] text-muted-foreground/70">Offline</span>}
    {forwardAt && state !== 'running' && <ForwardCountdown at={forwardAt} parent={workerFor} />}
    {nextPick && !forwardAt && !active && state !== 'running' && <span data-testid="sidebar-next-pick" title="Waiting for you to pick a next step" aria-label="Waiting for you to pick a next step" className="shrink-0 rounded-full border border-primary/30 bg-primary/10 px-1.5 py-0.5 text-[10px] font-medium leading-none text-foreground/80">Pick</span>}
    <SidebarWatchMarks watches={watches} />
    <AgentMark state={state} asking={asking} dot />
  </button>
}
