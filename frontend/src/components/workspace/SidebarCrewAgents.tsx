import { teamRoster, pairedPeer, isOnlineProjectBuilderRead } from '../../products/work/teamRoster'
import { useFolds, useProjectDisclosure, sidebarPreferenceScope, type SidebarPreferenceScope } from './useProjectDisclosure'
import { OwnTerminalAgents } from '../../products/work/OwnTerminalAgents'
import { RemoveArchived } from '../chat/ArchivedRemovalDialog'
import { Fragment, useEffect, useMemo, useRef, useState, type DragEvent, type ReactNode } from 'react'
import { ChevronRight, Cog, MoreHorizontal, PinOff } from 'lucide-react'
import { Avatar, type AvatarFields } from '../ui/Avatar'
import { useAuthStore } from '../../stores/useAuthStore'
import { isDirectAskAgentShown, isPairExpired, isUnifiedShareEnabled, launchDirectAskAgent, pairExpiresAtFor, resolveSharedPinScope, useSharedAgentPins, type PinnedAskAgent } from '../../products/work/sharedAgentPins'
import { useCrewAgentsStore, type CrewAgentRow, type CrewClosedAgent } from '../chat/AgentCard'
import { ownerShortName } from '../chat/chatTabName'
import { agentTeamShareFromRow } from '../chat/AgentInTeamMark'
import { useChatStore } from '../../stores/useChatStore'
import { useShallow } from 'zustand/react/shallow'
import { openAgentTab } from '../../utils/openAgentTab'
import { agentSetupForTab, teamAgentFor, teamAgentForTab, useTeamTab } from '../../products/work/teamApi'
import { openTeammateAgent } from '../../products/work/openTeammateAgent'
import { closeTerminalConversation, useShownTerminalConversation } from '../../products/work/terminalConversationSelection'
import { useProjectDashboardPage } from '../../products/work/projectDashboardOpen'
import { useProjectWorkflowPage } from '../../products/work/projectWorkflowOpen'
import { closeSidebarToolTab, useProjectSidebarToolTabs, useShownSidebarToolTab, useSidebarToolTabsStore, type SidebarToolTab } from '../../products/work/sidebarToolTabs'
import { sidebarPageUnavailableReason, useSidebarPageRegistrations } from '../../products/work/sidebarPageRegistry'
import { useDeveloperMode } from '../../products/work/useDeveloperTools'
import { groupNames, useAgentGroups, useAgentGroupsStore } from './agentGroups'
import { moveSidebarRow, sidebarAgentId, sidebarGroupId, sidebarRowsInOrder, useSidebarAgentOrder } from './sidebarAgentOrder'
import { menuItem, nameInput, sidebarAgentDisclosureClass, sidebarAgentListClass, sidebarAgentRowClass, sidebarContainsActiveRowClass, sidebarGroupHeaderClass, sidebarSelectedRowClass } from './sidebarAgentLayout'
import { AgentRowLine, agentRowThemeProps } from './SidebarAgentRowLine'
import { useProjectActiveWatches, useProjectPendingDrafts, type SessionPendingDrafts } from './SidebarWatchMarks'
import type { SessionActiveWatches } from '../../utils/slackWaits'
import { SidebarAgentTree, buildAgentTree, foldArrow } from './SidebarAgentTree'
import { AgentRow, FoldedMarks, DropInsertionLine, type NestCheck, type TopDropSlot, type LocalReorderSlot } from './SidebarAgentRow'
import { SidebarToolTabRow } from './SidebarToolTabRow'
import { MoveAgentUnderDialog, MoveGroupUnderDialog } from './SidebarMoveDialog'

export { rowDropMode, type RowDropMode, type NestCheck } from './SidebarAgentRow'

// The phone drawer closes once something is opened from it.
const closeDrawer = () => window.dispatchEvent(new Event('close-app-sidebar'))
const openAgent = (tabId: string) => { openAgentTab(tabId); closeDrawer() }

/** Pre-loaded rows for a project that is not the currently open one, rendered by the same SidebarCrewAgents list (#5744). */
export interface SidebarLoadedAgents {
  agents: CrewAgentRow[]
  closed: CrewClosedAgent[]
  error?: boolean
  local: boolean
  connectionId?: string
}

function SidebarHiddenAgents({ count, action, expanded, hasActive = false, onToggle, children }: { count: number; action?: ReactNode; expanded: boolean; hasActive?: boolean; onToggle: () => void; children: ReactNode }) {
  if (!count) return null
  const highlightCollapsed = !expanded && hasActive
  return <>
    <div className="flex min-w-0 items-center gap-1">
    <button type="button" aria-expanded={expanded} data-contains-active={highlightCollapsed ? 'true' : undefined} onClick={onToggle} className={`min-w-0 flex-1 ${sidebarAgentDisclosureClass} ${highlightCollapsed ? `${sidebarContainsActiveRowClass} hover:bg-card` : ''}`}>
      <ChevronRight aria-hidden="true" className={`h-3 w-3 transition-transform ${expanded ? 'rotate-90' : ''}`} />Archived · {count}
    </button>
    {action}
    </div>
    {expanded && <div role="group" aria-label="Archived agents">{children}</div>}
  </>
}

