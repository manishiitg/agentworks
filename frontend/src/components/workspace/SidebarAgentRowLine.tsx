import { ArrowLeftRight, Eye, GripVertical, LayoutGrid } from 'lucide-react'
import { appOfAgentAnywhere, useSidebarAppGroups } from './sidebarAppGroups'
import { useEffect, useState, type ComponentProps } from 'react'
import { AgentInTeamMark, describeAgentShare, type AgentTeamShare } from '../chat/AgentInTeamMark'
import { AgentMark, AgentPlaceMark, AgentSetupMark, enabledAgentAutomations, shortAgo } from '../chat/AgentIcon'
import { CodingCliIcon, codingCliName } from '../chat/CodingCliIcon'
import type { AgentMenuState } from '../chat/agentMenuState'
import type { SessionActiveWatches } from '../../utils/slackWaits'
import { SidebarWatchMarks } from './SidebarWatchMarks'
import { sidebarAgentRowClass, sidebarContainsActiveRowClass, sidebarNestedAgentRowClass, sidebarSelectedRowClass } from './sidebarAgentLayout'
import { TID } from '../../testids'
import { minutesUntil } from '../chat/WorkerForwardLine'

/** Shared/paired mark for a teammate's chat in the left menu (#6037, #7540): the pair icon in plain grey (owner, 15 Dec: no green),
 * or a calm eye icon for view-only shared chats. No dot: in the left menu a dot only means status (green = new reply), owner 7 Dec. */
