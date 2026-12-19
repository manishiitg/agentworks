import { useEffect, useRef, useState, type ReactNode } from 'react'
import { ChevronRight, MoreHorizontal } from 'lucide-react'
import { AgentActionsMenu, type CrewAgentRow } from '../chat/AgentCard'
import { AgentMark } from '../chat/AgentIcon'
import { type AgentMenuState } from '../chat/agentMenuState'
import { menuItem, sidebarContainsActiveRowClass, sidebarHoverRowClass, sidebarRowRadiusClass, sidebarSelectedRowClass } from './sidebarAgentLayout'
import { AgentRowLine, agentRowThemeProps } from './SidebarAgentRowLine'
import { type SessionPendingDrafts } from './SidebarWatchMarks'
import { type SessionActiveWatches } from '../../utils/slackWaits'
import { useSidebarAgentState, useSidebarAgentStatus } from './useSidebarAgentStatus'
import type { AvatarFields } from '../ui/Avatar'

/** One dot for a folded group or tree when anything inside works, waits or has a new reply (each member's own mark). */
function MemberMark({ projectId, agent, hasPendingDraft = false }: { projectId: string; agent: CrewAgentRow; hasPendingDraft?: boolean }) {
  const state = useSidebarAgentState(projectId, agent)
  const effective: AgentMenuState = hasPendingDraft ? 'waiting' : state
  return effective ? <AgentMark state={effective} dot /> : null
}
export function FoldedMarks({ projectId, agents, pendingDraftsFor }: { projectId: string; agents: CrewAgentRow[]; pendingDraftsFor?: (agent: CrewAgentRow) => SessionPendingDrafts | undefined }) {
  return <span className="flex shrink-0 [&>*+*]:hidden">{agents.map(agent => <MemberMark key={agent.tabId} projectId={projectId} agent={agent} hasPendingDraft={(pendingDraftsFor?.(agent)?.count ?? 0) > 0} />)}</span>
}

export type NestCheck = { ok: boolean; reason?: string }
export type RowDropMode = 'before' | 'after' | 'nest' | 'refuse' | null

export type TopDropSlot = {
  beforeId: string | null
  afterId: string | null
  canBefore: boolean
  canAfter: boolean
  ignoreNoopBefore: boolean
  ignoreNoopAfter: boolean
}

export type LocalReorderSlot = {
  canBefore: boolean
  canAfter: boolean
  ignoreNoopBefore: boolean
  ignoreNoopAfter: boolean
  indented: boolean
}

/** Symmetric 3-zone drop resolver: top 33% inserts above, bottom 33% inserts below, middle nests (#6915). */
export function rowDropMode(
  clientY: number,
  rect: { top: number; height: number },
  options: { canBefore: boolean; canAfter: boolean; nest: NestCheck; ignoreEdgeNoopBefore?: boolean; ignoreEdgeNoopAfter?: boolean },
): RowDropMode {
  const { canBefore, canAfter, nest, ignoreEdgeNoopBefore = false, ignoreEdgeNoopAfter = false } = options
  if (rect.height > 0) {
    const ratio = (clientY - rect.top) / rect.height
    if (ratio < 0.33) {
      if (canBefore) return 'before'
      if (ignoreEdgeNoopBefore) return null
    }
    if (ratio > 0.67) {
      if (canAfter) return 'after'
      if (ignoreEdgeNoopAfter) return null
    }
    if (nest.ok) return 'nest'
    if (nest.reason) return 'refuse'
    return ratio < 0.5 ? (canBefore ? 'before' : null) : (canAfter ? 'after' : null)
  }
  if (nest.ok) return 'nest'
  if (nest.reason) return 'refuse'
  if (canBefore) return 'before'
  if (canAfter) return 'after'
  return null
}

/** Crisp 2px insertion line with left anchor dot and optional top-level tag; zero layout shift (#6915). */
export function DropInsertionLine({ edge, indented = false, label }: { edge: 'seam' | 'top' | 'bottom'; indented?: boolean; label?: string }) {
  const edgePos = edge === 'bottom' ? 'bottom-0 translate-y-1/2' : 'top-0 -translate-y-1/2'
  return (
    <div
      aria-hidden="true"
      data-sidebar-drop-line={edge}
      className={`pointer-events-none absolute inset-x-0 z-30 flex items-center ${edgePos} ${indented ? 'pl-2.5 pr-1' : 'px-0.5'}`}
    >
      <span className="h-2 w-2 shrink-0 rounded-full bg-primary ring-2 ring-background" />
      <span className="h-[2px] flex-1 rounded-full bg-primary" />
      {label && (
        <span className="ml-1 shrink-0 rounded-full bg-primary px-1.5 py-0.5 text-[10px] font-semibold leading-none text-primary-foreground shadow-sm">
          {label}
        </span>
      )}
    </div>
  )
}