/** One agent list for every project in the left menu (open or not): groups, fork trees, marks and disclosures stay identical when switching projects (#5744). */
export function SidebarCrewAgents({ projectId, selected, popup = false, reordering = false, onSelect, onClosedOpened, loaded, preferences = sidebarPreferenceScope(loaded?.connectionId), beforeArchive, sharedKeys, sharedRows }: { sharedKeys?: ReadonlySet<string>; sharedRows?: ReactNode; beforeArchive?: ReactNode; projectId: string; selected?: boolean; popup?: boolean; reordering?: boolean; onSelect?: (tabId: string) => void; onClosedOpened?: () => void; preferences?: SidebarPreferenceScope; loaded?: SidebarLoadedAgents }) {
  const crew = useCrewAgentsStore(state => state)
  const markUnread = useChatStore(state => state.markTabUnread)
  const editable = !loaded
  const isSelectedProject = selected ?? editable
  const local = loaded ? loaded.local : true
  const connectionId = loaded?.connectionId
  // A shared server agent is a normal agent (owner, 13 Dec): your own stays in your list with the Team mark; a
  // teammate's read-only row gives way to its shared row, which lets you chat with it.
  // Its icons still come only from the server's own Pair/Share state (teamShare), never from being listed here (#8197).
  const rawAgents = (loaded ? loaded.agents : (crew.projectId === projectId ? crew.agents : []))
    .filter(agent => !agent.ownerId || !agent.key || !sharedKeys?.has(agent.key))
  const closedSource = (loaded ? loaded.closed : (crew.projectId === projectId ? (crew.closed || []) : []))
    .filter(agent => !agent.owner || !sharedKeys?.has(agent.key))
  const activeTab = useChatStore(useShallow(state => {
    if (!isSelectedProject || !state.activeTabId) {
      return { tabId: null as string | null, projectId: undefined as string | undefined, key: undefined as string | undefined, sessionId: undefined as string | undefined }
    }
    const tab = state.chatTabs[state.activeTabId]
    return {
      tabId: state.activeTabId,
      projectId: tab?.metadata?.agentProfileProjectId,
      key: tab?.metadata?.agentProfileConversationKey,
      sessionId: tab?.sessionId,
    }
  }))
  // A native/hidden chat or a pinned Terminal/Preview/Page tab shown in the main canvas is the selected row; no app agent row is then (#6242, #6512, #6619).
  const shownTerminal = useShownTerminalConversation(isSelectedProject ? projectId : undefined, connectionId)
  const nativeShown = Boolean(shownTerminal)
  const developerMode = useDeveloperMode()
  const shownToolTab = useShownSidebarToolTab(isSelectedProject ? projectId : undefined, connectionId)
  const appPageOpen = useProjectDashboardPage(state => Boolean(state.page))
  const workflowPageOpen = useProjectWorkflowPage(state => Boolean(state.page))
  const rawToolTabs = useProjectSidebarToolTabs(projectId)
  const toolTabs = developerMode
    ? rawToolTabs
    : rawToolTabs.filter(tab => tab.kind === 'page' && tab.page !== 'workflows')
  const pageRegistrations = useSidebarPageRegistrations()
  const unavailableReasonForPin = (tab: SidebarToolTab): string | null => {
    if (tab.kind === 'terminal' && !local) return 'Terminal is only available on local projects.'
    if (tab.kind === 'page') {
      return sidebarPageUnavailableReason(pageRegistrations[tab.page], {
        projectId,
        isLocal: local,
        isShared: false,
        developerToolsActive: developerMode,
        ref: tab.ref,
      })
    }
    return null
  }
  // Match active chat reliably across live tabs, duplicate tabs, and loaded-mode transitions (#6184).
  const isAgentActive = (agent: CrewAgentRow): boolean => {
    if (!isSelectedProject || !activeTab.tabId || nativeShown || Boolean(shownToolTab) || workflowPageOpen || appPageOpen) return false
    if (editable && agent.tabId === activeTab.tabId) return true
    if (activeTab.projectId && activeTab.projectId !== projectId) return false
    if (agent.key && activeTab.key && agent.key === activeTab.key) return true
    if (agent.sessionId && activeTab.sessionId && agent.sessionId === activeTab.sessionId) return true
    return false
  }
  const { open: showHidden, toggle: toggleHidden } = useProjectDisclosure('archive', projectId, preferences)
  const { open: showClosed, toggle: toggleClosed } = useProjectDisclosure('closed', projectId, preferences)
  const [dragging, setDragging] = useState<string | null>(null)
  const [draggingGroup, setDraggingGroup] = useState<string | null>(null)
  const [dropOn, setDropOn] = useState('')
  const [topDrop, setTopDrop] = useState<{ before: string | null } | null>(null)
  const listRef = useRef<HTMLDivElement>(null)
  // Read the groups again when an agent is added or removed: a new agent may already be in a group.
  const groupScope = local ? projectId : undefined
  const roster = rawAgents.map(agent => agent.tabId).join(' ')
  const groups = useAgentGroups(groupScope, roster)
  const { order, save: saveOrder } = useSidebarAgentOrder(groupScope)
  const { isFolded, toggleFold, unfold } = useFolds(projectId, preferences)
  // An inline name box: a new group for an agent, or a rename; error is the server's refusal.
  const [naming, setNaming] = useState<{ kind: 'new' | 'rename'; key?: string; group?: string; draft: string; error: string } | null>(null)
  const [groupMenu, setGroupMenu] = useState('')
  const [groupPickingTarget, setGroupPickingTarget] = useState('')
  const [moveAgentDialog, setMoveAgentDialog] = useState<{ agent: CrewAgentRow; target: CrewAgentRow; makeWorker: boolean; busy?: boolean; error?: string } | null>(null)
  const [moveGroupDialog, setMoveGroupDialog] = useState<{ group: string; target: CrewAgentRow; makeWorker: boolean; busy?: boolean; error?: string } | null>(null)
  const [failed, setFailed] = useState('')
  const [forkFailed, setForkFailed] = useState<{ message: string; retry: () => void } | null>(null)
  // The Team tab's one server reading: each agent's availability and every person, by account, with their name.
  const teamState = useTeamTab(projectId, connectionId)
  const team = teamState?.view
  const teamIndex = teamRoster(team)
  const authUserId = useAuthStore(state => state.user?.id)
  const unifiedShare = isUnifiedShareEnabled(team)
  const pinViewer = team?.people?.find(person => person.you)?.user_id || authUserId || preferences.account || ''
  const pinServer = teamState?.target?.connection || connectionId || preferences.connection || 'local'
  const pinScope = resolveSharedPinScope({ viewer: pinViewer, server: pinServer, project: projectId })
  const { pins: pinnedAskAgents, unpin: unpinAskAgent, reconcile: reconcilePins } = useSharedAgentPins(unifiedShare ? pinScope : undefined)
  // Refresh countdown pills and drop expired temporary full-chat rows live (#8903).
  const [now, setNow] = useState(() => Date.now())
  const soonestExpiry = useMemo(() => {
    if (!unifiedShare || !team?.agents?.length) return 0
    let earliest = Infinity
    for (const item of team.agents) {
      if (item.mine) continue
      const exp = pairExpiresAtFor(item)
      if (!exp) continue
      const ts = Date.parse(exp)
      if (Number.isFinite(ts) && ts > now && ts < earliest) earliest = ts
    }
    return earliest < Infinity ? earliest : 0
  }, [unifiedShare, team?.agents, now])
  useEffect(() => {
    if (!soonestExpiry) return
    const remaining = soonestExpiry - Date.now()
    if (remaining <= 0) {
      setNow(Date.now())
      window.dispatchEvent(new CustomEvent('agentworks:team-updated', { detail: { own: true, project: projectId } }))
      return
    }
    const delay = Math.min(30_000, Math.max(250, remaining + 50))
    const timer = window.setTimeout(() => {
      const current = Date.now()
      setNow(current)
      if (current >= soonestExpiry) {
        window.dispatchEvent(new CustomEvent('agentworks:team-updated', { detail: { own: true, project: projectId } }))
      }
    }, delay)
    return () => window.clearTimeout(timer)
  }, [soonestExpiry, projectId])
  // Keep project-scoped pinned Ask-only agents in sync with live server access (live removal on revocation).
  const liveAskableSummary = useMemo(() => {
    if (!unifiedShare || !team || teamState?.error) return ''
    return (team.agents || [])
      .filter(item => !item.mine && !(item.id && teamIndex.reachable.get(item.id)?.worker) && item.id && item.can_message && item.address && (item.shared || !!item.chat_private_line))
      .map(item => `${item.id}|${item.address}|${item.name}|${item.owner_name}|${item.online ? 1 : 0}|${item.purpose || ''}|${item.questions_only ? 1 : 0}`)
      .sort()
      .join('\n')
  }, [unifiedShare, team, teamState?.error])
  useEffect(() => {
    if (!unifiedShare || !team || teamState?.error) return
    const liveIds = new Set<string>()
    const updates = new Map<string, Partial<PinnedAskAgent>>()
    for (const item of team.agents || []) {
      if (item.mine || !item.id || teamIndex.reachable.get(item.id)?.worker || !item.can_message || !item.address) continue
      if (!item.shared && !item.chat_private_line) continue
      const person = team.people?.find(p => p.user_id === item.owner_id)
      liveIds.add(item.id)
      liveIds.add(item.address)
      updates.set(item.id, {
        id: item.id,
        address: item.address,
        name: item.name,
        ownerId: item.owner_id,
        ownerName: person?.name || item.owner_name,
        avatarUrl: person?.avatar_url || item.avatar_url,
        avatarColor: person?.avatar_color || item.avatar_color,
        avatarIcon: person?.avatar_icon || item.avatar_icon,
        purpose: item.purpose,
        examples: item.examples,
        questionsOnly: item.questions_only,
        online: item.online,
        place: item.place,
        projectId,
        connection: teamState?.target?.connection || connectionId,
        source: 'team',
      })
    }
    reconcilePins(liveIds, { updates, source: 'team' })
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [unifiedShare, Boolean(team), Boolean(teamState?.error), pinScope.viewer, pinScope.server, pinScope.project, liveAskableSummary, reconcilePins])
  // Active Slack/Gmail/Google/GitHub watches & pending held reply drafts per chat tab (#5723, #7102): one project-level read each.
  const activeWatches = useProjectActiveWatches(local ? projectId : '')
  const pendingDraftsBySession = useProjectPendingDrafts(local ? projectId : '')
  // Select only teammate conversation keys so composer draft edits on chatTabs never re-render the sidebar.
  const tabSessions = useChatStore(useShallow(state => {
    const sessions: Record<string, string | undefined> = {}
    if (!editable) return sessions
    for (const agent of rawAgents) {
      if (!agent.ownerId) sessions[agent.tabId] = state.chatTabs[agent.tabId]?.sessionId || undefined
    }
    return sessions
  }))
  const teammateKeys = useChatStore(useShallow(state => {
    const keys: Record<string, string | undefined> = {}
    if (!editable) return keys
    for (const agent of rawAgents) {
      if (agent.ownerId) keys[agent.tabId] = state.chatTabs[agent.tabId]?.metadata?.agentProfileConversationKey
    }
    return keys
  }))
  const hasDayOneSharedWithYou = unifiedShare && (
    teamIndex.paired.some(item => !isPairExpired(pairExpiresAtFor(item), now)) ||
    pinnedAskAgents.length > 0
  )
  // The roster can be incomplete. An absent row does not tell us that sharing
  // changed; keep the saved group so the row can reappear with the next list.
  // Under unifiedShare, still render Shared with you for Day-1 newcomers with 0 own chats (#8903).
  if (editable && (crew.projectId !== projectId || !crew.agents.length) && !hasDayOneSharedWithYou) return <><OwnTerminalAgents projectId={projectId} />{sharedRows}{beforeArchive}</>
  const teamRowFor = (agent: CrewAgentRow) => {
    const key = (agent.ownerId ? teammateKeys[agent.tabId] : undefined) || agent.key || ''
    if (agent.ownerId) return teamAgentFor(team?.agents, key)
    return !editable && teamState ? teamAgentForTab(teamState, key, agent.isDefault, true) : undefined
  }
  const agents = editable ? rawAgents : rawAgents.map(agent => {
    const teamRow = teamRowFor(agent)
    const share = !agent.ownerId ? agentTeamShareFromRow(teamRow) : undefined
    const setup = teamState ? agentSetupForTab(teamState, agent.key || '', agent.isDefault, !agent.ownerId) : undefined
    const teamActivity = teamRow?.activity === 'running' || teamRow?.activity === 'waiting' ? teamRow.activity : undefined
    const activity = agent.activity ?? teamActivity
    const teamShare = agent.teamShare ?? share
    const info = agent.info ?? (setup ? { name: agent.name, setup } : undefined)
    return { ...agent, activity, teamShare, info }
  })
  const ownAgents = agents.filter(agent => !agent.ownerId)
  // A teammate's agent with no tab open here still shows in its group, as in a project that is not open:
  // switching projects closes its tab, and it used to vanish into Closed agents.
  const ownClosed = closedSource.filter(agent => !agent.owner)
  const theirClosed = closedSource.filter(agent => agent.owner)
  const shown = ownAgents.filter(agent => !agent.sidebarHidden)
  // Keep the server order even when opening a hidden agent replaces its closed row with a live one.
  const hidden = [...ownAgents, ...ownClosed].filter(agent => agent.sidebarHidden)
    .sort((a, b) => (a.sidebarOrder ?? Infinity) - (b.sidebarOrder ?? Infinity))
  const closed = ownClosed.filter(agent => !agent.sidebarHidden)

  const edit = async (change: Parameters<ReturnType<typeof useAgentGroupsStore.getState>['edit']>[1]) => {
    setFailed('')
    try {
      await useAgentGroupsStore.getState().edit(projectId, change)
      if (change.group && (change.op === 'rename' || change.op === 'ungroup') && order.includes(sidebarGroupId(change.group))) {
        const old = sidebarGroupId(change.group)
        saveOrder(order.flatMap(id => id !== old ? [id] : change.op === 'rename' && change.name ? [sidebarGroupId(change.name.trim())] : []))
      }
      return ''
    }
    catch (cause) { const message = cause instanceof Error ? cause.message : 'Couldn’t save this group change. Try again.'; setFailed(message); return message }
  }
  const agentTree = buildAgentTree(shown)
  const { byKey, forks, roots, below, nestedParent } = agentTree
  const forkError = (cause: unknown, fallback: string) => (cause as { response?: { data?: { error?: string } } })?.response?.data?.error || fallback
  // Moving a fork out makes it an agent of its own; its agent can then no longer delete it (#3500). The server decides.
  const moveOut = async (agent: CrewAgentRow, parent: CrewAgentRow): Promise<boolean> => {
    const save = agent.actions?.forkParent
    if (!save || !agent.key || !parent.key) return false
    setForkFailed(null)
    try {
      await save('')
      return true
    } catch (cause) {
      setForkFailed({ message: forkError(cause, `Couldn’t move ${agent.name} out. It’s still under ${parent.name}.`), retry: () => { void moveOut(agent, parent) } })
      return false
    }
  }
  // #4152: check whether a dragged or selected chat can be nested under target (same project, owned, not the default agent, no loop).
  const canNestUnder = (fromKey: string, target: CrewAgentRow): { ok: boolean; reason?: string } => {
    const from = byKey.get(fromKey)
    if (!from || !target.key || from.key === target.key) return { ok: false }
    if (from.ownerId || target.ownerId) return { ok: false }
    if (from.isDefault || !from.actions?.forkParent) return { ok: false }
    if (from.actions.canParentUnder?.(target.key) === false) return { ok: false }
    if (nestedParent(from.key)?.key === target.key) return { ok: false }
    if (below(from).some(descendant => descendant.key === target.key)) return { ok: false, reason: 'Own sub-chat' }
    return { ok: true }
  }
  // #5816: moving an agent under another opens the explicit confirmation sheet with "Make worker" checked by default.
  const requestNestUnder = (agent: CrewAgentRow, target: CrewAgentRow) => {
    if (!agent.actions?.forkParent || !agent.key || !target.key) return
    const check = canNestUnder(agent.key, target)
    if (!check.ok) {
      if (check.reason) setForkFailed({ message: `${agent.name} can’t go under ${target.name} — it’s one of its own sub-chats.`, retry: () => { setForkFailed(null) } })
      return
    }
    setForkFailed(null)
    setMoveAgentDialog({ agent, target, makeWorker: true })
  }
  // A fork dragged out of its agent's list moves out first, then lands where it was dropped.
  const dropOut = async (key: string, then: () => unknown) => {
    const agent = byKey.get(key)
    const parent = nestedParent(key)
    if (agent && parent && !(await moveOut(agent, parent))) return
    await then()
  }
  const forkMenu = (agent: CrewAgentRow) => {
    const parent = nestedParent(agent.key)
    if (!parent || !agent.actions?.forkParent) return undefined
    return (done: () => void) => <div role="group" aria-label="Fork" className="mb-0.5 border-b border-border pb-0.5">
      <button type="button" role="menuitem" className={menuItem} onClick={() => { void moveOut(agent, parent); done() }}>Move out of {parent.name}</button>
      {agent.actions?.setWorker && <button type="button" role="menuitem" className={menuItem} title={agent.worker ? 'Its questions will come to you again' : `Its questions go to ${parent.name}, which asks you only when the decision is yours`}
        onClick={() => { void agent.actions?.setWorker?.(!agent.worker); done() }}><Cog aria-hidden="true" className="h-3.5 w-3.5 shrink-0" strokeWidth={1.75} />{agent.worker ? 'Stop being a worker' : `Make worker for ${parent.name}`}</button>}
    </div>
  }
  const teammates = agents.filter(agent => agent.ownerId && agent.key)
  const byAnyKey = new Map(agents.filter(agent => agent.key).map(agent => [agent.key!, agent]))
  const workerFor = (agent: { worker?: boolean; forkedFrom?: string }) =>
    agent.worker ? (agent.forkedFrom && (byKey.get(agent.forkedFrom)?.name || byAnyKey.get(agent.forkedFrom)?.name)) || 'its parent chat' : undefined
  const names = groupNames(groups)
  const groupOf = (agent: CrewAgentRow) => agent.key ? groups[agent.key] : undefined
  const canNestGroupUnder = (groupName: string, target: CrewAgentRow): NestCheck => {
    if (!target.key || target.ownerId) return { ok: false }
    const movableMembers = roots.filter(member => groupOf(member) === groupName && !member.isDefault && Boolean(member.key))
    if (movableMembers.length === 0) return { ok: false, reason: 'No movable chats' }
    const hasMovable = movableMembers.some(member => member.key !== target.key && !below(member).some(desc => desc.key === target.key))
    if (!hasMovable) {
      if (movableMembers.every(member => member.key === target.key)) return { ok: false }
      return { ok: false, reason: 'Own sub-chat' }
    }
    return { ok: true }
  }
  // #5917: dragging a sidebar group header onto an eligible agent opens the Move group under confirmation sheet.
  const requestNestGroupUnder = (groupName: string, target: CrewAgentRow) => {
    const check = canNestGroupUnder(groupName, target)
    if (!check.ok) {
      if (check.reason) {
        const why = check.reason === 'No movable chats' ? 'it has no movable chats.' : 'its chats can’t go under their own sub-chat.'
        setForkFailed({ message: `${groupName} can’t move under ${target.name} — ${why}`, retry: () => { setForkFailed(null) } })
      }
      return
    }
    setForkFailed(null)
    setMoveGroupDialog({ group: groupName, target, makeWorker: true })
  }
  const pairJoinForKey = (key?: string): 'live' | 'joined' | 'offline' | 'view' | undefined => {
    const row = teamAgentFor(team?.agents, key)
    if (!row || !pairedPeer(row)) return undefined
    if (unifiedShare && isPairExpired(pairExpiresAtFor(row), now)) return undefined
    if (row.can_pair_write) {
      const reach = row.id ? teamIndex.reachable.get(row.id) : undefined
      if (reach?.online === false) return 'offline'
      if (row.pair?.joined) return 'joined'
      return 'live'
    }
    return 'view'
  }
  const isBuilderReadRow = (key?: string, ownerId?: string, place?: string, rowCoOwnerRead?: boolean) =>
    isOnlineProjectBuilderRead({ view: team, projectId, key, ownerId, place, rowCoOwnerRead })
  // Your own agents show their one shared icon from the server's audience (#8197), not a separate pairing mark.
  // In a shared online project, another builder's direct project chat is readable view-only without Pair (#8491).
  const pairJoinFor = (agent: CrewAgentRow): 'live' | 'joined' | 'offline' | 'view' | undefined => {
    if (!agent.ownerId) return undefined
    const key = teammateKeys[agent.tabId] || agent.key
    return pairJoinForKey(key) ?? (isBuilderReadRow(key, agent.ownerId, agent.place, agent.coOwnerRead) ? 'view' : undefined)
  }
  const pairJoinForClosed = (agent: CrewClosedAgent): 'live' | 'joined' | 'offline' | 'view' | undefined =>
    pairJoinForKey(agent.key) ?? (isBuilderReadRow(agent.key, agent.ownerId, agent.place, agent.coOwnerRead) ? 'view' : undefined)
  // Explicitly shared teammate chats (Pair and View, #6037 / #7540) and online project builder chats (#8491) live
  // directly in the normal reorderable left menu so people can open, drag, reorder, or place them into any group (#6007).
  const existingSharedKeys = new Set<string>([
    ...teammates.map(agent => teammateKeys[agent.tabId] || agent.key || ''),
    // Only a grouped closed chat has its own rendered row. Otherwise keep the
    // live invitation below, even when the chat has never been opened here.
    ...theirClosed.filter(agent => groups[agent.key] && pairJoinForClosed(agent)).map(agent => agent.key),
    ...agents.filter(agent => Boolean(agent.forkedFrom && agent.ownerId)).map(agent => agent.key || ''),
  ].filter(Boolean))
  // Match listed rows to Team agents the same way their Pair marks do: a teammate tab's key is the Team key under this
  // project (`<project>:team:<key>`), so an exact key check listed the same paired chat twice (#7839).
  const listedTeamAgents = new Set([...existingSharedKeys].map(key => teamAgentFor(team?.agents, key)?.id).filter(Boolean))
  const invitedSharedRows: CrewAgentRow[] = teamIndex.paired
    .filter(item => {
      if (unifiedShare && isPairExpired(pairExpiresAtFor(item), now)) return false
      const targetKey = item.watch_key || item.key
      return !(item.id && listedTeamAgents.has(item.id)) && !existingSharedKeys.has(targetKey) && !existingSharedKeys.has(item.key)
    })
    .map(item => {
      const targetKey = item.watch_key || item.key
      const person = team?.people?.find(p => p.user_id === item.owner_id)
      return {
        tabId: `team-shared:${item.id || targetKey}`,
        key: targetKey,
        name: item.name,
        isDefault: false,
        ownerId: item.owner_id,
        owner: ownerShortName(person?.name || item.owner_name || 'Teammate'),
        activity: item.activity === 'running' ? 'running' : undefined,
        onOpen: () => { openTeammateAgent(projectId, targetKey, item.owner_id); closeDrawer() },
      }
    })
  const closedBuilderRows: CrewAgentRow[] = theirClosed
    .filter(agent => !groups[agent.key] && !existingSharedKeys.has(agent.key) && !pairJoinForKey(agent.key) && isBuilderReadRow(agent.key, agent.ownerId, agent.place, agent.coOwnerRead))
    .map(agent => ({
      tabId: `builder-closed:${agent.key}`,
      key: agent.key,
      name: agent.name,
      isDefault: false,
      ownerId: agent.ownerId,
      owner: agent.owner,
      place: agent.place,
      coOwnerRead: agent.coOwnerRead,
      onOpen: () => { void agent.open(); closeDrawer(); onClosedOpened?.() },
    }))
  const pairedTeammates = [...teammates.filter(agent => Boolean(pairJoinFor(agent))), ...invitedSharedRows, ...closedBuilderRows].map((agent): CrewAgentRow => {
    const row = teamRowFor(agent)
    if (row?.online_project) return { ...agent, place: 'server' }
    return row?.place === 'mac' ? { ...agent, place: 'mac' } : agent
  })
  const pairedTheirClosed = theirClosed.filter(agent => Boolean(pairJoinForClosed(agent)))
  const ungroupedPairTeammates = unifiedShare ? [] : pairedTeammates.filter(agent => !groupOf(agent))
  // Under unifiedShare (#8903), full-chat shares and pinned Ask-only agents live in a dedicated
  // Shared with you subsection separated from My chats, with strict dedup against full-chat rows.
  const fullChatDedupeIds = new Set<string>()
  if (unifiedShare) {
    for (const agent of pairedTeammates) {
      const row = teamRowFor(agent)
      if (agent.key) fullChatDedupeIds.add(agent.key)
      if (row?.id) fullChatDedupeIds.add(row.id)
      if (row?.address) fullChatDedupeIds.add(row.address)
      if (row?.key) fullChatDedupeIds.add(row.key)
      if (row?.watch_key) fullChatDedupeIds.add(row.watch_key)
    }
    for (const agent of pairedTheirClosed) {
      const row = teamAgentFor(team?.agents, agent.key)
      fullChatDedupeIds.add(agent.key)
      if (row?.id) fullChatDedupeIds.add(row.id)
      if (row?.address) fullChatDedupeIds.add(row.address)
    }
    for (const item of teamIndex.paired) {
      if (isPairExpired(pairExpiresAtFor(item), now)) continue
      if (item.id) fullChatDedupeIds.add(item.id)
      if (item.address) fullChatDedupeIds.add(item.address)
      if (item.key) fullChatDedupeIds.add(item.key)
      if (item.watch_key) fullChatDedupeIds.add(item.watch_key)
    }
  }
  const liveAskableIds = new Set<string>()
  if (unifiedShare && team && !teamState?.error) {
    for (const item of team.agents || []) {
      if (item.mine || !item.id || teamIndex.reachable.get(item.id)?.worker || !item.can_message || !item.address) continue
      if (!item.shared && !item.chat_private_line) continue
      liveAskableIds.add(item.id)
      liveAskableIds.add(item.address)
    }
  }
  const visiblePinnedAsk = unifiedShare
    ? pinnedAskAgents.filter(pin =>
        !fullChatDedupeIds.has(pin.id) &&
        !fullChatDedupeIds.has(pin.address) &&
        (!team || Boolean(teamState?.error) || pin.source === 'org' || liveAskableIds.has(pin.id)),
      )
    : []
  const sharedFullChats = unifiedShare ? pairedTeammates : []
  const sharedClosedFullChats = unifiedShare
    ? pairedTheirClosed.filter(agent => !pairedTeammates.some(liveRow => liveRow.key === agent.key))
    : []
  const sharedWithYouCount = sharedFullChats.length + sharedClosedFullChats.length + visiblePinnedAsk.length
  const hasSharedWithYou = unifiedShare && sharedWithYouCount > 0
  const ownerAvatarFor = (ownerId?: string, teamRow?: ReturnType<typeof teamRowFor>): (AvatarFields & { connection?: string }) | undefined => {
    const person = ownerId ? team?.people?.find(p => p.user_id === ownerId) : undefined
    const avatarUrl = person?.avatar_url || teamRow?.avatar_url
    const avatarColor = person?.avatar_color || teamRow?.avatar_color
    const avatarIcon = person?.avatar_icon || teamRow?.avatar_icon
    const conn = teamState?.target?.connection || connectionId
    if (!avatarUrl && !avatarColor && !avatarIcon && !conn) return undefined
    return { avatar_url: avatarUrl, avatar_color: avatarColor, avatar_icon: avatarIcon, connection: conn }
  }
  // Linked chats and local chats have separate tab orders. Even without a group,
  // their combined list needs the sidebar order, not a cross-project tab move (#8418).
  const linked = (agent: CrewAgentRow) => local && (agent.place === 'server' || agent.place === 'ssh' || agent.place === 'laptop')
  const hasLinked = roots.some(linked)
  const topDragKey = (agent: CrewAgentRow) => agent.actions?.orderKey || (agent.ownerId || linked(agent) ? agent.key : undefined)
  const grouped = new Set(Object.keys(groups))
  const mixed = hasLinked || names.length > 0 || ungroupedPairTeammates.length > 0
  const rootId = (agent: CrewAgentRow) => agent.key ? sidebarAgentId(agent.key) : `tab:${agent.tabId}`
  const topAgents = [...roots.filter(agent => !groupOf(agent)), ...ungroupedPairTeammates]
  const top = sidebarRowsInOrder<string | CrewAgentRow>([
    ...names.map(name => ({ id: sidebarGroupId(name), value: name })),
    ...topAgents.map(agent => ({ id: rootId(agent), value: agent })),
  ], mixed ? order : [])
  const topIds = top.map(item => item.id)
  const clearDrag = () => { setDragging(null); setDraggingGroup(null); setDropOn(''); setTopDrop(null) }
  const draggedAgent = dragging ? (byKey.get(dragging) || pairedTeammates.find(agent => topDragKey(agent) === dragging)) : undefined
  const draggedNestedParent = dragging ? nestedParent(dragging) : undefined
  const draggedCanLeaveParent = !draggedNestedParent || Boolean(draggedAgent?.actions?.forkParent)
  const canDragToTop = Boolean(draggingGroup) || Boolean(draggedAgent && draggedCanLeaveParent)
  const draggedTopId = draggingGroup !== null ? sidebarGroupId(draggingGroup) : draggedAgent ? rootId(draggedAgent) : null
  const draggedTopInList = draggedTopId && topIds.includes(draggedTopId) ? draggedTopId : null
  const promotingToTop = Boolean(dragging && (draggedNestedParent || (draggedAgent && groupOf(draggedAgent))))
  const reorderTop = (id: string, before: string | null, visible = topIds) => {
    const saved = saveOrder(moveSidebarRow(order, visible, id, before))
    console.info('[CREW_PLACE] event=sidebar_reorder', { project: projectId, linked: hasLinked, saved, ...(!saved && { reason: 'order_not_saved' }) })
    if (!saved) setFailed('Couldn’t save this sidebar order. Try again.')
    else setFailed('')
  }
  const moveTop = (id: string, direction: -1 | 1) => {
    const index = topIds.indexOf(id)
    if (index < 0 || !topIds[index + direction]) return
    reorderTop(id, topIds[index + (direction === -1 ? -1 : 2)] ?? null)
  }
  // A slot immediately before or after an item already at top level is a no-op (#6915).
  const isNoopTopSlot = (beforeId: string | null): boolean => {
    if (!draggedTopInList) return false
    if (beforeId === draggedTopInList) return true
    const idx = topIds.indexOf(draggedTopInList)
    if (idx < 0) return false
    return (topIds[idx + 1] ?? null) === beforeId
  }
  const canDropAtTopSlot = (beforeId: string | null): boolean => {
    if (!canDragToTop || isNoopTopSlot(beforeId)) return false
    if (mixed) return true
    if (draggingGroup !== null) return false
    if (beforeId !== null) {
      const idx = topIds.indexOf(beforeId)
      if (idx < 0) return false
      const target = top[idx]?.value
      const prev = idx > 0 ? top[idx - 1]?.value : undefined
      return Boolean(
        (typeof target !== 'string' && target?.actions?.dropHere) ||
        (typeof prev !== 'string' && prev?.actions?.dropHere),
      )
    }
    const last = top[top.length - 1]?.value
    return Boolean(typeof last !== 'string' && last?.actions?.dropHere)
  }
  const placeNonMixedAtTop = (fromKey: string, beforeId: string | null) => {
    if (beforeId !== null) {
      const idx = topIds.indexOf(beforeId)
      if (idx < 0) return
      const target = top[idx]?.value
      if (typeof target !== 'string' && target?.actions?.dropHere) {
        if (target.key !== fromKey) target.actions.dropHere(fromKey)
        return
      }
      const prev = idx > 0 ? top[idx - 1]?.value : undefined
      if (typeof prev !== 'string' && prev?.actions?.dropHere && prev.key !== fromKey) {
        prev.actions.dropHere(fromKey, 'after')
      }
      return
    }
    const last = top[top.length - 1]?.value
    if (typeof last !== 'string' && last?.actions?.dropHere && last.key !== fromKey) {
      last.actions.dropHere(fromKey, 'after')
    }
  }
  // One-step top-level placement: reorders top items, ungroups grouped chats, and promotes sub-chats directly into the chosen slot (#6915).
  const dropAtTop = (beforeId: string | null) => {
    const activeGroup = draggingGroup
    const activeKey = dragging
    const source = draggedAgent
    const sourceId = draggedTopId
    const allowed = canDropAtTopSlot(beforeId)
    clearDrag()
    if (!allowed) return
    if (activeGroup !== null && sourceId) {
      reorderTop(sourceId, beforeId)
      return
    }
    if (!activeKey || !source || !sourceId) return
    const run = async () => {
      const parent = nestedParent(activeKey)
      if (parent && !(await moveOut(source, parent))) return
      const currentGroup = groupOf(source)
      const leavingLastGroupMember = Boolean(
        currentGroup &&
        !hasLinked && names.length === 1 &&
        ungroupedPairTeammates.length === 0 &&
        roots.filter(agent => groupOf(agent) === currentGroup).length + pairedTeammates.filter(agent => groupOf(agent) === currentGroup).length <= 1,
      )
      if (currentGroup && source.key) {
        const error = await edit({ op: 'move', key: source.key, group: '' })
        if (error) return
      }
      if (mixed) {
        const visible = topIds.includes(sourceId) ? topIds : [...topIds, sourceId]
        reorderTop(sourceId, beforeId, visible)
        if (leavingLastGroupMember) placeNonMixedAtTop(activeKey, beforeId)
        return
      }
      placeNonMixedAtTop(activeKey, beforeId)
    }
    void run()
  }

  const status = (agent: CrewAgentRow) => teamRowFor(agent)?.status_label || ''
  const teamProviderFor = (agent: CrewAgentRow): string | undefined => {
    if (!agent.ownerId) return undefined
    const row = teamRowFor(agent)
    if (!row) return undefined
    const reach = row.id ? teamIndex.reachable.get(row.id) : undefined
    return reach?.cli || reach?.engine || row.cli || row.engine || undefined
  }
  const moveMenu = (agent: CrewAgentRow) => {
    if (!agent.key) return undefined
    const current = groupOf(agent)
    if (agent.ownerId && names.length === 0 && !current) return undefined
    return (done: () => void) => <div role="group" aria-label="Move to group" className="mb-0.5 border-b border-border pb-0.5">
      <p className="px-2 pt-1 text-[11px] text-muted-foreground">Move to group</p>
      {names.filter(name => name !== current).map(name => <button key={name} type="button" role="menuitem" className={menuItem} onClick={() => { void edit({ op: 'move', key: agent.key, group: name }); done() }}>{name}</button>)}
      {!agent.ownerId && <button type="button" role="menuitem" className={menuItem} onClick={() => { setNaming({ kind: 'new', key: agent.key, draft: '', error: '' }); done() }}>New group…</button>}
      {current && <button type="button" role="menuitem" className={menuItem} onClick={() => { void edit({ op: 'move', key: agent.key, group: '' }); done() }}>Take out of {current}</button>}
    </div>
  }
  // Provide Move up/down for mixed top-level rows, and clean in-group / sibling reorder for non-top rows (#6915).
  const dropTarget = (agent: CrewAgentRow, inGroupName?: string): CrewAgentRow => {
    const id = rootId(agent)
    const position = mixed && topDragKey(agent) ? topIds.indexOf(id) : -1
    const moves = position < 0 ? {} : {
      orderKey: topDragKey(agent),
      moveUp: position > 0 ? () => moveTop(id, -1) : undefined,
      moveDown: position + 1 < top.length ? () => moveTop(id, 1) : undefined,
    }
    const reorder = agent.actions?.dropHere
    if (!reorder && position < 0) return agent
    return { ...agent, actions: { ...agent.actions, ...moves, dropHere: (from, placement) => {
      if (!reorder) return
      const callReorder = () => {
        if (placement === 'after') reorder(from, 'after')
        else reorder(from)
      }
      const source = byKey.get(from) || pairedTeammates.find(candidate => topDragKey(candidate) === from)
      const parent = nestedParent(from)
      const sameSiblingParent = Boolean(parent && nestedParent(agent.key)?.key === parent.key)
      if (inGroupName) {
        const moveIntoGroupAndPlace = async () => {
          if (parent && source && !(await moveOut(source, parent))) return
          if (source?.key && groupOf(source) !== inGroupName) {
            const error = await edit({ op: 'move', key: source.key, group: inGroupName })
            if (error) return
          }
          callReorder()
        }
        void moveIntoGroupAndPlace()
        return
      }
      if (!parent || parent.key === agent.key || sameSiblingParent) { callReorder(); return }
      void dropOut(from, callReorder)
    } } }
  }
  const pendingDraftsFor = (agent: CrewAgentRow): SessionPendingDrafts | undefined => {
    if (agent.ownerId || !local) return undefined
    const sid = tabSessions[agent.tabId] || agent.sessionId
    return sid ? pendingDraftsBySession.get(sid) : undefined
  }
  const watchesFor = (agent: CrewAgentRow): SessionActiveWatches | undefined => {
    if (agent.ownerId || !local) return undefined
    const sid = tabSessions[agent.tabId] || agent.sessionId
    if (sid && activeWatches.bySession.has(sid)) return activeWatches.bySession.get(sid)
    if (agent.key && activeWatches.byChatKey.has(agent.key)) return activeWatches.byChatKey.get(agent.key)
    const chatId = agent.key?.includes(':chat:') ? agent.key.slice(agent.key.lastIndexOf(':chat:') + 6) : undefined
    if (chatId && activeWatches.byChatId.has(chatId)) return activeWatches.byChatId.get(chatId)
    return undefined
  }
  const row = (agent: CrewAgentRow, isRoot: boolean, nested = false, containsActive = false, trailing?: ReactNode, hasExpandedChildren = false) => {
    const nestTargets = editable && !agent.ownerId && !agent.isDefault && agent.key && agent.actions?.forkParent
      ? shown.filter(candidate => canNestUnder(agent.key!, candidate).ok)
      : undefined
    const inGroupName = isRoot ? groupOf(agent) : undefined
    const isTopRow = isRoot && !inGroupName
    const topIndex = isTopRow ? topIds.indexOf(rootId(agent)) : -1
    const topBeforeId = topIndex >= 0 ? topIds[topIndex] : null
    const topAfterId = topIndex >= 0 ? (topIds[topIndex + 1] ?? null) : null
    const topDropSlot: TopDropSlot | undefined = editable && isTopRow && topIndex >= 0 ? {
      beforeId: topBeforeId,
      afterId: topAfterId,
      canBefore: canDropAtTopSlot(topBeforeId),
      canAfter: !hasExpandedChildren && canDropAtTopSlot(topAfterId),
      ignoreNoopBefore: isNoopTopSlot(topBeforeId),
      ignoreNoopAfter: !hasExpandedChildren && isNoopTopSlot(topAfterId),
    } : undefined
    let localReorder: LocalReorderSlot | undefined
    if (editable && !isTopRow && dragging && dragging !== (agent.key || topDragKey(agent)) && agent.actions?.dropHere) {
      if (inGroupName && draggedCanLeaveParent) {
        const members = roots.filter(member => groupOf(member) === inGroupName)
        const targetIdx = members.findIndex(member => member.key === agent.key)
        const draggedIdx = !draggedNestedParent && draggedAgent && groupOf(draggedAgent) === inGroupName
          ? members.findIndex(member => member.key === draggedAgent.key)
          : -1
        const noopBefore = draggedIdx >= 0 && targetIdx === draggedIdx + 1
        const noopAfter = draggedIdx >= 0 && targetIdx === draggedIdx - 1
        localReorder = {
          canBefore: !noopBefore,
          canAfter: !hasExpandedChildren && !noopAfter,
          ignoreNoopBefore: noopBefore,
          ignoreNoopAfter: !hasExpandedChildren && noopAfter,
          indented: true,
        }
      } else if (nested) {
        const myParent = nestedParent(agent.key)
        if (myParent && draggedNestedParent?.key === myParent.key) {
          const siblings = forks.get(myParent.key || '') || []
          const targetIdx = siblings.findIndex(child => child.key === agent.key)
          const draggedIdx = siblings.findIndex(child => child.key === draggedAgent?.key)
          const noopBefore = draggedIdx >= 0 && targetIdx === draggedIdx + 1
          const noopAfter = draggedIdx >= 0 && targetIdx === draggedIdx - 1
          localReorder = {
            canBefore: !noopBefore,
            canAfter: !hasExpandedChildren && !noopAfter,
            ignoreNoopBefore: noopBefore,
            ignoreNoopAfter: !hasExpandedChildren && noopAfter,
            indented: true,
          }
        }
      }
    }
    const agentTeamRow = agent.ownerId ? teamRowFor(agent) : undefined
    return <AgentRow key={agent.tabId} projectId={projectId} editable={editable} agent={editable ? dropTarget(agent, inGroupName) : agent} workerFor={workerFor(agent)} status={status(agent)} pairJoin={pairJoinFor(agent)} teamProvider={teamProviderFor(agent)} watches={watchesFor(agent)} pendingDrafts={pendingDraftsFor(agent)} active={isAgentActive(agent)} containsActive={containsActive} nested={nested} trailing={trailing}
      dragging={editable ? dragging : null} onDrag={key => { setDragging(key); setDropOn(''); setTopDrop(null) }}
      draggingGroup={editable ? draggingGroup : null} onDragGroupEnd={clearDrag}
      topDropSlot={topDropSlot}
      localReorder={localReorder}
      onTopDropChange={next => setTopDrop(current => (current === null && next === null) || (current !== null && next !== null && current.before === next.before) ? current : next)}
      onDropAtTop={dropAtTop}
      popup={popup} reordering={editable && reordering}
      person={agent.ownerId ? (agent.owner || 'Teammate') : undefined}
      personAvatar={unifiedShare && agent.ownerId ? ownerAvatarFor(agent.ownerId, agentTeamRow) : undefined}
      unifiedShare={unifiedShare && Boolean(agent.ownerId)}
      pairExpiresAt={unifiedShare && agent.ownerId ? pairExpiresAtFor(agentTeamRow) : undefined}
      groupMenu={editable && !(unifiedShare && agent.ownerId) ? (isRoot ? moveMenu(agent) : forkMenu(agent)) : undefined}
      canNest={editable && agent.key ? fromKey => canNestUnder(fromKey, agent) : undefined}
      onNest={editable && agent.key ? fromKey => { const source = byKey.get(fromKey); if (source) requestNestUnder(source, agent) } : undefined}
      canNestGroup={editable && agent.key ? groupName => canNestGroupUnder(groupName, agent) : undefined}
      onNestGroup={editable && agent.key ? groupName => { requestNestGroupUnder(groupName, agent) } : undefined}
      nestTargets={nestTargets}
      onNestUnder={editable ? target => { requestNestUnder(agent, target) } : undefined}
      markUnread={markUnread}
      onSelect={tabId => {
        closeTerminalConversation()
        closeSidebarToolTab()
        if (useProjectDashboardPage.getState().page) useProjectDashboardPage.getState().close()
        if (useProjectWorkflowPage.getState().page) useProjectWorkflowPage.getState().close()
        if (agent.onOpen) agent.onOpen()
        else if (agent.ownerId && agent.key) {
          openTeammateAgent(projectId, agent.key, agent.ownerId)
          closeDrawer()
        } else {
          const select = onSelect || openAgent
          select(tabId)
        }
      }} />
  }
  const tree = (agent: CrewAgentRow) => <SidebarAgentTree key={agent.tabId} projectId={projectId}
    root={agent} model={agentTree} isFolded={isFolded} toggleFold={toggleFold}
    isActive={isSelectedProject && activeTab.tabId ? isAgentActive : undefined}
    pendingDraftsFor={pendingDraftsFor} row={row} />
  const toolRow = (tab: SidebarToolTab) => <SidebarToolTabRow
    key={tab.id} tab={tab} active={shownToolTab?.id === tab.id} groupNamesList={names} popup={popup}
    unavailableReason={unavailableReasonForPin(tab)}
    onOpen={() => useSidebarToolTabsStore.getState().openTab(projectId, tab.id)}
    onRename={name => useSidebarToolTabsStore.getState().renameTab(tab.projectId, tab.id, name)}
    onMove={group => useSidebarToolTabsStore.getState().moveTabToGroup(tab.projectId, tab.id, group)}
    onUnpin={() => useSidebarToolTabsStore.getState().removeTab(tab.projectId, tab.id)}
    onMoveRight={() => window.dispatchEvent(new CustomEvent('agentworks:move-tool-tab-to-right', {
      detail: { projectId: tab.projectId, tabId: tab.id, kind: tab.kind },
    }))} />
  const dropZone = (id: string, drop: (key: string) => void) => ({
    onDragOver: (event: DragEvent) => { if (!dragging) return; event.preventDefault(); event.dataTransfer.dropEffect = 'move'; setTopDrop(null); setDropOn(id) },
    onDragLeave: () => setDropOn(current => current === id ? '' : current),
    onDrop: (event: DragEvent) => { event.preventDefault(); const key = dragging; clearDrag(); if (key) drop(key) },
  })
  const between = (before: string | null, roomy = false) => {
    if (!canDropAtTopSlot(before)) return null
    const active = topDrop !== null && topDrop.before === before
    // Zero-height overlay so appearing on dragstart never shifts rows below out from under the cursor (#4152).
    // Invisible until hovered so dragstart stays calm, while bridging row/group margins with one unified indicator (#6915).
    return <div className="relative !mt-0 h-0">
      <div data-sidebar-drop-before={before ?? ''} title={promotingToTop ? 'Drop here to move to top level' : 'Drop here to reorder'}
        className={`absolute inset-x-0 z-20 ${roomy ? '-top-1.5 h-3' : '-top-1 h-2'}`}
        onDragOver={event => {
          event.preventDefault()
          event.dataTransfer.dropEffect = 'move'
          setDropOn('')
          setTopDrop(current => current?.before === before ? current : { before })
        }}
        onDrop={event => {
          event.preventDefault()
          event.stopPropagation()
          dropAtTop(before)
        }} />
      {active && <DropInsertionLine edge="seam" label={promotingToTop ? 'Top level' : undefined} />}
    </div>
  }
  const nameBox = (label: string, save: (name: string) => Promise<string>) => naming && <div className="px-1 py-0.5">
    <input autoFocus aria-label={label} value={naming.draft} placeholder="Group name" className={nameInput}
      onChange={event => setNaming({ ...naming, draft: event.target.value, error: '' })}
      onKeyDown={async event => {
        if (event.key === 'Escape') { event.stopPropagation(); setNaming(null) }
        if (event.key === 'Enter') {
          const error = await save(naming.draft)
          if (error) setNaming(current => current && { ...current, error }); else setNaming(null)
        }
      }} onBlur={() => setNaming(current => current?.error ? current : null)} />
    {naming.error && <p role="alert" className="px-1 pt-0.5 text-[11px] text-destructive">{naming.error}</p>}
  </div>
  const groupBlock = (name: string) => {
    const foldKey = `group:${name}`
    const folded = isFolded(foldKey)
    const members = roots.filter(agent => groupOf(agent) === name)
    const theirs = unifiedShare ? [] : pairedTeammates.filter(agent => groupOf(agent) === name)
    const theirsClosed = unifiedShare ? [] : pairedTheirClosed.filter(agent => groups[agent.key] === name)
    const inside = [...members.flatMap(agent => [agent, ...below(agent)]), ...theirs]
    const count = members.length + theirs.length + theirsClosed.length
    const renaming = naming?.kind === 'rename' && naming.group === name
    const groupIndex = topIds.indexOf(foldKey)
    const afterGroupBeforeId = groupIndex >= 0 ? (topIds[groupIndex + 1] ?? null) : null
    const canGroupBefore = groupIndex >= 0 && canDropAtTopSlot(foldKey)
    const canGroupAfter = folded && groupIndex >= 0 && canDropAtTopSlot(afterGroupBeforeId)
    const canDropIntoGroup = Boolean(dragging && draggedAgent && draggedCanLeaveParent && (groupOf(draggedAgent) !== name || Boolean(draggedNestedParent)))
    const groupHeaderMode = (event: DragEvent<HTMLDivElement>): 'before' | 'after' | 'into' | null => {
      if (draggingGroup === name) return null
      const rect = event.currentTarget.getBoundingClientRect()
      if (draggingGroup !== null) {
        if (rect.height > 0) {
          const ratio = (event.clientY - rect.top) / rect.height
          if (ratio < 0.5 && canGroupBefore) return 'before'
          if (ratio >= 0.5 && canGroupAfter) return 'after'
        }
        return canGroupBefore ? 'before' : canGroupAfter ? 'after' : null
      }
      if (!dragging) return null
      if (rect.height > 0) {
        const ratio = (event.clientY - rect.top) / rect.height
        if (ratio < 0.3 && canGroupBefore) return 'before'
        if (folded && ratio > 0.75 && canGroupAfter) return 'after'
      }
      return canDropIntoGroup ? 'into' : null
    }
    const canInteractGroupHeader = Boolean(dragging || (draggingGroup && draggingGroup !== name))
    return <div key={name} role="group" aria-label={`Group ${name}`} className="mb-2 mt-1 first:mt-0 last:mb-0">
      {editable && renaming ? nameBox(`New name for ${name}`, draft => edit({ op: 'rename', group: name, name: draft }))
        : editable ? <div data-sidebar-group-header={name} draggable onDragStart={event => {
          event.dataTransfer.setData('text/plain', name); event.dataTransfer.effectAllowed = 'move'
          setDragging(null); setDraggingGroup(name); setDropOn(''); setTopDrop(null); setGroupMenu('')
        }} onDragEnd={clearDrag}
          onDragOver={canInteractGroupHeader ? event => {
            const mode = groupHeaderMode(event)
            if (!mode) {
              setDropOn(current => current === foldKey ? '' : current)
              setTopDrop(null)
              return
            }
            event.preventDefault()
            event.dataTransfer.dropEffect = 'move'
            if (mode === 'before') {
              setDropOn('')
              setTopDrop(current => current?.before === foldKey ? current : { before: foldKey })
            } else if (mode === 'after') {
              setDropOn('')
              setTopDrop(current => current?.before === afterGroupBeforeId ? current : { before: afterGroupBeforeId })
            } else {
              setTopDrop(null)
              setDropOn(foldKey)
            }
          } : undefined}
          onDragLeave={event => { if (!event.currentTarget.contains(event.relatedTarget as Node | null)) setDropOn(current => current === foldKey ? '' : current) }}
          onDrop={canInteractGroupHeader ? event => {
            event.preventDefault()
            event.stopPropagation()
            const mode = groupHeaderMode(event)
            if (mode === 'before') { dropAtTop(foldKey); return }
            if (mode === 'after') { dropAtTop(afterGroupBeforeId); return }
            const key = dragging
            clearDrag()
            if (mode === 'into' && key) void dropOut(key, () => edit({ op: 'move', key, group: name }))
          } : undefined}
          className={`group relative flex min-w-0 items-center rounded-md transition-opacity ${draggingGroup === name ? 'opacity-40' : ''} ${dropOn === foldKey ? 'bg-primary/10 ring-1 ring-primary' : ''}`}>
          <button type="button" aria-expanded={!folded} onClick={() => toggleFold(foldKey)} className={sidebarGroupHeaderClass}>
            {/* A group is a heading inside its project: small grey capitals, never bold like the project name (#3369). */}
            <span className="min-w-0 truncate">{name}</span>
            <span className="shrink-0 font-normal tracking-normal">{count}</span>
            <span className="flex-1" />
            {folded && <FoldedMarks projectId={projectId} agents={inside} pendingDraftsFor={pendingDraftsFor} />}
            {foldArrow(!folded)}
          </button>
          {dropOn === foldKey && <span className="pointer-events-none absolute right-1.5 top-1/2 -translate-y-1/2 rounded-full bg-primary px-1.5 py-0.5 text-[10px] font-semibold leading-none text-primary-foreground">Move here</span>}
          <button type="button" aria-label={`More for group ${name}`} aria-expanded={groupMenu === name} onClick={() => { setGroupMenu(current => current === name ? '' : name); setGroupPickingTarget('') }}
            className={`absolute right-1 top-1/2 h-6 w-6 -translate-y-1/2 place-items-center rounded text-muted-foreground hover:bg-muted hover:text-foreground max-md:h-9 max-md:w-9 ${groupMenu === name ? 'grid' : 'hidden group-hover:grid group-focus-within:grid max-md:grid [@media(hover:none)]:grid'}`}>
            <MoreHorizontal aria-hidden="true" className="h-3.5 w-3.5" />
          </button>
          {groupMenu === name && (() => {
            const movableMembers = members.filter(member => !member.isDefault && Boolean(member.key))
            const moveTargets = movableMembers.length > 0
              ? agents.filter(candidate => !candidate.ownerId && Boolean(candidate.key)
                && movableMembers.some(member => member.key !== candidate.key && !below(member).some(desc => desc.key === candidate.key)))
              : []
            return <div role="menu" aria-label={`Group ${name} actions`} className="absolute right-0 top-full z-50 mt-1 w-52 space-y-0.5 rounded-xl border border-border bg-popover p-1 shadow-lg">
              {groupPickingTarget === name && moveTargets.length > 0 ? <div role="group" aria-label={`Move ${name} under`}>
                <p className="px-2 pt-1 text-[11px] text-muted-foreground">Move all under…</p>
                <div className="max-h-52 overflow-y-auto">
                  {moveTargets.map(target => <button key={target.tabId} type="button" role="menuitem" className={menuItem} onClick={() => { setGroupMenu(''); setGroupPickingTarget(''); setMoveGroupDialog({ group: name, target, makeWorker: true }) }}>
                    <span className="min-w-0 flex-1 truncate">{target.name}</span>
                  </button>)}
                </div>
                <div className="mt-0.5 border-t border-border pt-0.5">
                  <button type="button" role="menuitem" className={menuItem} onClick={() => setGroupPickingTarget('')}>← Back</button>
                </div>
              </div> : <>
                {topIds.indexOf(foldKey) > 0 && <button type="button" role="menuitem" className={menuItem} onClick={() => { moveTop(foldKey, -1); setGroupMenu('') }}>Move up</button>}
                {topIds.indexOf(foldKey) < topIds.length - 1 && <button type="button" role="menuitem" className={menuItem} onClick={() => { moveTop(foldKey, 1); setGroupMenu('') }}>Move down</button>}
                <button type="button" role="menuitem" className={menuItem} onClick={() => { setNaming({ kind: 'rename', group: name, draft: name, error: '' }); setGroupMenu('') }}>Rename</button>
                {moveTargets.length > 0 && <button type="button" role="menuitem" className={`${menuItem} justify-between`} onClick={() => setGroupPickingTarget(name)}>
                  <span>Move all under…</span><ChevronRight aria-hidden="true" className="h-3 w-3 shrink-0 text-muted-foreground" />
                </button>}
                <button type="button" role="menuitem" className={`${menuItem} text-destructive`} onClick={() => { void edit({ op: 'ungroup', group: name }); setGroupMenu('') }}>Ungroup</button>
              </>}
            </div>
          })()}
        </div>
        : <button type="button" aria-expanded={!folded} onClick={() => toggleFold(foldKey)} className={sidebarGroupHeaderClass}>
          <span className="min-w-0 truncate">{name}</span>
          <span className="shrink-0 font-normal tracking-normal">{count}</span>
          <span className="flex-1" />
          {folded && <FoldedMarks projectId={projectId} agents={inside} pendingDraftsFor={pendingDraftsFor} />}
          {foldArrow(!folded)}
        </button>}
      {!folded && <div role="list" aria-label={name} className="pl-2.5">
        {toolTabs.filter(tab => tab.group === name).map(toolRow)}
        {members.map(agent => tree(agent))}
        {theirs.map(agent => <div key={agent.tabId}>{row(agent, true)}</div>)}
        {theirsClosed.map(closedRow)}
        {!count && toolTabs.every(tab => tab.group !== name) && <p className="px-2 py-1 text-[11px] text-muted-foreground">{editable ? 'Drag an agent here.' : 'Open the project to add agents here.'}</p>}
      </div>}
    </div>
  }
  const draggedGrouped = dragging ? grouped.has(dragging) : false
  const draggedParent = dragging && byKey.get(dragging)?.actions?.forkParent ? nestedParent(dragging) : undefined
  return <div ref={listRef} role="list" aria-label="Agents" className={popup ? 'space-y-0.5 pb-1' : sidebarAgentListClass}
    onDragLeave={event => { if (!listRef.current?.contains(event.relatedTarget as Node | null)) { setTopDrop(null); setDropOn('') } }}>
    {editable && naming?.kind === 'new' && nameBox('New group name', draft => edit({ op: 'new', key: naming.key, name: draft }))}
    {loaded?.error ? <span className="px-2 text-xs text-muted-foreground">Could not load agents</span> : <>
      {hasSharedWithYou && (top.length > 0 || toolTabs.length > 0) && (
        <div data-testid="sidebar-my-chats-heading" className="px-2 pb-0.5 pt-1 text-[10px] font-semibold uppercase tracking-wide text-muted-foreground">My chats</div>
      )}
      {toolTabs.filter(tab => !tab.group || !names.includes(tab.group)).map(toolRow)}
      {top.map(({ id, value }, index) => {
        const prevIsGroup = index > 0 && typeof top[index - 1]?.value === 'string'
        const isGroup = typeof value === 'string'
        return <Fragment key={id}>{editable && between(id, isGroup || prevIsGroup)}{isGroup ? groupBlock(value) : tree(value)}</Fragment>
      })}
      {editable && between(null, true)}
    </>}
    {hasSharedWithYou && (
      <div role="group" aria-label="Shared with you" data-testid="sidebar-shared-with-you" className="mt-2 space-y-0.5 border-t border-border/50 pt-1.5">
        <div className="flex items-center justify-between px-2 pb-0.5 text-[10px] font-semibold uppercase tracking-wide text-muted-foreground">
          <span>Shared with you</span>
          <span className="font-normal tabular-nums">{sharedWithYouCount}</span>
        </div>
        {sharedFullChats.map(agent => <div key={agent.tabId}>{row(agent, false)}</div>)}
        {sharedClosedFullChats.map(closedRow)}
        {visiblePinnedAsk.map(pin => {
          const active = isDirectAskAgentShown(shownTerminal, pin.id)
          const ownerLabel = pin.ownerName || 'Teammate'
          const pinTarget = teamState?.target || { project: pin.projectId || projectId, connection: pin.connection || connectionId }
          return <div key={`pin:${pin.id}`} data-testid="sidebar-pinned-ask" data-id={pin.id} className={`group relative flex min-w-0 items-center rounded-md ${active ? sidebarSelectedRowClass : 'hover:bg-muted'}`}>
            <button
              type="button"
              role="listitem"
              aria-current={active ? 'page' : undefined}
              title={[`${pin.name} · ${ownerLabel}`, 'Ask only · Chat history is private', pin.purpose].filter(Boolean).join('\n')}
              onClick={() => {
                closeSidebarToolTab()
                if (useProjectDashboardPage.getState().page) useProjectDashboardPage.getState().close()
                if (useProjectWorkflowPage.getState().page) useProjectWorkflowPage.getState().close()
                launchDirectAskAgent(projectId, pinTarget, pin)
                closeDrawer()
              }}
              className={`min-w-0 flex-1 ${sidebarAgentRowClass} gap-2 pr-7 focus:outline-none focus-visible:ring-2 focus-visible:ring-ring ${active ? 'font-medium text-foreground' : 'text-foreground/90 group-hover:text-foreground'}`}
            >
              <Avatar name={ownerLabel} avatar_url={pin.avatarUrl} avatar_color={pin.avatarColor} avatar_icon={pin.avatarIcon} connection={pin.connection || connectionId} className="h-4 w-4 shrink-0 rounded-full text-[8px]" />
              <span className="block min-w-0 truncate">{pin.name}</span>
              <span className="flex-1" />
              <span className="shrink-0 rounded-full border border-border/80 bg-muted/40 px-1.5 py-0.5 text-[10px] font-medium leading-none text-muted-foreground">Ask</span>
              {pin.online && <span aria-label="Online" className="h-1.5 w-1.5 shrink-0 rounded-full bg-emerald-500" />}
            </button>
            <button
              type="button"
              aria-label={`Unpin ${pin.name}`}
              title="Unpin from Shared with you"
              onClick={event => { event.stopPropagation(); unpinAskAgent(pin.id) }}
              className="absolute right-1 top-1/2 hidden h-6 w-6 -translate-y-1/2 place-items-center rounded text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:grid focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring group-hover:grid group-focus-within:grid max-md:grid"
            >
              <PinOff aria-hidden="true" className="h-3 w-3" />
            </button>
          </div>
        })}
      </div>
    )}
    {sharedRows}
    {editable && draggedGrouped && <div className={`mx-1 my-1 rounded-md border border-dashed px-2 py-2 text-center text-[11px] text-muted-foreground ${dropOn === 'out' ? 'border-primary bg-primary/10' : 'border-border'}`}
      {...dropZone('out', key => { void edit({ op: 'move', key, group: '' }) })}>Drop here to take it out of the group</div>}
    {editable && draggedParent && <div className={`mx-1 my-1 rounded-md border border-dashed px-2 py-2 text-center text-[11px] text-muted-foreground ${dropOn === 'fork-out' ? 'border-primary bg-primary/10' : 'border-border'}`}
      {...dropZone('fork-out', key => { void dropOut(key, () => undefined) })}>Drop here to move it out of {draggedParent.name}</div>}
    {editable && failed && !naming && <p role="alert" className="px-2 py-1 text-[11px] text-destructive">{failed}</p>}
    {editable && forkFailed && <p role="alert" className="px-2 py-1 text-[11px] text-destructive">{forkFailed.message}{' '}
      <button type="button" className="font-medium underline" onClick={forkFailed.retry}>Try again</button></p>}
    {/* Closed agents (no tab here) open again from this list. */}
    {closed.length > 0 && <button type="button" aria-expanded={showClosed} onClick={toggleClosed}
      className={sidebarAgentDisclosureClass}>
      <ChevronRight aria-hidden="true" className={`h-3 w-3 transition-transform ${showClosed ? 'rotate-90' : ''}`} />Closed agents ({closed.length})
    </button>}
    {showClosed && closed.map(closedRow)}
    <OwnTerminalAgents projectId={projectId} connection={connectionId} nested />
    {beforeArchive}
    <SidebarHiddenAgents count={hidden.length}
      action={!popup && (editable || loaded?.local) && <RemoveArchived key={projectId} project={projectId} rows={hidden} />} expanded={showHidden} hasActive={hidden.some(agent => 'tabId' in agent && isAgentActive(agent))} onToggle={toggleHidden}>
      {showHidden && hidden.map(agent => 'tabId' in agent ? row(agent, false) : closedRow(agent))}
    </SidebarHiddenAgents>
    {editable && moveAgentDialog && (() => {
      const { agent, target, makeWorker, busy, error } = moveAgentDialog
      const confirmMove = async () => {
        if (!agent.key || !target.key || !agent.actions?.forkParent || busy) return
        setMoveAgentDialog(current => current && { ...current, busy: true, error: '' })
        try {
          await agent.actions.forkParent(target.key, makeWorker)
          unfold(`agent:${target.key}`)
          setMoveAgentDialog(null)
        } catch (cause) {
          setMoveAgentDialog(current => current && { ...current, busy: false, error: forkError(cause, `Couldn’t move ${agent.name} under ${target.name}.`) })
        }
      }
      return <MoveAgentUnderDialog
        agentName={agent.name}
        alreadyWorker={Boolean(agent.worker)}
        targetName={target.name}
        makeWorker={makeWorker}
        onMakeWorkerChange={checked => setMoveAgentDialog(current => current && { ...current, makeWorker: checked })}
        busy={Boolean(busy)}
        error={error}
        onCancel={() => { if (!busy) setMoveAgentDialog(null) }}
        onConfirm={() => { void confirmMove() }}
      />
    })()}
    {editable && moveGroupDialog && (() => {
      const { group, target, makeWorker, busy, error } = moveGroupDialog
      const membersInGroup = roots.filter(agent => groupOf(agent) === group)
      const theirsInGroup = pairedTeammates.filter(agent => groupOf(agent) === group)
      const theirsClosedInGroup = pairedTheirClosed.filter(agent => groups[agent.key] === group)
      const willMove: CrewAgentRow[] = []
      const willSkip: { name: string; reason: string }[] = []
      for (const member of membersInGroup) {
        if (member.key === target.key) {
          // Destination parent stays where it is; never show it as a skipped failure.
          continue
        } else if (member.isDefault) {
          willSkip.push({ name: member.name, reason: 'Default agent stays top-level' })
        } else if (!member.key) {
          continue
        } else if (below(member).some(desc => desc.key === target.key)) {
          willSkip.push({ name: member.name, reason: 'Can’t move under its own sub-chat' })
        } else {
          willMove.push(member)
        }
      }
      for (const mate of theirsInGroup) willSkip.push({ name: mate.name, reason: `Teammate’s chat stays in ${group}` })
      for (const mate of theirsClosedInGroup) willSkip.push({ name: mate.name, reason: `Teammate’s chat stays in ${group}` })
      const confirmMove = async () => {
        if (!target.key || willMove.length === 0 || busy) return
        setMoveGroupDialog(current => current && { ...current, busy: true, error: '' })
        try {
          const result = await useAgentGroupsStore.getState().moveGroupUnder(projectId, group, target.key, makeWorker)
          unfold(`agent:${target.key}`)
          setMoveGroupDialog(null)
          if (result.skipped && result.skipped.length > 0) {
            useChatStore.getState?.()?.addToast?.(
              `Moved ${result.moved?.length || 0} chat${(result.moved?.length || 0) === 1 ? '' : 's'} under ${target.name} (${result.skipped.length} stayed in ${group}).`,
              'info',
            )
          }
        } catch (cause) {
          setMoveGroupDialog(current => current && { ...current, busy: false, error: cause instanceof Error ? cause.message : 'Couldn’t move this group. Try again.' })
        }
      }
      return <MoveGroupUnderDialog
        group={group}
        targetName={target.name}
        willMove={willMove}
        willSkip={willSkip}
        makeWorker={makeWorker}
        onMakeWorkerChange={checked => setMoveGroupDialog(current => current && { ...current, makeWorker: checked })}
        busy={Boolean(busy)}
        error={error}
        onCancel={() => { if (!busy) setMoveGroupDialog(null) }}
        onConfirm={() => { void confirmMove() }}
      />
    })()}
  </div>

  function closedRow(agent: CrewClosedAgent) {
    const peer = agent.owner ? teamAgentFor(team?.agents, agent.key) : undefined
    return <div key={agent.key} {...agentRowThemeProps(null, false)} className="group relative rounded-md">
      <AgentRowLine agentId={agent.key} place={peer?.online_project ? 'server' : peer?.place === 'mac' ? 'mac' : undefined} projectId={projectId} name={agent.name} continuedFromMac={agent.continuedFromMac} title={agent.purpose} workerFor={workerFor(agent)} person={agent.owner} personAvatar={unifiedShare && agent.owner ? ownerAvatarFor(agent.ownerId, peer) : undefined} unifiedShare={unifiedShare && Boolean(agent.owner)} pairExpiresAt={unifiedShare && agent.owner ? pairExpiresAtFor(peer) : undefined} pairJoin={agent.owner ? pairJoinForClosed(agent) : undefined} teamShare={agent.owner ? undefined : agent.teamShare} state={null} onClick={() => { void agent.open(); closeDrawer(); onClosedOpened?.() }} />
    </div>
  }
}