function PairedChatMark({ name, pairJoin, active }: { name: string; pairJoin?: 'live' | 'joined' | 'offline' | 'view'; active: boolean }) {
  if (pairJoin === 'view') {
    const label = `${name}’s shared chat (view only)`
    const tone = active ? 'text-primary' : 'text-muted-foreground/80 group-hover:text-foreground/80'
    return <span role="img" aria-label={label} title={label} className={`inline-flex h-3.5 w-3.5 shrink-0 items-center justify-center transition-colors ${tone}`}>
      <Eye aria-hidden="true" className="h-3 w-3" strokeWidth={1.75} />
    </span>
  }
  const tone = active ? 'text-primary' : pairJoin === 'offline' ? 'text-muted-foreground/50' : 'text-muted-foreground/80 group-hover:text-foreground/80'
  const label = pairJoin === 'offline' ? `${name}’s paired chat (offline)` : pairJoin ? `Paired with ${name}` : `${name}’s chat`
  return <span role="img" aria-label={label} title={label} className={`inline-flex h-3.5 w-3.5 shrink-0 items-center justify-center transition-colors ${tone}`}>
    <ArrowLeftRight aria-hidden="true" className="h-3 w-3" strokeWidth={1.75} />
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
export function AgentRowLine({ agentId, projectId, connection, name, continuedFromMac, continuedOnline, title, workerFor, forwardAt, pendingDraftCount = 0, pendingDraftLabel, nextPick = false, person, inTeam, setup, place, placeLabel, space, source, status, pairJoin, watches, lastAt, provider, state, asking, active = false, containsActive = false, embedded = false, nested = false, grip = false, onClick, onPrefetch }: {
  agentId?: string
  projectId?: string
  /** The server hosting this row's project (an online project on a Mac): its company Teams setting picks the share word (#8127). */
  connection?: string
  name: string
  continuedFromMac?: string
  /** This Mac chat's online sibling (#8053): it runs on its own and either can message the other. */
  continuedOnline?: string
  title?: string
  /** A worker chat: the chat its questions go to. Shown in the row tooltip and countdown, not as a row gear icon (owner, 8 Dec). */
  workerFor?: string
  /** When this worker's question waiting on the person goes to its parent (server: runtime_state.forward_at). */
  forwardAt?: string
  /** Held outbound reply drafts waiting for the person to approve (#7102). */
  pendingDraftCount?: number
  pendingDraftLabel?: string
  /** The last reply ends with a next card nobody picked yet. */
  nextPick?: boolean
  person?: string
  inTeam?: { on?: boolean; share?: AgentTeamShare }
  setup?: ComponentProps<typeof AgentSetupMark>['setup']
  place?: 'mac' | 'server' | 'ssh' | 'laptop'
  /** An online row's space from the server (#7878): team or mine. */
  space?: string
  placeLabel?: string
  status?: string
  /** Teammate Chat together joinability (#4952, #6031), view-only shared chat (#7540), or owner's own live Pair session (#5968). */
  pairJoin?: 'live' | 'joined' | 'offline' | 'view'
  /** Active Slack/Gmail/Google/GitHub watches on this chat (#5723): shown at rest while live. */
  watches?: SessionActiveWatches
  /** When it was last active; left out while it shows a mark or status. */
  lastAt?: string
  /** Its coding program, shown on hover (owner, 20 Nov). */
  provider?: string
  /** External session source from the server (e.g. "claude_code" for From Claude Code sessions, #8241). */
  source?: string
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
  onPrefetch?: () => void
}) {
  const ago = shortAgo(lastAt)
  // The agent of an app keeps its row here, with a small mark naming the app (#8041, owner-approved mockup).
  const app = useSidebarAppGroups(store => appOfAgentAnywhere(store.apps, projectId, agentId))
  // A calm row (owner, 7 Dec, updated 8–9 Dec): rows stay calm at rest; schedule clock, coding CLI icon and last-active
  // age reveal inline on hover/focus alongside the full row tooltip. Your paired or shared agent keeps its pair and/or
  // team icon visible (#8197, owner 15 Dec 10:03).
  // Only the server's own-row Pair/Share state draws the icons; the older in-team flag alone is not "shared" (#8197).
  const share = inTeam ? describeAgentShare(inTeam.share) : null
  const pairLine = person ? (pairJoin === 'view' ? `${person}’s shared chat (view only)` : pairJoin === 'offline' ? `${person}’s paired chat (offline)` : pairJoin ? `Paired with ${person}` : `${person}’s chat`) : ''
  const automations = enabledAgentAutomations(setup)
  const program = codingCliName(provider)
  const draftLine = pendingDraftCount > 0
    ? `${pendingDraftCount > 1 ? `${pendingDraftCount} draft replies` : 'Draft reply'} waiting for your approval${pendingDraftLabel ? ` · ${pendingDraftLabel}` : ''}`
    : ''
  const isExternalClaudeCode = source === 'claude_code'
  const origin = continuedFromMac ? `Continued from ${continuedFromMac}’s Mac` : continuedOnline ? `Continued online as ${continuedOnline}` : ''
  const rowTitle = [
    title ? `${name} · ${title}` : name,
    isExternalClaudeCode ? 'From Claude Code (claude.ai)' : '',
    origin,
    draftLine,
    [workerFor ? `Worker for ${workerFor}` : '', share?.tooltip, pairLine].filter(Boolean).join(' · '),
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
  return <button type="button" role="listitem" data-testid={TID.SIDEBAR_AGENT} data-id={agentId} data-project-id={projectId} data-status={state || 'idle'} data-selected={active ? 'true' : undefined} data-contains-active={!active && containsActive ? 'true' : undefined} data-nested={nested ? 'true' : undefined} title={rowTitle} aria-current={active ? 'page' : undefined} onClick={onClick} onPointerEnter={!active ? onPrefetch : undefined} onPointerDown={!active ? onPrefetch : undefined}
    className={`group ${nested ? sidebarNestedAgentRowClass : sidebarAgentRowClass} gap-2 focus:outline-none focus-visible:ring-2 focus-visible:ring-ring max-md:pr-11 ${rowTone}`}>
    {grip && <GripVertical aria-hidden="true" className="h-3 w-3 shrink-0 cursor-grab text-muted-foreground" />}
    {/* Every row keeps one clean left text spine (#6103): status, pair and worker marks live in the right-hand column. */}
    {origin ? <span className="min-w-0 text-left">
      <span className="block truncate leading-4">{name}</span>
      <span className="block truncate text-[10px] leading-3 text-muted-foreground">{origin}</span>
    </span> : <span className="block min-w-0 truncate">{name}</span>}
    {/* Where it runs (owner, 15 Nov); external From Claude Code sessions keep an always-visible Claude mark (#8241). */}
    <AgentPlaceMark place={place} label={placeLabel} space={space} />
    {isExternalClaudeCode && <CodingCliIcon provider="claude-code" label="From Claude Code (claude.ai)" className="inline-flex shrink-0 items-center" />}
    {app && <span role="img" aria-label={`Agent of the ${app} app`} title={`Agent of the ${app} app`} className="inline-flex shrink-0 text-muted-foreground/70"><LayoutGrid aria-hidden="true" className="h-3 w-3" strokeWidth={1.75} /></span>}
    {status && !pairJoin && <span className="shrink-0 text-[10px] text-muted-foreground">{status}</span>}
    <span className="flex-1" />
    {/* Pairing marks stay visible on the right so chat names align cleanly (#6088, #6103); worker status lives in the tooltip and header (owner, 8 Dec). */}
    {person && <PairedChatMark name={person} pairJoin={pairJoin} active={active} />}
    {pairJoin === 'live' && !active && <span title="Pairing: click to join and message directly" className="shrink-0 rounded-full border border-border/80 bg-muted/50 px-1.5 py-0.5 text-[10px] font-medium leading-none text-foreground/80 group-hover:bg-muted">Join</span>}
    {pairJoin === 'offline' && <span title="Pairing: owner offline" className="shrink-0 text-[10px] text-muted-foreground/70">Offline</span>}
    {forwardAt && state !== 'running' && <ForwardCountdown at={forwardAt} parent={workerFor} />}
    {pendingDraftCount > 0 && <span data-testid="sidebar-pending-draft" title={draftLine} aria-label={draftLine} className="shrink-0 rounded-full border border-warning/40 bg-warning/10 px-1.5 py-0.5 text-[10px] font-medium leading-none text-foreground/85">{pendingDraftCount > 1 ? `${pendingDraftCount} drafts` : 'Draft'}</span>}
    {nextPick && pendingDraftCount === 0 && !forwardAt && !active && state !== 'running' && <span data-testid="sidebar-next-pick" title="Waiting for you to pick a next step" aria-label="Waiting for you to pick a next step" className="shrink-0 rounded-full border border-primary/30 bg-primary/10 px-1.5 py-0.5 text-[10px] font-medium leading-none text-foreground/80">Pick</span>}
    {/* One shared icon on your shared agents; schedule clock, coding program and last-active age reveal inline on hover/focus (owner, 8–9 Dec). */}
    {inTeam && !person && <AgentInTeamMark share={inTeam.share} connection={connection} className="inline-flex h-3.5 w-3.5 justify-center" />}
    <AgentSetupMark setup={setup ? { ...setup, reach: '' } : undefined} className="hidden group-hover:inline-flex group-focus-within:inline-flex" />
    {!isExternalClaudeCode && <CodingCliIcon provider={provider} className="hidden shrink-0 items-center group-hover:inline-flex group-focus-within:inline-flex" />}
    {ago && <span className="hidden shrink-0 text-[11px] text-muted-foreground group-hover:inline group-focus-within:inline">{ago}</span>}
    <SidebarWatchMarks watches={watches} />
    <AgentMark state={state} asking={asking} dot />
  </button>
}