type AgentRowProps = {
  projectId: string
  editable: boolean
  popup: boolean
  reordering: boolean
  onSelect: (tabId: string) => void
  agent: CrewAgentRow
  workerFor?: string
  status: string
  pairJoin?: 'live' | 'joined' | 'offline' | 'view'
  teamProvider?: string
  watches?: SessionActiveWatches
  pendingDrafts?: SessionPendingDrafts
  active: boolean
  containsActive?: boolean
  nested?: boolean
  trailing?: ReactNode
  dragging: string | null
  onDrag: (key: string | null) => void
  draggingGroup: string | null
  onDragGroupEnd: () => void
  topDropSlot?: TopDropSlot
  localReorder?: LocalReorderSlot
  onTopDropChange?: (next: { before: string | null } | null) => void
  onDropAtTop?: (beforeId: string | null) => void
  person?: string
  personAvatar?: AvatarFields & { connection?: string }
  unifiedShare?: boolean
  pairExpiresAt?: string
  groupMenu?: (done: () => void) => ReactNode
  canNest?: (fromKey: string) => NestCheck
  onNest?: (fromKey: string) => void
  canNestGroup?: (groupName: string) => NestCheck
  onNestGroup?: (groupName: string) => void
  nestTargets?: CrewAgentRow[]
  onNestUnder?: (target: CrewAgentRow) => void
  markUnread: (tabId: string) => void
}

export function AgentRow({
  projectId, editable, agent, workerFor, status, pairJoin, teamProvider,
  watches, pendingDrafts, active, containsActive, nested, trailing, dragging,
  onDrag, draggingGroup, onDragGroupEnd, topDropSlot, localReorder, onTopDropChange, onDropAtTop,
  popup, reordering, onSelect, person, personAvatar, unifiedShare = false, pairExpiresAt, groupMenu, canNest, onNest,
  canNestGroup, onNestGroup, nestTargets, onNestUnder, markUnread,
}: AgentRowProps) {
  const { state, forwardAt, nextPick, shownStatus, lastAt, provider } =
    useSidebarAgentStatus(projectId, agent, status, teamProvider, pendingDrafts, pairJoin)
  // Only your own quiet or failed agent can go back on the to-read list; working, needs-you and unread rows already
  // show a mark, and a teammate's agent is not on your to-read list.
  const canMarkUnread = editable && !agent.ownerId && (state === null || state === 'failed')
  const [menu, setMenu] = useState(false)
  const [pickingParent, setPickingParent] = useState(false)
  const [dropState, setDropState] = useState<{ mode: RowDropMode; reason?: string }>({ mode: null })
  const box = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (!menu) { setPickingParent(false); return }
    const close = (event: MouseEvent) => { if (!box.current?.contains(event.target as Node)) setMenu(false) }
    document.addEventListener('mousedown', close)
    return () => document.removeEventListener('mousedown', close)
  }, [menu])
  const actions = editable ? agent.actions : undefined
  // A teammate's grouped agent drags by its key too, so it can leave or change groups (#3288).
  const dragKey = editable ? (actions?.orderKey || (person ? agent.key : undefined)) : undefined
  // The default agent has agent.key without orderKey, so other chats can still drop onto it to nest under it (#4152).
  const targetKey = agent.key || dragKey
  const nestCheck = dragging && targetKey && dragging !== targetKey && canNest ? canNest(dragging) : { ok: false }
  const groupNestCheck = draggingGroup && targetKey && canNestGroup ? canNestGroup(draggingGroup) : { ok: false }
  const canReorderBefore = Boolean(topDropSlot ? topDropSlot.canBefore : localReorder?.canBefore)
  const canReorderAfter = Boolean(topDropSlot ? topDropSlot.canAfter : localReorder?.canAfter)
  const ignoreNoopBefore = Boolean(topDropSlot ? topDropSlot.ignoreNoopBefore : localReorder?.ignoreNoopBefore)
  const ignoreNoopAfter = Boolean(topDropSlot ? topDropSlot.ignoreNoopAfter : localReorder?.ignoreNoopAfter)
  const canDropAgent = Boolean(editable && dragging && targetKey && dragging !== targetKey && (canReorderBefore || canReorderAfter || nestCheck.ok || nestCheck.reason))
  const canDropGroup = Boolean(editable && draggingGroup && targetKey && (canReorderBefore || canReorderAfter || groupNestCheck.ok || groupNestCheck.reason))
  const canDrop = canDropAgent || canDropGroup
  const hasNestMenu = Boolean(editable && nestTargets?.length && onNestUnder)
  const hasActions = editable && (canMarkUnread || Boolean(groupMenu) || hasNestMenu || Boolean(agent.info?.onRemove) || Boolean(actions && (actions.fork || actions.forkToProject || actions.rename || actions.moveUp || actions.moveDown || actions.setSidebarHidden)))
  const activeDrag = Boolean((dragging && dragging !== targetKey) || draggingGroup)
  const isBeingDragged = Boolean(dragKey && dragging === dragKey)
  const dropClass = !activeDrag || !dropState.mode ? ''
    : dropState.mode === 'nest' ? 'ring-1 ring-primary bg-primary/10'
    : dropState.mode === 'refuse' ? 'ring-1 ring-destructive bg-destructive/10'
    : ''
  const rowSurface = active
    ? sidebarSelectedRowClass
    : containsActive
      ? `${sidebarContainsActiveRowClass} hover:bg-card`
      : sidebarHoverRowClass
  const resolveMode = (clientY: number, rect: { top: number; height: number }): RowDropMode => {
    const nest = draggingGroup ? groupNestCheck : nestCheck
    return rowDropMode(clientY, rect, {
      canBefore: canReorderBefore,
      canAfter: canReorderAfter,
      nest,
      ignoreEdgeNoopBefore: ignoreNoopBefore,
      ignoreEdgeNoopAfter: ignoreNoopAfter,
    })
  }
  // Top/bottom edges insert above or below (unified top-level seam or local indented line); middle nests (#4152, #5917, #6915).
  return <div ref={box} data-sidebar-agent-row={targetKey} {...agentRowThemeProps(state, active)} className={`group relative ${sidebarRowRadiusClass} transition-opacity ${isBeingDragged ? 'opacity-40' : ''} ${rowSurface} ${dropClass}`}
    draggable={!!dragKey} onDragStart={dragKey ? event => { event.dataTransfer.setData('application/x-agentworks-chat-key', dragKey); event.dataTransfer.setData('text/plain', dragKey); event.dataTransfer.effectAllowed = 'move'; setMenu(false); onDrag(dragKey) } : undefined} onDragEnd={() => { onDrag(null); setDropState({ mode: null }) }}
    onDragOver={canDrop ? event => {
      const nest = draggingGroup ? groupNestCheck : nestCheck
      const mode = resolveMode(event.clientY, event.currentTarget.getBoundingClientRect())
      if (!mode) {
        onTopDropChange?.(null)
        setDropState(current => current.mode === null ? current : { mode: null })
        return
      }
      event.preventDefault()
      event.dataTransfer.dropEffect = 'move'
      if (topDropSlot && (mode === 'before' || mode === 'after')) {
        const beforeId = mode === 'before' ? topDropSlot.beforeId : topDropSlot.afterId
        onTopDropChange?.({ before: beforeId })
        setDropState(current => current.mode === mode && current.reason === undefined ? current : { mode })
        return
      }
      onTopDropChange?.(null)
      setDropState(current => current.mode === mode && current.reason === nest.reason ? current : { mode, reason: nest.reason })
    } : undefined}
    onDragLeave={event => { if (!event.currentTarget.contains(event.relatedTarget as Node | null)) setDropState({ mode: null }) }}
    onDrop={canDrop ? event => {
      event.preventDefault()
      event.stopPropagation()
      const currentMode = dropState.mode
      setDropState({ mode: null })
      const mode = currentMode || resolveMode(event.clientY, event.currentTarget.getBoundingClientRect())
      if (topDropSlot && (mode === 'before' || mode === 'after')) {
        onDropAtTop?.(mode === 'before' ? topDropSlot.beforeId : topDropSlot.afterId)
        return
      }
      if (draggingGroup) {
        if ((mode === 'nest' || mode === 'refuse') && (groupNestCheck.ok || groupNestCheck.reason)) onNestGroup?.(draggingGroup)
        onDragGroupEnd()
        return
      }
      if (dragging && dragging !== targetKey) {
        if (mode === 'nest' || mode === 'refuse') onNest?.(dragging)
        else if (mode === 'before') actions?.dropHere?.(dragging)
        else if (mode === 'after') actions?.dropHere?.(dragging, 'after')
      }
      onDrag(null)
    } : undefined}>
    {activeDrag && !topDropSlot && (dropState.mode === 'before' || dropState.mode === 'after') && (
      <DropInsertionLine edge={dropState.mode === 'before' ? 'top' : 'bottom'} indented={Boolean(localReorder?.indented)} />
    )}
    <div className="flex min-w-0 items-center">
      <div className="relative min-w-0 flex-1">
        <AgentRowLine agentId={agent.key || agent.sessionId || agent.tabId} projectId={projectId} name={agent.name} icon={agent.icon} continuedFromMac={agent.continuedFromMac} workerFor={workerFor} forwardAt={forwardAt} pendingDraftCount={pendingDrafts?.count} pendingDraftLabel={pendingDrafts?.label} nextPick={nextPick} person={person} personAvatar={personAvatar} unifiedShare={unifiedShare} pairExpiresAt={pairExpiresAt} teamShare={agent.ownerId ? undefined : agent.teamShare} setup={agent.info?.setup && { ...agent.info.setup, reach: '' }}
          place={agent.place} placeLabel={agent.placeLabel} space={agent.space} source={agent.source} status={shownStatus} pairJoin={pairJoin} watches={watches} lastAt={lastAt} provider={provider} state={state} asking={agent.asking} active={active} containsActive={containsActive} embedded nested={nested} grip={reordering && !!dragKey} onClick={() => onSelect(agent.tabId)} onPrefetch={agent.onPrefetch} />
        {activeDrag && (dropState.mode === 'nest' || dropState.mode === 'refuse') && <span
          className={`pointer-events-none absolute right-1.5 top-1/2 -translate-y-1/2 rounded-full px-1.5 py-0.5 text-[10px] font-semibold ${dropState.mode === 'nest' ? 'bg-primary text-primary-foreground' : 'bg-destructive text-destructive-foreground'}`}>
          {dropState.mode === 'nest' ? (draggingGroup ? 'Move group here' : 'Make sub-chat') : (dropState.reason || 'Can’t drop')}
        </span>}
        {hasActions && <button type="button" aria-label={`More for ${agent.name}`} aria-expanded={menu} onClick={() => setMenu(value => !value)}
          className={`absolute right-1 ${popup ? 'top-0.5' : 'top-1/2 -translate-y-1/2'} h-6 w-6 place-items-center rounded text-muted-foreground hover:bg-muted hover:text-foreground max-md:h-9 max-md:w-9 ${menu ? 'grid' : 'hidden group-hover:grid group-focus-within:grid max-md:grid [@media(hover:none)]:grid'}`}>
          <MoreHorizontal aria-hidden="true" className="h-3.5 w-3.5" />
        </button>}
      </div>
      {trailing}
    </div>
    {/* Inside the popup, actions scroll with the list rather than clipping at its edge. */}
    {menu && hasActions && <div className={`${popup ? 'relative mx-1 my-1' : 'absolute right-0 top-full z-50 mt-1 w-48'} rounded-xl border border-border bg-popover p-1 shadow-lg`}>
      {pickingParent && hasNestMenu ? <div role="group" aria-label={`Make ${agent.name} a sub-chat under`}>
        <p className="px-2 pt-1 text-[11px] text-muted-foreground">Make sub-chat under…</p>
        <div className="max-h-52 overflow-y-auto">
          {nestTargets!.map(target => <button key={target.tabId} type="button" role="menuitem" className={menuItem} onClick={() => { onNestUnder!(target); setMenu(false) }}>
            <span className="min-w-0 flex-1 truncate">{target.name}</span>
          </button>)}
        </div>
        <div className="mt-0.5 border-t border-border pt-0.5">
          <button type="button" role="menuitem" className={menuItem} onClick={() => setPickingParent(false)}>← Back</button>
        </div>
      </div> : <>
        {groupMenu?.(() => setMenu(false))}
        {hasNestMenu && <div className="mb-0.5 border-b border-border pb-0.5">
          <button type="button" role="menuitem" className={`${menuItem} justify-between`} onClick={() => setPickingParent(true)}>
            <span>Move under…</span><ChevronRight aria-hidden="true" className="h-3 w-3 shrink-0 text-muted-foreground" />
          </button>
        </div>}
        <AgentActionsMenu name={agent.name} actions={actions || {}} sidebarHidden={agent.sidebarHidden} onMarkUnread={canMarkUnread ? () => markUnread(agent.tabId) : undefined} onRemove={agent.info?.onRemove} onDone={() => setMenu(false)} />
      </>}
    </div>}
  </div>
}
